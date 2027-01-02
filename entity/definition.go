// Package entity: Las entidades: algo del negocio que se guarda en un modelo jsql, con sus atributos, condiciones,
// estados y comportamientos definidos como datos
package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
)

// La definición de una entidad: {kind?, attributes, calculated, conditions, states?, behaviors, expiration?, processes,
// search, view, history}. El modelo va
// aparte (lo guarda el consumidor): Validate recibe sus columnas. Un atributo que no es columna se guarda en el
// SourceField del modelo

// Cuándo se revisa una condición
const (
	OnCreate = "create"
	OnUpdate = "update"
)

// Currency: una moneda; se guarda en una columna currency, en una float o en el SourceField, y su código (COP, USD…) va en currency del atributo
const Currency = string(et.CURRENCY)

// AttributeTypes: los tipos de dato de un atributo; ParamTypes: los de un parámetro de un comportamiento (number y boolean, los de
// antes, valen como float y bool)
var (
	AttributeTypes = []string{"text", "memo", "key", "int", "float", Currency, "bool", "datetime", "json", "array", "array_string", "array_json"}
	ParamTypes     = []string{"text", "int", "float", "bool", "date", "datetime", "json", "array", "number", "boolean"}
)

// operators: los operadores de una condición (los de et.ToOperator, que lee uno desconocido como eq)
var operators = []et.Operator{
	et.EQ, et.NEG, et.LESS, et.LESS_EQ, et.MORE, et.MORE_EQ, et.LIKE, et.IN, et.NOT_IN, et.IS, et.IS_NOT, et.NULL,
	et.NOT_NULL, et.BETWEEN, et.NOT_BETWEEN, et.SEARCH,
}

// reserved: los campos que asigna el motor; ni se declaran como atributos ni los cambia un comportamiento
var reserved = []string{"id", "code", "created_at", "updated_at"}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// fieldRe: un campo de otro modelo
var fieldRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

/**
* Model: Lo que la validación necesita del modelo de la entidad
**/
type Model struct {
	Columns map[string]string // el tipo de cada columna
	Hiddens []string          // las columnas que nunca se devuelven
	Strict  bool              // si solo acepta sus columnas
	Related map[string]Model  // los modelos de los rollups (RelatedModels), por esquema.nombre; el que falte no se revisa
}

/**
* ModelOf: El modelo de una definición jsql (jsql.Model.ToJson o la config del catálogo de modelos)
* @param definition et.Json: {columns, hiddens, source_field, is_strict}
* @return Model
**/
func ModelOf(definition et.Json) Model {
	result := Model{Columns: map[string]string{}, Strict: definition.Bool("is_strict")}
	if source, ok := definition["source_field"]; ok && fmt.Sprint(source) == "" {
		result.Strict = true
	}
	columns, _ := objects(definition["columns"])
	for _, column := range columns {
		if kind := column.Str("type_column"); kind == "" || kind == "column" || kind == "atrib" {
			result.Columns[column.Str("name")] = column.Str("type_data")
		}
	}
	result.Hiddens, _ = names(definition["hiddens"])

	return result
}

/**
* Report: El resultado de validar una entidad: lo que impide usarla y lo que conviene revisar
**/
type Report struct {
	Errors   []string
	Warnings []string
}

/**
* fail: Agrega un error (sin repetir)
* @param format string, args ...any
**/
func (r *Report) fail(format string, args ...any) {
	if msg := fmt.Sprintf(format, args...); !slices.Contains(r.Errors, msg) {
		r.Errors = append(r.Errors, msg)
	}
}

/**
* warn: Agrega una advertencia (sin repetir)
* @param format string, args ...any
**/
func (r *Report) warn(format string, args ...any) {
	if msg := fmt.Sprintf(format, args...); !slices.Contains(r.Warnings, msg) {
		r.Warnings = append(r.Warnings, msg)
	}
}

/**
* Err: El primer error, o nil
* @return error
**/
func (r *Report) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}

	return errors.New(r.Errors[0])
}

/**
* Normalize: La definición con la forma que usa el motor: las listas presentes y history true si no viene
* @param value any
* @return et.Json, error
**/
func Normalize(value any) (et.Json, error) {
	definition, ok := object(value)
	if !ok {
		return nil, errors.New(MSG_DEFINITION_INVALID)
	}

	result := definition.Clone()
	for _, key := range []string{"attributes", "calculated", "conditions", "behaviors", "processes", "search", "view"} {
		if result[key] == nil {
			result[key] = []any{}
		}
	}
	for _, key := range []string{"kind", "states", "expiration"} {
		if raw, has := result[key]; has {
			if obj, ok := object(raw); ok && len(obj) == 0 {
				delete(result, key)
			}
		}
	}
	if result["history"] == nil {
		result["history"] = true
	}

	return result, nil
}

/**
* validator: Una validación en curso: la definición, su modelo, sus campos y el informe
**/
type validator struct {
	*Report
	model  Model
	fields map[string]bool
	kinds  map[string]string // el tipo de cada campo
	states []string          // los valores
	state  string            // el campo que guarda el estado
	first  string            // el estado inicial
}

/**
* Validate: Valida una definición contra su modelo
* @param definition et.Json (la de Normalize), model Model
* @return *Report
**/
func Validate(definition et.Json, model Model) *Report {
	v := &validator{Report: &Report{}, model: model, fields: map[string]bool{}, kinds: map[string]string{}}
	for name, kind := range model.Columns {
		v.fields[name], v.kinds[name] = true, kind
	}

	v.attributes(definition["attributes"])
	v.kind(definition["kind"])
	v.conditions(definition["conditions"])
	v.statesOf(definition["states"])
	v.behaviors(definition["behaviors"])
	calculated := v.calculated(definition["calculated"])
	v.expiration(definition["expiration"], definition["behaviors"])
	v.processes(definition["processes"])
	for _, key := range []string{"search", "view"} {
		list, ok := names(definition[key])
		if !ok {
			v.fail(MSG_MUST_BE_NAMES, key)
			continue
		}
		for _, name := range list {
			// Un calculado se puede ver, no buscar
			if key == "view" && slices.Contains(calculated, name) {
				continue
			}
			v.field(key, name)
			if slices.Contains(model.Hiddens, name) {
				v.fail(MSG_FIELD_HIDDEN, key, name)
			}
		}
	}
	v.flag("", definition, "history")

	return v.Report
}

/**
* field: Si un campo es una columna del modelo o un atributo de la entidad
* @param origin, name string
**/
func (v *validator) field(origin, name string) {
	if !v.fields[name] {
		v.fail(MSG_FIELD_UNKNOWN, origin, name)
	}
}

/**
* flag: Si un atributo, cuando viene, es un booleano
* @param origin string, data et.Json, keys ...string
**/
func (v *validator) flag(origin string, data et.Json, keys ...string) {
	for _, key := range keys {
		if value, ok := data[key]; ok && value != nil {
			if _, ok := value.(bool); !ok {
				v.fail(MSG_MUST_BE_BOOL, strings.TrimPrefix(origin+"."+key, "."))
			}
		}
	}
}

/**
* named: Revisa los nombres de una lista: válidos y sin repetir
* @param origin string, value any
* @return []et.Json: los que tienen un nombre válido
**/
func (v *validator) named(origin string, value any) []et.Json {
	list, ok := objects(value)
	if !ok {
		v.fail(MSG_MUST_BE_LIST, origin)
		return nil
	}

	result := []et.Json{}
	seen := map[string]bool{}
	for _, item := range list {
		name := item.Str("name")
		if !nameRe.MatchString(name) {
			v.fail(MSG_NAME_INVALID, origin, name)
			continue
		}
		if seen[name] {
			v.fail(MSG_NAME_REPEATED, origin, name)
			continue
		}
		seen[name] = true
		result = append(result, item)
	}

	return result
}

/**
* storedType: El tipo con que se lee un atributo: una moneda, como un número
* @param kind string
* @return string
**/
func storedType(kind string) string {
	if kind == Currency {
		return et.FLOAT.Str()
	}
	return kind
}

/**
* attributes: Revisa los atributos {name, type_data, label?, required?, editable?, visible?, unique?, link?} y los suma a los campos
* @param value any
**/
func (v *validator) attributes(value any) {
	list := v.named("attributes", value)
	if len(list) == 0 {
		v.warn("%s", MSG_NO_ATTRIBUTES)
	}
	for _, item := range list {
		name, kind := item.Str("name"), item.Str("type_data")
		if slices.Contains(reserved, name) {
			// El de una llave o una dirección (link) puede llamarse así: solo la describe, el campo lo sigue poniendo el motor
			if item.Str("link") == "" {
				v.fail(MSG_FIELD_RESERVED, "attributes", name)
			}
			continue
		}
		v.flag(name, item, "required", "editable", "visible", "unique")
		column, isColumn := v.model.Columns[name]
		v.fields[name], v.kinds[name] = true, kind
		switch {
		case isColumn && column != "" && column == kind:
			// El tipo de la columna siempre vale, aunque no sea de los que se declaran
		case !slices.Contains(AttributeTypes, kind):
			v.fail(MSG_TYPE_INVALID, name, kind, strings.Join(AttributeTypes, ", "))
		case isColumn && column != "" && column != "any" && column != storedType(kind):
			v.fail(MSG_TYPE_DIFFERENT, name, kind, column)
		case !isColumn && v.model.Strict:
			v.fail(MSG_MODEL_STRICT, name)
		}
	}
}

/**
* kind: Revisa el discriminador {field, value}: qué registros del modelo son de esta entidad
* @param value any
**/
func (v *validator) kind(value any) {
	if value == nil {
		return
	}
	kind, ok := object(value)
	if !ok {
		v.fail(MSG_MUST_BE_OBJECT, "kind")
		return
	}
	if field := kind.Str("field"); field == "" {
		v.fail("%s", MSG_KIND_FIELD_REQUIRED)
	} else {
		v.field("kind", field)
	}
	if kind["value"] == nil || fmt.Sprint(kind["value"]) == "" {
		v.fail("%s", MSG_KIND_VALUE_REQUIRED)
	}
}

/**
* conditions: Revisa las condiciones {name, on, where, message}
* @param value any
**/
func (v *validator) conditions(value any) {
	for _, item := range v.named("conditions", value) {
		name := item.Str("name")
		on, ok := names(item["on"])
		if !ok || len(on) == 0 || slices.ContainsFunc(on, func(moment string) bool { return moment != OnCreate && moment != OnUpdate }) {
			v.fail(MSG_ON_INVALID, name)
		}
		if message, ok := item["message"].(string); !ok || strings.TrimSpace(message) == "" {
			v.fail(MSG_MESSAGE_REQUIRED, name)
		}
		where, ok := objects(item["where"])
		if !ok {
			v.fail(MSG_WHERE_INVALID, name)
			continue
		}
		if len(where) == 0 {
			v.fail(MSG_WHERE_REQUIRED, name)
		}
		for _, cond := range where {
			v.where(name, cond)
		}
	}
}

/**
* where: Revisa una condición JSQL: un solo campo con un solo operador conocido (et.ToCondition toma uno cualquiera si
* vienen varios y lee como eq un operador que no conoce)
* @param name string, cond et.Json
**/
func (v *validator) where(name string, cond et.Json) {
	key, raw, ok := single(cond)
	if ok && slices.Contains([]string{"where", "and", "or"}, strings.ToLower(key)) {
		inner, isObject := object(raw)
		if !isObject {
			v.fail(MSG_WHERE_INVALID, name)
			return
		}
		key, raw, ok = single(inner)
	}
	test, isObject := object(raw)
	if !ok || !isObject {
		v.fail(MSG_WHERE_INVALID, name)
		return
	}
	op, value, ok := single(test)
	if !ok {
		v.fail(MSG_WHERE_INVALID, name)
		return
	}
	v.field(name, key)
	operator := et.Operator(strings.ToLower(op))
	if !slices.Contains(operators, operator) {
		v.fail(MSG_OPERATOR_INVALID, name, op)
		return
	}
	switch operator {
	case et.IN, et.NOT_IN:
		if _, ok := list(value); !ok {
			v.fail(MSG_OPERATOR_VALUE, name, op, MSG_VALUE_LIST)
		}
	case et.BETWEEN, et.NOT_BETWEEN:
		if _, ok := et.ToBetween(value); !ok {
			v.fail(MSG_OPERATOR_VALUE, name, op, MSG_VALUE_BETWEEN)
		}
	}
}

/**
* statesOf: Revisa los estados {field, initial, values}
* @param value any
**/
func (v *validator) statesOf(value any) {
	if value == nil {
		return
	}
	states, ok := object(value)
	if !ok {
		v.fail(MSG_MUST_BE_OBJECT, "states")
		return
	}
	v.state = states.Str("field")
	if v.state == "" {
		v.fail("%s", MSG_STATES_FIELD)
	} else {
		v.field("states", v.state)
	}
	values, ok := names(states["values"])
	unique := map[string]bool{}
	for _, state := range values {
		unique[state] = true
	}
	if !ok || len(values) == 0 || unique[""] || len(unique) != len(values) {
		v.fail("%s", MSG_STATES_VALUES)
	}
	v.states = values
	v.first = states.Str("initial")
	if !slices.Contains(values, v.first) {
		v.fail(MSG_STATES_INITIAL, v.first)
	}
}

/**
* behaviors: Revisa los comportamientos {name, label?, from?, to?, set?, params?, roles?, flow?}
* @param value any
**/
func (v *validator) behaviors(value any) {
	reached := map[string]bool{}
	items := v.named("behaviors", value)
	for _, item := range items {
		name := item.Str("name")
		from, ok := names(item["from"])
		if !ok {
			v.fail(MSG_MUST_BE_NAMES, name+".from")
		}
		to := item.Str("to")
		used := slices.Clone(from)
		if to != "" {
			used = append(used, to)
			reached[to] = true
		}
		if len(used) > 0 && v.state == "" {
			v.fail(MSG_STATES_REQUIRED, name)
		} else {
			for _, state := range used {
				if !slices.Contains(v.states, state) {
					v.fail(MSG_STATE_UNKNOWN, name, state)
				}
			}
		}

		set, ok := object(item["set"])
		if !ok {
			v.fail(MSG_MUST_BE_OBJECT, name+".set")
		}
		params, _ := objects(item["params"])
		for field, value := range set {
			for _, used := range variablesOf(value) {
				if !slices.ContainsFunc(params, func(param et.Json) bool { return param.Str("name") == used }) {
					v.fail(MSG_SET_PARAM, name, field, used)
				}
			}
			if kind := v.kinds[field]; kind != "" && len(variablesOf(value)) == 0 {
				if _, ok := convert(kind, value); !ok {
					v.fail(MSG_SET_TYPE, name, field, kind)
				}
			}
			switch {
			case slices.Contains(reserved, field):
				v.fail(MSG_FIELD_RESERVED, name, field)
			case v.state != "" && field == v.state:
				v.fail(MSG_SET_STATE, name, field)
			default:
				v.field(name, field)
			}
		}

		for _, param := range v.named(name+".params", item["params"]) {
			if kind := param.Str("type"); !slices.Contains(ParamTypes, kind) {
				v.fail(MSG_PARAM_TYPE, name, param.Str("name"), kind, strings.Join(ParamTypes, ", "))
			}
			v.flag(name+"."+param.Str("name"), param, "required")
		}
		if _, ok := names(item["roles"]); !ok {
			v.fail(MSG_MUST_BE_NAMES, name+".roles")
		}
		flow, isText := item["flow"].(string)
		if item["flow"] != nil && !isText {
			v.fail(MSG_MUST_BE_TEXT, name+".flow")
		}
		if to == "" && len(set) == 0 && flow == "" {
			v.warn(MSG_BEHAVIOR_EMPTY, name)
		}
	}

	if len(items) == 0 {
		return
	}
	// El inicial no necesita uno que lleve a él
	for _, state := range v.states {
		if state != v.first && !reached[state] {
			v.warn(MSG_STATE_UNREACHABLE, state)
		}
	}
}

/**
* object: Un valor como objeto; nil es uno vacío
* @param value any
* @return et.Json, bool
**/
func object(value any) (et.Json, bool) {
	switch v := value.(type) {
	case nil:
		return et.Json{}, true
	case et.Json:
		return v, true
	case map[string]any:
		return et.Json(v), true
	}

	return nil, false
}

/**
* list: Un valor como lista; nil es una vacía
* @param value any
* @return []any, bool
**/
func list(value any) ([]any, bool) {
	switch v := value.(type) {
	case nil:
		return []any{}, true
	case []any:
		return v, true
	case string, bool, float64, int, et.Json, map[string]any:
		return nil, false
	}

	// Las demás listas ([]string, []et.Json…) por JSON
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	result := []any{}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, false
	}

	return result, true
}

/**
* objects: Un valor como lista de objetos
* @param value any
* @return []et.Json, bool
**/
func objects(value any) ([]et.Json, bool) {
	items, ok := list(value)
	if !ok {
		return nil, false
	}
	result := []et.Json{}
	for _, item := range items {
		obj, ok := object(item)
		if !ok || item == nil {
			return nil, false
		}
		result = append(result, obj)
	}

	return result, true
}

/**
* names: Un valor como lista de textos
* @param value any
* @return []string, bool
**/
func names(value any) ([]string, bool) {
	items, ok := list(value)
	if !ok {
		return nil, false
	}
	result := []string{}
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		result = append(result, text)
	}

	return result, true
}

/**
* single: La única clave de un objeto y su valor
* @param data et.Json
* @return string, any, bool
**/
func single(data et.Json) (string, any, bool) {
	if len(data) != 1 {
		return "", nil, false
	}
	for key, value := range data {
		return key, value, true
	}

	return "", nil, false
}
