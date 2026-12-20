package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// transfer mueve n de a a b en una Txn (2 lecturas y 2 escrituras); reintenta mientras haya conflicto.
func transfer(e *Engine, a, b Key, n int, conflicts *atomic.Int64) error {
	for {
		t, err := e.Begin()
		if err != nil {
			return err
		}
		recs, err := t.ReadMany([]Key{a, b})
		if err == nil {
			err = t.Update(a.Store, a.ID, balanceDoc(balanceOf(recs[0].Data)-n))
		}
		if err == nil {
			err = t.Update(b.Store, b.ID, balanceDoc(balanceOf(recs[1].Data)+n))
		}
		if err == nil {
			_, err = t.Commit()
		}
		t.Close()
		if !errors.Is(err, ErrConflict) {
			return err
		}
		conflicts.Add(1)
	}
}

// TestTxnTransfers: 64 escritores con Txn de transferencia entre cuentas de tres stores; los conflictos reintentan.
// La suma se conserva en cada foto que toman los lectores y al final.
func TestTxnTransfers(t *testing.T) {
	e, stores := openEngineTest(t, t.TempDir(), 64<<10)
	defer e.Close()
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
	var done, conflicts atomic.Int64
	for w := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for range 25 {
				a, b := keys[r.Intn(len(keys))], keys[r.Intn(len(keys))]
				if a == b {
					continue
				}
				if err := transfer(e, a, b, r.Intn(40), &conflicts); err != nil {
					t.Error(err)
					return
				}
				done.Add(1)
			}
		}()
	}
	var readers sync.WaitGroup
	for range 2 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for !stop.Load() {
				sn, _ := e.Snapshot()
				recs, err := sn.ReadMany(keys)
				sn.Close()
				if err != nil {
					t.Error(err)
					return
				}
				sum := 0
				for _, r := range recs {
					sum += balanceOf(r.Data)
				}
				if sum != total {
					t.Errorf("suma %d, quería %d", sum, total)
					return
				}
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	readers.Wait()
	recs, err := e.ReadMany(keys)
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	for _, r := range recs {
		sum += balanceOf(r.Data)
	}
	if sum != total {
		t.Fatalf("suma final %d, quería %d", sum, total)
	}
	if n, size := openSnaps(e.w); n != 0 || size != 0 {
		t.Fatalf("quedan %d fotos y %d Ref guardados", n, size)
	}
	t.Logf("transferencias %d, conflictos %d", done.Load(), conflicts.Load())
}

// TestTxnOwn: una Txn lee lo propio sobre su foto (documentos y IndexRaw), no lo ve nadie más hasta Commit, y Commit
// deja exactamente eso.
func TestTxnOwn(t *testing.T) {
	e, stores := openEngineTest(t, t.TempDir(), 0)
	defer e.Close()
	a, b := stores[0], stores[1]
	createRaw(t, a, "rk", false)
	createRaw(t, a, "ru", true)
	if err := a.CreateIndex(IndexDef{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true}); err != nil {
		t.Fatal(err)
	}
	x, _ := a.Insert(doc("x", 0, 0, "active"))
	y, _ := a.Insert(doc("y", 0, 0, "active"))
	z, _ := b.Insert("z")
	if err := a.IndexPut("rk", []byte("k1"), x, []byte("vx")); err != nil {
		t.Fatal(err)
	}
	if err := a.IndexPut("rk", []byte("k2"), y, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.IndexPut("ru", []byte("ux"), x, nil); err != nil {
		t.Fatal(err)
	}
	tx, err := e.Begin()
	if err != nil {
		t.Fatal(err)
	}
	n, err := tx.Insert(a, doc("n", 1, 1, "pending"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Update(a, x, doc("x2", 0, 0, "archived")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Delete(b, z); err != nil {
		t.Fatal(err)
	}
	if err := tx.Update(b, z, "z2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update de lo que la Txn eliminó: %v", err)
	}
	if err := tx.Update(a, 999, "no"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update de un id que no existe: %v", err)
	}
	if err := tx.IndexPut(a, "rk", []byte("k1"), n, []byte("vn")); err != nil {
		t.Fatal(err)
	}
	if err := tx.IndexDel(a, "rk", []byte("k2"), y); err != nil {
		t.Fatal(err)
	}
	if err := tx.IndexDel(a, "ru", []byte("ux"), x); err != nil {
		t.Fatal(err)
	}
	if err := tx.IndexPut(a, "ru", []byte("ux"), n, nil); err != nil { // la clave única pasa de x a n
		t.Fatal(err)
	}
	// lo propio
	if r, err := tx.Read(a, x); err != nil || !bytes.Contains(r.Data, []byte(`"x2"`)) || r.Op != 0 {
		t.Fatalf("Txn.Read de lo propio: %q %d %v", r.Data, r.Op, err)
	}
	if _, err := tx.Read(b, z); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Txn.Read de lo eliminado: %v", err)
	}
	recs, err := tx.ReadMany([]Key{{a, n}, {a, y}, {b, z}, {a, x}})
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].Status != Active || recs[1].Status != Active || recs[2].Status != Deleted || !bytes.Contains(recs[3].Data, []byte("x2")) {
		t.Fatalf("Txn.ReadMany: %+v", recs)
	}
	got, _, err := tx.ScanRaw(a, "rk", RawQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	want := []RawEntry{{Key: []byte("k1"), ID: x, Value: []byte("vx")}, {Key: []byte("k1"), ID: n, Value: []byte("vn")}}
	sameEntries(t, "Txn.ScanRaw", got, want)
	if back, _, _ := tx.ScanRaw(a, "rk", RawQuery{Limit: 10, Reverse: true}); len(back) != 2 || back[0].ID != n {
		t.Fatalf("Txn.ScanRaw al revés: %+v", back)
	}
	for limit := 1; limit <= 2; limit++ { // por páginas
		all, after := []RawEntry{}, []byte(nil)
		for {
			page, next, err := tx.ScanRaw(a, "rk", RawQuery{Limit: limit, After: after})
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, page...)
			if next == nil {
				break
			}
			after = next
		}
		sameEntries(t, fmt.Sprintf("Txn.ScanRaw de a %d", limit), all, want)
	}
	if owner, ok, _ := tx.RawOwner(a, "ru", []byte("ux")); !ok || owner != n {
		t.Fatalf("Txn.RawOwner %d %v", owner, ok)
	}
	if v, ok, _ := tx.RawValue(a, "rk", []byte("k1"), n); !ok || string(v) != "vn" {
		t.Fatalf("Txn.RawValue %q %v", v, ok)
	}
	if es, _ := tx.RawGet(a, "rk", []byte("k2"), 10); len(es) != 0 {
		t.Fatalf("Txn.RawGet de lo quitado: %+v", es)
	}
	if c, _ := tx.RawCount(a, "rk"); c != 2 {
		t.Fatalf("Txn.RawCount %d, quería 2", c)
	}
	if c, _ := tx.RawCount(a, "rk", RawRange{Prefix: []byte("k2")}); c != 0 {
		t.Fatalf("Txn.RawCount k2 %d, quería 0", c)
	}
	if ids, _ := tx.Find(a, "code", "n", 10); len(ids) != 0 { // Find no ve lo propio
		t.Fatalf("Txn.Find vio lo propio: %v", ids)
	}
	// nadie más lo ve
	if _, err := a.Read(n); !errors.Is(err, ErrNotFound) {
		t.Fatalf("un Insert sin confirmar se ve: %v", err)
	}
	if c, _ := a.RawCount("rk"); c != 2 {
		t.Fatalf("RawCount antes de Commit %d", c)
	}
	ids, err := tx.Commit()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []ID{n}) {
		t.Fatalf("Commit dio %v, quería [%d]", ids, n)
	}
	if _, err := tx.Commit(); !errors.Is(err, ErrTxnDone) {
		t.Fatalf("segundo Commit: %v", err)
	}
	if r, _ := a.Read(x); !bytes.Contains(r.Data, []byte("x2")) {
		t.Fatalf("x tras Commit: %q", r.Data)
	}
	if _, err := b.Read(z); !errors.Is(err, ErrNotFound) {
		t.Fatalf("z tras Commit: %v", err)
	}
	if ids, _ := a.Find("code", "n", 10); !slices.Equal(ids, []ID{n}) {
		t.Fatalf("Find tras Commit: %v", ids)
	}
	live, _, _ := a.ScanRaw("rk", RawQuery{Limit: 10})
	sameEntries(t, "ScanRaw tras Commit", live, want)
	if owner, _, _ := a.RawOwner("ru", []byte("ux")); owner != n {
		t.Fatalf("RawOwner tras Commit %d", owner)
	}
}

// TestTxnMark: Mark y RollbackTo deshacen lo escrito después de la marca (también lo propio); Batch es todo o nada.
func TestTxnMark(t *testing.T) {
	e, stores := openEngineTest(t, t.TempDir(), 0)
	defer e.Close()
	a := stores[0]
	createRaw(t, a, "rk", false)
	x, _ := a.Insert("x")
	tx, _ := e.Begin()
	defer tx.Close()
	if err := tx.Update(a, x, "x1"); err != nil {
		t.Fatal(err)
	}
	m := tx.Mark()
	d1, _ := tx.Insert(a, "d1")
	if err := tx.Update(a, x, "x2"); err != nil {
		t.Fatal(err)
	}
	if err := tx.IndexPut(a, "rk", []byte("k"), d1, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.RollbackTo(m); err != nil {
		t.Fatal(err)
	}
	if r, _ := tx.Read(a, x); string(r.Data) != "x1" {
		t.Fatalf("tras RollbackTo, x = %q", r.Data)
	}
	if _, err := tx.Read(a, d1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("el Insert deshecho se ve: %v", err)
	}
	if c, _ := tx.RawCount(a, "rk"); c != 0 {
		t.Fatalf("el IndexPut deshecho se ve: %d", c)
	}
	if err := tx.RollbackTo(99); !errors.Is(err, ErrCount) {
		t.Fatalf("RollbackTo fuera del búfer: %v", err)
	}
	// Batch: si una op falla no queda ninguna
	_, err := tx.Batch([]EngineOp{
		{Store: a, Kind: KindInsert, Data: "b1"},
		{Store: a, Kind: KindIndexPut, Index: "rk", Key: []byte("b"), Of: 1},
		{Store: a, Kind: KindUpdate, ID: 12345, Data: "no"},
	})
	if opAt(err) != 2 || !errors.Is(err, ErrNotFound) {
		t.Fatalf("Txn.Batch: %v", err)
	}
	if tx.Mark() != m+0 || len(tx.order) != 1 {
		t.Fatalf("Txn.Batch fallido dejó algo: mark %d", tx.Mark())
	}
	ids, err := tx.Batch([]EngineOp{
		{Store: a, Kind: KindIndexPut, Index: "rk", Key: []byte("b"), Of: 2},
		{Store: a, Kind: KindInsert, Data: "b1"},
	})
	if err != nil || len(ids) != 1 {
		t.Fatalf("Txn.Batch con Of hacia adelante: %v %v", ids, err)
	}
	if owner, ok, _ := tx.RawOwner(a, "rk", []byte("b")); !ok || owner != ids[0] {
		t.Fatalf("Of no resolvió: %d %v", owner, ok)
	}
	got, err := tx.Commit()
	if err != nil || !slices.Equal(got, ids) {
		t.Fatalf("Commit %v %v", got, err)
	}
	if r, _ := a.Read(x); string(r.Data) != "x1" {
		t.Fatalf("x tras Commit %q", r.Data)
	}
	if _, err := a.Read(d1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("el Insert deshecho quedó: %v", err)
	}
}

// TestTxnConflict: gana la primera que confirma (Update contra Update, Delete contra Update, Txn contra un Update
// suelto); la perdedora no deja nada. Un único que choca responde *OpError con la posición en el búfer.
func TestTxnConflict(t *testing.T) {
	e, stores := openEngineTest(t, t.TempDir(), 0)
	defer e.Close()
	a, b := stores[0], stores[1]
	x, _ := a.Insert("x")
	y, _ := b.Insert("y")
	t1, _ := e.Begin()
	t2, _ := e.Begin()
	_ = t1.Update(a, x, "t1")
	_ = t2.Update(b, y, "t2-y")
	_ = t2.Update(a, x, "t2")
	if _, err := t1.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := t2.Commit(); !errors.Is(err, ErrConflict) {
		t.Fatalf("la segunda: %v", err)
	}
	if r, _ := b.Read(y); string(r.Data) != "y" {
		t.Fatalf("la perdedora dejó y = %q", r.Data)
	}
	t3, _ := e.Begin()
	_ = t3.Update(a, x, "t3")
	if err := a.Delete(x); err != nil { // un Delete suelto gana
		t.Fatal(err)
	}
	if _, err := t3.Commit(); !errors.Is(err, ErrConflict) {
		t.Fatalf("contra un Delete: %v", err)
	}
	t4, _ := e.Begin()
	if _, err := t4.Read(a, x); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	t4.Close()
	// únicos: dos Txn toman la misma clave; la segunda responde ErrDuplicate en la posición de su IndexPut
	createRaw(t, b, "ru", true)
	t5, _ := e.Begin()
	t6, _ := e.Begin()
	n5, _ := t5.Insert(b, "n5")
	_ = t5.IndexPut(b, "ru", []byte("k"), n5, nil)
	n6, _ := t6.Insert(b, "n6")
	_ = t6.Update(b, y, "y6")
	_ = t6.IndexPut(b, "ru", []byte("k"), n6, nil)
	if _, err := t5.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := t6.Commit(); !errors.Is(err, ErrDuplicate) || opAt(err) != 2 {
		t.Fatalf("único: %v", err)
	}
	if _, err := b.Read(n6); !errors.Is(err, ErrNotFound) {
		t.Fatalf("la Txn con el único repetido dejó su Insert: %v", err)
	}
	// IfOp en una Txn: se compara con la foto
	t7, _ := e.Begin()
	if _, err := t7.Batch([]EngineOp{{Store: b, Kind: KindUpdate, ID: y, Data: "v", IfOp: readOp(t, b, y) + 1}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("IfOp que no es el de la foto: %v", err)
	}
	t7.Close()
}

// TestTxnWriteSkew: dos guardias de turno; cada Txn ve a los dos y saca a uno distinto. Con aislamiento por foto (lo
// que valida Begin) las dos confirman: queda nadie de turno (write skew). Con CheckReads la segunda choca.
func TestTxnWriteSkew(t *testing.T) {
	for _, check := range []bool{false, true} {
		e, stores := openEngineTest(t, t.TempDir(), 0)
		s := stores[0]
		ann, _ := s.Insert("on")
		bob, _ := s.Insert("on")
		run := func(off ID) *Txn {
			tx, _ := e.BeginWith(TxnOptions{CheckReads: check})
			recs, _ := tx.ReadMany([]Key{{s, ann}, {s, bob}})
			on := 0
			for _, r := range recs {
				if string(r.Data) == "on" {
					on++
				}
			}
			if on == 2 {
				_ = tx.Update(s, off, "off")
			}
			return tx
		}
		t1, t2 := run(ann), run(bob)
		_, err1 := t1.Commit()
		_, err2 := t2.Commit()
		recs, _ := e.ReadMany([]Key{{s, ann}, {s, bob}})
		on := 0
		for _, r := range recs {
			if string(r.Data) == "on" {
				on++
			}
		}
		switch {
		case !check && (err1 != nil || err2 != nil || on != 0):
			t.Fatalf("aislamiento por foto: %v %v, de turno %d (se esperaba el write skew)", err1, err2, on)
		case check && (err1 != nil || !errors.Is(err2, ErrConflict) || on != 1):
			t.Fatalf("CheckReads: %v %v, de turno %d", err1, err2, on)
		}
		e.Close()
	}
}

// TestTxnCrash: una caída durante el Commit de una Txn (antes del fsync de su .wal, con la cola rota, tras el fsync
// sin aplicar, a medio aplicar) deja al reabrir toda la Txn o nada, también en los índices y los IndexRaw.
func TestTxnCrash(t *testing.T) {
	cases := []struct {
		name    string
		cut     int64
		lose    []string
		applied bool
	}{
		{"antes_del_fsync", -1, engineModels, false},
		{"cola_rota", 10, engineModels, false}, // sin su cola «JRAW» entera el lote nunca se confirmó
		{"tras_el_fsync", 0, engineModels, true},
		{"a_medio_aplicar", 0, []string{"b"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e, stores := openEngineTest(t, dir, 0)
			a, b := stores[0], stores[1]
			createIndexes(t, a)
			createRaw(t, b, "rk", true)
			x, _ := a.Insert(doc("x", 0, 0, "active"))
			y, _ := b.Insert("y")
			if err := b.IndexPut("rk", []byte("y"), y, nil); err != nil {
				t.Fatal(err)
			}
			beforeA, beforeB := liveState(t, a), liveState(t, b)
			tx, _ := e.Begin()
			n, _ := tx.Insert(a, doc("n", 1, 2, "pending"))
			_ = tx.Update(a, x, doc("x2", 0, 0, "archived"))
			_ = tx.Delete(b, y)
			_ = tx.IndexDel(b, "rk", []byte("y"), y)
			_ = tx.IndexPut(b, "rk", []byte("n"), n, []byte("v"))
			if _, err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			afterA, afterB := liveState(t, a), liveState(t, b)
			wal := lastEngineWal(t, dir)
			crashEngine(e)
			if tc.cut != 0 {
				cutWal(t, wal, tc.cut)
			}
			for _, m := range tc.lose {
				loseData(t, dir, m)
			}
			e, stores = openEngineTest(t, dir, 0)
			defer e.Close()
			a, b = stores[0], stores[1]
			wantA, wantB, key := afterA, afterB, "n"
			if !tc.applied {
				wantA, wantB, key = beforeA, beforeB, "y"
			}
			sameMap(t, "a", liveState(t, a), wantA)
			sameMap(t, "b", liveState(t, b), wantB)
			verify(t, a)
			es, _, err := b.ScanRaw("rk", RawQuery{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(es) != 1 || string(es[0].Key) != key {
				t.Fatalf("IndexRaw tras la caída: %+v, quería solo %q", es, key)
			}
		})
	}
}

// JSTORE_BENCH=1 go test -run TestTxnBench -v ./jstore
func TestTxnBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	data := bytes.Repeat([]byte("j"), 256)
	for _, snap := range []bool{false, true} {
		e, err := OpenEngine(EngineOptions{Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := e.Open("s")
		for range 1000 {
			if _, err := s.Insert(data); err != nil {
				t.Fatal(err)
			}
		}
		var sn *Snap
		if snap {
			sn, _ = e.Snapshot() // abierta todo el tiempo: el líder guarda cada Ref que pisa
		}
		inserts := benchLoop(t, 256, func(int) error {
			_, err := s.Insert(data)
			return err
		})
		r := rand.New(rand.NewSource(1))
		var mu sync.Mutex
		updates := benchLoop(t, 256, func(int) error {
			mu.Lock()
			id := ID(r.Intn(1000))
			mu.Unlock()
			return s.Update(id, data)
		})
		_, size := openSnaps(e.w)
		if sn != nil {
			if _, err := sn.Read(s, 1); err != nil {
				t.Fatal(err)
			}
			sn.Close()
		}
		e.Close()
		t.Logf("foto larga %-5v: 256 escritores %8.0f Insert/s, %8.0f Update/s (Ref guardados al final: %d)", snap, inserts, updates, size)
	}
	for _, accounts := range []int{1000, 64} {
		e, _ := OpenEngine(EngineOptions{Dir: t.TempDir()})
		stores := []*Store{}
		keys := []Key{}
		for i := range 2 {
			s, _ := e.Open(fmt.Sprintf("s%d", i))
			stores = append(stores, s)
			for range accounts / 2 {
				id, _ := s.Insert(balanceDoc(1000))
				keys = append(keys, Key{s, id})
			}
		}
		var conflicts atomic.Int64
		rngs := make([]*rand.Rand, 64)
		for i := range rngs {
			rngs[i] = rand.New(rand.NewSource(int64(i)))
		}
		start := time.Now()
		rate := benchLoop(t, 64, func(w int) error {
			r := rngs[w]
			a, b := keys[r.Intn(len(keys))], keys[r.Intn(len(keys))]
			for a == b {
				b = keys[r.Intn(len(keys))]
			}
			return transfer(e, a, b, 1, &conflicts)
		})
		secs := time.Since(start).Seconds()
		e.Close()
		t.Logf("Txn de transferencia (2 lecturas + 2 escrituras), 64 escritores, %4d cuentas: %7.0f/s, conflictos %.1f%% (%d)",
			accounts, rate, 100*float64(conflicts.Load())/(rate*secs+float64(conflicts.Load())), conflicts.Load())
	}
}
