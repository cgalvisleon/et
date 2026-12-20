package jstore

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
)

const (
	// defaultSegmentSize es el tamaño a partir del cual se abre un .segment nuevo (el Offset del Ref es de 32 bits).
	defaultSegmentSize = 1 << 30
	// idBlock es cuántos ids y Op reserva cada escritura del .state.
	idBlock = 10_000
	// syncEvery es cada cuántos lotes se hace el fsync del .segment, el .recycle y el .ref y se borran sus .wal.
	syncEvery = 32
	// readRetries es cuántas veces se relee un Ref que no coincide con su registro antes de ErrCorrupt.
	readRetries = 8
)

// Options configura Open.
type Options struct {
	Dir         string // carpeta raíz: el store vive en <Dir>/<Model>
	Model       string // nombre del modelo: un store por modelo
	Version     uint32 // versión del store; se guarda en cada registro (0 = la del .state)
	SegmentSize int64  // tamaño de un .segment (0 = 1 GiB, máximo 4 GiB)
}

// State es lo único que el store mantiene en memoria: tamaño fijo, no crece con los ids ni con los registros.
type State struct {
	NextID     atomic.Uint64 // qué ID va: Insert lo toma con Add(1); nunca se reusa
	LimitID    uint64        // tope de ids reservado en el .state
	NextOp     uint64        // el número de la operación siguiente
	LimitOp    uint64        // tope de Op reservado en el .state
	Batch      uint64        // el último lote
	Segment    uint32        // el .segment en curso
	SegmentEnd int64         // dónde termina
	Recycle    uint32        // el .recycle en curso
	RecycleEnd int64         // dónde termina
}

// Store es un store abierto: un modelo, un proceso. Solo (Open) o dentro de un Engine (Engine.Open), que le da el
// writer, el Op y el .wal comunes.
type Store struct {
	paths   paths
	version uint32
	segSize int64
	state   *stateFile
	refs    refFile
	walDir  *os.File

	st    State
	w     *writer  // el líder de escritura: el propio o el del motor; su mu es el turno de escritura (writeMu)
	gate  *gate    // el seqlock del writer
	files sync.Map // archivo → *os.File abierto para leer y escribir

	engine   *Engine // el motor que lo abrió (nil: solo)
	engineID uint64  // el del motor dueño, que va en su .state (0: solo)

	dirty    []string // .segment y .recycle escritos desde el último fsync
	unsynced bool     // está en la lista del writer para el próximo settle (bajo writeMu)
	closed   atomic.Bool
	replayed int // registros rehechos desde los .wal al abrir
	rebuilt  int // índices reconstruidos desde los datos al abrir

	ix atomic.Pointer[indexSet] // los índices: se reemplaza la lista entera al crear o borrar uno

	ops       opsFile       // el .ops: índice disperso Op → posición para ReadOps
	published atomic.Uint64 // el último Op publicado (su tramo entero tiene sus Ref): ReadOps no pasa de aquí
	gone      atomic.Uint64 // ReadOps no puede dar los Op menores: Compact pudo borrarlos (en el .state)
	retain    uint64        // el piso de Retain (bajo writeMu; en el .state): Compact no toca registros con Op >= retain
	compactMu sync.Mutex    // un Compact a la vez; Retain espera a que termine

	active atomic.Int64 // registros activos: lo cambia publish con cada tramo; Len lo lee sin candados
	clean  bool         // lo que writeState marca como Clean: solo Close y Doctor, con Active exacto

	// Escrituras diferidas (deferred.go), bajo writeMu:
	tailSet   bool     // hubo escrituras diferidas: lo que pase de tail puede no ser durable (Tail en el .state)
	tail      position // dónde empieza eso en el .segment y el .recycle
	replayEnd position // al abrir: hasta dónde llegaron los tramos rehechos de los .wal (eso sí es durable)
}

// newStore arma un Store sin abrir (sin candado ni archivos) y crea sus carpetas; e nil = un Store solo con su writer.
func newStore(opts Options, e *Engine) (*Store, error) {
	if opts.Dir == "" || opts.Model == "" || opts.SegmentSize < 0 || opts.SegmentSize > 1<<32 {
		return nil, ErrOptions
	}
	s := &Store{paths: paths{opts.Dir, opts.Model}, segSize: opts.SegmentSize, engine: e}
	if s.segSize == 0 {
		s.segSize = defaultSegmentSize
	}
	if e == nil {
		s.w = &writer{st: &s.st, solo: s}
	} else {
		s.w, s.engineID = e.w, e.id
	}
	s.gate = &s.w.gate
	for _, d := range []string{dataDir, walDir, refsDir, indexDir} {
		if err := os.MkdirAll(s.paths.dir(d), 0o755); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// lock abre el .state y toma su flock: busy es el error si otro lo tiene (ErrLocked al abrir, ErrBusy en Doctor); un
// store de un motor responde ErrEngine en lugar de ErrLocked, aunque el motor lo tenga abierto.
func (s *Store) lock(busy error) error {
	f, err := openFile(s.paths.state())
	if err != nil {
		return err
	}
	if err := lockTry(f, true); err != nil {
		f.Close()
		if !errors.Is(err, errWouldBlock) {
			return err
		}
		if s.engine == nil && busy == ErrLocked && peekEngine(s.paths.state()) != 0 {
			return ErrEngine
		}
		return busy
	}
	s.state = &stateFile{f: f}
	return nil
}

// open toma el candado del .state, lee el estado, rehace los .wal que quedaron y deja el store listo.
func open(opts Options) (*Store, error) {
	s, err := newStore(opts, nil)
	if err != nil {
		return nil, err
	}
	if err := s.lock(ErrLocked); err != nil {
		return nil, err
	}
	if err := s.load(opts.Version); err != nil {
		s.release()
		return nil, err
	}
	return s, nil
}

// load lee el .state, los archivos en curso y los encabezados de los índices, rehace los .wal (también en los
// índices), reserva el bloque siguiente y reconstruye los índices dañados.
func (s *Store) load(version uint32) error {
	o, err := s.loadFiles(version, false)
	if err != nil {
		return err
	}
	if err := s.finishLoad(o); err != nil {
		return err
	}
	if err := s.repairIndexes(); err != nil {
		return err
	}
	return s.clearTail()
}

// opening es lo que loadFiles deja para finishLoad.
type opening struct {
	d       diskState
	ok      bool
	unknown bool
}

// errNotMine: el store de la carpeta no es del motor que lo busca (OpenEngine lo salta).
var errNotMine = errors.New("jstore: el store no es de este motor")

/**
* loadFiles lee el .state, abre el .ref, los archivos en curso y los índices y rehace los .wal propios del store. En un
* motor, el Op del store solo puede subir el del motor.
* @param version uint32: 0 = la del .state
* @param adopt bool: en un motor, tomar un store solo (sin motor) como suyo
* @return opening, error: ErrEngine (un store de un motor abierto solo, o de otro motor), errNotMine, ErrCorrupt
**/
func (s *Store) loadFiles(version uint32, adopt bool) (opening, error) {
	d, ok, empty, err := s.state.read()
	if err != nil {
		return opening{}, err
	}
	segs, err := s.paths.numbers(dataDir, extSegment)
	if err != nil {
		return opening{}, err
	}
	if empty && len(segs) > 0 || !empty && !ok {
		return opening{}, ErrCorrupt
	}
	if err := s.owner(d, adopt); err != nil {
		return opening{}, err
	}
	if empty {
		d = diskState{StoreID: newStoreID(), Version: version}
	}
	if version != 0 {
		d.Version = version
	}
	unknown, err := s.floors(d, ok)
	if err != nil {
		return opening{}, err
	}
	s.version = d.Version
	s.st.NextID.Store(d.LimitID)
	s.st.LimitID = d.LimitID
	if s.engine == nil {
		s.st.NextOp, s.st.LimitOp = d.LimitOp, d.LimitOp
	} else if err := s.engine.raiseOp(d.LimitOp); err != nil { // un store que se adopta pudo ir más adelante
		return opening{}, err
	}
	f, err := openFile(s.paths.ref())
	if err != nil {
		return opening{}, err
	}
	s.refs = refFile{f}
	if s.walDir, err = os.Open(s.paths.dir(walDir)); err != nil {
		return opening{}, err
	}
	if err := s.current(segs); err != nil {
		return opening{}, err
	}
	if err := s.openIndexes(); err != nil {
		return opening{}, err
	}
	s.tailSet, s.tail = d.Tail, d.TailAt
	if err := s.recover(d.Engine == 0); err != nil { // los de un motor los corta OpenEngine, tras sus .wal
		return opening{}, err
	}
	return opening{d: d, ok: ok, unknown: unknown}, nil
}

// owner revisa de quién es el store según su .state: uno solo no puede ser de un motor, ni uno de un motor de otro.
func (s *Store) owner(d diskState, adopt bool) error {
	switch {
	case s.engine == nil && d.Engine != 0:
		return ErrEngine
	case s.engine == nil || d.Engine == s.engineID:
		return nil
	case d.Engine == 0 && adopt:
		return nil
	case d.Engine == 0:
		return errNotMine
	}
	return ErrEngine
}

// finishLoad cuenta los activos, fija lo publicado, abre el .ops y escribe el .state (deja el Fmt 3, quita Clean y,
// en un motor, lo marca suyo) antes de cualquier escritura.
func (s *Store) finishLoad(o opening) error {
	if err := s.loadActive(o.d, o.ok); err != nil {
		return err
	}
	s.published.Store(s.w.st.NextOp)
	s.w.snaps.raise(s.w.st.NextOp)
	if s.engine == nil { // en un motor los fija OpenEngine
		s.w.published.Store(s.w.st.NextOp)
		s.w.durable.Store(s.w.st.NextOp)
	}
	if o.unknown { // un store de antes ya compactado: la historia que había no se puede dar
		s.gone.Store(s.w.st.NextOp + 1)
	}
	if err := s.openOps(); err != nil {
		return err
	}
	// al abrir siempre escribe (NextID ya alcanza LimitID)
	if s.engine != nil {
		return s.reserveID(s.st.NextID.Load())
	}
	return s.reserve(s.st.NextID.Load(), s.st.NextOp)
}

// current fija el .segment y el .recycle en curso: el de número mayor, y dónde terminan.
func (s *Store) current(segs []uint64) error {
	s.st.Segment = 1
	if len(segs) > 0 {
		s.st.Segment = uint32(segs[len(segs)-1])
	}
	recs, err := s.paths.numbers(dataDir, extRecycle)
	if err != nil {
		return err
	}
	s.st.Recycle = 1
	if len(recs) > 0 {
		s.st.Recycle = uint32(recs[len(recs)-1])
	}
	if s.st.SegmentEnd, err = s.end(s.paths.segment(s.st.Segment)); err != nil {
		return err
	}
	s.st.RecycleEnd, err = s.end(s.paths.recycle(s.st.Recycle))
	return err
}

// end abre (o crea) un archivo de datos y da su tamaño.
func (s *Store) end(path string) (int64, error) {
	f, err := s.file(path, true)
	if err != nil {
		return 0, err
	}
	return sizeOf(f)
}

// file da el archivo abierto de path, abriéndolo la primera vez; create lo crea si no existe (las lecturas no:
// un archivo que Compact borró no debe reaparecer vacío).
func (s *Store) file(path string, create bool) (*os.File, error) {
	if f, ok := s.files.Load(path); ok {
		return f.(*os.File), nil
	}
	flag := os.O_RDWR
	if create {
		flag |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flag, 0o644)
	if err != nil {
		return nil, err
	}
	if prev, loaded := s.files.LoadOrStore(path, f); loaded {
		f.Close()
		return prev.(*os.File), nil
	}
	return f, nil
}

// forget cierra y olvida el archivo de path (Compact, antes de borrarlo).
func (s *Store) forget(path string) {
	if f, ok := s.files.LoadAndDelete(path); ok {
		f.(*os.File).Close()
	}
}

// reserve guarda en el .state de un Store solo un tope nuevo si id u op lo alcanzan: un fsync por bloque.
func (s *Store) reserve(id, op uint64) error {
	if id < s.st.LimitID && op < s.st.LimitOp {
		return nil
	}
	limitID, limitOp := max(s.st.LimitID, id+idBlock), max(s.st.LimitOp, op+idBlock)
	if err := s.writeState(limitID, limitOp); err != nil {
		return err
	}
	s.st.LimitID, s.st.LimitOp = limitID, limitOp
	return nil
}

// reserveID guarda en el .state de un store de un motor un tope nuevo de ids si id lo alcanza (el de Op es del motor).
func (s *Store) reserveID(id uint64) error {
	if id < s.st.LimitID {
		return nil
	}
	limitID := max(s.st.LimitID, id+idBlock)
	if err := s.writeState(limitID, s.w.st.LimitOp); err != nil {
		return err
	}
	s.st.LimitID = limitID
	return nil
}

// writeState guarda los topes en el .state con la versión del store y el motor dueño (en un motor, LimitOp es el del
// motor: solo informa).
func (s *Store) writeState(limitID, limitOp uint64) error {
	d := s.state.last
	if d.StoreID == 0 {
		d.StoreID = newStoreID()
	}
	d.LimitID, d.LimitOp, d.Version = limitID, limitOp, s.version
	d.Retain, d.Gone = s.retain, s.gone.Load()
	d.Active, d.Clean = uint64(max(s.active.Load(), 0)), s.clean
	d.Engine = s.engineID
	d.Tail, d.TailAt = s.tailSet, s.tail
	return s.state.write(d)
}

// close asegura lo pendiente, guarda NextID y NextOp exactos y suelta el candado. Un store de un motor se cierra con
// el motor.
func (s *Store) close() error {
	if s.engine != nil {
		return ErrEngine
	}
	if s.closed.Swap(true) {
		return ErrClosed
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	err := s.w.failed
	if err == nil {
		err = s.settle()
	}
	if err == nil {
		s.clean, s.tailSet = true, false // todo asegurado: Active es exacto hasta el próximo Open
		err = s.writeState(s.st.NextID.Load(), s.st.NextOp)
	}
	s.w.snaps.shutdown()
	s.release()
	return err
}

// release cierra los archivos y suelta el candado.
func (s *Store) release() {
	s.closeIndexes()
	s.files.Range(func(k, f any) bool {
		f.(*os.File).Close()
		s.files.Delete(k)
		return true
	})
	if s.refs.f != nil {
		s.refs.f.Close()
	}
	if s.ops.f != nil {
		s.ops.f.Close()
	}
	if s.walDir != nil {
		s.walDir.Close()
	}
	unlockFile(s.state.f)
	s.state.f.Close()
}

/**
* loadActive fija el contador de registros activos al abrir: el Active del .state si Close lo dejó exacto (Clean) y no
* hubo .wal que rehacer; si no (una caída, un .state de antes del Fmt 3), lo cuenta recorriendo el .ref.
* @param d diskState: el .state leído
* @param ok bool: d es válido
* @return error: el de leer el .ref
**/
func (s *Store) loadActive(d diskState, ok bool) error {
	if ok && d.Fmt >= 3 && d.Clean && s.replayed == 0 {
		s.active.Store(int64(d.Active))
		return nil
	}
	n, err := s.countActive()
	if err != nil {
		return err
	}
	s.active.Store(int64(n))
	return nil
}

// countActive recorre el .ref hasta NextID, de a 64 páginas (1 MB) por pread, y cuenta los Ref activos: O(NextID),
// 24 B por id.
func (s *Store) countActive() (uint64, error) {
	const step = 64 * PerPage
	var n uint64
	end := ID(s.st.NextID.Load())
	for id := ID(0); id < end; id += step {
		refs, err := s.refs.get(id, int(min(step, end-id)))
		if err != nil {
			return 0, err
		}
		for _, ref := range refs {
			if ref.active() {
				n++
			}
		}
	}
	return n, nil
}

// length da los registros activos (Len).
func (s *Store) length() uint64 {
	return uint64(max(s.active.Load(), 0))
}
