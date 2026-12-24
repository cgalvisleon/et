package test

import (
	"errors"
	"strings"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* TestReadPolicy: QueryRead runs a query only over the allowed schemas, outside the denied tables, with select only; it
* refuses command keys, a descriptor without from and the catalogs of the engine.
* @param t *testing.T
**/
func TestReadPolicy(t *testing.T) {
	for _, tg := range localTargets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			items := defineCoded(t, db, tg.schema, "items")
			defineCoded(t, db, tg.schema, "secrets")
			for _, id := range []string{"a", "b"} {
				if _, err := items.Insert(et.Json{"id": id, jsql.CODE: "I-" + id, "name": id}).One(); err != nil {
					t.Fatal(err)
				}
			}

			policy := jsql.ReadPolicy{Schemas: []string{strings.ToUpper(tg.schema)}, Deny: []string{tg.schema + ".SECRETS"}}
			opts := jsql.QueryOptions{MaxRows: 10}
			from := tg.schema + ".items"
			rows, err := db.QueryRead(et.Json{"from": from}, policy, opts)
			if err != nil || rows.Count != 2 {
				t.Fatalf("read %v %v", rows.Count, err)
			}
			if rows, err := db.QueryRead(`{"from": "`+from+`", "where": [{"id": {"eq": "a"}}]}`, policy, opts); err != nil || rows.Count != 1 {
				t.Fatalf("json text %v %v", rows.Count, err)
			}

			refused := map[string]any{
				"denied table": et.Json{"from": tg.schema + ".secrets"},
				"join denied":  et.Json{"from": from + ":I", "select": []any{"I.id"}, "join": []any{et.Json{"to": tg.schema + ".secrets:S", "on": []any{et.Json{"S.id": et.Json{"eq": et.Json{"field": "I.id"}}}}}}},
				"delete key":   et.Json{"from": from, "delete": et.Json{"from": from}},
				"steps key":    et.Json{"from": from, "steps": et.Json{}},
				"no from":      et.Json{"where": []any{}},
				"not object":   42,
				"bad json":     "{",
				"catalog":      et.Json{"from": "information_schema.tables"},
				"pg catalog":   et.Json{"from": "pg_catalog.pg_tables"},
			}
			for name, query := range refused {
				if _, err := db.QueryRead(query, policy, opts); err == nil {
					t.Errorf("%s: accepted", name)
				}
			}
			if _, err := db.QueryRead(et.Json{"from": from}, jsql.ReadPolicy{Schemas: []string{"other"}}, opts); err == nil {
				t.Error("schema not listed: accepted")
			}

			// Its own words and the Authorize of opts, which also has to pass
			custom := policy
			custom.Messages = jsql.ReadMessages{ReadOnly: "a view only reads: %s is not allowed", Denied: "a view cannot read %s"}
			if _, err := db.QueryRead(et.Json{"from": tg.schema + ".secrets"}, custom, opts); err == nil || err.Error() != "a view cannot read "+tg.schema+".secrets" {
				t.Errorf("custom denied: %v", err)
			}
			if _, err := db.QueryRead(et.Json{"from": from, "update": et.Json{}}, custom, opts); err == nil || err.Error() != "a view only reads: update is not allowed" {
				t.Errorf("custom read only: %v", err)
			}
			deny := errors.New("by the hook")
			hooked := jsql.QueryOptions{Authorize: func(model *jsql.Model, op string) error { return deny }}
			if _, err := db.QueryRead(et.Json{"from": from}, policy, hooked); !errors.Is(err, deny) {
				t.Errorf("extra authorize: %v", err)
			}

			// Options closes what a read never needs, even if opts allowed it
			wide := policy.Options(jsql.QueryOptions{AllowScripts: true, AllowAdmin: true, AllowDefine: true, AllowPrograms: true, AllowHiddenWrite: true})
			if wide.AllowScripts || wide.AllowAdmin || wide.AllowDefine || wide.AllowPrograms || wide.AllowHiddenWrite || wide.Authorize == nil {
				t.Errorf("options %+v", wide)
			}
			if err := policy.Authorize(items, "update"); err == nil {
				t.Error("update authorized")
			}
		})
	}
}
