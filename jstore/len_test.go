package jstore

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"testing"

	"github.com/cgalvisleon/et/et"
)

// wantLen revisa que Len y Empty den n y que ReadFrom dé los mismos registros.
func wantLen(t *testing.T, s *Store, n int) {
	t.Helper()
	if s.Len() != uint64(n) || s.Empty() != (n == 0) {
		t.Fatalf("Len %d Empty %v, quería %d", s.Len(), s.Empty(), n)
	}
	if got := countFrom(t, s); got != n {
		t.Fatalf("ReadFrom dio %d, Len %d", got, n)
	}
}

// countFrom cuenta los registros activos con ReadFrom.
func countFrom(t *testing.T, s *Store) int {
	t.Helper()
	n, from := 0, ID(0)
	for {
		page, next, err := s.ReadFrom(from, MaxCount)
		if err != nil {
			t.Fatal(err)
		}
		n += len(page)
		if next == 0 {
			return n
		}
		from = next
	}
}

// diskOf lee el .state vigente de un store cerrado.
func diskOf(t *testing.T, dir string) diskState {
	t.Helper()
	f, err := os.Open(paths{dir, "m"}.state())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, ok, _, err := (&stateFile{f: f}).read()
	if err != nil || !ok {
		t.Fatalf(".state: %v %v", ok, err)
	}
	return d
}

// TestLen: cada comando mueve el contador como debe, también un Batch o un InsertMany que fallan, Compact, Close y
// Open; con y sin índices (el Update ciego lee el Ref de dos maneras).
func TestLen(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(fmt.Sprintf("índices=%v", indexed), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 4<<10)
			if indexed {
				if err := s.CreateIndex(IndexDef{Name: "k", Fields: []string{"k"}, Kind: IndexSorted, Unique: true}); err != nil {
					t.Fatal(err)
				}
			}
			wantLen(t, s, 0)
			for i := range 10 {
				if _, err := s.Insert(et.Json{"k": i}); err != nil {
					t.Fatal(err)
				}
			}
			wantLen(t, s, 10)
			ids, err := s.InsertMany([]any{et.Json{"k": 100}, et.Json{"k": 101}, et.Json{"k": 102}})
			if err != nil {
				t.Fatal(err)
			}
			wantLen(t, s, 13)
			if err := s.Update(ids[0], et.Json{"k": 200}); err != nil {
				t.Fatal(err)
			}
			if err := s.Delete(1); err != nil {
				t.Fatal(err)
			}
			if err := s.Delete(1); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Delete de un eliminado: %v", err)
			}
			wantLen(t, s, 12)
			if err := s.Update(1, et.Json{"k": 1}); err != nil { // el Update ciego revive el eliminado
				t.Fatal(err)
			}
			wantLen(t, s, 13)
			if err := s.UpdateIf(2, et.Json{"k": 2}, 1); !errors.Is(err, ErrConflict) {
				t.Fatalf("UpdateIf con otro Op: %v", err)
			}
			_, err = s.Batch([]BatchOp{
				{Kind: KindInsert, Data: et.Json{"k": 300}},
				{Kind: KindDelete, ID: 3},
				{Kind: KindUpdate, ID: 4, Data: et.Json{"k": 4}},
				{Kind: KindInsert, Data: et.Json{"k": 301}},
			})
			if err != nil {
				t.Fatal(err)
			}
			wantLen(t, s, 14)
			_, err = s.Batch([]BatchOp{ // revertido: el Delete de 3 ya no está activo
				{Kind: KindInsert, Data: et.Json{"k": 400}},
				{Kind: KindDelete, ID: 5},
				{Kind: KindDelete, ID: 3},
			})
			if opAt(err) != 2 || !errors.Is(err, ErrNotFound) {
				t.Fatalf("Batch que falla: %v", err)
			}
			wantLen(t, s, 14)
			if indexed { // revertido por el índice único
				if _, err := s.InsertMany([]any{et.Json{"k": 500}, et.Json{"k": 0}}); !errors.Is(err, ErrDuplicate) {
					t.Fatalf("InsertMany repetido: %v", err)
				}
				wantLen(t, s, 14)
			}
			for _, prune := range []bool{false, true} {
				if err := s.Compact(prune); err != nil {
					t.Fatal(err)
				}
				wantLen(t, s, 14)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if d := diskOf(t, dir); d.Fmt != 3 || !d.Clean || d.Active != 14 {
				t.Fatalf(".state tras Close: Fmt %d Clean %v Active %d", d.Fmt, d.Clean, d.Active)
			}
			s = openTest(t, dir, 4<<10)
			if d := diskOf(t, dir); d.Clean { // abierto: una caída no puede creerle a Active
				t.Fatal("el .state sigue Clean con el store abierto")
			}
			wantLen(t, s, 14)
			for id := ID(0); id < ID(s.st.NextID.Load()); id++ {
				if ok, _ := s.Exists(id); ok {
					if err := s.Delete(id); err != nil {
						t.Fatal(err)
					}
				}
			}
			wantLen(t, s, 0)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = openTest(t, dir, 4<<10)
			defer s.Close()
			wantLen(t, s, 0)
		})
	}
}

// TestLenTrustsState: con Clean, Open toma Active del .state sin recorrer el .ref (se prueba con un Active falso).
func TestLenTrustsState(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	fill(t, s, 20)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(paths{dir, "m"}.state(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	st := &stateFile{f: f}
	d, _, _, _ := st.read()
	d.Active = 999
	if err := st.write(d); err != nil {
		t.Fatal(err)
	}
	f.Close()
	s = openTest(t, dir, 0)
	defer s.Close()
	if s.Len() != 999 {
		t.Fatalf("Len %d: Open no tomó Active del .state", s.Len())
	}
}

// TestLenCrash: tras una caída (con y sin pérdida de lo que no tuvo fsync) Open rehace los .wal y cuenta de nuevo.
func TestLenCrash(t *testing.T) {
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprintf("pierde=%v", lose), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			n := 50 // más de syncEvery lotes: una parte asegurada y otra en .wal
			if lose {
				n = 10 // crash pierde todo lo escrito desde que se creó: tiene que estar entero en los .wal
			}
			w := fill(t, s, n)
			if _, err := s.Batch([]BatchOp{{Kind: KindInsert, Data: "b"}, {Kind: KindDelete, ID: 1}}); err != nil {
				t.Fatal(err)
			}
			w[ID(n)] = []byte("b")
			delete(w, 1)
			if !lose {
				if err := s.Close(); err != nil { // Clean con Active exacto…
					t.Fatal(err)
				}
				s = openTest(t, dir, 0)
			}
			for id := ID(n + 1); id < ID(n+11); id++ { // …y después escrituras que no llegan a Close
				if _, err := s.Insert(payload(id, 0)); err != nil {
					t.Fatal(err)
				}
				w[id] = payload(id, 0)
			}
			if err := s.Delete(2); err != nil {
				t.Fatal(err)
			}
			delete(w, 2)
			crash(t, s, lose)
			s = openTest(t, dir, 0)
			w.check(t, s, ID(n+11))
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			crashOpen := openTest(t, dir, 0) // abrir dos veces seguidas no cambia la cuenta
			defer crashOpen.Close()
			wantLen(t, crashOpen, len(w))
		})
	}
}

// TestLenLegacy: un .state de antes (Fmt 2, 64 B por copia) abre, cuenta recorriendo el .ref y Close lo deja en Fmt 3.
func TestLenLegacy(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	w := fill(t, s, 40)
	if err := s.Retain(3); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	p := paths{dir, "m"}.state()
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	d, _, _, _ := (&stateFile{f: f}).read()
	b := d.encode()[:stateCopy] // como lo escribía el Fmt 2: Retain y Gone, sin Active
	b[46], b[47] = 0, 2
	putCRC(b)
	f.Truncate(0)
	f.WriteAt(append(b, b...), 0)
	f.Close()
	s = openTest(t, dir, 0)
	w.check(t, s, 40)
	if s.retain != 3 {
		t.Fatalf("Retain %d tras leer un Fmt 2", s.retain)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if d := diskOf(t, dir); d.Fmt != 3 || !d.Clean || d.Active != uint64(len(w)) || d.Retain != 3 {
		t.Fatalf(".state tras Close: %+v", d)
	}
}

// TestStateMigrate: la primera copia de Fmt 3 va a la posición 128 y no pisa las dos de 64 B; si se rompe, vale la
// vieja.
func TestStateMigrate(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	p := paths{dir, "m"}.state()
	legacyState(t, p)
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st := &stateFile{f: f}
	old, _, _, _ := st.read()
	next := old
	next.LimitID += 7
	if err := st.write(next); err != nil {
		t.Fatal(err)
	}
	if st.last.Seq%2 != 1 {
		t.Fatalf("la primera copia de Fmt 3 fue a la posición de Seq %d", st.last.Seq)
	}
	if d, _, _, _ := st.read(); d.Fmt != 3 || d.LimitID != next.LimitID {
		t.Fatalf("leyó %+v", d)
	}
	f.WriteAt([]byte("roto"), stateSize+20) // la copia nueva, a medias
	if d, ok, _, _ := (&stateFile{f: f}).read(); !ok || d.Fmt != 1 || d.LimitID != old.LimitID {
		t.Fatalf("con la copia nueva rota leyó %+v %v", d, ok)
	}
}

// TestLenDoctor: Doctor cuenta desde los datos y deja el .state Clean con Active exacto.
func TestLenDoctor(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 4<<10)
	w := fill(t, s, 120)
	crash(t, s, false)
	p := paths{dir, "m"}
	os.Remove(p.ref())
	if err := Doctor(Options{Dir: dir, Model: "m", SegmentSize: 4 << 10}); err != nil {
		t.Fatal(err)
	}
	if d := diskOf(t, dir); !d.Clean || d.Active != uint64(len(w)) {
		t.Fatalf(".state tras Doctor: Clean %v Active %d, quería %d", d.Clean, d.Active, len(w))
	}
	s = openTest(t, dir, 4<<10)
	defer s.Close()
	w.check(t, s, 120)
}

// TestLenConcurrent: muchos escritores con Insert, InsertMany, Update ciego, Delete y Batch (algunos revertidos)
// mientras corre Compact; al final Len coincide con ReadFrom, también tras Close y tras una caída.
func TestLenConcurrent(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 64<<10)
	for range 200 {
		if _, err := s.Insert("base"); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for w := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for range 150 {
				id := ID(r.Intn(int(s.st.NextID.Load())))
				var err error
				switch r.Intn(6) {
				case 0:
					_, err = s.Insert("i")
				case 1:
					_, err = s.InsertMany([]any{"a", "b", "c"})
				case 2:
					err = s.Update(id, "u")
				case 3:
					err = s.Delete(id)
				case 4:
					_, err = s.Batch([]BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: KindDelete, ID: id}})
				case 5:
					_, err = s.Batch([]BatchOp{{Kind: KindUpdate, ID: id, Data: "y"}, {Kind: KindInsert, Data: "z"}})
				}
				var oe *OpError
				if err != nil && !errors.Is(err, ErrNotFound) && !errors.As(err, &oe) {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 3 {
			if err := s.Compact(true); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	n := countFrom(t, s)
	wantLen(t, s, n)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 64<<10)
	wantLen(t, s, n)
	for range 20 {
		if _, err := s.Insert("tras"); err != nil {
			t.Fatal(err)
		}
	}
	crash(t, s, false)
	s = openTest(t, dir, 64<<10)
	defer s.Close()
	wantLen(t, s, n+20)
}

// TestLenUpdateFirst: un Update ciego del id de un Insert en vuelo entra antes que el Insert (otro lote): el Insert
// no vuelve a sumar. Y un Update ciego de un hueco (un InsertMany que falló) lo revive y suma.
func TestLenUpdateFirst(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	id := ID(s.st.NextID.Add(1) - 1) // lo que hace insert antes de entrar al lote
	if err := s.Update(id, "antes"); err != nil {
		t.Fatal(err)
	}
	wantLen(t, s, 1)
	cmd := &command{kind: KindInsert, id: id, data: []byte("después")}
	s.prepare(cmd, nil)
	if err := s.submit(cmd, false); err != nil {
		t.Fatal(err)
	}
	wantLen(t, s, 1)
	if err := s.CreateIndex(IndexDef{Name: "k", Fields: []string{"k"}, Kind: IndexSorted, Unique: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMany([]any{et.Json{"k": 1}, et.Json{"k": 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertMany([]any{et.Json{"k": 3}, et.Json{"k": 1}}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("InsertMany repetido: %v", err)
	}
	wantLen(t, s, 3)
	hole := ID(s.st.NextID.Load() - 1) // el InsertMany que falló dejó sus ids como hueco
	if err := s.Update(hole, et.Json{"k": 9}); err != nil {
		t.Fatal(err)
	}
	wantLen(t, s, 4)
}
