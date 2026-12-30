package envar

import (
	"maps"
	"sync"
	"testing"
)

/**
* restoreConfig: puts back the values in memory when the test ends
* @param t *testing.T
**/
func restoreConfig(t *testing.T) {
	config.mu.RLock()
	saved := maps.Clone(config.values)
	config.mu.RUnlock()
	t.Cleanup(func() { config.load(saved) })
}

/**
* TestLoad: checks that the loaded names are found in any case and that the given map is copied
* @param t *testing.T
**/
func TestLoad(t *testing.T) {
	restoreConfig(t)
	values := map[string]interface{}{"envar_test_port": 3500}
	if err := Load(values); err != nil {
		t.Fatal(err)
	}

	values["envar_test_port"] = 1
	if got := GetInt("ENVAR_TEST_PORT", 0); got != 3500 {
		t.Errorf("GetInt = %d, want 3500", got)
	}
}

/**
* TestList: checks that List gives a copy: changing it does not change the values in memory
* @param t *testing.T
**/
func TestList(t *testing.T) {
	restoreConfig(t)
	SetStr("ENVAR_TEST_LIST", "a")
	values, err := List()
	if err != nil {
		t.Fatal(err)
	}

	values["ENVAR_TEST_LIST"] = "b"
	if got := GetStr("ENVAR_TEST_LIST", ""); got != "a" {
		t.Errorf("GetStr = %s, want a", got)
	}
}

/**
* TestLoadConcurrent: reads and writes while loading; it needs -race
* @param t *testing.T
**/
func TestLoadConcurrent(t *testing.T) {
	restoreConfig(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 200 {
				Load(map[string]interface{}{"ENVAR_TEST_A": i})
				GetInt("ENVAR_TEST_A", 0)
				SetInt("ENVAR_TEST_B", i)
				List()
			}
		})
	}
	wg.Wait()
}

/**
* TestGetDefault: checks that Get returns def, every time, for a missing or empty variable
* @param t *testing.T
**/
func TestGetDefault(t *testing.T) {
	restoreConfig(t)
	for range 2 {
		if got := Get("ENVAR_TEST_MISSING", 7); got != 7 {
			t.Errorf("Get = %v, want 7", got)
		}
	}

	SetStr("ENVAR_TEST_EMPTY", "")
	if got := Get("ENVAR_TEST_EMPTY", "def"); got != "def" {
		t.Errorf("Get = %v, want def", got)
	}
}

/**
* TestValidate: checks the variables with and without value
* @param t *testing.T
**/
func TestValidate(t *testing.T) {
	restoreConfig(t)
	SetStr("ENVAR_TEST_SET", "x")
	if err := Validate([]string{"ENVAR_TEST_SET"}); err != nil {
		t.Error(err)
	}

	if err := Validate([]string{"ENVAR_TEST_SET", "ENVAR_TEST_MISSING"}); err == nil {
		t.Error("Validate must fail without ENVAR_TEST_MISSING")
	}
}
