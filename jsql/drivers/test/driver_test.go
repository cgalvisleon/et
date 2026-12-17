package test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	_ "github.com/cgalvisleon/et/jsql/drivers/josefina"
	_ "github.com/cgalvisleon/et/jsql/drivers/mssql"
	_ "github.com/cgalvisleon/et/jsql/drivers/mysql"
	_ "github.com/cgalvisleon/et/jsql/drivers/oracle"
	_ "github.com/cgalvisleon/et/jsql/drivers/postgres"
	_ "github.com/cgalvisleon/et/jsql/drivers/sqlite"
	"github.com/joho/godotenv"
)

/**
* target: A database the insert/update test runs against.
* Params are passed to jsql.ConnectTo directly, because envar caches the environment on first read;
* schema is the model schema (in Oracle, an existing user).
**/
type target struct {
	name    string
	params  jsql.ConnectParams
	schema  string
	cleanup []string
	file    string
}

/**
* getEnv: Returns the environment variable key, or def when it is empty.
* @param key, def string
* @return string
**/
func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

/**
* getEnvInt: Returns the environment variable key as int, or def when it is empty or invalid.
* @param key string, def int
* @return int
**/
func getEnvInt(key string, def int) int {
	v, err := strconv.Atoi(os.Getenv(key))
	if err != nil {
		return def
	}
	return v
}

/**
* targets: Postgres uses the DB_* variables (the repository .env is loaded); Oracle uses ORACLE_*,
* with defaults for the local gvenzl/oracle-free container (user jsql, service FREEPDB1); MySQL uses
* MYSQL_*, with defaults for a local mysql:8.4 container (root, database jsql); SQL Server uses MSSQL_*,
* with defaults for a local mcr.microsoft.com/mssql/server:2022 container (sa, database jsql).
* @return []target
**/
func targets() []target {
	_ = godotenv.Load("../../../.env")
	pgHost := getEnv("DB_HOST", "localhost")
	pgName := getEnv("DB_NAME", "test")
	oraHost := getEnv("ORACLE_HOST", "localhost")
	oraService := getEnv("ORACLE_SERVICE", "FREEPDB1")
	oraUser := getEnv("ORACLE_USER", "jsql")
	sqliteFile := filepath.Join(os.TempDir(), "jsql_test.db")
	return []target{
		{
			name: "sqlite",
			params: jsql.ConnectParams{
				Driver: jsql.DriverSqlite,
				Host:   "local",
				Name:   sqliteFile,
				Connection: &jsql.SqliteConection{
					File:        sqliteFile,
					RecordLimit: 1000,
				},
				RecordLimit: 1000,
			},
			schema: "jsql_test",
			file:   sqliteFile,
		},
		{
			name: "postgres",
			params: jsql.ConnectParams{
				Driver: jsql.DriverPostgres,
				Host:   pgHost,
				Name:   pgName,
				Connection: &jsql.PgConection{
					Host:        pgHost,
					Port:        getEnvInt("DB_PORT", 5432),
					Database:    pgName,
					User:        getEnv("DB_USER", "test"),
					Password:    getEnv("DB_PASSWORD", "test"),
					Sslmode:     getEnv("DB_SSLMODE", "disable"),
					AppName:     "jsql_test",
					RecordLimit: 1000,
				},
				RecordLimit: 1000,
			},
			schema:  "jsql_test",
			cleanup: []string{`DROP SCHEMA IF EXISTS jsql_test CASCADE`},
		},
		{
			// Josefina through its Postgres protocol (JOSEFINA_*: by default the docker compose
			// cluster on 5433 with TLS). It does not drop schemas: each run uses a new one
			name: "josefina",
			params: jsql.ConnectParams{
				Driver: jsql.DriverJosefina,
				Host:   getEnv("JOSEFINA_HOST", "localhost"),
				Name:   getEnv("JOSEFINA_DATABASE", "josefina"),
				Connection: &jsql.PgConection{
					Host:        getEnv("JOSEFINA_HOST", "localhost"),
					Port:        getEnvInt("JOSEFINA_PORT", 5433),
					Database:    getEnv("JOSEFINA_DATABASE", "josefina"),
					User:        getEnv("JOSEFINA_USER", "admin"),
					Password:    getEnv("JOSEFINA_PASSWORD", "admin"),
					Sslmode:     getEnv("JOSEFINA_SSLMODE", "require"),
					AppName:     "jsql_test",
					RecordLimit: 1000,
				},
				RecordLimit: 1000,
			},
			schema: fmt.Sprintf("jsql_t%d", time.Now().UnixNano()%1000000000),
		},
		{
			name: "oracle",
			params: jsql.ConnectParams{
				Driver: jsql.DriverOracle,
				Host:   oraHost,
				Name:   oraService,
				Connection: &jsql.OracleConection{
					Host:        oraHost,
					Port:        getEnvInt("ORACLE_PORT", 1521),
					Username:    oraUser,
					Password:    getEnv("ORACLE_PASSWORD", "jsqlTest1"),
					ServiceName: oraService,
				},
				RecordLimit: 1000,
			},
			schema:  oraUser,
			cleanup: oracleDrops(oraUser, "transfers", "subscriptions", "clients", "plans", "budgets", "evaluates", "products", "legacy", "articles", "notext", "validated_phones", "validated"),
		},
		{
			name: "mysql",
			params: jsql.ConnectParams{
				Driver: jsql.DriverMysql,
				Host:   getEnv("MYSQL_HOST", "localhost"),
				Name:   getEnv("MYSQL_DATABASE", "jsql"),
				Connection: &jsql.MysqlConection{
					Host:     getEnv("MYSQL_HOST", "localhost"),
					Port:     getEnvInt("MYSQL_PORT", 3306),
					Database: getEnv("MYSQL_DATABASE", "jsql"),
					User:     getEnv("MYSQL_USER", "root"),
					Password: getEnv("MYSQL_PASSWORD", "jsqlTest1"),
				},
				RecordLimit: 1000,
			},
			schema:  "jsql_test",
			cleanup: []string{mysqlDropSchema("jsql_test")},
		},
		{
			name: "mssql",
			params: jsql.ConnectParams{
				Driver: jsql.DriverMssql,
				Host:   getEnv("MSSQL_HOST", "localhost"),
				Name:   getEnv("MSSQL_DATABASE", "jsql"),
				Connection: &jsql.MssqlConection{
					Host:     getEnv("MSSQL_HOST", "localhost"),
					Port:     getEnvInt("MSSQL_PORT", 1433),
					Database: getEnv("MSSQL_DATABASE", "jsql"),
					User:     getEnv("MSSQL_USER", "sa"),
					Password: getEnv("MSSQL_PASSWORD", "jsqlTest1!"),
				},
				RecordLimit: 1000,
			},
			schema:  "jsql_test",
			cleanup: []string{mssqlDropSchema("jsql_test")},
		},
	}
}

/**
* mssqlDropSchema: Returns a SQL Server batch that drops the foreign keys and tables of a schema and then
* the schema (DROP SCHEMA needs it empty).
* @param schema string
* @return string
**/
func mssqlDropSchema(schema string) string {
	return fmt.Sprintf(`DECLARE @sql NVARCHAR(MAX) = N'';
SELECT @sql += N'ALTER TABLE ' + QUOTENAME(s.name) + N'.' + QUOTENAME(t.name) + N' DROP CONSTRAINT ' + QUOTENAME(f.name) + N';'
  FROM sys.foreign_keys f JOIN sys.tables t ON f.parent_object_id = t.object_id JOIN sys.schemas s ON t.schema_id = s.schema_id WHERE s.name = N'%[1]s';
SELECT @sql += N'DROP TABLE ' + QUOTENAME(s.name) + N'.' + QUOTENAME(t.name) + N';'
  FROM sys.tables t JOIN sys.schemas s ON t.schema_id = s.schema_id WHERE s.name = N'%[1]s';
EXEC(@sql);
IF SCHEMA_ID(N'%[1]s') IS NOT NULL EXEC(N'DROP SCHEMA [%[1]s]');`, schema)
}

/**
* oracleDrops: Returns one DROP TABLE block per table (schema_table), ignoring tables that do not exist.
* @param schema string, tables ...string
* @return []string
**/
func oracleDrops(schema string, tables ...string) []string {
	result := make([]string, len(tables))
	for i, table := range tables {
		result[i] = fmt.Sprintf(`BEGIN EXECUTE IMMEDIATE 'DROP TABLE "%s_%s" CASCADE CONSTRAINTS'; EXCEPTION WHEN OTHERS THEN NULL; END;`, schema, table)
	}
	return result
}

/**
* mysqlDropSchema: Returns a MySQL batch that drops every table of a schema (the schema_* tables of the
* connection database), with foreign key checks off so the order does not matter.
* @param schema string
* @return string
**/
func mysqlDropSchema(schema string) string {
	return fmt.Sprintf(`SET FOREIGN_KEY_CHECKS = 0;
SET @tables = (SELECT GROUP_CONCAT(CONCAT('`+"`"+`', table_name, '`+"`"+`')) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name LIKE '%s\\_%%');
SET @stmt = IF(@tables IS NULL, 'SELECT 1', CONCAT('DROP TABLE ', @tables));
PREPARE drop_stmt FROM @stmt;
EXECUTE drop_stmt;
DEALLOCATE PREPARE drop_stmt;
SET FOREIGN_KEY_CHECKS = 1;`, schema)
}

/**
* connect: Opens the target database with a clean slate (the SQLite file is recreated and the test
* tables dropped) and registers the cleanup; the subtest is skipped when the database is not available.
* @param t *testing.T, tg target
* @return *jsql.DB
**/
func connect(t *testing.T, tg target) *jsql.DB {
	t.Helper()
	if tg.file != "" {
		removeFile(tg.file)
		t.Cleanup(func() { removeFile(tg.file) })
	}
	db, err := jsql.ConnectTo(tg.params)
	if err != nil {
		t.Skipf("%s not available: %v", tg.name, err)
	}
	drop := func() {
		for _, stmt := range tg.cleanup {
			db.Sql(stmt)
		}
	}
	drop()
	t.Cleanup(func() {
		drop()
		db.Close()
	})
	return db
}

/**
* removeFile: Deletes a SQLite database file together with its WAL and shared-memory files.
* @param path string
**/
func removeFile(path string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(path + suffix)
	}
}

/**
* loadFixture: Reads test.json as et.Json.
* @param t *testing.T
* @return et.Json
**/
func loadFixture(t *testing.T) et.Json {
	t.Helper()
	bt, err := os.ReadFile("test.json")
	if err != nil {
		t.Fatal(err)
	}
	var result et.Json
	if err := json.Unmarshal(bt, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

/**
* normalize: Round-trips v through JSON so values of different Go types compare by content.
* When dropNulls is true, null values are removed at every level.
* @param v any, dropNulls bool
* @return any
**/
func normalize(v any, dropNulls bool) any {
	bt, _ := json.Marshal(v)
	var result any
	_ = json.Unmarshal(bt, &result)
	if dropNulls {
		result = stripNulls(result)
	}
	return result
}

/**
* stripNulls: Removes null values from maps, recursively.
* @param v any
* @return any
**/
func stripNulls(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if val == nil {
				delete(t, k)
				continue
			}
			t[k] = stripNulls(val)
		}
	case []any:
		for i, val := range t {
			t[i] = stripNulls(val)
		}
	}
	return v
}

/**
* assertFields: Checks that every key of expected has the same content in got.
* @param t *testing.T, label string, expected, got et.Json, dropNulls bool
**/
func assertFields(t *testing.T, label string, expected, got et.Json, dropNulls bool) {
	t.Helper()
	exp := normalize(expected, dropNulls).(map[string]any)
	res := normalize(got, dropNulls).(map[string]any)
	for k, want := range exp {
		if !reflect.DeepEqual(want, res[k]) {
			a, _ := json.Marshal(want)
			b, _ := json.Marshal(res[k])
			t.Errorf("%s: field %q\n  want: %.300s\n  got:  %.300s", label, k, a, b)
		}
	}
}

/**
* assertRows: Checks that got has the same rows, in order, with the same content as expected.
* @param t *testing.T, label string, expected, got []et.Json
**/
func assertRows(t *testing.T, label string, expected, got []et.Json) {
	t.Helper()
	exp := normalize(expected, false)
	res := normalize(got, false)
	if !reflect.DeepEqual(exp, res) {
		a, _ := json.Marshal(exp)
		b, _ := json.Marshal(res)
		t.Errorf("%s\n  want: %s\n  got:  %s", label, a, b)
	}
}

/**
* defineModel: Defines a model with the standard columns (id, status, dates, _source) plus the given
* KEY columns; any other value is stored in _source. With JSQL_DEBUG set, the model logs its SQL.
* @param t *testing.T, db *jsql.DB, schema, name string, columns ...string
* @return *jsql.Model
**/
func defineModel(t *testing.T, db *jsql.DB, schema, name string, columns ...string) *jsql.Model {
	t.Helper()
	model, err := db.DefineModel(schema, name, 1, "test")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("JSQL_DEBUG") != "" {
		model.Debug()
	}
	for _, column := range columns {
		model.DefineColumn(column, et.KEY, "")
	}
	if err := model.Init(); err != nil {
		t.Fatalf("init %s: %v", name, err)
	}
	return model
}

/**
* defineTransfers: Defines the transfers model: id/status/created_at/updated_at from DefineModel,
* kind/code/client_id as columns, and everything else (nested data, extended attributes) in _source.
* With JSQL_DEBUG set, the model logs every generated SQL statement (DDL, queries and commands).
* @param t *testing.T, db *jsql.DB, schema string
* @return *jsql.Model
**/
func defineTransfers(t *testing.T, db *jsql.DB, schema string) *jsql.Model {
	t.Helper()
	return defineModel(t, db, schema, "transfers", "kind", "code", "client_id")
}

/**
* TestInsertUpdate: Inserts test.json and updates columns and nested attributes, checking that the
* RETURNING data and a later read keep every value (quotes, backslashes, regex, nested objects).
**/
func TestInsertUpdate(t *testing.T) {
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)

			// Oracle's JSON_MERGEPATCH and SQL Server's JSON_MODIFY remove keys set to null, so nulls are ignored there.
			dropNulls := tg.name == "oracle" || tg.name == "mssql"
			model := defineTransfers(t, db, tg.schema)
			fixture := loadFixture(t)
			id := fixture.Str("id")

			inserted, err := model.Insert(fixture.Clone()).One()
			if err != nil {
				t.Fatal("insert:", err)
			}
			if !inserted.Ok {
				t.Fatal("insert returned no row")
			}
			assertFields(t, "insert", fixture, inserted.Result, false)

			read, err := model.Where(jsql.Eq("id", id)).One()
			if err != nil {
				t.Fatal("read after insert:", err)
			}
			assertFields(t, "read after insert", fixture, read.Result, false)

			// The inserted record can be queried by columns and by nested attributes of _source.
			found, err := model.Query(et.Json{
				"selects": []any{
					"id",
					"code",
					"data->transfer_address->municipality_name:municipality",
					"extendedAttributeValues->plan_comercial:plan",
					"step",
				},
				"where": []any{
					et.Json{"kind": et.Json{"eq": "transfers"}},
					et.Json{"and": et.Json{"data->transfer_address->stratum": et.Json{"eq": "4"}}},
					et.Json{"and": et.Json{"step": et.Json{"eq": 3}}},
				},
			}).All()
			if err != nil {
				t.Fatal("query:", err)
			}
			assertRows(t, "query inserted", []et.Json{{
				"id":           id,
				"code":         "00000009",
				"municipality": "PALMIRA",
				"plan":         "PLAN 200 MEGAS 2026 F",
				"step":         3,
			}}, found.Result)

			changes := et.Json{
				"status":                                "done",
				"code":                                  "00000010",
				"step":                                  4,
				"caption":                               `Traslado "urgente" de O'Brien`,
				"data->selected_service->status":        "inactivo",
				"data->transfer_address->stratum":       "5",
				"data->transfer_address->notes":         `C:\ruta\nueva`,
				"extendedAttributeValues->tipo_cliente": "INQUILINO",
			}
			updated, err := model.Update(changes).Where(jsql.Eq("id", id)).One()
			if err != nil {
				t.Fatal("update:", err)
			}

			expected := normalize(fixture, false).(map[string]any)
			expected["status"] = "done"
			expected["code"] = "00000010"
			expected["step"] = float64(4)
			expected["caption"] = `Traslado "urgente" de O'Brien`
			data := expected["data"].(map[string]any)
			data["selected_service"].(map[string]any)["status"] = "inactivo"
			address := data["transfer_address"].(map[string]any)
			address["stratum"] = "5"
			address["notes"] = `C:\ruta\nueva`
			expected["extendedAttributeValues"].(map[string]any)["tipo_cliente"] = "INQUILINO"

			assertFields(t, "update", expected, updated.Result, dropNulls)

			read, err = model.Where(jsql.Eq("id", id)).One()
			if err != nil {
				t.Fatal("read after update:", err)
			}
			assertFields(t, "read after update", expected, read.Result, dropNulls)

			if city := read.Result.Str("data", "selected_service", "address", "city"); city != "PALMIRA" {
				t.Errorf("nested sibling lost: data.selected_service.address.city = %q", city)
			}
			if lat := read.Result.Num("data", "transfer_address", "coordinates", "lat"); lat != 3.1234567 {
				t.Errorf("nested sibling lost: data.transfer_address.coordinates.lat = %v", lat)
			}
		})
	}
}

/**
* TestJoinGroupHaving: Uses three related tables (clients, plans and subscriptions) to query with
* JSON descriptors: a JOIN of the three, a GROUP BY with aggregates, and the same grouping filtered
* with HAVING. city and price are attributes stored in _source.
**/
func TestJoinGroupHaving(t *testing.T) {
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			clients := defineModel(t, db, tg.schema, "clients", "name")
			plans := defineModel(t, db, tg.schema, "plans", "name")
			subscriptions := defineModel(t, db, tg.schema, "subscriptions", "client_id", "plan_id")

			insert := func(model *jsql.Model, rows ...et.Json) {
				for _, row := range rows {
					if _, err := model.Insert(row).Exec(); err != nil {
						t.Fatalf("insert %s: %v", model.Name, err)
					}
				}
			}
			insert(clients,
				et.Json{"id": "c1", "name": "Ana", "city": "PALMIRA"},
				et.Json{"id": "c2", "name": "Luis", "city": "CALI"},
				et.Json{"id": "c3", "name": "Marta O'Neil", "city": "PALMIRA"},
			)
			insert(plans,
				et.Json{"id": "p1", "name": "PLAN 200", "price": 90000},
				et.Json{"id": "p2", "name": "PLAN 500", "price": 150000},
			)
			insert(subscriptions,
				et.Json{"id": "s1", "client_id": "c1", "plan_id": "p1"},
				et.Json{"id": "s2", "client_id": "c1", "plan_id": "p2"},
				et.Json{"id": "s3", "client_id": "c2", "plan_id": "p1"},
				et.Json{"id": "s4", "client_id": "c3", "plan_id": "p2"},
			)

			joins := []any{
				et.Json{"to": tg.schema + ".clients:C", "on": []any{et.Json{"A.client_id": et.Json{"eq": "C.id"}}}},
				et.Json{"to": tg.schema + ".plans:P", "on": []any{et.Json{"A.plan_id": et.Json{"eq": "P.id"}}}},
			}

			// JOIN: each subscription with its client and plan.
			joined, err := subscriptions.Query(et.Json{
				"selects": []any{"A.id", "C.name:client", "C.city:city", "P.name:plan", "P.price:price"},
				"join":    joins,
				"orders":  []any{et.Json{"A.id": true}},
			}).All()
			if err != nil {
				t.Fatal("join:", err)
			}
			assertRows(t, "join", []et.Json{
				{"id": "s1", "client": "Ana", "city": "PALMIRA", "plan": "PLAN 200", "price": 90000},
				{"id": "s2", "client": "Ana", "city": "PALMIRA", "plan": "PLAN 500", "price": 150000},
				{"id": "s3", "client": "Luis", "city": "CALI", "plan": "PLAN 200", "price": 90000},
				{"id": "s4", "client": "Marta O'Neil", "city": "PALMIRA", "plan": "PLAN 500", "price": 150000},
			}, joined.Result)

			// GROUP BY: subscriptions and amount per city.
			grouped, err := subscriptions.Query(et.Json{
				"selects": []any{"C.city:city", "count(A.id):total", "sum(P.price):amount"},
				"join":    joins,
				"groups":  []any{"C.city"},
				"orders":  []any{et.Json{"C.city": true}},
			}).All()
			if err != nil {
				t.Fatal("group by:", err)
			}
			assertRows(t, "group by", []et.Json{
				{"city": "CALI", "total": 1, "amount": 90000},
				{"city": "PALMIRA", "total": 3, "amount": 390000},
			}, grouped.Result)

			// HAVING: only the cities with more than one subscription.
			having, err := subscriptions.Query(et.Json{
				"selects": []any{"C.city:city", "count(A.id):total", "sum(P.price):amount"},
				"join":    joins,
				"groups":  []any{"C.city"},
				"havings": []any{et.Json{"count(A.id)": et.Json{"more": 1}}},
				"orders":  []any{et.Json{"C.city": true}},
			}).All()
			if err != nil {
				t.Fatal("having:", err)
			}
			assertRows(t, "having", []et.Json{
				{"city": "PALMIRA", "total": 3, "amount": 390000},
			}, having.Result)
		})
	}
}

/**
* TestAttribsAtRoot: Attributes without a column (ATTRIB) on every engine: insert, query by them and by a nested path,
* update a nested key without losing its siblings, select by path, hidden attributes and a strict model that drops
* them. In Josefina (jsql.AttribsAtRoot) they are stored at the root of the document and the document has no
* _source; in Postgres they stay inside _source (josefina spec §22, JOS-70/71).
**/
func TestAttribsAtRoot(t *testing.T) {
	for _, tg := range targets() {
		t.Run(tg.name, func(t *testing.T) {
			db := connect(t, tg)
			model, err := db.DefineModel(tg.schema, "attribs", 1, "test")
			if err != nil {
				t.Fatal(err)
			}
			model.DefineColumn("kind", et.KEY, "")
			model.DefineHidden("secret")
			if err := model.Init(); err != nil {
				t.Fatal(err)
			}

			doc := et.Json{
				"id":       "a1",
				"kind":     "item",
				"color":    "red",
				"lastName": "Pérez",
				"n":        5,
				"meta":     et.Json{"a": et.Json{"b": 1}},
				"secret":   "x",
			}
			if _, err := model.Insert(doc).One(); err != nil {
				t.Fatal("insert:", err)
			}
			if _, err := model.Insert(et.Json{"id": "a2", "kind": "item", "color": "blue", "n": 2}).One(); err != nil {
				t.Fatal("insert:", err)
			}

			read, err := model.Where(jsql.Eq("id", "a1")).One()
			if err != nil {
				t.Fatal("read:", err)
			}
			if read.Result.Str("lastName") != "Pérez" || read.Result.Int("n") != 5 || read.Result.Int("meta", "a", "b") != 1 {
				t.Errorf("read: %s", read.Result.ToString())
			}
			if _, ok := read.Result["secret"]; ok {
				t.Errorf("read: the hidden attribute came back: %s", read.Result.ToString())
			}

			found, err := model.Where(jsql.Eq("color", "red")).And(jsql.More("n", 3)).And(jsql.Eq("meta->a->b", 1)).All()
			if err != nil {
				t.Fatal("query:", err)
			}
			if found.Count != 1 || found.Result[0].Str("id") != "a1" {
				t.Errorf("query by attributes: %v", found.Result)
			}

			ordered, err := model.Where(jsql.Eq("kind", "item")).OrderBy("n", true).All()
			if err != nil {
				t.Fatal("order:", err)
			}
			if ordered.Count != 2 || ordered.Result[0].Str("id") != "a2" {
				t.Errorf("order by attribute: %v", ordered.Result)
			}

			updated, err := model.Update(et.Json{"color": "green", "meta->a->c": 2}).Where(jsql.Eq("id", "a1")).One()
			if err != nil {
				t.Fatal("update:", err)
			}
			if updated.Result.Str("color") != "green" || updated.Result.Int("meta", "a", "b") != 1 || updated.Result.Int("meta", "a", "c") != 2 {
				t.Errorf("update: %s", updated.Result.ToString())
			}

			selected, err := model.Where(jsql.Eq("id", "a1")).Select("lastName", "meta->a->c:c").One()
			if err != nil {
				t.Fatal("select:", err)
			}
			if selected.Result.Str("lastName") != "Pérez" || selected.Result.Int("c") != 2 {
				t.Errorf("select by path: %s", selected.Result.ToString())
			}

			// Where the attributes are stored
			switch tg.name {
			case "josefina":
				raw, err := db.Sql(fmt.Sprintf("SELECT to_jsonb(A) AS result FROM %s AS A WHERE A.id = 'a1'", model.Table))
				if err != nil {
					t.Fatal("raw:", err)
				}
				first, _ := raw.First()
				stored := first.Result
				if _, ok := stored[jsql.SOURCE]; ok || stored.Str("color") != "green" || stored.Str("lastName") != "Pérez" {
					t.Errorf("josefina keeps the attributes at the root without %s: %s", jsql.SOURCE, stored.ToString())
				}
			case "postgres":
				raw, err := db.Sql(fmt.Sprintf("SELECT %s AS result FROM %s WHERE id = 'a1'", jsql.SOURCE, model.Table))
				if err != nil {
					t.Fatal("raw:", err)
				}
				first, _ := raw.First()
				if stored := first.Result; stored.Str("color") != "green" {
					t.Errorf("postgres keeps the attributes in %s: %s", jsql.SOURCE, stored.ToString())
				}
			}

			// A strict model drops what is not a column
			strict, err := db.DefineModel(tg.schema, "attribs_strict", 1, "test")
			if err != nil {
				t.Fatal(err)
			}
			strict.DefineColumn("kind", et.KEY, "")
			strict.Stricted()
			if err := strict.Init(); err != nil {
				t.Fatal(err)
			}
			if _, err := strict.Insert(et.Json{"id": "s1", "kind": "item", "extra": "x"}).One(); err != nil {
				t.Fatal("strict insert:", err)
			}
			kept, err := strict.Where(jsql.Eq("id", "s1")).One()
			if err != nil {
				t.Fatal("strict read:", err)
			}
			if _, ok := kept.Result["extra"]; ok || kept.Result.Str("kind") != "item" {
				t.Errorf("strict model: %s", kept.Result.ToString())
			}
		})
	}
}
