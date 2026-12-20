package jstore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sync/atomic"
)

// Índice ordenado: B+tree copy-on-write en disco, páginas de 4 KB. El líder nunca reescribe una página que un lector
// pueda estar leyendo: escribe páginas nuevas y al final cambia la raíz con un puntero atómico. Una página liberada
// se reusa cuando ningún lector tiene una versión que la vea y la raíz ya asegurada en el encabezado no la usa.
const (
	btPage     = 4096 // tamaño de una página
	btPageHead = 8    // kind (1), libre (1), n (2), CRC-32C de los bytes 8..4095 (4)
	btLeaf     = 1    // hoja: n claves
	btBranch   = 2    // rama: n pares (hijo, clave menor de ese hijo)
	btFill     = 90   // % de llenado de una página al compactar
	btMagic    = "JBTR"
	btFormat   = 1
	btLost     = 1 // bit de Flags: IndexRaw perdido (hay que llenarlo de nuevo: RawReset y RawReady)
)

// btRoot es una versión publicada del árbol: lo que toma un lector.
type btRoot struct {
	f       *os.File
	root    uint32 // 0 = árbol vacío
	seq     uint64
	count   uint64 // claves de esta versión (RawCount sin recorrer)
	readers atomic.Int64
}

// freed es una página que dejó de usarse al pasar de la versión seq a la siguiente.
type freed struct {
	page uint32
	seq  uint64
}

// btree es un índice ordenado abierto.
type btree struct {
	path string
	cur  atomic.Pointer[btRoot]

	// Del líder (bajo writeMu):
	f       *os.File
	hdrSeq  uint64    // Seq del encabezado
	applied uint64    // último Op aplicado
	pages   uint32    // páginas del archivo, con la 0 (encabezado)
	live    uint32    // páginas del árbol
	count   uint64    // claves
	durable uint64    // la versión cuya raíz está asegurada en el encabezado
	old     []*btRoot // versiones viejas que pueden tener lectores
	freed   []freed   // páginas esperando a que nadie las vea
	reuse   []uint32  // páginas libres listas para usar
	pend    []ixOp    // cambios del lote
	next    uint32    // la raíz que dejó stage, por publicar en expose
	staged  bool      // hay una raíz por publicar
	scratch bool      // en construcción: sin lectores, las páginas se reusan al momento
	dirty   bool      // hay cambios sin asegurar
	lost    bool      // IndexRaw perdido o vaciándose (bit 0 de Flags en el encabezado)
}

// ixOp es agregar o quitar una clave.
type ixOp struct {
	key []byte
	add bool
}

// child es una entrada de rama: la clave menor de un hijo y su página.
type child struct {
	key  []byte
	page uint32
}

/**
* openBtree abre (o crea) el archivo de un índice ordenado y lee su encabezado.
* @param path string
* @return *btree, bool, error: ok false si no hay un encabezado válido (nuevo o dañado: hay que llenarlo)
**/
func openBtree(path string) (*btree, bool, error) {
	f, err := openFile(path)
	if err != nil {
		return nil, false, err
	}
	t := &btree{path: path, f: f, pages: 1}
	body, seq, ok, err := readHeader(f, btMagic)
	if err != nil {
		f.Close()
		return nil, false, err
	}
	if ok {
		t.hdrSeq = seq
		t.applied = binary.BigEndian.Uint64(body[0:])
		t.pages = max(1, binary.BigEndian.Uint32(body[12:]))
		t.live = binary.BigEndian.Uint32(body[16:])
		t.count = binary.BigEndian.Uint64(body[20:])
		t.lost = body[30]&btLost != 0
		t.publish(binary.BigEndian.Uint32(body[8:]))
	} else {
		t.publish(0)
	}
	t.durable = t.cur.Load().seq
	return t, ok, nil
}

// header arma el cuerpo del encabezado: Applied (8), Root (4), Pages (4), Live (4), Count (8), Fmt (2), Flags (1).
func (t *btree) header() []byte {
	b := make([]byte, headerBody)
	binary.BigEndian.PutUint64(b[0:], t.applied)
	binary.BigEndian.PutUint32(b[8:], t.cur.Load().root)
	binary.BigEndian.PutUint32(b[12:], t.pages)
	binary.BigEndian.PutUint32(b[16:], t.live)
	binary.BigEndian.PutUint64(b[20:], t.count)
	binary.BigEndian.PutUint16(b[28:], btFormat)
	if t.lost {
		b[30] |= btLost
	}
	return b
}

// publish deja root como la versión actual; la anterior queda en old hasta que no tenga lectores.
func (t *btree) publish(root uint32) {
	prev := t.cur.Load()
	v := &btRoot{f: t.f, root: root, count: t.count}
	if prev != nil {
		v.seq = prev.seq + 1
	}
	t.cur.Store(v)
	if prev != nil && !t.scratch {
		t.old = append(t.old, prev)
	}
}

// acquire toma la versión actual para leerla sin candados; release la suelta.
func (t *btree) acquire() *btRoot {
	for {
		v := t.cur.Load()
		v.readers.Add(1)
		if t.cur.Load() == v {
			return v
		}
		v.readers.Add(-1)
	}
}

// release suelta una versión tomada con acquire.
func (v *btRoot) release() {
	v.readers.Add(-1)
}

// add anota una clave para agregar en el próximo commit.
func (t *btree) add(key []byte) {
	t.pend = append(t.pend, ixOp{key, true})
}

// remove anota una clave para quitar en el próximo commit.
func (t *btree) remove(key []byte) {
	t.pend = append(t.pend, ixOp{key, false})
}

// admit: el ordenado acepta cualquier valor.
func (t *btree) admit([]byte) error {
	return nil
}

// appliedOp da el último Op aplicado.
func (t *btree) appliedOp() uint64 {
	return t.applied
}

/**
* commit escribe los cambios anotados (ordenados, el último gana entre claves iguales) en páginas nuevas y publica
* la raíz nueva.
* @param applied uint64: el último Op que queda aplicado
* @return error
**/
func (t *btree) commit(applied uint64) error {
	if err := t.stage(applied); err != nil {
		return err
	}
	return t.expose()
}

/**
* stage escribe los cambios anotados en páginas nuevas sin publicar la raíz: los lectores siguen en la versión actual
* hasta expose.
* @param applied uint64: el último Op que queda aplicado
* @return error
**/
func (t *btree) stage(applied uint64) error {
	t.applied = max(t.applied, applied)
	t.dirty = true
	ops := sortOps(t.pend)
	t.pend = t.pend[:0]
	if len(ops) == 0 {
		return nil
	}
	root := t.cur.Load().root
	kids, changed, err := t.applyPage(root, ops, true)
	if err != nil || !changed {
		return err
	}
	for len(kids) > 1 {
		if kids, err = t.writeNodes(btBranch, kids, nil, false); err != nil {
			return err
		}
	}
	next := uint32(0)
	if len(kids) == 1 {
		next = kids[0].page
	}
	if next, err = t.collapse(next); err != nil {
		return err
	}
	t.next, t.staged = next, true
	return nil
}

// expose publica la raíz que dejó stage (si cambió algo): un puntero atómico.
func (t *btree) expose() error {
	if !t.staged {
		return nil
	}
	t.staged = false
	t.publish(t.next)
	t.recycle()
	return nil
}

// sortOps ordena los cambios por clave conservando el orden de llegada y deja el último de cada clave.
func sortOps(ops []ixOp) []ixOp {
	slices.SortStableFunc(ops, func(a, b ixOp) int { return bytes.Compare(a.key, b.key) })
	out := ops[:0]
	for i, op := range ops {
		if i+1 < len(ops) && bytes.Equal(op.key, ops[i+1].key) {
			continue
		}
		out = append(out, op)
	}
	return out
}

// collapse baja la raíz mientras sea una rama con un solo hijo.
func (t *btree) collapse(root uint32) (uint32, error) {
	for root != 0 {
		p, err := readPage(t.f, root)
		if err != nil {
			return 0, err
		}
		if p.kind() != btBranch || p.n() != 1 {
			break
		}
		t.free(root)
		root = p.kid(0)
	}
	return root, nil
}

/**
* applyPage aplica los cambios ordenados a la página no y da las entradas que la reemplazan en su padre.
* @param no uint32: 0 = árbol vacío
* @param ops []ixOp: ordenados, todos del rango de la página
* @param right bool: es la página más a la derecha del árbol (las anexiones llenan las páginas)
* @return []child, bool, error: changed false si nada cambió (la página sigue igual)
**/
func (t *btree) applyPage(no uint32, ops []ixOp, right bool) ([]child, bool, error) {
	if no == 0 {
		return t.applyLeaf(0, nil, ops, right)
	}
	p, err := readPage(t.f, no)
	if err != nil {
		return nil, false, err
	}
	if p.kind() == btLeaf {
		return t.applyLeaf(no, p.keys(), ops, right)
	}
	return t.applyBranch(no, p, ops, right)
}

// applyLeaf mezcla las claves de una hoja con los cambios y la reescribe partida si no cabe.
func (t *btree) applyLeaf(no uint32, keys [][]byte, ops []ixOp, right bool) ([]child, bool, error) {
	out := make([][]byte, 0, len(keys)+len(ops))
	changed := false
	i := 0
	for _, op := range ops {
		for i < len(keys) && bytes.Compare(keys[i], op.key) < 0 {
			out = append(out, keys[i])
			i++
		}
		found := i < len(keys) && bytes.Equal(keys[i], op.key)
		if found {
			i++
		}
		switch {
		case op.add && found:
			out = append(out, op.key)
		case op.add:
			out = append(out, op.key)
			t.count++
			changed = true
		case found:
			t.count--
			changed = true
		}
	}
	out = append(out, keys[i:]...)
	if !changed {
		return nil, false, nil
	}
	if no != 0 {
		t.free(no)
	}
	if len(out) == 0 {
		return nil, true, nil
	}
	appendOnly := right && (len(keys) == 0 || bytes.Compare(ops[0].key, keys[len(keys)-1]) > 0)
	kids := make([]child, len(out))
	for j, k := range out {
		kids[j] = child{key: k}
	}
	res, err := t.writeNodes(btLeaf, kids, nil, appendOnly)
	return res, true, err
}

// applyBranch reparte los cambios entre los hijos, los aplica y reescribe la rama si alguno cambió.
func (t *btree) applyBranch(no uint32, p page, ops []ixOp, right bool) ([]child, bool, error) {
	n := p.n()
	kids := make([]child, 0, n+1)
	changed := false
	for i := 0; i < n; i++ {
		lo := 0
		if i > 0 {
			lo, _ = slices.BinarySearchFunc(ops, p.key(i), func(op ixOp, k []byte) int { return bytes.Compare(op.key, k) })
		}
		hi := len(ops)
		if i+1 < n {
			hi, _ = slices.BinarySearchFunc(ops, p.key(i+1), func(op ixOp, k []byte) int { return bytes.Compare(op.key, k) })
		}
		own := child{key: bytes.Clone(p.key(i)), page: p.kid(i)}
		if lo >= hi {
			kids = append(kids, own)
			continue
		}
		res, ch, err := t.applyPage(own.page, ops[lo:hi], right && i == n-1)
		if err != nil {
			return nil, false, err
		}
		if !ch {
			kids = append(kids, own)
			continue
		}
		changed = true
		if len(res) > 0 {
			res[0].key = own.key // la clave del hijo sigue siendo su cota inferior
		}
		kids = append(kids, res...)
	}
	if !changed {
		return nil, false, nil
	}
	t.free(no)
	if len(kids) == 0 {
		return nil, true, nil
	}
	res, err := t.writeNodes(btBranch, kids, nil, false)
	return res, true, err
}

/**
* writeNodes escribe entradas en páginas nuevas, partiéndolas para que quepan.
* @param kind uint8: btLeaf o btBranch
* @param entries []child: en orden
* @param w *loader: si no es nil, las páginas se escriben en orden al final de su archivo (compactar)
* @param full bool: llenar cada página (anexiones al final); si no, repartir parejo
* @return []child: la clave menor y la página de cada una
**/
func (t *btree) writeNodes(kind uint8, entries []child, w *loader, full bool) ([]child, error) {
	sizes := make([]int, len(entries))
	for i, e := range entries {
		sizes[i] = entrySize(kind, e.key)
	}
	out := []child{}
	for _, r := range splitSizes(sizes, full) {
		buf := encodePage(kind, entries[r[0]:r[1]])
		var no uint32
		var err error
		if w != nil {
			no, err = w.write(buf)
		} else {
			no = t.alloc()
			_, err = t.f.WriteAt(buf, int64(no)*btPage)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, child{key: entries[r[0]].key, page: no})
	}
	return out, nil
}

// splitSizes parte entradas en páginas: llenas si full, si no parejas.
func splitSizes(sizes []int, full bool) [][2]int {
	room, total := btPage-btPageHead, 0
	for _, s := range sizes {
		total += s
	}
	target := room
	if !full && total > room {
		k := (total + room - 1) / room
		target = (total + k - 1) / k
	}
	out := [][2]int{}
	start, acc := 0, 0
	for i, s := range sizes {
		if i > start && (acc+s > room || acc >= target) {
			out = append(out, [2]int{start, i})
			start, acc = i, 0
		}
		acc += s
	}
	return append(out, [2]int{start, len(sizes)})
}

// entrySize es lo que ocupa una entrada en su página, con su posición (2 B).
func entrySize(kind uint8, key []byte) int {
	if kind == btLeaf {
		return 2 + 2 + len(key)
	}
	return 2 + 4 + 2 + len(key)
}

// alloc da una página para escribir: una libre lista o una nueva al final.
func (t *btree) alloc() uint32 {
	t.live++
	if n := len(t.reuse); n > 0 {
		no := t.reuse[n-1]
		t.reuse = t.reuse[:n-1]
		return no
	}
	t.pages++
	return t.pages - 1
}

// free libera una página del árbol actual: se reusa cuando nadie pueda verla.
func (t *btree) free(no uint32) {
	t.live--
	if t.scratch {
		t.reuse = append(t.reuse, no)
		return
	}
	t.freed = append(t.freed, freed{no, t.cur.Load().seq})
}

// recycle pasa a reuse las páginas liberadas que ya nadie ve: ningún lector en una versión que las tenga y la
// raíz asegurada en el encabezado ya no las usa.
func (t *btree) recycle() {
	oldest := t.cur.Load().seq
	keep := t.old[:0]
	for _, v := range t.old {
		if v.readers.Load() > 0 {
			keep = append(keep, v)
			oldest = min(oldest, v.seq)
		}
	}
	clear(t.old[len(keep):])
	t.old = keep
	i := 0
	for ; i < len(t.freed); i++ {
		fp := t.freed[i]
		if fp.seq >= oldest || fp.seq >= t.durable {
			break
		}
		t.reuse = append(t.reuse, fp.page)
	}
	t.freed = append(t.freed[:0], t.freed[i:]...)
}

/**
* sync asegura las páginas escritas y después el encabezado con la raíz y Applied; desde ahí las páginas liberadas
* antes de esa raíz se pueden reusar.
* @return error
**/
func (t *btree) sync() error {
	if !t.dirty {
		return nil
	}
	if err := t.f.Sync(); err != nil {
		return err
	}
	t.hdrSeq++
	if err := writeHeader(t.f, btMagic, t.hdrSeq, t.header()); err != nil {
		return err
	}
	if err := t.f.Sync(); err != nil {
		return err
	}
	t.durable = t.cur.Load().seq
	t.dirty = false
	t.recycle()
	return nil
}

// build vacía el índice y lo deja en construcción: sin lectores, las páginas se reusan al momento.
func (t *btree) build(applied uint64) error {
	if err := t.f.Truncate(0); err != nil {
		return err
	}
	t.scratch = true
	t.pages, t.live, t.count, t.applied, t.dirty = 1, 0, 0, applied, true
	t.old, t.freed, t.reuse, t.pend, t.staged = nil, nil, nil, nil, false
	t.publish(0)
	return nil
}

// ready termina la construcción: desde aquí hay lectores.
func (t *btree) ready() {
	t.scratch = false
}

/**
* shrink reescribe el árbol en un archivo nuevo, denso y sin páginas libres, si el archivo pasa del doble de lo que
* usa el árbol; los lectores con la versión anterior siguen leyendo el archivo viejo hasta soltarla.
* @param force bool: compacta aunque no haya crecido
* @return error
**/
func (t *btree) shrink(force bool) error {
	if !force && t.pages <= 2*t.live+16 {
		return nil
	}
	tmp := t.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	w := &loader{f: f, next: 1}
	root, err := t.load(w)
	if err == nil {
		err = w.flush()
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	return t.swap(f, tmp, root, w.next)
}

// reset deja el árbol vacío en un archivo nuevo (como shrink): los lectores con la versión anterior siguen leyendo el
// archivo viejo hasta soltarla.
func (t *btree) reset() error {
	tmp := t.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	t.count, t.pend, t.staged = 0, t.pend[:0], false
	return t.swap(f, tmp, 0, 1)
}

// load copia las claves del árbol en orden a páginas llenas de w y arma las ramas encima; da la raíz.
func (t *btree) load(w *loader) (uint32, error) {
	return t.loadKeys(w, func(fn func([]byte) bool) error { return walk(t.f, t.cur.Load().root, nil, nil, fn) })
}

/**
* loadKeys escribe claves ya ordenadas, de abajo hacia arriba: hojas al btFill % en orden al final de w y las ramas
* encima; lo usan Compact y la construcción en bloque.
* @param w *loader
* @param each func(func([]byte) bool) error: da las claves en orden (cada una vale solo durante la llamada)
* @return uint32, error: la raíz (0 si no hubo claves)
**/
func (t *btree) loadKeys(w *loader, each func(func([]byte) bool) error) (uint32, error) {
	level := []child{}
	batch := []child{}
	var err error
	flush := func() error {
		var res []child
		res, err = t.writeNodes(btLeaf, batch, w, true)
		level = append(level, res...)
		batch = batch[:0]
		return err
	}
	room, acc := (btPage-btPageHead)*btFill/100, 0
	walkErr := each(func(key []byte) bool {
		if acc+entrySize(btLeaf, key) > room && len(batch) > 0 {
			if flush() != nil {
				return false
			}
			acc = 0
		}
		batch = append(batch, child{key: bytes.Clone(key)})
		acc += entrySize(btLeaf, key)
		return true
	})
	if walkErr != nil {
		return 0, walkErr
	}
	if err != nil {
		return 0, err
	}
	if len(batch) > 0 && flush() != nil {
		return 0, err
	}
	for len(level) > 1 {
		if level, err = t.writeNodes(btBranch, level, w, true); err != nil {
			return 0, err
		}
	}
	if len(level) == 0 {
		return 0, nil
	}
	return level[0].page, nil
}

// loaded deja como árbol en construcción el que loadKeys escribió en su propio archivo.
func (t *btree) loaded(root, pages uint32, count uint64) {
	t.pages, t.live, t.count = pages, pages-1, count
	t.publish(root)
}

// swap cambia el archivo del árbol por el compactado: encabezado, fsync, rename y la versión nueva.
func (t *btree) swap(f *os.File, tmp string, root uint32, pages uint32) error {
	t.f = f // el archivo viejo lo siguen leyendo quienes tengan la versión anterior; lo cierra el recolector de Go
	t.pages, t.live = pages, pages-1
	t.old, t.freed, t.reuse = nil, nil, nil
	t.publish(root)
	t.dirty = true
	t.hdrSeq = 0
	err := t.sync()
	if err == nil {
		err = os.Rename(tmp, t.path)
	}
	if err == nil {
		err = syncDir(dirOf(t.path))
	}
	return err
}

// close asegura y cierra el archivo.
func (t *btree) close() error {
	return t.f.Close()
}

// fileSize es lo que ocupa el archivo.
func (t *btree) fileSize() (int64, error) {
	return sizeOf(t.f)
}

// ---------------------------------------------------------------------------------------------------------------
// Lectura
// ---------------------------------------------------------------------------------------------------------------

/**
* scan recorre en orden las claves desde lo (incluida) hasta hi (excluida) de la versión actual, sin candados.
* @param lo, hi []byte: nil = sin tope
* @param fn func([]byte) bool: false para parar; la clave vale solo durante la llamada
* @return error
**/
func (t *btree) scan(lo, hi []byte, fn func([]byte) bool) error {
	v := t.acquire()
	defer v.release()
	return walk(v.f, v.root, lo, hi, fn)
}

/**
* scanReverse recorre de la última a la primera las claves desde lo (incluida) hasta hi (excluida), sin candados.
* @param lo, hi []byte: nil = sin tope
* @param fn func([]byte) bool: false para parar; la clave vale solo durante la llamada
* @return error
**/
func (t *btree) scanReverse(lo, hi []byte, fn func([]byte) bool) error {
	v := t.acquire()
	defer v.release()
	_, err := walkBack(v.f, v.root, lo, hi, fn)
	return err
}

// total da las claves de la versión actual, sin recorrer.
func (t *btree) total() uint64 {
	v := t.acquire()
	defer v.release()
	return v.count
}

// walkBack recorre una página de la última clave a la primera; false si hay que parar. El hijo i de una rama tiene
// las claves desde su clave (la del 0 no cuenta) hasta la del hijo siguiente.
func walkBack(f *os.File, no uint32, lo, hi []byte, fn func([]byte) bool) (bool, error) {
	if no == 0 {
		return true, nil
	}
	p, err := readPage(f, no)
	if err != nil {
		return false, err
	}
	i := p.n() - 1
	if hi != nil {
		i = p.search(hi) - 1
	}
	if p.kind() == btLeaf {
		for ; i >= 0; i-- {
			k := p.key(i)
			if lo != nil && bytes.Compare(k, lo) < 0 || !fn(k) {
				return false, nil
			}
		}
		return true, nil
	}
	for i = max(i, 0); i >= 0; i-- {
		if cont, err := walkBack(f, p.kid(i), lo, hi, fn); err != nil || !cont {
			return false, err
		}
		if i > 0 && lo != nil && bytes.Compare(p.key(i), lo) <= 0 {
			return false, nil
		}
	}
	return true, nil
}

// walk recorre el subárbol de no desde lo hasta hi.
func walk(f *os.File, no uint32, lo, hi []byte, fn func([]byte) bool) error {
	_, err := walkPage(f, no, lo, hi, fn)
	return err
}

// walkPage recorre una página; false si hay que parar.
func walkPage(f *os.File, no uint32, lo, hi []byte, fn func([]byte) bool) (bool, error) {
	if no == 0 {
		return true, nil
	}
	p, err := readPage(f, no)
	if err != nil {
		return false, err
	}
	n := p.n()
	if p.kind() == btLeaf {
		for i := p.search(lo); i < n; i++ {
			k := p.key(i)
			if hi != nil && bytes.Compare(k, hi) >= 0 || !fn(k) {
				return false, nil
			}
		}
		return true, nil
	}
	for i := p.route(lo); i < n; i++ {
		if i > 0 && hi != nil && bytes.Compare(p.key(i), hi) >= 0 {
			return false, nil
		}
		if cont, err := walkPage(f, p.kid(i), lo, hi, fn); err != nil || !cont {
			return false, err
		}
	}
	return true, nil
}

// btView es lo que recorre una consulta: la versión actual de un árbol (*btree) o una versión fija (*btRoot, la que
// retiene una foto).
type btView interface {
	scan(lo, hi []byte, fn func([]byte) bool) error
	scanReverse(lo, hi []byte, fn func([]byte) bool) error
	total() uint64
}

// scan recorre en orden las claves de esta versión desde lo (incluida) hasta hi (excluida).
func (v *btRoot) scan(lo, hi []byte, fn func([]byte) bool) error {
	return walk(v.f, v.root, lo, hi, fn)
}

// scanReverse recorre las claves de esta versión de la última a la primera.
func (v *btRoot) scanReverse(lo, hi []byte, fn func([]byte) bool) error {
	_, err := walkBack(v.f, v.root, lo, hi, fn)
	return err
}

// total da las claves de esta versión, sin recorrer.
func (v *btRoot) total() uint64 {
	return v.count
}

/**
* find da los ids de las claves entre q.lo y q.hi después del cursor q.after, en orden.
* @param q query
* @return []ID, []byte, error: el cursor de la página siguiente (nil = no hay más)
**/
func (t *btree) find(q query) ([]ID, []byte, error) {
	return findIn(t, q)
}

// findIn es find sobre una versión: la actual o la de una foto.
func findIn(t btView, q query) ([]ID, []byte, error) {
	lo := q.lo
	if q.after != nil && (lo == nil || bytes.Compare(q.after, lo) >= 0) {
		lo = append(bytes.Clone(q.after), 0) // la menor clave mayor que el cursor
	}
	ids := []ID{}
	var next, last []byte
	err := t.scan(lo, q.hi, func(k []byte) bool {
		if len(ids) == q.limit {
			next = last
			return false
		}
		ids = append(ids, idOf(k))
		last = append(last[:0], k...)
		return true
	})
	return ids, next, err
}

// count cuenta las claves entre q.lo y q.hi.
func (t *btree) countOf(q query) (int, error) {
	return countIn(t, q)
}

// countIn es countOf sobre una versión: la actual o la de una foto.
func countIn(t btView, q query) (int, error) {
	n := 0
	err := t.scan(q.lo, q.hi, func([]byte) bool { n++; return true })
	return n, err
}

// holder da el id que tiene un valor (la primera clave que empieza por él).
func (t *btree) holder(value []byte) (ID, bool, error) {
	var id ID
	found := false
	err := t.scan(value, successor(value), func(k []byte) bool {
		if len(k) == len(value)+idBytes {
			id, found = idOf(k), true
			return false
		}
		return true
	})
	return id, found, err
}

// ---------------------------------------------------------------------------------------------------------------
// Páginas
// ---------------------------------------------------------------------------------------------------------------

// page es una página leída: byte 0 kind, 2 n, 4 CRC, 8 n posiciones (2 B) y las entradas (hoja: largo (2) y
// clave; rama: hijo (4), largo (2) y clave).
type page []byte

// readPage lee una página y verifica su CRC.
func readPage(f *os.File, no uint32) (page, error) {
	p := make(page, btPage)
	if _, err := f.ReadAt(p, int64(no)*btPage); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if binary.BigEndian.Uint32(p[4:]) != checksum(p[btPageHead:]) || (p[0] != btLeaf && p[0] != btBranch) {
		return nil, ErrCorrupt
	}
	return p, nil
}

// encodePage arma una página con sus entradas.
func encodePage(kind uint8, entries []child) []byte {
	p := make([]byte, btPage)
	p[0] = kind
	binary.BigEndian.PutUint16(p[2:], uint16(len(entries)))
	at := btPageHead + 2*len(entries)
	for i, e := range entries {
		binary.BigEndian.PutUint16(p[btPageHead+2*i:], uint16(at))
		if kind == btBranch {
			binary.BigEndian.PutUint32(p[at:], e.page)
			at += 4
		}
		binary.BigEndian.PutUint16(p[at:], uint16(len(e.key)))
		at += 2 + copy(p[at+2:], e.key)
	}
	binary.BigEndian.PutUint32(p[4:], checksum(p[btPageHead:]))
	return p
}

func (p page) kind() uint8 { return p[0] }
func (p page) n() int      { return int(binary.BigEndian.Uint16(p[2:])) }

// at es dónde empieza la entrada i, sin el hijo de una rama.
func (p page) at(i int) int {
	at := int(binary.BigEndian.Uint16(p[btPageHead+2*i:]))
	if p.kind() == btBranch {
		at += 4
	}
	return at
}

// key es la clave i.
func (p page) key(i int) []byte {
	at := p.at(i)
	return p[at+2 : at+2+int(binary.BigEndian.Uint16(p[at:]))]
}

// kid es el hijo i de una rama.
func (p page) kid(i int) uint32 {
	return binary.BigEndian.Uint32(p[binary.BigEndian.Uint16(p[btPageHead+2*i:]):])
}

// keys copia las claves de una hoja.
func (p page) keys() [][]byte {
	out := make([][]byte, p.n())
	for i := range out {
		out[i] = bytes.Clone(p.key(i))
	}
	return out
}

// search da la primera clave de la hoja que no es menor que k.
func (p page) search(k []byte) int {
	lo, hi := 0, p.n()
	for k != nil && lo < hi {
		m := (lo + hi) / 2
		if bytes.Compare(p.key(m), k) < 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

// route da el hijo de la rama donde puede estar k: el último con clave menor o igual (el 0 si ninguno).
func (p page) route(k []byte) int {
	if k == nil {
		return 0
	}
	return max(0, p.search(append(bytes.Clone(k), 0))-1)
}

// loader escribe páginas en orden al final de un archivo nuevo, de a varias por escritura.
type loader struct {
	f    *os.File
	next uint32
	buf  []byte
	at   uint32
}

// write agrega una página y da su número.
func (w *loader) write(p []byte) (uint32, error) {
	if len(w.buf) == 0 {
		w.at = w.next
	}
	w.buf = append(w.buf, p...)
	w.next++
	if len(w.buf) >= 64*btPage {
		return w.next - 1, w.flush()
	}
	return w.next - 1, nil
}

// flush escribe lo acumulado.
func (w *loader) flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	_, err := w.f.WriteAt(w.buf, int64(w.at)*btPage)
	w.buf = w.buf[:0]
	return err
}
