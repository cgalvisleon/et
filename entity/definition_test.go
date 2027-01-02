package entity

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cgalvisleon/et/et"
)

const leadDefinition = `{
  "kind": {"field": "kind", "value": "lead"},
  "attributes": [
    {"name": "name", "type_data": "text", "required": true},
    {"name": "email", "type_data": "text", "label": "Correo", "required": true, "unique": true},
    {"name": "age", "type_data": "int"},
    {"name": "status", "type_data": "text"}
  ],
  "conditions": [
    {"name": "mayor_de_edad", "on": ["create", "update"], "where": [{"age": {"more_eq": 18}}, {"or": {"email": {"like": "%@x.co"}}}], "message": "Debe ser mayor de edad"}
  ],
  "states": {"field": "status", "initial": "pendiente", "values": ["ganado", "pendiente"]},
  "behaviors": [
    {"name": "ganar", "from": ["pendiente"], "to": "ganado", "set": {"kind": "customer"},
     "params": [{"name": "reason", "type": "text", "required": true}], "roles": ["role:ventas"], "flow": "lead:ganado"}
  ],
  "search": ["name", "email"],
  "view": ["name", "email", "status"]
}`

/**
* testModel: Un modelo con las columnas id, kind, name y secret (oculta)
* @return Model
**/
func testModel() Model {
	return ModelOf(et.Json{
		"source_field": "_source",
		"hiddens":      []any{"secret"},
		"columns": []any{
			et.Json{"name": "id", "type_column": "column", "type_data": "key"},
			et.Json{"name": "kind", "type_column": "column", "type_data": "text"},
			et.Json{"name": "name", "type_column": "column", "type_data": "text"},
			et.Json{"name": "secret", "type_column": "column", "type_data": "text"},
			et.Json{"name": "shape", "type_column": "column", "type_data": "geometry"},
			et.Json{"name": "price", "type_column": "column", "type_data": "float"},
			et.Json{"name": "total", "type_column": "rollup"},
		},
	})
}

/**
* parse: Una definición escrita en JSON, normalizada
* @param t *testing.T, text string
* @return et.Json
**/
func parse(t *testing.T, text string) et.Json {
	t.Helper()
	data := map[string]any{}
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		t.Fatal(err)
	}
	result, err := Normalize(data)
	if err != nil {
		t.Fatal(err)
	}

	return result
}

/**
* TestValidateOk: La definición de ejemplo pasa sin errores ni advertencias y queda con histórico
* @param t *testing.T
**/
func TestValidateOk(t *testing.T) {
	definition := parse(t, leadDefinition)
	report := Validate(definition, testModel())
	if len(report.Errors) > 0 || len(report.Warnings) > 0 {
		t.Fatalf("errors %v, warnings %v", report.Errors, report.Warnings)
	}
	if definition["history"] != true {
		t.Fatal("history must be on by default")
	}
	// El atributo de una llave puede llamarse como un campo del motor
	linked := Validate(parse(t, `{"attributes": [{"name": "code", "type_data": "text", "required": true, "link": "keys"}]}`), testModel())
	if len(linked.Errors) > 0 {
		t.Fatalf("linked %v", linked.Errors)
	}
}

/**
* TestCurrency: Una moneda se guarda como número: en una columna currency o float o como atributo, nunca en una de otro tipo
* @param t *testing.T
**/
func TestCurrency(t *testing.T) {
	good := Validate(parse(t, `{"attributes": [{"name": "price", "type_data": "currency", "currency": "COP"}, {"name": "cost", "type_data": "currency"}]}`), testModel())
	if len(good.Errors) > 0 {
		t.Fatalf("good %v", good.Errors)
	}
	model := testModel()
	model.Columns["price"] = Currency
	exact := Validate(parse(t, `{"attributes": [{"name": "price", "type_data": "currency"}]}`), model)
	if len(exact.Errors) > 0 {
		t.Fatalf("exact %v", exact.Errors)
	}
	bad := Validate(parse(t, `{"attributes": [{"name": "name", "type_data": "currency"}]}`), testModel())
	if len(bad.Errors) != 1 {
		t.Fatalf("bad %v", bad.Errors)
	}
	if value, ok := convert(Currency, "1500.5"); !ok || value != 1500.5 {
		t.Fatalf("convert %v %v", value, ok)
	}
	if _, ok := convert(Currency, "mil"); ok {
		t.Fatal("a text is not a currency")
	}
}

/**
* TestParamTypes: Cada tipo de parámetro se valida y convierte su valor, también los de antes
* @param t *testing.T
**/
func TestParamTypes(t *testing.T) {
	cases := map[string][2]any{
		"text": {"a", nil}, "int": {"3", "3.5"}, "float": {"3.5", "x"}, "number": {"3.5", "x"}, "bool": {"true", "x"}, "boolean": {"true", "x"},
		"date": {"2026-12-30", "ayer"}, "datetime": {"2026-12-30T10:00:00Z", "ayer"}, "json": {`{"a": 1}`, "x"}, "array": {"[1]", "x"},
	}
	for _, kind := range ParamTypes {
		report := Validate(parse(t, `{"attributes": [{"name": "age", "type_data": "int"}], "behaviors": [{"name": "a", "flow": "x", "params": [{"name": "n", "type": "`+kind+`"}]}]}`), testModel())
		if len(report.Errors) > 0 {
			t.Errorf("%s: %v", kind, report.Errors)
		}
		values, ok := cases[kind]
		if !ok {
			t.Errorf("%s: sin caso", kind)
			continue
		}
		item := behavior{params: []et.Json{{"name": "n", "type": kind}}}
		if _, failures := paramsOf(item, et.Json{"n": values[0]}); len(failures) > 0 {
			t.Errorf("%s %v: %v", kind, values[0], failures)
		}
		if values[1] == nil {
			continue
		}
		if _, failures := paramsOf(item, et.Json{"n": values[1]}); len(failures) == 0 {
			t.Errorf("%s %v: tenía que fallar", kind, values[1])
		}
	}
}

/**
* TestNormalize: Solo vale un objeto; un discriminador o unos estados vacíos se quitan
* @param t *testing.T
**/
func TestNormalize(t *testing.T) {
	if _, err := Normalize([]any{}); err == nil {
		t.Fatal("a list is not a definition")
	}
	result, err := Normalize(map[string]any{"kind": map[string]any{}, "states": map[string]any{}, "history": false})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := result["kind"]; ok || result["states"] != nil || result["history"] != false {
		t.Fatalf("got %v", result)
	}
}

/**
* TestValidateErrors: Cada definición mala da su error
* @param t *testing.T
**/
func TestValidateErrors(t *testing.T) {
	strict := testModel()
	strict.Strict = true
	cases := []struct {
		name, definition, want string
		model                  Model
	}{
		{"nombre", `{"attributes": [{"name": "Correo", "type_data": "text"}]}`, "Correo", testModel()},
		{"repetido", `{"attributes": [{"name": "a", "type_data": "text"}, {"name": "a", "type_data": "text"}]}`, "attributes", testModel()},
		{"reservado", `{"attributes": [{"name": "id", "type_data": "key"}]}`, "id", testModel()},
		{"tipo", `{"attributes": [{"name": "a", "type_data": "money"}]}`, "money", testModel()},
		{"tipo de la columna", `{"attributes": [{"name": "name", "type_data": "int"}]}`, "name", testModel()},
		{"estricto", `{"attributes": [{"name": "a", "type_data": "text"}]}`, "a", strict},
		{"bandera", `{"attributes": [{"name": "a", "type_data": "text", "required": "si"}]}`, "a.required", testModel()},
		{"discriminador", `{"kind": {"field": "otro", "value": "x"}}`, "otro", testModel()},
		{"campo desconocido", `{"conditions": [{"name": "c", "on": ["create"], "message": "m", "where": [{"zzz": {"eq": 1}}]}]}`, "zzz", testModel()},
		{"operador", `{"conditions": [{"name": "c", "on": ["create"], "message": "m", "where": [{"name": {"mayor": 1}}]}]}`, "mayor", testModel()},
		{"dos campos", `{"conditions": [{"name": "c", "on": ["create"], "message": "m", "where": [{"name": {"eq": 1}, "kind": {"eq": 1}}]}]}`, "c", testModel()},
		{"in sin lista", `{"conditions": [{"name": "c", "on": ["create"], "message": "m", "where": [{"name": {"in": "a"}}]}]}`, "in", testModel()},
		{"momento", `{"conditions": [{"name": "c", "on": ["delete"], "message": "m", "where": [{"name": {"eq": 1}}]}]}`, "c", testModel()},
		{"inicial", `{"states": {"field": "kind", "initial": "z", "values": ["a"]}}`, "z", testModel()},
		{"estado", `{"states": {"field": "kind", "initial": "a", "values": ["a"]}, "behaviors": [{"name": "b", "to": "w"}]}`, "w", testModel()},
		{"sin estados", `{"behaviors": [{"name": "b", "to": "w"}]}`, "b", testModel()},
		{"set del estado", `{"states": {"field": "kind", "initial": "a", "values": ["a"]}, "behaviors": [{"name": "b", "set": {"kind": "a"}}]}`, "kind", testModel()},
		{"parámetro", `{"behaviors": [{"name": "b", "flow": "f", "params": [{"name": "p", "type": "uuid"}]}]}`, "uuid", testModel()},
		{"vista oculta", `{"view": ["secret"]}`, "secret", testModel()},
		{"calculada", `{"view": ["total"]}`, "total", testModel()},
		{"lista", `{"search": "name"}`, "search", testModel()},
	}
	for _, c := range cases {
		report := Validate(parse(t, c.definition), c.model)
		if len(report.Errors) != 1 || !strings.Contains(report.Errors[0], c.want) {
			t.Errorf("%s: %v, want one error with %q", c.name, report.Errors, c.want)
		}
	}
}

/**
* TestValidateWarnings: Un estado sin salida hacia él y un comportamiento vacío avisan sin bloquear
* @param t *testing.T
**/
func TestValidateWarnings(t *testing.T) {
	report := Validate(parse(t, `{"attributes": [{"name": "shape", "type_data": "geometry"}],
		"states": {"field": "kind", "initial": "a", "values": ["a", "b"]}, "behaviors": [{"name": "nada"}]}`), testModel())
	if report.Err() != nil || len(report.Warnings) != 2 {
		t.Fatalf("errors %v, warnings %v", report.Errors, report.Warnings)
	}
	if !slices.ContainsFunc(report.Warnings, func(w string) bool { return strings.Contains(w, "nada") }) {
		t.Fatalf("warnings %v", report.Warnings)
	}
}
