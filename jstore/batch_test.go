package jstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// opAt da la posición de la op que falló en un error de Batch (-1 si no la trae).
func opAt(err error) int {
	var oe *OpError
	if errors.As(err, &oe) {
		return oe.Index
	}
	return -1
}

// readOp lee el Op vigente de un id.
func readOp(t *testing.T, s *Store, id ID) uint64 {
	t.Helper()
	r, err := s.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Op
}

func TestBatch(t *testing.T) {
	s := openTest(t, t.TempDir(), 4<<10)
	defer s.Close()
	if ids, err := s.Batch(nil); ids != nil || err != nil {
		t.Fatalf("lista vacía: %v %v", ids, err)
	}
	w := want{}
	for i := range 6 {
		id, _ := s.Insert(fmt.Sprintf("base %d", i))
		w[id] = fmt.Appendf(nil, "base %d", i)
	}
	op2 := readOp(t, s, 2)
	ids, err := s.Batch([]BatchOp{
		{Kind: KindInsert, Data: "n0"},
		{Kind: KindUpdate, ID: 2, Data: "base 2 u", IfOp: op2},
		{Kind: KindDelete, ID: 4},
		{Kind: KindInsert, Data: "n1"},
		{Kind: KindUpdate, ID: 1, Data: "base 1 u"},
	})
	if err != nil || len(ids) != 2 || ids[0] != 6 || ids[1] != 7 {
		t.Fatalf("Batch: %v %v", ids, err)
	}
	w[6], w[7], w[2], w[1] = []byte("n0"), []byte("n1"), []byte("base 2 u"), []byte("base 1 u")
	delete(w, 4)
	w.check(t, s, 8)
	if r, _ := s.Read(2); r.Op <= op2 {
		t.Fatalf("el Op no avanzó: %d tras %d", r.Op, op2)
	}
	recs, _ := s.ReadMany([]ID{6, 7, 2})
	if recs[0].Op+1 != recs[2].Op || recs[2].Op+2 != recs[1].Op {
		t.Fatalf("los Op del Batch no van en el orden de ops: %d %d %d", recs[0].Op, recs[2].Op, recs[1].Op)
	}

	// todo o nada: cada error deja el store como estaba y dice qué op falló
	big := strings.Repeat("g", 600)
	cases := []struct {
		name string
		ops  []BatchOp
		err  error
		at   int
	}{
		{"json", []BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: KindInsert, Data: make(chan int)}}, nil, 1},
		{"grande", []BatchOp{{Kind: KindUpdate, ID: 0, Data: "x"}, {Kind: KindInsert, Data: strings.Repeat("g", 5000)}}, ErrTooLarge, 1},
		{"juntos grandes", []BatchOp{{Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}, {Kind: KindInsert, Data: big}}, ErrTooLarge, 6},
		{"no entregado", []BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: KindUpdate, ID: 1 << 30, Data: "x"}}, ErrNotFound, 1},
		{"update eliminado", []BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: KindUpdate, ID: 0, Data: "x"}, {Kind: KindUpdate, ID: 4, Data: "x"}}, ErrNotFound, 2},
		{"delete eliminado", []BatchOp{{Kind: KindDelete, ID: 3}, {Kind: KindDelete, ID: 4}}, ErrNotFound, 1},
		{"conflicto", []BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: KindDelete, ID: 5}, {Kind: KindUpdate, ID: 2, Data: "x", IfOp: op2}}, ErrConflict, 2},
		{"delete conflicto", []BatchOp{{Kind: KindUpdate, ID: 0, Data: "x"}, {Kind: KindDelete, ID: 3, IfOp: 1}}, ErrConflict, 1},
		{"repetido", []BatchOp{{Kind: KindUpdate, ID: 0, Data: "x"}, {Kind: KindDelete, ID: 0}}, ErrRepeated, 1},
		{"tipo", []BatchOp{{Kind: KindInsert, Data: "x"}, {Kind: 9}}, ErrOpKind, 1},
		{"demasiadas", make([]BatchOp, MaxCount+1), ErrCount, -1},
	}
	for _, c := range cases {
		_, err := s.Batch(c.ops)
		if err == nil || c.err != nil && !errors.Is(err, c.err) || opAt(err) != c.at {
			t.Fatalf("%s: %v (op %d), quería %v en la op %d", c.name, err, opAt(err), c.err, c.at)
		}
		w.check(t, s, ID(s.st.NextID.Load()))
	}
	if op := readOp(t, s, 3); s.DeleteIf(3, op+1) == nil || s.DeleteIf(3, op) != nil {
		t.Fatal("DeleteIf")
	}
	delete(w, 3)
	if err := s.UpdateIf(3, "x", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateIf de un eliminado: %v", err)
	}
	if err := s.Update(3, "revive"); err != nil { // Update sigue ciego
		t.Fatal(err)
	}
	w[3] = []byte("revive")
	// un Batch que no cabe en el .segment en curso va entero al siguiente
	filler, _ := s.Insert(strings.Repeat("f", 200)) // el en curso tiene al menos 240 B
	w[filler] = []byte(strings.Repeat("f", 200))
	seg := s.st.Segment
	ops := []BatchOp{{Kind: KindUpdate, ID: 0, Data: strings.Repeat("u", 1300)}}
	for range 2 {
		ops = append(ops, BatchOp{Kind: KindInsert, Data: strings.Repeat("i", 1300)})
	}
	if ids, err = s.Batch(ops); err != nil {
		t.Fatal(err)
	}
	w[0] = []byte(strings.Repeat("u", 1300))
	for _, id := range append(ids, 0) {
		w[id] = s.mustRead(t, id)
		if ref, _ := s.refs.one(id); ref.Segment != seg+1 {
			t.Fatalf("el Batch se partió: id %d en el .segment %d (en curso %d)", id, ref.Segment, seg)
		}
	}
	w.check(t, s, ID(s.st.NextID.Load()))
}

func TestBatchIndex(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	ids, err := s.InsertMany([]any{doc("a", 1, 1, "active"), doc("b", 1, 2, "active"), doc("c", 2, 3, "pending"), doc("d", 2, 4, "pending")})
	if err != nil {
		t.Fatal(err)
	}
	a, b, c, d := ids[0], ids[1], ids[2], ids[3]
	// un valor único que suelta una op lo puede tomar una op siguiente del mismo Batch
	if _, err := s.Batch([]BatchOp{
		{Kind: KindUpdate, ID: a, Data: doc("a2", 1, 1, "archived")},
		{Kind: KindInsert, Data: doc("a", 3, 1, "active")},
		{Kind: KindDelete, ID: c},
		{Kind: KindInsert, Data: doc("c", 3, 2, "canceled")},
	}); err != nil {
		t.Fatal(err)
	}
	verify(t, s)
	before := map[string]int{}
	for _, st := range statuses {
		before[st], _ = s.Count("status", st)
	}
	next := ID(s.st.NextID.Load())
	rejected := []struct {
		name string
		ops  []BatchOp
		at   int
	}{
		{"contra lo guardado", []BatchOp{{Kind: KindUpdate, ID: d, Data: doc("d", 9, 9, "archived")}, {Kind: KindInsert, Data: doc("z1", 1, 1, "active")}, {Kind: KindUpdate, ID: b, Data: doc("a2", 1, 1, "active")}}, 2},
		{"entre ops", []BatchOp{{Kind: KindDelete, ID: d}, {Kind: KindInsert, Data: doc("z2", 1, 1, "active")}, {Kind: KindInsert, Data: doc("z2", 1, 2, "active")}}, 2},
		{"tomar antes de que se suelte", []BatchOp{{Kind: KindUpdate, ID: b, Data: doc("d", 1, 1, "active")}, {Kind: KindUpdate, ID: d, Data: doc("d9", 1, 1, "active")}}, 0},
	}
	for _, r := range rejected {
		if _, err := s.Batch(r.ops); !errors.Is(err, ErrDuplicate) || opAt(err) != r.at {
			t.Fatalf("%s: %v en la op %d, quería ErrDuplicate en la %d", r.name, err, opAt(err), r.at)
		}
		verify(t, s)
		for _, st := range statuses {
			if n, _ := s.Count("status", st); n != before[st] {
				t.Fatalf("%s: el bitmap cambió en %s: %d → %d", r.name, st, before[st], n)
			}
		}
	}
	if got, _ := s.Find("code", "z1", 10); len(got) != 0 {
		t.Fatalf("entró parte de un Batch rechazado: %v", got)
	}
	// un Batch rechazado no deja suelto en el lote el valor que su op soltó: otro comando del mismo lote no lo toma
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, err := s.Batch([]BatchOp{{Kind: KindUpdate, ID: b, Data: doc("libre", 1, 1, "active")}, {Kind: KindInsert, Data: doc("a", 1, 1, "active")}})
				if !errors.Is(err, ErrDuplicate) || opAt(err) != 1 {
					t.Errorf("Batch que choca: %v", err)
					return
				}
			}
		}()
	}
	for range 300 {
		if _, err := s.Insert(doc("b", 5, 5, "active")); !errors.Is(err, ErrDuplicate) {
			t.Fatalf("tomó el valor que soltó un Batch rechazado: %v", err)
		}
	}
	close(stop)
	wg.Wait()
	verify(t, s)
	// en el orden correcto el intercambio pasa: d suelta su código y b lo toma
	if _, err := s.Batch([]BatchOp{{Kind: KindUpdate, ID: d, Data: doc("d9", 1, 1, "active")}, {Kind: KindUpdate, ID: b, Data: doc("d", 1, 1, "active")}}); err != nil {
		t.Fatal(err)
	}
	verify(t, s)
	if got, _ := s.Find("code", "d", 10); len(got) != 1 || got[0] != b {
		t.Fatalf("Find d: %v", got)
	}
	if ID(s.st.NextID.Load()) < next {
		t.Fatal("NextID retrocedió")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	verify(t, s)
	s.Close()
	if err := Doctor(Options{Dir: dir, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	verify(t, s)
}

// TestBatchConflict: varios Batch leen el mismo registro y lo escriben con el Op que leyeron: gana uno entero.
func TestBatchConflict(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	id, _ := s.Insert("0")
	for round := range 20 {
		op := readOp(t, s, id)
		var ok, conflict atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for g := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := s.Batch([]BatchOp{
					{Kind: KindInsert, Data: fmt.Sprintf("r%d g%d", round, g)},
					{Kind: KindUpdate, ID: id, Data: fmt.Sprintf("r%d g%d", round, g), IfOp: op},
				})
				switch {
				case err == nil:
					ok.Add(1)
				case errors.Is(err, ErrConflict) && opAt(err) == 1:
					conflict.Add(1)
				default:
					t.Error(err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if ok.Load() != 1 || conflict.Load() != 15 {
			t.Fatalf("ronda %d: %d ganaron, %d en conflicto", round, ok.Load(), conflict.Load())
		}
	}
	// solo los Insert de los 20 ganadores existen: los demás son huecos
	n := 0
	for from := ID(0); ; {
		rows, next, err := s.ReadFrom(from, 1000)
		if err != nil {
			t.Fatal(err)
		}
		n += len(rows)
		if next == 0 {
			break
		}
		from = next
	}
	if n != 21 {
		t.Fatalf("hay %d registros, quería 21", n)
	}
}

// TestUpdateIfCounter: un saldo que muchas goroutines suben leyendo y escribiendo con UpdateIf hasta lograrlo.
func TestUpdateIfCounter(t *testing.T) {
	s := openTest(t, t.TempDir(), 64<<10)
	defer s.Close()
	id, _ := s.Insert(map[string]int{"saldo": 0})
	const workers, each = 16, 25
	var conflicts atomic.Int64
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() { // Compact en línea mientras tanto
		defer bg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := s.Compact(false); err != nil {
				t.Error(err)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range each {
				for {
					r, err := s.Read(id)
					if err != nil {
						t.Error(err)
						return
					}
					var v map[string]int
					json.Unmarshal(r.Data, &v)
					v["saldo"]++
					err = s.UpdateIf(id, v, r.Op)
					if err == nil {
						break
					}
					if !errors.Is(err, ErrConflict) {
						t.Error(err)
						return
					}
					conflicts.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	bg.Wait()
	var v map[string]int
	json.Unmarshal(s.mustRead(t, id), &v)
	if v["saldo"] != workers*each {
		t.Fatalf("saldo %d, quería %d", v["saldo"], workers*each)
	}
	t.Logf("%d conflictos reintentados", conflicts.Load())
}

// TestBatchConcurrent: Batch junto a Insert, Update, Delete e InsertMany, con Compact en línea y CreateIndex en
// construcción (la bitácora).
func TestBatchConcurrent(t *testing.T) {
	s := openTest(t, t.TempDir(), 128<<10)
	defer s.Close()
	fillDocs(t, s, 500, 8)
	w := map[ID][]byte{}
	var mu sync.Mutex
	var codes atomic.Int64
	code := func() string { return fmt.Sprintf("k%d", codes.Add(1)) }
	put := func(id ID, data any) {
		b, _ := json.Marshal(data)
		mu.Lock()
		w[id] = b
		mu.Unlock()
	}
	var wg sync.WaitGroup
	for g := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mine := []ID{}
			for i := range 60 {
				var err error
				switch {
				case g%3 == 0 && len(mine) >= 2: // Batch: dos Insert, un Update y un Delete de los suyos
					up, del := mine[0], mine[1]
					d0, d1, du := doc(code(), g%4, i, statuses[i%4]), doc(code(), g%4, i, "active"), doc(code(), 1, 1, "archived")
					var ids []ID
					var r Record
					if r, err = s.Read(up); err == nil {
						ids, err = s.Batch([]BatchOp{{Kind: KindInsert, Data: d0}, {Kind: KindUpdate, ID: up, Data: du, IfOp: r.Op}, {Kind: KindDelete, ID: del}, {Kind: KindInsert, Data: d1}})
					}
					if err == nil {
						put(ids[0], d0)
						put(ids[1], d1)
						put(up, du)
						mu.Lock()
						delete(w, del)
						mu.Unlock()
						mine = append(mine[2:], up, ids[0], ids[1])
					}
				case g%3 == 1 && i%5 == 0:
					datas := []any{doc(code(), 1, i, "pending"), doc(code(), 2, i, "active")}
					var ids []ID
					if ids, err = s.InsertMany(datas); err == nil {
						put(ids[0], datas[0])
						put(ids[1], datas[1])
						mine = append(mine, ids...)
					}
				default:
					d := doc(code(), g%4, i, statuses[i%4])
					var id ID
					if id, err = s.Insert(d); err == nil {
						put(id, d)
						mine = append(mine, id)
						if i%3 == 0 {
							d = doc(code(), 3, i, "canceled")
							if err = s.Update(id, d); err == nil {
								put(id, d)
							}
						}
					}
				}
				if err != nil {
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
			}
		}
	}()
	createIndexes(t, s)
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	verify(t, s)
	for id, data := range w {
		if got := s.mustRead(t, id); !bytes.Equal(got, data) {
			t.Fatalf("id %d: %s, quería %s", id, got, data)
		}
	}
}

// TestBatchCrash: un Batch va en un solo .wal; tras la caída queda entero o no queda, también en los índices.
func TestBatchCrash(t *testing.T) {
	for _, torn := range []bool{false, true} {
		t.Run(fmt.Sprintf("wal_roto=%v", torn), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			createIndexes(t, s)
			w := want{}
			base := make([]ID, 6)
			for i := range base {
				id, err := s.Insert(doc(fmt.Sprintf("s%d", i), 1, i, "active"))
				if err != nil {
					t.Fatal(err)
				}
				base[i], w[id] = id, s.mustRead(t, id)
			}
			ops := []BatchOp{
				{Kind: KindUpdate, ID: base[0], Data: doc("s0x", 2, 0, "archived"), IfOp: readOp(t, s, base[0])},
				{Kind: KindDelete, ID: base[1]},
				{Kind: KindInsert, Data: doc("s1", 3, 0, "pending")}, // toma el código que suelta el Delete
				{Kind: KindUpdate, ID: base[2], Data: doc("s2", 2, 2, "canceled")},
			}
			for i := range 12 {
				ops = append(ops, BatchOp{Kind: KindInsert, Data: doc(fmt.Sprintf("g%02d", i), 2, i, "pending")})
			}
			ids, err := s.Batch(ops)
			if err != nil {
				t.Fatal(err)
			}
			if !torn {
				for _, id := range append(ids, base[0], base[2]) {
					w[id] = s.mustRead(t, id)
				}
				delete(w, base[1])
			}
			batch := s.st.Batch
			s.closed.Store(true)
			s.release()
			if torn { // el .wal del Batch a medias
				info, err := os.Stat(s.paths.wal(batch))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(s.paths.wal(batch), info.Size()/2); err != nil {
					t.Fatal(err)
				}
			}
			files, _ := dataFiles(s)
			for _, f := range append(files, s.paths.ref()) { // y se pierde todo lo que no tuvo fsync
				if err := os.Truncate(f, 0); err != nil {
					t.Fatal(err)
				}
			}
			s = openTest(t, dir, 0)
			if want := 6 + 16*b2i(!torn); s.replayed != want {
				t.Fatalf("rehízo %d registros, quería %d", s.replayed, want)
			}
			w.check(t, s, ids[len(ids)-1]+1)
			verify(t, s)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if err := Doctor(Options{Dir: dir, Model: "m"}); err != nil {
				t.Fatal(err)
			}
			s = openTest(t, dir, 0)
			defer s.Close()
			w.check(t, s, ids[len(ids)-1]+1)
			verify(t, s)
		})
	}
}

// JSTORE_BENCH=1 go test -run TestBatchBench -v ./jstore
func TestBatchBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	data := bytes.Repeat([]byte("j"), 250)
	for _, writers := range []int{1, 16, 256} {
		for _, size := range []int{10, 100} {
			for _, together := range []bool{true, false} {
				rate := batchRound(t, writers, size, together, data)
				mode := fmt.Sprintf("Batch(%d)", size)
				if !together {
					mode = fmt.Sprintf("%d sueltas", size)
				}
				t.Logf("%3d escritores, %-12s %9.0f ops/s", writers, mode, rate)
			}
		}
	}
	for _, writers := range []int{1, 16, 256} {
		for _, shared := range []bool{false, true} {
			s := openTest(t, t.TempDir(), 0)
			own := make([]ID, writers)
			for g := range own {
				own[g], _ = s.Insert(data)
			}
			var n, conflicts atomic.Int64
			var wg sync.WaitGroup
			start := time.Now()
			for g := range writers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					id := own[g]
					if shared {
						id = own[0]
					}
					for time.Since(start) < 2*time.Second {
						r, err := s.Read(id)
						if err != nil {
							t.Error(err)
							return
						}
						switch err := s.UpdateIf(id, data, r.Op); {
						case err == nil:
							n.Add(1)
						case errors.Is(err, ErrConflict):
							conflicts.Add(1)
						default:
							t.Error(err)
							return
						}
					}
				}()
			}
			wg.Wait()
			secs := time.Since(start).Seconds()
			s.Close()
			mode := "sin contención"
			if shared {
				mode = "un solo id"
			}
			t.Logf("%3d escritores, UpdateIf %-15s %9.0f logrados/s, %9.0f conflictos/s", writers, mode, float64(n.Load())/secs, float64(conflicts.Load())/secs)
		}
	}
}

// batchRound mide 2 s de ops mezcladas (40 % Insert, 40 % Update, 20 % Delete de los ids de cada escritor), juntas
// en un Batch o sueltas; da ops por segundo.
func batchRound(t *testing.T, writers, size int, together bool, data []byte) float64 {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	var n atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			datas := make([]any, size)
			for i := range datas {
				datas[i] = data
			}
			mine, err := s.InsertMany(datas)
			if err != nil {
				t.Error(err)
				return
			}
			inserts, updates := size*4/10, size*4/10
			deletes := size - inserts - updates
			for time.Since(start) < 2*time.Second {
				ops := make([]BatchOp, 0, size)
				for i := range updates {
					ops = append(ops, BatchOp{Kind: KindUpdate, ID: mine[deletes+i], Data: data})
				}
				for i := range deletes {
					ops = append(ops, BatchOp{Kind: KindDelete, ID: mine[i]})
				}
				for range inserts {
					ops = append(ops, BatchOp{Kind: KindInsert, Data: data})
				}
				var ids []ID
				if together {
					if ids, err = s.Batch(ops); err != nil {
						t.Error(err)
						return
					}
				} else {
					for _, op := range ops {
						switch op.Kind {
						case KindUpdate:
							err = s.Update(op.ID, op.Data)
						case KindDelete:
							err = s.Delete(op.ID)
						default:
							var id ID
							id, err = s.Insert(op.Data)
							ids = append(ids, id)
						}
						if err != nil {
							t.Error(err)
							return
						}
					}
				}
				mine = append(mine[deletes:], ids...)
				n.Add(int64(size))
			}
		}()
	}
	wg.Wait()
	return float64(n.Load()) / time.Since(start).Seconds()
}
