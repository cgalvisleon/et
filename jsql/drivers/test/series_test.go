package test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* localTargets: The sqlite and postgres targets (the series and read-policy cases run on these two).
* @return []target
**/
func localTargets() []target {
	result := []target{}
	for _, tg := range targets() {
		if tg.name == "sqlite" || tg.name == "postgres" {
			result = append(result, tg)
		}
	}
	return result
}

/**
* defineCoded: Defines and initializes schema.name with id, code and name.
* @param t *testing.T, db *jsql.DB, schema, name string
* @return *jsql.Model
**/
func defineCoded(t *testing.T, db *jsql.DB, schema, name string) *jsql.Model {
	t.Helper()
	model, err := db.Define(jsql.Define{
		Schema: schema, Name: name,
		Columns: []jsql.Column{
			{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: jsql.CODE, TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: "name", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
		},
		PrimaryKeys: []jsql.DefIndex{{Name: "id"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Init(); err != nil {
		t.Fatal(err)
	}
	return model
}

/**
* TestSeriesCodes: DefineCode raises the series to the highest code that already exists and fills the empty code of each
* insert; NewSerie, GenSerie and GenSerieTx work over the series of the process (UseSeries).
* @param t *testing.T
**/
func TestSeriesCodes(t *testing.T) {
	for _, tg := range localTargets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			tickets := defineCoded(t, db, tg.schema, "tickets")
			for i, code := range []string{"TCK-00000005", "TCK-00000002", "OTHER-00000099"} {
				if _, err := tickets.Insert(et.Json{"id": fmt.Sprintf("t%d", i), jsql.CODE: code}).One(); err != nil {
					t.Fatal(err)
				}
			}

			series, err := jsql.DefineSeries(db, tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			if err := series.DefineCode("ticket", "TCK-%08d", tickets); err != nil {
				t.Fatal(err)
			}
			current, err := series.GetSeries("ticket")
			if err != nil || current.Result.Int("value") != 5 {
				t.Fatalf("synced value %v %v", current.Result, err)
			}

			inserted, err := tickets.Insert(et.Json{"id": "t9", "name": "nuevo"}).One()
			if err != nil {
				t.Fatal(err)
			}
			if inserted.Result.Str(jsql.CODE) != "TCK-00000006" {
				t.Fatalf("code %v", inserted.Result)
			}
			kept, err := tickets.Insert(et.Json{"id": "t10", jsql.CODE: "MANUAL-1"}).One()
			if err != nil || kept.Result.Str(jsql.CODE) != "MANUAL-1" {
				t.Fatalf("given code %v %v", kept.Result, err)
			}

			// A sync never lowers a series that is ahead of the table
			if err := series.SyncSeries("ticket", "TCK-%08d", tickets); err != nil {
				t.Fatal(err)
			}
			if current, _ := series.GetSeries("ticket"); current.Result.Int("value") != 6 {
				t.Fatalf("value after sync %v", current.Result)
			}

			jsql.UseSeries(nil)
			if _, err := jsql.GenSerie("ticket"); err == nil {
				t.Fatal("GenSerie without UseSeries")
			}
			jsql.UseSeries(series)
			t.Cleanup(func() { jsql.UseSeries(nil) })
			if code, err := jsql.GenSerie(" ticket "); err != nil || code != "TCK-00000007" {
				t.Fatalf("GenSerie %q %v", code, err)
			}
			if _, err := jsql.GenSerie("  "); err == nil {
				t.Fatal("empty tag accepted")
			}
			if err := jsql.NewSerie("note", "N-%04d"); err != nil {
				t.Fatal(err)
			}
			if code, err := jsql.GenSerieTx(nil, "note"); err != nil || code != "N-0001" {
				t.Fatalf("GenSerieTx %q %v", code, err)
			}

			// Without a table, DefineCode only creates the series
			if err := series.DefineCode("flow", "FLW-%08d", nil); err != nil {
				t.Fatal(err)
			}
			if code, _ := jsql.GenSerie("flow"); code != "FLW-00000001" {
				t.Fatalf("flow %q", code)
			}

			// A transaction that rolls back takes its code with it
			tx := jsql.NewTx()
			if _, err := tickets.Insert(et.Json{"id": "t11"}).OneTx(tx); err != nil {
				t.Fatal(err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if code, _ := jsql.GenSerie("ticket"); code != "TCK-00000008" {
				t.Fatalf("after rollback %q", code)
			}
		})
	}
}

/**
* TestSeriesConcurrent: Concurrent GenSerie calls give different codes (postgres).
* @param t *testing.T
**/
func TestSeriesConcurrent(t *testing.T) {
	for _, tg := range localTargets() {
		if tg.name != "postgres" {
			continue
		}
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			series, err := jsql.DefineSeries(db, tg.schema)
			if err != nil {
				t.Fatal(err)
			}
			if err := series.NewSeries("burst", "B-%04d"); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			seen := map[string]bool{}
			errs := []string{}
			var wg sync.WaitGroup
			for range 20 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					code, err := series.GenSerie("burst")
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						errs = append(errs, err.Error())
						return
					}
					if seen[code] {
						errs = append(errs, "repeated "+code)
					}
					seen[code] = true
				}()
			}
			wg.Wait()
			if len(errs) > 0 {
				t.Fatal(errors.New(strings.Join(errs, "; ")))
			}
		})
	}
}

/**
* TestOnCommit: What a trigger leaves with OnCommit runs once, after the commit and with the row already visible; a rollback discards it.
* @param t *testing.T
**/
func TestOnCommit(t *testing.T) {
	for _, tg := range localTargets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			model := defineCoded(t, db, tg.schema, "on_commit")
			calls := 0
			model.AfterInsert(func(tx *jsql.Tx, old, new et.Json) error {
				tx.OnCommit(func() {
					calls++
					if saved, err := model.Where(jsql.Eq("id", new.Str("id"))).Exists(); err != nil || !saved {
						t.Errorf("not visible: %v, %v", saved, err)
					}
				})
				return nil
			})

			for i, commit := range []bool{false, true} {
				tx := jsql.NewTx()
				if _, err := model.Insert(et.Json{"id": fmt.Sprintf("c%d", i)}).ExecTx(tx); err != nil {
					t.Fatal(err)
				}
				if calls != 0 {
					t.Fatal("it ran before the commit")
				}
				end := tx.Rollback
				if commit {
					end = tx.Commit
				}
				if err := end(); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 1 {
				t.Errorf("%d calls, want 1", calls)
			}

			// Without a transaction of the caller, the one of the command
			if _, err := model.Insert(et.Json{"id": "c2"}).Exec(); err != nil || calls != 2 {
				t.Errorf("%d calls, %v", calls, err)
			}
		})
	}
}
