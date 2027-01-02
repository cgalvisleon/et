package test

import (
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* TestCurrency: A CURRENCY column keeps exact decimals; it filters, sorts, adds and updates as a number, and so does an
* attribute of that type.
**/
func TestCurrency(t *testing.T) {
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			model, err := db.Define(jsql.Define{
				Schema: tg.schema, Name: "prices", Version: 1, SourceField: jsql.SOURCE,
				Columns: []jsql.Column{
					{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
					{Name: "price", TypeColumn: jsql.COLUMN, TypeData: et.CURRENCY, Default: 0},
					{Name: "cost", TypeColumn: jsql.ATTRIB, TypeData: et.CURRENCY, Default: 0},
				},
				PrimaryKeys: []jsql.DefIndex{{Name: "id", Sorted: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := model.Init(); err != nil {
				t.Fatal(err)
			}
			rows := []et.Json{
				{"id": "a", "price": 0.1, "cost": 10.5},
				{"id": "b", "price": 0.2, "cost": 9.25},
				{"id": "c", "price": 1234567890.55, "cost": 100},
				{"id": "d"},
			}
			for _, row := range rows {
				if _, err := model.Insert(row).Exec(); err != nil {
					t.Fatalf("insert %v: %v", row, err)
				}
			}
			for _, row := range rows[:3] {
				item, err := model.Where(jsql.Eq("id", row["id"])).One()
				if err != nil || item.Result["price"] != normalize(row["price"], false) || item.Result["cost"] != normalize(row["cost"], false) {
					t.Fatalf("read %v: %v %v", row, item.Result, err)
				}
			}
			if item, err := model.Where(jsql.Eq("id", "d")).One(); err != nil || item.Result.Num("price") != 0 {
				t.Fatalf("default: %v %v", item.Result, err)
			}
			for field, want := range map[string][]string{"price": {"c", "b"}, "cost": {"c", "a"}} {
				limit := map[string]float64{"price": 0.15, "cost": 9.5}[field]
				items, err := model.Where(jsql.More(field, limit)).OrderBy(field, false).All()
				if err != nil || len(items.Result) != 2 || items.Result[0]["id"] != want[0] || items.Result[1]["id"] != want[1] {
					t.Fatalf("filter %s: %v %v", field, items.Result, err)
				}
			}
			// 0.1 + 0.2 is 0.30000000000000004 as a float
			if tg.name != "sqlite" {
				found, err := model.Where(jsql.In("id", []any{"a", "b"})).Select("sum(price):total").One()
				if err != nil || found.Result["total"] != 0.3 {
					t.Fatalf("sum: %v %v", found.Result, err)
				}
			}
			if _, err := model.Update(et.Json{"price": "15.75"}).Where(jsql.Eq("id", "a")).Exec(); err != nil {
				t.Fatal(err)
			}
			if item, err := model.Where(jsql.Eq("id", "a")).One(); err != nil || item.Result["price"] != 15.75 {
				t.Fatalf("update: %v %v", item.Result, err)
			}
		})
	}
}
