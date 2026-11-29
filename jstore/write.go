package jstore

import "encoding/json"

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

// insert anexa un registro nuevo con el próximo id del bloque del nodo (ciego).
func (s *Store) insert(data any) (ID, error) {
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

// update anexa una versión nueva de id (ciego); un eliminado vuelve a quedar activo.
func (s *Store) update(id ID, data any) error {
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

// delete anexa la lápida de id (ciego); la cola cambia solo el byte Status de su entrada.
func (s *Store) delete(id ID) error {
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
