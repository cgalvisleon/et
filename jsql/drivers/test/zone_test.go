package test

import (
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jsql/drivers/mssql"
	"github.com/cgalvisleon/et/jsql/drivers/mysql"
	"github.com/cgalvisleon/et/jsql/drivers/oracle"
	"github.com/cgalvisleon/et/timezone"
)

/**
* TestZone: A DATETIME column keeps its dates in the zone of et: one that comes in another zone, as a time or as text, is
* the same instant when it is read, compared and written again.
**/
func TestZone(t *testing.T) {
	instant := time.Date(2026, 3, 1, 2, 30, 0, 0, time.UTC) // the day before in Bogotá
	local := instant.In(timezone.Location())
	wall := local.Format("2006-01-02 15:04:05")
	for _, tg := range targets() {
		for _, source := range []string{"", jsql.SOURCE} {
			t.Run(tg.name+source, func(t *testing.T) {
				db := connect(t, tg)
				name := "zones" + source
				model, err := db.Define(jsql.Define{
					Schema: tg.schema, Name: name, Version: 1, SourceField: source,
					Columns: []jsql.Column{
						{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
						{Name: "note", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
						{Name: "at", TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
					},
					PrimaryKeys: []jsql.DefIndex{{Name: "id", Sorted: true}},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := model.Init(); err != nil {
					t.Fatal(err)
				}
				text := instant.Format(time.RFC3339)
				rows := []et.Json{
					{"id": "utc", "at": instant, "note": text},
					{"id": "local", "at": local, "note": ""},
					{"id": "text-utc", "at": text, "note": ""},
					{"id": "text-local", "at": local.Format(time.RFC3339), "note": ""},
					{"id": "text-wall", "at": wall, "note": ""},
				}
				for _, row := range rows {
					if _, err := model.Insert(row).Exec(); err != nil {
						t.Fatalf("insert %v: %v", row, err)
					}
				}
				check := func(when string) {
					items, err := model.Select("id", "at", "note").OrderBy("id", true).All()
					if err != nil || len(items.Result) != len(rows) {
						t.Fatalf("%s: %v %v", when, items.Result, err)
					}
					for _, row := range items.Result {
						switch at := row["at"].(type) {
						case time.Time:
							if !at.Equal(instant) || at.Format("2006-01-02 15:04:05") != wall {
								t.Errorf("%s %v: %v, want %v", when, row["id"], at, local)
							}
						case string:
							if !strings.HasPrefix(strings.Replace(at, "T", " ", 1), wall) {
								t.Errorf("%s %v: %v, want %v", when, row["id"], at, wall)
							}
						default:
							t.Errorf("%s %v: %T", when, row["id"], row["at"])
						}
						// A TEXT column keeps the text as it came
						if row["id"] == "utc" && row["note"] != text {
							t.Errorf("%s text: %v", when, row["note"])
						}
					}
				}
				check("read")

				before, after := instant.Add(-time.Hour).Format(time.RFC3339), instant.Add(time.Hour).Format(time.RFC3339)
				for when, query := range map[string]*jsql.Query{
					"equal":   model.Where(jsql.Eq("at", text)),
					"time":    model.Where(jsql.Eq("at", instant)),
					"from":    model.Where(jsql.MoreEq("at", text)),
					"range":   model.Where(jsql.More("at", before)).And(jsql.Less("at", after)),
					"in":      model.Where(jsql.In("at", []any{text, before})),
					"between": model.Where(jsql.Between("at", before, after)),
				} {
					if count, err := query.Count(); err != nil || count != len(rows) {
						t.Errorf("where %s: %d %v", when, count, err)
					}
				}
				if count, err := model.Where(jsql.More("at", after)).Count(); err != nil || count != 0 {
					t.Errorf("where after: %d %v", count, err)
				}

				// An update writes the whole row again: the date does not move
				if _, err := model.Update(et.Json{"note": text}).Where(jsql.Eq("id", "utc")).Exec(); err != nil {
					t.Fatal(err)
				}
				if _, err := model.Update(et.Json{"at": text}).Where(jsql.Eq("at", text)).Exec(); err != nil {
					t.Fatal(err)
				}
				check("update")
			})
		}
	}
}

/**
* TestZoneQuoted: The drivers without a database here also write a date in the zone of et, and one without zone as it came.
**/
func TestZoneQuoted(t *testing.T) {
	instant := time.Date(2026, 3, 1, 2, 30, 0, 0, time.UTC)
	want := instant.In(timezone.Location()).Format("15:04:05")
	for name, quoted := range map[string]func(et.Value) string{"mysql": mysql.Quoted, "mssql": mssql.Quoted, "oracle": oracle.Quoted} {
		for _, value := range []any{instant, instant.Format(time.RFC3339), "2026-02-28 " + want} {
			got := quoted(et.Value{Type: et.DATETIME, Value: value})
			if !strings.Contains(got, "2026-02-28") || !strings.Contains(got, want) {
				t.Errorf("%s %v: %s", name, value, got)
			}
		}
	}
}
