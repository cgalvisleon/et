package jstore

// insert guarda data con el id siguiente del contador atómico.
func (s *Store) insert(data any) (ID, error) {
	b, err := toBytes(data)
	if err != nil {
		return 0, err
	}
	if size(b) > s.segSize {
		return 0, ErrTooLarge
	}
	if s.closed.Load() {
		return 0, ErrClosed
	}
	id := ID(s.st.NextID.Add(1) - 1)
	if id >= maxID {
		return 0, ErrID
	}
	return id, s.submit(&command{kind: KindInsert, id: id, data: b})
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
	return s.submit(&command{kind: KindUpdate, id: id, data: b})
}

// delete copia el registro del id al .recycle y lo marca eliminado; ErrNotFound si no está activo.
func (s *Store) delete(id ID) error {
	if uint64(id) >= s.st.NextID.Load() {
		return ErrNotFound
	}
	return s.submit(&command{kind: KindDelete, id: id})
}
