package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func openTest(t *testing.T, dir string, segSize int64) *Store {
	t.Helper()
	s, err := Open(Options{Dir: dir, Model: "m", Version: 1, SegmentSize: segSize})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func payload(id ID, v int) []byte {
	return []byte(fmt.Sprintf("id %d versión %d %s", id, v, bytes.Repeat([]byte("x"), int(id%50))))
}

// want es lo que el store debe tener: id → datos; ausente = eliminado o hueco.
type want map[ID][]byte

func (w want) check(t *testing.T, s *Store, next ID) {
	t.Helper()
	for id := ID(0); id < next; id++ {
		data, ok := w[id]
		r, err := s.Read(id)
		exists, eerr := s.Exists(id)
		if eerr != nil {
			t.Fatal(eerr)
		}
		if !ok {
			if !errors.Is(err, ErrNotFound) || exists {
				t.Fatalf("id %d: debía no estar, Read %v, Exists %v", id, err, exists)
			}
			continue
		}
		if err != nil || !bytes.Equal(r.Data, data) || !exists || r.ID != id {
			t.Fatalf("id %d: Read %q %v, Exists %v; quería %q", id, r.Data, err, exists, data)
		}
	}
	rows, from := []Record{}, ID(0)
	for {
		page, next, err := s.ReadFrom(from, 37)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, page...)
		if next == 0 {
			break
		}
		from = next
	}
	if len(rows) != len(w) {
		t.Fatalf("ReadFrom dio %d, quería %d", len(rows), len(w))
	}
	if s.Len() != uint64(len(w)) || s.Empty() != (len(w) == 0) {
		t.Fatalf("Len %d Empty %v, quería %d", s.Len(), s.Empty(), len(w))
	}
	for i, r := range rows {
		if i > 0 && r.ID <= rows[i-1].ID || !bytes.Equal(r.Data, w[r.ID]) {
			t.Fatalf("ReadFrom: fila %d id %d fuera de orden o con otros datos", i, r.ID)
		}
	}
}

// fill inserta n, actualiza un id de cada 3 y elimina uno de cada 5.
func fill(t *testing.T, s *Store, n int) want {
	t.Helper()
	w := want{}
	for i := range n {
		id, err := s.Insert(payload(ID(i), 0))
		if err != nil || id != ID(i) {
			t.Fatalf("Insert %d: %d %v", i, id, err)
		}
		w[id] = payload(id, 0)
	}
	for id := ID(0); id < ID(n); id += 3 {
		if err := s.Update(id, payload(id, 1)); err != nil {
			t.Fatal(err)
		}
		w[id] = payload(id, 1)
	}
	for id := ID(0); id < ID(n); id += 5 {
		if err := s.Delete(id); err != nil {
			t.Fatal(err)
		}
		delete(w, id)
	}
	return w
}

func TestCommands(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	w := fill(t, s, 200)
	w.check(t, s, 200)
	if err := s.Delete(0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete de un eliminado: %v", err)
	}
	if err := s.Update(500, []byte("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update de un id no entregado: %v", err)
	}
	if err := s.Update(0, "vuelve"); err != nil { // Update es ciego: revive un eliminado
		t.Fatal(err)
	}
	w[0] = []byte("vuelve")
	id, err := s.Insert(map[string]any{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	w[id] = []byte(`{"a":1}`)
	w.check(t, s, id+1)
	if _, _, err := s.ReadFrom(0, 0); !errors.Is(err, ErrCount) {
		t.Fatalf("ReadFrom con limit 0: %v", err)
	}
}

func TestReopen(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 0)
	w := fill(t, s, 100)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Close dos veces: %v", err)
	}
	if _, err := s.Insert("x"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Insert cerrado: %v", err)
	}
	s = openTest(t, dir, 0)
	defer s.Close()
	if _, err := Open(Options{Dir: dir, Model: "m"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("Open dos veces: %v", err)
	}
	if err := Doctor(Options{Dir: dir, Model: "m"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("Doctor abierto: %v", err)
	}
	w.check(t, s, 100)
	id, err := s.Insert("siguiente")
	if err != nil || id != 100 {
		t.Fatalf("tras cerrar bien el id sigue sin hueco: %d %v", id, err)
	}
}

// TestLeaderHandoff comprueba que, con escritores que no paran, ningún Insert queda escribiendo lotes ajenos:
// el líder escribe un lote y pasa el turno, así cada llamada responde pronto.
func TestLeaderHandoff(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	const writers = 256
	stop := time.Now().Add(1500 * time.Millisecond)
	var mu sync.Mutex
	var worst time.Duration
	var wg sync.WaitGroup
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stop); i++ {
				start := time.Now()
				if _, err := s.Insert(payload(ID(g), i)); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				worst = max(worst, time.Since(start))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if worst > time.Second {
		t.Fatalf("un Insert tardó %v: el líder no pasó el turno", worst)
	}
}

func TestConcurrent(t *testing.T) {
	s := openTest(t, t.TempDir(), 64<<10)
	defer s.Close()
	const writers, each = 32, 150
	var mu sync.Mutex
	w := want{}
	var wg sync.WaitGroup
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				id, err := s.Insert(payload(ID(g), i))
				if err != nil {
					t.Error(err)
					return
				}
				data := payload(ID(g), i)
				if i%4 == 0 {
					data = payload(id, 9)
					if err := s.Update(id, data); err != nil {
						t.Error(err)
						return
					}
				}
				if _, err := s.Read(id); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				w[id] = data
				mu.Unlock()
			}
		}()
	}
	wg.Add(1)
	go func() { // un lector recorre mientras se escribe
		defer wg.Done()
		for range 20 {
			if _, _, err := s.ReadFrom(0, 500); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()
	w.check(t, s, writers*each)
}

// crash simula un corte de luz: suelta el store sin asegurar nada, deja un .wal roto de un lote en vuelo y, como
// peor caso, pierde todo lo que no tuvo fsync (los datos y el .ref escritos desde que se abrió).
func crash(t *testing.T, s *Store, lose bool) {
	t.Helper()
	s.closed.Store(true)
	batch := s.st.Batch
	s.release()
	torn := walHead{Batch: batch + 1, FirstOp: 1, Count: 2}.encode()
	torn = append(torn, []byte("JREC a medias")...)
	if err := os.WriteFile(s.paths.wal(batch+1), torn, 0o644); err != nil {
		t.Fatal(err)
	}
	if !lose {
		return
	}
	files, _ := filepath.Glob(filepath.Join(s.paths.dir(dataDir), "*"))
	for _, f := range append(files, s.paths.ref()) {
		if err := os.Truncate(f, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCrash(t *testing.T) {
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprintf("pierde=%v", lose), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			w := fill(t, s, 10) // 10 + 4 + 2 lotes: menos de syncEvery, nada asegurado aún
			crash(t, s, lose)
			s = openTest(t, dir, 0)
			defer s.Close()
			if s.replayed != 16 {
				t.Fatalf("rehízo %d registros, quería 16", s.replayed)
			}
			w.check(t, s, 10)
			if id, err := s.Insert("después"); err != nil || id < 10 {
				t.Fatalf("Insert tras la caída: %d %v", id, err)
			}
		})
	}
}

func TestCompact(t *testing.T) {
	for _, prune := range []bool{false, true} {
		t.Run(fmt.Sprintf("prune=%v", prune), func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 4<<10)
			defer s.Close()
			w := fill(t, s, 300)
			before := dataSize(t, s, extSegment)
			if err := s.Compact(prune); err != nil {
				t.Fatal(err)
			}
			w.check(t, s, 300)
			if after := dataSize(t, s, extSegment); after >= before {
				t.Fatalf("los .segment no bajaron: %d → %d", before, after)
			}
			ref, err := s.refs.one(5) // eliminado
			if err != nil {
				t.Fatal(err)
			}
			if prune != (ref.File == FileNone) || !prune && ref.File != FileRecycle {
				t.Fatalf("Ref de un eliminado tras Compact(%v): %+v", prune, ref)
			}
			if err := s.Update(1, "tras compactar"); err != nil {
				t.Fatal(err)
			}
			w[1] = []byte("tras compactar")
			w.check(t, s, 300)
		})
	}
}

func dataSize(t *testing.T, s *Store, ext string) int64 {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(s.paths.dir(dataDir), "*"+ext))
	var n int64
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		n += info.Size()
	}
	return n
}

func TestDoctor(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, 4<<10)
	w := fill(t, s, 120)
	crash(t, s, false) // quedan .wal sin aplicar
	p := paths{dir, "m"}
	os.Remove(p.ref())
	os.Remove(p.state())
	if _, err := Open(Options{Dir: dir, Model: "m"}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Open sin .state: %v", err)
	}
	seg := p.segment(1) // una cola rota
	f, _ := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte("JREC basura de un registro a medias"))
	f.Close()
	if err := Doctor(Options{Dir: dir, Model: "m", SegmentSize: 4 << 10}); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, dir, 4<<10)
	defer s.Close()
	w.check(t, s, 120)
	if id, err := s.Insert("nuevo"); err != nil || id != 120 {
		t.Fatalf("Insert tras Doctor: %d %v", id, err)
	}
}

func TestCompactOnline(t *testing.T) {
	s := openTest(t, t.TempDir(), 8<<10)
	defer s.Close()
	w := fill(t, s, 400)
	var mu sync.Mutex
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := range 8 {
		wg.Add(1)
		go func() { // escriben y leen mientras se compacta
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				id := ID(1 + (g*53+i*7)%399)
				if id%5 == 0 {
					continue
				}
				data := payload(id, 100+i)
				mu.Lock()
				err := s.Update(id, data)
				if err == nil {
					w[id] = data
				}
				mu.Unlock()
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := s.Read(id); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	for _, prune := range []bool{false, true, false} {
		if err := s.Compact(prune); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	w.check(t, s, 400)
}

// JSTORE_BENCH=1 go test -run TestInsertBench -v ./jstore
func TestInsertBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	for _, writers := range []int{1, 16, 64, 256} {
		s := openTest(t, t.TempDir(), 0)
		data := bytes.Repeat([]byte("j"), 256)
		var wg sync.WaitGroup
		start := time.Now()
		var n atomic.Int64
		for range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Since(start) < 2*time.Second {
					if _, err := s.Insert(data); err != nil {
						t.Error(err)
						return
					}
					n.Add(1)
				}
			}()
		}
		wg.Wait()
		secs := time.Since(start).Seconds()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%3d escritores: %8.0f Insert/s", writers, float64(n.Load())/secs)
	}
}
