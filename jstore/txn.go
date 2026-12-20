package jstore

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Txn: una transacción del motor. Lee de una foto tomada en Begin y escribe en un búfer en memoria; Commit lo manda al
// líder como un solo comando (un Engine.Batch) con el chequeo de conflictos bajo el turno de escritura: cada id que
// actualiza o elimina debe seguir activo con un Op <= el de su foto (gana la primera que confirma). Aislamiento por
// foto (snapshot isolation); con CheckReads también valida los ids que leyó con Read y ReadMany.

// TxnOptions configura Engine.BeginWith.
type TxnOptions struct {
	// CheckReads valida al confirmar, además de lo escrito, cada id que la Txn leyó de su foto con Read o ReadMany (y
	// no escribió): debe seguir igual (activo con el mismo Op, o ausente). Evita el write skew entre lecturas puntuales;
	// las de índices, ReadFrom y los IndexRaw no se validan (fantasmas posibles).
	CheckReads bool
}

// Txn es una transacción en curso. No es para usarla desde varias goroutines a la vez.
type Txn struct {
	e     *Engine
	snap  *Snap
	opts  TxnOptions
	log   []txnOp
	docs  map[storeKey]*txnDoc
	order []storeKey // los documentos en el orden en que la Txn los tocó por primera vez
	raws  map[rawIndexKey]*ownRaw
	nraw  int
	reads map[storeKey]bool // CheckReads: lo que leyó de la foto (activo o no)
	done  bool
}

// txnOp es una escritura del búfer, ya validada: los Insert con su id y las ops de IndexRaw con su id resuelto.
type txnOp struct {
	s     *Store
	kind  uint8
	id    ID
	data  []byte
	ifOp  uint64
	index string
	key   []byte
	value []byte
}

// txnDoc es cómo queda un documento tras las escrituras de la Txn.
type txnDoc struct {
	born    bool   // lo insertó la Txn
	deleted bool   // la Txn lo eliminó
	data    []byte // la versión propia (nil si deleted)
	ifOp    uint64 // el IfOp de la primera escritura sobre un id que ya existía
	at      int    // la última op del búfer que lo tocó (la posición de un *OpError de Commit)
}

// rawIndexKey es un IndexRaw de un store.
type rawIndexKey struct {
	s    *Store
	name string
}

// begin empieza una Txn: toma una foto de todos los stores del motor.
func (e *Engine) begin(opts TxnOptions) (*Txn, error) {
	snap, err := e.snapshot()
	if err != nil {
		return nil, err
	}
	t := &Txn{e: e, snap: snap, opts: opts}
	t.reset()
	return t, nil
}

// reset vacía lo propio (no el búfer).
func (t *Txn) reset() {
	t.docs, t.order, t.raws, t.nraw = map[storeKey]*txnDoc{}, nil, map[rawIndexKey]*ownRaw{}, 0
}

// live responde ErrTxnDone si la Txn ya terminó.
func (t *Txn) live() error {
	if t.done {
		return ErrTxnDone
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Escrituras: se validan al llegar (store, tamaño, valores indexados, existencia en lo que ve la Txn)
// ---------------------------------------------------------------------------------------------------------------

// owns revisa que el store sea del motor de la Txn.
func (t *Txn) owns(s *Store) error {
	if s == nil || s.engine != t.e {
		return ErrEngine
	}
	return nil
}

// encode codifica data como Insert (una copia si son bytes: el búfer vive hasta Commit) y valida tamaño y valores.
func (t *Txn) encode(s *Store, kind uint8, data any) ([]byte, error) {
	b, err := toBytes(data)
	if err != nil {
		return nil, err
	}
	switch data.(type) {
	case []byte, json.RawMessage:
		b = bytes.Clone(b)
	}
	if size(b) > s.segSize {
		return nil, ErrTooLarge
	}
	if _, err := s.prepare(&command{kind: kind, data: b}, data); err != nil {
		return nil, err
	}
	return b, nil
}

// room responde ErrCount si una escritura más puede pasar de MaxCount ops al confirmar.
func (t *Txn) room() error {
	if len(t.order)+t.nraw >= MaxCount {
		return ErrCount
	}
	return nil
}

// insert agrega un Insert: toma el id ahora (si la Txn no confirma queda como hueco).
func (t *Txn) insert(s *Store, data any) (ID, error) {
	if err := t.owns(s); err != nil {
		return 0, err
	}
	if err := t.room(); err != nil {
		return 0, err
	}
	b, err := t.encode(s, KindInsert, data)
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
	t.push(txnOp{s: s, kind: KindInsert, id: id, data: b})
	return id, nil
}

// write agrega un Update o un Delete de un id que la Txn ve activo.
func (t *Txn) write(s *Store, kind uint8, id ID, data any, ifOp uint64) error {
	if err := t.owns(s); err != nil {
		return err
	}
	if err := t.room(); err != nil {
		return err
	}
	if err := t.visible(s, id, ifOp); err != nil {
		return err
	}
	var b []byte
	if kind == KindUpdate {
		var err error
		if b, err = t.encode(s, KindUpdate, data); err != nil {
			return err
		}
	}
	t.push(txnOp{s: s, kind: kind, id: id, data: b, ifOp: ifOp})
	return nil
}

/**
* visible revisa que la Txn vea el id activo: en lo propio o, si no lo tocó, en su foto (con ifOp, con ese Op).
* @param s *Store
* @param id ID
* @param ifOp uint64: 0 = no revisar el Op
* @return error: ErrNotFound; ErrConflict si ifOp no es el Op de la foto (o el id ya tiene una versión propia, sin Op)
**/
func (t *Txn) visible(s *Store, id ID, ifOp uint64) error {
	if d := t.docs[storeKey{s, id}]; d != nil {
		if d.deleted {
			return ErrNotFound
		}
		if ifOp != 0 {
			return ErrConflict
		}
		return nil
	}
	if ifOp != 0 {
		rec, err := t.snap.c.readOne(s, id)
		if err != nil {
			return err
		}
		if rec.Op != ifOp {
			return ErrConflict
		}
		return nil
	}
	ok, err := t.snap.c.exists(s, id)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return err
}

// raw agrega un IndexPut o un IndexDel.
func (t *Txn) raw(s *Store, kind uint8, name string, key []byte, id ID, value []byte) error {
	if err := t.owns(s); err != nil {
		return err
	}
	if err := t.room(); err != nil {
		return err
	}
	if _, err := s.rawCommand(kind, name, key, id, value); err != nil {
		return err
	}
	if kind == KindIndexDel {
		value = nil
	}
	t.push(txnOp{s: s, kind: kind, id: id, index: name, key: bytes.Clone(key), value: bytes.Clone(value)})
	return nil
}

// push agrega una op validada al búfer y a lo propio.
func (t *Txn) push(op txnOp) {
	t.log = append(t.log, op)
	t.apply(len(t.log)-1, op)
}

// apply deja en lo propio el efecto de la op i del búfer.
func (t *Txn) apply(i int, op txnOp) {
	if isRaw(op.kind) {
		k := rawIndexKey{op.s, op.index}
		o := t.raws[k]
		if o == nil {
			o = &ownRaw{heads: map[string][]byte{}}
			t.raws[k] = o
		}
		head := rawHead(rawKey(op.key), op.id)
		if op.kind == KindIndexPut {
			o.heads[string(head)] = append(head, op.value...)
		} else {
			o.heads[string(head)] = nil
		}
		t.nraw++
		return
	}
	k := storeKey{op.s, op.id}
	d := t.docs[k]
	if d == nil {
		d = &txnDoc{ifOp: op.ifOp}
		t.docs[k] = d
		t.order = append(t.order, k)
	}
	switch op.kind {
	case KindInsert:
		d.born, d.data = true, op.data
	case KindUpdate:
		d.data = op.data
	case KindDelete:
		d.deleted, d.data = true, nil
	}
	d.at = i
}

/**
* batch agrega varias ops al búfer, todas o ninguna (si una falla, la Txn vuelve a como estaba; los ids que tomaron los
* Insert quedan como huecos). Primero los Insert (toman sus ids) y después las demás en orden; Of de una op de IndexRaw
* apunta a un Insert de estas mismas ops.
* @param ops []EngineOp
* @return []ID, error: los ids de los Insert en el orden de ops; *OpError con la posición de la que falló
**/
func (t *Txn) batch(ops []EngineOp) ([]ID, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	mark := len(t.log)
	ids := []ID{}
	given := make([]ID, len(ops))
	fail := func(i int, err error) ([]ID, error) {
		t.rollbackTo(mark)
		return nil, &OpError{Index: i, Err: err}
	}
	for i, op := range ops {
		if op.Kind != KindInsert {
			continue
		}
		id, err := t.insert(op.Store, op.Data)
		if err != nil {
			return fail(i, err)
		}
		given[i], ids = id, append(ids, id)
	}
	kindAt := func(j int) uint8 { return ops[j].Kind }
	for i, op := range ops {
		var err error
		switch op.Kind {
		case KindInsert:
		case KindUpdate, KindDelete:
			err = t.write(op.Store, op.Kind, op.ID, op.Data, op.IfOp)
		case KindIndexPut, KindIndexDel:
			id := op.ID
			if err = checkOf(op.Of, kindAt, len(ops)); err == nil && op.Of > 0 {
				id = given[op.Of-1]
			}
			if err == nil {
				err = t.raw(op.Store, op.Kind, op.Index, op.Key, id, op.Value)
			}
		default:
			err = ErrOpKind
		}
		if err != nil {
			return fail(i, err)
		}
	}
	return ids, nil
}

// rollbackTo deshace lo escrito después de mark: corta el búfer y rehace lo propio.
func (t *Txn) rollbackTo(mark int) error {
	if err := t.live(); err != nil {
		return err
	}
	if mark < 0 || mark > len(t.log) {
		return ErrCount
	}
	t.log = t.log[:mark]
	t.reset()
	for i, op := range t.log {
		t.apply(i, op)
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Lecturas: lo propio sobre la foto
// ---------------------------------------------------------------------------------------------------------------

// own da la versión propia de un id: el registro (Op 0) o ErrNotFound; false si la Txn no lo tocó.
func (t *Txn) own(s *Store, id ID) (Record, bool, error) {
	d := t.docs[storeKey{s, id}]
	if d == nil {
		return Record{}, false, nil
	}
	if d.deleted {
		return Record{}, true, ErrNotFound
	}
	return Record{ID: id, Version: s.version, Status: Active, Data: bytes.Clone(d.data)}, true, nil
}

// note anota (con CheckReads) lo que la Txn leyó de su foto: la primera vez de cada id.
func (t *Txn) note(s *Store, id ID, active bool) {
	if !t.opts.CheckReads {
		return
	}
	k := storeKey{s, id}
	if _, ok := t.reads[k]; ok {
		return
	}
	if t.reads == nil {
		t.reads = map[storeKey]bool{}
	}
	t.reads[k] = active
}

// read es Read: lo propio y, si no, la foto.
func (t *Txn) read(s *Store, id ID) (Record, error) {
	if err := t.live(); err != nil {
		return Record{}, err
	}
	if rec, ok, err := t.own(s, id); ok {
		return rec, err
	}
	rec, err := t.snap.c.readOne(s, id)
	if err == nil || errors.Is(err, ErrNotFound) {
		t.note(s, id, err == nil)
	}
	return rec, err
}

// readMany es ReadMany: lo propio y, lo demás, de la foto en una lectura.
func (t *Txn) readMany(keys []Key) ([]Record, error) {
	if err := t.live(); err != nil {
		return nil, err
	}
	if len(keys) > MaxCount {
		return nil, ErrCount
	}
	out := make([]Record, len(keys))
	rest, at := []Key{}, []int{}
	for i, k := range keys {
		rec, ok, err := t.own(k.Store, k.ID)
		switch {
		case !ok:
			rest, at = append(rest, k), append(at, i)
		case err != nil:
			out[i] = Record{ID: k.ID, Status: Deleted}
		default:
			out[i] = rec
		}
	}
	recs, err := t.snap.c.readMany(rest)
	if err != nil {
		return nil, err
	}
	for j, rec := range recs {
		out[at[j]] = rec
		t.note(rest[j].Store, rest[j].ID, rec.Status == Active)
	}
	return out, nil
}

// rawOf da lo propio de un IndexRaw (nil si la Txn no lo tocó).
func (t *Txn) rawOf(s *Store, name string) *ownRaw {
	return t.raws[rawIndexKey{s, name}]
}

// ---------------------------------------------------------------------------------------------------------------
// Confirmar y terminar
// ---------------------------------------------------------------------------------------------------------------

/**
* commit manda el búfer al líder como un solo comando: un registro por documento (el estado final de cada uno, en el
* orden en que la Txn los tocó) y las ops de IndexRaw en su orden. El líder, bajo el turno de escritura y antes de dar
* ningún Op, revisa que cada id actualizado o eliminado siga activo con Op <= el de la foto (y su IfOp, si lo trajo) y,
* con CheckReads, que lo leído siga igual. Todo o nada, también tras una caída. Termina la Txn.
* @param def bool: diferido (no espera el fsync)
* @return []ID, Ops, error: los ids de los Insert que quedaron, en el orden en que se hicieron, y los Op que tomó;
* ErrConflict; *OpError con la posición en el búfer (Mark) de la op que falló
**/
func (t *Txn) commit(def bool) ([]ID, Ops, error) {
	if err := t.live(); err != nil {
		return nil, Ops{}, err
	}
	defer t.end()
	op := t.snap.c.op
	parts, ats, ids, err := t.parts(op)
	if err != nil {
		return nil, Ops{}, err
	}
	if len(parts) == 0 {
		return ids, Ops{}, nil
	}
	if len(parts) > MaxCount {
		return nil, Ops{}, ErrCount
	}
	if t.e.closed.Load() {
		return nil, Ops{}, ErrClosed
	}
	group := &command{s: parts[0].s, group: parts, checks: t.checks(), maxOp: op, deferred: def}
	if err := t.e.w.submit(group); err != nil {
		var oe *OpError
		if errors.As(err, &oe) && oe.Index >= 0 && oe.Index < len(ats) {
			return nil, Ops{}, &OpError{Index: ats[oe.Index], Err: oe.Err}
		}
		return nil, Ops{}, err
	}
	return ids, group.ops, nil
}

/**
* parts arma los comandos del Batch de la Txn: Insert, Update (con maxOp) o Delete (con maxOp) por documento, y las ops
* de IndexRaw. Saca los valores indexados y lee el registro vigente de cada Update y Delete, como Engine.Batch.
* @param op uint64: el Op de la foto
* @return []*command, []int, []ID, error: los comandos, la op del búfer de cada uno, los ids de los Insert
**/
func (t *Txn) parts(op uint64) ([]*command, []int, []ID, error) {
	parts, ats, ids := []*command{}, []int{}, []ID{}
	total := map[*Store]int64{}
	for _, k := range t.order {
		d := t.docs[k]
		var cmd *command
		switch {
		case d.born && d.deleted:
			continue
		case d.born:
			cmd = &command{kind: KindInsert, id: k.id, data: d.data}
			ids = append(ids, k.id)
		case d.deleted:
			cmd = &command{kind: KindDelete, id: k.id, ifOp: d.ifOp, maxOp: op, strict: true}
		default:
			cmd = &command{kind: KindUpdate, id: k.id, data: d.data, ifOp: d.ifOp, maxOp: op, strict: true}
		}
		cmd.s = k.s
		values, err := k.s.prepare(cmd, nil)
		if err != nil {
			return nil, nil, nil, &OpError{Index: d.at, Err: err}
		}
		if cmd.kind != KindDelete {
			cmd.keys = keysWith(values, k.id)
			if total[k.s] += size(d.data); total[k.s] > k.s.segSize {
				return nil, nil, nil, &OpError{Index: d.at, Err: ErrTooLarge}
			}
		}
		if cmd.kind != KindInsert {
			k.s.readOld(cmd)
		}
		parts, ats = append(parts, cmd), append(ats, d.at)
	}
	for i, o := range t.log {
		if !isRaw(o.kind) {
			continue
		}
		cmd, err := o.s.rawCommand(o.kind, o.index, o.key, o.id, o.value)
		if err != nil {
			return nil, nil, nil, &OpError{Index: i, Err: err}
		}
		cmd.s = o.s
		parts, ats = append(parts, cmd), append(ats, i)
	}
	return parts, ats, ids, nil
}

// checks da lo leído que hay que validar al confirmar (CheckReads): lo que la Txn no escribió.
func (t *Txn) checks() []readCheck {
	out := []readCheck{}
	for k, active := range t.reads {
		if _, wrote := t.docs[k]; !wrote {
			out = append(out, readCheck{s: k.s, id: k.id, active: active})
		}
	}
	return out
}

// end termina la Txn: suelta su foto y su búfer.
func (t *Txn) end() {
	t.done = true
	t.snap.Close()
	t.log, t.reads = nil, nil
	t.reset()
}

// close descarta la Txn si no terminó. Idempotente.
func (t *Txn) close() error {
	if !t.done {
		t.end()
	}
	return nil
}

// exists dice si un id está activo en la foto.
func (c *snapCore) exists(s *Store, id ID) (ok bool, err error) {
	v, err := c.enter(s)
	if err != nil {
		return false, err
	}
	defer func() { err = c.leave(err) }()
	ref, err := c.refAt(s, v, id)
	return ref.active(), err
}
