package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"testing"
	"time"
)

// allOps lee con ReadOps desde from, de a limit, hasta que no hay más; revisa el orden y que ninguna página corte un
// comando.
func allOps(t *testing.T, s *Store, from uint64, limit int) []Change {
	t.Helper()
	out := []Change{}
	for {
		page, next, err := s.ReadOps(from, limit)
		if err != nil {
			t.Fatalf("ReadOps(%d): %v", from, err)
		}
		if len(page) == 0 {
			if next != from {
				t.Fatalf("ReadOps vacío dio next %d, quería %d", next, from)
			}
			return out
		}
		if page[len(page)-1].More {
			t.Fatalf("ReadOps(%d, %d) cortó un comando", from, limit)
		}
		for _, c := range page {
			if len(out) > 0 && c.Op <= out[len(out)-1].Op {
				t.Fatalf("Op fuera de orden: %d tras %d", c.Op, out[len(out)-1].Op)
			}
			out = append(out, c)
		}
		if next != page[len(page)-1].Op+1 {
			t.Fatalf("next %d tras el Op %d", next, page[len(page)-1].Op)
		}
		from = next
	}
}

// replayed aplica los cambios a un mapa id → datos.
func replayed(changes []Change, m map[ID][]byte) map[ID][]byte {
	if m == nil {
		m = map[ID][]byte{}
	}
	for _, c := range changes {
		if c.Kind == KindDelete {
			delete(m, c.ID)
		} else {
			m[c.ID] = c.Data
		}
	}
	return m
}

// sameAs revisa que el mapa sea lo que ReadFrom da del store.
func sameAs(t *testing.T, s *Store, m map[ID][]byte) {
	t.Helper()
	n := 0
	for from := ID(0); ; {
		rows, next, err := s.ReadFrom(from, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if !bytes.Equal(m[r.ID], r.Data) {
				t.Fatalf("id %d: réplica %q, store %q", r.ID, m[r.ID], r.Data)
			}
		}
		n += len(rows)
		if next == 0 {
			break
		}
		from = next
	}
	if n != len(m) {
		t.Fatalf("la réplica tiene %d ids, el store %d", len(m), n)
	}
}

// mutate hace rounds de comandos al azar (Insert, Update, Delete, InsertMany, Batch) sobre los ids que conoce.
func mutate(t *testing.T, s *Store, r *rand.Rand, rounds int, live map[ID]bool, mu *sync.Mutex) {
	t.Helper()
	pick := func() (ID, bool) {
		mu.Lock()
		defer mu.Unlock()
		for id := range live {
			delete(live, id) // nadie más lo toca hasta que vuelva
			return id, true
		}
		return 0, false
	}
	back := func(ids ...ID) {
		mu.Lock()
		for _, id := range ids {
			live[id] = true
		}
		mu.Unlock()
	}
	for i := range rounds {
		data := fmt.Sprintf("d%d-%d", r.Int63(), i)
		switch k := r.Intn(10); {
		case k < 3:
			id, err := s.Insert(data)
			if err != nil {
				t.Error(err)
				return
			}
			back(id)
		case k < 5:
			if id, ok := pick(); ok {
				if err := s.Update(id, data); err != nil {
					t.Error(err)
					return
				}
				back(id)
			}
		case k < 6:
			if id, ok := pick(); ok {
				if err := s.Delete(id); err != nil {
					t.Error(err)
					return
				}
			}
		case k < 8:
			ids, err := s.InsertMany(many(data, 1+r.Intn(30)))
			if err != nil {
				t.Error(err)
				return
			}
			back(ids...)
		default:
			ops := []BatchOp{{Kind: KindInsert, Data: data}, {Kind: KindInsert, Data: data + "b"}}
			var up, del ID
			okUp, okDel := false, false
			if up, okUp = pick(); okUp {
				ops = append(ops, BatchOp{Kind: KindUpdate, ID: up, Data: data + "u"})
			}
			if del, okDel = pick(); okDel {
				ops = append(ops, BatchOp{Kind: KindDelete, ID: del})
			}
			ids, err := s.Batch(ops)
			if err != nil {
				t.Error(err)
				return
			}
			back(ids...)
			if okUp {
				back(up)
			}
		}
	}
}

// TestReadOps: ReadOps reproduce los comandos de varios escritores; un lector que sigue la cola mientras escriben y
// la lectura de todo al final, de a pocos, dan lo mismo que ReadFrom.
func TestReadOps(t *testing.T) {
	s := openTest(t, t.TempDir(), 16<<10)
	defer s.Close()
	if _, _, err := s.ReadOps(0, 0); !errors.Is(err, ErrCount) {
		t.Fatalf("ReadOps limit 0: %v", err)
	}
	live, mu := map[ID]bool{}, &sync.Mutex{}
	var wg sync.WaitGroup
	done, stop := make(chan struct{}), make(chan struct{})
	tail := map[ID][]byte{}
	var from uint64
	go func() { // sigue la cola mientras escriben; al parar, lee hasta que no quede nada
		defer close(done)
		stopped := false
		for {
			page, next, err := s.ReadOps(from, 50)
			if err != nil {
				t.Error(err)
				return
			}
			if len(page) > 0 && page[len(page)-1].More {
				t.Error("la cola cortó un comando")
				return
			}
			replayed(page, tail)
			from = next
			if stopped && len(page) == 0 {
				return
			}
			select {
			case <-stop:
				stopped = true
			default:
			}
		}
	}()
	for g := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mutate(t, s, rand.New(rand.NewSource(int64(g))), 250, live, mu)
		}()
	}
	wg.Wait()
	close(stop)
	<-done
	if t.Failed() {
		t.FailNow()
	}
	sameAs(t, s, tail)
	all := allOps(t, s, 0, 7)
	sameAs(t, s, replayed(all, nil))
	if from != all[len(all)-1].Op+1 {
		t.Fatalf("la cola terminó en %d, quería %d", from, all[len(all)-1].Op+1)
	}
	mid := all[len(all)/2].Op // desde un Op cualquiera: el sufijo
	if got := allOps(t, s, mid, 1000); len(got) != len(all)-len(all)/2 || got[0].Op != mid {
		t.Fatalf("ReadOps(%d) dio %d cambios, quería %d", mid, len(got), len(all)-len(all)/2)
	}
}

// TestReadOpsCommand: un InsertMany o un Batch sale entero aunque pase de limit; Kind y Data de cada op.
func TestReadOpsCommand(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	a, _ := s.Insert("a")
	b, _ := s.Insert("b")
	ids, err := s.InsertMany(many("g", 50))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Batch([]BatchOp{{Kind: KindUpdate, ID: a, Data: "a2"}, {Kind: KindDelete, ID: b}, {Kind: KindInsert, Data: "c"}}); err != nil {
		t.Fatal(err)
	}
	page, next, err := s.ReadOps(0, 3)
	if err != nil || len(page) != 52 || next != page[51].Op+1 {
		t.Fatalf("ReadOps(0, 3): %d cambios, next %d, %v; quería los 2 Insert y el InsertMany entero", len(page), next, err)
	}
	if page[2].ID != ids[0] || !page[2].More || page[51].More || string(page[51].Data) != "g 49" {
		t.Fatalf("InsertMany: %+v … %+v", page[2], page[51])
	}
	page, next, err = s.ReadOps(next, 1)
	if err != nil || len(page) != 3 {
		t.Fatalf("Batch: %d cambios %v", len(page), err)
	}
	if page[0].Kind != KindUpdate || string(page[0].Data) != "a2" || page[1].Kind != KindDelete || page[1].ID != b || page[1].Data != nil || page[2].Kind != KindInsert {
		t.Fatalf("Batch: %+v", page)
	}
	if page, same, err := s.ReadOps(next, 10); err != nil || len(page) != 0 || same != next {
		t.Fatalf("sin cambios nuevos: %d %d %v", len(page), same, err)
	}
}

// TestReadOpsReopen: tras cerrar y abrir, y tras una caída (con y sin pérdida de lo que no tuvo fsync), ReadOps da la
// misma secuencia; con más de opsEvery Op, desde un Op del medio usa el .ops.
func TestReadOpsReopen(t *testing.T) {
	for _, mode := range []string{"close", "crash", "crash-lose", "crash-ref"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 64<<10)
			live, mu := map[ID]bool{}, &sync.Mutex{}
			rounds := 150
			if mode == "crash-lose" || mode == "crash-ref" {
				rounds = 20 // menos de syncEvery lotes: se pierde lo que no tuvo fsync (todo, o solo el .ref)
			}
			mutate(t, s, rand.New(rand.NewSource(1)), rounds, live, mu)
			before := allOps(t, s, 0, 100)
			switch mode {
			case "close":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			default:
				crash(t, s, mode == "crash-lose")
				if mode == "crash-ref" { // los datos llegaron al disco, los Ref no: rehacer no repite los Delete
					if err := os.Truncate(s.paths.ref(), 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			s = openTest(t, dir, 64<<10)
			defer s.Close()
			after := allOps(t, s, 0, 100)
			sameChanges(t, before, after)
			deletes := 0
			for _, c := range after {
				deletes += b2i(c.Kind == KindDelete)
			}
			if n := countRecords(t, s, extRecycle); n != deletes { // rehacer un Delete no lo repite en el .recycle
				t.Fatalf("%d registros en los .recycle, %d Delete", n, deletes)
			}
			sameAs(t, s, replayed(after, nil))
			mutate(t, s, rand.New(rand.NewSource(2)), 300, live, mu)
			all := allOps(t, s, 0, MaxCount)
			if s.ops.count.Load() == 0 {
				t.Fatalf("sin entradas en el .ops tras %d cambios", len(all))
			}
			sameAs(t, s, replayed(all, nil))
			for _, k := range []int{len(all) / 3, len(all) - 5} {
				got := allOps(t, s, all[k].Op, 64)
				sameChanges(t, all[k:], got)
			}
		})
	}
}

// sameChanges revisa que dos secuencias de cambios sean iguales.
func sameChanges(t *testing.T, a, b []Change) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%d cambios, quería %d", len(b), len(a))
	}
	for i := range a {
		if a[i].Op != b[i].Op || a[i].ID != b[i].ID || a[i].Kind != b[i].Kind || a[i].More != b[i].More || !bytes.Equal(a[i].Data, b[i].Data) {
			t.Fatalf("cambio %d: %+v, quería %+v", i, b[i], a[i])
		}
	}
}

// TestReadOpsCompact: sin Retain, Compact sube Gone y ReadOps desde antes da ErrOpGone; con Retain, Compact no toca lo
// que está por encima del piso, ReadOps desde el piso da la misma secuencia, y el piso sobrevive al cerrar.
func TestReadOpsCompact(t *testing.T) {
	for _, prune := range []bool{false, true} {
		t.Run(fmt.Sprintf("prune=%v", prune), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 4<<10)
			live, mu := map[ID]bool{}, &sync.Mutex{}
			mutate(t, s, rand.New(rand.NewSource(3)), 250, live, mu)
			all := allOps(t, s, 0, 1000)
			floor := all[len(all)/2].Op
			if err := s.Retain(floor); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil { // el piso queda en el .state
				t.Fatal(err)
			}
			s = openTest(t, dir, 4<<10)
			if s.retain != floor {
				t.Fatalf("Retain tras abrir: %d, quería %d", s.retain, floor)
			}
			if err := s.Compact(prune); err != nil {
				t.Fatal(err)
			}
			gone := s.Gone()
			if gone == 0 || gone > floor {
				t.Fatalf("Gone %d con Retain %d", gone, floor)
			}
			if _, _, err := s.ReadOps(0, 10); !errors.Is(err, ErrOpGone) {
				t.Fatalf("ReadOps(0) tras Compact: %v", err)
			}
			k := 0
			for all[k].Op < floor {
				k++
			}
			sameChanges(t, all[k:], allOps(t, s, floor, 33))
			sameAs(t, s, replayed(allOps(t, s, gone, 33), replayedBelow(all, gone)))
			if err := s.Retain(gone - 1); !errors.Is(err, ErrOpGone) {
				t.Fatalf("Retain por debajo de Gone: %v", err)
			}
			mutate(t, s, rand.New(rand.NewSource(4)), 150, live, mu)
			after := allOps(t, s, floor, 50)
			if err := s.Retain(0); err != nil { // sin piso: Compact borra lo sellado y sube Gone más allá
				t.Fatal(err)
			}
			last := after[len(after)-1].Op
			if err := s.Compact(prune); err != nil {
				t.Fatal(err)
			}
			if s.Gone() <= last {
				t.Fatalf("Gone %d sin Retain tras compactar hasta %d", s.Gone(), last)
			}
			if _, _, err := s.ReadOps(floor, 10); !errors.Is(err, ErrOpGone) {
				t.Fatalf("ReadOps(%d) sin Retain: %v", floor, err)
			}
			if page, next, err := s.ReadOps(s.Gone(), 10); err != nil || len(page) != 0 || next != s.Gone() {
				t.Fatalf("ReadOps(Gone): %d %d %v", len(page), next, err)
			}
			if err := s.Update(all[0].ID, "nuevo"); err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// replayedBelow aplica los cambios con Op menor que gone: el estado de una réplica que ya los tenía.
func replayedBelow(all []Change, gone uint64) map[ID][]byte {
	m := map[ID][]byte{}
	for _, c := range all {
		if c.Op < gone {
			replayed([]Change{c}, m)
		}
	}
	return m
}

// TestReadOpsDoctor: sin .ops ni .ref, Doctor los reconstruye; un .ops dañado en medio se reconstruye al abrir y uno
// con la última entrada a medias se corta.
func TestReadOpsDoctor(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 64<<10)
	for range 12 { // más de opsEvery Op: hay entradas
		if _, err := s.InsertMany(many("x", 1000)); err != nil {
			t.Fatal(err)
		}
	}
	live, mu := map[ID]bool{}, &sync.Mutex{}
	mutate(t, s, rand.New(rand.NewSource(5)), 300, live, mu)
	if err := s.Retain(7); err != nil {
		t.Fatal(err)
	}
	all := allOps(t, s, 0, MaxCount)
	mid := len(all) * 2 / 3
	entries := s.ops.count.Load()
	if entries < 2 {
		t.Fatalf("%d entradas en el .ops", entries)
	}
	crash(t, s, false)
	p := paths{dir, "m"}
	os.Remove(p.ops())
	os.Remove(p.ref())
	if err := Doctor(Options{Dir: dir, Model: "m", SegmentSize: 64 << 10}); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 64<<10)
	if s.ops.count.Load() < 2 || s.retain != 7 {
		t.Fatalf("tras Doctor: %d entradas, Retain %d", s.ops.count.Load(), s.retain)
	}
	sameChanges(t, all, allOps(t, s, 0, 500))
	sameChanges(t, all[mid:], allOps(t, s, all[mid].Op, 500))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p.ops(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("roto"), opsEntry+3) // la segunda entrada
	f.Close()
	s = openTest(t, dir, 64<<10)
	sameChanges(t, all[mid:], allOps(t, s, all[mid].Op, 500))
	n := s.ops.count.Load()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p.ops())
	os.Truncate(p.ops(), info.Size()-5) // la última a medias
	s = openTest(t, dir, 64<<10)
	defer s.Close()
	if s.ops.count.Load() != n-1 {
		t.Fatalf("tras cortar la cola: %d entradas, quería %d", s.ops.count.Load(), n-1)
	}
	sameChanges(t, all, allOps(t, s, 0, 500))
}

// TestReadOpsLegacy: un store de antes (sin .ops, .state Fmt 1) abre, reconstruye el .ops y da su historia; si ya
// estaba compactado, la historia de antes no está (Gone).
func TestReadOpsLegacy(t *testing.T) {
	for _, compacted := range []bool{false, true} {
		t.Run(fmt.Sprintf("compactado=%v", compacted), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 4<<10)
			mutate(t, s, rand.New(rand.NewSource(6)), 200, map[ID]bool{}, &sync.Mutex{})
			if compacted {
				if err := s.Compact(true); err != nil {
					t.Fatal(err)
				}
			}
			all := allOps(t, s, s.Gone(), 100)
			last := s.published.Load()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			p := paths{dir, "m"}
			os.Remove(p.ops())
			legacyState(t, p.state())
			s = openTest(t, dir, 4<<10)
			defer s.Close()
			if !compacted {
				if s.Gone() != 0 {
					t.Fatalf("Gone %d con la historia entera", s.Gone())
				}
				sameChanges(t, all, allOps(t, s, 0, 100))
				return
			}
			if s.Gone() <= last {
				t.Fatalf("Gone %d en un store de antes ya compactado", s.Gone())
			}
			if _, _, err := s.ReadOps(0, 10); !errors.Is(err, ErrOpGone) {
				t.Fatalf("ReadOps(0): %v", err)
			}
		})
	}
}

// legacyState reescribe el .state como lo dejaba la versión anterior: Fmt 1, bytes 48..63 en cero.
func legacyState(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st := &stateFile{f: f}
	d, ok, _, err := st.read()
	if err != nil || !ok {
		t.Fatal(err)
	}
	b := d.encode()[:stateCopy]
	b[46], b[47] = 0, 1
	clear(b[48:])
	putCRC(b)
	if err := f.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(append(b, b...), 0); err != nil {
		t.Fatal(err)
	}
}

// putCRC recalcula el CRC de una copia del .state.
func putCRC(b []byte) {
	c := checksum(b[8:stateCopy])
	b[4], b[5], b[6], b[7] = byte(c>>24), byte(c>>16), byte(c>>8), byte(c)
}

// countRecords cuenta los registros válidos de los archivos de datos de una extensión.
func countRecords(t *testing.T, s *Store, ext string) int {
	t.Helper()
	nums, err := s.paths.numbers(dataDir, ext)
	if err != nil {
		t.Fatal(err)
	}
	kind := map[string]uint8{extSegment: FileSegment, extRecycle: FileRecycle}[ext]
	n := 0
	for _, num := range nums {
		if err := s.scanFile(kind, uint32(num), func(record, Ref) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// TestLegacyWal: un .wal «JWAL» (40 B, sin la posición del .recycle) que dejó la versión anterior se rehace igual.
func TestLegacyWal(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	w := fill(t, s, 10)
	crash(t, s, false)
	wals, err := s.paths.numbers(walDir, extWal)
	if err != nil || len(wals) < 10 {
		t.Fatalf("%d .wal %v", len(wals), err)
	}
	for _, b := range wals {
		path := s.paths.wal(b)
		buf, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		head, ok := decodeWalHead(buf)
		if !ok {
			continue // el roto que deja crash
		}
		old := make([]byte, walHeaderV1)
		copy(old, "JWAL")
		copy(old[8:], buf[8:walHeaderV1])
		c := checksum(old[8:walHeaderV1])
		old[4], old[5], old[6], old[7] = byte(c>>24), byte(c>>16), byte(c>>8), byte(c)
		if err := os.WriteFile(path, append(old, buf[head.size():]...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	if s.replayed != 16 {
		t.Fatalf("rehízo %d registros, quería 16", s.replayed)
	}
	w.check(t, s, 10)
	sameAs(t, s, replayed(allOps(t, s, 0, 5), nil))
}

// JSTORE_BENCH=1 go test -run TestReadOpsBench -v ./jstore
//
// ReadOps sobre 200.000 Insert de 250 B: recorrer todo de a 1.000 y una página de 100 desde un Op al azar (usa el .ops).
func TestReadOpsBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	datas := make([]any, 1000)
	for i := range datas {
		datas[i] = bytes.Repeat([]byte("j"), 250)
	}
	for range 200 {
		if _, err := s.InsertMany(datas); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	n := len(allOps(t, s, 0, 1000))
	all := time.Since(start)
	const rounds = 200
	start = time.Now()
	for range rounds {
		from := uint64(1 + rand.Intn(n))
		if _, _, err := s.ReadOps(from, 100); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("ReadOps de %d cambios de a 1.000: %v (%.0f cambios/s); una página de 100 desde un Op al azar: %v", n, all, float64(n)/all.Seconds(), time.Since(start)/rounds)
}
