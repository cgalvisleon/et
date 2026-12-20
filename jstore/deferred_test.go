package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// picture es lo que un store debe tener en un momento: sus registros y su IndexRaw «pk» (nil si no tiene).
type picture struct {
	docs map[ID][]byte
	raw  []RawEntry
}

// takePicture lee el estado de un store.
func takePicture(t *testing.T, s *Store) picture {
	t.Helper()
	p := picture{docs: liveState(t, s)}
	if hasIndex(s, "pk") {
		p.raw = scanAllRaw(t, s, "pk", RawQuery{}, 50)
	}
	return p
}

// hasIndex dice si el store tiene el índice name.
func hasIndex(s *Store, name string) bool {
	return slices.ContainsFunc(s.Indexes(), func(d IndexDef) bool { return d.Name == name })
}

// check revisa que el store tenga lo de la foto: registros, Len, ReadOps, índices derivados e IndexRaw.
func (p picture) check(t *testing.T, s *Store) {
	t.Helper()
	sameMap(t, s.paths.model, liveState(t, s), p.docs)
	if int(s.Len()) != len(p.docs) {
		t.Fatalf("%s: Len %d, quería %d", s.paths.model, s.Len(), len(p.docs))
	}
	sameAs(t, s, replayed(allOps(t, s, 0, 7), nil))
	verify(t, s)
	if p.raw != nil {
		sameEntries(t, s.paths.model+" pk", scanAllRaw(t, s, "pk", RawQuery{}, 50), p.raw)
	}
}

// framedWals da los .wal de marcos «JDEF» de una carpeta, en orden.
func framedWals(t *testing.T, dir string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*"+extWal))
	slices.Sort(files)
	out := []string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) >= 4 && string(b[:4]) == "JDEF" {
			out = append(out, f)
		}
	}
	return out
}

// frameStarts da dónde empieza cada marco entero de un .wal de marcos.
func frameStarts(t *testing.T, path string) []int {
	t.Helper()
	buf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := []int{}
	for at := 0; at < len(buf); {
		_, next, ok := frameAt(buf, at)
		if !ok {
			t.Fatalf("%s: marco roto en %d", path, at)
		}
		out = append(out, at)
		at = next
	}
	return out
}

// cutFrames deja enteros los primeros keep marcos del .wal y corta el siguiente por la mitad (un fsync que no llegó).
func cutFrames(t *testing.T, path string, keep int) {
	t.Helper()
	starts := frameStarts(t, path)
	if keep >= len(starts) {
		t.Fatalf("%s: %d marcos, quería cortar tras %d", path, len(starts), keep)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	end := info.Size()
	if keep+1 < len(starts) {
		end = int64(starts[keep+1])
	}
	if err := os.Truncate(path, (int64(starts[keep])+end)/2); err != nil {
		t.Fatal(err)
	}
}

func TestDeferredVisible(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	createIndexes(t, s)
	createRaw(t, s, "pk", true)
	d := s.Deferred()
	start := s.DurableOp()
	id, err := d.Insert(doc("a", 1, 1, "active"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.mustRead(t, id); !bytes.Contains(got, []byte(`"a"`)) {
		t.Fatalf("Insert diferido no se ve: %s", got)
	}
	if ids, _ := s.Find("code", "a", 10); !slices.Equal(ids, []ID{id}) {
		t.Fatalf("Find tras Insert diferido: %v", ids)
	}
	if err := d.Update(id, doc("b", 1, 2, "archived")); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateIf(id, doc("c", 1, 3, "pending"), readOp(t, s, id)); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateIf(id, doc("x", 1, 3, "pending"), 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateIf diferido con otro Op: %v", err)
	}
	ids, err := d.InsertMany([]any{doc("m1", 2, 1, "active"), doc("m2", 2, 2, "active")})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteIf(ids[1], readOp(t, s, ids[1])); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Batch([]BatchOp{
		{Kind: KindInsert, Data: doc("z", 3, 1, "canceled")},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("z"), Of: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Exists(ids[0]); ok {
		t.Fatal("Delete diferido: el id sigue")
	}
	if owner, ok, _ := s.RawOwner("pk", []byte("z")); !ok || owner != ids[1]+1 {
		t.Fatalf("IndexPut diferido: %d %v", owner, ok)
	}
	if s.DurableOp() != start {
		t.Fatalf("DurableOp %d tras escrituras diferidas, quería %d", s.DurableOp(), start)
	}
	if s.w.published.Load() <= start {
		t.Fatal("nada publicado")
	}
	if err := s.WaitDurable(); err != nil {
		t.Fatal(err)
	}
	if s.DurableOp() != s.w.published.Load() {
		t.Fatalf("WaitDurable deja DurableOp %d, publicado %d", s.DurableOp(), s.w.published.Load())
	}
	if err := s.WaitOp(s.DurableOp()); err != nil {
		t.Fatal(err)
	}
	verify(t, s)

	e, stores := openEngineTest(t, t.TempDir(), 0)
	defer e.Close()
	before := e.DurableOp()
	if _, err := e.BatchDeferred([]EngineOp{
		{Store: stores[0], Kind: KindInsert, Data: "a"},
		{Store: stores[1], Kind: KindInsert, Data: "b"},
	}); err != nil {
		t.Fatal(err)
	}
	txn, err := e.Begin()
	if err != nil {
		t.Fatal(err)
	}
	tid, err := txn.Insert(stores[2], "c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txn.CommitDeferred(); err != nil {
		t.Fatal(err)
	}
	if got := stores[2].mustRead(t, tid); string(got) != "c" {
		t.Fatalf("Txn diferida: %q", got)
	}
	if lens := e.Lens(); lens["a"] != 1 || lens["b"] != 1 || lens["c"] != 1 {
		t.Fatalf("Lens %v", lens)
	}
	if e.DurableOp() != before || stores[1].DurableOp() != before {
		t.Fatal("DurableOp subió sin fsync")
	}
	if err := stores[0].WaitDurable(); err != nil { // un store del motor espera todo el motor
		t.Fatal(err)
	}
	if e.DurableOp() != e.w.published.Load() {
		t.Fatalf("motor: DurableOp %d, publicado %d", e.DurableOp(), e.w.published.Load())
	}
	checkEngineOps(t, e, stores)
}

// TestDeferredWaitMany: muchos escritores diferidos que esperan lo durable; cada espera cubre lo suyo y las esperas se
// agrupan (menos fsync que esperas).
func TestDeferredWaitMany(t *testing.T) {
	const writers, rounds = 64, 30
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	var mu sync.Mutex
	syncs := 0
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range rounds {
				ids, ops, err := s.Deferred().BatchOps([]BatchOp{{Kind: KindInsert, Data: fmt.Sprintf("w%d-%d", w, i)}})
				if err != nil {
					errs <- err
					return
				}
				r, err := s.Read(ids[0])
				if err != nil {
					errs <- err
					return
				}
				if r.Op != ops.Last {
					errs <- fmt.Errorf("BatchOps dio %d, el registro tiene %d", ops.Last, r.Op)
					return
				}
				before := s.DurableOp()
				wait := s.WaitDurable
				if w%2 == 0 { // la mitad espera solo lo suyo
					wait = func() error { return s.WaitOp(ops.Last) }
				}
				if err := wait(); err != nil {
					errs <- err
					return
				}
				if s.DurableOp() < r.Op {
					errs <- fmt.Errorf("WaitDurable volvió con DurableOp %d < %d", s.DurableOp(), r.Op)
					return
				}
				if before < r.Op {
					mu.Lock()
					syncs++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if int(s.Len()) != writers*rounds {
		t.Fatalf("Len %d", s.Len())
	}
	// las esperas no abren .wal: los marcos siguen en el mismo hasta rotar
	t.Logf("%d esperas que necesitaron fsync; %d lotes", syncs, s.st.Batch)
}

// lotsSolo escribe en un store solo (con índices y un IndexRaw) un lote normal y después lots lotes diferidos; da la
// foto tras cada uno (la 0 es la del lote normal).
func lotsSolo(t *testing.T, s *Store, lots int) []picture {
	t.Helper()
	createIndexes(t, s)
	createRaw(t, s, "pk", true)
	base, err := s.Batch([]BatchOp{
		{Kind: KindInsert, Data: doc("b0", 1, 0, "active")},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("b0"), Of: 1},
		{Kind: KindInsert, Data: doc("b1", 1, 1, "active")},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("b1"), Of: 3},
		{Kind: KindInsert, Data: doc("b2", 1, 2, "pending")},
	})
	if err != nil {
		t.Fatal(err)
	}
	pics := []picture{takePicture(t, s)}
	d := s.Deferred()
	for i := range lots {
		code := fmt.Sprintf("d%d", i)
		switch i % 3 {
		case 0: // un Batch: Insert, Update, IndexPut
			if _, err := d.Batch([]BatchOp{
				{Kind: KindInsert, Data: doc(code, 2, i, "pending")},
				{Kind: KindIndexPut, Index: "pk", Key: []byte(code), Of: 1, Value: []byte(code)},
				{Kind: KindUpdate, ID: base[0], Data: doc("b0", 1, 100+i, statuses[i%4])},
			}); err != nil {
				t.Fatal(err)
			}
		case 1: // un InsertMany
			if _, err := d.InsertMany([]any{doc(code+"a", 3, i, "active"), doc(code+"b", 3, i, "canceled")}); err != nil {
				t.Fatal(err)
			}
		case 2: // un Batch que elimina y suelta su clave, y otro Update
			id := base[1+i%2]
			if _, err := d.Batch([]BatchOp{
				{Kind: KindDelete, ID: id},
				{Kind: KindIndexDel, Index: "pk", Key: []byte(fmt.Sprintf("b%d", 1+i%2)), ID: id},
				{Kind: KindInsert, Data: doc(fmt.Sprintf("b%d", 1+i%2), 1, i, "archived")},
			}); err != nil {
				t.Fatal(err)
			}
			base[1+i%2] = ID(s.st.NextID.Load() - 1) // el Insert del Batch toma su lugar
		}
		pics = append(pics, takePicture(t, s))
	}
	return pics
}

// TestDeferredCrash: lotes diferidos sin WaitDurable y un corte; al reabrir queda un prefijo en orden de Op, sin
// lotes a medias, con los archivos de datos perdidos o con todo lo que llegaron a escribir.
func TestDeferredCrash(t *testing.T) {
	const lots = 7
	cases := []struct {
		name string
		keep int  // marcos enteros que quedan en el .wal (-1 = todos)
		lose bool // los archivos de datos y el .ref pierden lo que no tuvo fsync
	}{
		{"todos_los_marcos", -1, false},
		{"todos_los_marcos_sin_datos", -1, true},
		{"corte_en_el_marco_4", 4, false},
		{"corte_en_el_marco_4_sin_datos", 4, true},
		{"corte_en_el_primero", 0, false},
		{"corte_en_el_primero_sin_datos", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			pics := lotsSolo(t, s, lots)
			walDirPath := s.paths.dir(walDir)
			soloCrash(s)
			wals := framedWals(t, walDirPath)
			if len(wals) != 1 {
				t.Fatalf("%d .wal de marcos, quería 1", len(wals))
			}
			want := pics[lots]
			if tc.keep >= 0 {
				cutFrames(t, wals[0], tc.keep)
				want = pics[tc.keep]
			}
			if tc.lose {
				loseData(t, dir, "m")
			}
			s = openTest(t, dir, 0)
			want.check(t, s)
			if s.DurableOp() != s.w.published.Load() {
				t.Fatalf("al abrir DurableOp %d, publicado %d", s.DurableOp(), s.w.published.Load())
			}
			// sigue escribiendo: ids y Op nuevos, nada de lo perdido reaparece
			id, err := s.Deferred().Insert(doc("nuevo", 9, 9, "active"))
			if err != nil {
				t.Fatal(err)
			}
			want.docs[id] = s.mustRead(t, id)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if err := Doctor(Options{Dir: dir, Model: "m"}); err != nil {
				t.Fatal(err)
			}
			s = openTest(t, dir, 0)
			defer s.Close()
			sameMap(t, "tras Doctor", liveState(t, s), want.docs)
			verify(t, s)
		})
	}
}

// TestDeferredCrashAfterWait: un WaitDurable entre dos tandas de lotes diferidos no abre otro .wal (los marcos siguen
// en el mismo); el corte pierde los marcos de después de la espera, con o sin los datos que escribieron.
func TestDeferredCrashAfterWait(t *testing.T) {
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprintf("sin_datos_%v", lose), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			pics := lotsSolo(t, s, 3)
			if err := s.WaitDurable(); err != nil {
				t.Fatal(err)
			}
			if s.w.dlog.Load() == nil {
				t.Fatal("WaitDurable cerró el .wal diferido")
			}
			durable := pics[3]
			d := s.Deferred()
			for i := range 3 {
				if _, err := d.Insert(doc(fmt.Sprintf("tarde%d", i), 5, i, "active")); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.Delete(ID(0)); err != nil {
				t.Fatal(err)
			}
			walDirPath := s.paths.dir(walDir)
			soloCrash(s)
			wals := framedWals(t, walDirPath)
			if len(wals) != 1 {
				t.Fatalf("%d .wal de marcos, quería 1", len(wals))
			}
			if n := len(frameStarts(t, wals[0])); n != 7 {
				t.Fatalf("%d marcos, quería 7", n)
			}
			cutFrames(t, wals[0], 3)
			if lose {
				loseData(t, dir, "m")
			}
			s = openTest(t, dir, 0)
			defer s.Close()
			durable.check(t, s)
		})
	}
}

// TestBatchOps: BatchOps, BatchDeferredOps, CommitOps y CommitDeferredOps dan los Op que tomó el comando: uno por op,
// seguidos, el de cada registro el que queda en su Record.Op.
func TestBatchOps(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createRaw(t, s, "pk", true)
	check := func(name string, ids []ID, ops Ops, n int) {
		t.Helper()
		if ops.First == 0 || ops.Last != ops.First+uint64(n-1) {
			t.Fatalf("%s: Ops %+v para %d ops", name, ops, n)
		}
		if ops.Last != s.w.published.Load() {
			t.Fatalf("%s: Last %d, publicado %d", name, ops.Last, s.w.published.Load())
		}
		for k, id := range ids {
			if r, err := s.Read(id); err != nil || r.Op != ops.First+uint64(2*k) {
				t.Fatalf("%s: el registro %d tiene Op %d, quería %d", name, id, r.Op, ops.First+uint64(2*k))
			}
		}
	}
	ops := []BatchOp{
		{Kind: KindInsert, Data: "a"},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("a"), Of: 1},
		{Kind: KindInsert, Data: "b"},
		{Kind: KindIndexPut, Index: "pk", Key: []byte("b"), Of: 3},
	}
	ids, got, err := s.BatchOps(ops)
	if err != nil {
		t.Fatal(err)
	}
	check("BatchOps", ids, got, 4)
	if s.DurableOp() < got.Last {
		t.Fatalf("BatchOps no es durable: %d < %d", s.DurableOp(), got.Last)
	}
	ops[1].Key, ops[3].Key = []byte("c"), []byte("d")
	ids, got, err = s.Deferred().BatchOps(ops)
	if err != nil {
		t.Fatal(err)
	}
	check("Deferred().BatchOps", ids, got, 4)
	if err := s.WaitOp(got.Last); err != nil || s.DurableOp() < got.Last {
		t.Fatalf("WaitOp: %v, DurableOp %d < %d", err, s.DurableOp(), got.Last)
	}
	if _, got, err = s.BatchOps(nil); err != nil || got != (Ops{}) {
		t.Fatalf("vacío: %+v %v", got, err)
	}
	ops[1].Key = []byte("a") // duplicado: falla y no da Op
	if _, got, err = s.BatchOps(ops); err == nil || got != (Ops{}) {
		t.Fatalf("duplicado: %+v %v", got, err)
	}
	s.Close()

	e, stores := openEngineTest(t, t.TempDir(), 0)
	defer e.Close()
	eops := []EngineOp{
		{Store: stores[0], Kind: KindInsert, Data: "x"},
		{Store: stores[1], Kind: KindInsert, Data: "y"},
		{Store: stores[2], Kind: KindInsert, Data: "z"},
	}
	for _, def := range []bool{false, true} {
		var ids []ID
		var got Ops
		var err error
		if def {
			ids, got, err = e.BatchDeferredOps(eops)
		} else {
			ids, got, err = e.BatchOps(eops)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got.Last != got.First+2 || got.Last != e.w.published.Load() {
			t.Fatalf("motor %v: Ops %+v", def, got)
		}
		for k, id := range ids {
			if r, err := stores[k].Read(id); err != nil || r.Op != got.First+uint64(k) {
				t.Fatalf("motor %v: %d tiene Op %d (%v)", def, id, r.Op, err)
			}
		}
		if err := e.WaitOp(got.Last); err != nil || e.DurableOp() < got.Last {
			t.Fatalf("motor %v: WaitOp %v", def, err)
		}
	}
	for _, def := range []bool{false, true} {
		tx, err := e.Begin()
		if err != nil {
			t.Fatal(err)
		}
		id, err := tx.Insert(stores[1], "t1")
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Update(stores[0], ID(0), "x2"); err != nil {
			t.Fatal(err)
		}
		var got Ops
		if def {
			_, got, err = tx.CommitDeferredOps()
		} else {
			_, got, err = tx.CommitOps()
		}
		if err != nil {
			t.Fatal(err)
		}
		if got.Last != got.First+1 {
			t.Fatalf("Txn %v: Ops %+v", def, got)
		}
		if r, _ := stores[1].Read(id); r.Op != got.First {
			t.Fatalf("Txn %v: el Insert tiene Op %d, quería %d", def, r.Op, got.First)
		}
		if r, _ := stores[0].Read(ID(0)); r.Op != got.Last {
			t.Fatalf("Txn %v: el Update tiene Op %d, quería %d", def, r.Op, got.Last)
		}
	}
	tx, _ := e.Begin()
	if _, got, err := tx.CommitOps(); err != nil || got != (Ops{}) {
		t.Fatalf("Txn vacía: %+v %v", got, err)
	}
}

// TestDeferredMixed: una escritura normal asegura antes los diferidos anteriores.
func TestDeferredMixed(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	pics := lotsSolo(t, s, 5)
	if s.DurableOp() >= s.w.published.Load() {
		t.Fatal("los diferidos ya eran durables")
	}
	id, err := s.Insert(doc("normal", 4, 4, "active"))
	if err != nil {
		t.Fatal(err)
	}
	if s.DurableOp() != s.w.published.Load() || s.w.dlog.Load() != nil {
		t.Fatalf("tras una escritura normal DurableOp %d, publicado %d", s.DurableOp(), s.w.published.Load())
	}
	want := pics[5]
	want.docs[id] = s.mustRead(t, id)
	soloCrash(s)
	loseData(t, dir, "m") // todo vuelve de los .wal: los de marcos ya tenían su fsync
	s = openTest(t, dir, 0)
	defer s.Close()
	want.check(t, s)
}

// TestDeferredEngineCrash: lotes diferidos entre tres stores de un motor (con índices y un IndexRaw), Batch y Txn;
// el corte pierde los últimos y algunos stores conservan lo que escribieron: ningún lote queda a medias en ningún
// store y lo que queda es un prefijo en orden de Op.
func TestDeferredEngineCrash(t *testing.T) {
	const lots = 6
	cases := []struct {
		name string
		keep int
		lose []string
	}{
		{"todos", -1, nil},
		{"corte_sin_perder_datos", 3, nil},
		{"corte_perdiendo_b_y_c", 3, []string{"b", "c"}},
		{"corte_perdiendo_a", 2, []string{"a"}},
		{"corte_perdiendo_todo", 1, engineModels},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e, stores := rawEngine(t, dir)
			for _, s := range stores {
				createIndexes(t, s)
			}
			base := [][]ID{}
			for i, s := range stores {
				ids, err := s.InsertMany([]any{doc(fmt.Sprintf("%s0", engineModels[i]), i, 0, "active"), doc(fmt.Sprintf("%s1", engineModels[i]), i, 1, "active")})
				if err != nil {
					t.Fatal(err)
				}
				base = append(base, ids)
			}
			shot := func() []picture {
				out := []picture{}
				for _, s := range stores {
					out = append(out, takePicture(t, s))
				}
				return out
			}
			pics := [][]picture{shot()}
			for i := range lots {
				if i%2 == 0 {
					if _, err := e.BatchDeferred([]EngineOp{
						{Store: stores[0], Kind: KindInsert, Data: doc(fmt.Sprintf("a-%d", i), 0, i, "pending")},
						{Store: stores[0], Kind: KindIndexPut, Index: "pk", Key: []byte(fmt.Sprintf("k%d", i)), Of: 1},
						{Store: stores[1], Kind: KindUpdate, ID: base[1][0], Data: doc("b0", 1, 10+i, statuses[i%4])},
						{Store: stores[2], Kind: KindInsert, Data: doc(fmt.Sprintf("c-%d", i), 2, i, "archived")},
					}); err != nil {
						t.Fatal(err)
					}
				} else {
					txn, err := e.Begin()
					if err != nil {
						t.Fatal(err)
					}
					if err := txn.Update(stores[2], base[2][0], doc("c0", 2, 20+i, statuses[(i+1)%4])); err != nil {
						t.Fatal(err)
					}
					if _, err := txn.Insert(stores[1], doc(fmt.Sprintf("b-%d", i), 1, i, "canceled")); err != nil {
						t.Fatal(err)
					}
					if i == 3 {
						if err := txn.Delete(stores[0], base[0][1]); err != nil {
							t.Fatal(err)
						}
					}
					if _, err := txn.CommitDeferred(); err != nil {
						t.Fatal(err)
					}
				}
				pics = append(pics, shot())
			}
			crashEngine(e)
			wals := framedWals(t, filepath.Join(dir, engineWalDir))
			if len(wals) != 1 {
				t.Fatalf("%d .wal de marcos, quería 1", len(wals))
			}
			want := pics[lots]
			if tc.keep >= 0 {
				cutFrames(t, wals[0], tc.keep)
				want = pics[tc.keep]
			}
			for _, m := range tc.lose {
				loseData(t, dir, m)
			}
			e, stores = openEngineTest(t, dir, 0)
			for i, s := range stores {
				want[i].check(t, s)
			}
			checkEngineOps(t, e, stores)
			if _, err := e.BatchDeferred([]EngineOp{{Store: stores[1], Kind: KindInsert, Data: doc("otra", 1, 99, "active")}}); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, stores = openEngineTest(t, dir, 0)
			defer e.Close()
			checkEngineOps(t, e, stores)
			for _, s := range stores {
				verify(t, s)
			}
		})
	}
}

// TestDeferredSettle: muchos lotes diferidos pasan por varios settle y rotaciones del .wal sin perder nada; Close
// asegura todo y deja el .state sin Tail.
func TestDeferredSettle(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 4<<10)
	createIndexes(t, s)
	d := s.Deferred()
	for i := range 3000 {
		if _, err := d.Insert(doc(fmt.Sprintf("s%d", i), i%7, i, statuses[i%4])); err != nil {
			t.Fatal(err)
		}
		if i%500 == 499 {
			if err := d.Delete(ID(i - 3)); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := liveState(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if last := s.state.last; last.Tail || !last.Clean {
		t.Fatalf("tras Close: Tail %v Clean %v", last.Tail, last.Clean)
	}
	if wals, _ := filepath.Glob(filepath.Join(s.paths.dir(walDir), "*")); len(wals) != 0 {
		t.Fatalf("tras Close quedaron %d .wal", len(wals))
	}
	s = openTest(t, dir, 4<<10)
	defer s.Close()
	sameMap(t, "tras Close", liveState(t, s), want)
	verify(t, s)
}

// TestDeferredBench mide Insert/s diferidos contra los normales con 1, 16 y 256 escritores.
func TestDeferredBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	data := bytes.Repeat([]byte("j"), 256)
	for _, writers := range []int{1, 16, 64, 256} {
		for _, mode := range []string{"normal", "diferido", "diferido+espera"} {
			s := openTest(t, t.TempDir(), 0)
			rate := benchLoop(t, writers, func(int) error {
				var err error
				switch mode {
				case "normal":
					_, err = s.Insert(data)
				case "diferido":
					_, err = s.Deferred().Insert(data)
				default: // el patrón de quien confirma diferido y espera lo durable (josefina)
					if _, err = s.Deferred().Insert(data); err == nil {
						err = s.WaitDurable()
					}
				}
				return err
			})
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			t.Logf("%3d escritores, %-15s: %9.0f Insert/s", writers, mode, rate)
		}
	}
	e, stores := openEngineTest(t, t.TempDir(), 0)
	rate := benchLoop(t, 64, func(w int) error {
		if _, err := stores[w%3].Deferred().Insert(data); err != nil {
			return err
		}
		if w == 0 {
			return e.WaitDurable()
		}
		return nil
	})
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("motor de 3 stores, 64 escritores diferidos (uno espera tras cada uno): %9.0f Insert/s", rate)
}
