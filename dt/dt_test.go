package dt

import (
	"reflect"
	"testing"
	"time"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

const big = int64(1<<60 + 1) // a float64 can't hold it

/**
* loadCache: Opens the cache in memory, with PRODUCTION true, and closes it when the test ends
* @param t *testing.T
**/
func loadCache(t *testing.T) {
	t.Helper()
	envar.Set("REDIS_HOST", "")
	envar.SetBool("PRODUCTION", true)
	if err := cache.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		envar.SetBool("PRODUCTION", true)
		cache.Close()
	})
}

/**
* checkRead: Checks that value comes back the same from the object of Up and from the cache, and that it is refused
* when it was stored with another type
* @param t *testing.T, value T, read func(*Object) (T, error)
**/
func checkRead[T any](t *testing.T, value T, read func(*Object) (T, error)) {
	t.Helper()
	obj, err := Up("value", value)
	if err != nil {
		t.Fatalf("%T: %v", value, err)
	}
	for name, obj := range map[string]*Object{"Up": obj, "Get": Get("value")} {
		if got, err := read(obj); err != nil || !reflect.DeepEqual(got, value) {
			t.Errorf("%s %T: %v, %v; want %v", name, value, got, err, value)
		}
	}

	type other struct{ A chan int }
	if _, err := read(&Object{Type: "dt.other", Value: other{}, Ok: true}); err == nil {
		t.Errorf("%T: read from another type", value)
	}
}

/**
* TestRoundTrip: Checks that every type comes back from the cache as it was stored
* @param t *testing.T
**/
func TestRoundTrip(t *testing.T) {
	loadCache(t)
	now := time.Date(2026, 12, 29, 10, 20, 30, 123456789, time.UTC)
	row := et.Json{"id": big, "name": "x", "price": 1.5, "tags": []any{"a", big}}

	checkRead(t, []byte("hola"), (*Object).Byte)
	checkRead(t, "hola", (*Object).String)
	checkRead(t, 5, (*Object).Int)
	checkRead(t, big, (*Object).Int64)
	checkRead(t, 5.5, (*Object).Float)
	checkRead(t, true, (*Object).Bool)
	checkRead(t, now, (*Object).Time)
	checkRead(t, 90*time.Second, (*Object).Duration)
	checkRead(t, []any{"x", big, 1.5}, (*Object).Array)
	checkRead(t, row, (*Object).Json)
	checkRead(t, et.Item{Ok: true, Result: row}, (*Object).Item)
	checkRead(t, et.Items{Ok: true, Count: 1, Result: []et.Json{row}}, (*Object).Items)
	checkRead(t, et.List{Rows: 10, All: 1, Count: 1, Page: 1, Start: 1, End: 1, Result: []et.Json{row}}, (*Object).List)
	checkRead(t, []string{"a", "b"}, (*Object).ArrayStr)
	checkRead(t, []int{1, 2}, (*Object).ArrayInt)
	checkRead(t, []int64{1, big}, (*Object).ArrayInt64)
	checkRead(t, []float64{1, 2.5}, (*Object).ArrayFloat)
	checkRead(t, []time.Time{now}, (*Object).ArrayTime)
	checkRead(t, []time.Duration{time.Second}, (*Object).ArrayDuration)
	checkRead(t, []et.Json{row}, (*Object).ArrayJson)
}

/**
* TestJsonOfOthers: Checks that Json and Array also read structs and typed lists, and that a text is not taken as bytes
* @param t *testing.T
**/
func TestJsonOfOthers(t *testing.T) {
	loadCache(t)
	type user struct {
		Id int64 `json:"id"`
	}
	up := func(value any) []*Object {
		obj, err := Up("value", value)
		if err != nil {
			t.Fatal(err)
		}
		return []*Object{obj, Get("value")}
	}

	for _, obj := range up(user{Id: big}) {
		if got, err := obj.Json(); err != nil || got["id"] != big {
			t.Errorf("struct: %v, %v", got, err)
		}
	}
	for _, obj := range up([]string{"a"}) {
		if got, err := obj.Array(); err != nil || !reflect.DeepEqual(got, []any{"a"}) {
			t.Errorf("list: %v, %v", got, err)
		}
	}
	for _, obj := range up(`{"a":1}`) {
		if _, err := obj.Json(); err == nil {
			t.Error("a text was read as an object")
		}
		if _, err := obj.Byte(); err == nil {
			t.Error("a text was read as bytes")
		}
	}
	for _, obj := range up([]byte("hola")) {
		if _, err := obj.String(); err == nil {
			t.Error("bytes were read as a text")
		}
	}
}

/**
* TestMissing: Checks that Get never gives nil and that an empty value or Drop removes the key
* @param t *testing.T
**/
func TestMissing(t *testing.T) {
	loadCache(t)
	cache.Set(keyOf("null"), "null", time.Minute)
	cache.Set(keyOf("broken"), "{", time.Minute)
	for _, key := range []string{"none", "null", "broken"} {
		if obj := Get(key); obj == nil || obj.Ok {
			t.Errorf("%s: %v", key, obj)
		}
	}

	for _, empty := range []any{et.Json{}, et.Item{}, et.Items{}, et.List{}} {
		if _, err := Up("value", "x"); err != nil {
			t.Fatal(err)
		}
		if obj, err := Up("value", empty); err != nil || obj.Ok || Get("value").Ok {
			t.Errorf("%T: %v, %v", empty, obj, err)
		}
	}

	if _, err := Up("value", "x"); err != nil {
		t.Fatal(err)
	}
	if err := Drop("value"); err != nil || Get("value").Ok {
		t.Errorf("Drop: %v", err)
	}
}

/**
* TestUpError: Checks that Up reports a value that is not JSON and a cache that is not loaded
* @param t *testing.T
**/
func TestUpError(t *testing.T) {
	loadCache(t)
	if obj, err := Up("value", make(chan int)); err == nil || obj == nil || obj.Ok {
		t.Errorf("chan: %v, %v", obj, err)
	}
	if cache.Exists(keyOf("value")) {
		t.Error("something was stored")
	}

	cache.Close()
	obj, err := Up("value", 5)
	if err == nil {
		t.Error("no error without cache")
	}
	if got, err := obj.Int(); err != nil || got != 5 {
		t.Errorf("the object lost its value: %v, %v", got, err)
	}
}

/**
* TestNotProduction: Checks that with PRODUCTION false the cache is neither written nor read
* @param t *testing.T
**/
func TestNotProduction(t *testing.T) {
	loadCache(t)
	if _, err := Up("value", "old"); err != nil {
		t.Fatal(err)
	}

	envar.SetBool("PRODUCTION", false)
	obj, err := Up("value", "new")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := obj.String(); err != nil || got != "new" {
		t.Errorf("Up: %q, %v", got, err)
	}
	if Get("value").Ok {
		t.Error("Get read the cache")
	}

	cache.Close()
	if _, err := Up("value", et.Json{}); err != nil {
		t.Errorf("empty: %v", err)
	}
	if err := Drop("value"); err != nil {
		t.Errorf("Drop: %v", err)
	}
}
