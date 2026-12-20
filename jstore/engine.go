package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Motor (Engine): varios stores, uno por modelo, con un solo líder de escritura, un solo Op (el LSN del motor), un
// .wal por lote con registros de varios stores y un fsync por lote. Cada store sigue en <Dir>/<model>/ con sus
// archivos de siempre; lo común está en <Dir>/engine.state y <Dir>/wal/.

const (
	// engineStateName es el estado del motor en su carpeta: dos copias de 64 B; su flock es el candado del motor.
	engineStateName = "engine.state"
	// engineWalDir es la carpeta de los .wal del motor.
	engineWalDir = "wal"
	// engineWalPrefix es el prefijo de un .wal del motor: engine-<lote>.wal.
	engineWalPrefix = "engine-"
	// engineHeader es la parte fija del encabezado de un .wal del motor («JEWL»); sigue la tabla de stores.
	engineHeader = 40
	// engineRecord es lo que va antes de cada registro en un .wal del motor: el store (2) y libre (2).
	engineRecord = 4
)

// EngineOptions configura OpenEngine.
type EngineOptions struct {
	Dir         string // carpeta del motor: engine.state, wal/ y un store por modelo en <Dir>/<model>
	Version     uint32 // versión de los stores al escribir (0 = la del .state de cada uno)
	SegmentSize int64  // tamaño de un .segment de cada store (0 = 1 GiB, máximo 4 GiB)
	SnapUndo    int    // tope de Ref guardados para las fotos abiertas (0 = 2.097.152): al pasarlo caducan las más viejas
}

// Key es un id de un store de un motor: lo que lee Engine.ReadMany.
type Key struct {
	Store *Store
	ID    ID
}

// EngineOp es una op de Engine.Batch: una BatchOp con su store.
type EngineOp struct {
	Store *Store // un store abierto con Engine.Open de este motor
	Kind  uint8  // KindInsert, KindUpdate, KindDelete, KindIndexPut o KindIndexDel
	ID    ID     // Update, Delete, IndexPut e IndexDel: el id (Insert lo ignora: el id lo da el store)
	Data  any    // Insert y Update: como en Insert
	IfOp  uint64 // Update y Delete: el Op vigente que se espera (Record.Op; 0 = no revisar)
	Index string // IndexPut e IndexDel: el IndexRaw de Store
	Key   []byte // IndexPut e IndexDel: la clave
	Value []byte // IndexPut: el valor (nil = sin valor)
	Of    int    // IndexPut e IndexDel: si > 0, el id es el que el Batch le da al Insert de ops[Of-1] (de cualquier store)
}

// Engine es un motor abierto: un proceso, todos sus stores.
type Engine struct {
	dir    string
	opts   EngineOptions
	id     uint64
	state  *engineFile
	walDir *os.File

	st     State   // NextOp, LimitOp y Batch del motor (bajo w.mu); NextID no se usa
	w      *writer // el líder común
	retain uint64  // el piso de Retain del motor (bajo w.mu): lo toma cada store que se abre

	openMu sync.Mutex   // un Engine.Open a la vez
	mu     sync.RWMutex // protege stores
	stores map[string]*Store
	closed atomic.Bool
}

// ---------------------------------------------------------------------------------------------------------------
// engine.state
// ---------------------------------------------------------------------------------------------------------------

// engineDisk es una copia del engine.state (64 B, big-endian); hay dos (en 0 y 64) y vale la de Seq mayor con su
// CRC bien:
//
//	byte  0  "JENG"
//	byte  4  CRC      (4) CRC-32C de los bytes 8..63
//	byte  8  Seq      (8)
//	byte 16  EngineID (8) el del motor: va en el .state de cada store suyo
//	byte 24  LimitOp  (8) tope de Op reservados: al abrir, NextOp sigue desde aquí
//	byte 32  Retain   (8) el piso de Retain del motor (0 = sin piso)
//	byte 40  Fmt      (2) 1
//	byte 42  libres   (22)
type engineDisk struct {
	Seq      uint64
	EngineID uint64
	LimitOp  uint64
	Retain   uint64
}

// engineFile es el engine.state: se escribe por turnos en una de sus dos copias, con fsync.
type engineFile struct {
	f    *os.File
	last engineDisk
}

// encode arma una copia.
func (d engineDisk) encode() []byte {
	b := make([]byte, stateCopy)
	copy(b[0:4], "JENG")
	binary.BigEndian.PutUint64(b[8:], d.Seq)
	binary.BigEndian.PutUint64(b[16:], d.EngineID)
	binary.BigEndian.PutUint64(b[24:], d.LimitOp)
	binary.BigEndian.PutUint64(b[32:], d.Retain)
	binary.BigEndian.PutUint16(b[40:], 1)
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b
}

// decodeEngine lee una copia; false si está rota.
func decodeEngine(b []byte) (engineDisk, bool) {
	if len(b) < stateCopy || string(b[0:4]) != "JENG" || binary.BigEndian.Uint32(b[4:]) != checksum(b[8:stateCopy]) {
		return engineDisk{}, false
	}
	return engineDisk{
		Seq:      binary.BigEndian.Uint64(b[8:]),
		EngineID: binary.BigEndian.Uint64(b[16:]),
		LimitOp:  binary.BigEndian.Uint64(b[24:]),
		Retain:   binary.BigEndian.Uint64(b[32:]),
	}, true
}

// read da la copia válida más nueva; empty si el archivo no tiene nada.
func (s *engineFile) read() (d engineDisk, ok, empty bool, err error) {
	buf := make([]byte, 2*stateCopy)
	n, err := s.f.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return d, false, false, err
	}
	if n == 0 {
		return d, false, true, nil
	}
	for _, at := range []int{0, stateCopy} {
		if at >= n {
			break
		}
		if c, good := decodeEngine(buf[at:n]); good && (!ok || c.Seq > d.Seq) {
			d, ok = c, true
		}
	}
	if ok {
		s.last = d
	}
	return d, ok, false, nil
}

// write guarda d en la copia más vieja y hace fsync.
func (s *engineFile) write(d engineDisk) error {
	d.Seq = s.last.Seq + 1
	if _, err := s.f.WriteAt(d.encode(), int64(d.Seq%2)*stateCopy); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		return err
	}
	s.last = d
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Abrir y cerrar
// ---------------------------------------------------------------------------------------------------------------

/**
* openEngine toma el candado del engine.state, abre los stores del motor, rehace los .wal del motor en todos los stores
* que tocan (datos, Ref e índices), los asegura, termina de abrir cada store y reserva el bloque siguiente de Op.
* @param opts EngineOptions
* @return *Engine, error: ErrLocked si otro lo tiene abierto, ErrCorrupt
**/
func openEngine(opts EngineOptions) (*Engine, error) {
	if opts.Dir == "" || opts.SegmentSize < 0 || opts.SegmentSize > 1<<32 {
		return nil, ErrOptions
	}
	if err := os.MkdirAll(filepath.Join(opts.Dir, engineWalDir), 0o755); err != nil {
		return nil, err
	}
	f, err := openFile(filepath.Join(opts.Dir, engineStateName))
	if err != nil {
		return nil, err
	}
	if err := lockTry(f, true); err != nil {
		f.Close()
		if errors.Is(err, errWouldBlock) {
			return nil, ErrLocked
		}
		return nil, err
	}
	e := &Engine{dir: opts.Dir, opts: opts, state: &engineFile{f: f}, stores: map[string]*Store{}}
	e.w = &writer{st: &e.st, engine: e}
	e.w.snaps.limit = opts.SnapUndo
	d, ok, empty, err := e.state.read()
	if err == nil && !empty && !ok {
		err = ErrCorrupt
	}
	if err != nil {
		e.release()
		return nil, err
	}
	if empty {
		d.EngineID = newStoreID()
	}
	e.id, e.retain = d.EngineID, d.Retain
	e.st.NextOp, e.st.LimitOp = d.LimitOp, d.LimitOp
	if err := e.load(); err != nil {
		for _, s := range e.list() {
			s.release()
		}
		e.release()
		return nil, err
	}
	return e, nil
}

// load abre los stores del motor y rehace los .wal del motor: ver openEngine.
func (e *Engine) load() error {
	var err error
	if e.walDir, err = os.Open(filepath.Join(e.dir, engineWalDir)); err != nil {
		return err
	}
	names, err := e.candidates()
	if err != nil {
		return err
	}
	openings := map[*Store]opening{}
	for _, name := range names {
		s, o, err := e.attach(name, false)
		if errors.Is(err, errNotMine) {
			continue
		}
		if err != nil {
			return err
		}
		e.stores[name] = s
		openings[s] = o
	}
	if err := e.recover(); err != nil {
		return err
	}
	if err := e.reserveOp(e.st.NextOp); err != nil { // al abrir siempre escribe: NextOp alcanza LimitOp
		return err
	}
	stores := e.list()
	for _, s := range stores {
		if err := s.finishLoad(openings[s]); err != nil {
			return err
		}
	}
	for _, s := range stores {
		if err := s.repairIndexes(); err != nil {
			return err
		}
		if err := s.clearTail(); err != nil {
			return err
		}
	}
	e.w.published.Store(e.st.NextOp)
	e.w.durable.Store(e.st.NextOp)
	e.w.snaps.raise(e.st.NextOp)
	return nil
}

// recover rehace los .wal del motor en orden de lote hasta el primero roto o que falta (lo de después nunca se
// confirmó), corta en cada store lo que pase de su Tail y no rehizo ningún .wal, asegura los stores y borra los .wal.
func (e *Engine) recover() error {
	batches, err := numbersIn(filepath.Join(e.dir, engineWalDir), engineWalPrefix, extWal)
	if err != nil {
		return err
	}
	storeOf := func(name string) (*Store, error) {
		if s := e.stores[name]; s != nil {
			return s, nil
		}
		return nil, ErrCorrupt // un .wal del motor nombra un store que no es suyo
	}
	last, err := replayWals(batches, e.walPath, func(buf []byte) (uint64, bool, error) {
		return replayEngineBuf(buf, storeOf)
	})
	if err != nil {
		return err
	}
	for _, s := range e.stores {
		if len(batches) > 0 {
			if err := s.refreshCurrent(); err != nil {
				return err
			}
		}
		if err := s.cutTail(); err != nil {
			return err
		}
	}
	if len(batches) > 0 {
		e.st.Batch = max(e.st.Batch, last, batches[len(batches)-1])
	}
	e.w.wals = append(e.w.wals[:0], batches...)
	if err := e.w.settle(); err != nil {
		return err
	}
	return e.walDir.Sync()
}

// candidates da las carpetas de Dir que tienen un store (<name>/refs/<name>.state) del motor.
func (e *Engine) candidates() ([]string, error) {
	entries, err := os.ReadDir(e.dir)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, d := range entries {
		name := d.Name()
		if !d.IsDir() || !validModel(name) {
			continue
		}
		if peekEngine(paths{e.dir, name}.state()) == e.id {
			out = append(out, name)
		}
	}
	return out, nil
}

// peekEngine lee (sin candado) el .state de un store y da el motor dueño (0: solo, o no hay .state válido).
func peekEngine(path string) uint64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	d, ok, _, _ := (&stateFile{f: f}).read()
	if !ok {
		return 0
	}
	return d.Engine
}

// validModel dice si un nombre de modelo sirve en un motor: no vacío, sin separadores y sin los nombres del motor.
func validModel(name string) bool {
	return name != "" && name != "." && name != ".." && name != engineWalDir && name != engineStateName &&
		!strings.ContainsAny(name, `/\`)
}

// attach toma el candado de un store y abre sus archivos dentro del motor (sin terminar de abrirlo).
func (e *Engine) attach(name string, adopt bool) (*Store, opening, error) {
	s, err := newStore(Options{Dir: e.dir, Model: name, Version: e.opts.Version, SegmentSize: e.opts.SegmentSize}, e)
	if err != nil {
		return nil, opening{}, err
	}
	if err := s.lock(ErrLocked); err != nil {
		return nil, opening{}, err
	}
	o, err := s.loadFiles(e.opts.Version, adopt)
	if err != nil {
		e.w.forget(s)
		s.release()
		return nil, opening{}, err
	}
	return s, o, nil
}

/**
* open abre (o crea) el store de un modelo dentro del motor; uno ya abierto responde el mismo *Store. Un store solo
* (creado con Open) que está en la carpeta se adopta: desde ahí es del motor y Open responde ErrEngine. Mientras abre,
* el motor no escribe (toma el turno de escritura), salvo la reconstrucción de índices dañados.
* @param model string
* @return *Store, error: ErrOptions, ErrEngine (de otro motor), ErrLocked, ErrClosed
**/
func (e *Engine) open(model string) (*Store, error) {
	if e.closed.Load() {
		return nil, ErrClosed
	}
	if !validModel(model) {
		return nil, ErrOptions
	}
	e.openMu.Lock()
	defer e.openMu.Unlock()
	if s := e.get(model); s != nil {
		return s, nil
	}
	e.w.mu.Lock()
	s, o, err := e.attachLocked(model)
	if err == nil {
		if err = s.finishLoad(o); err != nil {
			e.w.forget(s)
			s.release()
		}
	}
	retain := e.retain
	e.w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err = s.repairIndexes(); err == nil {
		e.w.mu.Lock()
		err = s.clearTail()
		e.w.mu.Unlock()
	}
	if err == nil && retain != 0 && s.retain == 0 {
		err = s.retainOps(retain)
	}
	if err != nil {
		e.w.mu.Lock()
		e.w.forget(s)
		e.w.mu.Unlock()
		s.release()
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed.Load() { // Close ya tomó la lista: este no lo cerraría
		e.w.mu.Lock()
		e.w.forget(s)
		e.w.mu.Unlock()
		s.release()
		return nil, ErrClosed
	}
	e.stores[model] = s
	return s, nil
}

// attachLocked es attach bajo el turno de escritura, si el motor todavía escribe.
func (e *Engine) attachLocked(model string) (*Store, opening, error) {
	if e.closed.Load() {
		return nil, opening{}, ErrClosed
	}
	if e.w.failed != nil {
		return nil, opening{}, e.w.failed
	}
	return e.attach(model, true)
}

// forget saca un store de la lista del próximo settle (uno que no terminó de abrir).
func (w *writer) forget(s *Store) {
	if !s.unsynced {
		return
	}
	s.unsynced = false
	w.dirty = slices.DeleteFunc(w.dirty, func(x *Store) bool { return x == s })
}

// get da el store abierto de un modelo, o nil.
func (e *Engine) get(model string) *Store {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.stores[model]
}

// list da los stores abiertos, en orden de nombre.
func (e *Engine) list() []*Store {
	e.mu.RLock()
	out := make([]*Store, 0, len(e.stores))
	for _, s := range e.stores {
		out = append(out, s)
	}
	e.mu.RUnlock()
	slices.SortFunc(out, func(a, b *Store) int { return strings.Compare(a.paths.model, b.paths.model) })
	return out
}

// names da los modelos de los stores abiertos, en orden.
func (e *Engine) names() []string {
	out := []string{}
	for _, s := range e.list() {
		out = append(out, s.paths.model)
	}
	return out
}

/**
* close asegura lo pendiente de todos los stores, guarda en cada .state su NextID exacto y Active (Clean), en el
* engine.state el NextOp exacto, y suelta los candados.
* @return error: ErrClosed si ya estaba cerrado
**/
func (e *Engine) close() error {
	if e.closed.Swap(true) {
		return ErrClosed
	}
	stores := e.list()
	for _, s := range stores {
		s.closed.Store(true)
	}
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	err := e.w.failed
	if err == nil {
		for _, s := range stores {
			e.w.touch(s)
		}
		err = e.w.settle()
	}
	for _, s := range stores {
		if err == nil {
			s.clean, s.tailSet = true, false
			err = s.writeState(s.st.NextID.Load(), e.st.NextOp)
		}
	}
	if err == nil {
		err = e.writeState(e.st.NextOp)
	}
	e.w.snaps.shutdown()
	for _, s := range stores {
		s.release()
	}
	e.release()
	return err
}

// release cierra los archivos del motor y suelta su candado.
func (e *Engine) release() {
	if e.walDir != nil {
		e.walDir.Close()
	}
	unlockFile(e.state.f)
	e.state.f.Close()
}

// ---------------------------------------------------------------------------------------------------------------
// Op del motor
// ---------------------------------------------------------------------------------------------------------------

// reserveOp guarda en el engine.state un tope nuevo de Op si op lo alcanza: un fsync por bloque (bajo w.mu).
func (e *Engine) reserveOp(op uint64) error {
	if op < e.st.LimitOp {
		return nil
	}
	limit := max(e.st.LimitOp, op+idBlock)
	if err := e.writeState(limit); err != nil {
		return err
	}
	e.st.LimitOp = limit
	return nil
}

// raiseOp sube el NextOp del motor a op (un store que se adopta pudo llevar su Op más adelante) y lo reserva.
func (e *Engine) raiseOp(op uint64) error {
	if op <= e.st.NextOp {
		return nil
	}
	e.st.NextOp = op
	return e.reserveOp(op)
}

// writeState guarda el engine.state con un tope de Op.
func (e *Engine) writeState(limitOp uint64) error {
	return e.state.write(engineDisk{EngineID: e.id, LimitOp: limitOp, Retain: e.retain})
}

// ---------------------------------------------------------------------------------------------------------------
// .wal del motor
// ---------------------------------------------------------------------------------------------------------------

// walPath es <Dir>/wal/engine-<lote>.wal.
func (e *Engine) walPath(batch uint64) string {
	return walPathIn(e.dir, batch)
}

// walPathIn es el .wal de un lote del motor de dir.
func walPathIn(dir string, batch uint64) string {
	return filepath.Join(dir, engineWalDir, engineWalPrefix+strconv.FormatUint(batch, 10)+extWal)
}

/**
* encodeEngineHead arma el encabezado de un .wal del motor (big-endian):
*
*	byte  0  "JEWL"
*	byte  4  HdrCRC   (4) CRC-32C de los bytes 8..Length-1 (la tabla incluida)
*	byte  8  Batch    (8)
*	byte 16  FirstOp  (8)
*	byte 24  Count    (4) registros del lote
*	byte 28  Stores   (2) filas de la tabla
*	byte 30  libre    (2)
*	byte 32  Length   (4) lo que mide el encabezado con la tabla
*	byte 36  Raws     (4) ops de IndexRaw en la cola «JRAW» (antes libre, 0)
*	byte 40  la tabla: por store Segment (4), Offset (8), Recycle (4), RecOffset (8), largo del nombre (2) y el nombre
*
* @param batch uint64
* @param ch *chunk
* @return []byte, map[*Store]uint16: el encabezado y la fila de cada store
**/
func encodeEngineHead(batch uint64, ch *chunk) ([]byte, map[*Store]uint16) {
	b := make([]byte, engineHeader)
	row := map[*Store]uint16{}
	for i, s := range ch.stores {
		row[s] = uint16(i)
		at := ch.at[s]
		var r [26]byte
		binary.BigEndian.PutUint32(r[0:], at.Segment)
		binary.BigEndian.PutUint64(r[4:], uint64(at.Offset))
		binary.BigEndian.PutUint32(r[12:], at.Recycle)
		binary.BigEndian.PutUint64(r[16:], uint64(at.RecOffset))
		binary.BigEndian.PutUint16(r[24:], uint16(len(s.paths.model)))
		b = append(append(b, r[:]...), s.paths.model...)
	}
	copy(b[0:4], "JEWL")
	binary.BigEndian.PutUint64(b[8:], batch)
	binary.BigEndian.PutUint64(b[16:], firstOp(ch.entries, ch.raws))
	binary.BigEndian.PutUint32(b[24:], uint32(len(ch.entries)))
	binary.BigEndian.PutUint16(b[28:], uint16(len(ch.stores)))
	binary.BigEndian.PutUint32(b[32:], uint32(len(b)))
	binary.BigEndian.PutUint32(b[36:], uint32(len(ch.raws)))
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b, row
}

// writeWalAt escribe el .wal del motor de un tramo en f desde base, sin búfer (un pwrite por encabezado, otro por
// registro con su prefijo y otro por sus datos), y las colas «JOLD» y «JRAW». Da dónde termina; el fsync es de quien
// llama.
func (e *Engine) writeWalAt(f io.WriterAt, base int64, batch uint64, ch *chunk) (int64, error) {
	head, row := encodeEngineHead(batch, ch)
	if _, err := f.WriteAt(head, base); err != nil {
		return 0, err
	}
	at := base + int64(len(head))
	var hdr [engineRecord + recordHeader]byte
	indexed := false
	for _, en := range ch.entries {
		binary.BigEndian.PutUint16(hdr[0:], row[en.cmd.s])
		encodeHeader(hdr[engineRecord:], en.rec, en.data)
		if err := writeRecord(f, at, hdr[:], nil); err != nil {
			return 0, err
		}
		if len(en.data) > 0 {
			if _, err := f.WriteAt(en.data, at+int64(len(hdr))); err != nil {
				return 0, err
			}
		}
		at += engineRecord + size(en.data)
		indexed = indexed || en.cmd.s.indexes().derived() > 0
	}
	if trailer := prevTrailer(ch.entries, indexed); trailer != nil {
		if _, err := f.WriteAt(trailer, at); err != nil {
			return 0, err
		}
		at += int64(len(trailer))
	}
	if trailer := encodeRaws(ch.raws, func(s *Store) uint16 { return row[s] }); trailer != nil {
		if _, err := f.WriteAt(trailer, at); err != nil {
			return 0, err
		}
		at += int64(len(trailer))
	}
	return at, nil
}

// engineWalPart es la parte de un store en un .wal del motor.
type engineWalPart struct {
	model string
	head  walHead // dónde empieza el tramo en su .segment y su .recycle
	recs  []entry
	prevs []Ref    // nil si el .wal no trae cola
	raws  []rawRec // sus ops de IndexRaw
}

/**
* readEngineWal lee y verifica un .wal del motor entero y lo separa por store.
* @param buf []byte
* @return []engineWalPart, uint64, bool: las partes, el lote y false si está roto (un lote que nunca se confirmó)
**/
func readEngineWal(buf []byte) ([]engineWalPart, uint64, bool) {
	if len(buf) < engineHeader || string(buf[0:4]) != "JEWL" {
		return nil, 0, false
	}
	length := int64(binary.BigEndian.Uint32(buf[32:]))
	if length < engineHeader || length > int64(len(buf)) || binary.BigEndian.Uint32(buf[4:]) != checksum(buf[8:length]) {
		return nil, 0, false
	}
	batch := binary.BigEndian.Uint64(buf[8:])
	count := int(binary.BigEndian.Uint32(buf[24:]))
	parts := make([]engineWalPart, binary.BigEndian.Uint16(buf[28:]))
	at := int64(engineHeader)
	for i := range parts {
		if at+26 > length {
			return nil, 0, false
		}
		r := buf[at:]
		n := int64(binary.BigEndian.Uint16(r[24:]))
		if at+26+n > length {
			return nil, 0, false
		}
		parts[i] = engineWalPart{model: string(r[26 : 26+n]), head: walHead{
			Segment: binary.BigEndian.Uint32(r[0:]), Offset: int64(binary.BigEndian.Uint64(r[4:])),
			Recycle: binary.BigEndian.Uint32(r[12:]), RecOffset: int64(binary.BigEndian.Uint64(r[16:])),
		}}
		at += 26 + n
	}
	rows := make([]uint16, 0, count)
	all := make([]entry, 0, count)
	for at = length; len(all) < count; {
		if at+engineRecord > int64(len(buf)) {
			return nil, 0, false
		}
		row := binary.BigEndian.Uint16(buf[at:])
		e, end, ok := readWalRecord(buf, at+engineRecord)
		if !ok || int(row) >= len(parts) {
			return nil, 0, false
		}
		rows, all = append(rows, row), append(all, e)
		at = end
	}
	prevs := readTrailer(buf, at, len(all))
	if n := int(binary.BigEndian.Uint32(buf[36:])); n > 0 {
		raws, ok := readRaws(buf, skipOld(buf, at, len(all)), n)
		if !ok {
			return nil, 0, false // sin su cola «JRAW» el lote nunca se confirmó
		}
		for _, r := range raws {
			if int(r.row) >= len(parts) {
				return nil, 0, false
			}
			parts[r.row].raws = append(parts[r.row].raws, r)
		}
	}
	for i, e := range all {
		p := &parts[rows[i]]
		p.recs = append(p.recs, e)
		if prevs != nil {
			p.prevs = append(p.prevs, prevs[i])
		}
	}
	return parts, batch, true
}

/**
* replayEngineBuf rehace un tramo del motor en los stores que nombra: cada parte como un tramo del store
* (replayChunk). Rehacerlo dos veces deja lo mismo. Un tramo roto no se aplica en ningún store.
* @param buf []byte
* @param storeOf func(string) (*Store, error): el store de un modelo; nil = no rehacer esa parte (Doctor de otro store)
* @return uint64, bool, error: su lote y false si está roto
**/
func replayEngineBuf(buf []byte, storeOf func(string) (*Store, error)) (uint64, bool, error) {
	parts, batch, ok := readEngineWal(buf)
	if !ok {
		return 0, false, nil
	}
	for _, p := range parts {
		s, err := storeOf(p.model)
		if err != nil {
			return 0, false, err
		}
		if s == nil || len(p.recs)+len(p.raws) == 0 {
			continue
		}
		if err := s.replayChunk(p.head, p.recs, p.prevs, p.raws); err != nil {
			return 0, false, err
		}
	}
	return batch, true, nil
}

/**
* doctorEngine es Doctor de un store de un motor cerrado: además de sus .wal propios rehace su parte de los .wal del
* motor (que quedan para el próximo OpenEngine) y conserva en su .state el motor dueño.
* @param opts EngineOptions
* @param model string
* @return error: ErrBusy si el motor está abierto, ErrCorrupt sin engine.state válido, ErrEngine
**/
func doctorEngine(opts EngineOptions, model string) error {
	if opts.Dir == "" || !validModel(model) {
		return ErrOptions
	}
	f, err := os.OpenFile(filepath.Join(opts.Dir, engineStateName), os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockTry(f, true); err != nil {
		if errors.Is(err, errWouldBlock) {
			return ErrBusy
		}
		return err
	}
	defer unlockFile(f)
	d, ok, _, err := (&engineFile{f: f}).read()
	if err != nil {
		return err
	}
	if !ok {
		return ErrCorrupt
	}
	wals := func(s *Store) error {
		batches, err := numbersIn(filepath.Join(opts.Dir, engineWalDir), engineWalPrefix, extWal)
		if err != nil {
			return err
		}
		mine := func(name string) (*Store, error) {
			if name == model {
				return s, nil
			}
			return nil, nil
		}
		path := func(b uint64) string { return walPathIn(opts.Dir, b) }
		if _, err := replayWals(batches, path, func(buf []byte) (uint64, bool, error) {
			return replayEngineBuf(buf, mine)
		}); err != nil {
			return err
		}
		if len(batches) > 0 {
			if err := s.refreshCurrent(); err != nil {
				return err
			}
		}
		return s.cutTail()
	}
	return doctorWith(Options{Dir: opts.Dir, Model: model, Version: opts.Version, SegmentSize: opts.SegmentSize}, d.EngineID, wals)
}
