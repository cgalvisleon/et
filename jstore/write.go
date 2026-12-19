package jstore

// insert guarda data con el id siguiente del contador atómico; los valores indexados se sacan aquí, fuera del lote.
func (s *Store) insert(data any) (ID, error) {
	b, err := toBytes(data)
	if err != nil {
		return 0, err
	}
	if size(b) > s.segSize {
		return 0, ErrTooLarge
	}
	cmd := &command{kind: KindInsert, data: b}
	values, err := s.prepare(cmd, data)
	if err != nil {
		return 0, err
	}
	if s.closed.Load() {
		return 0, ErrClosed
	}
	id := ID(s.st.NextID.Add(1) - 1)
	if id >= maxID {
		return 0, ErrID
	}
	cmd.id, cmd.keys = id, keysWith(values, id)
	return id, s.submit(cmd)
}

// update escribe una versión nueva de un id, a ciegas: no mira si existe, solo que ya se haya entregado.
func (s *Store) update(id ID, data any) error {
	b, err := toBytes(data)
	if err != nil {
		return err
	}
	if size(b) > s.segSize {
		return ErrTooLarge
	}
	if uint64(id) >= s.st.NextID.Load() {
		return ErrNotFound
	}
	cmd := &command{kind: KindUpdate, id: id, data: b}
	values, err := s.prepare(cmd, data)
	if err != nil {
		return err
	}
	cmd.keys = keysWith(values, id)
	s.readOld(cmd)
	return s.submit(cmd)
}

// delete copia el registro del id al .recycle y lo marca eliminado; ErrNotFound si no está activo.
func (s *Store) delete(id ID) error {
	if uint64(id) >= s.st.NextID.Load() {
		return ErrNotFound
	}
	cmd := &command{kind: KindDelete, id: id}
	s.prepare(cmd, nil)
	s.readOld(cmd)
	return s.submit(cmd)
}
