package et

import (
	"encoding/json"
	"errors"
	"time"
)

/**
* Item: The result of one record: Ok and the record in Result.
**/
type Item struct {
	Ok     bool `json:"ok"`
	Result Json `json:"result"`
}

/**
* NewItem: Wraps a record as a found result (Ok true).
* @param data Json
* @return Item
**/
func NewItem(data Json) Item {
	return Item{
		Ok:     true,
		Result: data,
	}
}

/**
* ToObject: Decodes Result into dest.
* @param dest any
* @return error
**/
func (s Item) ToObject(dest any) error {
	return s.Result.ToObject(dest)
}

/**
* ToByte: The item encoded as JSON.
* @return []byte, error
**/
func (s Item) ToByte() ([]byte, error) {
	return json.Marshal(s)
}

/**
* ToJson: The item as a Json {ok, result}; empty when it cannot be encoded.
* @return Json
**/
func (s Item) ToJson() Json {
	bt, err := s.ToByte()
	if err != nil {
		return Json{}
	}

	var result Json
	err = decodeJSON(bt, &result)
	if err != nil {
		return Json{}
	}
	return result
}

/**
* ToString: The item as JSON text.
* @return string
**/
func (s Item) ToString() string {
	return s.ToJson().ToString()
}

/**
* IsEmpty: Whether Result has no keys.
* @return bool
**/
func (s *Item) IsEmpty() bool {
	return s.Result.IsEmpty()
}

/**
* ToMap: The item as a map {ok, result}; result is the same map, not a copy.
* @return map[string]interface{}
**/
func (s Item) ToMap() map[string]interface{} {
	result := make(map[string]interface{})
	result["ok"] = s.Ok
	result["result"] = s.Result.ToMap()

	return result
}

/**
* ValAny: The value at the path of Result as it is stored; def when missing.
* @param def interface{}, atribs ...string
* @return interface{}
**/
func (s *Item) ValAny(def interface{}, atribs ...string) interface{} {
	return s.Result.ValAny(def, atribs...)
}

/**
* ValStr: The value at the path of Result as text; def when missing.
* @param def string, atribs ...string
* @return string
**/
func (s *Item) ValStr(def string, atribs ...string) string {
	return s.Result.ValStr(def, atribs...)
}

/**
* ValInt: The value at the path of Result as int; def when missing or not a number.
* @param def int, atribs ...string
* @return int
**/
func (s *Item) ValInt(def int, atribs ...string) int {
	return s.Result.ValInt(def, atribs...)
}

/**
* ValInt64: The value at the path of Result as int64; def when missing or not a number.
* @param def int64, atribs ...string
* @return int64
**/
func (s Item) ValInt64(def int64, atribs ...string) int64 {
	return s.Result.ValInt64(def, atribs...)
}

/**
* ValNum: The value at the path of Result as float64; def when missing or not a number.
* @param def float64, atribs ...string
* @return float64
**/
func (s *Item) ValNum(def float64, atribs ...string) float64 {
	return s.Result.ValNum(def, atribs...)
}

/**
* ValBool: The value at the path of Result as bool; def when missing or not a bool.
* @param def bool, atribs ...string
* @return bool
**/
func (s *Item) ValBool(def bool, atribs ...string) bool {
	return s.Result.ValBool(def, atribs...)
}

/**
* ValTime: The value at the path of Result as a time; def when missing or unreadable.
* @param def time.Time, atribs ...string
* @return time.Time
**/
func (s *Item) ValTime(def time.Time, atribs ...string) time.Time {
	return s.Result.ValTime(def, atribs...)
}

/**
* ValJson: The value at the path of Result as an object; def when missing or not an object.
* @param def Json, atribs ...string
* @return Json
**/
func (s *Item) ValJson(def Json, atribs ...string) Json {
	return s.Result.ValJson(def, atribs...)
}

/**
* ValArray: The value at the path of Result as a list; def when missing or not a list.
* @param def []interface{}, atribs ...string
* @return []interface{}
**/
func (s Item) ValArray(def []interface{}, atribs ...string) []interface{} {
	return s.Result.ValArray(def, atribs...)
}

/**
* Any: The value at the path of Result as it is stored; def when missing.
* @param def interface{}, atribs ...string
* @return interface{}
**/
func (s Item) Any(def interface{}, atribs ...string) interface{} {
	return s.Result.Any(def, atribs...)
}

/**
* Str: The value at the path of Result as text; empty when missing.
* @param atribs ...string
* @return string
**/
func (s Item) Str(atribs ...string) string {
	return s.Result.Str(atribs...)
}

/**
* String: Same as Str; without a path it is empty (use ToString for the whole item).
* @param atribs ...string
* @return string
**/
func (s Item) String(atribs ...string) string {
	return s.Result.String(atribs...)
}

/**
* ToBase64: The text at the path encoded in base64.
* @param atribs ...string
* @return string
**/
func (s Item) ToBase64(atribs ...string) string {
	return s.Result.ToBase64(atribs...)
}

/**
* FromBase64: The text at the path decoded from base64 (as it is when it is not base64).
* @param atribs ...string
* @return string
**/
func (s Item) FromBase64(atribs ...string) string {
	return s.Result.FromBase64(atribs...)
}

/**
* Int: The value at the path of Result as int; 0 when missing or not a number.
* @param atribs ...string
* @return int
**/
func (s Item) Int(atribs ...string) int {
	return s.Result.Int(atribs...)
}

/**
* Int64: The value at the path of Result as int64; 0 when missing or not a number.
* @param atribs ...string
* @return int64
**/
func (s Item) Int64(atribs ...string) int64 {
	return s.Result.Int64(atribs...)
}

/**
* Num: The value at the path of Result as float64; 0 when missing or not a number.
* @param atribs ...string
* @return float64
**/
func (s Item) Num(atribs ...string) float64 {
	return s.Result.Num(atribs...)
}

/**
* Bool: The value at the path of Result as bool; false when missing or not a bool.
* @param atribs ...string
* @return bool
**/
func (s Item) Bool(atribs ...string) bool {
	return s.Result.Bool(atribs...)
}

/**
* Byte: The value at the path of Result as bytes: []byte and texts as they are, anything else as JSON.
* @param atribs ...string
* @return []byte, error
**/
func (s Item) Byte(atribs ...string) ([]byte, error) {
	return s.Result.Byte(atribs...)
}

/**
* Time: The value at the path of Result as a time; the current time when missing or unreadable.
* @param atribs ...string
* @return time.Time
**/
func (s Item) Time(atribs ...string) time.Time {
	return s.Result.Time(atribs...)
}

/**
* Json: The object at the key of Result; an empty one when missing.
* @param atrib string
* @return Json
**/
func (s Item) Json(atrib string) Json {
	return s.Result.Json(atrib)
}

/**
* Array: The list at the key of Result; empty when missing.
* @param atrib string
* @return []interface{}
**/
func (s Item) Array(atrib string) []interface{} {
	return s.Result.Array(atrib)
}

/**
* ArrayStr: The value at the path of Result as a list of texts; empty when missing.
* @param atribs ...string
* @return []string
**/
func (s Item) ArrayStr(atribs ...string) []string {
	return s.Result.ArrayStr(atribs...)
}

/**
* ArrayInt: The value at the path of Result as a list of ints, without the items that are not numbers.
* @param atribs ...string
* @return []int
**/
func (s Item) ArrayInt(atribs ...string) []int {
	return s.Result.ArrayInt(atribs...)
}

/**
* ArrayInt64: The value at the path of Result as a list of int64, without the items that are not numbers.
* @param atribs ...string
* @return []int64
**/
func (s Item) ArrayInt64(atribs ...string) []int64 {
	return s.Result.ArrayInt64(atribs...)
}

/**
* ArrayJson: The value at the path of Result as a list of objects, without the items that are not objects.
* @param atribs ...string
* @return []Json
**/
func (s Item) ArrayJson(atribs ...string) []Json {
	return s.Result.ArrayJson(atribs...)
}

/**
* Get: The value of the key of Result; nil when missing.
* @param key string
* @return interface{}
**/
func (s Item) Get(key string) interface{} {
	return s.Result.Get(key)
}

/**
* Set: Sets a value in the key of Result ("a->b" sets a nested one); a nil Result is created.
* @param key string, val interface{}
**/
func (s *Item) Set(key string, val interface{}) {
	if s.Result == nil {
		s.Result = Json{}
	}

	s.Result.Set(key, val)
}

/**
* Delete: Removes the keys from Result.
* @param keys []string
* @return bool: true when at least one existed
**/
func (s Item) Delete(keys []string) bool {
	return s.Result.Delete(keys)
}

/**
* Exist: Whether Result has the key.
* @param key string
* @return bool
**/
func (s Item) Exist(key string) bool {
	return s.Result.Exist(key)
}

/**
* From: An in-memory query (Wheres) over Result as its only row, with alias as.
* @param as string
* @return *Wheres
**/
func (s Item) From(as string) *Wheres {
	return From([]Json{s.Result}, as)
}

/**
* Items: The result of several records: Ok when there is at least one, Count and the records in Result.
**/
type Items struct {
	Ok     bool   `json:"ok"`
	Count  int    `json:"count"`
	Result []Json `json:"result"`
}

/**
* NewItems: Wraps a list of records; Ok is true when there is at least one.
* @param data []Json
* @return Items
**/
func NewItems(data []Json) Items {
	result := Items{
		Count:  len(data),
		Result: data,
	}
	result.Ok = result.Count > 0
	return result
}

/**
* ToByte: The items encoded as JSON.
* @return []byte, error
**/
func (s Items) ToByte() ([]byte, error) {
	return json.Marshal(s)
}

/**
* ToJson: The items as a Json {ok, count, result}; empty when they cannot be encoded.
* @return Json
**/
func (s Items) ToJson() Json {
	bt, err := s.ToByte()
	if err != nil {
		return Json{}
	}

	var result Json
	err = decodeJSON(bt, &result)
	if err != nil {
		return Json{}
	}
	return result
}

/**
* ToString: The items as JSON text.
* @return string
**/
func (s Items) ToString() string {
	return s.ToJson().ToString()
}

/**
* Add: Appends one or more records and updates Count and Ok.
* @param item ...Json
**/
func (s *Items) Add(item ...Json) {
	if s.Result == nil {
		s.Result = make([]Json, 0)
	}
	s.Result = append(s.Result, item...)
	s.Count = len(s.Result)
	s.Ok = s.Count > 0
}

/**
* AddMany: Appends a list of records and updates Count and Ok; an empty list changes nothing.
* @param items []Json
**/
func (s *Items) AddMany(items []Json) {
	if len(items) == 0 {
		return
	}
	if s.Result == nil {
		s.Result = make([]Json, 0, len(items))
	}
	s.Result = append(s.Result, items...)
	s.Count = len(s.Result)
	s.Ok = s.Count > 0
}

/**
* ToMap: The items as a map {ok, count, result}; the records are the same maps, not copies.
* @return map[string]interface{}
**/
func (s *Items) ToMap() map[string]interface{} {
	result := make(map[string]interface{})
	result["ok"] = s.Ok
	result["count"] = s.Count
	items := make([]map[string]interface{}, 0, len(s.Result))
	for _, item := range s.Result {
		items = append(items, item.ToMap())
	}

	result["result"] = items
	return result
}

/**
* ValAny: The value at the path of item idx (0-based) as it is stored; def when missing or idx is out of range.
* @param idx int, def any, atribs ...string
* @return interface{}
**/
func (s *Items) ValAny(idx int, def any, atribs ...string) interface{} {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValAny(def, atribs...)
}

/**
* ValStr: The value at the path of item idx (0-based) as text; def when missing or idx is out of range.
* @param idx int, def string, atribs ...string
* @return string
**/
func (s *Items) ValStr(idx int, def string, atribs ...string) string {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValStr(def, atribs...)
}

/**
* ValInt: The value at the path of item idx (0-based) as int; def when missing or idx is out of range or not a number.
* @param idx int, def int, atribs ...string
* @return int
**/
func (s *Items) ValInt(idx int, def int, atribs ...string) int {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValInt(def, atribs...)
}

/**
* ValInt64: The value at the path of item idx (0-based) as int64; def when missing or idx is out of range or not a number.
* @param idx int, def int64, atribs ...string
* @return int64
**/
func (s *Items) ValInt64(idx int, def int64, atribs ...string) int64 {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValInt64(def, atribs...)
}

/**
* ValNum: The value at the path of item idx (0-based) as float64; def when missing or idx is out of range or not a number.
* @param idx int, def float64, atribs ...string
* @return float64
**/
func (s *Items) ValNum(idx int, def float64, atribs ...string) float64 {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValNum(def, atribs...)
}

/**
* ValBool: The value at the path of item idx (0-based) as bool; def when missing or idx is out of range or not a bool.
* @param idx int, def bool, atribs ...string
* @return bool
**/
func (s *Items) ValBool(idx int, def bool, atribs ...string) bool {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValBool(def, atribs...)
}

/**
* ValTime: The value at the path of item idx (0-based) as a time; def when missing or idx is out of range or unreadable.
* @param idx int, def time.Time, atribs ...string
* @return time.Time
**/
func (s *Items) ValTime(idx int, def time.Time, atribs ...string) time.Time {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValTime(def, atribs...)
}

/**
* ValJson: The value at the path of item idx (0-based) as an object; def when missing or idx is out of range or not an object.
* @param idx int, def Json, atribs ...string
* @return Json
**/
func (s *Items) ValJson(idx int, def Json, atribs ...string) Json {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.ValJson(def, atribs...)
}

/**
* ValArray: The value at the path of item idx (0-based) as a list; def when missing or idx is out of range or not a list.
* @param idx int, def []interface{}, atribs ...string
* @return []interface{}
**/
func (s *Items) ValArray(idx int, def []interface{}, atribs ...string) []interface{} {
	if s.at(idx) == nil {
		return def
	}

	return s.at(idx).ValArray(def, atribs...)
}

/**
* Any: The value at the path of item idx (0-based) as it is stored; def when missing or idx is out of range.
* @param idx int, def interface{}, atribs ...string
* @return interface{}
**/
func (s *Items) Any(idx int, def interface{}, atribs ...string) interface{} {
	item := s.at(idx)
	if item == nil {
		return def
	}

	return item.Any(def, atribs...)
}

/**
* Str: The value at the path of item idx (0-based) as text; empty when missing or idx is out of range.
* @param dx int, atribs ...string
* @return string
**/
func (s Items) Str(dx int, atribs ...string) string {
	item := s.at(dx)
	if item == nil {
		return ""
	}

	return item.Str(atribs...)
}

/**
* String: Same as Str.
* @param idx int, atribs ...string
* @return string
**/
func (s Items) String(idx int, atribs ...string) string {
	return s.Str(idx, atribs...)
}

/**
* Int: The value at the path of item idx (0-based) as int; 0 when missing or idx is out of range or not a number.
* @param idx int, atribs ...string
* @return int
**/
func (s Items) Int(idx int, atribs ...string) int {
	item := s.at(idx)
	if item == nil {
		return 0
	}

	return item.Int(atribs...)
}

/**
* Int64: The value at the path of item idx (0-based) as int64; 0 when missing or idx is out of range or not a number.
* @param idx int, atribs ...string
* @return int64
**/
func (s Items) Int64(idx int, atribs ...string) int64 {
	item := s.at(idx)
	if item == nil {
		return 0
	}

	return item.Int64(atribs...)
}

/**
* Num: The value at the path of item idx (0-based) as float64; 0 when missing or idx is out of range or not a number.
* @param idx int, atribs ...string
* @return float64
**/
func (s Items) Num(idx int, atribs ...string) float64 {
	item := s.at(idx)
	if item == nil {
		return 0
	}

	return item.Num(atribs...)
}

/**
* Bool: The value at the path of item idx (0-based) as bool; false when missing or idx is out of range or not a bool.
* @param idx int, atribs ...string
* @return bool
**/
func (s Items) Bool(idx int, atribs ...string) bool {
	item := s.at(idx)
	if item == nil {
		return false
	}

	return item.Bool(atribs...)
}

/**
* Time: The value at the path of item idx (0-based) as a time; the current time when missing or unreadable,
* the zero time when idx is out of range.
* @param idx int, atribs ...string
* @return time.Time
**/
func (s Items) Time(idx int, atribs ...string) time.Time {
	item := s.at(idx)
	if item == nil {
		return time.Time{}
	}

	return item.Time(atribs...)
}

/**
* Json: The object at the key of item idx (0-based); an empty one when missing or idx is out of range.
* @param idx int, atrib string
* @return Json
**/
func (s Items) Json(idx int, atrib string) Json {
	item := s.at(idx)
	if item == nil {
		return Json{}
	}

	return item.Json(atrib)
}

/**
* Array: The list at the key of item idx (0-based); empty when missing or idx is out of range.
* @param idx int, atrib string
* @return []interface{}
**/
func (s Items) Array(idx int, atrib string) []interface{} {
	item := s.at(idx)
	if item == nil {
		return []interface{}{}
	}

	return item.Array(atrib)
}

/**
* ArrayStr: The value at the path of item idx (0-based) as a list of texts; empty when missing or idx is out of range.
* @param idx int, atribs ...string
* @return []string
**/
func (s Items) ArrayStr(idx int, atribs ...string) []string {
	item := s.at(idx)
	if item == nil {
		return []string{}
	}

	return item.ArrayStr(atribs...)
}

/**
* ArrayInt: The value at the path of item idx (0-based) as a list of ints, without the items that are not numbers.
* @param idx int, atribs ...string
* @return []int
**/
func (s Items) ArrayInt(idx int, atribs ...string) []int {
	item := s.at(idx)
	if item == nil {
		return []int{}
	}

	return item.ArrayInt(atribs...)
}

/**
* ArrayInt64: The value at the path of item idx (0-based) as a list of int64, without the items that are not numbers.
* @param idx int, atribs ...string
* @return []int64
**/
func (s Items) ArrayInt64(idx int, atribs ...string) []int64 {
	item := s.at(idx)
	if item == nil {
		return []int64{}
	}

	return item.ArrayInt64(atribs...)
}

/**
* ArrayJson: The value at the path of item idx (0-based) as a list of objects, without the items that are not objects.
* @param idx int, atribs ...string
* @return []Json
**/
func (s Items) ArrayJson(idx int, atribs ...string) []Json {
	item := s.at(idx)
	if item == nil {
		return []Json{}
	}

	return item.ArrayJson(atribs...)
}

/**
* Get: The value of the key of item idx (0-based); nil when missing or idx is out of range.
* @param idx int, key string
* @return interface{}
**/
func (s Items) Get(idx int, key string) interface{} {
	item := s.at(idx)
	if item == nil {
		return nil
	}

	return item.Get(key)
}

/**
* Set: Sets a value in the key of item idx (0-based); idx out of range is ignored.
* @param idx int, key string, val interface{}
**/
func (s *Items) Set(idx int, key string, val interface{}) {
	item := s.at(idx)
	if item == nil {
		return
	}

	item.Set(key, val)
}

/**
* Delete: Removes the keys from item idx (0-based); true when at least one existed.
* @param idx int, keys []string
* @return bool
**/
func (s *Items) Delete(idx int, keys []string) bool {
	item := s.at(idx)
	if item == nil {
		return false
	}

	return item.Delete(keys)
}

/**
* Exist: Whether item idx (0-based) has the key; false when idx is out of range.
* @param idx int, key string
* @return bool
**/
func (s Items) Exist(idx int, key string) bool {
	item := s.at(idx)
	if item == nil {
		return false
	}

	return item.Exist(key)
}

/**
* One: The item at idx, 1-based: 1 is the first (so is 0), a negative counts from the end (-1 is the last).
* Unlike Wheres.One, which is 0-based. Error when out of range.
* @param idx int
* @return Item, error
**/
func (s Items) One(idx int) (Item, error) {
	n := len(s.Result)
	if idx < 0 {
		idx = n + idx
	} else if idx > 0 {
		idx = idx - 1
	}

	if idx < 0 || idx >= n {
		return Item{}, errors.New(MSG_INDEX_OUT_OF_RANGE)
	}

	return NewItem(s.Result[idx]), nil
}

/**
* First: The first item; error when there are none.
* @return Item, error
**/
func (s *Items) First() (Item, error) {
	return s.One(1)
}

/**
* Last: The last item; error when there are none.
* @return Item, error
**/
func (s *Items) Last() (Item, error) {
	return s.One(-1)
}

/**
* at: The record idx (0-based) of Result, or nil when it is out of range.
* @param idx int
* @return Json
**/
func (s Items) at(idx int) Json {
	if idx < 0 || idx >= len(s.Result) {
		return nil
	}
	return s.Result[idx]
}

/**
* ToList: The items as one page of a paginated list: all is the total of records, page the page number (1-based)
* and rows its size; Start and End are the positions of the page in the total.
* @param all, page, rows int
* @return List
**/
func (s *Items) ToList(all, page, rows int) List {
	var start int
	var end int
	count := s.Count

	if count <= 0 {
		start = 0
		end = 0
	} else {
		offset := (page - 1) * rows

		if offset > 0 {
			start = offset + 1
			end = offset + count
		} else {
			start = 1
			end = count
		}
	}

	return List{
		Rows:   rows,
		All:    all,
		Count:  count,
		Page:   page,
		Start:  start,
		End:    end,
		Result: s.Result,
	}
}

/**
* From: An in-memory query (Wheres) over Result, with alias as.
* @param as string
* @return *Wheres
**/
func (s Items) From(as string) *Wheres {
	return From(s.Result, as)
}

/**
* List: One page of a query: Rows is the page size, All the total of records, Count the ones of this page,
* Page its number and Start/End its positions in the total.
**/
type List struct {
	Rows   int    `json:"rows"`
	All    int    `json:"all"`
	Count  int    `json:"count"`
	Page   int    `json:"page"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Result []Json `json:"result"`
}

/**
* ToByte: The list encoded as JSON.
* @return []byte, error
**/
func (s *List) ToByte() ([]byte, error) {
	return json.Marshal(s)
}

/**
* ToJson: The list as a Json; empty when it cannot be encoded.
* @return Json
**/
func (s *List) ToJson() Json {
	bt, err := s.ToByte()
	if err != nil {
		return Json{}
	}

	var result Json
	err = decodeJSON(bt, &result)
	if err != nil {
		return Json{}
	}
	return result
}

/**
* ToString: The list as JSON text.
* @return string
**/
func (s *List) ToString() string {
	return s.ToJson().ToString()
}

/**
* ToMap: The list as a map with its JSON keys; the records are the same maps, not copies.
* @return map[string]interface{}
**/
func (s *List) ToMap() map[string]interface{} {
	return map[string]interface{}{
		"rows":   s.Rows,
		"all":    s.All,
		"count":  s.Count,
		"page":   s.Page,
		"start":  s.Start,
		"end":    s.End,
		"result": s.Result,
	}
}

/**
* From: An in-memory query (Wheres) over Result, with alias as.
* @param as string
* @return *Wheres
**/
func (s List) From(as string) *Wheres {
	return From(s.Result, as)
}
