package entity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

/**
* stage5Definition: Una entidad con calculados, vencimiento y procesos
* @param url string
* @return string
**/
func stage5Definition(url string) string {
	return `{
	"kind": {"field": "kind", "value": "lead"},
	"attributes": [{"name": "name", "type_data": "text"}, {"name": "pin", "type_data": "text"}],
	"states": {"field": "status", "initial": "abierto", "values": ["abierto", "vencido", "ganado"]},
	"behaviors": [
		{"name": "vencer", "from": ["abierto"], "to": "vencido", "flow": "x", "roles": ["r1"]},
		{"name": "ganar", "from": ["abierto"], "to": "ganado"}
	],
	"calculated": [
		{"name": "pagado", "type": "rollup", "model": "ventas.orders", "field": "customer_id", "agg": "sum", "of": "total",
		 "where": [{"state": {"eq": "a"}}, {"or": {"state": {"eq": "b"}}}]},
		{"name": "pedidos", "type": "rollup", "model": "ventas.orders", "field": "customer_id", "agg": "count"},
		{"name": "ultimo", "type": "rollup", "model": "ventas.orders", "field": "customer_id", "agg": "max", "of": "total"},
		{"name": "sin", "type": "rollup", "model": "ventas.nada", "field": "x", "agg": "count"},
		{"name": "puntaje", "type": "tag", "tag": {"url": "` + url + `/{{name}}", "headers": {"Authorization": "{{auth.Authorization}}"}, "result": "score"}},
		{"name": "caido", "type": "tag", "tag": {"url": "` + url + `/falla", "result": "score", "default": -1}},
		{"name": "ficha", "type": "template", "template": "Nombre: {{name|upper}}"}
	],
	"expiration": {"behavior": "vencer", "days": 3, "field": "created_at"},
	"processes": [
		{"name": "cotizar", "plugin": "form:quote", "roles": ["r1"], "from": ["abierto"], "params": {"cliente": "{{id}}", "n": "Sr. {{name}}"}},
		{"name": "ver", "plugin": "form:see"},
		{"name": "apagado", "plugin": "form:off", "enabled": false}
	]
}`
}

/**
* TestCalculated: Los rollups y las tags al leer, lo que falla y que no se escriben ni se filtran
* @param t *testing.T
**/
func TestCalculated(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/falla" {
			w.WriteHeader(500)
			return
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"score": "` + r.URL.Path + r.Header.Get("Authorization") + `"}`))
	}))
	defer server.Close()

	records, _ := testRecords(t, stage5Definition(server.URL))
	db := records.table.Db()
	orders, err := db.Define(jsql.Define{Schema: "ventas", Name: "orders", Columns: []jsql.Column{
		{Name: "id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""}, {Name: "customer_id", TypeColumn: jsql.COLUMN, TypeData: et.KEY, Default: ""},
		{Name: "total", TypeColumn: jsql.COLUMN, TypeData: et.INT, Default: 0}, {Name: "state", TypeColumn: jsql.COLUMN, TypeData: et.TEXT, Default: ""},
	}, PrimaryKeys: []jsql.DefIndex{{Name: "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := orders.Init(); err != nil {
		t.Fatal(err)
	}
	for _, row := range []et.Json{
		{"id": "1", "customer_id": "c1", "total": 10, "state": "a"}, {"id": "2", "customer_id": "c1", "total": 5, "state": "b"},
		{"id": "3", "customer_id": "c1", "total": 90, "state": "c"}, {"id": "4", "customer_id": "c2", "total": 7, "state": "b"},
	} {
		if _, err := orders.Insert(row).Exec(); err != nil {
			t.Fatal(err)
		}
	}
	records.opts.Auth = et.Json{"Authorization": "yo"}
	records.opts.Table = func(model string) (*jsql.Model, error) {
		schema, name, _ := strings.Cut(model, ".")
		return db.GetModel(schema, name)
	}

	created, err := records.Create(et.Json{"id": "c1", "name": "ana"}, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 || created.Result.Num("pagado") != 15 || created.Result.Num("pedidos") != 3 || created.Result.Num("ultimo") != 90 {
		t.Errorf("al crear: %v, consumos %d", created.Result.ToString(), calls)
	}
	if _, err := records.Create(et.Json{"id": "c3", "name": "eva"}, Actor{}); err != nil {
		t.Fatal(err)
	}
	item, err := records.Get("c1")
	if err != nil {
		t.Fatal(err)
	}
	errs := item.Result.Json("_errors")
	if item.Result["puntaje"] != "/anayo" || item.Result.Num("caido") != -1 || item.Result["sin"] != nil || errs["sin"] == nil || errs["caido"] == nil || errs["puntaje"] != nil {
		t.Errorf("get: %v", item.Result.ToString())
	}

	list, err := records.Query(et.Json{"orders": []any{et.Json{"field": "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Result) != 2 || list.Result[0].Num("pagado") != 15 || list.Result[1].Num("pagado") != 0 || list.Result[1]["ultimo"] != nil || calls != 1 {
		t.Errorf("lista: %v", list.Result)
	}
	if item.Result["ficha"] != "Nombre: ANA" || list.Result[0]["ficha"] != "Nombre: ANA" {
		t.Errorf("template: %v, %v", item.Result["ficha"], list.Result[0]["ficha"])
	}
	if _, ok := list.Result[0]["puntaje"]; ok {
		t.Error("una lista no consume las tags")
	}
	if _, err := records.Query(et.Json{"wheres": []any{et.Json{"pagado": et.Json{"more": 1}}}}); err == nil {
		t.Error("no se filtra por un calculado")
	}
	if _, err := records.Create(et.Json{"pagado": 3}, Actor{}); rulesOf(err) != "pagado:unknown" {
		t.Errorf("crear con un calculado: %v", err)
	}
	item.Result["name"] = "luz"
	if saved, err := records.Update("c1", item.Result, Actor{}); err != nil || saved.Result["name"] != "luz" {
		t.Errorf("devolver el registro entero: %v", err)
	}
}

/**
* TestExpiration: Vencen los registros viejos en sus estados de origen, una vez
* @param t *testing.T
**/
func TestExpiration(t *testing.T) {
	records, changes := testRecords(t, stage5Definition("http://localhost"))
	for _, id := range []string{"a", "b", "c", "d"} {
		if _, err := records.Create(et.Json{"id": id, "name": id}, Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().AddDate(0, 0, -4)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := records.table.Update(et.Json{"created_at": old}).Where(jsql.Eq("id", id)).Exec(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := records.Do("c", "ganar", nil, Actor{}); err != nil {
		t.Fatal(err)
	}
	if count, err := records.CountExpired(); err != nil || count != 2 {
		t.Fatalf("vencidos: %d %v", count, err)
	}
	ids, err := records.Expired("a", 10)
	if err != nil || strings.Join(ids, " ") != "b" {
		t.Errorf("después de a: %v %v", ids, err)
	}
	result, ok, err := records.Expire("a")
	if err != nil || !ok || result.Result["status"] != "vencido" {
		t.Errorf("vencer: %v %v %v", result.Result, ok, err)
	}
	for _, id := range []string{"a", "c", "d"} {
		if _, ok, err := records.Expire(id); ok || err != nil {
			t.Errorf("%s no vence: %v %v", id, ok, err)
		}
	}
	if last := (*changes)[len(*changes)-1]; last.Behavior != "vencer" || last.Id != "a" {
		t.Errorf("aviso: %v", last)
	}
	history, err := records.History("a", 1, 1)
	if err != nil || !strings.Contains(history.Result[0].Str("reason"), "3") {
		t.Errorf("motivo: %v %v", history.Result, err)
	}
}

/**
* TestProcesses: Los procesos por rol y estado, con sus parámetros
* @param t *testing.T
**/
func TestProcesses(t *testing.T) {
	records, _ := testRecords(t, stage5Definition("http://localhost"))
	if _, err := records.Create(et.Json{"id": "a", "name": "ana"}, Actor{}); err != nil {
		t.Fatal(err)
	}
	list, err := records.Processes("a", "r1")
	if err != nil || len(list) != 2 || list[0].Json("params").Str("cliente") != "a" || list[0].Json("params").Str("n") != "Sr. ana" {
		t.Errorf("r1: %v %v", list, err)
	}
	if list, _ := records.Processes("a", "r2"); len(list) != 1 || list[0]["name"] != "ver" {
		t.Errorf("r2: %v", list)
	}
	if _, err := records.Do("a", "ganar", nil, Actor{}); err != nil {
		t.Fatal(err)
	}
	if list, _ := records.Processes("a", "r1"); len(list) != 1 {
		t.Errorf("ganado: %v", list)
	}
}

/**
* TestValidateStage5: Los errores de calculados, vencimiento y procesos
* @param t *testing.T
**/
func TestValidateStage5(t *testing.T) {
	model := testModel()
	model.Related = map[string]Model{"v.o": {Columns: map[string]string{"c": "key", "t": "text", "n": "int", "h": "int"}, Hiddens: []string{"h"}}}
	base := `{"attributes": [{"name": "status", "type_data": "text"}, {"name": "due", "type_data": "datetime"}],
		"states": {"field": "status", "initial": "a", "values": ["a", "b"]},
		"behaviors": [{"name": "va", "from": ["a"], "to": "b"}, {"name": "queda", "from": ["a", "b"], "to": "b"},
			{"name": "pide", "from": ["a"], "to": "b", "params": [{"name": "x", "type": "text", "required": true}]}], `
	rollup := func(rest string) string { return `"calculated": [{"name": "k", "type": "rollup", ` + rest + `}]}` }
	for text, want := range map[string]string{
		rollup(`"model": "v.o", "field": "c", "agg": "sum", "of": "n"`):                                  "",
		rollup(`"model": "v.o", "field": "c", "agg": "sum", "of": "t"`):                                  MSG_CALC_NUMBER,
		rollup(`"model": "v.o", "field": "c", "agg": "max", "of": "h"`):                                  MSG_FIELD_HIDDEN,
		rollup(`"model": "v.o", "field": "zz", "agg": "count"`):                                          MSG_CALC_FIELD_UNKNOWN,
		rollup(`"model": "v.o", "field": "c); drop", "agg": "count"`):                                    MSG_CALC_FIELD,
		rollup(`"model": "v.o", "field": "c", "agg": "count", "where": [{"h": {"eq": 1}}]`):              MSG_FIELD_HIDDEN,
		rollup(`"model": "v.o", "field": "c", "agg": "count", "where": [{"n": {"eq": {"field": "h"}}}]`): MSG_CALC_WHERE_FIELD,
		rollup(`"model": "o", "field": "c", "agg": "count"`):                                             MSG_CALC_MODEL,
		rollup(`"model": "v.o", "field": "c", "agg": "nada"`):                                            MSG_CALC_AGG,
		rollup(`"model": "v.o", "field": "c", "agg": "count", "key": "secret"`):                          MSG_FIELD_HIDDEN,
		`"calculated": [{"name": "status", "type": "rollup"}]}`:                                          MSG_CALC_NAME,
		`"calculated": [{"name": "k", "type": "otro"}]}`:                                                 MSG_CALC_TYPE,
		`"calculated": [{"name": "k", "type": "template", "template": "Estado: {{status|upper}}"}]}`:     "",
		`"calculated": [{"name": "k", "type": "template"}]}`:                                             MSG_CALC_TEMPLATE,
		`"calculated": [{"name": "k", "type": "template", "template": "{{secret}}"}]}`:                   jsql.MSG_TEMPLATE_FIELD_NOT_FOUND,
		`"calculated": [{"name": "k", "type": "template", "template": "{{status|nada}}"}]}`:              jsql.MSG_TEMPLATE_FORMAT_UNKNOWN,
		`"calculated": [{"name": "k", "type": "tag"}]}`:                                                  MSG_MUST_BE_OBJECT,
		`"calculated": [{"name": "k", "type": "tag", "tag": {"url": "http://x/{{status}}"}}]}`:           "",
		`"calculated": [{"name": "k", "type": "tag", "tag": {"url": "http://x/{{secret}}"}}]}`:           jsql.MSG_TAG_FIELD_NOT_FOUND,
		`"expiration": {"behavior": "va", "days": 2, "field": "due"}}`:                                   "",
		`"expiration": {"behavior": "va", "days": 2}}`:                                                   MSG_FIELD_UNKNOWN,
		`"expiration": {"behavior": "va", "days": 2.5, "field": "due"}}`:                                 MSG_EXPIRE_DAYS,
		`"expiration": {"behavior": "va", "days": 2, "field": "status"}}`:                                MSG_EXPIRE_FIELD,
		`"expiration": {"behavior": "no", "days": 2, "field": "due"}}`:                                   MSG_EXPIRE_BEHAVIOR,
		`"expiration": {"behavior": "queda", "days": 2, "field": "due"}}`:                                MSG_EXPIRE_STATES,
		`"expiration": {"behavior": "pide", "days": 2, "field": "due"}}`:                                 MSG_EXPIRE_PARAMS,
		`"processes": [{"name": "p", "plugin": "x", "params": {"a": "{{status}}"}}]}`:                    "",
		`"processes": [{"name": "p"}]}`:                                                                  MSG_PROCESS_PLUGIN,
		`"processes": [{"name": "p", "plugin": "x", "from": ["z"]}]}`:                                    MSG_STATE_UNKNOWN,
		`"processes": [{"name": "p", "plugin": "x", "params": {"a": "{{secret}}"}}]}`:                    MSG_FIELD_HIDDEN,
	} {
		report := Validate(parse(t, base+text), model)
		got := strings.Join(report.Errors, "; ")
		if want == "" && got != "" || want != "" && (len(report.Errors) == 0 || !matches(want, report.Errors)) {
			t.Errorf("%s: %q, se esperaba %q", text, got, want)
		}
	}
}

/**
* matches: Si alguno de los errores sale de un mensaje
* @param format string, errs []string
* @return bool
**/
func matches(format string, errs []string) bool {
	parts := strings.FieldsFunc(strings.NewReplacer("%s", "\x00", "%q", "\x00", "%d", "\x00").Replace(format), func(r rune) bool { return r == 0 })
	for _, text := range errs {
		ok := true
		for _, part := range parts {
			ok = ok && strings.Contains(text, part)
		}
		if ok {
			return true
		}
	}

	return false
}
