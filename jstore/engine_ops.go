package jstore

import "errors"

// Comandos y lecturas del motor que cruzan stores: Batch, ReadMany, ReadOps, Retain y Gone.

// storeKey es un id de un store: para ver repetidos en un Engine.Batch.
type storeKey struct {
	s  *Store
	id ID
}

/**
* batch escribe ops de varios stores en un solo comando: un lote, un .wal del motor y un fsync; todo o nada en todos
* los stores, también tras una caída. Quien llama codifica, saca los valores indexados, lee el registro vigente de cada
* Update y Delete y toma los ids de los Insert de cada store; el líder revisa, bajo el turno y antes de dar Op, cada
* condición (id activo, IfOp, únicos) como en Store.Batch.
* @param ops []EngineOp: a lo más MaxCount; cada id de Update o Delete una sola vez por store
* @param def bool: diferido (no espera el fsync)
* @return []ID, error: los ids de los Insert en el orden de ops (consecutivos en cada store); *OpError
**/
func (e *Engine) batch(ops []EngineOp, def bool) ([]ID, Ops, error) {
	if len(ops) == 0 {
		return nil, Ops{}, nil
	}
	if len(ops) > MaxCount {
		return nil, Ops{}, ErrCount
	}
	if e.closed.Load() {
		return nil, Ops{}, ErrClosed
	}
	parts := make([]*command, len(ops))
	values := make([][][]byte, len(ops))
	seen := map[storeKey]bool{}
	next := map[*Store]uint64{}
	inserts := map[*Store]uint64{}
	total := map[*Store]int64{}
	for i, op := range ops {
		s := op.Store
		if s == nil || s.engine != e {
			return nil, Ops{}, &OpError{Index: i, Err: ErrEngine}
		}
		if _, ok := next[s]; !ok {
			next[s] = s.st.NextID.Load()
		}
		part, vals, err := s.batchPart(BatchOp{Kind: op.Kind, ID: op.ID, Data: op.Data, IfOp: op.IfOp, Index: op.Index,
			Key: op.Key, Value: op.Value}, next[s])
		if err == nil && isRaw(op.Kind) {
			err = checkOf(op.Of, func(j int) uint8 { return ops[j].Kind }, len(ops))
		}
		if err != nil {
			return nil, Ops{}, &OpError{Index: i, Err: err}
		}
		part.s = s
		if isRaw(op.Kind) {
			parts[i] = part
			continue
		}
		if k := (storeKey{s, op.ID}); op.Kind == KindInsert {
			inserts[s]++
		} else if seen[k] {
			return nil, Ops{}, &OpError{Index: i, Err: ErrRepeated}
		} else {
			seen[k] = true
		}
		if op.Kind != KindDelete {
			if total[s] += size(part.data); total[s] > s.segSize {
				return nil, Ops{}, &OpError{Index: i, Err: ErrTooLarge}
			}
		}
		parts[i], values[i] = part, vals
	}
	first := map[*Store]ID{}
	for s, n := range inserts {
		first[s] = ID(s.st.NextID.Add(n) - n)
		if first[s]+ID(n) > maxID {
			return nil, Ops{}, ErrID
		}
	}
	ids := []ID{}
	for i, part := range parts {
		if part.kind == KindInsert {
			part.id = first[part.s]
			first[part.s]++
			ids = append(ids, part.id)
		}
		if part.kind != KindDelete && !isRaw(part.kind) {
			part.keys = keysWith(values[i], part.id)
		}
	}
	resolveOf(parts, func(i int) int { return ops[i].Of })
	group := &command{s: parts[0].s, group: parts, deferred: def}
	if err := e.w.submit(group); err != nil {
		return nil, Ops{}, err
	}
	return ids, group.ops, nil
}

/**
* readMany lee ids de varios stores del motor: los Ref de todos dentro de una misma ventana del seqlock del motor, así
* no ve a medias ningún comando (tampoco un Engine.Batch entre stores); los registros después, como Store.ReadMany.
* @param keys []Key: en cualquier orden, con repetidos, a lo más MaxCount
* @return []Record, error: uno por key, en ese orden; el que no está va con Status Deleted y Data nil
**/
func (e *Engine) readMany(keys []Key) ([]Record, error) {
	if e.closed.Load() {
		return nil, ErrClosed
	}
	if len(keys) == 0 {
		return nil, nil
	}
	if len(keys) > MaxCount {
		return nil, ErrCount
	}
	ids := map[*Store][]ID{}
	order := []*Store{}
	for _, k := range keys {
		if k.Store == nil || k.Store.engine != e {
			return nil, ErrEngine
		}
		if _, ok := ids[k.Store]; !ok {
			order = append(order, k.Store)
		}
		ids[k.Store] = append(ids[k.Store], k.ID)
	}
	want := map[*Store][]wanted{}
	refs := func() error {
		for _, s := range order {
			w, err := s.refsOf(ids[s])
			if err != nil {
				return err
			}
			want[s] = w
		}
		return nil
	}
	got, err := e.gatherAll(order, ids, want, refs)
	if err != nil {
		return nil, err
	}
	out := make([]Record, len(keys))
	pos := map[*Store]int{}
	for i, k := range keys {
		out[i] = got[k.Store][pos[k.Store]]
		pos[k.Store]++
	}
	return out, nil
}

// gatherAll lee los Ref de todos los stores con refs dentro del seqlock y trae sus registros; si uno no coincide con
// su Ref (Compact lo movió) repite todo con el seqlock tomado. Da, por store, la respuesta de ReadMany de sus ids.
func (e *Engine) gatherAll(order []*Store, ids map[*Store][]ID, want map[*Store][]wanted, refs func() error) (map[*Store][]Record, error) {
	if err := e.w.gate.stable(refs); err != nil {
		return nil, err
	}
	got, err := gatherStores(order, ids, want, true)
	if !errors.Is(err, errMismatch) {
		return got, err
	}
	e.w.gate.mu.RLock()
	defer e.w.gate.mu.RUnlock()
	if err := refs(); err != nil {
		return nil, err
	}
	return gatherStores(order, ids, want, false)
}

// gatherStores trae los registros de cada store (gather) y arma su respuesta.
func gatherStores(order []*Store, ids map[*Store][]ID, want map[*Store][]wanted, strict bool) (map[*Store][]Record, error) {
	got := map[*Store][]Record{}
	for _, s := range order {
		recs, found, err := s.gather(want[s], manyGap, strict)
		if err != nil {
			return nil, err
		}
		got[s] = answer(ids[s], want[s], recs, found)
	}
	return got, nil
}

/**
* readOps lee los cambios de todos los stores del motor con Op >= from, en orden del Op del motor; cada Change dice
* su store. Nunca corta un comando: si el último cambio lleva More (el comando sigue en el Op siguiente, en ese store
* o en otro), sigue hasta su final aunque pase de limit.
* @param from uint64: el primer Op (0 = desde el principio)
* @param limit int: 1..MaxCount
* @return []Change, uint64, error: next = el Op siguiente al último entregado, o from si no hubo cambios; ErrOpGone si
* from es menor que el Gone del motor
**/
func (e *Engine) readOps(from uint64, limit int) ([]Change, uint64, error) {
	if e.closed.Load() {
		return nil, 0, ErrClosed
	}
	if limit <= 0 || limit > MaxCount {
		return nil, 0, ErrCount
	}
	if from < e.gone() {
		return nil, 0, ErrOpGone
	}
	upto := e.w.published.Load()
	out := []Change{}
	if from > upto {
		return out, from, nil
	}
	stores := e.list()
	merges := make([]*opMerge, len(stores))
	for i, s := range stores {
		merges[i] = s.newMerge(s.ops.lookup(from), from, upto)
	}
	var bytes int64
	for {
		best, err := nextMerge(merges)
		if err != nil {
			if from < e.gone() {
				return nil, 0, ErrOpGone
			}
			return nil, 0, err
		}
		if best < 0 {
			break
		}
		r := merges[best].pop()
		c := r.change(stores[best].paths.model, r.rec.Flags&flagMore != 0)
		out = append(out, c)
		bytes += int64(len(r.data))
		if !c.More && (len(out) >= limit || bytes >= pageBytes) {
			break
		}
	}
	if from < e.gone() { // un Compact subió el piso mientras se leía
		return nil, 0, ErrOpGone
	}
	if len(out) == 0 {
		return out, from, nil
	}
	return out, out[len(out)-1].Op + 1, nil
}

// nextMerge da el flujo (uno por store) cuyo registro siguiente tiene el Op menor; -1 si todos terminaron.
func nextMerge(merges []*opMerge) (int, error) {
	best := -1
	var low uint64
	for i, m := range merges {
		if _, err := m.where(); err != nil {
			return -1, err
		}
		if op, ok := m.head(); ok && (best < 0 || op < low) {
			best, low = i, op
		}
	}
	return best, nil
}

// gone es el Gone del motor: el mayor de sus stores (ReadOps del motor no puede dar los Op menores).
func (e *Engine) gone() uint64 {
	var g uint64
	for _, s := range e.list() {
		g = max(g, s.gone.Load())
	}
	return g
}

/**
* retainOps fija el piso de Retain en todos los stores del motor (y en el engine.state, para los que se abran después).
* @param op uint64: 0 quita el piso
* @return error: ErrOpGone si op ya está por debajo del Gone del motor
**/
func (e *Engine) retainOps(op uint64) error {
	if e.closed.Load() {
		return ErrClosed
	}
	if op != 0 && op < e.gone() {
		return ErrOpGone
	}
	for _, s := range e.list() {
		if err := s.retainOps(op); err != nil {
			return err
		}
	}
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	if e.w.failed != nil {
		return e.w.failed
	}
	e.retain = op
	return e.writeState(e.st.LimitOp)
}

// lens da por store sus activos (Len), dentro de una ventana del seqlock: no ve a medias un Engine.Batch.
func (e *Engine) lens() map[string]uint64 {
	stores := e.list()
	out := map[string]uint64{}
	_ = e.w.gate.stable(func() error {
		clear(out)
		for _, s := range stores {
			out[s.paths.model] = s.length()
		}
		return nil
	})
	return out
}
