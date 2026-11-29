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

// read recorre los registros activos desde el id 0 en tramos de ReadPage, salta los primeros offset (solo leyendo
// refs, sin leer sus datos) y devuelve hasta rows (0 = sin tope), sin pasar del id stop (0 = hasta el último bloque).
func (s *Store) read(offset, rows int, stop ID) ([]Record, error) {
	if offset < 0 || rows < 0 {
		return nil, ErrCount
	}
	if s.isClosed() {
		return nil, ErrClosed
	}
	if err := s.refreshStates(); err != nil {
		return nil, err
	}
	end := blockStart(s.nextState.Load())
	if stop > 0 {
		end = min(end, stop)
	}
	chunk := ID(max(1, min(MaxCount, s.opts.ReadPage/EntrySize)))
	out := []Record{}
	for cur := ID(0); cur < end; cur += chunk {
		done, err := s.readChunk(cur, int(min(chunk, end-cur)), &offset, rows, &out)
		if err != nil || done {
			return out, err
		}
	}
	return out, nil
}

// readChunk agrega a out los activos de n ids desde id, después de saltar los que quedan de offset; true si ya hay rows.
func (s *Store) readChunk(id ID, n int, offset *int, rows int, out *[]Record) (bool, error) {
	s.viewMu.RLock()
	defer s.viewMu.RUnlock()
	refs, err := s.refsOf(id, n)
	if err != nil {
		return false, err
	}
	for i, ref := range refs {
		if ref.File == FileNone || ref.Status != Active {
			continue
		}
		if *offset > 0 {
			*offset--
			continue
		}
		data, err := s.readData(id+ID(i), ref)
		if err != nil {
			return false, err
		}
		*out = append(*out, Record{ID: id + ID(i), Version: ref.Version, Status: ref.Status, Data: data})
		if rows > 0 && len(*out) == rows {
			return true, nil
		}
	}
	return false, nil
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
