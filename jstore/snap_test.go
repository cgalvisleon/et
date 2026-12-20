package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// snapState lee con ReadFrom de la foto todo lo que ve de un store: id → datos.
func snapState(t *testing.T, sn *Snap, s *Store) map[ID][]byte {
	t.Helper()
	out, err := readSnap(sn, s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readSnap es snapState para una goroutine que no es la de la prueba.
func readSnap(sn *Snap, s *Store) (map[ID][]byte, error) {
	out := map[ID][]byte{}
	for from := ID(0); ; {
		rows, next, err := sn.ReadFrom(s, from, 333)
		if err != nil {
			return nil, fmt.Errorf("Snap.ReadFrom: %w", err)
		}
		for _, r := range rows {
			if r.Op > sn.Op() {
				return nil, fmt.Errorf("id %d con Op %d en una foto de Op %d", r.ID, r.Op, sn.Op())
			}
			out[r.ID] = r.Data
		}
		if next == 0 {
			return out, nil
		}
		from = next
	}
}

// liveState lee con ReadFrom todo lo vivo de un store.
func liveState(t *testing.T, s *Store) map[ID][]byte {
	t.Helper()
	out := map[ID][]byte{}
	for from := ID(0); ; {
		rows, next, err := s.ReadFrom(from, 333)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			out[r.ID] = r.Data
		}
		if next == 0 {
			return out
		}
		from = next
	}
}

// stateAt rehace con Engine.ReadOps el estado de cada store hasta el Op op (incluido).
func stateAt(t *testing.T, e *Engine, op uint64) map[string]map[ID][]byte {
	t.Helper()
	out := map[string]map[ID][]byte{}
	for from := uint64(0); ; {
		page, next, err := e.ReadOps(from, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range page {
			if c.Op > op {
				return out
			}
			if out[c.Store] == nil {
				out[c.Store] = map[ID][]byte{}
			}
			if c.Kind == KindDelete {
				delete(out[c.Store], c.ID)
			} else {
				out[c.Store][c.ID] = c.Data
			}
		}
		if len(page) == 0 {
			return out
		}
		from = next
	}
}

// sameMap compara dos estados.
func sameMap(t *testing.T, what string, got, want map[ID][]byte) {
	t.Helper()
	if err := diffMap(what, got, want); err != nil {
		t.Fatal(err)
	}
}

// diffMap da en qué difieren dos estados (nil si son iguales).
func diffMap(what string, got, want map[ID][]byte) error {
	if len(got) != len(want) {
		return fmt.Errorf("%s: %d ids, quería %d", what, len(got), len(want))
	}
	for id, d := range want {
		if g, ok := got[id]; !ok || !bytes.Equal(g, d) {
			return fmt.Errorf("%s: id %d %q, quería %q", what, id, g, d)
		}
	}
	return nil
}

// openSnaps da cuántas fotos tiene abiertas el registro y cuántos Ref guarda.
func openSnaps(w *writer) (int, int) {
	w.snaps.mu.Lock()
	defer w.snaps.mu.Unlock()
	w.snaps.um.RLock()
	defer w.snaps.um.RUnlock()
	return len(w.snaps.open), w.snaps.size()
}

// TestSnapStable: con 64 escritores (transferencias con IfOp, pares de Insert entre stores y Insert/Update/Delete
// sueltos), cada foto ve sumas invariantes, Len igual a lo que da su ReadFrom y, al final, cada una de las fotos
// largas da con ReadFrom exactamente el estado que rehace ReadOps hasta su Op.
func TestSnapStable(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 64<<10)
	defer e.Close()
	p1, _ := e.Open("p1")
	p2, _ := e.Open("p2")
	all := append(slices.Clone(stores), p1, p2)
	const accounts, balance = 10, 1000
	keys := []Key{}
	for _, s := range stores {
		for range accounts {
			id, err := s.Insert(balanceDoc(balance))
			if err != nil {
				t.Fatal(err)
			}
			keys = append(keys, Key{s, id})
		}
	}
	total := len(keys) * balance
	var wg sync.WaitGroup
	var stop atomic.Bool
	var writes atomic.Int64
	for w := range 32 { // transferencias con IfOp
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for range 60 {
				a, b := keys[r.Intn(len(keys))], keys[r.Intn(len(keys))]
				if a == b {
					continue
				}
				recs, err := e.ReadMany([]Key{a, b})
				if err != nil {
					t.Error(err)
					return
				}
				n := r.Intn(30)
				_, err = e.Batch([]EngineOp{
					{Store: a.Store, Kind: KindUpdate, ID: a.ID, Data: balanceDoc(balanceOf(recs[0].Data) - n), IfOp: recs[0].Op},
					{Store: b.Store, Kind: KindUpdate, ID: b.ID, Data: balanceDoc(balanceOf(recs[1].Data) + n), IfOp: recs[1].Op},
				})
				if err != nil && !errors.Is(err, ErrConflict) {
					t.Error(err)
					return
				}
				writes.Add(1)
			}
		}()
	}
	for w := range 16 { // pares: siempre juntos en p1 y p2
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				if _, err := e.Batch([]EngineOp{
					{Store: p1, Kind: KindInsert, Data: fmt.Sprintf("p1 %d %d", w, i)},
					{Store: p2, Kind: KindInsert, Data: fmt.Sprintf("p2 %d %d", w, i)},
				}); err != nil {
					t.Error(err)
					return
				}
				writes.Add(1)
			}
		}()
	}
	for w := range 16 { // sueltos: Insert, Update y Delete de lo propio
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := stores[w%3]
			mine := []ID{}
			r := rand.New(rand.NewSource(int64(100 + w)))
			for i := range 60 {
				switch {
				case len(mine) > 3 && r.Intn(3) == 0:
					k := r.Intn(len(mine))
					if err := s.Delete(mine[k]); err != nil {
						t.Error(err)
						return
					}
					mine = slices.Delete(mine, k, k+1)
				case len(mine) > 0 && r.Intn(2) == 0:
					if err := s.Update(mine[r.Intn(len(mine))], fmt.Sprintf("u %d %d", w, i)); err != nil {
						t.Error(err)
						return
					}
				default:
					id, err := s.Insert(fmt.Sprintf("i %d %d", w, i))
					if err != nil {
						t.Error(err)
						return
					}
					mine = append(mine, id)
				}
				writes.Add(1)
			}
		}()
	}
	var long []*Snap
	var lmu sync.Mutex
	var readers sync.WaitGroup
	var checks atomic.Int64
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for !stop.Load() {
				sn, err := e.Snapshot()
				if err != nil {
					t.Error(err)
					return
				}
				for range 3 { // la misma foto, varias veces mientras escriben
					recs, err := sn.ReadMany(keys)
					if err != nil {
						t.Error(err)
						return
					}
					sum := 0
					for _, r := range recs {
						sum += balanceOf(r.Data)
					}
					if sum != total {
						t.Errorf("suma %d en la foto %d, quería %d", sum, sn.Op(), total)
						return
					}
					l1, _ := sn.Len(p1)
					l2, _ := sn.Len(p2)
					rows, err := readSnap(sn, p1)
					if err != nil || l1 != l2 || l1 != uint64(len(rows)) {
						t.Errorf("foto %d: Len p1 %d, p2 %d, ReadFrom p1 %d %v", sn.Op(), l1, l2, len(rows), err)
						return
					}
					checks.Add(1)
				}
				lmu.Lock()
				if len(long) < 6 && checks.Load()%3 == 0 {
					long = append(long, sn) // queda abierta hasta el final
				} else {
					sn.Close()
				}
				lmu.Unlock()
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	readers.Wait()
	if checks.Load() == 0 || len(long) == 0 {
		t.Fatalf("lecturas %d, fotos largas %d", checks.Load(), len(long))
	}
	for _, sn := range long {
		want := stateAt(t, e, sn.Op())
		for _, s := range all {
			sameMap(t, fmt.Sprintf("foto %d, %s", sn.Op(), s.paths.model), snapState(t, sn, s), want[s.paths.model])
			for id, d := range want[s.paths.model] {
				rec, err := sn.Read(s, id)
				if err != nil || !bytes.Equal(rec.Data, d) {
					t.Fatalf("Snap.Read %s %d: %q %v", s.paths.model, id, rec.Data, err)
				}
			}
		}
		sn.Close()
	}
	if n, size := openSnaps(e.w); n != 0 || size != 0 {
		t.Fatalf("quedan %d fotos y %d Ref guardados", n, size)
	}
	t.Logf("escrituras %d, lecturas de fotos %d, fotos largas %d", writes.Load(), checks.Load(), len(long))
}

// TestSnapCompact: una foto abierta lee exacto mientras Compact (con prune) mueve lo vigente y suelta archivos; los
// archivos soltados se cierran al cerrar la foto. Con Retain, el piso de Compact sigue siendo el de Retain.
func TestSnapCompact(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 4<<10)
	defer e.Close()
	s := stores[0]
	w := fill(t, s, 250)
	sn, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	want := liveState(t, s)
	sameMap(t, "foto al tomarla", snapState(t, sn, s), want)
	ids := []ID{}
	for id := range w {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	r := rand.New(rand.NewSource(1))
	for round := range 3 {
		for _, id := range ids {
			if _, ok := w[id]; !ok {
				continue
			}
			switch r.Intn(4) {
			case 0:
				if err := s.Delete(id); err != nil {
					t.Fatal(err)
				}
				delete(w, id)
			default:
				w[id] = payload(id, 10+round)
				if err := s.Update(id, w[id]); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.Compact(true); err != nil {
			t.Fatal(err)
		}
		sameMap(t, fmt.Sprintf("foto tras Compact %d", round), snapState(t, sn, s), want)
		w.check(t, s, 250)
	}
	s.w.snaps.mu.Lock()
	held := len(s.w.snaps.drops)
	s.w.snaps.mu.Unlock()
	if held == 0 {
		t.Fatal("Compact no retuvo ningún archivo con la foto abierta")
	}
	sn.Close()
	s.w.snaps.mu.Lock()
	left := len(s.w.snaps.drops)
	s.w.snaps.mu.Unlock()
	if left != 0 {
		t.Fatalf("quedan %d archivos retenidos tras cerrar la foto", left)
	}
	files, _ := dataFiles(s)
	s.files.Range(func(k, _ any) bool {
		if !slices.Contains(files, k.(string)) {
			if _, err := os.Stat(k.(string)); err != nil {
				t.Errorf("sigue abierto un archivo borrado: %s", k)
			}
		}
		return true
	})
	// con Retain: el piso de Compact es el de Retain; la foto sigue exacta y ReadOps responde desde el piso
	floor := e.w.published.Load() + 1
	if err := e.Retain(floor); err != nil {
		t.Fatal(err)
	}
	sn2, _ := e.Snapshot()
	want2 := liveState(t, s)
	for _, id := range ids {
		if _, ok := w[id]; ok {
			w[id] = payload(id, 99)
			if err := s.Update(id, w[id]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Compact(true); err != nil {
		t.Fatal(err)
	}
	sameMap(t, "foto con Retain", snapState(t, sn2, s), want2)
	if _, _, err := s.ReadOps(floor, 100); err != nil {
		t.Fatalf("ReadOps desde el piso de Retain: %v", err)
	}
	sn2.Close()
	w.check(t, s, 250)
	if err := e.Retain(0); err != nil {
		t.Fatal(err)
	}
	// todo a la vez: 16 escritores, Compact sin parar y lectores de una foto
	sn3, _ := e.Snapshot()
	want3 := liveState(t, s)
	var wg sync.WaitGroup
	var stop atomic.Bool
	for g := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(g)))
			for i := range 40 {
				id := ids[r.Intn(len(ids))]
				var err error
				switch r.Intn(3) {
				case 0:
					_, err = s.Insert(payload(ID(i), g))
				case 1:
					err = s.Update(id, payload(id, 1000+i))
				default:
					if err = s.Delete(id); errors.Is(err, ErrNotFound) {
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
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for !stop.Load() {
			if err := s.Compact(true); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for range 4 {
		bg.Add(1)
		go func() {
			defer bg.Done()
			for !stop.Load() {
				got, err := readSnap(sn3, s)
				if err == nil {
					err = diffMap("foto con Compact y escritores", got, want3)
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	bg.Wait()
	sameMap(t, "foto al final", snapState(t, sn3, s), want3)
	sn3.Close()
}

// TestSnapIndexes: una foto responde Find, Range, Count (ordenado y bitmap) y los IndexRaw como al tomarla, aunque
// después cambien los datos, se cree un índice, se borre otro y Compact compacte los árboles.
func TestSnapIndexes(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 0)
	defer e.Close()
	s := stores[0]
	createIndexes(t, s)
	createRaw(t, s, "rk", false)
	createRaw(t, s, "ru", true)
	ids := []ID{}
	for i := range 300 {
		got, err := s.Batch([]BatchOp{
			{Kind: KindInsert, Data: doc(fmt.Sprintf("c%04d", i), i%4, i%9, statuses[i%4])},
			{Kind: KindIndexPut, Index: "rk", Key: []byte(fmt.Sprintf("k%02d", i%20)), Value: []byte{byte(i)}, Of: 1},
			{Kind: KindIndexPut, Index: "ru", Key: []byte(fmt.Sprintf("u%04d", i)), Of: 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, got[0])
	}
	type answers struct {
		find  map[string][]ID
		count map[string]int
		rng   []ID
		raw   []RawEntry
		rawN  int
		owner ID
	}
	ask := func(find func(name string, v any, n int) ([]ID, error), count func(name string, v any) (int, error),
		rng func() ([]ID, []byte, error), scan func() ([]RawEntry, []byte, error), cnt func() (int, error),
		owner func() (ID, bool, error)) answers {
		t.Helper()
		a := answers{find: map[string][]ID{}, count: map[string]int{}}
		for _, st := range statuses {
			ids, err := find("status", st, 1000)
			if err != nil {
				t.Fatal(err)
			}
			a.find["status:"+st] = ids
			if a.count["status:"+st], err = count("status", st); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 4 {
			v := []any{fmt.Sprintf("t%d", i)}
			ids, err := find("tenant_n", v, 1000)
			if err != nil {
				t.Fatal(err)
			}
			a.find[fmt.Sprint("tn", i)] = ids
			if a.count[fmt.Sprint("tn", i)], err = count("tenant_n", v); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		if a.rng, _, err = rng(); err != nil {
			t.Fatal(err)
		}
		if a.raw, _, err = scan(); err != nil {
			t.Fatal(err)
		}
		if a.rawN, err = cnt(); err != nil {
			t.Fatal(err)
		}
		if a.owner, _, err = owner(); err != nil {
			t.Fatal(err)
		}
		return a
	}
	snapAsk := func(sn *Snap) answers {
		return ask(func(name string, v any, n int) ([]ID, error) { return sn.Find(s, name, v, n) },
			func(name string, v any) (int, error) { return sn.Count(s, name, v) },
			func() ([]ID, []byte, error) { return sn.Range(s, "code", "c0050", "c0150", 1000, nil) },
			func() ([]RawEntry, []byte, error) {
				return sn.ScanRaw(s, "rk", RawQuery{Ranges: []RawRange{{Prefix: []byte("k1")}}, Limit: 1000})
			},
			func() (int, error) { return sn.RawCount(s, "rk", RawRange{Prefix: []byte("k0")}) },
			func() (ID, bool, error) { return sn.RawOwner(s, "ru", []byte("u0007")) })
	}
	sn, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	want := ask(func(name string, v any, n int) ([]ID, error) { return s.Find(name, v, n) },
		func(name string, v any) (int, error) { return s.Count(name, v) },
		func() ([]ID, []byte, error) { return s.Range("code", "c0050", "c0150", 1000, nil) },
		func() ([]RawEntry, []byte, error) {
			return s.ScanRaw("rk", RawQuery{Ranges: []RawRange{{Prefix: []byte("k1")}}, Limit: 1000})
		},
		func() (int, error) { return s.RawCount("rk", RawRange{Prefix: []byte("k0")}) },
		func() (ID, bool, error) { return s.RawOwner("ru", []byte("u0007")) })
	check := func(what string) {
		t.Helper()
		got := snapAsk(sn)
		for k, v := range want.find {
			if !slices.Equal(got.find[k], v) {
				t.Fatalf("%s: Find %s %v, quería %v", what, k, got.find[k], v)
			}
			if got.count[k] != want.count[k] || got.count[k] != len(v) {
				t.Fatalf("%s: Count %s %d, quería %d", what, k, got.count[k], want.count[k])
			}
		}
		if !slices.Equal(got.rng, want.rng) {
			t.Fatalf("%s: Range %v, quería %v", what, got.rng, want.rng)
		}
		sameEntries(t, what+": ScanRaw", got.raw, want.raw)
		if got.rawN != want.rawN || got.owner != want.owner {
			t.Fatalf("%s: RawCount %d (%d), RawOwner %d (%d)", what, got.rawN, want.rawN, got.owner, want.owner)
		}
	}
	check("al tomarla")
	r := rand.New(rand.NewSource(7))
	for i, id := range ids {
		ops := []BatchOp{{Kind: KindIndexDel, Index: "rk", Key: []byte(fmt.Sprintf("k%02d", i%20)), ID: id}}
		switch r.Intn(3) {
		case 0:
			ops = append(ops, BatchOp{Kind: KindDelete, ID: id})
		case 1:
			ops = append(ops, BatchOp{Kind: KindUpdate, ID: id, Data: doc(fmt.Sprintf("x%04d", i), (i+1)%4, i%5, statuses[(i+1)%4])})
		}
		if i%2 == 0 {
			ops = append(ops, BatchOp{Kind: KindIndexDel, Index: "ru", Key: []byte(fmt.Sprintf("u%04d", i)), ID: id})
		}
		if _, err := s.Batch(ops); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 50 {
		if _, err := s.Insert(doc(fmt.Sprintf("n%04d", i), i%4, i%9, "active")); err != nil {
			t.Fatal(err)
		}
	}
	check("tras escribir")
	if err := s.CreateIndex(IndexDef{Name: "late", Fields: []string{"code"}, Kind: IndexSorted}); err != nil {
		t.Fatal(err)
	}
	if _, err := sn.Find(s, "late", "c0001", 10); !errors.Is(err, ErrIndexNotFound) {
		t.Fatalf("índice creado después de la foto: %v", err)
	}
	if err := s.DropIndex("tenant_n"); err != nil {
		t.Fatal(err)
	}
	if err := s.Compact(true); err != nil {
		t.Fatal(err)
	}
	for _, ix := range s.indexes().list {
		if err := s.shrinkIndex(ix); err != nil {
			t.Fatal(err)
		}
	}
	check("tras CreateIndex, DropIndex y Compact")
	if err := sn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sn.Close(); err != nil { // idempotente
		t.Fatal(err)
	}
	if _, err := sn.Find(s, "code", "c0001", 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("Find en una foto cerrada: %v", err)
	}
	verify(t, s)
}

// TestSnapMany: fotos anidadas: una por paso de una secuencia de escrituras, todas abiertas a la vez; cada una ve su
// paso, también al cerrar las demás en desorden; al cerrar todas no queda ningún Ref guardado.
func TestSnapMany(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 8<<10)
	defer e.Close()
	s, o := stores[0], stores[1]
	r := rand.New(rand.NewSource(3))
	type step struct {
		sn    *Snap
		state map[ID][]byte
		other map[ID][]byte
	}
	steps := []step{}
	live := []ID{}
	for i := range 40 {
		for range 20 {
			switch {
			case len(live) > 0 && r.Intn(4) == 0:
				k := r.Intn(len(live))
				if err := s.Delete(live[k]); err != nil {
					t.Fatal(err)
				}
				live = slices.Delete(live, k, k+1)
			case len(live) > 0 && r.Intn(2) == 0:
				if err := s.Update(live[r.Intn(len(live))], fmt.Sprintf("u%d-%d", i, r.Int())); err != nil {
					t.Fatal(err)
				}
			default:
				id, err := s.Insert(fmt.Sprintf("i%d-%d", i, r.Int()))
				if err != nil {
					t.Fatal(err)
				}
				live = append(live, id)
			}
		}
		if _, err := o.Insert(fmt.Sprintf("o%d", i)); err != nil {
			t.Fatal(err)
		}
		if i%10 == 9 {
			if err := s.Compact(true); err != nil {
				t.Fatal(err)
			}
		}
		var sn *Snap
		if i%2 == 0 {
			sn, _ = e.Snapshot()
		} else {
			sn, _ = s.Snapshot() // la de un store solo: o no está en ella
		}
		steps = append(steps, step{sn, liveState(t, s), liveState(t, o)})
	}
	for _, k := range r.Perm(len(steps)) {
		for _, st := range steps {
			if st.sn == nil {
				continue
			}
			sameMap(t, fmt.Sprintf("foto %d", st.sn.Op()), snapState(t, st.sn, s), st.state)
			if st.sn.c.views[o] != nil {
				sameMap(t, "otro store", snapState(t, st.sn, o), st.other)
			} else if _, err := st.sn.Read(o, 0); !errors.Is(err, ErrEngine) {
				t.Fatalf("un store fuera de la foto: %v", err)
			}
		}
		steps[k].sn.Close()
		steps[k].sn = nil
	}
	if n, size := openSnaps(e.w); n != 0 || size != 0 {
		t.Fatalf("quedan %d fotos y %d Ref guardados", n, size)
	}
}

// TestSnapExpire: con el tope de Ref guardados, una foto vieja caduca (ErrSnapExpired) y deja de retener memoria; una
// nueva lee bien. Cerrar el motor deja las fotos en ErrClosed.
func TestSnapExpire(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(EngineOptions{Dir: dir, SnapUndo: 100})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := e.Open("a")
	w := fill(t, s, 50)
	sn, _ := e.Snapshot()
	for round := range 5 {
		for id := range w {
			if err := s.Update(id, payload(id, round)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sn.Read(s, 0); !errors.Is(err, ErrSnapExpired) {
		t.Fatalf("foto vieja: %v", err)
	}
	if _, size := openSnaps(e.w); size > 100 {
		t.Fatalf("siguen %d Ref guardados", size)
	}
	var any ID
	for id := range w {
		any = id
	}
	sn2, _ := e.Snapshot()
	if _, err := sn2.Read(s, any); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := sn2.Read(s, any); !errors.Is(err, ErrClosed) {
		t.Fatalf("foto de un motor cerrado: %v", err)
	}
	sn.Close()
	sn2.Close()
}

// TestSnapSolo: la foto de un Store solo y la que suelta el recolector de Go si nadie la cierra.
func TestSnapSolo(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	w := fill(t, s, 30)
	sn, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	want := liveState(t, s)
	for id := range w {
		if err := s.Delete(id); err != nil {
			t.Fatal(err)
		}
	}
	sameMap(t, "foto de un store solo", snapState(t, sn, s), want)
	if n, _ := sn.Len(s); n != uint64(len(want)) {
		t.Fatalf("Len %d, quería %d", n, len(want))
	}
	sn.Close()
	func() {
		_, _ = s.Snapshot() // sin Close: la suelta el recolector
	}()
	for i := 0; i < 50; i++ {
		runtime.GC()
		if n, _ := openSnaps(s.w); n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("el recolector no soltó la foto sin Close")
}
