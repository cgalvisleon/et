package entity

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	_ "github.com/cgalvisleon/et/jsql/drivers/sqlite"
)

const recordsDefinition = `{
	"kind": {"field": "kind", "value": "lead"},
	"attributes": [
		{"name": "name", "type_data": "text", "label": "Nombre", "required": true},
		{"name": "email", "type_data": "text", "unique": true},
		{"name": "age", "type_data": "int"},
		{"name": "document", "type_data": "text", "editable": false},
		{"name": "note", "type_data": "text", "visible": false},
		{"name": "pin", "type_data": "text"},
		{"name": "due", "type_data": "datetime"}
	],
	"conditions": [
		{"name": "mayor", "on": ["create", "update"], "where": [{"age": {"more_eq": 18}}], "message": "Debe ser mayor de edad"},
		{"name": "vence", "on": ["create"], "where": [{"due": {"null": true}}, {"or": {"due": {"more": "2025-01-31"}}}], "message": "Ya venció"}
	],
	"states": {"field": "status", "initial": "pendiente", "values": ["pendiente", "ganado"]},
	"search": ["name", "email"]
}`

/**
* testRecords: Los registros de una entidad en una base sqlite temporal, con los cambios avisados
* @param t *testing.T, definition string
* @return *Records, *[]Change
**/
func testRecords(t *testing.T, definition string) (*Records, *[]Change) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "entity.db")
	db, err := jsql.ConnectTo(jsql.ConnectParams{
		Driver: jsql.DriverSqlite, Host: "local", Name: file, RecordLimit: 1000,
		Connection: &jsql.SqliteConection{File: file, RecordLimit: 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	text := func(name string) jsql.Column {
		return jsql.Column{Name: name, TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""}
	}
	table, err := db.Define(jsql.Define{
		Schema: "ventas", Name: "customers", SourceField: jsql.SOURCE,
		Columns: []jsql.Column{
			{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
			{Name: "created_at", TypeColumn: jsql.COLUMN, TypeData: et.DATETIME, Default: ""},
			text("kind"), text("status"), text("name"), text("pin"),
		},
		PrimaryKeys: []jsql.DefIndex{{Name: "id"}},
		Hiddens:     []string{"pin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := table.Init(); err != nil {
		t.Fatal(err)
	}
	history, err := DefineHistory(db, "ventas", "entity_history")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := et.ToJson(definition)
	if err != nil {
		t.Fatal(err)
	}
	item, err := New("lead", "1.0.0", parsed, ModelOf(table.ToJson()))
	if err != nil {
		t.Fatal(err)
	}
	changes := &[]Change{}
	records, err := item.Open(table, Options{History: history, OnChange: func(change Change) { *changes = append(*changes, change) }})
	if err != nil {
		t.Fatal(err)
	}

	return records, changes
}

/**
* rulesOf: Las reglas que incumple un error, como campo:regla
* @param err error
* @return string
**/
func rulesOf(err error) string {
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		return ""
	}
	result := []string{}
	for _, failure := range invalid.Failures {
		result = append(result, failure.Field+":"+failure.Rule)
	}

	return strings.Join(result, " ")
}

/**
* TestRecordsLifecycle: Crear, cambiar y borrar un registro, con su histórico y sus avisos
* @param t *testing.T
**/
func TestRecordsLifecycle(t *testing.T) {
	records, changes := testRecords(t, recordsDefinition)
	actor := Actor{UserId: "u1", Reason: "prueba"}
	created, err := records.Create(et.Json{"id": "c1", "name": "Ana", "email": "ana@x.co", "age": "20", "document": "9", "note": "n", "pin": "123", "due": "2025-02-01"}, actor)
	if err != nil {
		t.Fatal(err)
	}
	row := created.Result
	if row.Str("kind") != "lead" || row.Str("status") != "pendiente" || row.Int("age") != 20 || row.Str("document") != "9" {
		t.Fatalf("created %v", row)
	}
	for _, name := range []string{"pin", "note", jsql.SOURCE} {
		if _, ok := row[name]; ok {
			t.Fatalf("%s must not be returned: %v", name, row)
		}
	}

	// El registro devuelto se puede mandar entero: solo cuenta lo distinto
	row["name"] = "Ana María"
	updated, err := records.Update("c1", row, actor)
	if err != nil || updated.Result.Str("name") != "Ana María" || updated.Result.Str("email") != "ana@x.co" {
		t.Fatalf("updated %v %v", updated, err)
	}
	if _, err := records.Update("c1", updated.Result, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Update("c1", et.Json{"pin": "456", "note": "otra"}, actor); err != nil {
		t.Fatal(err)
	}
	if current, err := records.Current("c1"); err != nil || current.Str("pin") != "456" {
		t.Fatalf("hidden %v %v", current, err)
	}

	history, err := records.History("c1", 1, 10)
	if err != nil || history.All != 3 {
		t.Fatalf("history %v %v", history, err)
	}
	if text := history.ToString(); strings.Contains(text, "456") || strings.Contains(text, "otra") {
		t.Fatalf("the history shows hidden values: %s", text)
	}
	change := history.Result[1].Json("changes").Json("name")
	if change.Str("old") != "Ana" || change.Str("new") != "Ana María" || history.Result[1].Str("reason") != "prueba" {
		t.Fatalf("change %v", history.Result[1])
	}
	stored, err := records.opts.History.Where(jsql.Eq("record_id", "c1")).All()
	if err != nil || strings.Contains(stored.ToString(), "456") {
		t.Fatalf("the hidden value is stored: %v %v", stored, err)
	}

	if _, err := records.Delete("c1", actor); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Get("c1"); err == nil || err.Error() != MSG_RECORD_NOT_FOUND {
		t.Fatalf("get after delete: %v", err)
	}
	if history, err := records.History("c1", 1, 10); err != nil || history.All != 4 || history.Result[0].Str("action") != ActionDelete {
		t.Fatalf("history after delete %v %v", history, err)
	}
	actions := []string{}
	for _, change := range *changes {
		actions = append(actions, change.Action)
	}
	if !slices.Equal(actions, []string{ActionCreate, ActionUpdate, ActionUpdate, ActionDelete}) {
		t.Fatalf("actions %v", actions)
	}
}

/**
* TestRecordsRules: Cada regla que no se cumple, y nada queda guardado
* @param t *testing.T
**/
func TestRecordsRules(t *testing.T) {
	records, changes := testRecords(t, recordsDefinition)
	if _, err := records.Create(et.Json{"id": "c1", "name": "Ana", "email": "ana@x.co", "age": 20, "document": "9"}, Actor{}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id   string
		data et.Json
		want string
	}{
		{"", et.Json{}, "name:required mayor:condition"},
		{"", et.Json{"name": " ", "age": 20}, "name:required"},
		{"", et.Json{"name": "B", "age": 17}, "mayor:condition"},
		{"", et.Json{"name": "B", "age": 18.5}, "age:type mayor:condition"},
		{"", et.Json{"name": "B", "age": 20, "phone": "1"}, "phone:unknown"},
		{"", et.Json{"name": "B", "age": 20, "kind": "customer", "status": "ganado"}, "kind:kind status:state"},
		{"", et.Json{"name": "B", "age": 20, "due": "2025-01-30"}, "vence:condition"},
		{"", et.Json{"name": "B", "age": 20, "due": "mañana"}, "due:type"},
		{"", et.Json{"name": "B", "age": 20, "email": "ana@x.co"}, "email:unique"},
		{"c1", et.Json{"status": "ganado"}, "status:state"},
		{"c1", et.Json{"document": "10"}, "document:editable"},
		{"c1", et.Json{"name": nil}, "name:required"},
		{"c1", et.Json{"age": 3}, "mayor:condition"},
	}
	for _, item := range cases {
		var err error
		if item.id == "" {
			_, err = records.Create(item.data, Actor{})
		} else {
			_, err = records.Update(item.id, item.data, Actor{})
		}
		if got := rulesOf(err); got != item.want {
			t.Errorf("%v: got %q (%v), want %q", item.data, got, err, item.want)
		}
	}
	if _, err := records.Create(et.Json{"id": "c1", "name": "B", "age": 20}, Actor{}); err == nil || err.Error() != MSG_RECORD_EXISTS {
		t.Fatalf("same id: %v", err)
	}
	if list, err := records.Query(et.Json{}); err != nil || list.All != 1 || len(*changes) != 1 {
		t.Fatalf("list %v %v %v", list, err, *changes)
	}
}

/**
* TestRecordsQuery: Una consulta solo ve los registros de su entidad y los campos que devuelve
* @param t *testing.T
**/
func TestRecordsQuery(t *testing.T) {
	records, _ := testRecords(t, recordsDefinition)
	for i, name := range []string{"Ana", "Beto", "Carla"} {
		if _, err := records.Create(et.Json{"id": "c" + name, "name": name, "age": 20 + i, "email": strings.ToLower(name) + "@x.co", "pin": "9"}, Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := records.table.Insert(et.Json{"id": "other", "kind": "customer", "name": "Ana Otra", "age": 50}).Exec(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		query et.Json
		want  string
	}{
		{"todos", et.Json{"orders": []any{et.Json{"field": "name", "desc": true}}}, "Carla Beto Ana"},
		{"where", et.Json{"wheres": []any{et.Json{"name": et.Json{"eq": "Beto"}}}}, "Beto"},
		{"atributo", et.Json{"wheres": []any{et.Json{"age": et.Json{"more": 20}}}, "orders": []any{et.Json{"field": "name"}}}, "Beto Carla"},
		{"or", et.Json{"wheres": []any{et.Json{"name": et.Json{"eq": "Beto"}}, et.Json{"or": et.Json{"age": et.Json{"eq": 50}}}}}, "Beto"},
		{"búsqueda", et.Json{"search": "ANA"}, "Ana"},
		{"búsqueda y or", et.Json{"search": "x.co", "wheres": []any{et.Json{"name": et.Json{"eq": "Ana"}}, et.Json{"or": et.Json{"name": et.Json{"eq": "Carla"}}}}, "orders": []any{et.Json{"field": "name"}}}, "Ana Carla"},
	}
	for _, item := range cases {
		list, err := records.Query(item.query)
		got := []string{}
		for _, row := range list.Result {
			got = append(got, row.Str("name"))
		}
		if err != nil || strings.Join(got, " ") != item.want || list.All != len(got) {
			t.Errorf("%s: got %v of %d (%v), want %s", item.name, got, list.All, err, item.want)
		}
	}
	page, err := records.Query(et.Json{"page": 2, "limit": 2, "orders": []any{et.Json{"field": "name"}}})
	if err != nil || page.All != 3 || len(page.Result) != 1 || page.Result[0].Str("name") != "Carla" {
		t.Fatalf("page %v %v", page, err)
	}

	for name, query := range map[string]et.Json{
		"oculto":     {"wheres": []any{et.Json{"pin": et.Json{"eq": "9"}}}},
		"no visible": {"wheres": []any{et.Json{"note": et.Json{"eq": "9"}}}},
		"referencia": {"wheres": []any{et.Json{"name": et.Json{"eq": et.Json{"field": "pin"}}}}},
		"operador":   {"wheres": []any{et.Json{"name": et.Json{"nada": "9"}}}},
		"orden":      {"orders": []any{et.Json{"field": "pin"}}},
		"forma":      {"wheres": "x"},
	} {
		if _, err := records.Query(query); err == nil {
			t.Errorf("%s: without error", name)
		}
	}
	if _, err := records.Get("other"); err == nil {
		t.Fatal("a record of another entity")
	}
	if _, err := records.Update("other", et.Json{"name": "x"}, Actor{}); err == nil {
		t.Fatal("update of another entity")
	}
	if _, err := records.Delete("other", Actor{}); err == nil {
		t.Fatal("delete of another entity")
	}
	if _, err := records.History("other", 1, 10); err == nil {
		t.Fatal("history of another entity")
	}
}

/**
* TestRecordsUniqueAtOnce: Dos altas a la vez no repiten un valor único
* @param t *testing.T
**/
func TestRecordsUniqueAtOnce(t *testing.T) {
	records, _ := testRecords(t, recordsDefinition)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			records.Create(et.Json{"name": "Ana", "age": 20, "email": "ana@x.co"}, Actor{})
		})
	}
	wait.Wait()
	if list, err := records.Query(et.Json{}); err != nil || list.All != 1 {
		t.Fatalf("list %v %v", list.All, err)
	}
}

/**
* TestRecordsOpen: Sin histórico no se guarda, y una tabla sin los campos de la entidad no se abre
* @param t *testing.T
**/
func TestRecordsOpen(t *testing.T) {
	records, _ := testRecords(t, `{"attributes": [{"name": "name", "type_data": "text"}], "history": false}`)
	if _, err := records.Create(et.Json{"id": "c1", "name": "Ana"}, Actor{}); err != nil {
		t.Fatal(err)
	}
	if count, err := records.opts.History.Count(); err != nil || count != 0 {
		t.Fatalf("history %d %v", count, err)
	}
	strict, err := records.table.Db().Define(jsql.Define{
		Schema: "ventas", Name: "strict",
		Columns:     []jsql.Column{{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""}},
		PrimaryKeys: []jsql.DefIndex{{Name: "id"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := et.ToJson(`{"attributes": [{"name": "phone", "type_data": "text"}]}`)
	item, err := New("x", "1.0.0", definition, Model{Columns: map[string]string{"id": "key"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := item.Open(strict, Options{}); err == nil {
		t.Fatal("a table without the field")
	}
	if _, err := New("x", "1.0.0", et.Json{"search": []any{"nada"}}, Model{}); err == nil {
		t.Fatal("an invalid definition")
	}
}

const behaviorsDefinition = `{
	"kind": {"field": "kind", "value": "lead"},
	"attributes": [
		{"name": "name", "type_data": "text", "required": true},
		{"name": "email", "type_data": "text", "unique": true},
		{"name": "document", "type_data": "text", "editable": false},
		{"name": "amount", "type_data": "int"},
		{"name": "note", "type_data": "text"}
	],
	"conditions": [{"name": "monto", "on": ["update"], "where": [{"amount": {"null": true}}, {"or": {"amount": {"more": 0}}}], "message": "El monto debe ser positivo"}],
	"states": {"field": "status", "initial": "pendiente", "values": ["pendiente", "ganado", "perdido"]},
	"behaviors": [
		{"name": "ganar", "label": "Ganar", "from": ["pendiente"], "to": "ganado", "roles": ["role:ventas"], "flow": "lead:ganado",
			"set": {"amount": "{{amount}}", "document": "{{doc}}", "note": "por {{reason}}"},
			"params": [{"name": "amount", "type": "number", "required": true}, {"name": "doc", "type": "text"}, {"name": "reason", "type": "text", "required": true}]},
		{"name": "promover", "from": ["ganado"], "to": "", "set": {"kind": "customer"}},
		{"name": "avisar", "flow": "lead:aviso"}
	]
}`

/**
* TestRecordsDo: Un comportamiento cambia el estado y los campos, solo desde sus estados y con su rol
* @param t *testing.T
**/
func TestRecordsDo(t *testing.T) {
	records, changes := testRecords(t, behaviorsDefinition)
	for _, id := range []string{"c1", "c2"} {
		if _, err := records.Create(et.Json{"id": id, "name": id, "email": id + "@x.co"}, Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	sales := Actor{UserId: "u1", RoleId: "role:ventas"}
	good := et.Json{"amount": "5", "doc": "9", "reason": "compró"}
	if _, err := records.Do("c1", "ganar", good, Actor{RoleId: "rx"}); err == nil || err.Error() != MSG_BEHAVIOR_FORBIDDEN {
		t.Fatalf("role: %v", err)
	}
	// Sin un usuario detrás no se revisa el rol, pero sí las reglas
	if _, err := records.Do("c1", "ganar", et.Json{"amount": "x"}, Actor{System: true}); err == nil || err.Error() == MSG_BEHAVIOR_FORBIDDEN {
		t.Fatalf("system: %v", err)
	}
	if _, err := records.Do("c1", "nada", nil, sales); err == nil || err.Error() != MSG_BEHAVIOR_NOT_FOUND {
		t.Fatalf("name: %v", err)
	}
	for want, params := range map[string]et.Json{
		"amount:param reason:param": {},
		"amount:param":              {"amount": "x", "reason": "r"},
		"other:param":               {"amount": 5, "reason": "r", "other": 1},
		"monto:condition":           {"amount": -1, "reason": "r"},
		"amount:type":               {"amount": 1.5, "reason": "r"},
	} {
		if _, err := records.Do("c1", "ganar", params, sales); rulesOf(err) != want {
			t.Errorf("%v: got %q (%v), want %q", params, rulesOf(err), err, want)
		}
	}
	if _, err := records.Do("c1", "promover", nil, Actor{}); rulesOf(err) != "status:state" {
		t.Fatalf("from: %v", err)
	}

	done, err := records.Do("c1", "ganar", good, sales)
	if err != nil {
		t.Fatal(err)
	}
	row := done.Result
	if row.Str("status") != "ganado" || row.Int("amount") != 5 || row.Str("document") != "9" || row.Str("note") != "por compró" {
		t.Fatalf("done %v", row)
	}
	if _, err := records.Do("c1", "ganar", good, sales); rulesOf(err) != "status:state" {
		t.Fatalf("twice: %v", err)
	}
	history, err := records.History("c1", 1, 1)
	if err != nil || history.Result[0].Str("action") != "do:ganar" || history.Result[0].Str("reason") != "compró" {
		t.Fatalf("history %v %v", history, err)
	}
	last := (*changes)[len(*changes)-1]
	if last.Action != ActionDo || last.Behavior != "ganar" || !slices.Contains(last.Fields, "status") {
		t.Fatalf("change %v", last)
	}
	if records.entity.Flow("ganar") != "lead:ganado" || records.entity.Flow("promover") != "" {
		t.Fatal("flow")
	}
	if done, err := records.Do("c1", "avisar", nil, Actor{}); err != nil || done.Result.Str("status") != "ganado" {
		t.Fatalf("without changes: %v %v", done, err)
	}

	// Pasa a otra entidad: lo único se revisa entre los de la otra
	if _, err := records.table.Insert(et.Json{"id": "x1", "kind": "customer", "name": "X", "email": "c1@x.co"}).Exec(); err != nil {
		t.Fatal(err)
	}
	if _, err := records.Do("c1", "promover", nil, Actor{}); rulesOf(err) != "email:unique" {
		t.Fatalf("unique: %v", err)
	}
	if _, err := records.table.Delete().Where(jsql.Eq("id", "x1")).Exec(); err != nil {
		t.Fatal(err)
	}
	if done, err := records.Do("c1", "promover", nil, Actor{}); err != nil || done.Result.Str("kind") != "customer" {
		t.Fatalf("promote: %v %v", done, err)
	}
	if _, err := records.Get("c1"); err == nil {
		t.Fatal("it is no longer of the entity")
	}

	// Dos a la vez: solo uno lo hace
	var wait sync.WaitGroup
	var ok atomic.Int32
	for range 6 {
		wait.Go(func() {
			if _, err := records.Do("c2", "ganar", good, sales); err == nil {
				ok.Add(1)
			}
		})
	}
	wait.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d at once", ok.Load())
	}
}

/**
* TestBehaviorValues: El valor de un campo usa parámetros declarados o es del tipo del campo
* @param t *testing.T
**/
func TestBehaviorValues(t *testing.T) {
	for set, want := range map[string]string{
		`{"age": "{{nada}}"}`: "{{nada}}", `{"age": "x"}`: "age", `{"age": "{{n}}"}`: "", `{"age": "3"}`: "",
	} {
		definition, err := et.ToJson(`{"attributes": [{"name": "age", "type_data": "int"}], "behaviors": [{"name": "a", "set": ` + set + `, "params": [{"name": "n", "type": "number"}]}]}`)
		if err != nil {
			t.Fatal(err)
		}
		definition, _ = Normalize(definition)
		errs := strings.Join(Validate(definition, Model{Columns: map[string]string{"id": "key"}}).Errors, "; ")
		if (want == "") != (errs == "") || !strings.Contains(errs, want) {
			t.Errorf("%s: %q", set, errs)
		}
	}
}
