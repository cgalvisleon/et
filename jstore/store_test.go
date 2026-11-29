package jstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// openStore abre un store en dir como el nodo node.
func openStore(t *testing.T, opts Options) *Store {
	t.Helper()
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// payload da datos distintos por id y versión.
func payload(id ID, v int) []byte {
	return []byte(fmt.Sprintf("id %d versión %d", id, v))
}

// crash cierra los archivos sin checkpoint, como si el proceso muriera.
func crash(s *Store) {
	s.mu.Lock()
	s.closed = true
	s.shut.Store(true)
	s.mu.Unlock()
	s.bg.Wait()
	s.release()
}

// idsOf da los ids de los registros.
func idsOf(recs []Record) []ID {
	out := make([]ID, len(recs))
	for i, r := range recs {
		out[i] = r.ID
	}
	return out
}

// mustGet lee un id con ese status y verifica sus datos (nil = que no esté).
func mustGet(t *testing.T, s *Store, id ID, status int8, want []byte) {
	t.Helper()
	recs, err := s.Get(id, 1, status)
	if err != nil {
		t.Fatal(err)
	}
	if want == nil {
		if len(recs) != 0 {
			t.Fatalf("Get(%d, %d) = %q, no debía estar", id, status, recs[0].Data)
		}
		return
	}
	if len(recs) != 1 || string(recs[0].Data) != string(want) {
		t.Fatalf("Get(%d, %d) = %v, se esperaba %q", id, status, recs, want)
	}
}

func TestStoreCRUD(t *testing.T) {
	s := openStore(t, Options{RefsDir: t.TempDir(), Version: 7})
	defer s.Close()

	for i := 0; i < 5; i++ {
		id, err := s.Put(payload(ID(i), 1))
		if err != nil || id != ID(i) {
			t.Fatalf("Put = %d, %v", id, err)
		}
	}
	if err := s.Set(1, payload(1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(2); err != nil {
		t.Fatal(err)
	}

	recs, err := s.Get(0, 5, Active)
	if err != nil || fmt.Sprint(idsOf(recs)) != "[0 1 3 4]" {
		t.Fatalf("Get activos = %v, %v", idsOf(recs), err)
	}
	if recs[0].Version != 7 {
		t.Fatalf("Version = %d", recs[0].Version)
	}
	mustGet(t, s, 1, Active, payload(1, 2))
	mustGet(t, s, 2, Deleted, payload(2, 1))

	if err := s.Restore(2); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 2, Active, payload(2, 1))
	if err := s.Restore(2); err != nil {
		t.Fatalf("Restore de un activo: %v", err)
	}

	// Fuera de lo usado del bloque: ErrNotFound sin leer.
	for _, err := range []error{s.Set(5, nil), s.Remove(99), s.Restore(5)} {
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("id sin usar: %v", err)
		}
	}
	if _, err := s.Get(0, 0, Active); !errors.Is(err, ErrCount) {
		t.Fatalf("Get n = 0: %v", err)
	}
}

func TestStoreData(t *testing.T) {
	s := openStore(t, Options{RefsDir: t.TempDir()})
	defer s.Close()

	cases := []struct {
		data any
		want string
	}{
		{[]byte("bytes"), "bytes"},
		{"texto", "texto"},
		{json.RawMessage(`{"a":1}`), `{"a":1}`},
		{map[string]any{"a": 1}, `{"a":1}`},
		{struct{ A int }{1}, `{"A":1}`},
		{nil, ""},
	}
	for _, c := range cases {
		id, err := s.Put(c.data)
		if err != nil {
			t.Fatalf("Put(%T): %v", c.data, err)
		}
		mustGet(t, s, id, Active, []byte(c.want))
	}
	if err := s.Set(0, 3.5); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 0, Active, []byte("3.5"))

	// Un valor que no se codifica no llega al segmento ni gasta un id.
	if _, err := s.Put(make(chan int)); err == nil {
		t.Fatal("Put de un canal sin error")
	}
	if err := s.Set(0, func() {}); err == nil {
		t.Fatal("Set de una función sin error")
	}
	if id, _ := s.Put("x"); id != ID(len(cases)) {
		t.Fatalf("el id siguió en %d", id)
	}
}

func TestStoreRead(t *testing.T) {
	s := openStore(t, Options{RefsDir: t.TempDir(), ReadPage: PageSize})
	defer s.Close()
	for i := 0; i < 1000; i++ {
		if _, err := s.Put(payload(ID(i), 1)); err != nil {
			t.Fatal(err)
		}
	}
	s.Remove(10)

	all, err := s.Read(0, 0, 0)
	if err != nil || len(all) != 999 || all[0].ID != 0 {
		t.Fatalf("Read de todo = %d, %v", len(all), err)
	}
	// offset es una posición entre los activos: el id 10 eliminado no cuenta.
	some, _ := s.Read(5, 10, 0)
	if len(some) != 10 || some[0].ID != 5 || some[9].ID != 15 {
		t.Fatalf("Read 10 desde la posición 5 = %v", idsOf(some))
	}
	if one, _ := s.Read(10, 1, 0); len(one) != 1 || one[0].ID != 11 {
		t.Fatalf("Read de la posición 10 = %v", idsOf(one))
	}
	if tail, _ := s.Read(998, 0, 0); len(tail) != 1 || tail[0].ID != 999 {
		t.Fatalf("Read del último = %v", idsOf(tail))
	}
	if past, _ := s.Read(999, 0, 0); len(past) != 0 {
		t.Fatalf("Read más allá del último = %v", idsOf(past))
	}
	if _, err := s.Read(-1, 0, 0); !errors.Is(err, ErrCount) {
		t.Fatalf("Read con offset negativo: %v", err)
	}
	upto, _ := s.Read(0, 0, 20)
	if len(upto) != 19 || upto[18].ID != 19 {
		t.Fatalf("Read hasta 20 = %v", idsOf(upto))
	}
}

func TestStoreCrashReplay(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{RefsDir: dir})
	for i := 0; i < 5; i++ {
		s.Put(payload(ID(i), 1))
	}
	s.Set(3, payload(3, 2))
	s.Remove(4)
	crash(s)

	// Una cola rota al final del segmento se corta al abrir.
	f, _ := os.OpenFile(filepath.Join(dir, "segment-00-000000"), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("JRECbasura"))
	f.Close()

	s = openStore(t, Options{RefsDir: dir})
	defer s.Close()
	mustGet(t, s, 3, Active, payload(3, 2))
	mustGet(t, s, 4, Deleted, payload(4, 1))
	if id, _ := s.Put(payload(5, 1)); id != 5 {
		t.Fatalf("el id sigue en %d", id)
	}
}

func TestStoreGroupCommit(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{RefsDir: dir})

	// 32 escritores a la vez; algunos registros de 300 KB llenan el búfer de anexados (pendMax) antes del fsync.
	var mu sync.Mutex
	want := map[ID][]byte{}
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				data := []byte(fmt.Sprintf("escritor %d registro %d", g, i))
				if i%10 == 0 {
					data = append(data, make([]byte, 300<<10)...)
				}
				id, err := s.Put(data)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				want[id] = data
				mu.Unlock()
			}
		}(g)
	}
	wg.Wait()

	// Lo confirmado es durable aunque el proceso muera sin checkpoint.
	crash(s)
	s = openStore(t, Options{RefsDir: dir})
	defer s.Close()
	if len(want) != 32*40 {
		t.Fatalf("ids distintos = %d", len(want))
	}
	for id, data := range want {
		recs, err := s.Get(id, 1, Active)
		if err != nil || len(recs) != 1 || string(recs[0].Data) != string(data) {
			t.Fatalf("id %d después de la caída: %v", id, err)
		}
	}
}

func TestStoreBlocks(t *testing.T) {
	old := blockSize
	blockSize = PerPage
	defer func() { blockSize = old }()

	dir := t.TempDir()
	s := openStore(t, Options{RefsDir: dir})
	var wg sync.WaitGroup
	for g := 0; g < 30; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := s.Put([]byte("x")); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	recs, err := s.Get(0, 1500, Active)
	if err != nil || len(recs) != 1500 || recs[1499].ID != 1499 {
		t.Fatalf("1500 ids en 3 bloques: %d, %v", len(recs), err)
	}
	if n, _ := s.states.count(); n < 3 {
		t.Fatalf("bloques registrados = %d", n)
	}
	s.Close()

	s = openStore(t, Options{RefsDir: dir})
	defer s.Close()
	if id, _ := s.Put(nil); id != 1500 {
		t.Fatalf("al reabrir sigue en %d", id)
	}
	if err := s.Set(1499, []byte("y")); err != nil {
		t.Fatalf("Set en un bloque lleno: %v", err)
	}
}

func TestStoreNodes(t *testing.T) {
	dir := t.TempDir()
	s0 := openStore(t, Options{RefsDir: dir, Node: 0})
	s1 := openStore(t, Options{RefsDir: dir, Node: 1})

	a, _ := s0.Put([]byte("del nodo 0"))
	b, _ := s1.Put([]byte("del nodo 1"))
	if blockOf(a) == blockOf(b) {
		t.Fatalf("dos nodos en el mismo bloque: %d %d", a, b)
	}
	if err := s1.Set(a, nil); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("Set de un id ajeno: %v", err)
	}
	if err := s0.Compact(true); !errors.Is(err, ErrBusy) {
		t.Fatalf("Compact con otro nodo abierto: %v", err)
	}
	if _, err := Open(Options{RefsDir: dir, Node: 0}); !errors.Is(err, ErrLocked) {
		t.Fatalf("el mismo nodo dos veces: %v", err)
	}

	// Lo que escribe un nodo lo leen los demás cuando su cola llega a refs.
	s0.Close()
	mustGet(t, s1, a, Active, []byte("del nodo 0"))
	if err := s1.Compact(true); err != nil {
		t.Fatalf("Compact solo: %v", err)
	}
	s1.Close()
}

func TestStoreCompact(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{RefsDir: dir, SegmentSize: 4 << 10})
	defer s.Close()
	for i := 0; i < 100; i++ {
		s.Put(payload(ID(i), 1))
	}
	for i := 0; i < 50; i++ {
		s.Set(ID(i), payload(ID(i), 2))
	}
	s.Remove(60)
	s.Remove(61)

	if err := s.Compact(true); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 10, Active, payload(10, 2))
	mustGet(t, s, 70, Active, payload(70, 1))
	mustGet(t, s, 60, Deleted, payload(60, 1))
	if ref, _, _ := s.refs.entry(60); ref.File != FileBackup {
		t.Fatalf("el eliminado no pasó al backup: %+v", ref)
	}

	// Un restaurado se lee del backup hasta el próximo Compact, que lo trae al segmento.
	if err := s.Restore(60); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 60, Active, payload(60, 1))
	if err := s.Compact(true); err != nil {
		t.Fatal(err)
	}
	if ref, _, _ := s.refs.entry(60); ref.File != FileSegment || ref.Status != Active {
		t.Fatalf("el restaurado no volvió al segmento: %+v", ref)
	}

	// Sin backup, el eliminado se descarta: su entrada queda como hueco y no se puede restaurar.
	s.Remove(70)
	if err := s.Compact(false); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 70, Deleted, nil)
	if err := s.Restore(70); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Restore de un descartado: %v", err)
	}
	mustGet(t, s, 61, Deleted, payload(61, 1)) // lo que ya estaba en el backup no se toca
	recs, _ := s.Read(0, 0, 0)
	if len(recs) != 98 {
		t.Fatalf("activos después de compactar = %d", len(recs))
	}
}

func TestStoreRecover(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, Options{RefsDir: dir})
	for i := 0; i < 20; i++ {
		s.Put(payload(ID(i), 1))
	}
	s.Set(5, payload(5, 2))
	s.Remove(6)
	s.Remove(7)
	s.Restore(7)
	s.Compact(true)
	s.Remove(8)
	s.Close()

	// refs se pierde: Open solo relee desde el último checkpoint, Recover lo rehace todo.
	if err := os.Truncate(filepath.Join(dir, "refs"), 0); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, Options{RefsDir: dir})
	defer s.Close()
	mustGet(t, s, 5, Active, nil)
	if err := s.Recover(); err != nil {
		t.Fatal(err)
	}
	mustGet(t, s, 5, Active, payload(5, 2))
	mustGet(t, s, 6, Deleted, payload(6, 1))
	mustGet(t, s, 7, Active, payload(7, 1))
	mustGet(t, s, 8, Deleted, payload(8, 1))
	if id, _ := s.Put(nil); id != 20 {
		t.Fatalf("después de Recover el id sigue en %d", id)
	}
}

// TestGroupCommitBench mide Put/s con 1 a 256 escritores; solo con JSTORE_BENCH=1.
func TestGroupCommitBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	for _, writers := range []int{1, 8, 64, 256} {
		s := openStore(t, Options{RefsDir: t.TempDir()})
		var n atomic.Int64
		stop := time.Now().Add(2 * time.Second)
		var wg sync.WaitGroup
		data := make([]byte, 256)
		for w := 0; w < writers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Now().Before(stop) {
					if _, err := s.Put(data); err != nil {
						t.Error(err)
						return
					}
					n.Add(1)
				}
			}()
		}
		wg.Wait()
		s.Close()
		t.Logf("escritores %3d: %7.0f Put/s", writers, float64(n.Load())/2)
	}
}
