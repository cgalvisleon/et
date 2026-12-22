package test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* TestTag: a TAG column defined by JSON takes its value from a REST service only when the select names it (All, One,
* a JSQL query and an untrusted one with Auth), brings the fields it uses and removes them, takes its default when
* the service fails, is not stored on insert and cannot be filtered or ordered by. Only on sqlite: the tag is computed
* in Go after the rows, the same for every driver.
**/
func TestTag(t *testing.T) {
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		doc := strings.TrimPrefix(r.URL.Path, "/estado/")
		if doc == "fail" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(et.Json{"result": et.Json{"estado": "activo-" + doc, "auth": r.Header.Get("Authorization")}})
	}))
	defer server.Close()

	for _, tg := range targets() {
		if tg.name != "sqlite" {
			continue
		}
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			var def jsql.Define
			definition := `{"schema": "` + tg.schema + `", "name": "tag_clients", "version": 1, "source_field": "_source",
				"columns": [
					{"name": "id", "type_column": "column", "type_data": "key"},
					{"name": "document", "type_column": "column", "type_data": "text"},
					{"name": "_source", "type_column": "column", "type_data": "json"},
					{"name": "estado", "type_column": "tag", "type_data": "any", "tag": {
						"method": "GET", "url": "` + server.URL + `/estado/{{document}}",
						"headers": {"Authorization": "{{auth.Authorization}}"},
						"result": "result.estado", "default": "sin dato"}},
					{"name": "quien", "type_column": "tag", "type_data": "any", "tag": {
						"url": "` + server.URL + `/estado/{{document}}",
						"headers": {"Authorization": "{{auth.Authorization}}"},
						"result": "result.auth"}}
				],
				"primary_keys": [{"name": "id"}]}`
			if err := json.Unmarshal([]byte(definition), &def); err != nil {
				t.Fatal(err)
			}
			clients, err := db.Define(def)
			if err != nil {
				t.Fatal("define:", err)
			}
			if err := clients.Init(); err != nil {
				t.Fatal("init:", err)
			}
			for _, row := range []et.Json{
				{"id": "c1", "document": "11", "estado": "no se guarda"},
				{"id": "c2", "document": "fail"},
			} {
				if _, err := clients.Insert(row).Exec(); err != nil {
					t.Fatal("insert:", err)
				}
			}

			want := map[string]string{"c1": "activo-11", "c2": "sin dato"}
			check := func(label string, items []et.Json) {
				t.Helper()
				if len(items) != 2 {
					t.Fatalf("%s: %d rows", label, len(items))
				}
				for _, item := range items {
					if got := item.Str("estado"); got != want[item.Str("id")] {
						t.Errorf("%s %s: %q, want %q", label, item.Str("id"), got, want[item.Str("id")])
					}
					if _, has := item["document"]; has {
						t.Errorf("%s: the field added for the tag came back: %v", label, item)
					}
				}
			}

			// Without selects or with *: no tag, no call
			before := atomic.LoadInt64(&calls)
			all, err := clients.Select().OrderBy("id", true).All()
			if err != nil {
				t.Fatal("all:", err)
			}
			for _, item := range all.Result {
				if _, has := item["estado"]; has {
					t.Errorf("a tag without selects: %v", item)
				}
			}
			if _, err := clients.Select(jsql.STAR).All(); err != nil {
				t.Fatal(err)
			}
			if atomic.LoadInt64(&calls) != before {
				t.Error("a query without the tag in selects called the service")
			}

			only, err := clients.Select("id", "estado").OrderBy("id", true).All()
			if err != nil {
				t.Fatal("only:", err)
			}
			check("only the tag", only.Result)

			one, err := clients.Select("estado").Where(jsql.Eq("id", "c1")).One()
			if err != nil || one.Result.Str("estado") != "activo-11" || len(one.Result) != 1 {
				t.Errorf("one: %v %v", one.Result, err)
			}

			query, err := db.Query(et.Json{"from": tg.schema + ".tag_clients", "selects": []any{"id", "estado"}, "orders": []any{et.Json{"id": true}}})
			if err != nil {
				t.Fatal("db.Query:", err)
			}
			check("db.Query", query.Result)

			auth, err := clients.Select("id", "quien").Auth(et.Json{"Authorization": "Bearer abc"}).Where(jsql.Eq("id", "c1")).One()
			if err != nil || auth.Result.Str("quien") != "Bearer abc" {
				t.Errorf("auth: %v %v", auth.Result, err)
			}
			noAuth, err := clients.Select("id", "quien").Where(jsql.Eq("id", "c1")).One()
			if err != nil || noAuth.Result.Str("quien") != "" {
				t.Errorf("without auth: %v %v", noAuth.Result, err)
			}
			untrusted, err := db.QueryUntrusted(
				et.Json{"from": tg.schema + ".tag_clients", "selects": []any{"id", "quien"}, "where": []any{et.Json{"id": et.Json{"eq": "c1"}}}},
				jsql.QueryOptions{Auth: et.Json{"Authorization": "Bearer xyz"}},
			)
			if err != nil || len(untrusted.Result) != 1 || untrusted.Result[0].Str("quien") != "Bearer xyz" {
				t.Errorf("untrusted: %v %v", untrusted.Result, err)
			}

			stored, err := db.Sql("SELECT * FROM " + clients.Table + " WHERE id = 'c1'")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(textOf(stored.Result), "no se guarda") {
				t.Errorf("the tag was stored: %v", stored.Result)
			}

			if _, err := clients.Where(jsql.Eq("estado", "x")).Select("id").All(); err == nil {
				t.Error("where on the tag accepted")
			}
			if _, err := clients.Select("id").OrderBy("estado", true).All(); err == nil {
				t.Error("order by the tag accepted")
			}
		})
	}
}
