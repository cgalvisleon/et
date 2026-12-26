package jstore

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
)

// command es un Insert, Update o Delete en curso: vive lo que dura la llamada. Un InsertMany o un Batch es un comando
// con sus registros en group: entran juntos al mismo tramo, o ninguno.
type command struct {
	s      *Store // el store del comando (en Engine.Batch, cada parte el suyo)
	kind   uint8
	id     ID
	data   []byte
	ifOp   uint64      // el Op vigente que se espera del id (0 = no revisar): control optimista
	strict bool        // Update que exige el id activo (UpdateIf y Batch); Delete siempre lo exige
	maxOp  uint64      // Txn: el id debe seguir activo con Op <= maxOp (el de su foto); en el grupo, el de sus checks
	checks []readCheck // Txn con CheckReads (en el comando del grupo): lo que leyó debe seguir igual
	group  []*command  // InsertMany y Batch: un comando por registro (sin done ni promote propios)
	err    error

	deferred bool          // responde sin esperar el fsync de su .wal (deferred.go)
	ops      Ops           // los Op que tomó (los deja el líder)
	done     chan struct{} // se cierra cuando el lote del comando quedó escrito
	promote  chan struct{} // el líder anterior le pasa el turno: escribe el siguiente lote

	// Índices, calculados por quien llama antes de entrar al lote:
	set     *indexSet // los índices con que se calcularon
	keys    [][]byte  // Insert y Update: la clave nueva por índice (nil = no entra)
	oldRef  Ref       // Update y Delete: el Ref vigente que leyó quien llama
	oldKeys [][]byte  // y las claves de ese registro
	hasOld  bool

	// IndexRaw (KindIndexPut y KindIndexDel):
	index string // el índice
	key   []byte // la clave escapada (rawKey)
	value []byte // IndexPut: el valor
	found bool   // IndexDel: la entrada estaba (lo deja el líder)
}

// entry es un comando del lote ya resuelto: su registro y dónde va.
type entry struct {
	cmd  *command
	rec  record
	data []byte
	ref  Ref        // el Ref que queda al aplicarlo
	old  Ref        // Delete: el Ref del registro que elimina
	prev Ref        // Update con índices: el Ref de la versión anterior (va al .wal para rehacer los índices)
	keys [][]byte   // las claves por índice que quedan al aplicarlo
	ix   []ixChange // los cambios en los índices
	raw  *rawChange // una op de IndexRaw: no es un registro (no va al .segment), sus cambios van en la cola «JRAW»

	grouped bool // es parte de un InsertMany o un Batch de más de un registro
	was     bool // el id estaba activo antes de aplicarlo: con ref da lo que cambia el contador de activos
}

// position es dónde empieza un tramo: en el .segment (sus Insert y Update) y en el .recycle (sus Delete).
type position struct {
	Segment   uint32
	Offset    int64
	Recycle   uint32
	RecOffset int64
}

// chunkStart es la posición del tramo que empieza ahora: el final del .segment y del .recycle en curso.
func (s *Store) chunkStart() position {
	return position{s.st.Segment, s.st.SegmentEnd, s.st.Recycle, s.st.RecycleEnd}
}

// planPart planea una parte de un lote: una op de IndexRaw (planRaw) o un registro (plan).
func (s *Store) planPart(cmd *command, ls *lotStore) (entry, error) {
	if isRaw(cmd.kind) {
		return s.planRaw(cmd, ls.raw)
	}
	return s.plan(cmd, ls.touched, ls.bx)
}

// plan da al comando su Op y arma su registro; Delete lee el registro que elimina y, con índices, Update lee la
// versión anterior para quitar sus claves.
func (s *Store) plan(cmd *command, touched map[ID]entry, bx *batchIndex) (entry, error) {
	e := entry{cmd: cmd, data: cmd.data}
	if cmd.maxOp != 0 {
		if err := s.checkSince(readCheck{id: cmd.id, active: true}, cmd.maxOp, touched); err != nil {
			return e, err
		}
	}
	if cmd.ifOp != 0 || cmd.strict && cmd.maxOp == 0 {
		if err := s.checkOp(cmd, touched); err != nil {
			return e, err
		}
	}
	var old prior
	if cmd.kind == KindDelete || bx != nil && cmd.kind == KindUpdate {
		var err error
		if old, err = s.priorOf(cmd, touched, bx); err != nil {
			return e, err
		}
		if cmd.kind == KindDelete && !old.ref.active() {
			return e, ErrNotFound
		}
		if cmd.kind == KindDelete {
			e.old, e.data = old.ref, old.data
		} else {
			e.prev = old.ref
		}
	}
	if bx != nil {
		if err := s.planIndex(cmd, &e, old, bx); err != nil {
			return e, err
		}
	}
	was, err := s.wasActive(cmd, touched, old, bx != nil)
	if err != nil {
		return e, err
	}
	e.was = was
	s.w.st.NextOp++
	e.rec = record{Op: s.w.st.NextOp, ID: cmd.id, Version: s.version, Kind: cmd.kind}
	if cmd.kind == KindDelete {
		e.rec.Status = Deleted
	}
	return e, nil
}

/**
* wasActive dice si el id del comando está activo antes de aplicarlo (lo que este lote ya escribió cuenta): Delete y
* el Update estricto siempre (plan ya lo exigió); el Update ciego lo toma de old si plan lo leyó; si no, lee su Ref
* (un pread de 24 B). Insert también lo lee: un Update ciego de su id pudo entrar en un lote anterior al suyo.
* @param cmd *command
* @param touched map[ID]entry
* @param old prior: el registro vigente, si plan lo leyó
* @param read bool: old es válido
* @return bool, error: el de leer el .ref
**/
func (s *Store) wasActive(cmd *command, touched map[ID]entry, old prior, read bool) (bool, error) {
	switch {
	case cmd.kind == KindDelete || cmd.strict:
		return true, nil
	case read:
		return old.ref.active(), nil
	}
	if t, ok := touched[cmd.id]; ok {
		return t.ref.active(), nil
	}
	ref, err := s.refs.one(cmd.id)
	return ref.active(), err
}

// activeDelta es cuánto cambia un tramo los registros activos.
func activeDelta(chunk []entry) int64 {
	var n int64
	for _, e := range chunk {
		if e.ref.active() && !e.was {
			n++
		} else if !e.ref.active() && e.was {
			n--
		}
	}
	return n
}

/**
* checkOp revisa la condición de un comando bajo writeMu, antes de darle su Op: que el id esté activo y, si trae ifOp,
* que su Op vigente sea ese (lo que este lote ya escribió del id cuenta como vigente).
* @param cmd *command
* @param touched map[ID]entry
* @return error: ErrNotFound si el id no está activo, ErrConflict si su Op vigente es otro
**/
func (s *Store) checkOp(cmd *command, touched map[ID]entry) error {
	if t, ok := touched[cmd.id]; ok {
		if !t.ref.active() {
			return ErrNotFound
		}
		if cmd.ifOp != 0 && t.rec.Op != cmd.ifOp {
			return ErrConflict
		}
		return nil
	}
	ref, err := s.refs.one(cmd.id)
	if err != nil {
		return err
	}
	if !ref.active() {
		return ErrNotFound
	}
	if cmd.ifOp == 0 {
		return nil
	}
	op, err := s.opAt(ref, cmd.id)
	if err != nil {
		return err
	}
	if op != cmd.ifOp {
		return ErrConflict
	}
	return nil
}

// readCheck es un id que una Txn leyó en su foto: activo o no; al confirmar debe seguir igual.
type readCheck struct {
	s      *Store
	id     ID
	active bool
}

/**
* checkSince revisa bajo writeMu que un id siga como lo vio una foto de Op maxOp: si estaba activo, activo y con Op <=
* maxOp; si no, inactivo. Lo que este lote ya escribió del id es posterior a la foto.
* @param c readCheck
* @param maxOp uint64: el Op de la foto
* @param touched map[ID]entry
* @return error: ErrConflict si cambió
**/
func (s *Store) checkSince(c readCheck, maxOp uint64, touched map[ID]entry) error {
	if _, ok := touched[c.id]; ok {
		return ErrConflict
	}
	ref, err := s.refs.one(c.id)
	if err != nil {
		return err
	}
	if ref.active() != c.active {
		return ErrConflict
	}
	if !c.active {
		return nil
	}
	op, err := s.opAt(ref, c.id)
	if err != nil {
		return err
	}
	if op > maxOp {
		return ErrConflict
	}
	return nil
}

// opAt lee solo el encabezado (40 B) del registro de un Ref y da su Op; ErrCorrupt si no es el registro del id.
func (s *Store) opAt(ref Ref, id ID) (uint64, error) {
	f, err := s.file(s.pathOf(ref), false)
	if err != nil {
		return 0, err
	}
	var hdr [recordHeader]byte
	if _, err := f.ReadAt(hdr[:], int64(ref.Offset)); err != nil {
		return 0, err
	}
	rec, ok := decodeHeader(hdr[:])
	if !ok || rec.ID != id || rec.Length != ref.Length || rec.DataCRC != ref.CRC {
		return 0, ErrCorrupt
	}
	return rec.Op, nil
}

// place fija dónde queda el registro: Insert y Update al final del .segment, Delete al final del .recycle.
func (s *Store) place(e *entry) {
	e.ref = Ref{Version: e.rec.Version, Length: uint32(len(e.data)), CRC: checksum(e.data), Status: e.rec.Status}
	if e.rec.Kind == KindDelete {
		if s.st.RecycleEnd > 0 && s.st.RecycleEnd+size(e.data) > s.segSize {
			s.st.Recycle, s.st.RecycleEnd = s.st.Recycle+1, 0
		}
		e.ref.File, e.ref.Segment, e.ref.Offset = FileRecycle, s.st.Recycle, uint32(s.st.RecycleEnd)
		s.st.RecycleEnd += size(e.data)
		return
	}
	e.ref.File, e.ref.Segment, e.ref.Offset = FileSegment, s.st.Segment, uint32(s.st.SegmentEnd)
	s.st.SegmentEnd += size(e.data)
}

// size es lo que ocupa un registro con sus datos.
func size(data []byte) int64 {
	return recordHeader + int64(len(data))
}

// grouped dice si el tramo tiene un registro de un InsertMany o un Batch de más de uno.
func grouped(chunk []entry) bool {
	for _, e := range chunk {
		if e.grouped {
			return true
		}
	}
	return false
}

// writeWalAt escribe el .wal «JWL2» del tramo en f desde base, sin búfer: un pwrite por encabezado y otro por datos,
// y las colas «JOLD» y «JRAW». Da dónde termina; el fsync es de quien llama.
func (s *Store) writeWalAt(f io.WriterAt, base int64, head walHead, chunk, raws []entry) (int64, error) {
	if _, err := f.WriteAt(head.encode(), base); err != nil {
		return 0, err
	}
	at := base + walHeader
	var hdr [recordHeader]byte
	for _, e := range chunk {
		encodeHeader(hdr[:], e.rec, e.data)
		if err := writeRecord(f, at, hdr[:], e.data); err != nil {
			return 0, err
		}
		at += size(e.data)
	}
	if trailer := prevTrailer(chunk, s.indexes().derived() > 0); trailer != nil {
		if _, err := f.WriteAt(trailer, at); err != nil {
			return 0, err
		}
		at += int64(len(trailer))
	}
	if trailer := encodeRaws(raws, nil); trailer != nil {
		if _, err := f.WriteAt(trailer, at); err != nil {
			return 0, err
		}
		at += int64(len(trailer))
	}
	return at, nil
}

// prevTrailer arma la cola del .wal con el Ref de la versión anterior de cada Update (solo si hay índices y el tramo
// tiene un Update): «JOLD» (4), CRC-32C de lo que sigue (4), Count (4), libre (4) y Count Ref de 24 B (cero si no es
// Update). Rehacer los índices la usa para quitar las claves viejas.
func prevTrailer(chunk []entry, indexed bool) []byte {
	need := false
	for _, e := range chunk {
		need = need || indexed && e.rec.Kind == KindUpdate
	}
	if !need {
		return nil
	}
	b := make([]byte, walTrailer+EntrySize*len(chunk))
	copy(b, "JOLD")
	binary.BigEndian.PutUint32(b[8:], uint32(len(chunk)))
	for i, e := range chunk {
		encodeRef(b[walTrailer+EntrySize*i:], e.prev)
	}
	binary.BigEndian.PutUint32(b[4:], checksum(b[8:]))
	return b
}

// readTrailer lee la cola de Ref anteriores de un .wal desde at; nil si no está o está rota.
func readTrailer(buf []byte, at int64, count int) []Ref {
	end := at + walTrailer + int64(EntrySize*count)
	if end > int64(len(buf)) {
		return nil
	}
	b := buf[at:end]
	if string(b[0:4]) != "JOLD" || binary.BigEndian.Uint32(b[4:]) != checksum(b[8:]) || int(binary.BigEndian.Uint32(b[8:])) != count {
		return nil
	}
	out := make([]Ref, count)
	for i := range out {
		out[i] = decodeRef(b[walTrailer+EntrySize*i:])
	}
	return out
}

// memAt junta en memoria lo que se escribe de un .wal desde base, para pasarlo al archivo en un pwrite en vez de uno
// por encabezado, registro y cola.
type memAt struct {
	base int64
	b    []byte
}

// WriteAt copia p en la posición off del archivo (off >= base).
func (m *memAt) WriteAt(p []byte, off int64) (int, error) {
	at := int(off - m.base)
	if need := at + len(p); need > len(m.b) {
		m.b = slices.Grow(m.b, need-len(m.b))[:need]
	}
	copy(m.b[at:], p)
	return len(p), nil
}

// writeRecord escribe encabezado y datos en at.
func writeRecord(f io.WriterAt, at int64, hdr, data []byte) error {
	if _, err := f.WriteAt(hdr, at); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := f.WriteAt(data, at+recordHeader)
	return err
}

// applyEntry escribe un registro en su archivo (rehacer un .wal); Delete además marca el Status del eliminado.
func (s *Store) applyEntry(e entry) error {
	return s.applyEntries([]entry{e})
}

/**
* applyEntries escribe los registros de la parte de un store en un tramo: los que van seguidos en un mismo archivo,
* en un solo pwrite (mientras otro hace F_FULLFSYNC cada pwrite tarda decenas de µs, así que el líder escribe lo menos
* posibles veces). Cada Delete además marca el Status del registro eliminado; uno diferido lo deja para cuando su
* tramo sea durable (syncDeferred).
* @param part []entry: en orden de Op
* @return error
**/
func (s *Store) applyEntries(part []entry) error {
	var run []byte
	var runPath string
	var runAt int64
	write := func() error {
		if len(run) == 0 {
			return nil
		}
		f, err := s.file(runPath, true)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(run, runAt); err != nil {
			return err
		}
		s.markDirty(runPath)
		run = run[:0]
		return nil
	}
	for _, e := range part {
		path, at := s.pathOf(e.ref), int64(e.ref.Offset)
		if path != runPath || at != runAt+int64(len(run)) {
			if err := write(); err != nil {
				return err
			}
			runPath, runAt = path, at
		}
		var hdr [recordHeader]byte
		encodeHeader(hdr[:], e.rec, e.data)
		run = append(append(run, hdr[:]...), e.data...)
	}
	if err := write(); err != nil {
		return err
	}
	for _, e := range part {
		if e.rec.Kind != KindDelete || e.old.File != FileSegment {
			continue
		}
		if e.cmd != nil && s.w.lazy { // diferido: el Status se marca cuando el tramo es durable (syncDeferred)
			s.w.flips = append(s.w.flips, flip{s, e.old, e.rec.Op})
			continue
		}
		if err := s.markDeleted(e.old); err != nil {
			return err
		}
	}
	return nil
}

// markDeleted pone el Status del registro de ref en eliminado (el byte 38, fuera del CRC del encabezado).
func (s *Store) markDeleted(ref Ref) error {
	path := s.pathOf(ref)
	f, err := s.file(path, false)
	if err != nil {
		return err
	}
	if _, err := f.WriteAt([]byte{0xFF}, int64(ref.Offset)+statusByte); err != nil {
		return err
	}
	s.markDirty(path)
	return nil
}

// writeRefs escribe los Ref del tramo, en un pwrite por cada tramo de ids seguidos.
func (s *Store) writeRefs(chunk []entry) error {
	for i := 0; i < len(chunk); {
		j := i + 1
		for j < len(chunk) && chunk[j].rec.ID == chunk[j-1].rec.ID+1 {
			j++
		}
		refs := make([]Ref, 0, j-i)
		for _, e := range chunk[i:j] {
			refs = append(refs, e.ref)
		}
		if err := s.refs.put(chunk[i].rec.ID, refs...); err != nil {
			return err
		}
		i = j
	}
	return nil
}

// markDirty anota un archivo de datos para el próximo fsync.
func (s *Store) markDirty(path string) {
	for _, p := range s.dirty {
		if p == path {
			return
		}
	}
	s.dirty = append(s.dirty, path)
	s.w.touch(s)
}

// syncFiles hace el fsync de los .segment y .recycle escritos, el .ref, el .ops y los índices (settle del writer, antes
// de borrar los .wal que los cubrían).
func (s *Store) syncFiles() error {
	for _, path := range s.dirty {
		f, err := s.file(path, false)
		if err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
	}
	s.dirty = s.dirty[:0]
	if err := s.refs.f.Sync(); err != nil {
		return err
	}
	if err := s.ops.sync(); err != nil {
		return err
	}
	return s.syncIndexes()
}

// settle asegura lo escrito y borra los .wal que lo cubrían: el settle del writer (en un motor, de todos sus stores).
func (s *Store) settle() error {
	return s.w.settle()
}

// writable dice si el store todavía escribe (bajo writeMu).
func (s *Store) writable() error {
	if s.closed.Load() {
		return ErrClosed
	}
	return s.w.failed
}

// pathOf es el archivo donde está el registro de un Ref.
func (s *Store) pathOf(ref Ref) string {
	if ref.File == FileRecycle {
		return s.paths.recycle(ref.Segment)
	}
	return s.paths.segment(ref.Segment)
}

/**
* recover rehace al abrir los .wal propios del store que quedaron, en orden de lote, hasta el primero roto o que falta
* (lo durable es un prefijo: lo de después nunca se confirmó), asegura los archivos y borra los .wal. Los .wal de un
* motor los rehace OpenEngine.
* @param cut bool: cortar después lo que pase del Tail y no rehizo ningún .wal (un store solo; uno de un motor lo corta
* OpenEngine tras los .wal del motor)
* @return error
**/
func (s *Store) recover(cut bool) error {
	batches, err := s.paths.numbers(walDir, extWal)
	if err != nil {
		return err
	}
	last, err := replayWals(batches, s.paths.wal, s.replayBuf)
	if err != nil {
		return err
	}
	if len(batches) > 0 { // rehacer pudo escribir más allá del final o en un archivo nuevo
		s.st.Batch = max(s.st.Batch, last, batches[len(batches)-1])
		if err := s.refreshCurrent(); err != nil {
			return err
		}
	}
	if cut {
		if err := s.cutTail(); err != nil {
			return err
		}
	}
	if err := s.syncFiles(); err != nil {
		return err
	}
	if cut {
		if err := s.saveTail(); err != nil { // antes de borrar los .wal: lo que rehicieron ya no se corta
			return err
		}
	}
	for _, b := range batches {
		if err := os.Remove(s.paths.wal(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return s.walDir.Sync()
}

// refreshCurrent vuelve a fijar el .segment y el .recycle en curso desde los archivos (después de rehacer .wal).
func (s *Store) refreshCurrent() error {
	segs, err := s.paths.numbers(dataDir, extSegment)
	if err != nil {
		return err
	}
	return s.current(segs)
}

// replayBuf rehace un tramo «JWL2» (o «JWAL») del store; da su lote y false si está roto (no se aplica nada).
func (s *Store) replayBuf(buf []byte) (uint64, bool, error) {
	head, ok := decodeWalHead(buf)
	if !ok {
		return 0, false, nil
	}
	chunk := make([]entry, 0, head.Count)
	at := head.size()
	for len(chunk) < int(head.Count) {
		e, end, ok := readWalRecord(buf, at)
		if !ok {
			return 0, false, nil
		}
		chunk = append(chunk, e)
		at = end
	}
	var raws []rawRec
	if head.Raws > 0 {
		if raws, ok = readRaws(buf, skipOld(buf, at, len(chunk)), int(head.Raws)); !ok {
			return 0, false, nil // sin su cola «JRAW» el lote nunca se confirmó
		}
	}
	return head.Batch, true, s.replayChunk(head, chunk, readTrailer(buf, at, len(chunk)), raws)
}

// readWalRecord lee y verifica el registro de un .wal que empieza en at; da dónde termina.
func readWalRecord(buf []byte, at int64) (entry, int64, bool) {
	rec, ok := decodeHeader(buf[min(at, int64(len(buf))):])
	end := at + recordHeader + int64(rec.Length)
	if !ok || end > int64(len(buf)) || checksum(buf[at+recordHeader:end]) != rec.DataCRC {
		return entry{}, 0, false
	}
	return entry{rec: rec, data: buf[at+recordHeader : end]}, end, true
}

/**
* replayChunk rehace un tramo del store: cada Insert y Update en su lugar del .segment, cada Delete donde lo puso el
* líder en el .recycle, y sus Ref y sus índices. Rehacerlo dos veces deja lo mismo.
* @param head walHead: dónde empezaba el tramo en el .segment y el .recycle (legacy: sin el .recycle)
* @param chunk []entry: los registros del store, en orden de Op
* @param prevs []Ref: la cola «JOLD» (nil si no hay), uno por registro de chunk
* @param raws []rawRec: sus ops de IndexRaw (la cola «JRAW»)
* @return error
**/
func (s *Store) replayChunk(head walHead, chunk []entry, prevs []Ref, raws []rawRec) error {
	s.w.touch(s) // aunque solo traiga ops de IndexRaw: el settle debe asegurarlas antes de borrar el .wal
	if len(chunk) == 0 {
		return s.replayRaws(raws)
	}
	off := head.Offset
	if !head.legacy { // los Delete van donde los puso el líder: place repite sus pasos desde el mismo punto
		s.st.Recycle, s.st.RecycleEnd = head.Recycle, head.RecOffset
	}
	for i := range chunk {
		e := &chunk[i]
		s.st.NextID.Store(max(s.st.NextID.Load(), uint64(e.rec.ID)+1))
		s.w.st.NextOp = max(s.w.st.NextOp, e.rec.Op)
		e.ref = Ref{Version: e.rec.Version, Length: e.rec.Length, CRC: e.rec.DataCRC, Status: e.rec.Status}
		if e.rec.Kind != KindDelete {
			e.ref.File, e.ref.Segment, e.ref.Offset = FileSegment, head.Segment, uint32(off)
			off += size(e.data)
		} else if done, err := s.replayDelete(e, head.legacy); err != nil || done {
			if err != nil {
				return err
			}
			continue
		}
		if err := s.applyEntry(*e); err != nil {
			return err
		}
		if err := s.refs.put(e.rec.ID, e.ref); err != nil {
			return err
		}
		s.replayed++
	}
	s.replayEnd = later(s.replayEnd, position{head.Segment, off, s.st.Recycle, s.st.RecycleEnd})
	if err := s.replayIndexes(chunk, prevs); err != nil {
		return err
	}
	return s.replayRaws(raws)
}

// replayDelete prepara un Delete rehecho: lo ubica con place, en un .wal «JWL2» en el mismo lugar que la primera vez y
// en uno «JWAL» (legacy) al final del .recycle; done es true si ya estaba aplicado (su Ref apunta a su copia).
func (s *Store) replayDelete(e *entry, legacy bool) (bool, error) {
	ref, err := s.refs.one(e.rec.ID)
	if err != nil {
		return false, err
	}
	if !legacy {
		s.place(e) // aunque ya esté aplicado: los Delete siguientes del tramo van después
	}
	if ref.File == FileRecycle {
		if rec, _, err := s.readAt(ref); err == nil && rec.Op == e.rec.Op {
			return true, nil
		}
	}
	if legacy {
		s.place(e) // un .wal «JWAL» no dice dónde: al final del .recycle
	}
	e.old = ref
	return false, nil
}
