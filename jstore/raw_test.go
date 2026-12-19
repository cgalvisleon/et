package jstore

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rawModel es lo que debería tener un IndexRaw: (clave, id) → valor.
type rawModel map[string]RawEntry

func (m rawModel) put(key []byte, id ID, value []byte) {
	m[fmt.Sprintf("%x/%d", key, id)] = RawEntry{Key: bytes.Clone(key), ID: id, Value: bytes.Clone(value)}
}

func (m rawModel) del(key []byte, id ID) {
	delete(m, fmt.Sprintf("%x/%d", key, id))
}

// sorted da las entradas en orden de clave y luego de id, con una comparación independiente del escape del árbol.
func (m rawModel) sorted(lo, hi []byte, prefix []byte) []RawEntry {
	out := []RawEntry{}
	for _, e := range m {
		switch {
		case prefix != nil && !bytes.HasPrefix(e.Key, prefix):
		case prefix == nil && lo != nil && bytes.Compare(e.Key, lo) < 0:
		case prefix == nil && hi != nil && bytes.Compare(e.Key, hi) >= 0:
		default:
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b RawEntry) int {
		if c := bytes.Compare(a.Key, b.Key); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func sameEntries(t *testing.T, what string, got, want []RawEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d entradas, quería %d", what, len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i].Key, want[i].Key) || got[i].ID != want[i].ID || !bytes.Equal(got[i].Value, want[i].Value) {
			t.Fatalf("%s: entrada %d = %q/%d/%q, quería %q/%d/%q", what, i, got[i].Key, got[i].ID, got[i].Value,
				want[i].Key, want[i].ID, want[i].Value)
		}
	}
}

// scanAllRaw lee todo un rango por páginas de limit con el cursor.
func scanAllRaw(t *testing.T, s *Store, name string, q RawQuery, limit int) []RawEntry {
	t.Helper()
	out := []RawEntry{}
	q.Limit = limit
	for {
		page, next, err := s.ScanRaw(name, q)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, page...)
		if next == nil {
			return out
		}
		if len(page) != limit {
			t.Fatalf("página de %d con cursor, quería %d", len(page), limit)
		}
		q.After = next
	}
}

// checkRaw compara un IndexRaw entero (hacia adelante y al revés) y su cuenta con el modelo.
func checkRaw(t *testing.T, s *Store, name string, m rawModel) {
	t.Helper()
	want := m.sorted(nil, nil, nil)
	sameEntries(t, name+" adelante", scanAllRaw(t, s, name, RawQuery{}, 7), want)
	back := slices.Clone(want)
	slices.Reverse(back)
	sameEntries(t, name+" al revés", scanAllRaw(t, s, name, RawQuery{Reverse: true}, 5), back)
	if n, err := s.RawCount(name); err != nil || n != len(want) {
		t.Fatalf("%s: RawCount %d %v, quería %d", name, n, err, len(want))
	}
}

func createRaw(t *testing.T, s *Store, name string, unique bool) {
	t.Helper()
	if err := s.CreateIndex(IndexDef{Name: name, Kind: IndexRaw, Unique: unique}); err != nil {
		t.Fatal(err)
	}
}

func TestRawCommands(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	if err := s.CreateIndex(IndexDef{Name: "x", Kind: IndexRaw, Fields: []string{"a"}}); !errors.Is(err, ErrIndexDef) {
		t.Fatalf("IndexRaw con Fields: %v", err)
	}
	createRaw(t, s, "pk", true)
	createRaw(t, s, "rel", false)
	if err := s.CreateIndex(IndexDef{Name: "code", Fields: []string{"code"}, Kind: IndexSorted}); err != nil {
		t.Fatal(err)
	}
	pk, rel := rawModel{}, rawModel{}

	// claves con 0x00 y prefijos: el orden es el de los bytes de la clave
	keys := [][]byte{{}, {0}, {0, 0}, {0, 1}, []byte("a"), []byte("a\x00"), []byte("a\x00b"), []byte("a\x01"), []byte("ab"), {0xFF}, {0xFF, 0}}
	for i, k := range keys {
		if err := s.IndexPut("pk", k, ID(100+i), []byte(fmt.Sprintf("v%d", i))); err != nil {
			t.Fatal(err)
		}
		pk.put(k, ID(100+i), []byte(fmt.Sprintf("v%d", i)))
		for id := ID(3); id > 0; id-- { // ids al revés: el orden por id no es el de llegada
			if err := s.IndexPut("rel", k, id, nil); err != nil {
				t.Fatal(err)
			}
			rel.put(k, id, nil)
		}
	}
	checkRaw(t, s, "pk", pk)
	checkRaw(t, s, "rel", rel)

	// único: la clave es de un solo id
	if err := s.IndexPut("pk", []byte("a"), 7, nil); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("clave de otro: %v", err)
	}
	if err := s.IndexPut("pk", []byte("a"), 104, []byte("nuevo")); err != nil { // el dueño cambia el valor
		t.Fatal(err)
	}
	pk.put([]byte("a"), 104, []byte("nuevo"))
	if v, ok, err := s.RawValue("pk", []byte("a"), 104); err != nil || !ok || string(v) != "nuevo" {
		t.Fatalf("RawValue %q %v %v", v, ok, err)
	}
	if id, ok, err := s.RawOwner("pk", []byte("a\x00")); err != nil || !ok || id != 105 {
		t.Fatalf("RawOwner %d %v %v", id, ok, err)
	}
	if _, ok, err := s.RawOwner("pk", []byte("zz")); err != nil || ok {
		t.Fatalf("RawOwner de una clave que no está: %v %v", ok, err)
	}
	// Release: solo suelta el dueño
	if found, err := s.IndexDel("pk", []byte("ab"), 1); err != nil || found {
		t.Fatalf("IndexDel de otro dueño: %v %v", found, err)
	}
	if found, err := s.IndexDel("pk", []byte("ab"), 108); err != nil || !found {
		t.Fatalf("IndexDel del dueño: %v %v", found, err)
	}
	pk.del([]byte("ab"), 108)
	if err := s.IndexPut("pk", []byte("ab"), 1, nil); err != nil { // libre: otro la toma
		t.Fatal(err)
	}
	pk.put([]byte("ab"), 1, nil)
	// múltiple: una clave, varios ids con sus valores
	if err := s.IndexPut("rel", []byte("a"), 2, []byte("dos")); err != nil {
		t.Fatal(err)
	}
	rel.put([]byte("a"), 2, []byte("dos"))
	got, err := s.RawGet("rel", []byte("a"), 10)
	if err != nil {
		t.Fatal(err)
	}
	sameEntries(t, "RawGet", got, rel.sorted([]byte("a"), []byte("a\x00"), nil))
	if found, err := s.IndexDel("rel", []byte("a"), 9); err != nil || found {
		t.Fatalf("IndexDel de lo que no está: %v %v", found, err)
	}
	checkRaw(t, s, "pk", pk)
	checkRaw(t, s, "rel", rel)

	// tamaños y tipos
	if err := s.IndexPut("rel", bytes.Repeat([]byte{1}, MaxRawSize), 1, nil); err != nil {
		t.Fatalf("en el tope: %v", err)
	}
	rel.put(bytes.Repeat([]byte{1}, MaxRawSize), 1, nil)
	if err := s.IndexPut("rel", bytes.Repeat([]byte{0}, MaxRawSize/2), 1, []byte("x")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("los 0x00 cuentan doble: %v", err)
	}
	if err := s.IndexPut("rel", []byte("k"), 1, make([]byte, MaxRawSize)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("valor muy largo: %v", err)
	}
	if err := s.IndexPut("code", []byte("k"), 1, nil); !errors.Is(err, ErrIndexKind) {
		t.Fatalf("IndexPut en un ordenado: %v", err)
	}
	if err := s.IndexPut("nada", []byte("k"), 1, nil); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("IndexPut sin índice: %v", err)
	}
	if _, _, err := s.ScanRaw("code", RawQuery{Limit: 1}); !errors.Is(err, ErrIndexKind) {
		t.Fatalf("ScanRaw en un ordenado: %v", err)
	}
	if _, err := s.Find("pk", "a", 1); !errors.Is(err, ErrIndexKind) {
		t.Fatalf("Find en un IndexRaw: %v", err)
	}
	if _, _, err := s.ScanRaw("pk", RawQuery{}); !errors.Is(err, ErrCount) {
		t.Fatalf("ScanRaw sin Limit: %v", err)
	}
	// un documento no toca los IndexRaw y los índices de los datos siguen igual
	if _, err := s.Insert(map[string]any{"code": "c1"}); err != nil {
		t.Fatal(err)
	}
	checkRaw(t, s, "rel", rel)
	verify(t, s)

	// reabrir
	s.Close()
	s = openTest(t, s.paths.root, 0)
	checkRaw(t, s, "pk", pk)
	checkRaw(t, s, "rel", rel)
	if defs := s.Indexes(); len(defs) != 3 || defs[0].Kind != IndexRaw || !defs[0].Unique {
		t.Fatalf("Indexes %+v", defs)
	}
}

func TestRawScan(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	createRaw(t, s, "r", false)
	m := rawModel{}
	r := rand.New(rand.NewSource(1))
	alphabet := []byte{0, 1, 'a', 'b', 0xFF}
	randKey := func() []byte {
		k := make([]byte, r.Intn(4))
		for i := range k {
			k[i] = alphabet[r.Intn(len(alphabet))]
		}
		return k
	}
	ops := []BatchOp{}
	for i := range 3000 {
		k, id := randKey(), ID(r.Intn(20))
		if r.Intn(4) == 0 {
			ops = append(ops, BatchOp{Kind: KindIndexDel, Index: "r", Key: k, ID: id})
			m.del(k, id)
		} else {
			v := []byte(nil)
			if r.Intn(2) == 0 {
				v = fmt.Appendf(nil, "v%d", i)
			}
			ops = append(ops, BatchOp{Kind: KindIndexPut, Index: "r", Key: k, ID: id, Value: v})
			m.put(k, id, v)
		}
		if len(ops) == 100 {
			if _, err := s.Batch(ops); err != nil {
				t.Fatal(err)
			}
			ops = ops[:0]
		}
	}
	checkRaw(t, s, "r", m)
	for range 200 {
		a, b := randKey(), randKey()
		if bytes.Compare(a, b) > 0 {
			a, b = b, a
		}
		p := randKey()
		// [a, b), prefijo y clave exacta, adelante y al revés
		want := m.sorted(a, b, nil)
		sameEntries(t, "rango", scanAllRaw(t, s, "r", RawQuery{Ranges: []RawRange{{From: a, To: b}}}, 3), want)
		slices.Reverse(want)
		sameEntries(t, "rango al revés", scanAllRaw(t, s, "r", RawQuery{Ranges: []RawRange{{From: a, To: b}}, Reverse: true}, 3), want)
		sameEntries(t, "prefijo", scanAllRaw(t, s, "r", RawQuery{Ranges: []RawRange{{Prefix: p}}}, 4), m.sorted(nil, nil, p))
		if n, err := s.RawCount("r", RawRange{Prefix: p}); err != nil || n != len(m.sorted(nil, nil, p)) {
			t.Fatalf("RawCount prefijo %d %v", n, err)
		}
		exact, err := s.RawGet("r", a, MaxCount)
		if err != nil {
			t.Fatal(err)
		}
		sameEntries(t, "exacta", exact, m.sorted(a, append(bytes.Clone(a), 0), nil))
		// varios rangos que se tocan: sin repetidos y en orden
		c, d := randKey(), randKey()
		if bytes.Compare(c, d) > 0 {
			c, d = d, c
		}
		union := rawModel{}
		for _, e := range append(m.sorted(a, b, nil), append(m.sorted(c, d, nil), m.sorted(nil, nil, p)...)...) {
			union.put(e.Key, e.ID, e.Value)
		}
		q := RawQuery{Ranges: []RawRange{{From: c, To: d}, {Prefix: p}, {From: a, To: b}}}
		want = union.sorted(nil, nil, nil)
		sameEntries(t, "varios rangos", scanAllRaw(t, s, "r", q, 6), want)
		slices.Reverse(want)
		q.Reverse = true
		sameEntries(t, "varios rangos al revés", scanAllRaw(t, s, "r", q, 6), want)
		if n, err := s.RawCount("r", q.Ranges...); err != nil || n != len(want) {
			t.Fatalf("RawCount varios %d %v, quería %d", n, err, len(want))
		}
	}
	// desde y hasta abiertos
	sameEntries(t, "desde", scanAllRaw(t, s, "r", RawQuery{Ranges: []RawRange{{From: []byte("a")}}}, 50), m.sorted([]byte("a"), nil, nil))
	sameEntries(t, "hasta", scanAllRaw(t, s, "r", RawQuery{Ranges: []RawRange{{To: []byte("a")}}}, 50), m.sorted(nil, []byte("a"), nil))
}

func TestRawBatch(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	createRaw(t, s, "pk", true)
	if err := s.CreateIndex(IndexDef{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true}); err != nil {
		t.Fatal(err)
	}
	// documento y su clave en un comando: Of da el id del Insert
	ids, err := s.Batch([]BatchOp{
		{Kind: KindInsert, Data: map[string]any{"code": "a"}},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("A"), Of: 1, Value: []byte("va")},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("B"), Of: 4},
		{Kind: KindInsert, Data: map[string]any{"code": "b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := rawModel{}
	m.put([]byte("A"), ids[0], []byte("va"))
	m.put([]byte("B"), ids[1], nil)
	checkRaw(t, s, "pk", m)
	len0 := s.Len()

	// falla a medias (la clave B es de otro): no queda nada, ni el documento ni las claves ya planeadas
	_, err = s.Batch([]BatchOp{
		{Kind: KindInsert, Data: map[string]any{"code": "c"}},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("C"), Of: 1},
		{Kind: KindIndexDel, Index: "pk", Key: []byte("A"), ID: ids[0]},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("B"), ID: 999},
	})
	var oe *OpError
	if !errors.As(err, &oe) || oe.Index != 3 || !errors.Is(err, ErrDuplicate) {
		t.Fatalf("Batch con clave de otro: %v", err)
	}
	if s.Len() != len0 {
		t.Fatalf("Len %d, quería %d", s.Len(), len0)
	}
	if n, _ := s.Count("code", "c"); n != 0 {
		t.Fatal("quedó el documento de un Batch que falló")
	}
	checkRaw(t, s, "pk", m)

	// dentro de un Batch: soltar y tomar la misma clave, y poner y quitar
	if _, err := s.Batch([]BatchOp{
		{Kind: KindIndexDel, Index: "pk", Key: []byte("B"), ID: ids[1]},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("B"), ID: 999, Value: []byte("otro")},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("tmp"), ID: 5},
		{Kind: KindIndexDel, Index: "pk", Key: []byte("tmp"), ID: 5},
		{Kind: KindDelete, ID: ids[1]},
	}); err != nil {
		t.Fatal(err)
	}
	m.del([]byte("B"), ids[1])
	m.put([]byte("B"), 999, []byte("otro"))
	checkRaw(t, s, "pk", m)
	// dos ops de un Batch no pueden tomar la misma clave
	_, err = s.Batch([]BatchOp{
		{Kind: KindIndexPut, Index: "pk", Key: []byte("D"), ID: 1},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("D"), ID: 2},
	})
	if !errors.As(err, &oe) || oe.Index != 1 || !errors.Is(err, ErrDuplicate) {
		t.Fatalf("misma clave dos veces: %v", err)
	}
	// Of inválido, índice que no existe
	for _, op := range []BatchOp{
		{Kind: KindIndexPut, Index: "pk", Key: []byte("E"), Of: 2},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("E"), Of: 5},
		{Kind: KindIndexPut, Index: "nada", Key: []byte("E")},
	} {
		if _, err := s.Batch([]BatchOp{{Kind: KindUpdate, ID: ids[0], Data: map[string]any{"code": "a"}}, op}); !errors.As(err, &oe) || oe.Index != 1 {
			t.Fatalf("op inválida %+v: %v", op, err)
		}
	}
	checkRaw(t, s, "pk", m)
	// un Batch solo de claves
	if _, err := s.Batch([]BatchOp{{Kind: KindIndexPut, Index: "pk", Key: []byte("F"), ID: 6}}); err != nil {
		t.Fatal(err)
	}
	m.put([]byte("F"), 6, nil)
	checkRaw(t, s, "pk", m)
	verify(t, s)
}

// rawEngine abre el motor de prueba con un IndexRaw único «pk» en a y uno múltiple «rel» en b.
func rawEngine(t *testing.T, dir string) (*Engine, []*Store) {
	t.Helper()
	e, stores := openEngineTest(t, dir, 0)
	for _, def := range []struct {
		s      *Store
		name   string
		unique bool
	}{{stores[0], "pk", true}, {stores[1], "rel", false}} {
		if slices.ContainsFunc(def.s.Indexes(), func(d IndexDef) bool { return d.Name == def.name }) {
			continue
		}
		createRaw(t, def.s, def.name, def.unique)
	}
	return e, stores
}

func TestRawEngineBatch(t *testing.T) {
	e, stores := rawEngine(t, t.TempDir())
	defer e.Close()
	a, b, c := stores[0], stores[1], stores[2]
	ids, err := e.Batch([]EngineOp{
		{Store: a, Kind: KindInsert, Data: "doc a"},
		{Store: a, Kind: KindIndexPut, Index: "pk", Key: []byte("k1"), Of: 1},
		{Store: b, Kind: KindIndexPut, Index: "rel", Key: []byte("a→c"), Of: 1, Value: []byte("enlace")},
		{Store: c, Kind: KindInsert, Data: "doc c"},
	})
	if err != nil {
		t.Fatal(err)
	}
	pk, rel := rawModel{}, rawModel{}
	pk.put([]byte("k1"), ids[0], nil)
	rel.put([]byte("a→c"), ids[0], []byte("enlace"))
	checkRaw(t, a, "pk", pk)
	checkRaw(t, b, "rel", rel)
	lens := e.Lens()
	// falla en la última op: no queda nada en ningún store
	_, err = e.Batch([]EngineOp{
		{Store: c, Kind: KindInsert, Data: "otro c"},
		{Store: b, Kind: KindIndexPut, Index: "rel", Key: []byte("x"), ID: 1},
		{Store: b, Kind: KindIndexDel, Index: "rel", Key: []byte("a→c"), ID: ids[0]},
		{Store: a, Kind: KindIndexPut, Index: "pk", Key: []byte("k1"), ID: 77},
	})
	var oe *OpError
	if !errors.As(err, &oe) || oe.Index != 3 || !errors.Is(err, ErrDuplicate) {
		t.Fatalf("e.Batch que falla: %v", err)
	}
	if got := e.Lens(); got["c"] != lens["c"] {
		t.Fatalf("Lens %v, quería %v", got, lens)
	}
	checkRaw(t, a, "pk", pk)
	checkRaw(t, b, "rel", rel)
	// un *Store de otro motor
	other, err := Open(Options{Dir: t.TempDir(), Model: "x"})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := e.Batch([]EngineOp{{Store: other, Kind: KindIndexPut, Index: "pk", Key: []byte("k")}}); !errors.Is(err, ErrEngine) {
		t.Fatalf("store de otro motor: %v", err)
	}
}

// keepWals corre fn (un settle) y devuelve los .wal del store que había: una caída antes de borrarlos.
func keepWals(t *testing.T, s *Store, fn func()) {
	t.Helper()
	restoreFiles(t, filepath.Join(s.paths.dir(walDir), "*"+extWal), fn)
}

// keepEngineWals es keepWals con los .wal del motor.
func keepEngineWals(t *testing.T, dir string, fn func()) {
	t.Helper()
	restoreFiles(t, filepath.Join(dir, engineWalDir, "*"+extWal), fn)
}

// restoreFiles guarda los archivos de un patrón, corre fn y los escribe otra vez.
func restoreFiles(t *testing.T, pattern string, fn func()) {
	t.Helper()
	files, _ := filepath.Glob(pattern)
	saved := map[string][]byte{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		saved[f] = b
	}
	if len(saved) == 0 {
		t.Fatal("sin .wal que guardar")
	}
	fn()
	for f, b := range saved {
		if err := os.WriteFile(f, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// soloCrash simula un corte de un store solo: lo suelta sin asegurar nada (sus .wal quedan).
func soloCrash(s *Store) {
	s.closed.Store(true)
	s.release()
}

// cutWal corta el .wal: cut < 0 = a la mitad, si no le quita cut bytes.
func cutWal(t *testing.T, path string, cut int64) {
	t.Helper()
	if cut == 0 {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	size := info.Size() - cut
	if cut < 0 {
		size = info.Size() / 2
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

var rawCrashCases = []struct {
	name    string
	cut     int64 // bytes que se le quitan al .wal del lote (-1 = la mitad)
	lose    bool  // los archivos de datos pierden lo que no tuvo fsync
	applied bool
	settled bool // el settle aseguró todo (también el IndexRaw) pero la caída fue antes de borrar el .wal
}{
	{"antes_del_fsync", -1, true, false, false},
	{"cola_jraw_rota", 5, true, false, false}, // los registros enteros, la cola «JRAW» no: el lote nunca se confirmó
	{"tras_el_fsync", 0, true, true, false},
	{"aplicado", 0, false, true, false},
	{"asegurado_sin_borrar_wal", 0, false, true, true},
}

func TestRawCrash(t *testing.T) {
	for _, tc := range rawCrashCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			createRaw(t, s, "pk", true)
			createIndexes(t, s)
			base, err := s.Batch([]BatchOp{
				{Kind: KindInsert, Data: doc("x1", 1, 1, "active")},
				{Kind: KindIndexPut, Index: "pk", Key: []byte("x1"), Of: 1},
				{Kind: KindInsert, Data: doc("x2", 1, 2, "active")},
				{Kind: KindIndexPut, Index: "pk", Key: []byte("x2"), Of: 3},
			})
			if err != nil {
				t.Fatal(err)
			}
			before := rawModel{}
			before.put([]byte("x1"), base[0], nil)
			before.put([]byte("x2"), base[1], nil)
			after := rawModel{}
			after.put([]byte("x1"), base[0], []byte("cambió"))
			ids, err := s.Batch([]BatchOp{
				{Kind: KindInsert, Data: doc("y", 2, 1, "pending")},
				{Kind: KindIndexPut, Index: "pk", Key: []byte("y"), Of: 1, Value: []byte("nuevo")},
				{Kind: KindIndexPut, Index: "pk", Key: []byte("x1"), ID: base[0], Value: []byte("cambió")},
				{Kind: KindDelete, ID: base[1]},
				{Kind: KindIndexDel, Index: "pk", Key: []byte("x2"), ID: base[1]},
			})
			if err != nil {
				t.Fatal(err)
			}
			after.put([]byte("y"), ids[0], []byte("nuevo"))
			wal := s.paths.wal(s.st.Batch)
			if tc.settled {
				keepWals(t, s, func() {
					s.w.mu.Lock()
					defer s.w.mu.Unlock()
					if err := s.settle(); err != nil {
						t.Fatal(err)
					}
				})
			}
			soloCrash(s)
			cutWal(t, wal, tc.cut)
			if tc.lose {
				loseData(t, dir, "m")
			}
			s = openTest(t, dir, 0)
			defer s.Close()
			want, live := before, base
			if tc.applied {
				want, live = after, []ID{base[0], ids[0]}
			}
			checkRaw(t, s, "pk", want)
			for _, k := range want {
				if ok, _ := s.Exists(k.ID); !ok {
					t.Fatalf("la clave %q apunta a %d, que no está", k.Key, k.ID)
				}
			}
			if int(s.Len()) != len(live) {
				t.Fatalf("Len %d, quería %d", s.Len(), len(live))
			}
			verify(t, s)
		})
	}
}

func TestRawEngineCrash(t *testing.T) {
	for _, tc := range rawCrashCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e, stores := rawEngine(t, dir)
			a, b := stores[0], stores[1]
			ids, err := e.Batch([]EngineOp{
				{Store: a, Kind: KindInsert, Data: "a1"},
				{Store: a, Kind: KindIndexPut, Index: "pk", Key: []byte("a1"), Of: 1},
				{Store: b, Kind: KindIndexPut, Index: "rel", Key: []byte("r"), Of: 1, Value: []byte("1")},
			})
			if err != nil {
				t.Fatal(err)
			}
			pk0, rel0 := rawModel{}, rawModel{}
			pk0.put([]byte("a1"), ids[0], nil)
			rel0.put([]byte("r"), ids[0], []byte("1"))
			ids2, err := e.Batch([]EngineOp{
				{Store: stores[2], Kind: KindInsert, Data: "c1"},
				{Store: a, Kind: KindIndexPut, Index: "pk", Key: []byte("c1"), Of: 1},
				{Store: b, Kind: KindIndexDel, Index: "rel", Key: []byte("r"), ID: ids[0]},
				{Store: b, Kind: KindIndexPut, Index: "rel", Key: []byte("r"), ID: 42, Value: []byte("2")},
			})
			if err != nil {
				t.Fatal(err)
			}
			pk1, rel1 := rawModel{}, rawModel{}
			pk1.put([]byte("a1"), ids[0], nil)
			pk1.put([]byte("c1"), ids2[0], nil)
			rel1.put([]byte("r"), 42, []byte("2"))
			wal := lastEngineWal(t, dir)
			if tc.settled {
				keepEngineWals(t, dir, func() {
					e.w.mu.Lock()
					defer e.w.mu.Unlock()
					if err := e.w.settle(); err != nil {
						t.Fatal(err)
					}
				})
			}
			crashEngine(e)
			cutWal(t, wal, tc.cut)
			if tc.lose {
				for _, m := range engineModels {
					loseData(t, dir, m)
				}
			}
			e, stores = rawEngine(t, dir)
			pk, rel, nc := pk0, rel0, 0
			if tc.applied {
				pk, rel, nc = pk1, rel1, 1
			}
			checkRaw(t, stores[0], "pk", pk)
			checkRaw(t, stores[1], "rel", rel)
			if int(stores[2].Len()) != nc {
				t.Fatalf("Len de c %d, quería %d", stores[2].Len(), nc)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			// Doctor de cada store: un IndexRaw no se saca de los datos, queda perdido
			for _, m := range engineModels {
				if err := DoctorEngine(EngineOptions{Dir: dir}, m); err != nil {
					t.Fatal(err)
				}
			}
			e, stores = rawEngine(t, dir)
			defer e.Close()
			if _, err := stores[0].RawCount("pk"); !errors.Is(err, ErrIndexLost) {
				t.Fatalf("tras DoctorEngine: %v", err)
			}
			refill(t, stores[0], "pk", pk)
			checkRaw(t, stores[0], "pk", pk)
		})
	}
}

// refill llena de nuevo un IndexRaw perdido con lo del modelo.
func refill(t *testing.T, s *Store, name string, m rawModel) {
	t.Helper()
	if err := s.IndexPut(name, []byte("k"), 1, nil); !errors.Is(err, ErrIndexLost) {
		t.Fatalf("IndexPut en un perdido: %v", err)
	}
	if err := s.RawReady(name); !errors.Is(err, ErrIndexLost) {
		t.Fatalf("RawReady sin RawReset: %v", err)
	}
	if err := s.RawReset(name); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ScanRaw(name, RawQuery{Limit: 1}); !errors.Is(err, ErrIndexBuilding) {
		t.Fatalf("ScanRaw llenándose: %v", err)
	}
	ops := []BatchOp{}
	for _, e := range m {
		ops = append(ops, BatchOp{Kind: KindIndexPut, Index: name, Key: e.Key, ID: e.ID, Value: e.Value})
	}
	if len(ops) > 0 {
		if _, err := s.Batch(ops); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RawReady(name); err != nil {
		t.Fatal(err)
	}
}

func TestRawLost(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createRaw(t, s, "r", false)
	m := rawModel{}
	for i := range 50 {
		k := fmt.Appendf(nil, "k%03d", i)
		if err := s.IndexPut("r", k, ID(i), nil); err != nil {
			t.Fatal(err)
		}
		m.put(k, ID(i), nil)
	}
	s.Close()
	// Doctor: perdido; RawReset sin RawReady y una caída: sigue perdido
	if err := Doctor(Options{Dir: dir, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	if _, _, err := s.ScanRaw("r", RawQuery{Limit: 1}); !errors.Is(err, ErrIndexLost) {
		t.Fatalf("tras Doctor: %v", err)
	}
	if err := s.RawReset("r"); err != nil {
		t.Fatal(err)
	}
	if err := s.IndexPut("r", []byte("medio"), 1, nil); err != nil {
		t.Fatal(err)
	}
	soloCrash(s)
	s = openTest(t, dir, 0)
	if _, err := s.RawCount("r"); !errors.Is(err, ErrIndexLost) {
		t.Fatalf("caída llenándose: %v", err)
	}
	refill(t, s, "r", m)
	checkRaw(t, s, "r", m)
	s.Close()
	s = openTest(t, dir, 0)
	checkRaw(t, s, "r", m)
	s.Close()
	// encabezado dañado (las dos copias): perdido al abrir
	path := s.paths.indexFile("r", extRaw)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt(make([]byte, 2*stateCopy), 0)
	f.Close()
	s = openTest(t, dir, 0)
	defer s.Close()
	if _, err := s.RawCount("r"); !errors.Is(err, ErrIndexLost) {
		t.Fatalf("encabezado dañado: %v", err)
	}
	refill(t, s, "r", m)
	checkRaw(t, s, "r", m)
}

func TestRawCompactDrop(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	defer s.Close()
	createRaw(t, s, "r", true)
	m := rawModel{}
	pad := bytes.Repeat([]byte("v"), 200)
	for i := 0; i < 20_000; i += 500 {
		ops := []BatchOp{}
		for k := i; k < i+500; k++ {
			ops = append(ops, BatchOp{Kind: KindIndexPut, Index: "r", Key: fmt.Appendf(nil, "%08d", k*7919%20_000), ID: ID(k), Value: pad})
		}
		if _, err := s.Batch(ops); err != nil {
			t.Fatal(err)
		}
	}
	ops := []BatchOp{}
	for k := range 20_000 {
		key := fmt.Appendf(nil, "%08d", k*7919%20_000)
		switch {
		case k%10 == 0:
			m.put(key, ID(k), pad)
		case k%1000 == 1:
			if found, err := s.IndexDel("r", key, ID(k)); err != nil || !found {
				t.Fatalf("IndexDel %d: %v %v", k, found, err)
			}
		default:
			ops = append(ops, BatchOp{Kind: KindIndexDel, Index: "r", Key: key, ID: ID(k)})
		}
		if len(ops) == 500 || k == 19_999 {
			if _, err := s.Batch(ops); err != nil {
				t.Fatal(err)
			}
			ops = ops[:0]
		}
	}
	ix := s.indexes().get("r")
	before, _ := ix.m.fileSize()
	if err := s.Compact(false); err != nil {
		t.Fatal(err)
	}
	after, _ := ix.m.fileSize()
	if after*2 >= before {
		t.Fatalf("Compact no achicó el IndexRaw: %d → %d B", before, after)
	}
	checkRaw(t, s, "r", m)
	s.Close()
	s = openTest(t, dir, 0)
	checkRaw(t, s, "r", m)
	if err := s.DropIndex("r"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.paths.indexFile("r", extRaw)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DropIndex dejó el archivo: %v", err)
	}
	if _, err := s.RawCount("r"); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("tras DropIndex: %v", err)
	}
	createRaw(t, s, "r", true) // otro con el mismo nombre nace vacío
	checkRaw(t, s, "r", rawModel{})
}

// TestRawConcurrent: escritores que mueven saldo entre cuentas con un Batch (dos UpdateIf de documentos y sus dos
// entradas en un IndexRaw con el saldo como valor) y otros que toman y sueltan claves de un único, contra lectores que
// suman los valores del IndexRaw: la suma nunca cambia (ScanRaw no ve un Batch a medias).
func TestRawConcurrent(t *testing.T) {
	const accounts, start = 40, 1000
	dir := t.TempDir()
	e, stores := rawEngine(t, dir)
	docs, keys := stores[2], stores[1]
	ops := []EngineOp{}
	for i := range accounts {
		ops = append(ops, EngineOp{Store: docs, Kind: KindInsert, Data: balanceDoc(start)},
			EngineOp{Store: keys, Kind: KindIndexPut, Index: "rel", Key: []byte("saldo"), Of: 2*i + 1, Value: balanceValue(start)})
	}
	if _, err := e.Batch(ops); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	var moves, readings atomic.Int64
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for !stop.Load() {
				from, to := ID(r.Intn(accounts)), ID(r.Intn(accounts))
				if from == to {
					continue
				}
				recs, err := docs.ReadMany([]ID{from, to})
				if err != nil {
					t.Error(err)
					return
				}
				bf, bt := balanceOf(recs[0].Data), balanceOf(recs[1].Data)
				x := r.Intn(10)
				_, err = e.Batch([]EngineOp{
					{Store: docs, Kind: KindUpdate, ID: from, IfOp: recs[0].Op, Data: balanceDoc(bf - x)},
					{Store: keys, Kind: KindIndexPut, Index: "rel", Key: []byte("saldo"), ID: from, Value: balanceValue(bf - x)},
					{Store: docs, Kind: KindUpdate, ID: to, IfOp: recs[1].Op, Data: balanceDoc(bt + x)},
					{Store: keys, Kind: KindIndexPut, Index: "rel", Key: []byte("saldo"), ID: to, Value: balanceValue(bt + x)},
				})
				if errors.Is(err, ErrConflict) {
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				moves.Add(1)
			}
		}()
	}
	for w := range 4 { // único: cada escritor toma y suelta claves; ninguna queda con dos dueños
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(100 + w)))
			for !stop.Load() {
				k := fmt.Appendf(nil, "u%d", r.Intn(8))
				if err := stores[0].IndexPut("pk", k, ID(w), nil); err != nil && !errors.Is(err, ErrDuplicate) {
					t.Error(err)
					return
				}
				if _, err := stores[0].IndexDel("pk", k, ID(w)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				entries, _, err := keys.ScanRaw("rel", RawQuery{Limit: accounts})
				if err != nil {
					t.Error(err)
					return
				}
				sum := 0
				for _, en := range entries {
					sum += int(int64(binary.BigEndian.Uint64(en.Value)))
				}
				if len(entries) != accounts || sum != accounts*start {
					t.Errorf("ScanRaw vio %d cuentas con suma %d, quería %d", len(entries), sum, accounts*start)
					return
				}
				readings.Add(1)
			}
		}()
	}
	time.Sleep(1500 * time.Millisecond)
	stop.Store(true)
	wg.Wait()
	if moves.Load() == 0 || readings.Load() == 0 {
		t.Fatalf("movimientos %d, lecturas %d", moves.Load(), readings.Load())
	}
	// al final el IndexRaw dice lo mismo que los documentos, y ninguna clave del único quedó tomada
	check := func() {
		entries, _, err := keys.ScanRaw("rel", RawQuery{Limit: accounts})
		if err != nil {
			t.Fatal(err)
		}
		recs, err := docs.ReadMany(func() []ID {
			ids := []ID{}
			for _, en := range entries {
				ids = append(ids, en.ID)
			}
			return ids
		}())
		if err != nil {
			t.Fatal(err)
		}
		for i, en := range entries {
			if int(int64(binary.BigEndian.Uint64(en.Value))) != balanceOf(recs[i].Data) {
				t.Fatalf("cuenta %d: IndexRaw %d, documento %d", en.ID, int64(binary.BigEndian.Uint64(en.Value)), balanceOf(recs[i].Data))
			}
		}
		if n, err := stores[0].RawCount("pk"); err != nil || n != 0 {
			t.Fatalf("único: quedaron %d claves (%v)", n, err)
		}
	}
	check()
	t.Logf("%d movimientos, %d lecturas", moves.Load(), readings.Load())
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, stores = rawEngine(t, dir)
	defer e.Close()
	docs, keys = stores[2], stores[1]
	check()
}

func balanceValue(n int) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(int64(n)))
}

// TestRawBench mide Insert/s con 256 escritores: un documento por Batch, sin claves, con una y con dos claves crudas
// (una en un único, la llave primaria, y otra en uno múltiple), en un store solo y en un motor.
func TestRawBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	const writers = 256
	pad := string(bytes.Repeat([]byte("j"), 150))
	for _, engine := range []bool{false, true} {
		for keys := range 3 {
			dir := t.TempDir()
			var s *Store
			var e *Engine
			if engine {
				var err error
				if e, err = OpenEngine(EngineOptions{Dir: dir}); err != nil {
					t.Fatal(err)
				}
				if s, err = e.Open("docs"); err != nil {
					t.Fatal(err)
				}
			} else {
				s = openTest(t, dir, 0)
			}
			createRaw(t, s, "pk", true)
			createRaw(t, s, "by_tenant", false)
			var seq atomic.Int64
			rate := benchLoop(t, writers, func(int) error {
				i := seq.Add(1)
				code := fmt.Appendf(nil, "%016x", uint64(i)*0x9E3779B97F4A7C15)
				ops := []BatchOp{{Kind: KindInsert, Data: map[string]any{"code": string(code), "tenant_id": i % 20, "pad": pad}}}
				if keys >= 1 {
					ops = append(ops, BatchOp{Kind: KindIndexPut, Index: "pk", Key: code, Of: 1})
				}
				if keys >= 2 {
					ops = append(ops, BatchOp{Kind: KindIndexPut, Index: "by_tenant", Key: fmt.Appendf(nil, "t%02d/%s", i%20, code), Of: 1})
				}
				_, err := s.Batch(ops)
				return err
			})
			where := "store solo"
			if engine {
				where = "motor     "
				e.Close()
			} else {
				s.Close()
			}
			t.Logf("%s  %d claves crudas: %8.0f Batch/s (un documento cada uno)", where, keys, rate)
		}
	}
}
