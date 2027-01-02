package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
)

// Las reglas de una entidad aplicadas a un registro, sin base de datos: qué campos se pueden escribir y con qué tipo, los
// requeridos y las condiciones. Records (records.go) las usa antes de guardar; sirven también para probar un borrador

// Las reglas que puede incumplir un campo (Failure.Rule)
const (
	RuleUnknown   = "unknown"
	RuleType      = "type"
	RuleRequired  = "required"
	RuleEditable  = "editable"
	RuleKind      = "kind"
	RuleState     = "state"
	RuleCondition = "condition"
	RuleUnique    = "unique"
	RuleParam     = "param"
)

/**
* Failure: Una regla que un registro no cumple; Field es el campo o, en una condición, su nombre
**/
type Failure struct {
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

/**
* InvalidError: Un registro que no cumple las reglas de su entidad, con todo lo que falla
**/
type InvalidError struct {
	Failures []Failure
}

/**
* Error: Los mensajes de todo lo que falla
* @return string
**/
func (e *InvalidError) Error() string {
	messages := []string{}
	for _, failure := range e.Failures {
		messages = append(messages, failure.Message)
	}

	return strings.Join(messages, "; ")
}

/**
* attribute: Un atributo de la entidad
**/
type attribute struct {
	name, label, kind string
	required, unique  bool
	editable, visible bool
}

/**
* condition: Una condición de la entidad lista para evaluar
**/
type condition struct {
	name, message string
	on            []string
	where         []*et.Condition
}

/**
* Entity: Una entidad con su definición validada
**/
type Entity struct {
	Name       string
	Version    string
	Definition et.Json
	model      Model
	attributes []attribute
	conditions []condition
	behaviors  []behavior
	kindField  string
	kindValue  any
	stateField string
	stateFirst string
	search     []string
	readable   []string
	history    bool
	calculated []calculated // los que se devuelven
	calcNames  []string     // todos
	expiration expiration
	processes  []process
}

/**
* New: Una entidad lista para usar; una definición con errores no se acepta
* @param name, version string, definition et.Json, model Model
* @return *Entity, error
**/
func New(name, version string, definition et.Json, model Model) (*Entity, error) {
	definition, err := Normalize(definition)
	if err != nil {
		return nil, err
	}
	if report := Validate(definition, model); len(report.Errors) > 0 {
		return nil, errors.New(strings.Join(report.Errors, "; "))
	}

	result := &Entity{Name: name, Version: version, Definition: definition, model: model, history: definition.Bool("history")}
	rows, _ := objects(definition["attributes"])
	for _, row := range rows {
		// El de una llave que se llama como un campo del motor solo la describe
		if slices.Contains(reserved, row.Str("name")) {
			continue
		}
		item := attribute{
			name: row.Str("name"), label: row.Str("label"), kind: row.Str("type_data"),
			required: row.Bool("required"), unique: row.Bool("unique"),
			editable: row["editable"] != false, visible: row["visible"] != false,
		}
		if item.label == "" {
			item.label = item.name
		}
		result.attributes = append(result.attributes, item)
	}
	rows, _ = objects(definition["conditions"])
	for _, row := range rows {
		where, _ := objects(row["where"])
		conditions, err := et.ToConditions(where)
		if err != nil {
			return nil, err
		}
		on, _ := names(row["on"])
		result.conditions = append(result.conditions, condition{name: row.Str("name"), message: row.Str("message"), on: on, where: conditions})
	}
	rows, _ = objects(definition["behaviors"])
	for _, row := range rows {
		result.behaviors = append(result.behaviors, behaviorOf(row))
	}
	if kind, _ := object(definition["kind"]); len(kind) > 0 {
		result.kindField, result.kindValue = kind.Str("field"), kind["value"]
	}
	if states, _ := object(definition["states"]); len(states) > 0 {
		result.stateField, result.stateFirst = states.Str("field"), states.Str("initial")
	}
	rows, _ = objects(definition["calculated"])
	for _, row := range rows {
		item, err := calculatedOf(row)
		if err != nil {
			return nil, err
		}
		result.calculated, result.calcNames = append(result.calculated, item), append(result.calcNames, item.name)
	}
	if item, _ := object(definition["expiration"]); len(item) > 0 {
		result.expiration = expiration{behavior: item.Str("behavior"), field: item.Str("field"), days: item.Int("days")}
		if result.expiration.field == "" {
			result.expiration.field = fieldUpdated
		}
	}
	rows, _ = objects(definition["processes"])
	for _, row := range rows {
		if row["enabled"] != false {
			result.processes = append(result.processes, processOf(row))
		}
	}
	result.search, _ = names(definition["search"])
	view, _ := names(definition["view"])
	result.shown(view)
	// Un calculado no es un campo de la tabla: no se filtra ni se ordena por él
	result.readable = slices.DeleteFunc(result.readableOf(view), func(name string) bool { return slices.Contains(result.calcNames, name) })

	return result, nil
}

/**
* readableOf: Los campos que se devuelven: el id y los de la vista; sin vista, los atributos visibles, el discriminador, el
* estado y los que asigna el motor. Nunca los ocultos del modelo
* @param view []string
* @return []string
**/
func (e *Entity) readableOf(view []string) []string {
	fields := append([]string{fieldId}, view...)
	if len(view) == 0 {
		for _, name := range []string{"code", e.kindField, e.stateField} {
			if _, ok := e.model.Columns[name]; ok || name == e.kindField || name == e.stateField {
				fields = append(fields, name)
			}
		}
		hidden := []string{}
		for _, item := range e.attributes {
			if item.visible {
				fields = append(fields, item.name)
			} else {
				hidden = append(hidden, item.name)
			}
		}
		fields = slices.DeleteFunc(fields, func(name string) bool { return slices.Contains(hidden, name) })
		for _, name := range []string{fieldCreated, fieldUpdated} {
			if _, ok := e.model.Columns[name]; ok {
				fields = append(fields, name)
			}
		}
	}

	result := []string{}
	for _, name := range fields {
		if name != "" && !slices.Contains(result, name) && !slices.Contains(e.model.Hiddens, name) {
			result = append(result, name)
		}
	}

	return result
}

/**
* Readable: Los campos de un registro que se devuelven, en su orden
* @return []string
**/
func (e *Entity) Readable() []string {
	return slices.Clone(e.readable)
}

/**
* View: Un registro con solo los campos que se devuelven
* @param row et.Json
* @return et.Json
**/
func (e *Entity) View(row et.Json) et.Json {
	result := et.Json{}
	for _, name := range e.readable {
		if value, ok := row[name]; ok {
			result[name] = value
		}
	}

	return result
}

/**
* Check: Aplica las reglas a un registro nuevo (current nil) o a un cambio, sin guardar; lo único no se revisa aquí
* @param current, data et.Json
* @return et.Json: el registro como quedaría, et.Json: los campos que se escriben, error (*InvalidError si no las cumple)
**/
func (e *Entity) Check(current, data et.Json) (et.Json, et.Json, error) {
	failures := []Failure{}
	fail := func(field, rule, message string) {
		failures = append(failures, Failure{Field: field, Rule: rule, Message: message})
	}

	creating := current == nil
	record, changes := et.Json{}, et.Json{}
	if !creating {
		record = current.Clone()
	}
	put := func(field string, value any) {
		record[field], changes[field] = value, value
	}

	if creating {
		if e.stateField != "" {
			put(e.stateField, e.stateFirst)
		}
		if e.kindField != "" {
			put(e.kindField, e.kindValue)
		}
	}

	failed := []string{}
	for _, name := range sortedKeys(data) {
		value := data[name]
		switch {
		case slices.Contains(reserved, name):
			// Los pone el motor: un registro que se devuelve entero los trae
			continue
		case name == e.kindField:
			if !same(value, record[name]) && !blank(value) {
				fail(name, RuleKind, fmt.Sprintf(MSG_RECORD_KIND, name, fmt.Sprint(e.kindValue)))
			}
			continue
		case name == e.stateField:
			if !same(value, record[name]) && !blank(value) {
				fail(name, RuleState, fmt.Sprintf(MSG_RECORD_STATE, name))
			}
			continue
		}
		index := slices.IndexFunc(e.attributes, func(item attribute) bool { return item.name == name })
		if index < 0 {
			// Un formulario devuelve el registro entero, con sus calculados: al cambiarlo no cuentan
			if !creating && (e.isCalculated(name) || same(value, record[name])) {
				continue
			}
			fail(name, RuleUnknown, fmt.Sprintf(MSG_RECORD_UNKNOWN, name))
			continue
		}
		item := e.attributes[index]
		converted, ok := convert(item.kind, value)
		if !ok {
			failed = append(failed, name)
			fail(name, RuleType, fmt.Sprintf(MSG_RECORD_TYPE, item.label, item.kind))
			continue
		}
		if !creating {
			before, _ := convert(item.kind, record[name])
			if same(converted, before) {
				continue
			}
			if !item.editable {
				fail(name, RuleEditable, fmt.Sprintf(MSG_RECORD_EDITABLE, item.label))
				continue
			}
		}
		put(name, converted)
	}

	moment := OnUpdate
	if creating {
		moment = OnCreate
	}
	failures = append(failures, e.broken(record, moment, failed)...)
	if len(failures) > 0 {
		return record, changes, &InvalidError{Failures: failures}
	}

	return record, changes, nil
}

/**
* broken: Los requeridos y las condiciones que un registro no cumple
* @param record et.Json, moment string, failed []string: los campos que ya fallaron por su tipo
* @return []Failure
**/
func (e *Entity) broken(record et.Json, moment string, failed []string) []Failure {
	result := []Failure{}
	for _, item := range e.attributes {
		if item.required && blank(record[item.name]) && !slices.Contains(failed, item.name) {
			result = append(result, Failure{Field: item.name, Rule: RuleRequired, Message: fmt.Sprintf(MSG_RECORD_REQUIRED, item.label)})
		}
	}
	values := e.comparable(record)
	for _, item := range e.conditions {
		if slices.Contains(item.on, moment) && !et.EvaluateObject(values, item.where) {
			result = append(result, Failure{Field: item.name, Rule: RuleCondition, Message: item.message})
		}
	}

	return result
}

/**
* Sample: Un registro de ejemplo como si saliera de la tabla, para probar un cambio con Check: los valores en el tipo de
* su atributo, y el discriminador y el estado inicial si no vienen
* @param data et.Json
* @return et.Json
**/
func (e *Entity) Sample(data et.Json) et.Json {
	result := data.Clone()
	if result == nil {
		result = et.Json{}
	}
	for _, item := range e.attributes {
		if value, ok := convert(item.kind, result[item.name]); ok && result[item.name] != nil {
			result[item.name] = value
		}
	}
	if e.kindField != "" {
		result[e.kindField] = e.kindValue
	}
	if e.stateField != "" && blank(result[e.stateField]) {
		result[e.stateField] = e.stateFirst
	}

	return result
}

/**
* comparable: Un registro para evaluar condiciones: las fechas como fechas, no como texto
* @param record et.Json
* @return et.Json
**/
func (e *Entity) comparable(record et.Json) et.Json {
	result := record.Clone()
	for _, item := range e.attributes {
		if text, ok := result[item.name].(string); ok && item.kind == et.DATETIME.Str() {
			if date, ok := dateOf(text); ok {
				result[item.name] = date
			}
		}
	}

	return result
}

/**
* sortedKeys: Las claves de un objeto en orden, para que los mensajes salgan siempre igual
* @param data et.Json
* @return []string
**/
func sortedKeys(data et.Json) []string {
	result := []string{}
	for key := range data {
		result = append(result, key)
	}
	slices.Sort(result)

	return result
}

/**
* blank: Si un valor está vacío: nil o un texto en blanco
* @param value any
* @return bool
**/
func blank(value any) bool {
	if value == nil {
		return true
	}
	text, ok := value.(string)

	return ok && strings.TrimSpace(text) == ""
}

/**
* dateOf: Una fecha escrita como texto
* @param text string
* @return time.Time, bool
**/
func dateOf(text string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if date, err := time.Parse(layout, strings.TrimSpace(text)); err == nil {
			return date, true
		}
	}

	return time.Time{}, false
}

/**
* convert: Un valor en el tipo de su atributo; vacío es nil, salvo en un texto
* @param kind string, value any
* @return any, bool
**/
func convert(kind string, value any) (any, bool) {
	kind = storedType(kind)
	if value == nil {
		return nil, true
	}
	text, isText := value.(string)
	if raw, ok := value.([]byte); ok {
		text, isText = string(raw), true
	}

	switch et.TypeData(kind) {
	case et.TEXT, et.MEMO, et.KEY:
		switch v := value.(type) {
		case string, []byte:
			return text, true
		case int, int64, float64, json.Number, bool:
			return fmt.Sprint(v), true
		}
		return nil, false
	}

	if isText && strings.TrimSpace(text) == "" {
		return nil, true
	}
	text = strings.TrimSpace(text)
	switch et.TypeData(kind) {
	case et.INT:
		return integerOf(value, text, isText)
	case et.FLOAT:
		switch v := value.(type) {
		case int, int32, int64, float32, float64:
			return v, true
		case json.Number:
			text, isText = v.String(), true
		}
		number, err := strconv.ParseFloat(text, 64)
		return number, isText && err == nil && !math.IsNaN(number) && !math.IsInf(number, 0)
	case et.BOOL:
		if v, ok := value.(bool); ok {
			return v, true
		}
		flag, err := strconv.ParseBool(text)
		return flag, isText && err == nil
	case et.DATETIME:
		if v, ok := value.(time.Time); ok {
			return v, true
		}
		_, ok := dateOf(text)
		return text, isText && ok
	case et.JSON:
		if isText {
			result := et.Json{}
			if err := json.Unmarshal([]byte(text), &result); err != nil || result == nil {
				return nil, false
			}
			return result, true
		}
		return object(value)
	case et.ARRAY, et.ARRAY_STRING, et.ARRAY_JSON:
		if isText {
			result := []any{}
			if err := json.Unmarshal([]byte(text), &result); err != nil {
				return nil, false
			}
			value = result
		}
		items, ok := list(value)
		if ok && kind == et.ARRAY_STRING.Str() {
			_, ok = names(items)
		}
		if ok && kind == et.ARRAY_JSON.Str() {
			_, ok = objects(items)
		}
		return items, ok
	}

	// Un tipo propio de la columna: tal cual
	return value, true
}

/**
* integerOf: Un valor como entero, si lo es sin perder nada
* @param value any, text string, isText bool
* @return any, bool
**/
func integerOf(value any, text string, isText bool) (any, bool) {
	switch v := value.(type) {
	case int, int32, int64:
		return v, true
	case float64:
		if v != math.Trunc(v) || math.Abs(v) > 1<<53 {
			return nil, false
		}
		return int64(v), true
	case json.Number:
		text, isText = v.String(), true
	}
	number, err := strconv.ParseInt(text, 10, 64)

	return number, isText && err == nil
}

/**
* same: Si dos valores son el mismo dato, venga de la base o de un JSON
* @param a, b any
* @return bool
**/
func same(a, b any) bool {
	if dateA, ok := instantOf(a); ok {
		if dateB, ok := instantOf(b); ok {
			return dateA.Equal(dateB)
		}
	}
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)

	return errA == nil && errB == nil && string(rawA) == string(rawB)
}

/**
* instantOf: Una fecha, venga como fecha o como texto
* @param value any
* @return time.Time, bool
**/
func instantOf(value any) (time.Time, bool) {
	switch v := value.(type) {
	case time.Time:
		return v, true
	case string:
		return dateOf(v)
	}

	return time.Time{}, false
}
