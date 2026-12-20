package jstore

import (
	"bytes"
	"cmp"
	"math/bits"
	"slices"
)

// Índices en una foto: el ordenado y el IndexRaw leen la versión del árbol que la foto retuvo; el bitmap (que se
// escribe en su lugar) lee los bits vivos y corrige los ids que cambiaron después de la foto con el undo.

/**
* index da un índice de la vista de una foto que responde consultas: el que existía y estaba listo al tomarla. Uno
* creado después no está (ErrIndexNotFound); uno borrado después sigue respondiendo desde la versión retenida (el
* bitmap no: ErrIndexNotFound, sus bits ya no están).
* @param s *Store
* @param v *snapView
* @param name string
* @return *index, error
**/
func (v *snapView) index(s *Store, name string) (*index, error) {
	ix := v.set.get(name)
	if ix == nil {
		return nil, ErrIndexNotFound
	}
	if err := v.state[ix]; err != nil {
		return nil, err
	}
	if ix.def.Kind == IndexBitmap && s.indexes().get(name) != ix {
		return nil, ErrIndexNotFound
	}
	return ix, nil
}

// derived da un índice de campos de la vista (no un IndexRaw).
func (v *snapView) derived(s *Store, name string) (*index, error) {
	ix, err := v.index(s, name)
	if err == nil && ix.def.Kind == IndexRaw {
		return nil, ErrIndexKind
	}
	return ix, err
}

// raw da un IndexRaw de la vista y la versión de su árbol.
func (v *snapView) raw(s *Store, name string) (*btRoot, error) {
	ix, err := v.index(s, name)
	if err != nil {
		return nil, err
	}
	if ix.def.Kind != IndexRaw {
		return nil, ErrIndexKind
	}
	return v.roots[ix], nil
}

// find es Find en la foto.
func (c *snapCore) find(s *Store, name string, value any, limit int) (ids []ID, err error) {
	v, err := c.enter(s)
	if err != nil {
		return nil, err
	}
	defer func() { err = c.leave(err) }()
	ix, err := v.derived(s, name)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxCount {
		return nil, ErrCount
	}
	lo, err := ix.prefixOf(value)
	if err != nil {
		return nil, err
	}
	if ix.def.Kind == IndexBitmap {
		return c.bitmapFind(s, v, ix, lo, limit)
	}
	ids, _, err = findIn(v.roots[ix], query{lo: lo, hi: successor(lo), limit: limit})
	return ids, err
}

// rangeOf es Range en la foto (solo el ordenado).
func (c *snapCore) rangeOf(s *Store, name string, from, to any, limit int, after []byte) (ids []ID, next []byte, err error) {
	v, err := c.enter(s)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = c.leave(err) }()
	ix, err := v.derived(s, name)
	if err != nil {
		return nil, nil, err
	}
	if ix.def.Kind != IndexSorted {
		return nil, nil, ErrIndexKind
	}
	if limit <= 0 || limit > MaxCount {
		return nil, nil, ErrCount
	}
	q := query{limit: limit, after: after}
	if from != nil {
		if q.lo, err = ix.prefixOf(from); err != nil {
			return nil, nil, err
		}
	}
	if to != nil {
		p, err := ix.prefixOf(to)
		if err != nil {
			return nil, nil, err
		}
		q.hi = successor(p)
	}
	return findIn(v.roots[ix], q)
}

// count es Count en la foto.
func (c *snapCore) count(s *Store, name string, value any) (n int, err error) {
	v, err := c.enter(s)
	if err != nil {
		return 0, err
	}
	defer func() { err = c.leave(err) }()
	ix, err := v.derived(s, name)
	if err != nil {
		return 0, err
	}
	lo, err := ix.prefixOf(value)
	if err != nil {
		return 0, err
	}
	if ix.def.Kind == IndexBitmap {
		return c.bitmapCount(s, v, ix, lo)
	}
	return countIn(v.roots[ix], query{lo: lo, hi: successor(lo)})
}

// ---------------------------------------------------------------------------------------------------------------
// Bitmap en una foto: bits vivos corregidos con el undo. Cuesta lo que cambió desde la foto (un registro leído por id
// cambiado).
// ---------------------------------------------------------------------------------------------------------------

// bmPage es una página de bits copiada: los ids desde base.
type bmPage struct {
	base ID
	bits []byte
}

// hasBit dice si el id tiene su bit en las páginas.
func hasBit(pages []bmPage, id ID) bool {
	k, ok := slices.BinarySearchFunc(pages, id/bmSpan*bmSpan, func(p bmPage, base ID) int { return cmp.Compare(p.base, base) })
	if !ok {
		return false
	}
	in := id - pages[k].base
	return int(in/8) < len(pages[k].bits) && pages[k].bits[in/8]&(1<<(in%8)) != 0
}

// pagesOf copia las páginas de bits de un valor desde el tramo de from hasta end, sin los bits de ids >= end (each
// entrega bytes enteros).
func pagesOf(b *bitmap, value []byte, from, end ID) ([]bmPage, error) {
	out := []bmPage{}
	err := b.each(value, from, end, func(page []byte, base ID) bool {
		p := bmPage{base, bytes.Clone(page)}
		if last := base + ID(len(p.bits))*8; last > end && len(p.bits) > 0 {
			p.bits[len(p.bits)-1] &= byte(1<<((end-base)%8)) - 1
		}
		out = append(out, p)
		return true
	})
	return out, err
}

/**
* changed da los ids menores que el NextID de la foto que cambiaron después de ella, con su Ref en la foto. Se lee
* después de los bits vivos: lo que cambió entre medio ya está en el undo.
* @param s *Store
* @param v *snapView
* @return map[ID]Ref
**/
func (c *snapCore) changed(s *Store, v *snapView) map[ID]Ref {
	r := &c.w.snaps
	r.um.RLock()
	defer r.um.RUnlock()
	out := map[ID]Ref{}
	for id, list := range r.undo[s] {
		if id >= v.next {
			continue
		}
		for _, u := range list {
			if u.op > c.op {
				out[id] = u.ref
				break
			}
		}
	}
	return out
}

// matching da, en orden, los ids cambiados que en la foto tenían el valor lo en el índice (leyendo su versión).
func (c *snapCore) matching(s *Store, ix *index, lo []byte, changed map[ID]Ref, from ID) ([]ID, error) {
	out := []ID{}
	for id, ref := range changed {
		if id < from || !ref.active() {
			continue
		}
		rec, data, err := s.readAt(ref)
		if err != nil {
			return nil, err
		}
		if rec.ID != id {
			return nil, ErrCorrupt
		}
		if k := ix.keyOf(data, id); k != nil && bytes.Equal(k[:len(k)-idBytes], lo) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// bitmapFind es Find de un bitmap en la foto: los ids con el valor, en orden, hasta limit.
func (c *snapCore) bitmapFind(s *Store, v *snapView, ix *index, lo []byte, limit int) ([]ID, error) {
	pages, err := pagesOf(ix.m.(*bitmap), lo, 0, v.next)
	if err != nil {
		return nil, err
	}
	changed := c.changed(s, v)
	extra, err := c.matching(s, ix, lo, changed, 0)
	if err != nil {
		return nil, err
	}
	ids := []ID{}
	add := func(id ID) bool {
		for len(extra) > 0 && extra[0] < id && len(ids) < limit {
			ids, extra = append(ids, extra[0]), extra[1:]
		}
		if len(ids) < limit {
			ids = append(ids, id)
		}
		return len(ids) < limit
	}
	more := true
	for _, p := range pages {
		for i, b := range p.bits {
			for b != 0 && more {
				id := p.base + ID(i*8+bits.TrailingZeros8(b))
				b &= b - 1
				if _, ok := changed[id]; !ok && id < v.next {
					more = add(id)
				}
			}
		}
	}
	for len(extra) > 0 && len(ids) < limit {
		ids, extra = append(ids, extra[0]), extra[1:]
	}
	return ids, nil
}

// bitmapCount es Count de un bitmap en la foto: los bits vivos, menos los de ids cambiados, más los cambiados que
// tenían el valor.
func (c *snapCore) bitmapCount(s *Store, v *snapView, ix *index, lo []byte) (int, error) {
	pages, err := pagesOf(ix.m.(*bitmap), lo, 0, v.next)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range pages {
		for _, b := range p.bits {
			n += bits.OnesCount8(b)
		}
	}
	changed := c.changed(s, v)
	for id := range changed {
		if hasBit(pages, id) {
			n--
		}
	}
	extra, err := c.matching(s, ix, lo, changed, 0)
	return n + len(extra), err
}

// ---------------------------------------------------------------------------------------------------------------
// IndexRaw en una foto (y con lo propio de una Txn)
// ---------------------------------------------------------------------------------------------------------------

// scanRaw es ScanRaw en la foto, con own mezclado (nil = solo la foto).
func (c *snapCore) scanRaw(s *Store, name string, q RawQuery, own *ownRaw) (out []RawEntry, next []byte, err error) {
	if q.Limit <= 0 || q.Limit > MaxCount {
		return nil, nil, ErrCount
	}
	v, err := c.enter(s)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = c.leave(err) }()
	root, err := v.raw(s, name)
	if err != nil {
		return nil, nil, err
	}
	return rawScan(root, q, own)
}

// rawValue es RawValue en la foto, con own.
func (c *snapCore) rawValue(s *Store, name string, key []byte, id ID, own *ownRaw) (value []byte, ok bool, err error) {
	v, err := c.enter(s)
	if err != nil {
		return nil, false, err
	}
	defer func() { err = c.leave(err) }()
	root, err := v.raw(s, name)
	if err != nil {
		return nil, false, err
	}
	head := rawHead(rawKey(key), id)
	k, mine := own.entry(head)
	if !mine {
		if k, err = first(root, head, successor(head)); err != nil {
			return nil, false, err
		}
	}
	if k == nil {
		return nil, false, nil
	}
	return decodeRaw(k).Value, true, nil
}

// rawOwner es RawOwner en la foto, con own: el id de la primera entrada de la clave.
func (c *snapCore) rawOwner(s *Store, name string, key []byte, own *ownRaw) (ID, bool, error) {
	out, _, err := c.scanRaw(s, name, RawQuery{Ranges: []RawRange{{From: key, To: append(bytes.Clone(key), 0)}}, Limit: 1}, own)
	if err != nil || len(out) == 0 {
		return 0, false, err
	}
	return out[0].ID, true, nil
}

// rawCount es RawCount en la foto, con own: el conteo de la versión retenida, corregido con lo que own cambió.
func (c *snapCore) rawCount(s *Store, name string, ranges []RawRange, own *ownRaw) (n int, err error) {
	v, err := c.enter(s)
	if err != nil {
		return 0, err
	}
	defer func() { err = c.leave(err) }()
	root, err := v.raw(s, name)
	if err != nil {
		return 0, err
	}
	parts := spans(ranges)
	if len(ranges) == 0 {
		n = int(root.total())
	} else {
		for _, sp := range parts {
			if err := root.scan(sp.lo, sp.hi, func([]byte) bool { n++; return true }); err != nil {
				return 0, err
			}
		}
	}
	if own == nil {
		return n, nil
	}
	for head, mine := range own.heads {
		h := []byte(head)
		was, err := first(root, h, successor(h))
		if err != nil {
			return 0, err
		}
		n += b2iInSpans(parts, mine) - b2iInSpans(parts, was)
	}
	return n, nil
}

// b2iInSpans da 1 si la entrada k (no nil) cae en alguno de los rangos.
func b2iInSpans(parts []span, k []byte) int {
	if k == nil {
		return 0
	}
	for _, sp := range parts {
		if (sp.lo == nil || bytes.Compare(k, sp.lo) >= 0) && (sp.hi == nil || bytes.Compare(k, sp.hi) < 0) {
			return 1
		}
	}
	return 0
}

// ownRaw es lo que una Txn puso o quitó en un IndexRaw: por cabeza (clave escapada + id) la entrada entera, o nil si
// la quitó.
type ownRaw struct {
	heads map[string][]byte
}

// entry da la entrada propia de una cabeza y si la Txn la tocó.
func (o *ownRaw) entry(head []byte) ([]byte, bool) {
	if o == nil {
		return nil, false
	}
	k, ok := o.heads[string(head)]
	return k, ok
}

// hides dice si la entrada k del árbol la tapa lo propio (la Txn tocó su cabeza).
func (o *ownRaw) hides(k []byte) bool {
	if o == nil {
		return false
	}
	_, ok := o.heads[string(rawHeadOf(k))]
	return ok
}

// within da las entradas propias en [lo, hi), en el orden del recorrido.
func (o *ownRaw) within(lo, hi []byte, reverse bool) [][]byte {
	if o == nil {
		return nil
	}
	out := [][]byte{}
	for _, k := range o.heads {
		if k != nil && (lo == nil || bytes.Compare(k, lo) >= 0) && (hi == nil || bytes.Compare(k, hi) < 0) {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, bytes.Compare)
	if reverse {
		slices.Reverse(out)
	}
	return out
}

// rawHeadOf da la cabeza (clave escapada con su final y el id) de una entrada del árbol.
func rawHeadOf(k []byte) []byte {
	for i := 0; i+1 < len(k); i++ {
		if k[i] == 0 {
			if k[i+1] == 1 {
				return k[:min(len(k), i+2+idBytes)]
			}
			i++ // 0x00 0xFF: un 0x00 de la clave
		}
	}
	return k
}

// exactRaw es la consulta de las entradas de una clave exacta (RawGet).
func exactRaw(key []byte, limit int) RawQuery {
	return RawQuery{Ranges: []RawRange{{From: key, To: append(bytes.Clone(key), 0)}}, Limit: limit}
}
