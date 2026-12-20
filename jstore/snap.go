package jstore

import (
	"errors"
	"math"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// Fotos fijas (Snap): una lectura exacta al último Op publicado al tomarla, sin cambiar el formato. Mientras haya una
// abierta, el líder guarda al publicar cada tramo el Ref que pisa de cada id (el «undo», en memoria); una foto lee el
// .ref vivo y, si el id tiene un Ref guardado con Op mayor que el suyo, usa ese. Los árboles (ordenados e IndexRaw)
// son copy-on-write: la foto retiene su versión. Compact sigue moviendo lo vigente, pero no cierra ni borra para
// siempre un archivo mientras siga abierta una foto que lo pudo ver.

// snapUndoMax es el tope por omisión de Ref guardados para las fotos (unos 64 B cada uno en memoria): al pasarlo, las
// fotos más viejas caducan (ErrSnapExpired).
const snapUndoMax = 1 << 21

// undoRec es un Ref que pisó el Op op: la versión que ve una foto con Op menor que op.
type undoRec struct {
	op  uint64
	ref Ref
}

// undoKey es un Ref guardado, en la cola por orden de Op: para soltarlo cuando ya ninguna foto lo necesite.
type undoKey struct {
	s  *Store
	id ID
	op uint64
}

// snapDrop es un archivo de datos que Compact soltó con fotos abiertas: sigue abierto (y cacheado en Store.files)
// hasta que se cierren las fotos que existían al soltarlo.
type snapDrop struct {
	s      *Store
	path   string
	seq    uint64 // la última foto creada al soltarlo
	remove bool   // os.Remove falló con el archivo abierto (Windows): se borra al cerrarlo
}

/**
* snapRegistry son las fotos de un writer (de un Store solo o de un motor) y lo que el líder guarda para ellas. Orden
* de candados: writer.mu → mu → um.
**/
type snapRegistry struct {
	mu    sync.Mutex  // registrar y soltar fotos; el líder lo toma al publicar cada tramo
	at    uint64      // el último Op publicado (bajo mu): el de una foto nueva
	seq   uint64      // número de la última foto creada
	open  []*snapCore // las abiertas, en orden de creación (su Op y sus NextID crecen)
	drops []snapDrop
	limit int // tope de Ref guardados (0 = snapUndoMax)

	um    sync.RWMutex // protege undo, queue y head
	undo  map[*Store]map[ID][]undoRec
	queue []undoKey
	head  int
}

// raise sube el Op de las fotos nuevas (al abrir, o al adoptar un store que iba más adelante).
func (r *snapRegistry) raise(op uint64) {
	r.mu.Lock()
	r.at = max(r.at, op)
	r.mu.Unlock()
}

// size da cuántos Ref guardados hay (bajo um).
func (r *snapRegistry) size() int {
	return len(r.queue) - r.head
}

// nextOf da el NextID de s en la foto abierta más nueva que lo incluye: un id mayor o igual no lo ve ninguna (bajo mu).
func (r *snapRegistry) nextOf(s *Store) ID {
	for i := len(r.open) - 1; i >= 0; i-- {
		if v := r.open[i].views[s]; v != nil {
			return v.next
		}
	}
	return 0
}

/**
* note guarda, antes de que publish escriba los Ref de un tramo de s, el Ref que pisa cada registro que alguna foto
* abierta puede ver (bajo writer.mu y mu). Sin fotos no hace nada. Si pasa del tope, caducan las fotos más viejas.
* @param s *Store
* @param part []entry: los registros del tramo en s, en orden de Op
* @return error: el de leer el .ref
**/
func (r *snapRegistry) note(s *Store, part []entry) error {
	if len(r.open) == 0 || len(part) == 0 {
		return nil
	}
	next := r.nextOf(s)
	if next == 0 {
		return nil
	}
	recs := make([]undoKey, 0, len(part))
	olds := make([]Ref, 0, len(part))
	var local map[ID]Ref // lo que este tramo ya escribió de un id
	for i := range part {
		e := &part[i]
		id := e.rec.ID
		if id >= next {
			continue
		}
		old, ok := local[id]
		if !ok {
			var err error
			if old, err = priorRef(s, e); err != nil {
				return err
			}
		}
		if local == nil {
			local = map[ID]Ref{}
		}
		local[id] = e.ref
		recs = append(recs, undoKey{s, id, e.rec.Op})
		olds = append(olds, old)
	}
	if len(recs) == 0 {
		return nil
	}
	r.um.Lock()
	if r.undo == nil {
		r.undo = map[*Store]map[ID][]undoRec{}
	}
	m := r.undo[s]
	if m == nil {
		m = map[ID][]undoRec{}
		r.undo[s] = m
	}
	for i, k := range recs {
		m[k.id] = append(m[k.id], undoRec{k.op, olds[i]})
	}
	r.queue = append(r.queue, recs...)
	over := r.size() > r.max()
	r.um.Unlock()
	if over {
		releaseDrops(r.expire())
	}
	return nil
}

// max es el tope de Ref guardados.
func (r *snapRegistry) max() int {
	if r.limit > 0 {
		return r.limit
	}
	return snapUndoMax
}

// priorRef da el Ref vigente antes de un registro: inactivo si no lo estaba, el que plan ya leyó si lo tiene, si no
// el del .ref (un pread de 24 B).
func priorRef(s *Store, e *entry) (Ref, error) {
	switch {
	case !e.was:
		return Ref{}, nil
	case e.rec.Kind == KindDelete:
		return e.old, nil
	case e.prev.active():
		return e.prev, nil
	}
	return s.refs.one(e.rec.ID)
}

// expire hace caducar las fotos más viejas hasta bajar a la mitad del tope (bajo mu); da los archivos por cerrar.
func (r *snapRegistry) expire() []snapDrop {
	var out []snapDrop
	for len(r.open) > 0 {
		r.um.RLock()
		n := r.size()
		r.um.RUnlock()
		if n <= r.max()/2 {
			break
		}
		r.open[0].expired.Store(true)
		r.open = r.open[1:]
		out = append(out, r.prune()...)
	}
	return out
}

/**
* prune suelta los Ref guardados que ya ninguna foto abierta necesita (Op <= el de la más vieja; sin fotos, todos) y
* da los archivos soltados por Compact que ya ninguna foto abierta puede ver (bajo mu).
* @return []snapDrop: para cerrar (releaseDrops) fuera de los candados del registro
**/
func (r *snapRegistry) prune() []snapDrop {
	r.um.Lock()
	if len(r.open) == 0 {
		r.undo, r.queue, r.head = nil, nil, 0
	} else {
		floor := r.open[0].op
		for r.head < len(r.queue) && r.queue[r.head].op <= floor {
			k := r.queue[r.head]
			r.queue[r.head] = undoKey{}
			r.head++
			m := r.undo[k.s]
			if list := m[k.id]; len(list) > 1 {
				m[k.id] = list[1:]
			} else {
				delete(m, k.id)
				if len(m) == 0 {
					delete(r.undo, k.s)
				}
			}
		}
		if r.head > 1024 && r.head > len(r.queue)/2 {
			r.queue = append([]undoKey(nil), r.queue[r.head:]...)
			r.head = 0
		}
	}
	r.um.Unlock()
	oldest := uint64(math.MaxUint64)
	if len(r.open) > 0 {
		oldest = r.open[0].seq
	}
	var out []snapDrop
	keep := r.drops[:0]
	for _, d := range r.drops {
		if d.seq < oldest {
			out = append(out, d)
		} else {
			keep = append(keep, d)
		}
	}
	clear(r.drops[len(keep):])
	r.drops = keep
	return out
}

// releaseDrops cierra los archivos que Compact soltó con fotos abiertas (y borra los que no se pudieron borrar).
func releaseDrops(ds []snapDrop) {
	for _, d := range ds {
		d.s.forget(d.path)
		if d.remove {
			os.Remove(d.path)
		}
	}
}

/**
* hold retiene un archivo que Compact suelta si hay fotos abiertas (bajo writer.mu): lo deja abierto en Store.files y
* lo borra del directorio (en Unix se sigue leyendo); se cierra cuando ya no queda abierta ninguna foto de las que
* existían. Sin fotos responde false y Compact lo cierra y borra como siempre.
* @param s *Store
* @param path string
* @return bool: lo retuvo
**/
func (r *snapRegistry) hold(s *Store, path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.open) == 0 {
		return false
	}
	if _, err := s.file(path, false); err != nil {
		return false
	}
	d := snapDrop{s: s, path: path, seq: r.seq}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		d.remove = true
	}
	r.drops = append(r.drops, d)
	return true
}

// remove saca una foto del registro y suelta lo que ya nadie necesita.
func (r *snapRegistry) remove(c *snapCore) {
	r.mu.Lock()
	if i := slices.Index(r.open, c); i >= 0 {
		r.open = slices.Delete(r.open, i, i+1)
	}
	drops := r.prune()
	r.mu.Unlock()
	releaseDrops(drops)
}

// shutdown suelta todas las fotos al cerrar el store o el motor: sus lecturas responden ErrClosed.
func (r *snapRegistry) shutdown() {
	r.mu.Lock()
	for _, c := range r.open {
		c.expired.Store(true)
	}
	r.open = nil
	drops := r.prune()
	r.mu.Unlock()
	releaseDrops(drops)
}

// ---------------------------------------------------------------------------------------------------------------
// La foto
// ---------------------------------------------------------------------------------------------------------------

// Snap es una foto fija de los stores de un motor (Engine.Snapshot) o de un store (Store.Snapshot): sus lecturas
// dan exactamente lo publicado hasta su Op. No es para usarla después de Close; sí desde varias goroutines.
type Snap struct {
	c *snapCore
}

// snapCore es el estado de una foto: lo que el registro conoce (Snap solo lo envuelve, para soltarla si nadie la
// cierra y el recolector de Go la encuentra sin uso).
type snapCore struct {
	w       *writer
	op      uint64
	seq     uint64
	views   map[*Store]*snapView
	mu      sync.RWMutex // lecturas en curso (RLock) frente a Close (Lock)
	closed  bool
	expired atomic.Bool
}

// snapView es lo que una foto fija de un store: hasta qué id ve, sus activos y sus índices listos al tomarla.
type snapView struct {
	next   ID
	active int64
	set    *indexSet
	roots  map[*index]*btRoot // la versión retenida de cada árbol listo (ordenado e IndexRaw)
	state  map[*index]error   // los que no respondían al tomarla: ErrIndexBuilding o ErrIndexLost
}

// viewNow arma la vista de s al tomar una foto (bajo el mu del registro: ningún tramo se publica en medio).
func (s *Store) viewNow() *snapView {
	v := &snapView{next: ID(s.st.NextID.Load()), active: s.active.Load(), set: s.indexes(),
		roots: map[*index]*btRoot{}, state: map[*index]error{}}
	for _, ix := range v.set.list {
		switch {
		case ix.building.Load():
			v.state[ix] = ErrIndexBuilding
		case ix.def.Kind == IndexRaw:
			root := ix.raw.acquire()
			if ix.filling.Load() { // RawReset marca antes de vaciar: se revisa después de tomar la versión
				root.release()
				v.state[ix] = ErrIndexBuilding
			} else if ix.lost.Load() {
				root.release()
				v.state[ix] = ErrIndexLost
			} else {
				v.roots[ix] = root
			}
		case ix.def.Kind == IndexSorted:
			v.roots[ix] = ix.m.(*btree).acquire()
		}
	}
	return v
}

/**
* snapshot toma una foto de stores: fija el último Op publicado, el NextID y Len de cada store y retiene la versión de
* sus árboles listos. Barata: un candado y dos atómicos por árbol.
* @param stores []*Store: del mismo writer
* @return *Snap
**/
func (w *writer) snapshot(stores []*Store) *Snap {
	r := &w.snaps
	c := &snapCore{w: w, views: make(map[*Store]*snapView, len(stores))}
	r.mu.Lock()
	c.op = r.at
	r.seq++
	c.seq = r.seq
	for _, s := range stores {
		if !s.closed.Load() {
			c.views[s] = s.viewNow()
		}
	}
	r.open = append(r.open, c)
	r.mu.Unlock()
	sn := &Snap{c: c}
	runtime.AddCleanup(sn, func(c *snapCore) { c.close() }, c)
	return sn
}

// snapshot toma una foto de todos los stores abiertos del motor.
func (e *Engine) snapshot() (*Snap, error) {
	if e.closed.Load() {
		return nil, ErrClosed
	}
	e.mu.RLock()
	stores := make([]*Store, 0, len(e.stores))
	for _, s := range e.stores {
		stores = append(stores, s)
	}
	e.mu.RUnlock()
	return e.w.snapshot(stores), nil
}

// snapshot toma una foto de un store (solo o de un motor).
func (s *Store) snapshot() (*Snap, error) {
	if s.closed.Load() {
		return nil, ErrClosed
	}
	return s.w.snapshot([]*Store{s}), nil
}

// close suelta la foto: sus versiones de los árboles y lo que el registro guardaba para ella. Idempotente.
func (c *snapCore) close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	for _, v := range c.views {
		for _, root := range v.roots {
			root.release()
		}
	}
	c.w.snaps.remove(c)
	return nil
}

/**
* enter empieza una lectura de la foto sobre s (toma mu en lectura: quien llama hace c.mu.RUnlock) y da su vista.
* @param s *Store
* @return *snapView, error: ErrClosed (foto, store o motor cerrados), ErrSnapExpired, ErrEngine si s no está en la foto
**/
func (c *snapCore) enter(s *Store) (*snapView, error) {
	c.mu.RLock()
	switch {
	case c.closed || s == nil || s.closed.Load():
		c.mu.RUnlock()
		return nil, ErrClosed
	case c.expired.Load():
		c.mu.RUnlock()
		return nil, ErrSnapExpired
	}
	v := c.views[s]
	if v == nil {
		c.mu.RUnlock()
		return nil, ErrEngine
	}
	return v, nil
}

// leave termina una lectura: si la foto caducó en medio, lo leído pudo no ser exacto (ErrSnapExpired).
func (c *snapCore) leave(err error) error {
	defer c.mu.RUnlock()
	if c.expired.Load() {
		return ErrSnapExpired
	}
	return err
}

// overlay cambia en refs (los de ids, leídos del .ref vivo antes) los que la foto ve en el undo.
func (c *snapCore) overlay(s *Store, ids func(i int) ID, refs []Ref) {
	r := &c.w.snaps
	r.um.RLock()
	defer r.um.RUnlock()
	m := r.undo[s]
	if len(m) == 0 {
		return
	}
	for i := range refs {
		for _, u := range m[ids(i)] {
			if u.op > c.op {
				refs[i] = u.ref
				break
			}
		}
	}
}

// refAt da el Ref de un id en la foto: el .ref vivo y, si lo pisó un Op posterior a la foto, el guardado.
func (c *snapCore) refAt(s *Store, v *snapView, id ID) (Ref, error) {
	if id >= v.next {
		return Ref{}, nil
	}
	ref, err := s.refs.one(id)
	if err != nil {
		return Ref{}, err
	}
	refs := []Ref{ref}
	c.overlay(s, func(int) ID { return id }, refs)
	return refs[0], nil
}

// read lee el registro de un id en la foto; si no coincide con su Ref (Compact lo movió), resuelve el Ref de nuevo.
func (c *snapCore) read(s *Store, v *snapView, id ID) (Record, error) {
	for range readRetries {
		ref, err := c.refAt(s, v, id)
		if err != nil {
			return Record{}, err
		}
		if !ref.active() {
			return Record{}, ErrNotFound
		}
		rec, data, err := s.readAt(ref)
		if err == nil && rec.ID == id {
			return Record{ID: id, Op: rec.Op, Version: rec.Version, Status: ref.Status, Data: data}, nil
		}
	}
	return Record{}, ErrCorrupt
}

// gather trae los registros de want (Ref de la foto) en un pread por grupo cercano; si Compact movió alguno mientras
// tanto, los lee uno por uno resolviendo su Ref de nuevo.
func (c *snapCore) gather(s *Store, v *snapView, want []wanted, gap int64) ([]Record, []bool, error) {
	recs, found, err := s.gather(want, gap, true)
	if !errors.Is(err, errMismatch) {
		return recs, found, err
	}
	recs, found = make([]Record, len(want)), make([]bool, len(want))
	for i, w := range want {
		r, err := c.read(s, v, w.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		recs[i], found[i] = r, true
	}
	return recs, found, nil
}

// refsOf da los Ref activos en la foto de ids (ordenados y sin repetir), leyendo el .ref por tramos cercanos.
func (c *snapCore) refsOf(s *Store, v *snapView, ids []ID) ([]wanted, error) {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	want := []wanted{}
	for i := 0; i < len(sorted) && sorted[i] < v.next; {
		j := i + 1
		for j < len(sorted) && sorted[j] < v.next && sorted[j]-sorted[j-1] <= refGap && sorted[j]-sorted[i] < refSpan {
			j++
		}
		base := sorted[i]
		refs, err := s.refs.get(base, int(sorted[j-1]-base)+1)
		if err != nil {
			return nil, err
		}
		c.overlay(s, func(k int) ID { return base + ID(k) }, refs)
		for _, id := range sorted[i:j] {
			if ref := refs[id-base]; ref.active() {
				want = append(want, wanted{id, ref})
			}
		}
		i = j
	}
	return want, nil
}

// readMany lee ids de varios stores en la foto: uno por key, en ese orden; el que no está va con Status Deleted.
func (c *snapCore) readMany(keys []Key) ([]Record, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	if len(keys) > MaxCount {
		return nil, ErrCount
	}
	ids := map[*Store][]ID{}
	order := []*Store{}
	for _, k := range keys {
		if _, ok := ids[k.Store]; !ok {
			order = append(order, k.Store)
		}
		ids[k.Store] = append(ids[k.Store], k.ID)
	}
	got := map[*Store][]Record{}
	for _, s := range order {
		recs, err := c.readStore(s, ids[s])
		if err != nil {
			return nil, err
		}
		got[s] = recs
	}
	out := make([]Record, len(keys))
	pos := map[*Store]int{}
	for i, k := range keys {
		out[i] = got[k.Store][pos[k.Store]]
		pos[k.Store]++
	}
	return out, nil
}

// readStore es ReadMany de un store en la foto.
func (c *snapCore) readStore(s *Store, ids []ID) (out []Record, err error) {
	v, err := c.enter(s)
	if err != nil {
		return nil, err
	}
	defer func() { err = c.leave(err) }()
	want, err := c.refsOf(s, v, ids)
	if err != nil {
		return nil, err
	}
	recs, found, err := c.gather(s, v, want, manyGap)
	if err != nil {
		return nil, err
	}
	return answer(ids, want, recs, found), nil
}

// readOne es Read en la foto.
func (c *snapCore) readOne(s *Store, id ID) (rec Record, err error) {
	v, err := c.enter(s)
	if err != nil {
		return Record{}, err
	}
	defer func() { err = c.leave(err) }()
	return c.read(s, v, id)
}

// readFrom es ReadFrom en la foto: los activos desde from en orden de id, hasta el NextID de la foto.
func (c *snapCore) readFrom(s *Store, from ID, limit int) (rows []Record, next ID, err error) {
	if limit <= 0 || limit > MaxCount {
		return nil, 0, ErrCount
	}
	v, err := c.enter(s)
	if err != nil {
		return nil, 0, err
	}
	defer func() { err = c.leave(err) }()
	want := []wanted{}
	var bytes int64
	for id := from; id < v.next && next == 0; id += ID(refSpan) {
		base := id
		refs, err := s.refs.get(base, int(min(ID(refSpan), v.next-base)))
		if err != nil {
			return nil, 0, err
		}
		c.overlay(s, func(k int) ID { return base + ID(k) }, refs)
		for i, ref := range refs {
			if !ref.active() {
				continue
			}
			if len(want) == limit || (len(want) > 0 && bytes+int64(ref.Length) > pageBytes) {
				next = base + ID(i)
				break
			}
			want = append(want, wanted{base + ID(i), ref})
			bytes += int64(ref.Length)
		}
	}
	recs, found, err := c.gather(s, v, want, nearGap)
	if err != nil {
		return nil, 0, err
	}
	rows = make([]Record, 0, len(recs))
	for i, r := range recs {
		if found[i] {
			rows = append(rows, r)
		}
	}
	return rows, next, nil
}

// length es Len en la foto.
func (c *snapCore) length(s *Store) (uint64, error) {
	v, err := c.enter(s)
	if err != nil {
		return 0, err
	}
	return uint64(max(v.active, 0)), c.leave(nil)
}
