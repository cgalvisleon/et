package jstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Índices de prueba: un único por código, uno compuesto (tenant, n) y un bitmap por estado.
var testIndexes = []IndexDef{
	{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true},
	{Name: "tenant_n", Fields: []string{"tenant", "meta.n"}, Kind: IndexSorted},
	{Name: "status", Fields: []string{"status"}, Kind: IndexBitmap},
}

var statuses = []string{"active", "archived", "pending", "canceled"}

// doc arma un documento de prueba.
func doc(code string, tenant, n int, status string) map[string]any {
	return map[string]any{"code": code, "tenant": fmt.Sprintf("t%d", tenant), "meta": map[string]any{"n": n}, "status": status}
}

func createIndexes(t *testing.T, s *Store) {
	t.Helper()
	for _, def := range testIndexes {
		if err := s.CreateIndex(def); err != nil {
			t.Fatalf("CreateIndex %s: %v", def.Name, err)
		}
	}
}

var codeSeq atomic.Int64

// fillDocs inserta n documentos con workers escritores, actualiza uno de cada 3 (cambia código, n y estado) y elimina
// uno de cada 5.
func fillDocs(t *testing.T, s *Store, n, workers int) {
	t.Helper()
	ids := make([]ID, n)
	each(t, n, workers, func(i int) error {
		var err error
		ids[i], err = s.Insert(doc(fmt.Sprintf("c%06d", codeSeq.Add(1)), i%4, i%17, statuses[i%3]))
		return err
	})
	slices.Sort(ids)
	each(t, (n+2)/3, workers, func(k int) error {
		id := ids[3*k]
		return s.Update(id, doc(fmt.Sprintf("u%06d", id), int(id)%4, 100+int(id)%7, statuses[3]))
	})
	each(t, (n+4)/5, workers, func(k int) error {
		return s.Delete(ids[5*k])
	})
}

// each corre fn(0..n-1) con workers goroutines.
func each(t *testing.T, n, workers int, fn func(int) error) {
	t.Helper()
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int(next.Add(1) - 1); i < n; i = int(next.Add(1) - 1) {
				if err := fn(i); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
}

// verify compara cada índice con lo que dicen los datos: el ordenado completo con Range, el bitmap con Find y Count
// por valor.
func verify(t *testing.T, s *Store) {
	t.Helper()
	docs := map[ID]any{}
	for from := ID(0); ; {
		rows, next, err := s.ReadFrom(from, 500)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			docs[r.ID] = docOf(nil, r.Data)
		}
		if next == 0 {
			break
		}
		from = next
	}
	for _, ix := range s.indexes().list {
		switch ix.def.Kind {
		case IndexSorted:
			verifySorted(t, s, ix, docs)
		case IndexBitmap:
			verifyBitmap(t, s, ix, docs)
		}
	}
}

func verifySorted(t *testing.T, s *Store, ix *index, docs map[ID]any) {
	t.Helper()
	keys := [][]byte{}
	for id, d := range docs {
		if v, _ := ix.valueOf(d); v != nil {
			keys = append(keys, withID(v, id))
		}
	}
	slices.SortFunc(keys, bytes.Compare)
	want := make([]ID, len(keys))
	for i, k := range keys {
		want[i] = idOf(k)
	}
	got := []ID{}
	var after []byte
	for {
		ids, next, err := s.Range(ix.def.Name, nil, nil, 97, after)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids...)
		if next == nil {
			break
		}
		after = next
	}
	if !slices.Equal(got, want) {
		t.Fatalf("índice %s: Range dio %d ids, quería %d\n%v\n%v", ix.def.Name, len(got), len(want), head(got), head(want))
	}
}

func verifyBitmap(t *testing.T, s *Store, ix *index, docs map[ID]any) {
	t.Helper()
	want := map[string][]ID{}
	for id, d := range docs {
		if v, ok := scalar(fieldOf(d, ix.paths[0])); ok && v != nil {
			want[fmt.Sprint(v)] = append(want[fmt.Sprint(v)], id)
		}
	}
	for _, st := range statuses {
		w := want[st]
		slices.Sort(w)
		got, err := s.Find(ix.def.Name, st, MaxCount)
		if err != nil {
			t.Fatal(err)
		}
		n, err := s.Count(ix.def.Name, st)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, w) || n != len(w) {
			t.Fatalf("bitmap %s=%s: Find %d ids, Count %d; quería %d\n%v\n%v", ix.def.Name, st, len(got), n, len(w), head(got), head(w))
		}
	}
}

func head(ids []ID) []ID {
	return ids[:min(len(ids), 20)]
}

func TestIndexCommands(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	createIndexes(t, s)
	fillDocs(t, s, 300, 16)
	verify(t, s)

	r7, _ := s.Read(7)
	var d7 map[string]any
	json.Unmarshal(r7.Data, &d7)
	ids, err := s.Find("code", d7["code"], 10)
	if err != nil || !slices.Equal(ids, []ID{7}) {
		t.Fatalf("Find code: %v %v", ids, err)
	}
	// compuesto: prefijo de un campo y rango sobre el segundo
	ids, err = s.Find("tenant_n", []any{"t1", 1}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		r, _ := s.Read(id)
		var d map[string]any
		json.Unmarshal(r.Data, &d)
		if d["tenant"] != "t1" || d["meta"].(map[string]any)["n"] != 1.0 {
			t.Fatalf("Find tenant_n [t1 1] dio %s", r.Data)
		}
	}
	ids, _, err = s.Range("tenant_n", []any{"t2", 100}, []any{"t2", 103}, 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := s.Count("tenant_n", "t2")
	if len(ids) == 0 || n == 0 || len(ids) > n {
		t.Fatalf("Range t2 100..103: %d ids, Count t2 %d", len(ids), n)
	}
	if _, _, err := s.Range("status", "a", "z", 10, nil); !errors.Is(err, ErrIndexKind) {
		t.Fatalf("Range en un bitmap: %v", err)
	}
	if _, err := s.Find("nada", 1, 10); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("Find sin índice: %v", err)
	}
	if err := s.CreateIndex(testIndexes[0]); !errors.Is(err, ErrIndexExists) {
		t.Fatalf("CreateIndex repetido: %v", err)
	}
	for _, bad := range []IndexDef{{Name: "x y", Fields: []string{"a"}, Kind: IndexSorted}, {Name: "b", Fields: []string{"a", "b"}, Kind: IndexBitmap},
		{Name: "c", Fields: []string{"a"}, Kind: IndexBitmap, Unique: true}, {Name: "d", Kind: IndexSorted}, {Name: "e", Fields: []string{"a..b"}, Kind: IndexSorted}} {
		if err := s.CreateIndex(bad); !errors.Is(err, ErrIndexDef) {
			t.Fatalf("CreateIndex %+v: %v", bad, err)
		}
	}
	if got := s.Indexes(); len(got) != 3 || got[1].Fields[1] != "meta.n" {
		t.Fatalf("Indexes: %+v", got)
	}
}

func TestIndexValues(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	if err := s.CreateIndex(IndexDef{Name: "v", Fields: []string{"v"}, Kind: IndexSorted}); err != nil {
		t.Fatal(err)
	}
	values := []any{-1e300, -2.5, -1, 0, 0.5, 1, 2, 1e300, "", "a", "a\x00", "a\x00b", "ab", "b", false, true}
	order := map[string]int{}
	for _, v := range rand.New(rand.NewSource(1)).Perm(len(values)) {
		id, err := s.Insert(map[string]any{"v": values[v]})
		if err != nil {
			t.Fatal(err)
		}
		order[fmt.Sprint(id)] = v
	}
	s.Insert(map[string]any{"w": 1})        // sin el campo: no entra
	s.Insert(map[string]any{"v": nil})      // null: no entra
	s.Insert(map[string]any{"v": []any{1}}) // lista: no entra
	ids, _, err := s.Range("v", nil, nil, 100, nil)
	if err != nil || len(ids) != len(values) {
		t.Fatalf("Range: %d ids %v", len(ids), err)
	}
	// falso < verdadero < números < textos
	want := []int{14, 15, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}
	for i, id := range ids {
		if order[fmt.Sprint(id)] != want[i] {
			t.Fatalf("posición %d: valor %v, quería %v", i, values[order[fmt.Sprint(id)]], values[want[i]])
		}
	}
	if ids, _ := s.Find("v", int64(2), 10); len(ids) != 1 {
		t.Fatalf("Find 2 (int64) = 2.0: %v", ids)
	}
	if _, err := s.Insert(map[string]any{"v": string(bytes.Repeat([]byte("x"), 2000))}); !errors.Is(err, ErrIndexKey) {
		t.Fatalf("valor muy largo: %v", err)
	}
	if _, err := s.Find("v", map[string]any{"a": 1}, 10); !errors.Is(err, ErrIndexValue) {
		t.Fatalf("Find con un objeto: %v", err)
	}
	// compuesto con un campo ausente: entra con null en ese lugar, y un único no lo compara
	if err := s.CreateIndex(IndexDef{Name: "ab", Fields: []string{"a", "b"}, Kind: IndexSorted, Unique: true}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Insert(map[string]any{"a": "x"}); err != nil {
			t.Fatalf("único con null: %v", err)
		}
	}
	if n, _ := s.Count("ab", "x"); n != 2 {
		t.Fatalf("Count ab x = %d", n)
	}
	// bitmap: tope de valores distintos
	if err := s.CreateIndex(IndexDef{Name: "bm", Fields: []string{"k"}, Kind: IndexBitmap}); err != nil {
		t.Fatal(err)
	}
	for i := range bmSlots {
		if _, err := s.Insert(map[string]any{"k": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Insert(map[string]any{"k": "otro"}); !errors.Is(err, ErrIndexFull) {
		t.Fatalf("bitmap lleno: %v", err)
	}
	if _, err := s.Insert(map[string]any{"k": 3}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Count("bm", 3); n != 2 {
		t.Fatalf("Count bm 3 = %d", n)
	}
}

func TestIndexUnique(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	createIndexes(t, s)
	a, _ := s.Insert(doc("A", 1, 1, "active"))
	b, _ := s.Insert(doc("B", 1, 2, "active"))
	if _, err := s.Insert(doc("A", 2, 3, "active")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("Insert duplicado: %v", err)
	}
	if err := s.Update(b, doc("A", 1, 2, "active")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("Update a un valor tomado: %v", err)
	}
	if err := s.Update(a, doc("A", 1, 9, "pending")); err != nil {
		t.Fatalf("Update que conserva su valor: %v", err)
	}
	if err := s.Delete(a); err != nil {
		t.Fatal(err)
	}
	c, err := s.Insert(doc("A", 3, 3, "active"))
	if err != nil {
		t.Fatalf("Insert del valor que liberó un Delete: %v", err)
	}
	if ids, _ := s.Find("code", "A", 10); !slices.Equal(ids, []ID{c}) {
		t.Fatalf("Find A: %v", ids)
	}
	// muchos a la vez con el mismo valor (caen en el mismo lote): gana uno
	var ok, dup atomic.Int32
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Insert(doc("Z", 1, 1, "active"))
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrDuplicate):
				dup.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || dup.Load() != 63 {
		t.Fatalf("mismo valor a la vez: %d bien, %d duplicados", ok.Load(), dup.Load())
	}
	// un lote que libera y toma el mismo valor: b pasa a «B2» y otro toma «B»
	var wg2 sync.WaitGroup
	errs := make([]error, 2)
	wg2.Add(2)
	go func() { defer wg2.Done(); errs[0] = s.Update(b, doc("B2", 1, 2, "active")) }()
	go func() {
		defer wg2.Done()
		for {
			_, err := s.Insert(doc("B", 1, 2, "active"))
			if !errors.Is(err, ErrDuplicate) {
				errs[1] = err
				return
			}
		}
	}()
	wg2.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("liberar y tomar: %v", errs)
	}
	verify(t, s)
	// CreateIndex único sobre datos con repetidos
	if err := s.CreateIndex(IndexDef{Name: "tenant_u", Fields: []string{"tenant"}, Kind: IndexSorted, Unique: true}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("único con repetidos: %v", err)
	}
	if len(s.Indexes()) != 3 {
		t.Fatalf("el índice fallido quedó: %+v", s.Indexes())
	}
}

// TestIndexOnline crea los índices mientras escritores insertan, actualizan y eliminan, y lectores consultan.
func TestIndexOnline(t *testing.T) {
	s := openTest(t, t.TempDir(), 256<<10)
	defer s.Close()
	fillDocs(t, s, 3000, 32)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var codes atomic.Int64
	codes.Store(100000)
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g)))
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				var err error
				switch i % 3 {
				case 0:
					_, err = s.Insert(doc(fmt.Sprintf("c%d", codes.Add(1)), rnd.Intn(4), rnd.Intn(50), statuses[rnd.Intn(4)]))
				case 1:
					id := ID(rnd.Intn(3000))
					err = s.Update(id, doc(fmt.Sprintf("c%d", codes.Add(1)), rnd.Intn(4), rnd.Intn(50), statuses[rnd.Intn(4)]))
				default:
					err = s.Delete(ID(rnd.Intn(3000)))
					if errors.Is(err, ErrNotFound) {
						err = nil
					}
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() { // lectores: un índice en construcción responde ErrIndexBuilding o no existe aún
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, def := range testIndexes {
					_, err := s.Find(def.Name, "t1", 50)
					if def.Kind == IndexSorted {
						_, _, err = s.Range(def.Name, nil, nil, 50, nil)
					}
					if err != nil && !errors.Is(err, ErrIndexBuilding) && !errors.Is(err, ErrIndexNotFound) {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	createIndexes(t, s)
	time.Sleep(200 * time.Millisecond) // escrituras con los índices ya listos
	close(stop)
	wg.Wait()
	verify(t, s)
}

func TestIndexReopen(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	fillDocs(t, s, 500, 16)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	if s.rebuilt != 0 || s.replayed != 0 {
		t.Fatalf("tras cerrar bien no se rehace nada: %d reconstruidos, %d rehechos", s.rebuilt, s.replayed)
	}
	verify(t, s)
	fillDocs(t, s, 50, 4)
}

func TestIndexCrash(t *testing.T) {
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprintf("pierde=%v", lose), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			createIndexes(t, s)
			fillDocs(t, s, 10, 1) // 16 lotes: menos de syncEvery
			crash(t, s, lose)
			s = openTest(t, dir, 0)
			defer s.Close()
			if s.replayed != 16 || s.rebuilt != 0 {
				t.Fatalf("rehízo %d registros y reconstruyó %d índices; quería 16 y 0", s.replayed, s.rebuilt)
			}
			verify(t, s)
		})
	}
}

// TestIndexCrashLater: la caída llega después de un fsync de los índices; los .wal pendientes se rehacen sobre él.
func TestIndexCrashLater(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	fillDocs(t, s, 40, 1) // 40 + 14 + 8 lotes: un fsync en el lote 32
	crash(t, s, false)
	s = openTest(t, dir, 0)
	defer s.Close()
	if s.rebuilt != 0 {
		t.Fatalf("reconstruyó %d índices", s.rebuilt)
	}
	verify(t, s)
}

func TestIndexRepair(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 4<<10)
	createIndexes(t, s)
	fillDocs(t, s, 200, 16)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	p := paths{dir, "m"}
	// un encabezado dañado: Open reconstruye ese índice
	os.WriteFile(p.indexFile("code", extBtree), []byte("basura"), 0o644)
	os.WriteFile(filepath.Join(p.dir(indexDir), "m-viejo.btree"), []byte("huérfano"), 0o644)
	s = openTest(t, dir, 4<<10)
	if s.rebuilt != 1 {
		t.Fatalf("reconstruyó %d índices, quería 1", s.rebuilt)
	}
	if _, err := os.Stat(filepath.Join(p.dir(indexDir), "m-viejo.btree")); !os.IsNotExist(err) {
		t.Fatalf("el archivo huérfano quedó: %v", err)
	}
	verify(t, s)
	fillDocs(t, s, 20, 1)
	crash(t, s, false)
	// Doctor: sin .ref ni .state, reconstruye todo, también los índices
	os.Remove(p.ref())
	os.Remove(p.state())
	if err := Doctor(Options{Dir: dir, Model: "m", SegmentSize: 4 << 10}); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 4<<10)
	defer s.Close()
	verify(t, s)
}

func TestDropIndex(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	fillDocs(t, s, 100, 16)
	if err := s.DropIndex("tenant_n"); err != nil {
		t.Fatal(err)
	}
	if err := s.DropIndex("tenant_n"); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("DropIndex dos veces: %v", err)
	}
	if _, err := s.Find("tenant_n", "t1", 1); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("Find tras DropIndex: %v", err)
	}
	if _, err := os.Stat(s.paths.indexFile("tenant_n", extBtree)); !os.IsNotExist(err) {
		t.Fatalf("el archivo quedó: %v", err)
	}
	fillDocs(t, s, 10, 4) // escrituras sin ese índice
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	if len(s.Indexes()) != 2 {
		t.Fatalf("Indexes tras reabrir: %+v", s.Indexes())
	}
	if err := s.CreateIndex(testIndexes[1]); err != nil {
		t.Fatal(err)
	}
	verify(t, s)
}

// TestIndexShrink: actualizaciones al azar hacen crecer el ordenado copy-on-write; Compact lo deja denso.
func TestIndexShrink(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	if err := s.CreateIndex(IndexDef{Name: "n", Fields: []string{"n"}, Kind: IndexSorted}); err != nil {
		t.Fatal(err)
	}
	each(t, 2000, 32, func(i int) error {
		_, err := s.Insert(map[string]any{"n": i})
		return err
	})
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g)))
			for range 150 {
				id := ID(rnd.Int63n(2000))
				if err := s.Update(id, map[string]any{"n": g*100000 + int(id)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	ix := s.indexes().get("n").m.(*btree)
	before, _ := ix.fileSize()
	ix.pages += 4 * ix.live // como si hubiera crecido: fuerza el umbral
	if err := s.Compact(false); err != nil {
		t.Fatal(err)
	}
	after, _ := s.indexes().get("n").m.fileSize()
	if after >= before {
		t.Fatalf("el índice no bajó: %d → %d", before, after)
	}
	verify(t, s)
	for i := range 100 {
		s.Update(ID(i), map[string]any{"n": -i})
	}
	verify(t, s)
}

// JSTORE_BENCH=1 go test -run TestIndexBench -v ./jstore
func TestIndexBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	cases := []struct {
		name string
		defs []IndexDef
	}{
		{"sin índices", nil},
		{"1 ordenado", []IndexDef{{Name: "created", Fields: []string{"created_at"}, Kind: IndexSorted}}},
		{"1 ordenado único", []IndexDef{{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true}}},
		{"3 índices", []IndexDef{
			{Name: "tenant_created", Fields: []string{"tenant_id", "created_at"}, Kind: IndexSorted},
			{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true},
			{Name: "status", Fields: []string{"status"}, Kind: IndexBitmap}}},
	}
	const writers = 256
	for _, c := range cases {
		dir := t.TempDir()
		s := openTest(t, dir, 0)
		for _, def := range c.defs {
			if err := s.CreateIndex(def); err != nil {
				t.Fatal(err)
			}
		}
		var seq atomic.Int64
		var n atomic.Int64
		pad := string(bytes.Repeat([]byte("j"), 150))
		start := time.Now()
		var wg sync.WaitGroup
		for range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Since(start) < 3*time.Second {
					i := seq.Add(1)
					d := map[string]any{"code": fmt.Sprintf("%016x", uint64(i)*0x9E3779B97F4A7C15), "tenant_id": fmt.Sprintf("t%02d", i%20),
						"created_at": time.Now().UTC().Format(time.RFC3339Nano), "status": statuses[i%4], "pad": pad}
					if _, err := s.Insert(d); err != nil {
						t.Error(err)
						return
					}
					n.Add(1)
				}
			}()
		}
		wg.Wait()
		secs := time.Since(start).Seconds()
		total := n.Load()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		t0 := time.Now()
		s = openTest(t, dir, 0)
		openTime := time.Since(t0)
		runtime.ReadMemStats(&m1)
		line := fmt.Sprintf("%-17s %8.0f Insert/s  (%d registros)  Open %v  heap al abrir +%d KB", c.name, float64(total)/secs, total, openTime.Round(time.Microsecond), (int64(m1.HeapAlloc)-int64(m0.HeapAlloc))/1024)
		for _, ix := range s.indexes().list {
			size, _ := ix.m.fileSize()
			line += fmt.Sprintf("\n    %-15s %7.1f MB (en disco %.1f MB)", ix.def.Name, float64(size)/(1<<20), float64(diskSize(s.paths.indexFile(ix.def.Name, filepath.Ext(s.indexFileName(ix.def)))))/(1<<20))
			lat := benchQueries(t, s, ix.def)
			line += "  " + lat
		}
		if len(c.defs) > 0 {
			before := map[string]int64{}
			for _, ix := range s.indexes().list {
				before[ix.def.Name], _ = ix.m.fileSize()
			}
			t1 := time.Now()
			if err := s.Compact(false); err != nil {
				t.Fatal(err)
			}
			line += fmt.Sprintf("\n    Compact %v:", time.Since(t1).Round(time.Millisecond))
			for _, ix := range s.indexes().list {
				size, _ := ix.m.fileSize()
				line += fmt.Sprintf(" %s %.1f→%.1f MB", ix.def.Name, float64(before[ix.def.Name])/(1<<20), float64(size)/(1<<20))
			}
			line += "\n    DropIndex + CreateIndex en línea:"
			for _, def := range c.defs {
				t2 := time.Now()
				if err := s.DropIndex(def.Name); err != nil {
					t.Fatal(err)
				}
				if err := s.CreateIndex(def); err != nil {
					t.Fatal(err)
				}
				size, _ := s.indexes().get(def.Name).m.fileSize()
				line += fmt.Sprintf(" %s %v (%.1f MB)", def.Name, time.Since(t2).Round(time.Millisecond), float64(size)/(1<<20))
			}
		}
		s.Close()
		t.Log(line)
	}
}

// benchQueries mide la latencia media de Find (y Range en un ordenado) con valores que existen.
func benchQueries(t *testing.T, s *Store, def IndexDef) string {
	const rounds = 2000
	values := []any{}
	rows, _, _ := s.ReadFrom(0, 2000)
	for _, r := range rows {
		values = append(values, fieldOf(docOf(nil, r.Data), splitPath(def.Fields)[0]))
	}
	if len(values) == 0 {
		return ""
	}
	start := time.Now()
	for i := range rounds {
		if _, err := s.Find(def.Name, values[i%len(values)], 10); err != nil {
			t.Fatal(err)
		}
	}
	out := fmt.Sprintf("Find(10) %v", (time.Since(start) / rounds).Round(100*time.Nanosecond))
	if def.Kind == IndexSorted {
		start = time.Now()
		for i := range rounds {
			if _, _, err := s.Range(def.Name, values[i%len(values)], nil, 100, nil); err != nil {
				t.Fatal(err)
			}
		}
		out += fmt.Sprintf("  Range(100) %v", (time.Since(start) / rounds).Round(100*time.Nanosecond))
	} else {
		start = time.Now()
		for i := range 50 {
			if _, err := s.Count(def.Name, values[i%len(values)]); err != nil {
				t.Fatal(err)
			}
		}
		out += fmt.Sprintf("  Count %v", (time.Since(start) / 50).Round(time.Microsecond))
	}
	return out
}
