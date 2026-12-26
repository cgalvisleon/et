package jstore

import (
	"fmt"
	"sync"
	"testing"
)

// TestReproLongDeferredRaw: un store que solo recibe claves de un IndexRaw (sin registros) las conserva tras varias caídas
// seguidas: lo que rehace un .wal se asegura antes de borrarlo.
func TestReproLongDeferredRaw(t *testing.T) {
	dir := t.TempDir()
	open := func() (*Engine, *Store, *Store) {
		e, err := OpenEngine(EngineOptions{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		d, err := e.Open("d")
		if err != nil {
			t.Fatal(err)
		}
		x, err := e.Open("x")
		if err != nil {
			t.Fatal(err)
		}
		for _, ix := range []struct {
			s    *Store
			name string
		}{{d, "pk"}, {x, "grp"}} {
			if !hasIndex(ix.s, ix.name) {
				if err := ix.s.CreateIndex(IndexDef{Name: ix.name, Kind: IndexRaw}); err != nil {
					t.Fatal(err)
				}
			}
		}
		return e, d, x
	}
	n := 0
	for cycle := range 4 {
		e, d, x := open()
		// check: every doc has its grp key
		docs := map[ID]bool{}
		for from := ID(0); ; {
			recs, next, err := d.ReadFrom(from, 1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range recs {
				if r.Status != Deleted {
					docs[r.ID] = true
				}
			}
			if next == 0 {
				break
			}
			from = next
		}
		cnt, err := x.RawCount("grp")
		if err != nil {
			t.Fatal(err)
		}
		if cnt != len(docs) {
			t.Fatalf("ciclo %d: %d docs, %d claves grp", cycle, len(docs), cnt)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		for w := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 150 {
					mu.Lock()
					n++
					k := n
					mu.Unlock()
					_, err := e.BatchDeferred([]EngineOp{
						{Store: d, Kind: KindInsert, Data: fmt.Sprintf("doc-%d-%d", w, i)},
						{Store: d, Kind: KindIndexPut, Index: "pk", Key: []byte(fmt.Sprint("k", k)), Of: 1},
						{Store: x, Kind: KindIndexPut, Index: "grp", Key: []byte(fmt.Sprintf("g%d-%08d", k%10, k)), Of: 1},
					})
					if err != nil {
						t.Error(err)
						return
					}
					if err := e.WaitDurable(); err != nil {
						t.Error(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		crashEngine(e)
	}
}
