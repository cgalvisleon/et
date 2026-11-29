package jstore

import "sort"

// change es lo que una operación ya durable en el segmento le hace a la entrada de su id, mientras espera en la cola:
// un Ref completo (Insert, Update, copias de Compact) o solo el Status (Delete, Restore).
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
