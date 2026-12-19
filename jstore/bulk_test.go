package jstore

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// withSortLimit fuerza un tope de memoria para ordenar (tramos en archivos temporales) durante una prueba.
func withSortLimit(t *testing.T, n int) {
	old := sortLimit
	sortLimit = n
	t.Cleanup(func() { sortLimit = old })
}

// withHook pone testBuildHook durante una prueba.
func withHook(t *testing.T, fn func(stage string)) {
	testBuildHook = fn
	t.Cleanup(func() { testBuildHook = nil })
}

// noTemps revisa que en la carpeta index solo queden las definiciones y los archivos de los índices.
func noTemps(t *testing.T, s *Store) {
	t.Helper()
	entries, err := os.ReadDir(s.paths.dir(indexDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if ext := filepath.Ext(e.Name()); ext != extIndex && ext != extBtree && ext != extBitmap {
			t.Fatalf("quedó un temporal: %s", e.Name())
		}
	}
}

// randomCodes inserta n documentos con códigos al azar únicos, con InsertMany de a 500.
func randomCodes(t *testing.T, s *Store, n int) {
	t.Helper()
	rnd := rand.New(rand.NewSource(7))
	seen := map[string]bool{}
	for i := 0; i < n; i += 500 {
		datas := []any{}
		for len(datas) < min(500, n-i) {
			code := fmt.Sprintf("%x", rnd.Uint64())
			if seen[code] {
				continue
			}
			seen[code] = true
			datas = append(datas, doc(code, rnd.Intn(4), rnd.Intn(1000), statuses[rnd.Intn(4)]))
		}
		if _, err := s.InsertMany(datas); err != nil {
			t.Fatal(err)
		}
	}
}

// TestBuildRandom: en bloque con claves al azar, en memoria y por tramos en archivos temporales.
func TestBuildRandom(t *testing.T) {
	for _, limit := range []int{64 << 20, 32 << 10} {
		t.Run(fmt.Sprintf("tope=%d", limit), func(t *testing.T) {
			withSortLimit(t, limit)
			s := openTest(t, t.TempDir(), 0)
			defer s.Close()
			randomCodes(t, s, 20_000)
			for i := ID(0); i < 20_000; i += 97 {
				if err := s.Delete(i); err != nil {
					t.Fatal(err)
				}
			}
			createIndexes(t, s)
			noTemps(t, s)
			verify(t, s)
			size, _ := s.indexes().get("code").m.fileSize()
			if pages := size / btPage; pages > 20_000*32/(btPage*9/10)+8 {
				t.Fatalf("el árbol no quedó denso: %d páginas", pages)
			}
			fillDocs(t, s, 300, 8) // sigue en línea
			verify(t, s)
		})
	}
}

// TestBuildRuns: con un tope pequeño el ordenador escribe tramos y los borra al terminar.
func TestBuildRuns(t *testing.T) {
	withSortLimit(t, 16<<10)
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	randomCodes(t, s, 5_000)
	runs := 0
	withHook(t, func(stage string) {
		if stage == "sorted" {
			m, _ := filepath.Glob(filepath.Join(s.paths.dir(indexDir), "*"+extRun))
			runs = len(m)
		}
	})
	if err := s.CreateIndex(testIndexes[0]); err != nil {
		t.Fatal(err)
	}
	if runs < 5 {
		t.Fatalf("esperaba varios tramos, hubo %d", runs)
	}
	noTemps(t, s)
	verify(t, s)
}

// TestBuildConcurrent: Insert, Update, Delete e InsertMany mientras se construyen; al final cada índice coincide con
// los datos.
func TestBuildConcurrent(t *testing.T) {
	withSortLimit(t, 64<<10)
	withHook(t, func(stage string) {
		if stage == "page" {
			time.Sleep(2 * time.Millisecond) // que el recorrido dure y las escrituras caigan en medio
		}
	})
	s := openTest(t, t.TempDir(), 256<<10)
	defer s.Close()
	fillDocs(t, s, 12_000, 32)
	var codes atomic.Int64
	codes.Store(1_000_000)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g)))
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				var err error
				switch i % 4 {
				case 0:
					_, err = s.Insert(doc(fmt.Sprintf("c%d", codes.Add(1)), rnd.Intn(4), rnd.Intn(50), statuses[rnd.Intn(4)]))
				case 1:
					err = s.Update(ID(rnd.Intn(12_000)), doc(fmt.Sprintf("c%d", codes.Add(1)), rnd.Intn(4), rnd.Intn(50), statuses[rnd.Intn(4)]))
				case 2:
					if err = s.Delete(ID(rnd.Intn(12_000))); errors.Is(err, ErrNotFound) {
						err = nil
					}
				default:
					datas := []any{}
					for range 1 + rnd.Intn(20) {
						datas = append(datas, doc(fmt.Sprintf("c%d", codes.Add(1)), rnd.Intn(4), rnd.Intn(50), statuses[rnd.Intn(4)]))
					}
					_, err = s.InsertMany(datas)
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	createIndexes(t, s)
	close(stop)
	wg.Wait()
	noTemps(t, s)
	verify(t, s)
}

// TestBuildUnique: un repetido de antes falla; uno pasajero (un id deja el valor y otro lo toma durante el recorrido)
// no; uno que llega durante la construcción y queda hace fallar CreateIndex sin dejar el índice.
func TestBuildUnique(t *testing.T) {
	code := IndexDef{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true}
	setup := func(t *testing.T) *Store {
		s := openTest(t, t.TempDir(), 0)
		t.Cleanup(func() { s.Close() })
		datas := []any{}
		for i := range 10_000 {
			datas = append(datas, doc(fmt.Sprintf("c%05d", i), i%4, i, statuses[i%4]))
		}
		if _, err := s.InsertMany(datas); err != nil {
			t.Fatal(err)
		}
		return s
	}
	onFirstPage := func(t *testing.T, fn func()) {
		var once sync.Once
		withHook(t, func(stage string) {
			if stage == "page" {
				once.Do(fn)
			}
		})
	}
	t.Run("previo", func(t *testing.T) {
		s := setup(t)
		if err := s.Update(9_999, doc("c00003", 0, 0, "active")); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateIndex(code); !errors.Is(err, ErrDuplicate) {
			t.Fatalf("CreateIndex con repetidos: %v", err)
		}
		if len(s.Indexes()) != 0 {
			t.Fatalf("quedó el índice: %+v", s.Indexes())
		}
		noTemps(t, s)
	})
	t.Run("pasajero", func(t *testing.T) {
		s := setup(t)
		onFirstPage(t, func() { // el id 0 ya se leyó con c00000; el 9.000 todavía no
			if err := s.Update(0, doc("x", 0, 0, "active")); err != nil {
				t.Error(err)
			}
			if err := s.Update(9_000, doc("c00000", 0, 0, "active")); err != nil {
				t.Error(err)
			}
		})
		if err := s.CreateIndex(code); err != nil {
			t.Fatal(err)
		}
		verify(t, s)
		if _, err := s.Insert(doc("c00000", 0, 0, "active")); !errors.Is(err, ErrDuplicate) {
			t.Fatalf("ya listo, el único rechaza: %v", err)
		}
	})
	t.Run("durante", func(t *testing.T) {
		s := setup(t)
		onFirstPage(t, func() {
			if _, err := s.Insert(doc("c00005", 0, 0, "active")); err != nil {
				t.Error(err)
			}
		})
		if err := s.CreateIndex(code); !errors.Is(err, ErrDuplicate) {
			t.Fatalf("CreateIndex con un repetido que llegó durante: %v", err)
		}
		if len(s.Indexes()) != 0 {
			t.Fatalf("quedó el índice: %+v", s.Indexes())
		}
		noTemps(t, s)
		if _, err := s.Insert(doc("c00005", 0, 0, "active")); err != nil {
			t.Fatalf("sin índice no hay único: %v", err)
		}
	})
}

// TestBuildDrop: DropIndex durante la construcción; CreateIndex responde ErrIndexNotFound y no deja temporales.
func TestBuildDrop(t *testing.T) {
	withSortLimit(t, 16<<10)
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	randomCodes(t, s, 3_000)
	for _, stage := range []string{"page", "sorted", "late"} {
		var once sync.Once
		withHook(t, func(st string) {
			if st == stage {
				once.Do(func() {
					if err := s.DropIndex("code"); err != nil {
						t.Error(err)
					}
				})
			}
		})
		if err := s.CreateIndex(testIndexes[0]); !errors.Is(err, ErrIndexNotFound) {
			t.Fatalf("%s: CreateIndex tras DropIndex: %v", stage, err)
		}
		noTemps(t, s)
		if len(s.Indexes()) != 0 {
			t.Fatalf("%s: quedó el índice", stage)
		}
	}
	testBuildHook = nil
	createIndexes(t, s)
	verify(t, s)
}

// TestBuildCrash: una copia del store tomada a mitad de la construcción (como una caída) abre sin el índice, sin
// temporales y con los datos; el índice se puede crear de nuevo.
func TestBuildCrash(t *testing.T) {
	withSortLimit(t, 16<<10)
	for _, stage := range []string{"page", "sorted", "late"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			randomCodes(t, s, 3_000)
			snap := t.TempDir()
			var once sync.Once
			withHook(t, func(st string) {
				if st == stage {
					once.Do(func() { copyDir(t, dir, snap) })
				}
			})
			if err := s.CreateIndex(testIndexes[0]); err != nil {
				t.Fatal(err)
			}
			s.Close()
			testBuildHook = nil
			temps, _ := filepath.Glob(filepath.Join(snap, "m", indexDir, "*"))
			if len(temps) == 0 {
				t.Fatalf("la copia debía tener temporales: %v", temps)
			}
			c := openTest(t, snap, 0)
			defer c.Close()
			if len(c.Indexes()) != 0 {
				t.Fatalf("quedó el índice: %+v", c.Indexes())
			}
			noTemps(t, c)
			if entries, _ := os.ReadDir(c.paths.dir(indexDir)); len(entries) != 0 {
				t.Fatalf("quedaron archivos: %v", entries)
			}
			createIndexes(t, c)
			verify(t, c)
		})
	}
}

// copyDir copia un árbol de carpetas.
func copyDir(t *testing.T, from, to string) {
	err := filepath.Walk(from, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(to, strings.TrimPrefix(path, from))
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// benchDoc arma un documento de unos 250 B con un código al azar (único), inquilino, fecha y estado.
func benchDoc(i int64, pad string) map[string]any {
	return map[string]any{"code": fmt.Sprintf("%016x", uint64(i)*0x9E3779B97F4A7C15), "tenant_id": fmt.Sprintf("t%02d", i%20),
		"created_at": time.Unix(1_700_000_000+i, 0).UTC().Format(time.RFC3339Nano), "status": statuses[i%4], "pad": pad}
}

// loadBench carga n documentos con InsertMany de a 1.000, con 16 escritores.
func loadBench(t *testing.T, s *Store, n int, seq *atomic.Int64) {
	pad := string(bytes.Repeat([]byte("j"), 150))
	each(t, (n+999)/1000, 16, func(k int) error {
		datas := make([]any, min(1000, n-1000*k))
		for i := range datas {
			datas[i] = benchDoc(seq.Add(1), pad)
		}
		_, err := s.InsertMany(datas)
		return err
	})
}

// writersDuring corre 256 escritores mientras fn trabaja y da sus Insert/s.
func writersDuring(t *testing.T, s *Store, seq *atomic.Int64, fn func()) float64 {
	pad := string(bytes.Repeat([]byte("j"), 150))
	var stop atomic.Bool
	var n atomic.Int64
	var wg sync.WaitGroup
	for range 256 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				if _, err := s.Insert(benchDoc(seq.Add(1), pad)); err != nil {
					t.Error(err)
					return
				}
				n.Add(1)
			}
		}()
	}
	start := time.Now()
	fn()
	secs := time.Since(start).Seconds()
	stop.Store(true)
	wg.Wait()
	return float64(n.Load()) / secs
}

// JSTORE_BENCH=1 [JSTORE_BENCH_N=706188] go test -run TestCreateIndexBench -v ./jstore
func TestCreateIndexBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	n := 706_188
	if v, err := strconv.Atoi(os.Getenv("JSTORE_BENCH_N")); err == nil {
		n = v
	}
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	var seq atomic.Int64
	t0 := time.Now()
	loadBench(t, s, n, &seq)
	t.Logf("carga de %d registros con InsertMany: %v", n, time.Since(t0).Round(time.Millisecond))
	defs := []IndexDef{
		{Name: "code", Fields: []string{"code"}, Kind: IndexSorted, Unique: true},
		{Name: "tenant_created", Fields: []string{"tenant_id", "created_at"}, Kind: IndexSorted},
		{Name: "status", Fields: []string{"status"}, Kind: IndexBitmap},
	}
	for _, def := range defs {
		t1 := time.Now()
		if err := s.CreateIndex(def); err != nil {
			t.Fatal(err)
		}
		took := time.Since(t1)
		size, _ := s.indexes().get(def.Name).m.fileSize()
		t.Logf("CreateIndex %-15s %8v  %6.1f MB", def.Name, took.Round(time.Millisecond), float64(size)/(1<<20))
		if err := s.DropIndex(def.Name); err != nil {
			t.Fatal(err)
		}
	}
	idle := writersDuring(t, s, &seq, func() { time.Sleep(2 * time.Second) })
	t.Logf("256 escritores sin índices: %.0f Insert/s", idle)
	for _, def := range defs[:2] {
		var took time.Duration
		rate := writersDuring(t, s, &seq, func() {
			t1 := time.Now()
			if err := s.CreateIndex(def); err != nil {
				t.Error(err)
			}
			took = time.Since(t1)
		})
		size, _ := s.indexes().get(def.Name).m.fileSize()
		t.Logf("CreateIndex %-15s con 256 escritores: %v, %.1f MB; escritores %.0f Insert/s", def.Name, took.Round(time.Millisecond), float64(size)/(1<<20), rate)
		verify(t, s)
		if err := s.DropIndex(def.Name); err != nil {
			t.Fatal(err)
		}
	}
}

// TestBuildClose: Close a mitad de la construcción; CreateIndex responde ErrClosed y al reabrir no queda nada.
func TestBuildClose(t *testing.T) {
	withSortLimit(t, 16<<10)
	for _, stage := range []string{"page", "sorted", "late"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			s := openTest(t, dir, 0)
			randomCodes(t, s, 3_000)
			var once sync.Once
			withHook(t, func(st string) {
				if st == stage {
					once.Do(func() { s.Close() })
				}
			})
			if err := s.CreateIndex(testIndexes[0]); !errors.Is(err, ErrClosed) {
				t.Fatalf("CreateIndex tras Close: %v", err)
			}
			testBuildHook = nil
			c := openTest(t, dir, 0)
			defer c.Close()
			if len(c.Indexes()) != 0 {
				t.Fatalf("quedó el índice: %+v", c.Indexes())
			}
			if entries, _ := os.ReadDir(c.paths.dir(indexDir)); len(entries) != 0 {
				t.Fatalf("quedaron archivos: %v", entries)
			}
			createIndexes(t, c)
			verify(t, c)
		})
	}
}
