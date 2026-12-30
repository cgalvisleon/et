package dt

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

// Object: A value with its key; read it with the method of the type it was stored with (Type)
type Object struct {
	Key    string          `json:"key"`
	Value  any             `json:"value"`
	Ok     bool            `json:"ok"`
	Type   string          `json:"type"`
	Expire time.Duration   `json:"duration"`
	raw    json.RawMessage // the value as JSON: what a read from the cache converts to Type
}

// stored: An Object as it is written in the cache
type stored struct {
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	Ok     bool            `json:"ok"`
	Type   string          `json:"type"`
	Expire time.Duration   `json:"duration"`
}

/**
* object: The Object of what was read from the cache
* @param key string
* @return *Object
**/
func (s stored) object(key string) *Object {
	return &Object{
		Key:    key,
		Value:  decodeValue(s.Value),
		Ok:     s.Ok,
		Type:   s.Type,
		Expire: s.Expire,
		raw:    s.Value,
	}
}

// record: An et.Json that keeps its big integers when it is decoded
type record et.Json

/**
* UnmarshalJSON: Decodes an object with decodeValue
* @param data []byte
* @return error
**/
func (s *record) UnmarshalJSON(data []byte) error {
	value := decodeValue(data)
	result, ok := value.(map[string]any)
	if !ok && value != nil {
		return errors.New(MSG_VALUE_IS_NOT_JSON)
	}
	*s = result
	return nil
}

/**
* recordsOf: The records as et.Json
* @param values []record
* @return []et.Json
**/
func recordsOf(values []record) []et.Json {
	if values == nil {
		return nil
	}
	result := make([]et.Json, len(values))
	for i, value := range values {
		result[i] = et.Json(value)
	}
	return result
}

/**
* decodeValue: Decodes a JSON value like et.ToJson does: an integer that a float64 can't hold comes back as int64
* @param raw []byte
* @return any (nil if it is not JSON)
**/
func decodeValue(raw []byte) any {
	result, err := et.ToJson(`{"value":` + string(raw) + `}`)
	if err != nil {
		return nil
	}
	return result["value"]
}

/**
* valueAs: The value as T, only if it was stored with that type
* @param s *Object, message string
* @return T, error
**/
func valueAs[T any](s *Object, message string) (T, error) {
	var result T
	if s.Type != fmt.Sprintf("%T", result) {
		return result, errors.New(message)
	}
	if value, ok := s.Value.(T); ok {
		return value, nil
	}
	err := s.decode(&result, message)
	return result, err
}

/**
* newObject: An empty object that lasts CACHE_DURATION
* @param key string
* @return *Object
**/
func newObject(key string) *Object {
	return &Object{
		Key:    key,
		Expire: envar.GetDuration("CACHE_DURATION", 12*time.Hour),
	}
}

/**
* decode: Converts the JSON of the value into dest
* @param dest any, message string
* @return error
**/
func (s *Object) decode(dest any, message string) error {
	if err := json.Unmarshal(s.raw, dest); err != nil {
		return fmt.Errorf("%s: %w", message, err)
	}
	return nil
}

/**
* save: Writes the object in the cache
* @return error
**/
func (s *Object) save() error {
	if !useCache() {
		return nil
	}

	text, err := json.Marshal(stored{Key: s.Key, Value: s.raw, Ok: s.Ok, Type: s.Type, Expire: s.Expire})
	if err != nil {
		return err
	}
	return cache.SetText(s.Key, string(text), s.Expire)
}

/**
* isEmpty: Whether data is an et value without content
* @param data any
* @return bool
**/
func isEmpty(data any) bool {
	switch v := data.(type) {
	case et.Item:
		return !v.Ok
	case et.Items:
		return !v.Ok
	case et.Json:
		return v.IsEmpty()
	case et.List:
		return v.Count == 0
	default:
		return false
	}
}

/**
* up: Puts data in the object and saves it; an empty one removes the key
* @param data any
* @return error
**/
func (s *Object) up(data any) error {
	if isEmpty(data) {
		return s.drop()
	}

	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}

	s.raw = raw
	s.Value = data
	s.Ok = true
	s.Type = fmt.Sprintf("%T", data)
	return s.save()
}

/**
* drop: Removes the key from the cache
* @return error
**/
func (s *Object) drop() error {
	if !useCache() {
		return nil
	}

	_, err := cache.Delete(s.Key)
	return err
}

/**
* Byte: The value stored as []byte
* @return []byte, error
**/
func (s *Object) Byte() ([]byte, error) {
	return valueAs[[]byte](s, MSG_VALUE_IS_NOT_BYTE)
}

/**
* String: The value stored as string
* @return string, error
**/
func (s *Object) String() (string, error) {
	return valueAs[string](s, MSG_VALUE_IS_NOT_STRING)
}

/**
* Int: The value stored as int
* @return int, error
**/
func (s *Object) Int() (int, error) {
	return valueAs[int](s, MSG_VALUE_IS_NOT_INT)
}

/**
* Int64: The value stored as int64
* @return int64, error
**/
func (s *Object) Int64() (int64, error) {
	return valueAs[int64](s, MSG_VALUE_IS_NOT_INT64)
}

/**
* Float: The value stored as float64
* @return float64, error
**/
func (s *Object) Float() (float64, error) {
	return valueAs[float64](s, MSG_VALUE_IS_NOT_FLOAT)
}

/**
* Bool: The value stored as bool
* @return bool, error
**/
func (s *Object) Bool() (bool, error) {
	return valueAs[bool](s, MSG_VALUE_IS_NOT_BOOL)
}

/**
* Time: The value stored as time.Time
* @return time.Time, error
**/
func (s *Object) Time() (time.Time, error) {
	return valueAs[time.Time](s, MSG_VALUE_IS_NOT_TIME)
}

/**
* Duration: The value stored as time.Duration
* @return time.Duration, error
**/
func (s *Object) Duration() (time.Duration, error) {
	return valueAs[time.Duration](s, MSG_VALUE_IS_NOT_DURATION)
}

/**
* Array: The value as a list; any type that is a list in JSON serves
* @return []any, error
**/
func (s *Object) Array() ([]any, error) {
	if result, ok := s.Value.([]any); ok {
		return result, nil
	}
	if result, ok := decodeValue(s.raw).([]any); ok {
		return result, nil
	}
	return nil, errors.New(MSG_VALUE_IS_NOT_ARRAY)
}

/**
* Json: The value as an object; any type that is an object in JSON serves, a struct too
* @return et.Json, error
**/
func (s *Object) Json() (et.Json, error) {
	switch v := s.Value.(type) {
	case et.Json:
		return v, nil
	case map[string]any:
		return et.Json(v), nil
	}
	if result, ok := decodeValue(s.raw).(map[string]any); ok {
		return et.Json(result), nil
	}
	return et.Json{}, errors.New(MSG_VALUE_IS_NOT_JSON)
}

/**
* Item: The value stored as et.Item
* @return et.Item, error
**/
func (s *Object) Item() (et.Item, error) {
	if s.Type != "et.Item" {
		return et.Item{}, errors.New(MSG_VALUE_IS_NOT_ITEM)
	}
	if result, ok := s.Value.(et.Item); ok {
		return result, nil
	}

	var data struct {
		Ok     bool   `json:"ok"`
		Result record `json:"result"`
	}
	if err := s.decode(&data, MSG_VALUE_IS_NOT_ITEM); err != nil {
		return et.Item{}, err
	}
	return et.Item{Ok: data.Ok, Result: et.Json(data.Result)}, nil
}

/**
* Items: The value stored as et.Items
* @return et.Items, error
**/
func (s *Object) Items() (et.Items, error) {
	if s.Type != "et.Items" {
		return et.Items{}, errors.New(MSG_VALUE_IS_NOT_ITEMS)
	}
	if result, ok := s.Value.(et.Items); ok {
		return result, nil
	}

	var data struct {
		Ok     bool     `json:"ok"`
		Count  int      `json:"count"`
		Result []record `json:"result"`
	}
	if err := s.decode(&data, MSG_VALUE_IS_NOT_ITEMS); err != nil {
		return et.Items{}, err
	}
	return et.Items{Ok: data.Ok, Count: data.Count, Result: recordsOf(data.Result)}, nil
}

/**
* List: The value stored as et.List
* @return et.List, error
**/
func (s *Object) List() (et.List, error) {
	if s.Type != "et.List" {
		return et.List{}, errors.New(MSG_VALUE_IS_NOT_LIST)
	}
	if result, ok := s.Value.(et.List); ok {
		return result, nil
	}

	var data struct {
		et.List
		Result []record `json:"result"`
	}
	if err := s.decode(&data, MSG_VALUE_IS_NOT_LIST); err != nil {
		return et.List{}, err
	}
	data.List.Result = recordsOf(data.Result)
	return data.List, nil
}

/**
* ArrayStr: The value stored as []string
* @return []string, error
**/
func (s *Object) ArrayStr() ([]string, error) {
	return valueAs[[]string](s, MSG_VALUE_IS_NOT_ARRAY_STR)
}

/**
* ArrayInt: The value stored as []int
* @return []int, error
**/
func (s *Object) ArrayInt() ([]int, error) {
	return valueAs[[]int](s, MSG_VALUE_IS_NOT_ARRAY_INT)
}

/**
* ArrayInt64: The value stored as []int64
* @return []int64, error
**/
func (s *Object) ArrayInt64() ([]int64, error) {
	return valueAs[[]int64](s, MSG_VALUE_IS_NOT_ARRAY_INT64)
}

/**
* ArrayFloat: The value stored as []float64
* @return []float64, error
**/
func (s *Object) ArrayFloat() ([]float64, error) {
	return valueAs[[]float64](s, MSG_VALUE_IS_NOT_ARRAY_FLOAT)
}

/**
* ArrayTime: The value stored as []time.Time
* @return []time.Time, error
**/
func (s *Object) ArrayTime() ([]time.Time, error) {
	return valueAs[[]time.Time](s, MSG_VALUE_IS_NOT_ARRAY_TIME)
}

/**
* ArrayDuration: The value stored as []time.Duration
* @return []time.Duration, error
**/
func (s *Object) ArrayDuration() ([]time.Duration, error) {
	return valueAs[[]time.Duration](s, MSG_VALUE_IS_NOT_ARRAY_DURATION)
}

/**
* ArrayJson: The value stored as []et.Json
* @return []et.Json, error
**/
func (s *Object) ArrayJson() ([]et.Json, error) {
	if s.Type != "[]et.Json" {
		return nil, errors.New(MSG_VALUE_IS_NOT_ARRAY_JSON)
	}
	if result, ok := s.Value.([]et.Json); ok {
		return result, nil
	}

	var data []record
	if err := s.decode(&data, MSG_VALUE_IS_NOT_ARRAY_JSON); err != nil {
		return nil, err
	}
	return recordsOf(data), nil
}
