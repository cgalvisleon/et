package jstore

import "errors"

// submit pone un comando del store (y sus partes) en el lote de su writer: el propio o el del motor; def = diferido.
func (s *Store) submit(cmd *command, def bool) error {
	if s.closed.Load() {
		return ErrClosed
	}
	cmd.s, cmd.deferred = s, def
	for _, part := range cmd.group {
		part.s = s
	}
	return s.w.submit(cmd)
}

// insert guarda data con el id siguiente del contador atómico; los valores indexados se sacan aquí, fuera del lote.
func (s *Store) insert(data any, def bool) (ID, error) {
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
	return id, s.submit(cmd, def)
}

/**
* update escribe una versión nueva de un id. Update es ciego: no mira si existe, solo que ya se haya entregado;
* UpdateIf (strict) exige el id activo y, con ifOp, que su Op vigente sea ese.
* @param id ID
* @param data any
* @param ifOp uint64: el Op que se espera (0 = no revisar)
* @param strict bool: exigir el id activo
* @param def bool: diferido (no espera el fsync)
* @return error: ErrNotFound, ErrConflict
**/
func (s *Store) update(id ID, data any, ifOp uint64, strict, def bool) error {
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
	cmd := &command{kind: KindUpdate, id: id, data: b, ifOp: ifOp, strict: strict || ifOp != 0}
	values, err := s.prepare(cmd, data)
	if err != nil {
		return err
	}
	cmd.keys = keysWith(values, id)
	s.readOld(cmd)
	return s.submit(cmd, def)
}

// delete copia el registro del id al .recycle y lo marca eliminado; ErrNotFound si no está activo y, con ifOp,
// ErrConflict si su Op vigente es otro.
func (s *Store) delete(id ID, ifOp uint64, def bool) error {
	if uint64(id) >= s.st.NextID.Load() {
		return ErrNotFound
	}
	cmd := &command{kind: KindDelete, id: id, ifOp: ifOp}
	s.prepare(cmd, nil)
	s.readOld(cmd)
	return s.submit(cmd, def)
}

/**
* insertMany guarda varios registros en un solo comando: un lote, un .wal y un fsync; todo o nada. Codifica y saca los
* valores indexados aquí, y rechaza antes de tomar ids lo que no cabe o choca dentro de la misma llamada.
* @param datas []any: como en Insert
* @param def bool: diferido (no espera el fsync)
* @return []ID, error: los ids, consecutivos y en el orden de datas
**/
func (s *Store) insertMany(datas []any, def bool) ([]ID, error) {
	if len(datas) == 0 {
		return nil, nil
	}
	if len(datas) > MaxCount {
		return nil, ErrCount
	}
	parts := make([]*command, len(datas))
	values := make([][][]byte, len(datas))
	var total int64
	for i, data := range datas {
		b, err := toBytes(data)
		if err != nil {
			return nil, err
		}
		if total += size(b); total > s.segSize {
			return nil, ErrTooLarge
		}
		parts[i] = &command{kind: KindInsert, data: b}
		if values[i], err = s.prepare(parts[i], data); err != nil {
			return nil, err
		}
	}
	if err := uniqueWithin(parts, values); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, ErrClosed
	}
	n := uint64(len(datas))
	first := ID(s.st.NextID.Add(n) - n)
	if first+ID(n) > maxID {
		return nil, ErrID
	}
	ids := make([]ID, len(datas))
	for i, part := range parts {
		ids[i] = first + ID(i)
		part.id, part.keys = ids[i], keysWith(values[i], ids[i])
	}
	if err := s.submit(&command{kind: KindInsert, group: parts}, def); err != nil {
		var oe *OpError
		if errors.As(err, &oe) {
			err = oe.Err // InsertMany responde el error tal cual, sin la posición
		}
		return nil, err
	}
	return ids, nil
}

// uniqueWithin responde ErrDuplicate si dos registros de un mismo InsertMany tienen el mismo valor en un índice único.
func uniqueWithin(parts []*command, values [][][]byte) error {
	set := parts[0].set
	for i, ix := range set.list {
		if !ix.def.Unique {
			continue
		}
		seen := map[string]bool{}
		for k, part := range parts {
			if part.set != set {
				continue // los índices cambiaron entre registros: lo revisa el líder
			}
			v := keyAt(values[k], i)
			if v == nil || hasNull(v) {
				continue
			}
			if seen[string(v)] {
				return ErrDuplicate
			}
			seen[string(v)] = true
		}
	}
	return nil
}

// Ops es el rango de Op que tomó un comando: First..Last, seguidos y en el orden de sus ops (cada op toma uno, también
// las de IndexRaw). Cero si no escribió nada.
type Ops struct {
	First uint64
	Last  uint64
}

// BatchOp es una op de un Batch.
type BatchOp struct {
	Kind  uint8  // KindInsert, KindUpdate, KindDelete, KindIndexPut o KindIndexDel
	ID    ID     // Update, Delete, IndexPut e IndexDel: el id (Insert lo ignora: el id lo da el Store)
	Data  any    // Insert y Update: como en Insert
	IfOp  uint64 // Update y Delete: el Op vigente que se espera (Record.Op; 0 = no revisar)
	Index string // IndexPut e IndexDel: el IndexRaw
	Key   []byte // IndexPut e IndexDel: la clave (MaxRawSize con Value)
	Value []byte // IndexPut: el valor de la entrada (nil = sin valor)
	Of    int    // IndexPut e IndexDel: si > 0, el id es el que el Batch le da al Insert de ops[Of-1] (ID no se usa)
}

// checkOf revisa que el Of de una op de IndexRaw apunte a un Insert del Batch.
func checkOf(of int, kindAt func(int) uint8, n int) error {
	if of < 0 || of > n || of > 0 && kindAt(of-1) != KindInsert {
		return ErrOpOf
	}
	return nil
}

/**
* batch escribe varias ops en un solo comando: un lote, un .wal y un fsync; todo o nada. Quien llama codifica, saca
* los valores indexados, lee el registro vigente de cada Update y Delete y toma los ids de los Insert; el líder revisa,
* bajo writeMu y antes de dar Op, que cada Update y Delete encuentre su id activo con el Op esperado y que ningún valor
* único choque (contra lo guardado, otro comando del lote u otra op del Batch).
* @param ops []BatchOp: a lo más MaxCount, cada id de Update o Delete una sola vez
* @param def bool: diferido (no espera el fsync)
* @return []ID, Ops, error: los ids de los Insert en el orden de ops, los Op que tomó; *OpError con la posición de la
* op que falló
**/
func (s *Store) batch(ops []BatchOp, def bool) ([]ID, Ops, error) {
	if len(ops) == 0 {
		return nil, Ops{}, nil
	}
	if len(ops) > MaxCount {
		return nil, Ops{}, ErrCount
	}
	parts := make([]*command, len(ops))
	values := make([][][]byte, len(ops))
	seen := map[ID]bool{}
	next := s.st.NextID.Load()
	inserts := 0
	var total int64
	kindAt := func(j int) uint8 { return ops[j].Kind }
	for i, op := range ops {
		part, vals, err := s.batchPart(op, next)
		if err == nil && isRaw(op.Kind) {
			err = checkOf(op.Of, kindAt, len(ops))
		}
		if err != nil {
			return nil, Ops{}, &OpError{Index: i, Err: err}
		}
		if isRaw(op.Kind) {
			parts[i] = part
			continue
		}
		if op.Kind == KindInsert {
			inserts++
		} else if seen[op.ID] {
			return nil, Ops{}, &OpError{Index: i, Err: ErrRepeated}
		} else {
			seen[op.ID] = true
		}
		if op.Kind != KindDelete {
			if total += size(part.data); total > s.segSize {
				return nil, Ops{}, &OpError{Index: i, Err: ErrTooLarge}
			}
		}
		parts[i], values[i] = part, vals
	}
	if s.closed.Load() {
		return nil, Ops{}, ErrClosed
	}
	n := uint64(inserts)
	first := ID(s.st.NextID.Add(n) - n)
	if first+ID(n) > maxID {
		return nil, Ops{}, ErrID
	}
	ids := make([]ID, 0, inserts)
	for i, part := range parts {
		if part.kind == KindInsert {
			part.id = first + ID(len(ids))
			ids = append(ids, part.id)
		}
		if part.kind != KindDelete && !isRaw(part.kind) {
			part.keys = keysWith(values[i], part.id)
		}
	}
	resolveOf(parts, func(i int) int { return ops[i].Of })
	group := &command{group: parts}
	if err := s.submit(group, def); err != nil {
		return nil, Ops{}, err
	}
	return ids, group.ops, nil
}

// resolveOf da a cada op de IndexRaw con Of el id del Insert al que apunta (ya con su id).
func resolveOf(parts []*command, of func(int) int) {
	for i, part := range parts {
		if o := of(i); isRaw(part.kind) && o > 0 {
			part.id = parts[o-1].id
		}
	}
}

/**
* batchPart arma el comando de una op de un Batch en la goroutine de quien llama.
* @param op BatchOp
* @param next uint64: el NextID al empezar (un id de Update o Delete debe ser menor)
* @return *command, [][]byte, error: el comando sin id (Insert), sus valores indexados; ErrOpKind, ErrNotFound,
* ErrTooLarge, el de json.Marshal; en una op de IndexRaw ErrIndexNotFound o ErrIndexKind
**/
func (s *Store) batchPart(op BatchOp, next uint64) (*command, [][]byte, error) {
	cmd := &command{kind: op.Kind}
	switch op.Kind {
	case KindIndexPut, KindIndexDel:
		cmd, err := s.rawCommand(op.Kind, op.Index, op.Key, op.ID, op.Value)
		return cmd, nil, err
	case KindInsert:
	case KindUpdate, KindDelete:
		if uint64(op.ID) >= next {
			return nil, nil, ErrNotFound
		}
		cmd.id, cmd.ifOp, cmd.strict = op.ID, op.IfOp, true
	default:
		return nil, nil, ErrOpKind
	}
	var data any
	if op.Kind != KindDelete {
		b, err := toBytes(op.Data)
		if err != nil {
			return nil, nil, err
		}
		if size(b) > s.segSize {
			return nil, nil, ErrTooLarge
		}
		cmd.data, data = b, op.Data
	}
	values, err := s.prepare(cmd, data)
	if err != nil {
		return nil, nil, err
	}
	if op.Kind != KindInsert {
		s.readOld(cmd)
	}
	return cmd, values, nil
}
