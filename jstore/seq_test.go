package jstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// account es una cuenta de TestSeqTransfers: un saldo y si tiene la ficha del escritor que la maneja.
type account struct {
	Balance int    `json:"balance"`
	Owner   int    `json:"owner"`
	Token   string `json:"token,omitempty"`
}

// TestSeqTransfers: escritores con Batch que pasan saldo y una ficha entre cuentas lejanas (la suma y las fichas se
// conservan); los lectores con ReadMany, Count y Find nunca ven el invariante roto.
func TestSeqTransfers(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	const writers, per, start = 8, 16, 1000
	for _, def := range []IndexDef{
		{Name: "token", Fields: []string{"token"}, Kind: IndexBitmap},
		{Name: "token_sorted", Fields: []string{"token"}, Kind: IndexSorted},
	} {
		if err := s.CreateIndex(def); err != nil {
			t.Fatal(err)
		}
	}
	// Cuenta k del escritor g: id k*writers + g, así un Batch toca ids lejanos (varios pwrite del .ref y del bitmap).
	datas := make([]any, writers*per)
	for i := range datas {
		a := account{Balance: start, Owner: i % writers}
		if i < writers {
			a.Token = "x"
		}
		datas[i] = a
	}
	ids, err := s.InsertMany(datas)
	if err != nil {
		t.Fatal(err)
	}
	total := writers * per * start
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var moves atomic.Int64
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(g)))
			bal := make([]int, per)
			for k := range bal {
				bal[k] = start
			}
			token := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				a, b := r.Intn(per), r.Intn(per)
				for b == a {
					b = r.Intn(per)
				}
				x := r.Intn(100)
				bal[a], bal[b] = bal[a]-x, bal[b]+x
				ops := []BatchOp{}
				touch := []int{a, b}
				if token != a && token != b {
					touch = append(touch, token)
				}
				for _, k := range touch {
					ops = append(ops, BatchOp{Kind: KindUpdate, ID: ids[k*writers+g]})
				}
				next := b
				for i := range ops {
					k := int(ops[i].ID-ids[0]) / writers
					acc := account{Balance: bal[k], Owner: g}
					if k == next {
						acc.Token = "x"
					}
					ops[i].Data = acc
				}
				if _, err := s.Batch(ops); err != nil {
					t.Error(err)
					return
				}
				token = next
				moves.Add(1)
			}
		}()
	}
	var reads atomic.Int64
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
				recs, err := s.ReadMany(ids)
				if err != nil {
					t.Error(err)
					return
				}
				sum, tokens := 0, 0
				for _, rec := range recs {
					var a account
					if err := json.Unmarshal(rec.Data, &a); err != nil {
						t.Error(err)
						return
					}
					sum += a.Balance
					if a.Token != "" {
						tokens++
					}
				}
				if sum != total || tokens != writers {
					t.Errorf("ReadMany vio un Batch a medias: suma %d (quería %d), fichas %d", sum, total, tokens)
					return
				}
				if n, err := s.Count("token", "x"); err != nil || n != writers {
					t.Errorf("Count vio un Batch a medias: %d %v", n, err)
					return
				}
				if found, err := s.Find("token_sorted", "x", MaxCount); err != nil || len(found) != writers {
					t.Errorf("Find vio un Batch a medias: %d %v", len(found), err)
					return
				}
				reads.Add(1)
			}
		}()
	}
	time.Sleep(2 * time.Second)
	close(stop)
	wg.Wait()
	n, _ := s.Count("token", "x")
	found, _ := s.Find("token_sorted", "x", MaxCount)
	t.Logf("%d Batch, %d lecturas; al final Count %d, Find %d", moves.Load(), reads.Load(), n, len(found))
}

// TestSeqInsertMany: escritores con InsertMany y lectores con ReadFrom; una página nunca trae un grupo a medias.
func TestSeqInsertMany(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var groups atomic.Int64
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				n := 2 + (g+i)%40
				datas := make([]any, n)
				tag := fmt.Sprintf("%d-%d", g, i)
				for k := range datas {
					datas[k] = fmt.Sprintf("%s:%d:%d", tag, k, n)
				}
				if _, err := s.InsertMany(datas); err != nil {
					t.Error(err)
					return
				}
				if groups.Add(1) > 3000 {
					return
				}
			}
		}()
	}
	var pages atomic.Int64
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
				rows, next, err := s.ReadFrom(0, MaxCount)
				if err != nil {
					t.Error(err)
					return
				}
				seen := map[string]int{}
				size := map[string]int{}
				for _, r := range rows {
					parts := strings.Split(string(r.Data), ":")
					n, _ := strconv.Atoi(parts[2])
					seen[parts[0]]++
					size[parts[0]] = n
				}
				for tag, c := range seen {
					if c != size[tag] && next == 0 {
						t.Errorf("ReadFrom vio el grupo %s a medias: %d de %d", tag, c, size[tag])
						return
					}
				}
				pages.Add(1)
			}
		}()
	}
	time.Sleep(2 * time.Second)
	close(stop)
	wg.Wait()
	t.Logf("%d grupos, %d páginas", groups.Load(), pages.Load())
}

// TestSeqStarvation: con 256 escritores haciendo Batch sin parar, un lector termina cada ReadMany en poco tiempo.
func TestSeqStarvation(t *testing.T) {
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	datas := make([]any, 4096)
	for i := range datas {
		datas[i] = fmt.Sprintf("r%d", i)
	}
	ids, err := s.InsertMany(datas)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := range 256 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(g)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				a := r.Intn(len(ids) - 1)
				ops := []BatchOp{{Kind: KindUpdate, ID: ids[a], Data: "a"}, {Kind: KindUpdate, ID: ids[a+1], Data: "b"}}
				if _, err := s.Batch(ops); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	var slowest time.Duration
	for range 200 {
		start := time.Now()
		if _, err := s.ReadMany(ids); err != nil {
			t.Fatal(err)
		}
		slowest = max(slowest, time.Since(start))
	}
	close(stop)
	wg.Wait()
	if slowest > 5*time.Second {
		t.Fatalf("un ReadMany tardó %v con 256 escritores", slowest)
	}
	t.Logf("ReadMany(4.096) más lento con 256 escritores: %v", slowest)
}

// JSTORE_BENCH=1 go test -run TestReadManyBench -v ./jstore
//
// ReadMany de 1.000 ids al azar entre 100.000, sin escritores y con 16 escritores haciendo Batch de 10 Update sobre
// esos mismos ids.
func TestReadManyBench(t *testing.T) {
	if os.Getenv("JSTORE_BENCH") == "" {
		t.Skip("JSTORE_BENCH=1 para medir")
	}
	s := openTest(t, t.TempDir(), 0)
	defer s.Close()
	const total = 100_000
	data := bytes.Repeat([]byte("j"), 250)
	datas := make([]any, 1000)
	for i := range datas {
		datas[i] = data
	}
	for range total / 1000 {
		if _, err := s.InsertMany(datas); err != nil {
			t.Fatal(err)
		}
	}
	sets := make([][]ID, 200)
	for k := range sets {
		sets[k] = make([]ID, 1000)
		for i := range sets[k] {
			sets[k][i] = ID(rand.Intn(total))
		}
	}
	for _, writers := range []int{0, 16} {
		stop := make(chan struct{})
		var wg sync.WaitGroup
		var writes atomic.Int64
		for g := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := rand.New(rand.NewSource(int64(g)))
				for {
					select {
					case <-stop:
						return
					default:
					}
					ops := make([]BatchOp, 10)
					seen := map[ID]bool{}
					for i := range ops {
						id := ID(r.Intn(total))
						for seen[id] {
							id = ID(r.Intn(total))
						}
						seen[id] = true
						ops[i] = BatchOp{Kind: KindUpdate, ID: id, Data: data}
					}
					if _, err := s.Batch(ops); err != nil {
						t.Error(err)
						return
					}
					writes.Add(1)
				}
			}()
		}
		time.Sleep(50 * time.Millisecond)
		start := time.Now()
		for _, ids := range sets {
			if _, err := s.ReadMany(ids); err != nil {
				t.Fatal(err)
			}
		}
		per := time.Since(start) / time.Duration(len(sets))
		secs := time.Since(start).Seconds()
		close(stop)
		wg.Wait()
		t.Logf("%2d escritores: ReadMany(1.000) %v; %0.f Batch/s mientras", writers, per, float64(writes.Load())/secs)
	}
}
