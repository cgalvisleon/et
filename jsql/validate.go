package jsql

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/validator"
)

// columnRules: the Validate of the columns of a model, compiled; it is not changed once built
type columnRules struct {
	*validator.Validator
	texts map[string]bool // the fields of TEXT, KEY or MEMO: an object or a list is not a value of them
}

/**
* defineValidate: Sets the rules of et/validator that the data written in a column or attribute must meet, and compiles
* those of the model again. Empty rules remove them; on error the model does not change.
* @param name string, rules et.Json
* @return error
**/
func (s *Model) defineValidate(name string, rules et.Json) error {
	s.muDef.Lock()
	defer s.muDef.Unlock()
	idx := s.indexColumn(name)
	if idx == -1 {
		return fmt.Errorf(MSG_VALIDATE_NOT_COLUMN, name)
	}

	// Copy on write: a command running now keeps the columns and the rules it already read
	column := *s.Columns[idx]
	column.Validate = rules.DeepClone()
	columns := slices.Clone(s.Columns)
	columns[idx] = &column
	compiled, err := compileRules(columns)
	if err != nil {
		return err
	}
	s.Columns = columns
	s.rules = compiled
	return nil
}

/**
* compileRules: The rules of every column that has them; nil when none does.
* @param columns []*Column
* @return *columnRules, error
**/
func compileRules(columns []*Column) (*columnRules, error) {
	fields := et.Json{}
	texts := map[string]bool{}
	for _, column := range columns {
		if len(column.Validate) == 0 {
			continue
		}
		if column.TypeColumn != COLUMN && column.TypeColumn != ATTRIB {
			return nil, fmt.Errorf(MSG_VALIDATE_TYPE_COLUMN, column.Name, column.TypeColumn)
		}
		if column.Validate.IsExist("required") {
			return nil, fmt.Errorf(MSG_VALIDATE_REQUIRED, column.Name)
		}
		fields[column.Name] = column.Validate
		texts[column.Name] = slices.Contains([]et.TypeData{et.TEXT, et.KEY, et.MEMO}, column.TypeData)
	}
	if len(fields) == 0 {
		return nil, nil
	}
	compiled, err := validator.New().ByJson(et.Json{"fields": fields})
	if err != nil {
		return nil, err
	}
	return &columnRules{Validator: compiled, texts: texts}, nil
}

/**
* checkRules: Checks with its rules each field of new whose value is not the one in old, the ruledValues of the row
* before the triggers (nil in an insert). A field that does not come is not checked; one of text does not take an object
* nor a list.
* @param rules *columnRules, old, new et.Json
* @return error: wraps ErrInvalidData
**/
func checkRules(rules *columnRules, old, new et.Json) error {
	if rules == nil {
		return nil
	}
	values := ruledValues(rules, new)
	changed := []string{}
	for name, value := range values {
		if old.IsDifferent(name, value) {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
	for _, name := range changed {
		if rules.texts[name] && isObjectOrList(values[name]) {
			return fmt.Errorf("%w: "+MSG_VALIDATE_NOT_TEXT, ErrInvalidData, name)
		}
	}
	if _, err := rules.ValidateFields(values, changed...); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidData, err)
	}
	return nil
}

/**
* ruledValues: The value of each field with rules as the record would leave it, with its nested keys ("a->b") already
* in place. It is a deep copy: a trigger that later changes an object of the record does not change it.
* @param rules *columnRules, record et.Json
* @return et.Json
**/
func ruledValues(rules *columnRules, record et.Json) et.Json {
	if rules == nil {
		return nil
	}

	roots := et.Json{}
	for name := range rules.Fields {
		root, _, _ := strings.Cut(name, "->")
		if value, ok := record[root]; ok {
			roots[root] = value
		}
	}
	written := roots.DeepClone()
	for _, key := range nestedKeys(record) {
		path := strings.Split(key, "->")
		written[path[0]] = withNested(written[path[0]], path[1:], record[key])
	}

	result := et.Json{}
	for name := range rules.Fields {
		if value, ok := nestedValue(written, strings.Split(name, "->")); ok {
			result[name] = value
		}
	}
	return result
}

/**
* nestedKeys: The keys of the record that are nested paths ("a->b"), in the order the drivers write them.
* @param record et.Json
* @return []string
**/
func nestedKeys(record et.Json) []string {
	result := []string{}
	for key := range record {
		if strings.Contains(key, "->") {
			result = append(result, key)
		}
	}
	slices.Sort(result)
	return result
}

/**
* withNested: The value with item set at path, as the engines leave it: a missing step, or one that is neither an
* object nor a list with that position, becomes an object.
* @param value any, path []string, item any
* @return any
**/
func withNested(value any, path []string, item any) any {
	if len(path) == 0 {
		return et.Json{"item": item}.DeepClone()["item"]
	}
	key := path[0]
	if list, ok := value.([]any); ok {
		if pos, err := strconv.Atoi(key); err == nil {
			return withItem(list, pos, path[1:], item)
		}
	}
	object, ok := asObject(value)
	if !ok {
		object = et.Json{}
	}
	object[key] = withNested(object[key], path[1:], item)
	return object
}

/**
* withItem: The list with item set at path inside its position pos; a negative one counts from the end and one out of
* the list adds an element.
* @param list []any, pos int, path []string, item any
* @return []any
**/
func withItem(list []any, pos int, path []string, item any) []any {
	if pos < 0 {
		pos += len(list)
	}
	if pos < 0 || pos >= len(list) {
		return append(list, withNested(nil, path, item))
	}
	list[pos] = withNested(list[pos], path, item)
	return list
}

/**
* nestedValue: The value at path in the object, and whether it is there.
* @param object et.Json, path []string
* @return any, bool
**/
func nestedValue(object et.Json, path []string) (any, bool) {
	var value any = object
	for _, key := range path {
		step, ok := asObject(value)
		if !ok {
			return nil, false
		}
		if value, ok = step[key]; !ok {
			return nil, false
		}
	}
	return value, true
}

/**
* isObjectOrList: Whether the value is an object or a list of any type; bytes are not a list.
* @param value any
* @return bool
**/
func isObjectOrList(value any) bool {
	tp := reflect.TypeOf(value)
	if tp == nil {
		return false
	}
	switch tp.Kind() {
	case reflect.Map:
		return true
	case reflect.Slice, reflect.Array:
		return tp.Elem().Kind() != reflect.Uint8
	}
	return false
}

/**
* asObject: The value as an object, over the same map; false when it is not one.
* @param value any
* @return et.Json, bool
**/
func asObject(value any) (et.Json, bool) {
	switch v := value.(type) {
	case et.Json:
		return v, v != nil
	case map[string]any:
		return v, v != nil
	}
	return nil, false
}
