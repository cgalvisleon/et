package dt

import (
	"testing"

	"github.com/cgalvisleon/et/cache"
	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

// TestGetObject checks that what Up stores comes back whatever its type is, not only a []byte.
func TestGetObject(t *testing.T) {
	envar.Set("REDIS_HOST", "")
	envar.Set("PRODUCTION", true)
	if err := cache.Load(); err != nil {
		t.Fatal(err)
	}

	type row struct {
		A int64  `json:"a"`
		B string `json:"b"`
	}
	const big = int64(1<<60 + 1)
	want := row{A: big, B: "x"}
	for name, value := range map[string]any{
		"bytes":  []byte(`{"a":1152921504606846977,"b":"x"}`),
		"json":   et.Json{"a": big, "b": "x"},
		"struct": want,
	} {
		Up(name, value)
		var got row
		if ok, err := GetObject(name, &got); err != nil || !ok || got != want {
			t.Errorf("%s: %v, %v, %v", name, got, ok, err)
		}
	}

	Up("text", "hola")
	var text string
	if ok, err := GetObject("text", &text); err != nil || !ok || text != "hola" {
		t.Errorf("text: %q, %v, %v", text, ok, err)
	}

	if err := Drop("json"); err != nil {
		t.Fatal(err)
	}
	var gone row
	if ok, err := GetObject("json", &gone); err != nil || ok {
		t.Errorf("dropped: %v, %v", ok, err)
	}
}
