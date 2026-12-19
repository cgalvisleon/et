package jstore

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// command es un Insert, Update o Delete en curso: vive lo que dura la llamada. Un InsertMany o un Batch es un comando
// con sus registros en group: entran juntos al mismo tramo, o ninguno.
type command struct {
	kind    uint8
	id      ID
	data    []byte
	ifOp    uint64     // el Op vigente que se espera del id (0 = no revisar): control optimista
	strict  bool       // Update que exige el id activo (UpdateIf y Batch); Delete siempre lo exige
	group   []*command // InsertMany y Batch: un comando por registro (sin done ni promote propios)
	err     error
	done    chan struct{} // se cierra cuando el lote del comando quedó escrito
	promote chan struct{} // el líder anterior le pasa el turno: escribe el siguiente lote

	// Índices, calculados por quien llama antes de entrar al lote:
	set     *indexSet // los índices con que se calcularon
	keys    [][]byte  // Insert y Update: la clave nueva por índice (nil = no entra)
	oldRef  Ref       // Update y Delete: el Ref vigente que leyó quien llama
	oldKeys [][]byte  // y las claves de ese registro
	hasOld  bool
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

	grouped bool // es parte de un InsertMany o un Batch de más de un registro
	was     bool // el id estaba activo antes de aplicarlo: con ref da lo que cambia el contador de activos
}

// submit pone el comando en el lote; si no hay líder, quien llega lo es. Responde cuando su .wal es durable y su
// Ref está escrito.
func (s *Store) submit(cmd *command) error {
	if s.closed.Load() {
		return ErrClosed
	}
	cmd.done = make(chan struct{})
	cmd.promote = make(chan struct{}, 1)
	s.mu.Lock()
	s.pending = append(s.pending, cmd)
	lead := !s.leading
	s.leading = true
	s.mu.Unlock()
	if lead {
		s.lead()
	}
	for {
		select {
		case <-cmd.done:
			return cmd.err
		case <-cmd.promote:
			s.lead()
		}
	}
}

// lead escribe un lote con los comandos que esperan y pasa el turno al primero de los que llegaron
// durante el lote; así ningún llamador queda escribiendo lotes ajenos mientras sigan llegando comandos.
func (s *Store) lead() {
	s.mu.Lock()
	batch := s.pending
	s.pending = nil
	s.mu.Unlock()
	if len(batch) > 0 {
		s.writeMu.Lock()
		s.apply(batch)
		s.writeMu.Unlock()
		for _, cmd := range batch {
			close(cmd.done)
		}
	}
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.leading = false
	} else {
		s.pending[0].promote <- struct{}{}
	}
	s.mu.Unlock()
}

// apply resuelve el lote en orden de Op y lo escribe en tramos: un tramo cabe en un .segment, uno por .wal. Un
// comando nunca se parte entre dos tramos: si no cabe en el .segment en curso, abre uno nuevo.
func (s *Store) apply(batch []*command) {
	if err := s.writable(); err != nil {
		for _, cmd := range batch {
			cmd.err = err
		}
		return
	}
	touched := map[ID]entry{} // lo que este lote ya escribió: Delete lo lee de aquí
	bx := s.newBatchIndex()
	chunk := []entry{}
	at := s.chunkStart()
	for _, cmd := range batch {
		entries, err := s.planCommand(cmd, touched, bx)
		if err != nil {
			cmd.err = err
			continue
		}
		if need := room(entries); need > 0 && s.st.SegmentEnd > 0 && s.st.SegmentEnd+need > s.segSize {
			if err := s.flush(chunk, at); err != nil {
				s.fail(batch, err)
				return
			}
			chunk = chunk[:0]
			s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
			at = s.chunkStart()
		}
		for i := range entries {
			s.place(&entries[i])
			touched[entries[i].rec.ID] = entries[i]
			chunk = append(chunk, entries[i])
		}
	}
	if err := s.flush(chunk, at); err != nil {
		s.fail(batch, err)
	}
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

// room es lo que los registros de un comando ocupan en el .segment (Delete va al .recycle).
func room(entries []entry) int64 {
	var n int64
	for _, e := range entries {
		if e.rec.Kind != KindDelete {
			n += size(e.data)
		}
	}
	return n
}

// planCommand planea un comando: uno de Insert, Update o Delete, o todos los de un InsertMany o un Batch.
func (s *Store) planCommand(cmd *command, touched map[ID]entry, bx *batchIndex) ([]entry, error) {
	if cmd.group == nil {
		e, err := s.plan(cmd, touched, bx)
		if err != nil {
			return nil, err
		}
		return []entry{e}, nil
	}
	return s.planGroup(cmd.group, touched, bx)
}

/**
* planGroup planea los comandos de un InsertMany o un Batch, todos o ninguno: los planea en orden (cada uno ve los
* valores únicos que tomaron o soltaron los anteriores) y, si uno falla, devuelve el NextOp y lo anotado en el lote como
* estaban, sin dejar ningún Op dado.
* @param group []*command
* @param touched map[ID]entry
* @param bx *batchIndex
* @return []entry, error: *OpError con la posición del comando que falló
**/
func (s *Store) planGroup(group []*command, touched map[ID]entry, bx *batchIndex) ([]entry, error) {
	op := s.st.NextOp
	bx.save()
	out := make([]entry, 0, len(group))
	for i, part := range group {
		e, err := s.plan(part, touched, bx)
		if err != nil {
			s.st.NextOp = op
			bx.restore()
			return nil, &OpError{Index: i, Err: err}
		}
		if i < len(group)-1 {
			e.rec.Flags |= flagMore
		}
		e.grouped = len(group) > 1
		out = append(out, e)
	}
	bx.keep()
	return out, nil
}

// writable dice si el store todavía escribe.
func (s *Store) writable() error {
	if s.closed.Load() {
		return ErrClosed
	}
	return s.failed
}

// fail deja el store sin escrituras: lo que quede en disco lo rehace el próximo Open.
func (s *Store) fail(batch []*command, err error) {
	s.failed = fmt.Errorf("%w: %v", ErrFailed, err)
	for _, cmd := range batch {
		if cmd.err == nil {
			cmd.err = s.failed
		}
	}
}

// plan da al comando su Op y arma su registro; Delete lee el registro que elimina y, con índices, Update lee la
// versión anterior para quitar sus claves.
func (s *Store) plan(cmd *command, touched map[ID]entry, bx *batchIndex) (entry, error) {
	e := entry{cmd: cmd, data: cmd.data}
	if cmd.strict || cmd.ifOp != 0 {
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
	s.st.NextOp++
	e.rec = record{Op: s.st.NextOp, ID: cmd.id, Version: s.version, Kind: cmd.kind}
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

// flush escribe un tramo: reserva ids y Op, su .wal con un fsync, los .segment y .recycle, los Ref, los índices y,
// cada opsEvery Op, una entrada del .ops.
func (s *Store) flush(chunk []entry, at position) error {
	if len(chunk) == 0 {
		return nil
	}
	if err := s.reserve(s.st.NextID.Load(), s.st.NextOp+1); err != nil {
		return err
	}
	s.st.Batch++
	head := walHead{Batch: s.st.Batch, FirstOp: chunk[0].rec.Op, Count: uint32(len(chunk)), Segment: at.Segment, Offset: at.Offset,
		Recycle: at.Recycle, RecOffset: at.RecOffset}
	if err := s.writeWal(head, chunk); err != nil {
		return err
	}
	for _, e := range chunk {
		if err := s.applyEntry(e); err != nil {
			return err
		}
	}
	if err := s.stageIndexes(chunk); err != nil {
		return err
	}
	if err := s.publish(chunk); err != nil {
		return err
	}
	s.published.Store(chunk[len(chunk)-1].rec.Op)
	if err := s.ops.note(chunk[0].rec.Op, at); err != nil {
		return err
	}
	s.wals = append(s.wals, head.Batch)
	if len(s.wals) < syncEvery {
		return nil
	}
	return s.settle()
}

/**
* publish hace visible un tramo ya escrito: sus Ref y lo que dejó stageIndexes. Si el tramo tiene un comando de varios
* registros lo hace dentro de la ventana impar del seqlock, así ReadMany, ReadFrom, Find, Range y Count no lo ven a
* medias.
* @param chunk []entry
* @return error
**/
func (s *Store) publish(chunk []entry) error {
	if grouped(chunk) {
		s.gate.open()
		defer s.gate.close()
	}
	if err := s.writeRefs(chunk); err != nil {
		return err
	}
	s.active.Add(activeDelta(chunk))
	return s.exposeIndexes()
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

// writeWal escribe el .wal del tramo sin búfer, un pwrite por encabezado y otro por datos, y un fsync.
func (s *Store) writeWal(head walHead, chunk []entry) error {
	f, err := os.OpenFile(s.paths.wal(head.Batch), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteAt(head.encode(), 0); err != nil {
		return err
	}
	at := int64(walHeader)
	var hdr [recordHeader]byte
	for _, e := range chunk {
		encodeHeader(hdr[:], e.rec, e.data)
		if err := writeRecord(f, at, hdr[:], e.data); err != nil {
			return err
		}
		at += size(e.data)
	}
	if trailer := prevTrailer(chunk, len(s.indexes().list) > 0); trailer != nil {
		if _, err := f.WriteAt(trailer, at); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return s.walDir.Sync()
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

// writeRecord escribe encabezado y datos en at.
func writeRecord(f *os.File, at int64, hdr, data []byte) error {
	if _, err := f.WriteAt(hdr, at); err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	_, err := f.WriteAt(data, at+recordHeader)
	return err
}

// applyEntry escribe el registro en su archivo; Delete además marca el Status del registro eliminado.
func (s *Store) applyEntry(e entry) error {
	var hdr [recordHeader]byte
	encodeHeader(hdr[:], e.rec, e.data)
	path := s.pathOf(e.ref)
	f, err := s.file(path, true)
	if err != nil {
		return err
	}
	if err := writeRecord(f, int64(e.ref.Offset), hdr[:], e.data); err != nil {
		return err
	}
	s.markDirty(path)
	if e.rec.Kind == KindDelete && e.old.File == FileSegment {
		return s.markDeleted(e.old)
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
}

// settle hace el fsync de los .segment, los .recycle, el .ref y los índices escritos y borra los .wal que cubrían.
func (s *Store) settle() error {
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
	if err := s.syncIndexes(); err != nil {
		return err
	}
	for _, b := range s.wals {
		if err := os.Remove(s.paths.wal(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	s.wals = s.wals[:0]
	return nil
}

// pathOf es el archivo donde está el registro de un Ref.
func (s *Store) pathOf(ref Ref) string {
	if ref.File == FileRecycle {
		return s.paths.recycle(ref.Segment)
	}
	return s.paths.segment(ref.Segment)
}

// recover rehace al abrir los .wal que quedaron, en orden de lote, descarta el roto (un lote que nunca se confirmó),
// asegura los archivos y borra los .wal.
func (s *Store) recover() error {
	batches, err := s.paths.numbers(walDir, extWal)
	if err != nil {
		return err
	}
	for _, b := range batches {
		if err := s.replay(s.paths.wal(b)); err != nil {
			return err
		}
		s.st.Batch = max(s.st.Batch, b)
	}
	segs, err := s.paths.numbers(dataDir, extSegment)
	if err != nil {
		return err
	}
	if len(batches) > 0 { // rehacer pudo escribir más allá del final o en un archivo nuevo
		if err := s.current(segs); err != nil {
			return err
		}
	}
	s.wals = append(s.wals[:0], batches...)
	if err := s.settle(); err != nil {
		return err
	}
	return s.walDir.Sync()
}

// replay rehace un lote: cada Insert y Update en su lugar del .segment, cada Delete al final del .recycle, y sus
// Ref. Rehacerlo dos veces deja lo mismo. Un .wal roto no se aplica.
func (s *Store) replay(path string) error {
	buf, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	head, ok := decodeWalHead(buf)
	if !ok {
		return nil
	}
	chunk := make([]entry, 0, head.Count)
	at := head.size()
	for len(chunk) < int(head.Count) {
		rec, ok := decodeHeader(buf[min(at, int64(len(buf))):])
		end := at + recordHeader + int64(rec.Length)
		if !ok || end > int64(len(buf)) || checksum(buf[at+recordHeader:end]) != rec.DataCRC {
			return nil
		}
		chunk = append(chunk, entry{rec: rec, data: buf[at+recordHeader : end]})
		at = end
	}
	prevs := readTrailer(buf, at, len(chunk))
	off := head.Offset
	if !head.legacy { // los Delete van donde los puso el líder: place repite sus pasos desde el mismo punto
		s.st.Recycle, s.st.RecycleEnd = head.Recycle, head.RecOffset
	}
	for i := range chunk {
		e := &chunk[i]
		s.st.NextID.Store(max(s.st.NextID.Load(), uint64(e.rec.ID)+1))
		s.st.NextOp = max(s.st.NextOp, e.rec.Op)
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
	return s.replayIndexes(chunk, prevs)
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
