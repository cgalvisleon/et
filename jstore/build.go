package jstore

import (
	"bufio"
	"bytes"
	"container/heap"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// Construcción en bloque del índice ordenado (CreateIndex y la reconstrucción al abrir y en Doctor): se recorren los
// registros hasta un corte sin writeMu, se ordenan sus claves (por tramos en archivos temporales si pasan de
// sortLimit), se escribe el árbol de abajo hacia arriba con hojas densas en un archivo temporal y se pone al día con
// lo que el líder anotó desde el corte. Solo la última puesta al día y el cambio de archivo van bajo writeMu.

// sortLimit es la memoria de claves que se ordena de una vez; lo que pasa va a tramos en archivos temporales.
var sortLimit = 64 << 20

// testBuildHook, si no es nil, se llama en cada etapa de la construcción (solo pruebas).
var testBuildHook func(stage string)

const (
	buildPage  = 4096 // registros por ReadFrom al construir
	lateRounds = 4    // rondas de puesta al día sin writeMu
	lateFew    = 4096 // con menos cambios anotados, la ronda siguiente es la última, bajo writeMu
	extBuild   = ".build"
	extRun     = ".run"
)

// hook llama a testBuildHook si hay uno.
func hook(stage string) {
	if testBuildHook != nil {
		testBuildHook(stage)
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Bitácora de la construcción: lo que el líder cambia en el índice mientras se construye
// ---------------------------------------------------------------------------------------------------------------

// buildLog lleva los cambios de un índice en construcción: el líder los anota en lugar de escribirlos en el árbol.
type buildLog struct {
	mu      sync.Mutex
	end     ID          // el corte: solo los ids menores se recorren
	ops     []ixOp      // los cambios en orden de Op
	touched map[ID]bool // ids menores que end con un cambio planeado desde el corte
}

// newBuildLog crea la bitácora de un corte.
func newBuildLog(end ID) *buildLog {
	return &buildLog{end: end, touched: map[ID]bool{}}
}

// touch anota, al planear, que un id del recorrido cambia: lo que el recorrido lea de él puede ser posterior al corte.
func (l *buildLog) touch(id ID) {
	if id >= l.end {
		return
	}
	l.mu.Lock()
	l.touched[id] = true
	l.mu.Unlock()
}

// note anota un cambio ya escrito.
func (l *buildLog) note(key []byte, add bool) {
	l.mu.Lock()
	l.ops = append(l.ops, ixOp{key, add})
	l.mu.Unlock()
}

// drain da los cambios anotados y los quita.
func (l *buildLog) drain() []ixOp {
	l.mu.Lock()
	defer l.mu.Unlock()
	ops := l.ops
	l.ops = nil
	return ops
}

// changed dice si alguno de dos ids cambió desde el corte.
func (l *buildLog) changed(a, b ID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.touched[a] || l.touched[b]
}

// ---------------------------------------------------------------------------------------------------------------
// CreateIndex en bloque
// ---------------------------------------------------------------------------------------------------------------

/**
* createSorted construye en bloque un índice ordenado ya puesto en la lista: árbol denso hasta el corte, puesta al
* día sin writeMu y la última bajo writeMu, donde un único se revisa con los datos ya al día.
* @param ix *index: en construcción, con su bitácora
* @param end ID: el corte
* @return error: ErrDuplicate, ErrIndexKey, ErrIndexNotFound (lo borró DropIndex), ErrClosed
**/
func (s *Store) createSorted(ix *index, end ID) error {
	lg := ix.log
	nt, check, err := s.buildSorted(ix, end, lg)
	if err != nil {
		return err
	}
	if err = s.catchUp(ix, nt, lg, check); err == nil {
		err = s.finishSorted(ix, nt, lg, check)
	}
	if err != nil {
		nt.close()
		os.Remove(nt.path)
	}
	return err
}

// catchUp aplica sin writeMu lo que el líder anotó, unas pocas rondas, hasta que quede poco.
func (s *Store) catchUp(ix *index, nt *btree, lg *buildLog, check map[string]bool) error {
	for range lateRounds {
		if err := s.building(ix); err != nil {
			return err
		}
		ops := lg.drain()
		if err := applyLate(ix, nt, ops, check); err != nil {
			return err
		}
		if len(ops) < lateFew {
			break
		}
	}
	hook("late")
	return nt.f.Sync() // el grueso de las páginas, fuera del turno de escritura
}

/**
* finishSorted termina bajo writeMu: aplica lo último anotado, revisa el único, asegura el árbol, lo pone en el lugar
* del archivo del índice, lo agrega al .index y lo deja responder consultas.
* @param ix *index
* @param nt *btree: el árbol construido (en su archivo temporal)
* @param lg *buildLog
* @param check map[string]bool: valores de un único que hay que revisar con los datos al día
* @return error
**/
func (s *Store) finishSorted(ix *index, nt *btree, lg *buildLog, check map[string]bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.indexes().get(ix.def.Name) != ix {
		return ErrIndexNotFound
	}
	if err := applyLate(ix, nt, lg.drain(), check); err != nil {
		return err
	}
	if err := nt.commit(s.st.NextOp); err != nil {
		return err
	}
	for value := range check {
		if n, err := holders(nt, []byte(value)); err != nil || n > 1 {
			return cmpErr(err, ErrDuplicate)
		}
	}
	if err := s.placeTree(ix, nt); err != nil {
		return err
	}
	ix.log = nil
	if err := s.writeDefs(s.indexes(), ix); err != nil {
		return err
	}
	ix.building.Store(false)
	return nil
}

// cmpErr da err si no es nil, si no other.
func cmpErr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}

// placeTree asegura el árbol construido, lo renombra sobre el archivo del índice y lo deja como su método.
func (s *Store) placeTree(ix *index, nt *btree) error {
	nt.ready()
	if err := nt.sync(); err != nil {
		return err
	}
	final := s.paths.indexFile(ix.def.Name, extBtree)
	if err := os.Rename(nt.path, final); err != nil {
		return err
	}
	nt.path = final
	if err := syncDir(s.paths.dir(indexDir)); err != nil {
		return err
	}
	old := ix.m
	ix.m = nt
	old.close()
	return nil
}

// applyLate aplica al árbol construido cambios anotados, en orden; anota los valores únicos que agregan.
func applyLate(ix *index, nt *btree, ops []ixOp, check map[string]bool) error {
	for _, op := range ops {
		if !op.add {
			nt.remove(op.key)
			continue
		}
		nt.add(op.key)
		if value := op.key[:len(op.key)-idBytes]; ix.def.Unique && !hasNull(value) {
			check[string(value)] = true
		}
	}
	return nt.commit(0)
}

// holders cuenta cuántas claves del árbol tienen exactamente un valor.
func holders(t *btree, value []byte) (int, error) {
	n := 0
	err := t.scan(value, successor(value), func(k []byte) bool {
		if len(k) == len(value)+idBytes {
			n++
		}
		return n < 2
	})
	return n, err
}

// building responde ErrIndexNotFound si el índice ya no está en la lista (DropIndex) o el error del store.
func (s *Store) building(ix *index) error {
	if s.closed.Load() {
		return ErrClosed
	}
	if s.indexes().get(ix.def.Name) != ix {
		return ErrIndexNotFound
	}
	return nil
}

// rebuildSorted reconstruye en bloque un índice ordenado al abrir o en Doctor (sin escrituras concurrentes).
func (s *Store) rebuildSorted(ix *index, end ID, applied uint64) error {
	nt, _, err := s.buildSorted(ix, end, nil)
	if err == nil {
		err = nt.commit(applied)
	}
	if err == nil {
		err = s.placeTree(ix, nt)
	}
	if err != nil && nt != nil {
		nt.close()
		os.Remove(nt.path)
	}
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// El árbol en bloque
// ---------------------------------------------------------------------------------------------------------------

/**
* buildSorted recorre los registros activos de ids menores que end, ordena sus claves y escribe el árbol denso en un
* archivo temporal de la carpeta index.
* @param ix *index
* @param end ID: el corte
* @param lg *buildLog: nil al reconstruir (no revisa único ni largo de clave)
* @return *btree, map[string]bool, error: el árbol en construcción y los valores únicos repetidos que hay que revisar
* al final porque uno de sus ids cambió desde el corte
**/
func (s *Store) buildSorted(ix *index, end ID, lg *buildLog) (*btree, map[string]bool, error) {
	base := filepath.Base(s.paths.indexFile(ix.def.Name, ""))
	ks := &keySorter{dir: s.paths.dir(indexDir), base: base, limit: sortLimit}
	defer ks.remove()
	if err := s.collectKeys(ix, end, lg, ks); err != nil {
		return nil, nil, err
	}
	hook("sorted")
	nt, err := newBuildTree(ks.dir, base)
	if err != nil {
		return nil, nil, err
	}
	check, err := s.writeTree(ix, nt, ks, lg)
	if err != nil {
		nt.close()
		os.Remove(nt.path)
		return nil, nil, err
	}
	return nt, check, nil
}

// newBuildTree crea el árbol vacío en un temporal <model>-<name>-*.build, en construcción.
func newBuildTree(dir, base string) (*btree, error) {
	f, err := os.CreateTemp(dir, base+"*"+extBuild)
	if err != nil {
		return nil, err
	}
	path := f.Name()
	f.Close()
	nt, _, err := openBtree(path)
	if err == nil {
		err = nt.build(0)
	}
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	return nt, nil
}

// writeTree mezcla las claves ordenadas en el árbol, de abajo hacia arriba; en un único revisa los repetidos.
func (s *Store) writeTree(ix *index, nt *btree, ks *keySorter, lg *buildLog) (map[string]bool, error) {
	check := map[string]bool{}
	var prev []byte
	var dup error
	count := uint64(0)
	w := &loader{f: nt.f, next: 1}
	root, err := nt.loadKeys(w, func(fn func([]byte) bool) error {
		return ks.each(func(key []byte) bool {
			if lg != nil && ix.def.Unique {
				if dup = sameValue(prev, key, lg, check); dup != nil {
					return false
				}
				prev = append(prev[:0], key...)
			}
			count++
			return fn(key)
		})
	})
	if err == nil {
		err = cmpErr(dup, w.flush())
	}
	if err != nil {
		return nil, err
	}
	nt.loaded(root, w.next, count)
	return check, nil
}

// sameValue revisa dos claves seguidas de un único: si tienen el mismo valor (sin null) es ErrDuplicate, salvo que
// uno de los ids haya cambiado desde el corte: entonces el valor se revisa al final.
func sameValue(prev, key []byte, lg *buildLog, check map[string]bool) error {
	if prev == nil || len(prev) != len(key) {
		return nil
	}
	value := key[:len(key)-idBytes]
	if !bytes.Equal(prev[:len(prev)-idBytes], value) || hasNull(value) {
		return nil
	}
	if !lg.changed(idOf(prev), idOf(key)) {
		return ErrDuplicate
	}
	check[string(value)] = true
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Recorrido en paralelo
// ---------------------------------------------------------------------------------------------------------------

// keyChunk son las claves de una página de registros, una tras otra.
type keyChunk struct {
	buf  []byte
	ends []int
	err  error
}

/**
* collectKeys recorre con ReadFrom los activos de ids menores que end y entrega sus claves al ordenador; las claves
* se sacan del JSON en paralelo (una goroutine por procesador) y se juntan en esta.
* @param ix *index
* @param end ID
* @param lg *buildLog: nil = sin revisar largo de clave ni DropIndex
* @param ks *keySorter
* @return error
**/
func (s *Store) collectKeys(ix *index, end ID, lg *buildLog, ks *keySorter) error {
	workers := runtime.GOMAXPROCS(0)
	pages := make(chan []Record, workers)
	chunks := make(chan keyChunk, workers)
	var stop atomic.Bool
	var readErr error
	go func() {
		defer close(pages)
		readErr = s.readPages(ix, end, lg != nil, &stop, pages)
	}()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rows := range pages {
				chunks <- keysOf(ix, rows, lg != nil)
			}
		}()
	}
	go func() {
		wg.Wait()
		close(chunks)
	}()
	var err error
	for c := range chunks {
		if err == nil {
			err = cmpErr(c.err, ks.addChunk(c))
		}
		if err != nil {
			stop.Store(true)
		}
	}
	return cmpErr(err, readErr)
}

// readPages manda las páginas de registros de ids menores que end hasta terminar o hasta stop.
func (s *Store) readPages(ix *index, end ID, create bool, stop *atomic.Bool, pages chan<- []Record) error {
	for from := ID(0); from < end && !stop.Load(); {
		if create {
			if err := s.building(ix); err != nil {
				return err
			}
		}
		rows, next, err := s.readFrom(from, buildPage)
		if err != nil {
			return err
		}
		k := len(rows)
		for k > 0 && rows[k-1].ID >= end {
			k--
		}
		pages <- rows[:k]
		hook("page")
		if next == 0 || k < len(rows) {
			return nil
		}
		from = next
	}
	return nil
}

// keysOf saca las claves de una página; check responde ErrIndexKey si un valor es muy largo.
func keysOf(ix *index, rows []Record, check bool) keyChunk {
	c := keyChunk{ends: make([]int, 0, len(rows))}
	for _, r := range rows {
		value, err := ix.valueOf(docOf(nil, r.Data))
		if err != nil && check {
			c.err = err
			return c
		}
		if value == nil {
			continue
		}
		c.buf = binary.BigEndian.AppendUint64(append(c.buf, value...), uint64(r.ID))
		c.ends = append(c.ends, len(c.buf))
	}
	return c
}

// ---------------------------------------------------------------------------------------------------------------
// Ordenar con poca memoria: tramos ordenados en archivos temporales y mezcla de k vías
// ---------------------------------------------------------------------------------------------------------------

// keySorter junta claves en memoria hasta limit; al pasarse, las ordena y las escribe en un tramo temporal.
type keySorter struct {
	dir, base string
	limit     int
	arena     []byte
	refs      []keyRef
	runs      []string
}

// keyRef es una clave dentro de la arena.
type keyRef struct {
	off, n uint32
}

// addChunk agrega las claves de una página.
func (k *keySorter) addChunk(c keyChunk) error {
	start := 0
	for _, end := range c.ends {
		if err := k.add(c.buf[start:end]); err != nil {
			return err
		}
		start = end
	}
	return nil
}

// add agrega una clave; si la memoria pasa del tope, escribe un tramo antes.
func (k *keySorter) add(key []byte) error {
	if len(k.refs) > 0 && len(k.arena)+len(key)+8*(len(k.refs)+1) > k.limit {
		if err := k.spill(); err != nil {
			return err
		}
	}
	k.refs = append(k.refs, keyRef{uint32(len(k.arena)), uint32(len(key))})
	k.arena = append(k.arena, key...)
	return nil
}

// key es la clave de r.
func (k *keySorter) key(r keyRef) []byte {
	return k.arena[r.off : r.off+r.n]
}

// sortMem ordena las claves en memoria.
func (k *keySorter) sortMem() {
	slices.SortFunc(k.refs, func(a, b keyRef) int { return bytes.Compare(k.key(a), k.key(b)) })
}

// spill ordena lo que hay en memoria y lo escribe en un tramo <model>-<name>-*.run: largo (2) y clave.
func (k *keySorter) spill() error {
	k.sortMem()
	f, err := os.CreateTemp(k.dir, k.base+"*"+extRun)
	if err != nil {
		return err
	}
	k.runs = append(k.runs, f.Name())
	w := bufio.NewWriterSize(f, 1<<20)
	for _, r := range k.refs {
		w.Write(binary.BigEndian.AppendUint16(nil, uint16(r.n)))
		w.Write(k.key(r))
	}
	err = w.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	k.arena, k.refs = k.arena[:0], k.refs[:0]
	return err
}

// remove borra los tramos temporales.
func (k *keySorter) remove() {
	for _, path := range k.runs {
		os.Remove(path)
	}
	k.runs = nil
}

// each da todas las claves en orden: las de memoria mezcladas con las de los tramos.
func (k *keySorter) each(fn func([]byte) bool) error {
	k.sortMem()
	m := &keyMerge{}
	defer m.close()
	if err := m.push(&memSource{k: k}); err != nil {
		return err
	}
	for _, path := range k.runs {
		src, err := openRun(path)
		if err != nil {
			return err
		}
		if err := m.push(src); err != nil {
			src.close()
			return err
		}
	}
	return m.each(fn)
}

// keySource da claves en orden; la clave vale hasta la llamada siguiente.
type keySource interface {
	next() ([]byte, bool, error)
	close()
}

// memSource da las claves ordenadas en memoria.
type memSource struct {
	k *keySorter
	i int
}

func (m *memSource) next() ([]byte, bool, error) {
	if m.i == len(m.k.refs) {
		return nil, false, nil
	}
	m.i++
	return m.k.key(m.k.refs[m.i-1]), true, nil
}

func (m *memSource) close() {}

// runSource lee un tramo.
type runSource struct {
	f   *os.File
	r   *bufio.Reader
	buf []byte
}

// openRun abre un tramo para leerlo.
func openRun(path string) (*runSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &runSource{f: f, r: bufio.NewReaderSize(f, 256<<10)}, nil
}

func (r *runSource) next() ([]byte, bool, error) {
	var n [2]byte
	if _, err := io.ReadFull(r.r, n[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		return nil, false, err
	}
	r.buf = slices.Grow(r.buf[:0], int(binary.BigEndian.Uint16(n[:])))[:binary.BigEndian.Uint16(n[:])]
	if _, err := io.ReadFull(r.r, r.buf); err != nil {
		return nil, false, err
	}
	return r.buf, true, nil
}

func (r *runSource) close() {
	r.f.Close()
}

// keyMerge mezcla fuentes ordenadas con un montículo por su clave actual.
type keyMerge struct {
	items []mergeItem
	all   []keySource
}

// mergeItem es una fuente y su clave actual.
type mergeItem struct {
	src keySource
	key []byte
}

func (m *keyMerge) Len() int           { return len(m.items) }
func (m *keyMerge) Less(i, j int) bool { return bytes.Compare(m.items[i].key, m.items[j].key) < 0 }
func (m *keyMerge) Swap(i, j int)      { m.items[i], m.items[j] = m.items[j], m.items[i] }
func (m *keyMerge) Push(x any)         { m.items = append(m.items, x.(mergeItem)) }
func (m *keyMerge) Pop() any {
	it := m.items[len(m.items)-1]
	m.items = m.items[:len(m.items)-1]
	return it
}

// push agrega una fuente con su primera clave.
func (m *keyMerge) push(src keySource) error {
	m.all = append(m.all, src)
	key, ok, err := src.next()
	if err != nil || !ok {
		return err
	}
	heap.Push(m, mergeItem{src, key})
	return nil
}

// each da las claves en orden hasta que fn responda false.
func (m *keyMerge) each(fn func([]byte) bool) error {
	for len(m.items) > 0 {
		top := &m.items[0]
		if !fn(top.key) {
			return nil
		}
		key, ok, err := top.src.next()
		if err != nil {
			return err
		}
		if !ok {
			heap.Pop(m)
			continue
		}
		top.key = key
		heap.Fix(m, 0)
	}
	return nil
}

// close cierra las fuentes.
func (m *keyMerge) close() {
	for _, src := range m.all {
		src.close()
	}
}
