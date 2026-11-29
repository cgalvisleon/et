package jstore

import "fmt"

// get lee los n ids seguidos desde id y devuelve los que tienen ese status, con sus datos.
func (s *Store) get(id ID, n int, status int8) ([]Record, error) {
	if n <= 0 || n > MaxCount {
		return nil, ErrCount
	}
	if id > maxID-ID(n) {
		return nil, ErrID
	}
	if s.isClosed() {
		return nil, ErrClosed
	}
	s.viewMu.RLock()
	defer s.viewMu.RUnlock()
	if !s.registered(id) {
		return []Record{}, nil
	}
	refs, err := s.refsOf(id, n)
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for i, ref := range refs {
		if ref.File == FileNone || ref.Status != status {
			continue
		}
		data, err := s.readData(id+ID(i), ref)
		if err != nil {
			return nil, err
		}
		out = append(out, Record{ID: id + ID(i), Version: ref.Version, Status: ref.Status, Data: data})
	}
	return out, nil
}

// read recorre los ids desde offset hasta stop (sin incluirlo) y devuelve hasta rows registros activos; con stop = 0,
// hasta el final del bloque de offset si rows = 0, o hasta el último bloque registrado si no.
func (s *Store) read(offset ID, rows int, stop ID) ([]Record, error) {
	if rows < 0 {
		return nil, ErrCount
	}
	end := stop
	if end == 0 {
		if rows == 0 {
			end = blockStart(blockOf(offset) + 1)
		} else {
			if err := s.refreshStates(); err != nil {
				return nil, err
			}
			end = blockStart(s.nextState.Load())
		}
	}
	end = min(end, maxID)
	chunk := ID(max(1, min(MaxCount, s.opts.ReadPage/EntrySize)))
	out := []Record{}
	for cur := offset; cur < end; cur += chunk {
		recs, err := s.get(cur, int(min(chunk, end-cur)), Active)
		if err != nil {
			return nil, err
		}
		for _, rec := range recs {
			out = append(out, rec)
			if rows > 0 && len(out) == rows {
				return out, nil
			}
		}
	}
	return out, nil
}

// registered dice si el bloque de id está registrado (relee states solo si parece que no).
func (s *Store) registered(id ID) bool {
	k := blockOf(id)
	if k < s.nextState.Load() {
		return true
	}
	if s.refreshStates() != nil {
		return true
	}
	return k < s.nextState.Load()
}

// refsOf da los Ref vigentes de n ids desde id: un pread de refs y, encima, la cola.
func (s *Store) refsOf(id ID, n int) ([]Ref, error) {
	start, end := spanOf(id, n)
	buf, err := s.refs.readAt(start, end-start)
	if err != nil {
		return nil, err
	}
	out := make([]Ref, n)
	for i := range out {
		if ref, ok := entryAt(buf, offsetOf(id+ID(i))-start); ok {
			out[i] = ref
		}
	}
	s.qmu.Lock()
	for i := range out {
		if c, ok := s.queue[id+ID(i)]; ok {
			out[i] = c.apply(out[i])
		}
	}
	s.qmu.Unlock()
	return out, nil
}

// readData lee el registro de id donde dice su Ref (segmento o backup) y lo verifica.
func (s *Store) readData(id ID, ref Ref) ([]byte, error) {
	k := fileKey{backup: ref.File == FileBackup, node: ref.Node, num: ref.Segment}
	f, err := s.file(k)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, recordHeader+int(ref.Length))
	if _, err := f.ReadAt(buf, int64(ref.Offset)); err != nil {
		return nil, fmt.Errorf("%w: %s en %d: %v", ErrCorrupt, k.name(), ref.Offset, err)
	}
	rec, ok := decodeRecord(buf)
	if !ok || rec.ID != id || rec.Length != ref.Length || checksum(buf[recordHeader:]) != ref.CRC {
		return nil, fmt.Errorf("%w: registro de %d en %s", ErrCorrupt, id, k.name())
	}
	return buf[recordHeader:], nil
}

// isClosed dice si el store ya se cerró.
func (s *Store) isClosed() bool {
	return s.shut.Load()
}
