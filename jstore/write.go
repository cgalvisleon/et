package jstore

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
)

/**
* toBytes convierte data en los bytes que se guardan: []byte (o json.RawMessage) tal cual, string como texto, nil vacío
* y cualquier otro valor como JSON.
* @param data any
* @return []byte, error: el de json.Marshal si el valor no se puede codificar
**/
func toBytes(data any) ([]byte, error) {
	switch v := data.(type) {
	case nil:
		return nil, nil
	case []byte:
		return v, nil
	case json.RawMessage:
		return v, nil
	case string:
		return []byte(v), nil
	}
	return json.Marshal(data)
}

// put anexa un registro nuevo con el próximo id del bloque del nodo (ciego).
func (s *Store) put(data any) (ID, error) {
	bt, err := toBytes(data)
	if err != nil {
		return 0, err
	}
	rec, err := s.commit(func() (record, []byte, error) {
		id, err := s.nextIDLocked()
		return record{ID: id, Version: s.opts.Version, Status: Active, Kind: KindData}, bt, err
	})
	return rec.ID, err
}

// set anexa una versión nueva de id (ciego); un eliminado vuelve a quedar activo.
func (s *Store) set(id ID, data any) error {
	bt, err := toBytes(data)
	if err != nil {
		return err
	}
	_, err = s.commit(func() (record, []byte, error) {
		err := s.usedLocked(id)
		return record{ID: id, Version: s.opts.Version, Status: Active, Kind: KindData}, bt, err
	})
	return err
}

// remove anexa la lápida de id (ciego); la cola cambia solo el byte Status de su entrada.
func (s *Store) remove(id ID) error {
	_, err := s.commit(func() (record, []byte, error) {
		err := s.usedLocked(id)
		return record{ID: id, Version: s.opts.Version, Status: Deleted, Kind: KindDelete}, nil, err
	})
	return err
}

// restore anexa la marca de restauración de id; antes lee su entrada para no restaurar algo que ya no existe.
func (s *Store) restore(id ID) error {
	_, err := s.commit(func() (record, []byte, error) {
		if err := s.usedLocked(id); err != nil {
			return record{}, nil, err
		}
		s.viewMu.RLock()
		refs, err := s.refsOf(id, 1)
		s.viewMu.RUnlock()
		if err != nil {
			return record{}, nil, err
		}
		switch {
		case refs[0].File == FileNone:
			return record{}, nil, ErrNotFound
		case refs[0].Status == Active:
			return record{}, nil, errNoop
		}
		return record{ID: id, Version: s.opts.Version, Status: Active, Kind: KindRestore}, nil, nil
	})
	if err == errNoop {
		return nil
	}
	return err
}

// nextIDLocked da el próximo id del bloque actual; al llenarse pasa al de reserva, y al 90 % pide la reserva en
// segundo plano.
func (s *Store) nextIDLocked() (ID, error) {
	if s.ns.State == noBlock || s.ns.NextID >= blockStart(s.ns.State)+blockSize {
		if err := s.switchBlockLocked(); err != nil {
			return 0, err
		}
	}
	id := s.ns.NextID
	s.ns.NextID++
	used := s.ns.NextID - blockStart(s.ns.State)
	if s.ns.Spare == noBlock && !s.reserving && !s.closed && used*10 >= blockSize*9 {
		s.reserving = true
		s.bg.Add(1)
		go s.reserve()
	}
	return id, nil
}

// switchBlockLocked deja lleno el bloque actual y sigue con la reserva (o registra uno si no hay).
func (s *Store) switchBlockLocked() error {
	k := s.ns.Spare
	if k == noBlock {
		var err error
		if k, err = s.states.allocate(s.opts.Node); err != nil {
			return err
		}
		s.noteBlock(k)
	}
	s.markFull(s.ns.State)
	s.ns.State, s.ns.Spare, s.ns.NextID = k, noBlock, blockStart(k)
	s.own[k] = stateOpen
	return nil
}

// reserve registra el bloque de reserva del nodo; si mientras tanto ya se registró uno, este queda como hueco.
func (s *Store) reserve() {
	defer s.bg.Done()
	k, err := s.states.allocate(s.opts.Node)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserving = false
	if err != nil {
		return
	}
	s.noteBlock(k)
	if s.ns.Spare == noBlock {
		s.ns.Spare = k
		s.own[k] = stateOpen
	}
}

// noteBlock sube NextState hasta incluir el bloque k.
func (s *Store) noteBlock(k uint32) {
	for {
		n := s.nextState.Load()
		if k < n || s.nextState.CompareAndSwap(n, k+1) {
			return
		}
	}
}

// usedLocked dice si id es un id usado de un bloque de este nodo, sin leer el disco: ErrNotOwner si el bloque es de
// otro nodo, ErrNotFound si está fuera de lo usado.
func (s *Store) usedLocked(id ID) error {
	if id > maxID {
		return ErrID
	}
	k := blockOf(id)
	st, mine := s.own[k]
	switch {
	case !mine:
		b, found, err := s.states.read(k)
		if err != nil {
			return err
		}
		if found && b.Node != s.opts.Node {
			return ErrNotOwner
		}
		return ErrNotFound
	case k == s.ns.State:
		if id >= s.ns.NextID {
			return ErrNotFound
		}
	case st == stateOpen:
		return ErrNotFound
	}
	return nil
}

// commit registra una operación en el segmento activo, espera el fsync de su grupo y encola su cambio.
func (s *Store) commit(prepare func() (record, []byte, error)) (record, error) {
	s.mu.Lock()
	if err := s.usable(); err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	rec, data, err := prepare()
	if err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	key, off, err := s.appendLocked(&rec, data)
	if err != nil {
		s.mu.Unlock()
		return record{}, err
	}
	target := s.written
	s.qmu.Lock()
	s.inflight++
	s.qmu.Unlock()
	s.mu.Unlock()

	err = s.waitSync(target)
	if err == nil {
		s.enqueue(rec.ID, changeOf(rec, key, off))
	}
	s.qmu.Lock()
	s.inflight--
	if s.inflight == 0 {
		s.idle.Broadcast()
	}
	s.qmu.Unlock()
	if err != nil {
		return record{}, err
	}
	s.maintain()
	return rec, nil
}

// appendLocked anexa un registro al segmento activo con el próximo LSN del nodo (rota el segmento si no cabe).
func (s *Store) appendLocked(rec *record, data []byte) (fileKey, int64, error) {
	size := int64(recordHeader + len(data))
	if size > s.opts.SegmentSize-fileHeader {
		return fileKey{}, 0, ErrTooLarge
	}
	rec.LSN = s.ns.NextLSN
	s.ns.NextLSN++
	rec.Node = s.opts.Node
	buf := encodeRecord(*rec, data)
	rec.Length, rec.DataCRC = uint32(len(data)), checksum(data)
	if s.segEnd+size > s.opts.SegmentSize {
		if err := s.rotateLocked(); err != nil {
			return fileKey{}, 0, err
		}
	}
	off := s.segEnd
	s.posMu.Lock()
	if len(s.pend) == 0 {
		s.pendOff = off
	}
	s.pend = append(s.pend, buf...)
	full := len(s.pend) >= pendMax
	s.segEnd += size
	s.written += size
	s.posMu.Unlock()
	if full {
		// Solo pasa si un fsync tarda o en Compact: el búfer no crece sin tope.
		if err := s.lead(false); err != nil {
			return fileKey{}, 0, err
		}
	}
	return fileKey{node: s.opts.Node, num: s.ns.Segment}, off, nil
}

// rotateLocked sella el segmento activo (lo escribe y hace fsync) y abre el siguiente.
func (s *Store) rotateLocked() error {
	if err := s.syncSegment(); err != nil {
		return err
	}
	if err := s.newSegment(s.ns.Segment + 1); err != nil {
		s.fail(err)
		return err
	}
	return nil
}

// newSegment crea el segmento num del nodo y lo deja activo.
func (s *Store) newSegment(num uint32) error {
	f, err := s.createFile(fileKey{node: s.opts.Node, num: num})
	if err != nil {
		return err
	}
	s.posMu.Lock()
	s.seg, s.segEnd = f, fileHeader
	s.posMu.Unlock()
	s.ns.Segment = num
	return nil
}

// pendMax es el tamaño del búfer de anexados a partir del cual se escribe sin esperar al próximo fsync.
const pendMax = 1 << 20

// waitSync espera a que lo anexado hasta target sea durable: el primero que llega es el líder, escribe en el segmento
// todo lo anexado hasta ahí y hace un fsync que cubre a todos (group commit). El pwrite y el fsync corren sin mu ni
// syncMu: mientras duran, los demás siguen anexando al búfer, y al terminar el líder despierta a todos los que cubrió.
// Un segmento sellado ya hizo su fsync al rotar.
func (s *Store) waitSync(target int64) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	for s.synced < target {
		if f := s.failed.Load(); f != nil {
			return fmt.Errorf("%w: %v", ErrFailed, f.err)
		}
		if s.syncing {
			s.syncDone.Wait()
			continue
		}
		if err := s.leadLocked(true); err != nil {
			return err
		}
	}
	return nil
}

// syncSegment escribe lo anexado y hace fsync del segmento activo; lo usan la rotación, el checkpoint y Compact.
func (s *Store) syncSegment() error {
	return s.lead(true)
}

// lead espera el turno de líder y escribe lo anexado (con fsync si fsync es true).
func (s *Store) lead(fsync bool) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	for s.syncing {
		s.syncDone.Wait()
	}
	return s.leadLocked(fsync)
}

// leadLocked toma el turno de líder: suelta syncMu, escribe lo anexado y hace fsync si fsync es true, y vuelve a
// tomarlo para publicar synced y despertar a los que esperan. Quien llama tiene syncMu y nadie más es líder.
func (s *Store) leadLocked(fsync bool) error {
	s.syncing = true
	s.syncMu.Unlock()
	f, upto, err := s.writePending()
	if err == nil && fsync {
		if err = f.Sync(); err != nil {
			s.fail(err)
		}
	}
	s.syncMu.Lock()
	s.syncing = false
	if err == nil && fsync {
		s.synced = upto
	}
	s.syncDone.Broadcast()
	return err
}

// writePending saca el búfer de anexados y lo escribe en su segmento con un pwrite; solo lo llama el líder, para que
// ningún fsync empiece antes de que termine este pwrite.
// @return el segmento, hasta dónde llega lo anexado (written) y el error
func (s *Store) writePending() (*os.File, int64, error) {
	s.posMu.Lock()
	f, buf, off, upto := s.seg, s.pend, s.pendOff, s.written
	s.pend = nil
	s.posMu.Unlock()
	if len(buf) > 0 {
		if _, err := f.WriteAt(buf, off); err != nil {
			s.fail(err)
			return f, upto, err
		}
	}
	return f, upto, nil
}

// maintain ejecuta la cola si llegó a su tope y hace un checkpoint cada CheckpointBytes de segmento.
func (s *Store) maintain() {
	if s.queued() >= s.opts.QueueMax {
		s.flush()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.written-s.ckptAt >= s.opts.CheckpointBytes {
		s.checkpointLocked()
	}
}

// waitIdle espera a que no quede ninguna operación entre su escritura y su encolado.
func (s *Store) waitIdle() {
	s.qmu.Lock()
	for s.inflight > 0 {
		s.idle.Wait()
	}
	s.qmu.Unlock()
}

// change es lo que una operación ya durable en el segmento le hace a la entrada de su id, mientras espera en la cola:
// un Ref completo (Put, Set, copias de Compact) o solo el Status (Remove, Restore).
type change struct {
	lsn    uint64
	full   bool
	ref    Ref
	status int8
}

// changeOf da el cambio de un registro escrito en el archivo key, en off.
func changeOf(rec record, key fileKey, off int64) change {
	switch rec.Kind {
	case KindDelete:
		return change{lsn: rec.LSN, status: Deleted}
	case KindRestore:
		return change{lsn: rec.LSN, status: Active}
	}
	file := FileSegment
	if key.backup {
		file = FileBackup
	}
	return change{lsn: rec.LSN, full: true, ref: Ref{
		Version: rec.Version,
		Segment: key.num,
		Offset:  uint32(off),
		Length:  rec.Length,
		CRC:     rec.DataCRC,
		Node:    rec.Node,
		Status:  rec.Status,
		File:    file,
	}}
}

// merge junta dos cambios del mismo id: gana el de LSN mayor; un cambio solo de Status se aplica sobre un Ref completo
// más viejo.
func merge(a, b change) change {
	if b.lsn < a.lsn {
		a, b = b, a
	}
	if b.full || !a.full {
		return b
	}
	a.ref.Status = b.status
	a.lsn = b.lsn
	return a
}

// apply aplica el cambio sobre el Ref que dice refs; un cambio de Status sobre un hueco lo deja hueco.
func (c change) apply(ref Ref) Ref {
	if c.full {
		return c.ref
	}
	if ref.File != FileNone {
		ref.Status = c.status
	}
	return ref
}

// enqueue agrega un cambio a la cola, juntándolo con el que ya hubiera para su id.
func (s *Store) enqueue(id ID, c change) {
	s.qmu.Lock()
	if old, ok := s.queue[id]; ok {
		c = merge(old, c)
	}
	s.queue[id] = c
	s.qmu.Unlock()
}

// queued da cuántos ids esperan en la cola.
func (s *Store) queued() int {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	return len(s.queue)
}

// flush ejecuta la cola en lote sobre refs, ordenada por id: un pwrite por tramo de ids continuos (hasta WritePage) y
// un pwrite de 1 B por cambio de Status; sin fsync (refs se puede rehacer desde el segmento). Mientras escribe, las
// lecturas esperan (viewMu), así nunca mezclan la cola con un refs a medio escribir.
func (s *Store) flush() error {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	s.qmu.Lock()
	batch := s.queue
	s.queue = map[ID]change{}
	s.qmu.Unlock()
	if err := s.applyChanges(batch); err != nil {
		s.fail(err)
		return err
	}
	return nil
}

// applyChanges escribe un lote de cambios en refs.
func (s *Store) applyChanges(batch map[ID]change) error {
	ids := make([]ID, 0, len(batch))
	for id := range batch {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	maxRun := max(1, min(MaxCount, s.opts.WritePage/EntrySize))
	var start ID
	run := []Ref{}
	emit := func() error {
		if len(run) == 0 {
			return nil
		}
		err := s.refs.write(start, run)
		run = run[:0]
		return err
	}
	for _, id := range ids {
		c := batch[id]
		if !c.full {
			if err := emit(); err != nil {
				return err
			}
			if err := s.refs.writeStatus(id, c.status); err != nil {
				return err
			}
			continue
		}
		if len(run) > 0 && start+ID(len(run)) == id && len(run) < maxRun {
			run = append(run, c.ref)
			continue
		}
		if err := emit(); err != nil {
			return err
		}
		start = id
		run = append(run, c.ref)
	}
	return emit()
}
