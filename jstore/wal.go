package jstore

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// command es un Insert, Update o Delete en curso: vive lo que dura la llamada.
type command struct {
	kind    uint8
	id      ID
	data    []byte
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

// apply resuelve el lote en orden de Op y lo escribe en tramos: un tramo cabe en un .segment, uno por .wal.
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
	start := s.st.SegmentEnd
	for _, cmd := range batch {
		e, err := s.plan(cmd, touched, bx)
		if err != nil {
			cmd.err = err
			continue
		}
		if e.rec.Kind != KindDelete && s.st.SegmentEnd > 0 && s.st.SegmentEnd+size(e.data) > s.segSize {
			if err := s.flush(chunk, start); err != nil {
				s.fail(batch, err)
				return
			}
			chunk, start = chunk[:0], 0
			s.st.Segment, s.st.SegmentEnd = s.st.Segment+1, 0
		}
		s.place(&e)
		touched[e.rec.ID] = e
		chunk = append(chunk, e)
	}
	if err := s.flush(chunk, start); err != nil {
		s.fail(batch, err)
	}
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
	s.st.NextOp++
	e.rec = record{Op: s.st.NextOp, ID: cmd.id, Version: s.version, Kind: cmd.kind}
	if cmd.kind == KindDelete {
		e.rec.Status = Deleted
	}
	return e, nil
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

// flush escribe un tramo: reserva ids y Op, su .wal con un fsync, los .segment y .recycle y los Ref.
func (s *Store) flush(chunk []entry, start int64) error {
	if len(chunk) == 0 {
		return nil
	}
	if err := s.reserve(s.st.NextID.Load(), s.st.NextOp+1); err != nil {
		return err
	}
	s.st.Batch++
	head := walHead{Batch: s.st.Batch, FirstOp: chunk[0].rec.Op, Count: uint32(len(chunk)), Segment: s.st.Segment, Offset: start}
	if err := s.writeWal(head, chunk); err != nil {
		return err
	}
	for _, e := range chunk {
		if err := s.applyEntry(e); err != nil {
			return err
		}
	}
	if err := s.writeRefs(chunk); err != nil {
		return err
	}
	if err := s.applyIndexes(chunk); err != nil {
		return err
	}
	s.wals = append(s.wals, head.Batch)
	if len(s.wals) < syncEvery {
		return nil
	}
	return s.settle()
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
	if len(segs) > 0 && uint32(segs[len(segs)-1]) != s.st.Segment {
		s.st.Segment = uint32(segs[len(segs)-1])
		if s.st.SegmentEnd, err = s.end(s.paths.segment(s.st.Segment)); err != nil {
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
	at := int64(walHeader)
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
	for i := range chunk {
		e := &chunk[i]
		s.st.NextID.Store(max(s.st.NextID.Load(), uint64(e.rec.ID)+1))
		s.st.NextOp = max(s.st.NextOp, e.rec.Op)
		e.ref = Ref{Version: e.rec.Version, Length: e.rec.Length, CRC: e.rec.DataCRC, Status: e.rec.Status}
		if e.rec.Kind != KindDelete {
			e.ref.File, e.ref.Segment, e.ref.Offset = FileSegment, head.Segment, uint32(off)
			off += size(e.data)
		} else if done, err := s.replayDelete(e); err != nil || done {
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

// replayDelete prepara un Delete rehecho; done es true si ya estaba aplicado (su Ref apunta a su copia).
func (s *Store) replayDelete(e *entry) (bool, error) {
	ref, err := s.refs.one(e.rec.ID)
	if err != nil {
		return false, err
	}
	if ref.File == FileRecycle {
		if rec, _, err := s.readAt(ref); err == nil && rec.Op == e.rec.Op {
			return true, nil
		}
	}
	e.old = ref
	s.place(e)
	return false, nil
}
