package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// many arma n datos de prueba con una marca.
func many(tag string, n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s %d", tag, i)
	}
	return out
}

// consecutive revisa que los ids sean seguidos y que cada uno tenga su dato.
func consecutive(t *testing.T, s *Store, ids []ID, datas []any, w want) {
	t.Helper()
	for i, id := range ids {
		if i > 0 && id != ids[i-1]+1 {
			t.Fatalf("ids no consecutivos: %v", head(ids))
		}
		if w != nil {
			w[id] = []byte(datas[i].(string))
		}
	}
}

func TestInsertMany(t *testing.T) {
	s := openTest(t, t.TempDir(), 4<<10)
	defer s.Close()
	if ids, err := s.InsertMany(nil); ids != nil || err != nil {
		t.Fatalf("lista vacía: %v %v", ids, err)
	}
	w := want{}
	id, _ := s.Insert("suelto")
	w[id] = []byte("suelto")
	datas := many("a", 30)
	ids, err := s.InsertMany(datas)
	if err != nil || len(ids) != 30 || ids[0] != id+1 {
		t.Fatalf("InsertMany: %v %v", head(ids), err)
	}
	consecutive(t, s, ids, datas, w)
	// todo o nada antes de tomar ids: uno que no se codifica, o juntos más grandes que un .segment
	if _, err := s.InsertMany([]any{"bien", make(chan int)}); err == nil {
		t.Fatal("un registro que no se codifica debía fallar")
	}
	big := make([]any, 8)
	for i := range big {
		big[i] = strings.Repeat("g", 600) // cada uno cabe; juntos no
	}
	if _, err := s.InsertMany(big); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("juntos más grandes que un .segment: %v", err)
	}
	if _, err := s.InsertMany(make([]any, MaxCount+1)); !errors.Is(err, ErrCount) {
		t.Fatalf("demasiados: %v", err)
	}
	next, _ := s.Insert("siguiente")
	if next != ids[29]+1 {
		t.Fatalf("los errores consumieron ids: %d tras %d", next, ids[29])
	}
	w[next] = []byte("siguiente")
	// un grupo que no cabe en el .segment en curso va entero al siguiente
	datas = make([]any, 6)
	for i := range datas {
		datas[i] = strings.Repeat(fmt.Sprint(i), 500)
	}
	seg := s.st.Segment
	if ids, err = s.InsertMany(datas); err != nil {
		t.Fatal(err)
	}
	consecutive(t, s, ids, datas, w)
	for _, id := range ids {
		ref, _ := s.refs.one(id)
		if ref.Segment != seg+1 {
			t.Fatalf("el grupo se partió: id %d en el .segment %d (en curso %d)", id, ref.Segment, seg)
		}
	}
	w.check(t, s, ids[5]+1)
}

func TestInsertManyConcurrent(t *testing.T) {
	s := openTest(t, t.TempDir(), 64<<10)
	defer s.Close()
	var mu sync.Mutex
	w := want{}
	var wg sync.WaitGroup
	for g := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				if g%3 == 0 { // un tercio con InsertMany, el resto con Insert, Update y Delete
					datas := many(fmt.Sprintf("g%d-%d", g, i), 1+(g+i)%50)
					ids, err := s.InsertMany(datas)
					if err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					consecutive(t, s, ids, datas, w)
					mu.Unlock()
					continue
				}
				data := fmt.Sprintf("s%d-%d", g, i)
				id, err := s.Insert(data)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				w[id] = []byte(data)
				mu.Unlock()
				if i%4 == 0 {
					if err := s.Update(id, data+"u"); err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					w[id] = []byte(data + "u")
					mu.Unlock()
				}
				if i%7 == 0 {
					if err := s.Delete(id); err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					delete(w, id)
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	next := ID(s.st.NextID.Load())
	w.check(t, s, next)
}

func TestInsertManyIndex(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	createIndexes(t, s)
	docs := make([]any, 50)
	for i := range docs {
		docs[i] = doc(fmt.Sprintf("m%03d", i), i%4, i%9, statuses[i%3])
	}
	ids, err := s.InsertMany(docs)
	if err != nil {
		t.Fatal(err)
	}
	verify(t, s)
	before, _ := s.Count("status", "active")
	next := ID(s.st.NextID.Load())
	// duplicado dentro del mismo InsertMany: no toma ids
	if _, err := s.InsertMany([]any{doc("x1", 1, 1, "active"), doc("x1", 1, 2, "active")}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicado entre ellos: %v", err)
	}
	if ID(s.st.NextID.Load()) != next {
		t.Fatal("un duplicado entre ellos consumió ids")
	}
	// duplicado contra lo guardado: no entra ninguno (sus ids quedan como hueco)
	if _, err := s.InsertMany([]any{doc("x2", 1, 1, "active"), doc("m007", 1, 2, "active")}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicado contra lo guardado: %v", err)
	}
	if got, _ := s.Find("code", "x2", 10); len(got) != 0 {
		t.Fatalf("entró parte del grupo: %v", got)
	}
	if n, _ := s.Count("status", "active"); n != before {
		t.Fatalf("el bitmap cambió: %d → %d", before, n)
	}
	// muchos grupos a la vez que comparten un valor único: gana uno entero
	var ok, dup atomic.Int32
	var wg sync.WaitGroup
	for g := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.InsertMany([]any{doc(fmt.Sprintf("p%d", g), 1, 1, "pending"), doc("Z", 1, 1, "active")})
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
	if ok.Load() != 1 || dup.Load() != 31 {
		t.Fatalf("mismo valor a la vez: %d bien, %d duplicados", ok.Load(), dup.Load())
	}
	if n, _ := s.Count("status", "pending"); n != 1+countOf(docs, "pending") {
		t.Fatalf("pending: %d", n)
	}
	verify(t, s)
	if err := s.Update(ids[0], doc("m000", 9, 9, "canceled")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	verify(t, s)
	if ids, err := s.InsertMany([]any{doc("r1", 1, 1, "active"), doc("r2", 1, 1, "active")}); err != nil || ids[0] < next {
		t.Fatalf("InsertMany al reabrir: %v %v", ids, err)
	}
	verify(t, s)
}

// countOf cuenta los documentos con un estado.
func countOf(docs []any, status string) int {
	n := 0
	for _, d := range docs {
		if d.(map[string]any)["status"] == status {
			n++
		}
	}
	return n
}

// TestInsertManyCrash: un InsertMany va en un solo .wal; tras la caída queda entero o no queda.
func TestInsertManyCrash(t *testing.T) {
	for _, torn := range []bool{false, true} {
		t.Run(fmt.Sprintf("wal_roto=%v", torn), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			createIndexes(t, s)
			w := want{}
			for i := range 3 {
				d := doc(fmt.Sprintf("s%d", i), 1, i, "active")
				id, err := s.Insert(d)
				if err != nil {
					t.Fatal(err)
				}
				w[id] = s.mustRead(t, id)
			}
			docs := make([]any, 20)
			for i := range docs {
				docs[i] = doc(fmt.Sprintf("g%02d", i), 2, i, "pending")
			}
			ids, err := s.InsertMany(docs)
			if err != nil {
				t.Fatal(err)
			}
			if !torn {
				for _, id := range ids {
					w[id] = s.mustRead(t, id)
				}
			}
			batch := s.st.Batch
			s.closed.Store(true)
			s.release()
			if torn { // el .wal del grupo a medias: corta en el registro 11 de 20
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
			defer s.Close()
			if want := 3 + 20*b2i(!torn); s.replayed != want {
				t.Fatalf("rehízo %d registros, quería %d", s.replayed, want)
			}
			w.check(t, s, ids[19]+1)
			verify(t, s)
		})
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// mustRead lee los datos de un id.
func (s *Store) mustRead(t *testing.T, id ID) []byte {
	t.Helper()
	r, err := s.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Data
}

// dataFiles son los .segment y .recycle del store.
func dataFiles(s *Store) ([]string, error) {
	segs, err := s.paths.numbers(dataDir, extSegment)
	if err != nil {
		return nil, err
	}
	recs, err := s.paths.numbers(dataDir, extRecycle)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range segs {
		out = append(out, s.paths.segment(uint32(n)))
	}
	for _, n := range recs {
		out = append(out, s.paths.recycle(uint32(n)))
	}
	return out, nil
}

func TestReadMany(t *testing.T) {
	s := openTest(t, t.TempDir(), 4<<10)
	defer s.Close()
	w := fill(t, s, 300) // varios .segment; eliminados los múltiplos de 5
	if recs, err := s.ReadMany(nil); recs != nil || err != nil {
		t.Fatalf("lista vacía: %v %v", recs, err)
	}
	if _, err := s.ReadMany(make([]ID, MaxCount+1)); !errors.Is(err, ErrCount) {
		t.Fatalf("demasiados: %v", err)
	}
	ids := []ID{299, 5, 1, 1, 1 << 40, 300, 150, 7, 0, 299, 42}
	for range 200 {
		ids = append(ids, ID(rand.Intn(320)))
	}
	recs, err := s.ReadMany(ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != len(ids) {
		t.Fatalf("dio %d, pidió %d", len(recs), len(ids))
	}
	for i, id := range ids {
		r := recs[i]
		data, ok := w[id]
		if r.ID != id {
			t.Fatalf("posición %d: id %d, quería %d", i, r.ID, id)
		}
		if !ok {
			if r.Status != Deleted || r.Data != nil {
				t.Fatalf("id %d debía faltar: %+v", id, r)
			}
			continue
		}
		if r.Status != Active || !bytes.Equal(r.Data, data) {
			t.Fatalf("id %d: %q, quería %q", id, r.Data, data)
		}
	}
	recs[2].Data[0] = '!' // un repetido tiene su propia copia
	if recs[3].Data[0] == '!' {
		t.Fatal("los repetidos comparten Data")
	}
}

// TestReadManyConcurrent lee mientras se actualiza y se compacta: cada registro llega entero, en alguna versión.
func TestReadManyConcurrent(t *testing.T) {
	s := openTest(t, t.TempDir(), 8<<10)
	defer s.Close()
	fill(t, s, 400)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				id := ID(1 + (g*31+i*7)%399)
				if id%5 == 0 {
					continue
				}
				if err := s.Update(id, payload(id, 10+i)); err != nil {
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
			if err := s.Compact(false); err != nil {
				t.Error(err)
			}
		}
	}()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		ids := make([]ID, 300)
		for i := range ids {
			ids[i] = ID(rand.Intn(400))
		}
		recs, err := s.ReadMany(ids)
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range recs {
			if ids[i]%5 == 0 {
				if r.Status != Deleted {
					t.Fatalf("id %d eliminado llegó activo", ids[i])
				}
				continue
			}
			if r.Status != Active || !bytes.HasPrefix(r.Data, fmt.Appendf(nil, "id %d versión", ids[i])) {
				t.Fatalf("id %d: %q", ids[i], r.Data)
			}
		}
	}
	close(stop)
	wg.Wait()
}

// JSTORE_BENCH=1 go test -run TestManyBench -v ./jstore
func TestManyBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	data := bytes.Repeat([]byte("j"), 250)
	for _, writers := range []int{1, 16, 256} {
		for _, group := range []int{1, 100, 1000} {
			s := openTest(t, t.TempDir(), 0)
			datas := make([]any, group)
			for i := range datas {
				datas[i] = data
			}
			var wg sync.WaitGroup
			var n atomic.Int64
			start := time.Now()
			for range writers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for time.Since(start) < 2*time.Second {
						var err error
						if group == 1 {
							_, err = s.Insert(data)
						} else {
							_, err = s.InsertMany(datas)
						}
						if err != nil {
							t.Error(err)
							return
						}
						n.Add(int64(group))
					}
				}()
			}
			wg.Wait()
			secs := time.Since(start).Seconds()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			mode := "Insert"
			if group > 1 {
				mode = fmt.Sprintf("InsertMany(%d)", group)
			}
			t.Logf("%3d escritores, %-16s %9.0f registros/s", writers, mode, float64(n.Load())/secs)
		}
	}

	// ReadMany de 1.000 ids al azar frente a 1.000 Read, en caliente, sobre 500.000 registros de 250 B.
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	const total = 500_000
	datas := make([]any, 1000)
	for i := range datas {
		datas[i] = data
	}
	for range total / 1000 {
		if _, err := s.InsertMany(datas); err != nil {
			t.Fatal(err)
		}
	}
	const rounds = 50
	for _, spread := range []int{total, 5000} { // al azar en todo el store, o dentro de una ventana de 5.000 ids
		sets := make([][]ID, rounds)
		for k := range sets {
			base := rand.Intn(total - spread + 1)
			sets[k] = make([]ID, 1000)
			for i := range sets[k] {
				sets[k][i] = ID(base + rand.Intn(spread))
			}
		}
		for _, id := range slices.Concat(sets...) { // calienta la caché
			s.Read(id)
		}
		start := time.Now()
		for _, ids := range sets {
			for _, id := range ids {
				if _, err := s.Read(id); err != nil {
					t.Fatal(err)
				}
			}
		}
		reads := time.Since(start) / rounds
		start = time.Now()
		for _, ids := range sets {
			if _, err := s.ReadMany(ids); err != nil {
				t.Fatal(err)
			}
		}
		many := time.Since(start) / rounds
		t.Logf("1.000 ids al azar entre %d, en caliente: 1.000 Read %v, ReadMany %v (%.1f×)", spread, reads, many, float64(reads)/float64(many))
	}
}
