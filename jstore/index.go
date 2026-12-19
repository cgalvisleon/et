package jstore

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
)

// Índices: se derivan de los datos y se escriben en el mismo lote que el líder ya escribe. En memoria cada índice
// tiene solo su definición y su encabezado (la raíz, Applied); las páginas las cachea el sistema operativo.

// IndexKind es el tipo de un índice.
type IndexKind uint8

const (
	// IndexSorted es el ordenado (B+tree copy-on-write): igualdad, prefijo de campos, rango y orden; puede ser único.
	IndexSorted IndexKind = 1
	// IndexBitmap es el bitmap por valor: un campo de pocos valores distintos (a lo más 256); Find y Count.
	IndexBitmap IndexKind = 2
	// IndexRaw es el de claves crudas (raw.go): claves en bytes que calcula quien llama, cada una con un id y un valor
	// opcional, escritas con IndexPut e IndexDel en el mismo comando que los documentos; no se deriva de los datos.
	IndexRaw IndexKind = 3
)

// IndexDef define un índice.
type IndexDef struct {
	Name   string    `json:"name"`   // letras, dígitos y _ (hasta 64)
	Fields []string  `json:"fields"` // rutas en el JSON («a.b»); el bitmap, una sola; IndexRaw, ninguna
	Kind   IndexKind `json:"kind"`   // IndexSorted, IndexBitmap o IndexRaw
	Unique bool      `json:"unique"` // el ordenado: un valor, un registro; IndexRaw: una clave, un id
}

// method es lo que cumple cada tipo de índice: el líder anota cambios con add y remove y los escribe con commit;
// los lectores usan find, countOf y holder sin candados. Texto, espacial y vectores serán métodos nuevos.
type method interface {
	add(key []byte)                        // anota una clave (valores + id) para agregar
	remove(key []byte)                     // anota una clave para quitar
	admit(key []byte) error                // ¿cabe el valor? (el bitmap tiene un tope de valores distintos)
	commit(applied uint64) error           // escribe lo anotado y deja applied como último Op aplicado (stage + expose)
	stage(applied uint64) error            // escribe lo anotado sin que los lectores lo vean todavía
	expose() error                         // publica lo que dejó stage (la raíz del ordenado, los bits del bitmap)
	appliedOp() uint64                     // el último Op aplicado
	find(q query) ([]ID, []byte, error)    // ids en orden y el cursor siguiente
	countOf(q query) (int, error)          // cuántos ids
	holder(value []byte) (ID, bool, error) // quién tiene un valor (índice único)
	build(applied uint64) error            // vacía el índice para llenarlo (sin lectores hasta ready)
	ready()                                // termina de llenarse
	sync() error                           // asegura lo escrito y el encabezado
	shrink(force bool) error               // recupera el espacio libre del archivo
	fileSize() (int64, error)              // lo que ocupa
	close() error
}

// query es una consulta a un índice: claves desde lo (incluida) hasta hi (excluida), después de after.
type query struct {
	lo, hi []byte // nil = sin tope
	after  []byte // cursor: la última clave (ordenado) o el último id (bitmap) entregado
	limit  int
	end    ID // el bitmap mira los ids menores que end
}

// index es un índice abierto.
type index struct {
	def      IndexDef
	paths    [][]string
	m        method
	building atomic.Bool
	broken   bool      // dañado o atrasado: se reconstruye al abrir
	log      *buildLog // ordenado construyéndose en bloque: el líder anota aquí sus cambios (bajo writeMu)

	raw     *btree      // IndexRaw: el mismo árbol que m
	lost    atomic.Bool // IndexRaw perdido (en su encabezado): las consultas responden ErrIndexLost
	filling atomic.Bool // IndexRaw vaciado con RawReset: acepta escrituras; las consultas responden ErrIndexBuilding
}

// indexSet es la lista de índices del store; se reemplaza entera (copy-on-write) al crear o borrar uno.
type indexSet struct {
	list []*index
}

// derived cuenta los índices que se sacan de los datos (todos menos IndexRaw): sin ellos un comando no saca valores
// ni lee el registro anterior.
func (x *indexSet) derived() int {
	n := 0
	for _, ix := range x.list {
		if ix.def.Kind != IndexRaw {
			n++
		}
	}
	return n
}

// get da el índice de un nombre o nil.
func (x *indexSet) get(name string) *index {
	for _, ix := range x.list {
		if ix.def.Name == name {
			return ix
		}
	}
	return nil
}

// with da una copia con ix agregado.
func (x *indexSet) with(ix *index) *indexSet {
	return &indexSet{list: append(append([]*index{}, x.list...), ix)}
}

// without da una copia sin ix.
func (x *indexSet) without(ix *index) *indexSet {
	out := &indexSet{}
	for _, it := range x.list {
		if it != ix {
			out.list = append(out.list, it)
		}
	}
	return out
}

// values da el valor codificado de cada índice para un documento (nil = no entra); err es el primero que falló.
func (x *indexSet) values(doc any) ([][]byte, error) {
	if len(x.list) == 0 {
		return nil, nil
	}
	out := make([][]byte, len(x.list))
	var first error
	for i, ix := range x.list {
		v, err := ix.valueOf(doc)
		if err != nil && first == nil {
			first = err
		}
		out[i] = v
	}
	return out, first
}

// keysWith agrega el id a cada valor: las claves de un registro.
func keysWith(values [][]byte, id ID) [][]byte {
	if values == nil {
		return nil
	}
	out := make([][]byte, len(values))
	for i, v := range values {
		out[i] = withID(v, id)
	}
	return out
}

// keyAt es la clave i o nil.
func keyAt(keys [][]byte, i int) []byte {
	if i < len(keys) {
		return keys[i]
	}
	return nil
}

// keyOf es la clave de un registro guardado para un índice; nil si no entra.
func (ix *index) keyOf(data []byte, id ID) []byte {
	v, _ := ix.valueOf(docOf(nil, data))
	return withID(v, id)
}

// indexes da los índices del store (nunca nil).
func (s *Store) indexes() *indexSet {
	if x := s.ix.Load(); x != nil {
		return x
	}
	return &indexSet{}
}

// ---------------------------------------------------------------------------------------------------------------
// Definiciones: <model>/index/<model>.index
// ---------------------------------------------------------------------------------------------------------------

var indexName = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// checkDef valida una definición y da una copia limpia.
func checkDef(def IndexDef) (IndexDef, error) {
	if def.Kind == IndexRaw {
		if !indexName.MatchString(def.Name) || len(def.Fields) != 0 {
			return def, ErrIndexDef
		}
		def.Fields = nil
		return def, nil
	}
	if !indexName.MatchString(def.Name) || len(def.Fields) == 0 || len(def.Fields) > 8 {
		return def, ErrIndexDef
	}
	if def.Kind != IndexSorted && def.Kind != IndexBitmap {
		return def, ErrIndexDef
	}
	if def.Kind == IndexBitmap && (len(def.Fields) != 1 || def.Unique) {
		return def, ErrIndexDef
	}
	fields := make([]string, len(def.Fields))
	for i, f := range def.Fields {
		if f == "" || strings.HasPrefix(f, ".") || strings.HasSuffix(f, ".") || strings.Contains(f, "..") {
			return def, ErrIndexDef
		}
		fields[i] = f
	}
	def.Fields = fields
	return def, nil
}

// defsFile es el contenido del .index.
type defsFile struct {
	Format  int        `json:"format"`
	Indexes []IndexDef `json:"indexes"`
}

// readDefs lee las definiciones; sin archivo, ninguna.
func (s *Store) readDefs() ([]IndexDef, error) {
	buf, err := os.ReadFile(s.paths.indexDefs())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d defsFile
	if err := json.Unmarshal(buf, &d); err != nil {
		return nil, ErrCorrupt
	}
	return d.Indexes, nil
}

// writeDefs guarda las definiciones de los índices listos (y de extra) en un temporal que reemplaza al .index.
func (s *Store) writeDefs(set *indexSet, extra *index) error {
	d := defsFile{Format: 1, Indexes: []IndexDef{}}
	for _, ix := range set.list {
		if !ix.building.Load() || ix == extra {
			d.Indexes = append(d.Indexes, ix.def)
		}
	}
	buf, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.paths.indexDefs() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(buf)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, s.paths.indexDefs())
	}
	if err != nil {
		return err
	}
	return syncDir(s.paths.dir(indexDir))
}

// ---------------------------------------------------------------------------------------------------------------
// Encabezado de los archivos de índice: dos copias de 64 B como el .state
// ---------------------------------------------------------------------------------------------------------------

// headerBody es lo que cada tipo guarda en su encabezado: los bytes 16..63 de la copia.
const headerBody = 48

/**
* readHeader lee la copia válida más nueva del encabezado: «magic» (4), CRC-32C de 8..63 (4), Seq (8), cuerpo (48).
* @param f *os.File
* @param magic string
* @return []byte, uint64, bool, error: el cuerpo, su Seq y si hay una copia válida
**/
func readHeader(f *os.File, magic string) ([]byte, uint64, bool, error) {
	buf := make([]byte, 2*stateCopy)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, false, err
	}
	var body []byte
	var seq uint64
	ok := false
	for i := range 2 {
		if (i+1)*stateCopy > n {
			break
		}
		c := buf[i*stateCopy : (i+1)*stateCopy]
		if string(c[0:4]) != magic || binary.BigEndian.Uint32(c[4:]) != checksum(c[8:]) {
			continue
		}
		if s := binary.BigEndian.Uint64(c[8:]); !ok || s > seq {
			body, seq, ok = bytes.Clone(c[16:]), s, true
		}
	}
	return body, seq, ok, nil
}

// writeHeader escribe la copia seq (la más vieja de las dos).
func writeHeader(f *os.File, magic string, seq uint64, body []byte) error {
	c := make([]byte, stateCopy)
	copy(c, magic)
	binary.BigEndian.PutUint64(c[8:], seq)
	copy(c[16:], body)
	binary.BigEndian.PutUint32(c[4:], checksum(c[8:]))
	_, err := f.WriteAt(c, int64(seq%2)*stateCopy)
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Abrir, asegurar y cerrar
// ---------------------------------------------------------------------------------------------------------------

// openIndex abre el archivo de un índice; ok false si hay que llenarlo.
func (s *Store) openIndex(def IndexDef) (*index, bool, error) {
	ix := &index{def: def, paths: splitPath(def.Fields)}
	var err error
	ok := false
	switch def.Kind {
	case IndexBitmap:
		ix.m, ok, err = openBitmap(s.paths.indexFile(def.Name, extBitmap))
	case IndexRaw:
		ix.raw, ok, err = openBtree(s.paths.indexFile(def.Name, extRaw))
		if err == nil {
			ix.m = ix.raw
			ix.lost.Store(ok && ix.raw.lost)
		}
	default:
		ix.m, ok, err = openBtree(s.paths.indexFile(def.Name, extBtree))
	}
	return ix, ok, err
}

// openIndexes abre los índices definidos (los dañados o adelantados quedan para reconstruir) y borra los archivos
// que no son de ninguno (un CreateIndex que no terminó).
func (s *Store) openIndexes() error {
	if err := os.MkdirAll(s.paths.dir(indexDir), 0o755); err != nil {
		return err
	}
	defs, err := s.readDefs()
	if err != nil {
		return err
	}
	set := &indexSet{}
	keep := map[string]bool{filepath.Base(s.paths.indexDefs()): true}
	for _, def := range defs {
		ix, ok, err := s.openIndex(def)
		if err != nil {
			return err
		}
		ix.broken = !ok || ix.m.appliedOp() > s.w.st.LimitOp
		set.list = append(set.list, ix)
		keep[s.indexFileName(def)] = true
	}
	s.ix.Store(set)
	entries, err := os.ReadDir(s.paths.dir(indexDir))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !keep[e.Name()] {
			os.Remove(filepath.Join(s.paths.dir(indexDir), e.Name()))
		}
	}
	return nil
}

// indexFileName es el nombre del archivo de un índice.
func (s *Store) indexFileName(def IndexDef) string {
	ext := extBtree
	switch def.Kind {
	case IndexBitmap:
		ext = extBitmap
	case IndexRaw:
		ext = extRaw
	}
	return filepath.Base(s.paths.indexFile(def.Name, ext))
}

// repairIndexes reconstruye desde los datos los índices dañados o atrasados (un IndexRaw queda perdido: ver loseRaw).
func (s *Store) repairIndexes() error {
	for _, ix := range s.indexes().list {
		if !ix.broken {
			continue
		}
		if err := s.rebuildIndex(ix, ID(s.st.NextID.Load()), s.opNow()); err != nil {
			return err
		}
	}
	return nil
}

// opNow da el NextOp del writer, bajo el turno de escritura (en un motor, otros stores escriben mientras tanto).
func (s *Store) opNow() uint64 {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return s.w.st.NextOp
}

// rebuildIndex vacía un índice y lo llena con los registros activos de los ids menores que end: el ordenado en
// bloque, el bitmap por grupos.
func (s *Store) rebuildIndex(ix *index, end ID, applied uint64) error {
	ix.broken = false
	s.rebuilt++
	if ix.def.Kind == IndexRaw {
		return s.loseRaw(ix)
	}
	if ix.def.Kind == IndexSorted {
		return s.rebuildSorted(ix, end, applied)
	}
	if err := ix.m.build(applied); err != nil {
		return err
	}
	if err := s.fillIndex(ix, end, false); err != nil {
		return err
	}
	ix.m.ready()
	return ix.m.sync()
}

// syncIndexes asegura los índices sanos: va en settle, antes de borrar los .wal. Uno que se construye en bloque no
// tiene nada que asegurar todavía.
func (s *Store) syncIndexes() error {
	for _, ix := range s.indexes().list {
		if ix.broken || ix.log != nil {
			continue
		}
		if err := ix.m.sync(); err != nil {
			return err
		}
	}
	return nil
}

// closeIndexes cierra los archivos de los índices.
func (s *Store) closeIndexes() {
	for _, ix := range s.indexes().list {
		ix.m.close()
	}
}

// shrinkIndexes recupera el espacio libre de los índices que crecieron (Compact), uno por turno de escritura.
func (s *Store) shrinkIndexes() error {
	for _, ix := range s.indexes().list {
		if err := s.shrinkIndex(ix); err != nil {
			return err
		}
	}
	return nil
}

// shrinkIndex compacta un índice listo en un turno de escritura.
func (s *Store) shrinkIndex(ix *index) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.indexes().get(ix.def.Name) != ix || ix.building.Load() || ix.broken {
		return nil
	}
	return ix.m.shrink(false)
}

// ---------------------------------------------------------------------------------------------------------------
// Comandos
// ---------------------------------------------------------------------------------------------------------------

// createIndex crea un índice: el ordenado en bloque (build.go); el bitmap en línea: desde que existe el líder le
// aplica cada lote, y los registros que ya estaban se agregan por grupos de compactGroup, un turno de escritura cada uno.
func (s *Store) createIndex(def IndexDef) error {
	if s.closed.Load() {
		return ErrClosed
	}
	def, err := checkDef(def)
	if err != nil {
		return err
	}
	if def.Kind == IndexRaw {
		return s.createRaw(def)
	}
	ix, end, err := s.startIndex(def)
	if err != nil {
		return err
	}
	if def.Kind == IndexSorted {
		err = s.createSorted(ix, end)
	} else if err = s.fillIndex(ix, end, true); err == nil {
		err = s.finishIndex(ix)
	}
	if err != nil {
		s.abandon(ix)
	}
	return err
}

// startIndex crea el archivo vacío del índice y lo pone en la lista, en construcción; da hasta qué id llenar (el
// corte). Al ordenado le pone la bitácora donde el líder anota los cambios desde el corte.
func (s *Store) startIndex(def IndexDef) (*index, ID, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return nil, 0, err
	}
	if s.indexes().get(def.Name) != nil {
		return nil, 0, ErrIndexExists
	}
	ix, _, err := s.openIndex(def)
	if err != nil {
		return nil, 0, err
	}
	if err := ix.m.build(s.w.st.NextOp); err != nil {
		ix.m.close()
		return nil, 0, err
	}
	end := ID(s.st.NextID.Load())
	if def.Kind == IndexSorted {
		ix.log = newBuildLog(end)
	}
	ix.building.Store(true)
	s.ix.Store(s.indexes().with(ix))
	return ix, end, nil
}

// fillIndex agrega los registros activos de los ids menores que end, por grupos; check aplica único y tope.
func (s *Store) fillIndex(ix *index, end ID, check bool) error {
	for lo := ID(0); lo < end; lo += compactGroup {
		if err := s.fillGroup(ix, lo, int(min(compactGroup, end-lo)), check); err != nil {
			return err
		}
	}
	return nil
}

// fillGroup agrega al índice los registros activos de n ids desde lo, en un turno de escritura.
func (s *Store) fillGroup(ix *index, lo ID, n int, check bool) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.indexes().get(ix.def.Name) != ix {
		return ErrIndexNotFound
	}
	refs, err := s.refs.get(lo, n)
	if err != nil {
		return err
	}
	seen := map[string]ID{}
	for i, ref := range refs {
		if !ref.active() {
			continue
		}
		id := lo + ID(i)
		rec, data, err := s.readAt(ref)
		if err != nil {
			return err
		}
		if rec.ID != id {
			return ErrCorrupt
		}
		value, err := ix.valueOf(docOf(nil, data))
		if err != nil && check {
			return err
		}
		if value == nil {
			continue
		}
		key := withID(value, id)
		if check {
			if err := s.admitFill(ix, value, key, id, seen); err != nil {
				return err
			}
		}
		ix.m.add(key)
	}
	return ix.m.commit(ix.m.appliedOp())
}

// admitFill revisa al llenar que el valor no lo tenga otro (índice único) y que quepa.
func (s *Store) admitFill(ix *index, value, key []byte, id ID, seen map[string]ID) error {
	if ix.def.Unique && !hasNull(value) {
		if h, ok := seen[string(value)]; ok && h != id {
			return ErrDuplicate
		}
		h, ok, err := ix.m.holder(value)
		if err != nil {
			return err
		}
		if ok && h != id {
			return ErrDuplicate
		}
		seen[string(value)] = id
	}
	return ix.m.admit(key)
}

// finishIndex asegura el índice lleno, lo agrega al .index y lo deja responder consultas.
func (s *Store) finishIndex(ix *index) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	if s.indexes().get(ix.def.Name) != ix {
		return ErrIndexNotFound
	}
	ix.m.ready()
	if err := ix.m.sync(); err != nil {
		return err
	}
	if err := s.writeDefs(s.indexes(), ix); err != nil {
		return err
	}
	ix.building.Store(false)
	return nil
}

// abandon quita un índice que no terminó de crearse y borra su archivo (si DropIndex ya lo quitó, el archivo ya no es
// suyo: puede ser el de otro índice con el mismo nombre).
func (s *Store) abandon(ix *index) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	ix.log = nil
	ix.m.close()
	if s.indexes().get(ix.def.Name) == ix {
		s.ix.Store(s.indexes().without(ix))
		os.Remove(filepath.Join(s.paths.dir(indexDir), s.indexFileName(ix.def)))
	}
}

// dropIndex borra un índice: sale de la lista y del .index, y su archivo se borra (quien lo esté leyendo termina con
// el archivo abierto; lo cierra el recolector de Go).
func (s *Store) dropIndex(name string) error {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	ix := s.indexes().get(name)
	if ix == nil {
		return ErrIndexNotFound
	}
	set := s.indexes().without(ix)
	s.ix.Store(set)
	if err := s.writeDefs(set, nil); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.paths.dir(indexDir), s.indexFileName(ix.def))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(s.paths.dir(indexDir))
}

// indexDefs da las definiciones de los índices, también los que se están llenando.
func (s *Store) indexDefs() []IndexDef {
	out := []IndexDef{}
	for _, ix := range s.indexes().list {
		def := ix.def
		def.Fields = append([]string{}, def.Fields...)
		out = append(out, def)
	}
	return out
}

// readyIndex da un índice que responde consultas.
func (s *Store) readyIndex(name string) (*index, error) {
	if s.closed.Load() {
		return nil, ErrClosed
	}
	ix := s.indexes().get(name)
	if ix == nil {
		return nil, ErrIndexNotFound
	}
	if ix.building.Load() {
		return nil, ErrIndexBuilding
	}
	return ix, nil
}

// readyDerived da un índice que se saca de los datos y responde consultas (Find, Range, Count): no un IndexRaw.
func (s *Store) readyDerived(name string) (*index, error) {
	ix, err := s.readyIndex(name)
	if err == nil && ix.def.Kind == IndexRaw {
		return nil, ErrIndexKind
	}
	return ix, err
}

// find da los ids con un valor (o un prefijo de valores en uno de varios campos), en orden de clave.
func (s *Store) find(name string, value any, limit int) ([]ID, error) {
	ix, err := s.readyDerived(name)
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
	var ids []ID
	err = s.gate.stable(func() (err error) {
		ids, _, err = ix.m.find(query{lo: lo, hi: successor(lo), limit: limit, end: ID(s.st.NextID.Load())})
		return err
	})
	return ids, err
}

// rangeOf da los ids con valores entre from y to (incluidos), en orden, desde el cursor after.
func (s *Store) rangeOf(name string, from, to any, limit int, after []byte) ([]ID, []byte, error) {
	ix, err := s.readyDerived(name)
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
	var ids []ID
	var next []byte
	err = s.gate.stable(func() (err error) {
		ids, next, err = ix.m.find(q)
		return err
	})
	return ids, next, err
}

// count cuenta los registros con un valor (o un prefijo de valores).
func (s *Store) count(name string, value any) (int, error) {
	ix, err := s.readyDerived(name)
	if err != nil {
		return 0, err
	}
	lo, err := ix.prefixOf(value)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.gate.stable(func() (err error) {
		n, err = ix.m.countOf(query{lo: lo, hi: successor(lo), end: ID(s.st.NextID.Load())})
		return err
	})
	return n, err
}

// ---------------------------------------------------------------------------------------------------------------
// Camino de escritura
// ---------------------------------------------------------------------------------------------------------------

// prepare saca, en la goroutine de quien llama, los valores indexados de data (Insert y Update).
func (s *Store) prepare(cmd *command, data any) ([][]byte, error) {
	cmd.set = s.indexes()
	if cmd.set.derived() == 0 || cmd.kind == KindDelete {
		return nil, nil
	}
	return cmd.set.values(docOf(data, cmd.data))
}

// readOld lee, en la goroutine de quien llama, el registro vigente de un Update o Delete y sus claves; el líder las
// usa si el Ref no cambió hasta su lote.
func (s *Store) readOld(cmd *command) {
	if cmd.set.derived() == 0 {
		return
	}
	ref, err := s.refs.one(cmd.id)
	if err != nil {
		return
	}
	if !ref.active() {
		cmd.oldRef, cmd.hasOld = ref, true
		return
	}
	rec, data, err := s.readAt(ref)
	if err != nil || rec.ID != cmd.id {
		return
	}
	values, _ := cmd.set.values(docOf(nil, data))
	cmd.oldRef, cmd.oldKeys, cmd.hasOld = ref, keysWith(values, cmd.id), true
}

// noHolder marca en un lote un valor único que quedó libre.
const noHolder = ^ID(0)

// batchIndex es lo que el líder lleva de los índices durante un lote.
type batchIndex struct {
	set    *indexSet
	held   []map[string]ID // por índice único: valor → id que lo tiene tras los comandos del lote ya planeados
	saving bool            // un grupo en curso: hold anota en undo cómo estaba cada valor
	undo   []heldUndo
}

// heldUndo es cómo estaba un valor único antes de que un comando de un grupo lo tomara o lo soltara.
type heldUndo struct {
	pos   int
	value string
	id    ID
	had   bool
}

// save empieza un grupo (InsertMany o Batch): desde aquí hold anota cómo deshacer. Un bx nil no hace nada.
func (bx *batchIndex) save() {
	if bx != nil {
		bx.saving, bx.undo = true, bx.undo[:0]
	}
}

// restore deshace lo que el grupo anotó en held, del último al primero: un grupo que falla no deja valores tomados.
func (bx *batchIndex) restore() {
	if bx == nil {
		return
	}
	for k := len(bx.undo) - 1; k >= 0; k-- {
		u := bx.undo[k]
		if u.had {
			bx.held[u.pos][u.value] = u.id
		} else {
			delete(bx.held[u.pos], u.value)
		}
	}
	bx.keep()
}

// keep cierra el grupo dejando lo que anotó.
func (bx *batchIndex) keep() {
	if bx != nil {
		bx.saving, bx.undo = false, bx.undo[:0]
	}
}

// newBatchIndex prepara el lote; nil si no hay índices que se saquen de los datos.
func (s *Store) newBatchIndex() *batchIndex {
	set := s.indexes()
	if set.derived() == 0 {
		return nil
	}
	return &batchIndex{set: set, held: make([]map[string]ID, len(set.list))}
}

// prior es el registro vigente de un id antes de un comando.
type prior struct {
	ref  Ref
	data []byte
	keys [][]byte // sus claves, si have
	have bool
}

// priorOf lee el registro vigente del id del comando: del lote si ya lo tocó, si no del .ref; lee los datos si es
// un Delete o si las claves que trajo el comando ya no sirven.
func (s *Store) priorOf(cmd *command, touched map[ID]entry, bx *batchIndex) (prior, error) {
	if t, ok := touched[cmd.id]; ok {
		return prior{ref: t.ref, data: t.data, keys: t.keys, have: true}, nil
	}
	ref, err := s.refs.one(cmd.id)
	if err != nil {
		return prior{}, err
	}
	p := prior{ref: ref}
	if !ref.active() {
		p.have = true
		return p, nil
	}
	if bx != nil && cmd.hasOld && cmd.set == bx.set && cmd.oldRef == ref {
		p.keys, p.have = cmd.oldKeys, true
	}
	if cmd.kind == KindDelete || !p.have {
		rec, data, err := s.readAt(ref)
		if err != nil {
			return p, err
		}
		if rec.ID != cmd.id {
			return p, ErrCorrupt
		}
		p.data = data
	}
	return p, nil
}

/**
* planIndex calcula los cambios de un comando en los índices: quita las claves viejas y agrega las nuevas; rechaza
* el comando, antes de darle un Op, si choca en un índice único o no cabe en un bitmap.
* @param cmd *command
* @param e *entry: recibe los cambios (ix) y las claves nuevas (keys)
* @param old prior: el registro vigente antes del comando
* @param bx *batchIndex
* @return error: ErrDuplicate, ErrIndexFull o ErrIndexKey
**/
func (s *Store) planIndex(cmd *command, e *entry, old prior, bx *batchIndex) error {
	keys, err := s.newKeys(cmd, bx.set)
	if err != nil {
		return err
	}
	oldKeys := old.keys
	if !old.have && old.ref.active() {
		values, _ := bx.set.values(docOf(nil, old.data))
		oldKeys = keysWith(values, cmd.id)
	}
	for i, ix := range bx.set.list {
		n := keyAt(keys, i)
		if n == nil || bytes.Equal(n, keyAt(oldKeys, i)) {
			continue
		}
		if err := s.checkUnique(bx, i, n); err != nil {
			return err
		}
		if err := ix.m.admit(n); err != nil {
			return err
		}
	}
	for i, ix := range bx.set.list {
		o, n := keyAt(oldKeys, i), keyAt(keys, i)
		if bytes.Equal(o, n) {
			continue
		}
		if ix.log != nil {
			ix.log.touch(cmd.id)
		}
		if o != nil {
			e.ix = append(e.ix, ixChange{i, o, false})
			bx.release(i, o)
		}
		if n != nil {
			e.ix = append(e.ix, ixChange{i, n, true})
			bx.claim(i, n)
		}
	}
	e.keys = keys
	return nil
}

// newKeys da las claves nuevas del comando: las que trajo, o calculadas de nuevo si los índices cambiaron.
func (s *Store) newKeys(cmd *command, set *indexSet) ([][]byte, error) {
	if cmd.kind == KindDelete {
		return nil, nil
	}
	if cmd.set == set {
		return cmd.keys, nil
	}
	values, err := set.values(docOf(nil, cmd.data))
	return keysWith(values, cmd.id), err
}

// checkUnique responde ErrDuplicate si otro id tiene el valor de key en el índice único i.
func (s *Store) checkUnique(bx *batchIndex, i int, key []byte) error {
	ix := bx.set.list[i]
	value := key[:len(key)-idBytes]
	if !ix.def.Unique || hasNull(value) || ix.log != nil {
		return nil // uno en construcción en bloque se revisa al terminar
	}
	id := idOf(key)
	if h, ok := bx.held[i][string(value)]; ok {
		if h != noHolder && h != id {
			return ErrDuplicate
		}
		return nil
	}
	h, ok, err := ix.m.holder(value)
	if err != nil {
		return err
	}
	if ok && h != id {
		return ErrDuplicate
	}
	return nil
}

// release anota en el lote que el valor único de key quedó libre.
func (bx *batchIndex) release(i int, key []byte) {
	if !bx.set.list[i].def.Unique {
		return
	}
	value := string(key[:len(key)-idBytes])
	if h, ok := bx.held[i][value]; !ok || h == idOf(key) {
		bx.hold(i, value, noHolder)
	}
}

// claim anota en el lote que el id de key tiene su valor único.
func (bx *batchIndex) claim(i int, key []byte) {
	if bx.set.list[i].def.Unique {
		bx.hold(i, string(key[:len(key)-idBytes]), idOf(key))
	}
}

// hold guarda quién tiene un valor en el lote.
func (bx *batchIndex) hold(i int, value string, id ID) {
	if bx.held[i] == nil {
		bx.held[i] = map[string]ID{}
	}
	if bx.saving {
		prev, had := bx.held[i][value]
		bx.undo = append(bx.undo, heldUndo{i, value, prev, had})
	}
	bx.held[i][value] = id
}

// ixChange es agregar o quitar una clave en el índice pos de la lista del lote.
type ixChange struct {
	pos int
	key []byte
	add bool
}

// stageIndexes escribe en los índices los cambios de un tramo ya escrito (sus registros y sus ops de IndexRaw), sin
// publicarlos (exposeIndexes), y deja como aplicado su último Op; los de un índice que se construye en bloque van a su
// bitácora.
func (s *Store) stageIndexes(chunk, raws []entry) error {
	set := s.indexes()
	if len(set.list) == 0 || len(chunk)+len(raws) == 0 {
		return nil
	}
	for _, e := range raws {
		for _, c := range e.raw.changes {
			if c.add {
				e.raw.ix.m.add(c.key)
			} else {
				e.raw.ix.m.remove(c.key)
			}
		}
	}
	for _, e := range chunk {
		for _, c := range e.ix {
			ix := set.list[c.pos]
			switch {
			case ix.log != nil:
				ix.log.note(c.key, c.add)
			case c.add:
				ix.m.add(c.key)
			default:
				ix.m.remove(c.key)
			}
		}
	}
	last := lastOp(chunk, raws)
	for _, ix := range set.list {
		if ix.log != nil {
			continue
		}
		if err := ix.m.stage(last); err != nil {
			return err
		}
	}
	return nil
}

// exposeIndexes publica en cada índice lo que dejó stageIndexes.
func (s *Store) exposeIndexes() error {
	for _, ix := range s.indexes().list {
		if ix.log != nil {
			continue
		}
		if err := ix.m.expose(); err != nil {
			return err
		}
	}
	return nil
}

// replayIndexes rehace en los índices un tramo de un .wal (sus datos ya están en su lugar): los Op mayores que el
// Applied de cada índice. Un Update quita la clave de su versión anterior, que lee por el Ref que guardó el .wal;
// si no puede, el índice queda para reconstruir.
func (s *Store) replayIndexes(chunk []entry, prevs []Ref) error {
	for _, ix := range s.indexes().list {
		if ix.broken || ix.def.Kind == IndexRaw {
			continue
		}
		applied, last := ix.m.appliedOp(), uint64(0)
		for i, e := range chunk {
			if e.rec.Op <= applied {
				continue
			}
			last = e.rec.Op
			if !s.replayEntry(ix, e, prevs, i) {
				ix.broken = true
				break
			}
		}
		if ix.broken || last == 0 {
			continue
		}
		if err := ix.m.commit(last); err != nil {
			return err
		}
	}
	return nil
}

// replayEntry anota en un índice los cambios de un registro del .wal; false si no puede saber la versión anterior.
func (s *Store) replayEntry(ix *index, e entry, prevs []Ref, i int) bool {
	id := e.rec.ID
	if e.rec.Kind == KindUpdate {
		if prevs == nil {
			return false
		}
		if prevs[i].active() {
			rec, data, err := s.readAt(prevs[i])
			if err != nil || rec.ID != id {
				return false
			}
			if k := ix.keyOf(data, id); k != nil {
				ix.m.remove(k)
			}
		}
	}
	k := ix.keyOf(e.data, id)
	switch {
	case k == nil:
	case e.rec.Kind == KindDelete:
		ix.m.remove(k)
	default:
		ix.m.add(k)
	}
	return true
}
