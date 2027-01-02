package entity

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
)

// Los comportamientos: acciones con nombre sobre un registro. Pueden cambiar lo que un cambio normal no puede (el estado,
// el discriminador y los atributos no editables), pero el registro que resulta cumple las mismas reglas

// paramKinds: el tipo de atributo con que se lee cada tipo de parámetro
var paramKinds = map[string]et.TypeData{
	"text": et.TEXT, "int": et.INT, "float": et.FLOAT, "bool": et.BOOL, "date": et.DATETIME, "datetime": et.DATETIME,
	"json": et.JSON, "array": et.ARRAY, "number": et.FLOAT, "boolean": et.BOOL,
}

// variableRe: una variable {{nombre}} en el valor de un campo (la forma de jsql.Bind)
var variableRe = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)*)\s*\}\}`)

/**
* behavior: Un comportamiento de la entidad
**/
type behavior struct {
	name, label, to, flow string
	from, roles           []string
	set                   et.Json
	params                []et.Json
}

/**
* behaviorOf: Un comportamiento de una definición ya validada
* @param row et.Json
* @return behavior
**/
func behaviorOf(row et.Json) behavior {
	result := behavior{name: row.Str("name"), label: row.Str("label"), to: row.Str("to"), flow: row.Str("flow")}
	if result.label == "" {
		result.label = result.name
	}
	result.from, _ = names(row["from"])
	result.roles, _ = names(row["roles"])
	result.set, _ = object(row["set"])
	result.params, _ = objects(row["params"])

	return result
}

/**
* variablesOf: Los nombres de las variables {{nombre}} de un valor
* @param value any
* @return []string
**/
func variablesOf(value any) []string {
	result := []string{}
	switch v := value.(type) {
	case string:
		for _, match := range variableRe.FindAllStringSubmatch(v, -1) {
			result = append(result, match[1])
		}
	case et.Json:
		for _, key := range sortedKeys(v) {
			result = append(result, variablesOf(v[key])...)
		}
	case map[string]any:
		return variablesOf(et.Json(v))
	case []any:
		for _, item := range v {
			result = append(result, variablesOf(item)...)
		}
	}

	return result
}

/**
* behavior: Un comportamiento por su nombre
* @param name string
* @return behavior, error
**/
func (e *Entity) behavior(name string) (behavior, error) {
	for _, item := range e.behaviors {
		if item.name == name {
			return item, nil
		}
	}

	return behavior{}, errors.New(MSG_BEHAVIOR_NOT_FOUND)
}

/**
* Flow: El tag del flujo que corre después de un comportamiento (vacío: ninguno)
* @param name string
* @return string
**/
func (e *Entity) Flow(name string) string {
	item, _ := e.behavior(name)

	return item.flow
}

/**
* paramsOf: Los parámetros de un comportamiento en su tipo; el que no viene es nil
* @param item behavior, params et.Json
* @return et.Json, []Failure
**/
func paramsOf(item behavior, params et.Json) (et.Json, []Failure) {
	result, failures := et.Json{}, []Failure{}
	for _, param := range item.params {
		name, kind := param.Str("name"), param.Str("type")
		value, ok := convert(paramKinds[kind].Str(), params[name])
		if !ok {
			failures = append(failures, Failure{Field: name, Rule: RuleParam, Message: fmt.Sprintf(MSG_RECORD_TYPE, name, kind)})
		} else if param.Bool("required") && blank(value) {
			failures = append(failures, Failure{Field: name, Rule: RuleParam, Message: fmt.Sprintf(MSG_RECORD_REQUIRED, name)})
		}
		result[name] = value
	}
	for _, name := range sortedKeys(params) {
		if _, ok := result[name]; !ok {
			failures = append(failures, Failure{Field: name, Rule: RuleParam, Message: fmt.Sprintf(MSG_PARAM_UNKNOWN, name)})
		}
	}

	return result, failures
}

/**
* Params: Los parámetros de un comportamiento en su tipo, para el flujo que corre después
* @param name string, params et.Json
* @return et.Json
**/
func (e *Entity) Params(name string, params et.Json) et.Json {
	item, _ := e.behavior(name)
	result, _ := paramsOf(item, params)

	return result
}

/**
* kindOf: El tipo de un campo: el de su atributo o el de su columna
* @param name string
* @return string
**/
func (e *Entity) kindOf(name string) string {
	for _, item := range e.attributes {
		if item.name == name {
			return item.kind
		}
	}

	return e.model.Columns[name]
}

/**
* CheckDo: Aplica un comportamiento a un registro sin guardar; el rol y lo único no se revisan aquí
* @param current et.Json, name string, params et.Json
* @return et.Json: el registro como quedaría, et.Json: los campos que cambian, error (*InvalidError si no se puede)
**/
func (e *Entity) CheckDo(current et.Json, name string, params et.Json) (et.Json, et.Json, error) {
	item, err := e.behavior(name)
	if err != nil {
		return nil, nil, err
	}
	record, changes := current.Clone(), et.Json{}
	if len(item.from) > 0 {
		if state := fmt.Sprint(current[e.stateField]); !slices.Contains(item.from, state) {
			// Desde otro estado, lo demás no importa
			return record, changes, &InvalidError{Failures: []Failure{{
				Field: e.stateField, Rule: RuleState, Message: fmt.Sprintf(MSG_BEHAVIOR_FROM, item.label, strings.Join(item.from, ", "), state),
			}}}
		}
	}
	vars, failures := paramsOf(item, params)
	if len(failures) > 0 {
		return record, changes, &InvalidError{Failures: failures}
	}

	put := func(field string, value any) {
		before, _ := convert(e.kindOf(field), current[field])
		if !same(value, before) {
			record[field], changes[field] = value, value
		}
	}
	failed := []string{}
	values := jsql.Bind(item.set, vars)
	for _, field := range sortedKeys(values) {
		kind := e.kindOf(field)
		value, ok := convert(kind, values[field])
		if !ok {
			failed = append(failed, field)
			failures = append(failures, Failure{Field: field, Rule: RuleType, Message: fmt.Sprintf(MSG_RECORD_TYPE, field, kind)})
			continue
		}
		put(field, value)
	}
	if item.to != "" {
		put(e.stateField, item.to)
	}

	failures = append(failures, e.broken(record, OnUpdate, failed)...)
	if len(failures) > 0 {
		return record, changes, &InvalidError{Failures: failures}
	}

	return record, changes, nil
}
