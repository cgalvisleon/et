package test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jsql/drivers/mssql"
	"github.com/cgalvisleon/et/jsql/drivers/mysql"
	"github.com/cgalvisleon/et/jsql/drivers/oracle"
	"github.com/cgalvisleon/et/jsql/drivers/postgres"
	"github.com/cgalvisleon/et/jsql/drivers/sqlite"
)

/**
* securityDB: A sqlite database in a temporary file with the users model (password hidden, an attribute in _source),
* the notes model (no source field) and five users. Offline.
* @param t *testing.T
* @return *jsql.DB
**/
func securityDB(t *testing.T) *jsql.DB {
	t.Helper()
	file := filepath.Join(t.TempDir(), "security.db")
	db, err := jsql.ConnectTo(jsql.ConnectParams{
		Driver:      jsql.DriverSqlite,
		Host:        "local",
		Name:        file,
		Connection:  &jsql.SqliteConection{File: file, RecordLimit: 1000},
		RecordLimit: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	users, err := db.Define(jsql.Define{
		Schema: "sec", Name: "users", SourceField: jsql.SOURCE,
		Columns: []jsql.Column{
			{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: "email", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
			{Name: "password", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
			{Name: "age", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: 0},
		},
		PrimaryKeys: []jsql.DefIndex{{Name: "id"}},
		Hiddens:     []string{"password"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Init(); err != nil {
		t.Fatal(err)
	}
	notes, err := db.Define(jsql.Define{
		Schema: "sec", Name: "notes",
		Columns: []jsql.Column{
			{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: "user_id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
		},
		PrimaryKeys: []jsql.DefIndex{{Name: "id"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := notes.Init(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"u1", "u2", "u3", "u4", "u5"} {
		if _, err := users.Insert(et.Json{"id": id, "email": id + "@x.co", "password": "secret-" + id, "age": 30, "city": "Cali"}).One(); err != nil {
			t.Fatal(err)
		}
		if _, err := notes.Insert(et.Json{"id": "n" + id, "user_id": id}).One(); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

/**
* TestUntrustedDenies: QueryUntrusted refuses scripts, administration, define and programs unless allowed (S1, S2, S7),
* while Query keeps running them (compatibility).
* @param t *testing.T
**/
func TestUntrustedDenies(t *testing.T) {
	db := securityDB(t)
	denied := map[string]et.Json{
		"script":  {"update": et.Json{"from": "sec.users", "data": et.Json{"age": 31}, "where": []any{et.Json{"id": et.Json{"eq": "u1"}}}, "before_update": []any{"NEW.age = 99;"}}},
		"admin":   {"truncate": et.Json{"model": "sec.users"}},
		"define":  {"define": et.Json{"schema": "sec", "name": "other", "columns": []any{et.Json{"name": "id", "type_column": "column", "type_data": "key"}}}},
		"steps":   {"steps": et.Json{"do": []any{et.Json{"from": "sec.users"}}}},
		"drop":    {"drop": et.Json{"model": "sec.users"}},
		"in_prog": {"steps": et.Json{"do": []any{et.Json{"script": "1"}}}},
	}
	for name, sql := range denied {
		opts := jsql.QueryOptions{}
		if name == "in_prog" {
			opts.AllowPrograms = true // a program is allowed, its script step is not
		}
		if _, err := db.QueryUntrusted(sql, opts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// The same script runs through Query and through QueryUntrusted when allowed
	got, err := db.Query(denied["script"])
	if err != nil || got.Int(0, "age") != 99 {
		t.Fatalf("Query with a script: %v %v", got.Result, err)
	}
	got, err = db.QueryUntrusted(denied["script"], jsql.QueryOptions{AllowScripts: true})
	if err != nil || got.Int(0, "age") != 99 {
		t.Errorf("QueryUntrusted AllowScripts: %v %v", got.Result, err)
	}
}

/**
* TestUntrustedSchemas: an untrusted from never reaches a system schema and reads a table this process did not
* define only in the schemas of Schemas (S6).
* @param t *testing.T
**/
func TestUntrustedSchemas(t *testing.T) {
	db := securityDB(t)
	if _, err := db.Sql("CREATE TABLE other_secrets (id TEXT, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"pg_catalog.pg_stat_activity", "information_schema.tables", "other.secrets", "mysql.user"} {
		if _, err := db.QueryUntrusted(et.Json{"from": from}, jsql.QueryOptions{}); err == nil {
			t.Errorf("%s: accepted", from)
		}
	}
	join := et.Json{"from": "sec.users:U", "select": []any{"U.id"}, "join": []any{et.Json{"to": "other.secrets:S", "on": []any{et.Json{"S.id": et.Json{"eq": et.Json{"field": "U.id"}}}}}}}
	if _, err := db.QueryUntrusted(join, jsql.QueryOptions{}); err == nil {
		t.Errorf("join to other.secrets: accepted")
	}
	if _, err := db.QueryUntrusted(et.Json{"from": "other.secrets"}, jsql.QueryOptions{Schemas: []string{"other"}}); err != nil {
		t.Errorf("other.secrets with Schemas: %v", err)
	}
	if _, err := db.QueryUntrusted(et.Json{"from": "sec.users"}, jsql.QueryOptions{}); err != nil {
		t.Errorf("a defined model: %v", err)
	}

	calls := []string{}
	deny := errors.New("denied by the hook")
	opts := jsql.QueryOptions{Authorize: func(model *jsql.Model, op string) error {
		calls = append(calls, model.Name+":"+op)
		if op == "delete" {
			return deny
		}
		return nil
	}}
	if _, err := db.QueryUntrusted(et.Json{"from": "sec.notes"}, opts); err != nil {
		t.Errorf("authorized select: %v", err)
	}
	if _, err := db.QueryUntrusted(et.Json{"delete": et.Json{"from": "sec.notes", "where": []any{et.Json{"id": et.Json{"eq": "nu1"}}}}}, opts); !errors.Is(err, deny) {
		t.Errorf("Authorize delete: %v", err)
	}
	if strings.Join(calls, ",") != "notes:select,notes:delete" {
		t.Errorf("Authorize calls: %v", calls)
	}
}

/**
* TestUntrustedHidden: a hidden field cannot be selected, filtered, ordered nor grouped by in an untrusted query (S10);
* Query keeps allowing it.
* @param t *testing.T
**/
func TestUntrustedHidden(t *testing.T) {
	db := securityDB(t)
	cases := map[string]et.Json{
		"select":   {"from": "sec.users", "select": []any{"email", "password"}},
		"where":    {"from": "sec.users", "where": []any{et.Json{"password": et.Json{"like": "secret%"}}}},
		"order":    {"from": "sec.users", "order by": []any{et.Json{"password": true}}},
		"group":    {"from": "sec.users", "select": []any{"count(id):n"}, "group by": []any{"password"}},
		"agg":      {"from": "sec.users", "select": []any{"max(password):p"}},
		"source":   {"from": "sec.users", "select": []any{"_source"}},
		"fieldref": {"from": "sec.users", "where": []any{et.Json{"email": et.Json{"eq": et.Json{"field": "password"}}}}},
		"command":  {"update": et.Json{"from": "sec.users", "data": et.Json{"age": 1}, "where": []any{et.Json{"password": et.Json{"eq": "secret-u1"}}}}},
	}
	for name, sql := range cases {
		if _, err := db.QueryUntrusted(sql, jsql.QueryOptions{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	got, err := db.QueryUntrusted(et.Json{"from": "sec.users", "select": []any{"*"}, "where": []any{et.Json{"id": et.Json{"eq": "u1"}}}}, jsql.QueryOptions{})
	if err != nil || got.Count != 1 || got.Result[0]["password"] != nil {
		t.Errorf("select *: %v %v", got.Result, err)
	}
	got, err = db.Query(cases["select"])
	if err != nil || got.Count == 0 {
		t.Errorf("Query select password (compatibility): %v %v", got.Result, err)
	}
}

/**
* TestUntrustedLimits: rows, commands without where, in lists, searches and programs are capped (S9, S11, S14, S19).
* @param t *testing.T
**/
func TestUntrustedLimits(t *testing.T) {
	db := securityDB(t)
	opts := jsql.QueryOptions{MaxRows: 2, MaxIn: 3, MaxSearch: 10, MaxSteps: 5, AllowPrograms: true}

	got, err := db.QueryUntrusted(et.Json{"from": "sec.users", "limit": -1}, opts)
	if err != nil || got.Count != 2 {
		t.Errorf("limit -1: %d rows, %v", got.Count, err)
	}
	got, err = db.QueryUntrusted(et.Json{"from": "sec.users", "limit": 500}, opts)
	if err != nil || got.Count != 2 {
		t.Errorf("limit 500: %d rows, %v", got.Count, err)
	}
	all, _ := db.Query(et.Json{"from": "sec.users", "limit": 4})
	if all.Count != 4 {
		t.Errorf("Query limit 4 (compatibility): %d rows", all.Count)
	}

	for _, kind := range []string{"delete", "update"} {
		cmd := et.Json{kind: et.Json{"from": "sec.notes", "data": et.Json{"user_id": "x"}, "limit": 0}}
		if _, err := db.QueryUntrusted(cmd, opts); err == nil {
			t.Errorf("%s without where: accepted", kind)
		}
	}
	deleted, err := db.QueryUntrusted(et.Json{"delete": et.Json{"from": "sec.notes", "limit": 0,
		"where": []any{et.Json{"id": et.Json{"like": "n%"}}}}}, opts)
	if err != nil || deleted.Count != 2 {
		t.Errorf("delete limit 0 capped to MaxRows: %d, %v", deleted.Count, err)
	}

	in := et.Json{"from": "sec.users", "where": []any{et.Json{"id": et.Json{"in": []any{"u1", "u2", "u3", "u4"}}}}}
	if _, err := db.QueryUntrusted(in, opts); err == nil {
		t.Errorf("in over MaxIn: accepted")
	}
	steps := et.Json{"steps": et.Json{"max_steps": 1000000, "do": []any{
		et.Json{"for": et.Json{"var": "i", "from": 0, "to": 100, "max": 1000000}, "do": []any{et.Json{"set": et.Json{"x": 1}}}},
	}}}
	if _, err := db.QueryUntrusted(steps, opts); err == nil {
		t.Errorf("program over MaxSteps: accepted")
	}
	if _, err := db.QueryUntrusted(et.Json{"steps": et.Json{"do": []any{et.Json{"set": et.Json{"x": 1}}, et.Json{"from": "sec.users", "limit": 1}}}}, opts); err != nil {
		t.Errorf("small program: %v", err)
	}
}

/**
* TestUntrustedDefine: with AllowDefine, a define creates a new model in a known schema but never replaces one (S7).
* @param t *testing.T
**/
func TestUntrustedDefine(t *testing.T) {
	db := securityDB(t)
	opts := jsql.QueryOptions{AllowDefine: true}
	column := []any{et.Json{"name": "id", "type_column": "column", "type_data": "key"}}
	if _, err := db.QueryUntrusted(et.Json{"define": et.Json{"schema": "sec", "name": "users", "columns": column}}, opts); err == nil {
		t.Errorf("redefine sec.users: accepted")
	}
	if _, err := db.QueryUntrusted(et.Json{"define": et.Json{"schema": "elsewhere", "name": "t", "columns": column}}, opts); err == nil {
		t.Errorf("define in an unknown schema: accepted")
	}
	if _, err := db.QueryUntrusted(et.Json{"define": et.Json{"schema": "sec", "name": "tags", "columns": column}}, opts); err != nil {
		t.Errorf("define a new model: %v", err)
	}
	users, _ := db.GetModel("sec", "users")
	if len(users.Hiddens) != 1 {
		t.Errorf("sec.users lost its hiddens: %v", users.Hiddens)
	}
}

/**
* TestUntrustedValidateCaps: an untrusted define takes validate rules with at most MaxIn values and a pattern of at
* most 1000 characters (pregunta 8, N1); within the caps it defines the model.
* @param t *testing.T
**/
func TestUntrustedValidateCaps(t *testing.T) {
	db := securityDB(t)
	opts := jsql.QueryOptions{AllowDefine: true, MaxIn: 5}
	define := func(name string, rules et.Json) et.Json {
		return et.Json{"define": et.Json{"schema": "sec", "name": name, "columns": []any{
			et.Json{"name": "id", "type_column": "column", "type_data": "key"},
			et.Json{"name": "kind", "type_column": "column", "type_data": "text", "validate": rules},
		}}}
	}
	values := []any{"a", "b", "c", "d", "e", "f"}
	if _, err := db.QueryUntrusted(define("many_values", et.Json{"values": values}), opts); err == nil || err.Error() != fmt.Sprintf(jsql.MSG_UNTRUSTED_RULE, "values", "kind", 5) {
		t.Errorf("values over MaxIn: accepted")
	}
	long := "^" + strings.Repeat("a", 1000) + "$"
	if _, err := db.QueryUntrusted(define("long_pattern", et.Json{"pattern": long}), opts); err == nil || err.Error() != fmt.Sprintf(jsql.MSG_UNTRUSTED_RULE, "pattern", "kind", 1000) {
		t.Errorf("pattern over 1000 characters: accepted")
	}
	if _, err := db.QueryUntrusted(define("kinds", et.Json{"values": values[:5], "pattern": "^[a-e]$"}), opts); err != nil {
		t.Fatalf("define within the caps: %v", err)
	}
	if _, err := db.QueryUntrusted(et.Json{"insert": et.Json{"from": "sec.kinds", "data": et.Json{"id": "1", "kind": "z"}}}, opts); !errors.Is(err, jsql.ErrInvalidData) {
		t.Errorf("insert against the rules: want ErrInvalidData, got %v", err)
	}
	// DB.Query keeps defining without caps (compatibility)
	if _, err := db.Query(define("many_values", et.Json{"values": values})); err != nil {
		t.Errorf("Query define over the caps (compatibility): %v", err)
	}
}

/**
* TestUntrustedHiddenWrite: an untrusted insert, update, upsert or bulk does not write a hidden field, nor a nested key
* of one, nor one inside the source field, unless AllowHiddenWrite (pregunta 10); Query keeps writing it.
* @param t *testing.T
**/
func TestUntrustedHiddenWrite(t *testing.T) {
	db := securityDB(t)
	where := []any{et.Json{"id": et.Json{"eq": "u1"}}}
	cases := map[string]et.Json{
		"insert": {"insert": et.Json{"from": "sec.users", "data": et.Json{"id": "u9", "email": "u9@x.co", "password": "p"}}},
		"update": {"update": et.Json{"from": "sec.users", "data": et.Json{"password": "p"}, "where": where}},
		"upsert": {"upsert": et.Json{"from": "sec.users", "data": et.Json{"id": "u1", "password": "p"}, "where": where}},
		"bulk":   {"bulk": et.Json{"from": "sec.users", "data": []any{et.Json{"id": "u8"}, et.Json{"id": "u9", "password": "p"}}}},
		"nested": {"update": et.Json{"from": "sec.users", "data": et.Json{"password->x": "p"}, "where": where}},
		"source": {"update": et.Json{"from": "sec.users", "data": et.Json{"_source": et.Json{"password": "p"}}, "where": where}},
	}
	hidden := fmt.Sprintf(jsql.MSG_UNTRUSTED_HIDDEN, "password")
	for name, sql := range cases {
		if _, err := db.QueryUntrusted(sql, jsql.QueryOptions{}); err == nil || !strings.HasPrefix(err.Error(), hidden[:strings.Index(hidden, "password")]) {
			t.Errorf("%s: want a hidden field error, got %v", name, err)
		}
	}

	password := func() string {
		got, _ := db.Query(et.Json{"from": "sec.users", "select": []any{"password"}, "where": where})
		return got.Str(0, "password")
	}
	if _, err := db.QueryUntrusted(et.Json{"update": et.Json{"from": "sec.users", "data": et.Json{"age": 40}, "where": where}}, jsql.QueryOptions{}); err != nil {
		t.Errorf("update without hidden fields: %v", err)
	}
	if got := password(); got != "secret-u1" {
		t.Errorf("password changed by a refused command: %q", got)
	}
	if _, err := db.QueryUntrusted(cases["update"], jsql.QueryOptions{AllowHiddenWrite: true}); err != nil || password() != "p" {
		t.Errorf("AllowHiddenWrite: %v, password %q", err, password())
	}
	if _, err := db.Query(et.Json{"update": et.Json{"from": "sec.users", "data": et.Json{"password": "q"}, "where": where}}); err != nil || password() != "q" {
		t.Errorf("Query update password (compatibility): %v, password %q", err, password())
	}
}

/**
* TestDefineNamesAndDefaults: a define with SQL in a column name fails, and a default is quoted by its type (S7): a
* text default with a quote works in sqlite and an INT default that is not a number becomes a literal.
* @param t *testing.T
**/
func TestDefineNamesAndDefaults(t *testing.T) {
	db := securityDB(t)
	if _, err := db.Query(et.Json{"define": et.Json{"schema": "sec", "name": "bad",
		"columns": []any{et.Json{"name": "a TEXT); DROP TABLE sec_users; --", "type_column": "column", "type_data": "text"}}}}); err == nil {
		t.Errorf("a column name with SQL: accepted")
	}

	model, err := db.Define(jsql.Define{Schema: "sec", Name: "defaults", Columns: []jsql.Column{
		{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
		{Name: "name", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: "O'Neil"},
		{Name: "n", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: "0); DROP TABLE sec_users; --"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Init(); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := db.Sql("INSERT INTO sec_defaults (id) VALUES ('d1')"); err != nil {
		t.Fatal(err)
	}
	row, err := db.Sql("SELECT name FROM sec_defaults WHERE id = 'd1'")
	if err != nil || row.Str(0, "name") != "O'Neil" {
		t.Errorf("text default: %v %v", row.Result, err)
	}
	if users, err := db.Sql("SELECT COUNT(*) AS n FROM sec_users"); err != nil || users.Int(0, "n") != 5 {
		t.Errorf("sec_users after the defaults: %v %v", users.Result, err)
	}

	ddl, err := (&postgres.Postgres{}).Load(model)
	if err != nil || !strings.Contains(ddl, "DEFAULT '0); DROP TABLE sec_users; --'") {
		t.Errorf("postgres INT default not quoted: %v\n%s", err, ddl)
	}
	for name, load := range map[string]func(*jsql.Model) (string, error){
		"sqlite": func(m *jsql.Model) (string, error) { return (&sqlite.Sqlite{}).Load(m) },
		"mysql":  func(m *jsql.Model) (string, error) { return (&mysql.Mysql{}).Load(m) },
		"mssql":  func(m *jsql.Model) (string, error) { return (&mssql.Mssql{}).Load(m) },
		"oracle": func(m *jsql.Model) (string, error) { return (&oracle.Oracle{}).Load(m) },
	} {
		ddl, err := load(model)
		if err != nil || strings.Contains(ddl, "DEFAULT 0); DROP") {
			t.Errorf("%s INT default: %v\n%s", name, err, ddl)
		}
	}
}

/**
* TestJoinAttribRaw: an attribute name with SQL characters in a join whose first from has no source field does not
* reach the SQL as it is (S17): the condition matches nothing instead of every row.
* @param t *testing.T
**/
func TestJoinAttribRaw(t *testing.T) {
	db := securityDB(t)
	got, err := db.Query(et.Json{"from": "sec.notes:N", "select": []any{"N.id"},
		"join":  []any{et.Json{"to": "sec.users:U", "on": []any{et.Json{"U.id": et.Json{"eq": et.Json{"field": "N.user_id"}}}}}},
		"where": []any{et.Json{"U.id>0--": et.Json{"eq": "x"}}}})
	if err == nil && got.Count > 0 {
		t.Errorf("the raw attribute matched %d rows: %v", got.Count, got.Result)
	}
	got, err = db.Query(et.Json{"from": "sec.notes:N", "select": []any{"N.id"},
		"join":  []any{et.Json{"to": "sec.users:U", "on": []any{et.Json{"U.id": et.Json{"eq": et.Json{"field": "N.user_id"}}}}}},
		"where": []any{et.Json{"U.city": et.Json{"eq": "Cali"}}}})
	if err != nil || got.Count != 5 {
		t.Errorf("attribute of the joined model: %d, %v", got.Count, err)
	}
}

/**
* TestQuotedNumbers: INT/FLOAT values and aggregates are written only as numbers and plain fields (S4, S18).
* @param t *testing.T
**/
func TestQuotedNumbers(t *testing.T) {
	attack := []any{"age]; DROP TABLE [s].[other]; SELECT 1 AS a FROM [s].[t] --"}
	asFns := map[string]func(et.TypeData, any) string{"mysql": mysql.QuotedAs, "mssql": mssql.QuotedAs, "oracle": oracle.QuotedAs}
	for name, fn := range asFns {
		if got := fn(et.INT, 5); got != "5" {
			t.Errorf("%s QuotedAs 5: %s", name, got)
		}
		if got := fn(et.FLOAT, json.Number("2.5")); got != "2.5" {
			t.Errorf("%s QuotedAs json.Number: %s", name, got)
		}
		if got := fn(et.INT, attack); !strings.HasPrefix(got, "N'") && !strings.HasPrefix(got, "'") && !strings.HasPrefix(got, "TO_CLOB(") {
			t.Errorf("%s QuotedAs list: %s", name, got)
		}
		if got := fn(et.INT, json.Number("1; DROP TABLE t")); got != "NULL" && !strings.Contains(got, "'") {
			t.Errorf("%s QuotedAs bad json.Number: %s", name, got)
		}
	}
	quoted := map[string]func(et.Value) string{"postgres": postgres.Quoted, "sqlite": sqlite.Quoted, "mysql": mysql.Quoted, "mssql": mssql.Quoted, "oracle": oracle.Quoted}
	for name, fn := range quoted {
		if got := fn(et.Value{Type: et.INT, Value: 7}); got != "7" {
			t.Errorf("%s Quoted 7: %s", name, got)
		}
		if got := fn(et.Value{Type: et.INT, Value: "1 OR 1=1"}); !strings.Contains(got, "'") {
			t.Errorf("%s Quoted int text: %s", name, got)
		}
		agg := et.Value{Type: et.AGGREGATE, Value: et.Aggregate{Function: et.MAX, Value: et.NewValue("1); DROP TABLE t; --")}}
		if got := fn(agg); got != "NULL" {
			t.Errorf("%s aggregate with SQL: %s", name, got)
		}
		field := et.Value{Type: et.AGGREGATE, Value: et.Aggregate{Function: et.MAX, Value: et.NewValue("A.amount")}}
		if got := fn(field); !strings.Contains(got, "A.amount") {
			t.Errorf("%s aggregate of a field: %s", name, got)
		}
	}
}

/**
* TestReadOnlyHardening: on postgres (skipped when not reachable), the LIMIT survives a trailing comment, the
* functions that run SQL from a text or change the role are refused, Role runs SET LOCAL ROLE and the connection
* has standard_conforming_strings on (S8, S12, S13).
* @param t *testing.T
**/
func TestReadOnlyHardening(t *testing.T) {
	var tg target
	for _, item := range targets() {
		if item.name == "postgres" {
			tg = item
		}
	}
	db, err := jsql.ConnectTo(tg.params)
	if err != nil {
		t.Skipf("postgres not available: %v", err)
	}
	defer db.Close()

	opts := jsql.ReadOnly{Limit: 5, Timeout: 5 * time.Second}
	items, more, err := db.ReadOnlyQuery("SELECT n FROM generate_series(1, 50) AS n -- comment", opts)
	if err != nil || items.Count != 5 || !more {
		t.Errorf("trailing comment: %d rows, more %v, %v", items.Count, more, err)
	}
	if items, _, err := db.ReadOnlyQuery("SELECT n FROM generate_series(1, 50) AS n) AS x --", opts); err == nil {
		t.Errorf("closing paren and comment: %d rows", items.Count)
	}
	for _, query := range []string{
		"SELECT query_to_xml('select 1', true, false, '')",
		"SELECT set_config('role', 'postgres', true)",
		"SELECT pg_advisory_lock(42)",
		"SELECT * FROM (SELECT 1 AS a) t WHERE ts_stat('select to_tsvector(''x'')') IS NOT NULL",
	} {
		if _, _, err := db.ReadOnlyQuery(query, opts); err == nil {
			t.Errorf("%s: accepted", query)
		}
	}
	if items, _, err := db.ReadOnlyQuery("SELECT 'query_to_xml(' AS t", opts); err != nil || items.Count != 1 {
		t.Errorf("a literal with a forbidden name: %v", err)
	}
	if _, _, err := db.ReadOnlyQuery("SELECT 1", jsql.ReadOnly{Role: "jsql_no_such_role_f67"}); err == nil {
		t.Errorf("Role: SET LOCAL ROLE did not run")
	}
	setting, err := db.Sql("SHOW standard_conforming_strings")
	if err != nil || setting.Str(0, "standard_conforming_strings") != "on" {
		t.Errorf("standard_conforming_strings: %v %v", setting.Result, err)
	}
}

/**
* TestToJsonMasksPassword: DB.ToJson shows *** for the password and LoadDb of it takes the environment's (S1).
* @param t *testing.T
**/
func TestToJsonMasksPassword(t *testing.T) {
	db, err := jsql.NewDB(jsql.ConnectParams{
		Driver: jsql.DriverPostgres, Host: "localhost", Name: "x",
		Connection: &jsql.PgConection{Host: "localhost", Port: 5432, Database: "x", User: "app", Password: "s3cret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := db.ToJson().Json("params")
	if params.Str("password") != "***" || params.Str("user") != "app" {
		t.Errorf("params: %v", params)
	}
	other, err := jsql.LoadDb(db.ToJson())
	if err != nil {
		t.Fatal(err)
	}
	if other.ToJson().Json("params").Str("password") == "s3cret" {
		t.Errorf("the password went through ToJson")
	}
}

/**
* relationsDB: A sqlite database with orders (o1 with 7 items, o2 with 3, o3 with none), the detail items, the rollups
* items_count (count) and first_product (first row), and the chain a → b → c → d of details for the depth. Offline.
* @param t *testing.T
* @return *jsql.DB
**/
func relationsDB(t *testing.T) *jsql.DB {
	t.Helper()
	file := filepath.Join(t.TempDir(), "relations.db")
	db, err := jsql.ConnectTo(jsql.ConnectParams{
		Driver:      jsql.DriverSqlite,
		Host:        "local",
		Name:        file,
		Connection:  &jsql.SqliteConection{File: file, RecordLimit: 1000},
		RecordLimit: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	model := func(name string) *jsql.Model {
		m := db.NewModel("rel", name, 1, "")
		m.DefinePrimaryKey("id", et.KEY, "")
		return m
	}
	orders := model("orders")
	items, err := orders.DefineDetail("items", map[string]string{"id": "order_id"}, 10, "id", "product")
	if err != nil {
		t.Fatal(err)
	}
	items.DefinePrimaryKey("id", et.KEY, "")
	items.DefineColumn("product", et.TEXT, "")
	if _, err := orders.DefineRollup("items_count", items, map[string]string{"id": "order_id"}, nil, jsql.RollupCount); err != nil {
		t.Fatal(err)
	}
	first, err := orders.DefineRollup("first_product", items, map[string]string{"id": "order_id"}, []string{"product"}, jsql.RollupRow)
	if err != nil {
		t.Fatal(err)
	}
	first.OrderBy("product", true)

	a := model("a")
	b, err := a.DefineDetail("b", map[string]string{"id": "a_id"}, 0, "id", "c")
	if err != nil {
		t.Fatal(err)
	}
	b.DefinePrimaryKey("id", et.KEY, "")
	c, err := b.DefineDetail("c", map[string]string{"id": "b_id"}, 0, "id", "d")
	if err != nil {
		t.Fatal(err)
	}
	c.DefinePrimaryKey("id", et.KEY, "")
	d, err := c.DefineDetail("d", map[string]string{"id": "c_id"}, 0, "id")
	if err != nil {
		t.Fatal(err)
	}
	d.DefinePrimaryKey("id", et.KEY, "")

	for _, m := range []*jsql.Model{orders, items, a, b, c, d} {
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
	}
	for order, n := range map[string]int{"o1": 7, "o2": 3, "o3": 0} {
		if _, err := orders.Insert(et.Json{"id": order}).One(); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			if _, err := items.Insert(et.Json{"id": fmt.Sprintf("%s-%d", order, i), "order_id": order, "product": fmt.Sprintf("p%d", i)}).One(); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, row := range []struct {
		m      *jsql.Model
		id, fk string
		key    string
	}{{a, "a1", "", ""}, {b, "b1", "a1", "a_id"}, {c, "c1", "b1", "b_id"}, {d, "d1", "c1", "c_id"}} {
		data := et.Json{"id": row.id}
		if row.key != "" {
			data[row.key] = row.fk
		}
		if _, err := row.m.Insert(data).One(); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

/**
* TestUntrustedRelations: an untrusted select resolves at most MaxRelations relations, MaxDepth levels deep, loads at
* most MaxDetailRows rows per parent (batched or, when a batch overflows, parent by parent) and authorizes the models
* of its relations; with room enough it gives what Query gives (S14, S19, B18).
* @param t *testing.T
**/
func TestUntrustedRelations(t *testing.T) {
	db := relationsDB(t)
	sql := et.Json{"from": "rel.orders", "select": []any{"id", "items", "items_count", "first_product"}, "orders": []any{et.Json{"id": true}}}
	trusted, err := db.Query(sql)
	if err != nil {
		t.Fatal(err)
	}
	untrusted, err := db.QueryUntrusted(sql, jsql.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(trusted.Result)
	b, _ := json.Marshal(untrusted.Result)
	if string(a) != string(b) {
		t.Errorf("with room enough:\n Query          %s\n QueryUntrusted %s", a, b)
	}
	if n := len(trusted.Result[0].ArrayJson("items")); n != 7 {
		t.Fatalf("Query: o1 has %d items, want 7", n)
	}

	// 2 per parent: the batch (6 rows for 3 parents) overflows and each parent loads on its own;
	// 5 per parent: the batch (15) holds the 10 rows and o1 is cut to 5.
	for _, perParent := range []int{2, 5} {
		got, err := db.QueryUntrusted(sql, jsql.QueryOptions{MaxDetailRows: perParent})
		if err != nil {
			t.Fatalf("MaxDetailRows %d: %v", perParent, err)
		}
		want := map[string]int{"o1": min(7, perParent), "o2": min(3, perParent), "o3": 0}
		for _, row := range got.Result {
			if n := len(row.ArrayJson("items")); n != want[row.Str("id")] {
				t.Errorf("MaxDetailRows %d: %s has %d items, want %d", perParent, row.Str("id"), n, want[row.Str("id")])
			}
			if row.Str("id") == "o1" && (row.Int("items_count") != 7 || row.Str("first_product") != "p0") {
				t.Errorf("MaxDetailRows %d: rollups of o1 %v", perParent, row)
			}
		}
	}

	if _, err := db.QueryUntrusted(sql, jsql.QueryOptions{MaxRelations: 2}); err == nil || !strings.Contains(err.Error(), "relations") {
		t.Errorf("MaxRelations 2 with 3 relations: %v", err)
	}

	calls := []string{}
	opts := jsql.QueryOptions{Authorize: func(model *jsql.Model, op string) error {
		calls = append(calls, model.Name+":"+op)
		if model.Name == "orders_items" {
			return errors.New("not the items")
		}
		return nil
	}}
	if _, err := db.QueryUntrusted(et.Json{"from": "rel.orders", "select": []any{"id", "items"}}, opts); err == nil {
		t.Errorf("Authorize of the detail model: not called (%v)", calls)
	}

	// a → b → c → d: selecting b brings c (2 levels) and c brings d (3)
	chain := et.Json{"from": "rel.a", "select": []any{"id", "b"}}
	if got, err := db.Query(chain); err != nil || got.Count != 1 {
		t.Fatalf("Query of the chain: %v %v", got.Result, err)
	}
	if _, err := db.QueryUntrusted(chain, jsql.QueryOptions{}); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Errorf("default depth 2 with 3 levels: %v", err)
	}
	if got, err := db.QueryUntrusted(chain, jsql.QueryOptions{MaxDepth: 3}); err != nil || got.Count != 1 {
		t.Errorf("MaxDepth 3: %v %v", got.Result, err)
	}
	if _, err := db.QueryUntrusted(et.Json{"from": "rel.a_b_c", "select": []any{"id", "d"}}, jsql.QueryOptions{MaxDepth: 1}); err != nil {
		t.Errorf("one level with MaxDepth 1: %v", err)
	}
}

/**
* TestUntrustedSQLError: an error of the database reaches the caller of QueryUntrusted without the names of tables and
* columns (a reference instead; the whole error goes to the log and Unwrap gives it), while Query keeps the error of
* the driver (S19, B19).
* @param t *testing.T
**/
func TestUntrustedSQLError(t *testing.T) {
	db := securityDB(t)
	dup := et.Json{"insert": et.Json{"from": "sec.notes", "data": et.Json{"id": "nu1", "user_id": "u1"}}}
	_, trusted := db.Query(dup)
	if trusted == nil || !strings.Contains(trusted.Error(), "notes") {
		t.Fatalf("Query: %v", trusted)
	}
	_, err := db.QueryUntrusted(dup, jsql.QueryOptions{})
	if err == nil || strings.Contains(err.Error(), "notes") || !strings.Contains(err.Error(), "ref") {
		t.Fatalf("QueryUntrusted: %v", err)
	}
	if inner := errors.Unwrap(err); inner == nil || inner.Error() != trusted.Error() {
		t.Errorf("Unwrap: %v", inner)
	}
	// A query error (a column the table lacks, read from the catalog) is hidden too
	if _, err := db.Sql("CREATE TABLE other_t (id TEXT)"); err != nil {
		t.Fatal(err)
	}
	opts := jsql.QueryOptions{Schemas: []string{"other"}}
	if _, err := db.QueryUntrusted(et.Json{"from": "other.t", "where": []any{et.Json{"id": et.Json{"eq": "x"}}}}, opts); err != nil {
		t.Errorf("a valid query: %v", err)
	}
	if _, err := db.Sql("DROP TABLE other_t"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.QueryUntrusted(et.Json{"from": "other.t"}, opts); err == nil || strings.Contains(err.Error(), "other_t") {
		t.Errorf("a dropped table: %v", err)
	}
}

/**
* TestReflectedModels: a table read from the catalog by a trusted Query does not count as defined for QueryUntrusted;
* ForgetReflected removes the reflected models and SetReflectTTL reads them again when they are older (B19). ForgetModel
* forgets one, defined or not, and keeps its table.
* @param t *testing.T
**/
func TestReflectedModels(t *testing.T) {
	db := securityDB(t)
	if _, err := db.Sql("CREATE TABLE other_secrets (id TEXT, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Query(et.Json{"from": "other.secrets"}); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"other.secrets", "secrets"} {
		if _, err := db.QueryUntrusted(et.Json{"from": from}, jsql.QueryOptions{}); err == nil {
			t.Errorf("%s reflected by Query: accepted by QueryUntrusted", from)
		}
	}
	if _, err := db.QueryUntrusted(et.Json{"from": "other.secrets"}, jsql.QueryOptions{Schemas: []string{"other"}}); err != nil {
		t.Errorf("with Schemas: %v", err)
	}

	if _, err := db.Sql("ALTER TABLE other_secrets ADD COLUMN extra TEXT"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Sql("INSERT INTO other_secrets (id, value, extra) VALUES ('s1', 'v', 'e')"); err != nil {
		t.Fatal(err)
	}
	got, err := db.Query(et.Json{"from": "other.secrets"})
	if err != nil || got.Count != 1 {
		t.Fatal(got.Result, err)
	}
	if _, ok := got.Result[0]["extra"]; ok {
		t.Fatalf("without TTL the reflected model should keep its old columns: %v", got.Result[0])
	}
	db.SetReflectTTL(time.Nanosecond)
	got, err = db.Query(et.Json{"from": "other.secrets"})
	if err != nil || got.Str(0, "extra") != "e" {
		t.Errorf("TTL: the new column is not read: %v %v", got.Result, err)
	}
	db.SetReflectTTL(0)

	if n := db.ForgetReflected("other"); n != 1 {
		t.Errorf("ForgetReflected: %d", n)
	}
	if _, err := db.GetModel("other", "secrets"); err == nil {
		t.Errorf("the reflected model is still there")
	}
	if _, err := db.GetModel("sec", "users"); err != nil {
		t.Errorf("a defined model was forgotten: %v", err)
	}
	if n := db.ForgetReflected(""); n != 0 {
		t.Errorf("ForgetReflected of nothing: %d", n)
	}

	// ForgetModel forgets a defined model too, and its table stays
	if !db.ForgetModel("sec", "users") || db.ForgetModel("sec", "users") {
		t.Errorf("ForgetModel: it forgets it once")
	}
	if _, err := db.Query(et.Json{"from": "sec.users"}); err != nil {
		t.Errorf("ForgetModel dropped the table: %v", err)
	}
}

/**
* TestAdminScramPostgres: on postgres (skipped when not reachable), create user keeps a SCRAM-SHA-256 verifier and the
* user signs in with its password; alter user too (S19: the password does not travel in the SQL).
* @param t *testing.T
**/
func TestAdminScramPostgres(t *testing.T) {
	var tg target
	for _, item := range targets() {
		if item.name == "postgres" {
			tg = item
		}
	}
	db, err := jsql.ConnectTo(tg.params)
	if err != nil {
		t.Skipf("postgres not available: %v", err)
	}
	defer db.Close()

	user := "jsql_f67_scram"
	db.Query(et.Json{"drop": et.Json{"user": user, "if_exists": true}})
	defer db.Query(et.Json{"drop": et.Json{"user": user, "if_exists": true}})
	signIn := func(password string) error {
		conn := *tg.params.Connection.(*jsql.PgConection)
		conn.User, conn.Password, conn.AppName = user, password, "jsql_f67"
		params := tg.params
		params.Connection = &conn
		other, err := jsql.ConnectTo(params)
		if err != nil {
			return err
		}
		defer other.Close()
		_, err = other.Sql("SELECT 1")
		return err
	}
	for i, password := range []string{"first it's", "second"} {
		op := "create"
		if i > 0 {
			op = "alter"
		}
		if _, err := db.Query(et.Json{op: et.Json{"user": user, "password": password}}); err != nil {
			t.Fatalf("%s user: %v", op, err)
		}
		if stored, err := db.Sql("SELECT rolpassword FROM pg_authid WHERE rolname = $1", user); err == nil {
			if v := stored.Str(0, "rolpassword"); !strings.HasPrefix(v, "SCRAM-SHA-256$4096:") {
				t.Errorf("%s user: stored %q", op, v)
			}
		}
		if err := signIn(password); err != nil {
			t.Errorf("%s user: sign in with the password: %v", op, err)
		}
		if op == "alter" {
			if err := signIn("first it's"); err == nil {
				t.Errorf("alter user: signed in with the old password")
			}
		}
	}
}
