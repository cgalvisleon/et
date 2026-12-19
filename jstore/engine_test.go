package jstore

import (
	"bytes"
	"encoding/json"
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

var engineModels = []string{"a", "b", "c"}

func openEngineTest(t *testing.T, dir string, segSize int64) (*Engine, []*Store) {
	t.Helper()
	e, err := OpenEngine(EngineOptions{Dir: dir, Version: 1, SegmentSize: segSize})
	if err != nil {
		t.Fatal(err)
	}
	stores := make([]*Store, len(engineModels))
	for i, m := range engineModels {
		if stores[i], err = e.Open(m); err != nil {
			t.Fatal(err)
		}
	}
	return e, stores
}

// crashEngine simula un corte: suelta el motor y sus stores sin asegurar nada (los .wal del motor quedan).
func crashEngine(e *Engine) {
	e.closed.Store(true)
	for _, s := range e.list() {
		s.closed.Store(true)
		s.release()
	}
	e.release()
}

// lastEngineWal da la ruta del último .wal del motor.
func lastEngineWal(t *testing.T, dir string) string {
	t.Helper()
	nums, err := numbersIn(filepath.Join(dir, engineWalDir), engineWalPrefix, extWal)
	if err != nil || len(nums) == 0 {
		t.Fatalf("sin .wal del motor: %v", err)
	}
	return walPathIn(dir, nums[len(nums)-1])
}

// loseData trunca los .segment, .recycle y el .ref de un store: pierde lo que no tuvo fsync.
func loseData(t *testing.T, dir, model string) {
	t.Helper()
	p := paths{dir, model}
	files, _ := filepath.Glob(filepath.Join(p.dir(dataDir), "*"))
	for _, f := range append(files, p.ref()) {
		if err := os.Truncate(f, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineBasic(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 0)
	if again, err := e.Open("a"); err != nil || again != stores[0] {
		t.Fatalf("Open otra vez: %p %v", again, err)
	}
	if got := e.Stores(); !slices.Equal(got, engineModels) {
		t.Fatalf("Stores %v", got)
	}
	for _, bad := range []string{"", "wal", "engine.state", "x/y"} {
		if _, err := e.Open(bad); !errors.Is(err, ErrOptions) {
			t.Fatalf("Open(%q): %v", bad, err)
		}
	}
	if _, err := Open(Options{Dir: dir, Model: "a"}); !errors.Is(err, ErrEngine) {
		t.Fatalf("Open de un store del motor abierto: %v", err)
	}
	if err := stores[0].Close(); !errors.Is(err, ErrEngine) {
		t.Fatalf("Store.Close en un motor: %v", err)
	}
	ws := []want{{}, {}, {}}
	var last uint64
	for i := range 30 {
		s := stores[i%3]
		id, err := s.Insert(payload(ID(i), 0))
		if err != nil {
			t.Fatal(err)
		}
		ws[i%3][id] = payload(ID(i), 0)
		r, _ := s.Read(id)
		if r.Op <= last {
			t.Fatalf("Op %d no crece (antes %d)", r.Op, last)
		}
		last = r.Op
	}
	ra, _ := stores[0].Read(0)
	ids, err := e.Batch([]EngineOp{
		{Store: stores[0], Kind: KindUpdate, ID: 0, Data: "a0 v2", IfOp: ra.Op},
		{Store: stores[1], Kind: KindDelete, ID: 1},
		{Store: stores[2], Kind: KindInsert, Data: "c nuevo"},
		{Store: stores[0], Kind: KindInsert, Data: "a nuevo"},
		{Store: stores[2], Kind: KindInsert, Data: "c nuevo 2"},
	})
	if err != nil || len(ids) != 3 || ids[0] != 10 || ids[1] != 10 || ids[2] != 11 {
		t.Fatalf("Batch: %v %v", ids, err)
	}
	ws[0][0], ws[0][10] = []byte("a0 v2"), []byte("a nuevo")
	delete(ws[1], 1)
	ws[2][10], ws[2][11] = []byte("c nuevo"), []byte("c nuevo 2")
	// todo o nada: un IfOp viejo en una op del store c deja sin efecto las de a y b
	_, err = e.Batch([]EngineOp{
		{Store: stores[0], Kind: KindInsert, Data: "no"},
		{Store: stores[1], Kind: KindUpdate, ID: 4, Data: "no"},
		{Store: stores[2], Kind: KindUpdate, ID: 2, Data: "no", IfOp: 1},
	})
	if opAt(err) != 2 || !errors.Is(err, ErrConflict) {
		t.Fatalf("Batch con conflicto: %v", err)
	}
	if _, err := e.Batch([]EngineOp{{Store: nil, Kind: KindInsert}}); !errors.Is(err, ErrEngine) {
		t.Fatalf("op sin store: %v", err)
	}
	for i, s := range stores {
		ws[i].check(t, s, 12)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: dir, Model: "b"}); !errors.Is(err, ErrEngine) {
		t.Fatalf("Open de un store del motor cerrado: %v", err)
	}
	if err := Doctor(Options{Dir: dir, Model: "b"}); !errors.Is(err, ErrEngine) {
		t.Fatalf("Doctor de un store del motor: %v", err)
	}
	e, stores = openEngineTest(t, dir, 0)
	defer e.Close()
	for i, s := range stores {
		ws[i].check(t, s, 12)
	}
	if id, err := stores[1].Insert("tras reabrir"); err != nil || id != 10 {
		t.Fatalf("Insert tras reabrir: %d %v", id, err)
	}
	r, _ := stores[1].Read(10)
	if r.Op <= last {
		t.Fatalf("el Op del motor volvió atrás: %d <= %d", r.Op, last)
	}
	if _, err := OpenEngine(EngineOptions{Dir: dir}); !errors.Is(err, ErrLocked) {
		t.Fatalf("OpenEngine dos veces: %v", err)
	}
	if err := DoctorEngine(EngineOptions{Dir: dir}, "a"); !errors.Is(err, ErrBusy) {
		t.Fatalf("DoctorEngine con el motor abierto: %v", err)
	}
}

// TestEngineAdopt: un store creado con Open (formato de siempre) abre dentro de un motor y se vuelve suyo.
func TestEngineAdopt(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	fillDocs(t, s, 300, 8)
	verify(t, s)
	oldOp := s.st.NextOp
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	e, err := OpenEngine(EngineOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Stores(); len(got) != 0 {
		t.Fatalf("el motor tomó un store solo sin Open: %v", got)
	}
	m, err := e.Open("m")
	if err != nil {
		t.Fatal(err)
	}
	verify(t, m)
	id, err := m.Insert(doc("adoptado", 1, 1, "active"))
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Read(id); r.Op <= oldOp {
		t.Fatalf("Op %d no pasa del del store adoptado %d", r.Op, oldOp)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Options{Dir: dir, Model: "m"}); !errors.Is(err, ErrEngine) {
		t.Fatalf("Open de un store adoptado: %v", err)
	}
	e, err = OpenEngine(EngineOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if got := e.Stores(); !slices.Equal(got, []string{"m"}) {
		t.Fatalf("Stores %v", got)
	}
	m, _ = e.Open("m")
	verify(t, m)
}

// engineCrashCase prepara tres stores con índices, un lote entre los tres y la caída en un punto.
func TestEngineCrash(t *testing.T) {
	cases := []struct {
		name    string
		cut     int64    // bytes que se le quitan al .wal del lote (-1 = la mitad): la caída fue antes de su fsync
		lose    []string // stores que pierden lo que no tuvo fsync (datos y .ref)
		applied bool     // el lote queda (todo) o no (nada)
	}{
		{"antes_del_fsync", -1, engineModels, false},
		{"cola_rota", 30, engineModels, true}, // los registros enteros, la cola «JOLD» no: todo, índices reconstruidos
		{"tras_el_fsync", 0, engineModels, true},
		{"a_medio_aplicar", 0, []string{"b", "c"}, true},
		{"aplicado", 0, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e, stores := openEngineTest(t, dir, 0)
			ws := []want{{}, {}, {}}
			base := make([][]ID, 3)
			for i, s := range stores {
				createIndexes(t, s)
				datas := []any{}
				for k := range 5 {
					datas = append(datas, doc(fmt.Sprintf("%s%d", engineModels[i], k), i, k, "active"))
				}
				ids, err := s.InsertMany(datas)
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range ids {
					ws[i][id] = s.mustRead(t, id)
				}
				base[i] = ids
			}
			before := []want{clone(ws[0]), clone(ws[1]), clone(ws[2])}
			ops := []EngineOp{
				{Store: stores[0], Kind: KindUpdate, ID: base[0][0], Data: doc("a0x", 9, 0, "archived"), IfOp: readOp(t, stores[0], base[0][0])},
				{Store: stores[1], Kind: KindDelete, ID: base[1][1]},
				{Store: stores[2], Kind: KindInsert, Data: doc("c-nuevo", 2, 0, "pending")},
				{Store: stores[1], Kind: KindInsert, Data: doc("b1", 1, 7, "pending")}, // toma el código que suelta el Delete
				{Store: stores[0], Kind: KindInsert, Data: doc("a-nuevo", 0, 3, "canceled")},
				{Store: stores[2], Kind: KindUpdate, ID: base[2][2], Data: doc("c2", 2, 8, "canceled")},
			}
			ids, err := e.Batch(ops)
			if err != nil {
				t.Fatal(err)
			}
			ws[0][base[0][0]], ws[0][ids[2]] = stores[0].mustRead(t, base[0][0]), stores[0].mustRead(t, ids[2])
			delete(ws[1], base[1][1])
			ws[1][ids[1]] = stores[1].mustRead(t, ids[1])
			ws[2][ids[0]], ws[2][base[2][2]] = stores[2].mustRead(t, ids[0]), stores[2].mustRead(t, base[2][2])
			wal := lastEngineWal(t, dir)
			crashEngine(e)
			if tc.cut != 0 {
				info, err := os.Stat(wal)
				if err != nil {
					t.Fatal(err)
				}
				size := info.Size() - tc.cut
				if tc.cut < 0 {
					size = info.Size() / 2
				}
				if err := os.Truncate(wal, size); err != nil {
					t.Fatal(err)
				}
			}
			for _, m := range tc.lose {
				loseData(t, dir, m)
			}
			if !tc.applied {
				ws = before
			}
			e, stores = openEngineTest(t, dir, 0)
			next := []ID{6, 6, 6}
			for i, s := range stores {
				ws[i].check(t, s, next[i])
				verify(t, s)
			}
			checkEngineOps(t, e, stores)
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			for _, m := range engineModels { // Doctor de cada store del motor cerrado deja lo mismo
				if err := DoctorEngine(EngineOptions{Dir: dir}, m); err != nil {
					t.Fatal(err)
				}
			}
			e, stores = openEngineTest(t, dir, 0)
			defer e.Close()
			for i, s := range stores {
				ws[i].check(t, s, next[i])
				verify(t, s)
			}
		})
	}
}

func clone(w want) want {
	out := want{}
	for k, v := range w {
		out[k] = v
	}
	return out
}

/**
* checkEngineOps revisa ReadOps del motor contra los stores: Op estrictamente creciente, cada Change con su store,
* ninguna página corta un comando, y aplicar los cambios deja lo mismo que leer los stores. Store.ReadOps da el
* subconjunto de su store.
**/
func checkEngineOps(t *testing.T, e *Engine, stores []*Store) {
	t.Helper()
	got := map[string]map[ID][]byte{}
	per := map[string][]uint64{}
	var last uint64
	for from := uint64(0); ; {
		page, next, err := e.ReadOps(from, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if page[len(page)-1].More {
			t.Fatalf("ReadOps cortó un comando en el Op %d", page[len(page)-1].Op)
		}
		for _, c := range page {
			if c.Op <= last {
				t.Fatalf("ReadOps: Op %d tras %d", c.Op, last)
			}
			last = c.Op
			if got[c.Store] == nil {
				got[c.Store] = map[ID][]byte{}
			}
			if c.Kind == KindDelete {
				delete(got[c.Store], c.ID)
			} else {
				got[c.Store][c.ID] = c.Data
			}
			per[c.Store] = append(per[c.Store], c.Op)
		}
		from = next
	}
	for _, s := range stores {
		model := s.paths.model
		rows, _, err := s.ReadFrom(0, MaxCount)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(got[model]) {
			t.Fatalf("%s: ReadOps del motor deja %d registros, el store tiene %d", model, len(got[model]), len(rows))
		}
		for _, r := range rows {
			if !bytes.Equal(got[model][r.ID], r.Data) {
				t.Fatalf("%s id %d: ReadOps deja %q, el store %q", model, r.ID, got[model][r.ID], r.Data)
			}
		}
		own, _, err := s.ReadOps(0, MaxCount)
		if err != nil {
			t.Fatal(err)
		}
		ops := []uint64{}
		for _, c := range own {
			if c.Store != model {
				t.Fatalf("Store.ReadOps de %s dio un cambio de %s", model, c.Store)
			}
			ops = append(ops, c.Op)
		}
		if !slices.Equal(ops, per[model]) {
			t.Fatalf("%s: Store.ReadOps %v, el motor %v", model, ops, per[model])
		}
		if len(own) > 0 && own[len(own)-1].More {
			t.Fatalf("%s: el último cambio de Store.ReadOps sigue (More) en su store", model)
		}
	}
}

func TestEngineReadOps(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 4<<10)
	defer e.Close()
	r := rand.New(rand.NewSource(7))
	for round := range 60 {
		switch round % 4 {
		case 0:
			if _, err := stores[r.Intn(3)].Insert(payload(ID(round), 0)); err != nil {
				t.Fatal(err)
			}
		case 1:
			if _, err := stores[r.Intn(3)].InsertMany([]any{"x", "y", payload(ID(round), 1)}); err != nil {
				t.Fatal(err)
			}
		default:
			ops := []EngineOp{}
			for _, s := range stores {
				ops = append(ops, EngineOp{Store: s, Kind: KindInsert, Data: payload(ID(round), 2)})
				if n := s.st.NextID.Load(); n > 2 && r.Intn(2) == 0 {
					id := ID(r.Intn(int(n) - 1))
					if ok, _ := s.Exists(id); ok && !slices.ContainsFunc(ops, func(o EngineOp) bool { return o.Store == s && o.ID == id }) {
						ops = append(ops, EngineOp{Store: s, Kind: KindUpdate, ID: id, Data: payload(id, round)})
					}
				}
			}
			if _, err := e.Batch(ops); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkEngineOps(t, e, stores)
	// Retain y Gone del motor
	if err := e.Retain(5); err != nil {
		t.Fatal(err)
	}
	for _, s := range stores {
		if err := s.Compact(true); err != nil {
			t.Fatal(err)
		}
	}
	if g := e.Gone(); g > 5 {
		t.Fatalf("Compact pasó el piso de Retain: Gone %d", g)
	}
	if err := e.Retain(0); err != nil {
		t.Fatal(err)
	}
	if err := stores[0].Compact(false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.ReadOps(0, 10); !errors.Is(err, ErrOpGone) {
		t.Fatalf("ReadOps del motor bajo Gone: %v", err)
	}
	if err := e.Retain(1); !errors.Is(err, ErrOpGone) {
		t.Fatalf("Retain bajo Gone: %v", err)
	}
}

// TestEngineConcurrent: transferencias entre cuentas de tres stores (Engine.Batch con IfOp) y pares de Insert en
// otros dos, con escritores sueltos y lectores que nunca deben ver un lote entre stores a medias.
func TestEngineConcurrent(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 64<<10)
	defer e.Close()
	p1, err := e.Open("p1")
	if err != nil {
		t.Fatal(err)
	}
	p2, _ := e.Open("p2")
	const accounts, balance = 8, 1000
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
	var stop atomic.Bool
	var wg sync.WaitGroup
	var transfers, conflicts atomic.Int64
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for range 150 {
				a, b := keys[r.Intn(len(keys))], keys[r.Intn(len(keys))]
				if a == b {
					continue
				}
				recs, err := e.ReadMany([]Key{a, b})
				if err != nil {
					t.Error(err)
					return
				}
				amount := r.Intn(50)
				ops := []EngineOp{
					{Store: a.Store, Kind: KindUpdate, ID: a.ID, Data: balanceDoc(balanceOf(recs[0].Data) - amount), IfOp: recs[0].Op},
					{Store: b.Store, Kind: KindUpdate, ID: b.ID, Data: balanceDoc(balanceOf(recs[1].Data) + amount), IfOp: recs[1].Op},
				}
				if _, err := e.Batch(ops); errors.Is(err, ErrConflict) {
					conflicts.Add(1)
				} else if err != nil {
					t.Error(err)
					return
				} else {
					transfers.Add(1)
				}
			}
		}()
	}
	for w := range 4 { // pares: un Insert en p1 y otro en p2, siempre juntos
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				if _, err := e.Batch([]EngineOp{
					{Store: p1, Kind: KindInsert, Data: fmt.Sprintf("p1 %d %d", w, i)},
					{Store: p2, Kind: KindInsert, Data: fmt.Sprintf("p2 %d %d", w, i)},
				}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for w := range 4 { // escritores sueltos en los tres stores
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				if _, err := stores[(w+i)%3].Insert(payload(ID(i), w)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	var readers sync.WaitGroup
	var reads atomic.Int64
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for !stop.Load() {
				recs, err := e.ReadMany(keys)
				if err != nil {
					t.Error(err)
					return
				}
				sum := 0
				for _, r := range recs {
					sum += balanceOf(r.Data)
				}
				if sum != total {
					t.Errorf("suma %d, quería %d: un lote entre stores a medias", sum, total)
					return
				}
				if l := e.Lens(); l["p1"] != l["p2"] {
					t.Errorf("Lens p1 %d p2 %d: un par a medias", l["p1"], l["p2"])
					return
				}
				reads.Add(1)
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	readers.Wait()
	if transfers.Load() == 0 || reads.Load() == 0 {
		t.Fatalf("transferencias %d, lecturas %d", transfers.Load(), reads.Load())
	}
	t.Logf("transferencias %d, conflictos %d, lecturas %d", transfers.Load(), conflicts.Load(), reads.Load())
	checkEngineOps(t, e, append(stores, p1, p2))
}

func balanceDoc(n int) []byte {
	b, _ := json.Marshal(map[string]int{"balance": n})
	return b
}

func balanceOf(data []byte) int {
	var v map[string]int
	_ = json.Unmarshal(data, &v)
	return v["balance"]
}

// TestEngineCompactDoctor: Compact en un store mientras otro escribe, y DoctorEngine con .wal del motor pendientes.
func TestEngineCompactDoctor(t *testing.T) {
	dir := t.TempDir()
	e, stores := openEngineTest(t, dir, 4<<10)
	w := fill(t, stores[0], 300)
	createIndexes(t, stores[1])
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		fillDocs(t, stores[1], 300, 4)
	}()
	if err := stores[0].Compact(true); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	w.check(t, stores[0], 300)
	verify(t, stores[1])
	if g := e.Gone(); g != stores[0].Gone() || g == 0 {
		t.Fatalf("Gone del motor %d, el de a %d", g, stores[0].Gone())
	}
	// unos lotes más sin asegurar y una caída: DoctorEngine de a rehace su parte de los .wal del motor
	for i := range 5 {
		id, err := stores[0].Insert(payload(ID(300+i), 0))
		if err != nil {
			t.Fatal(err)
		}
		w[id] = payload(ID(300+i), 0)
		if _, err := stores[2].Insert("c"); err != nil {
			t.Fatal(err)
		}
	}
	crashEngine(e)
	if err := os.Truncate(paths{dir, "a"}.ref(), 0); err != nil { // el .ref de a dañado: Doctor lo rehace
		t.Fatal(err)
	}
	if err := DoctorEngine(EngineOptions{Dir: dir, SegmentSize: 4 << 10}, "a"); err != nil {
		t.Fatal(err)
	}
	e, stores = openEngineTest(t, dir, 4<<10)
	defer e.Close()
	w.check(t, stores[0], 305)
	verify(t, stores[1])
	if n := stores[2].Len(); n != 5 {
		t.Fatalf("c tiene %d, quería 5", n)
	}
}

// JSTORE_BENCH=1 go test -run TestEngineBench -v ./jstore
func TestEngineBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	data := bytes.Repeat([]byte("j"), 256)
	const writers = 256
	for _, n := range []int{1, 4, 16} {
		e, err := OpenEngine(EngineOptions{Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		stores := make([]*Store, n)
		for i := range stores {
			if stores[i], err = e.Open(fmt.Sprintf("s%d", i)); err != nil {
				t.Fatal(err)
			}
		}
		rate := benchLoop(t, writers, func(w int) error {
			_, err := stores[w%n].Insert(data)
			return err
		})
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("motor, %2d stores, %d escritores: %8.0f Insert/s", n, writers, rate)
	}
	dir := t.TempDir()
	solos := make([]*Store, 16)
	for i := range solos {
		var err error
		if solos[i], err = Open(Options{Dir: dir, Model: fmt.Sprintf("s%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	rate := benchLoop(t, writers, func(w int) error {
		_, err := solos[w%16].Insert(data)
		return err
	})
	for _, s := range solos {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("16 stores solos (Open), %d escritores: %8.0f Insert/s", writers, rate)

	for _, workers := range []int{1, 64} {
		e, err := OpenEngine(EngineOptions{Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		three := make([]*Store, 3)
		for i := range three {
			three[i], _ = e.Open(fmt.Sprintf("t%d", i))
		}
		cross := benchLoop(t, workers, func(int) error {
			_, err := e.Batch([]EngineOp{
				{Store: three[0], Kind: KindInsert, Data: data},
				{Store: three[1], Kind: KindInsert, Data: data},
				{Store: three[2], Kind: KindInsert, Data: data},
			})
			return err
		})
		apart := benchLoop(t, workers, func(int) error {
			for _, s := range three {
				if _, err := s.Batch([]BatchOp{{Kind: KindInsert, Data: data}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%2d escritores: un Batch entre 3 stores %8.0f/s; 3 Batch separados %8.0f/s (grupos de 3 registros)", workers, cross, apart)
	}
}

// benchLoop corre fn con workers escritores durante 2 s y da cuántas llamadas por segundo.
func benchLoop(t *testing.T, workers int, fn func(w int) error) float64 {
	t.Helper()
	var wg sync.WaitGroup
	var n atomic.Int64
	start := time.Now()
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Since(start) < 2*time.Second {
				if err := fn(w); err != nil {
					t.Error(err)
					return
				}
				n.Add(1)
			}
		}()
	}
	wg.Wait()
	return float64(n.Load()) / time.Since(start).Seconds()
}
