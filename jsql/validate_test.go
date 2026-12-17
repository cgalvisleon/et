package jsql

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

// noDriver: a driver that only tells whether it has schemas, enough to define models
type noDriver struct{ Driver }

func (noDriver) UseSchema() bool { return true }

/**
* newTestDB: A DB without connection, enough to define models.
* @param t *testing.T
* @return *DB
**/
func newTestDB(t *testing.T) *DB {
	t.Helper()
	Register("none", noDriver{})
	db, err := NewDB(ConnectParams{Driver: "none", Host: "local", Name: "rules", Connection: &SqliteConection{File: "rules.db"}})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

/**
* TestValidateDefinition: Rules that are not valid fail when they are defined, in a column, in a detail and in code, and
* leave the model as it was.
**/
func TestValidateDefinition(t *testing.T) {
	db := newTestDB(t)
	invalid := map[string]Column{
		"unknown rule":    {Name: "a", TypeColumn: COLUMN, TypeData: et.TEXT, Validate: et.Json{"is_mail": true}},
		"invalid pattern": {Name: "a", TypeColumn: COLUMN, TypeData: et.TEXT, Validate: et.Json{"pattern": "("}},
		"required":        {Name: "a", TypeColumn: ATTRIB, TypeData: et.TEXT, Validate: et.Json{"required": true}},
		"template":        {Name: "a", TypeColumn: TEMPLATE, TypeData: et.TEXT, Template: "x", Validate: et.Json{"not_empty": true}},
		"rollup":          {Name: "a", TypeColumn: ROLLUP, TypeData: et.ANY, Validate: et.Json{"not_empty": true}},
	}
	for label, column := range invalid {
		if _, err := db.Define(Define{Schema: "v", Name: "bad", Columns: []Column{column}}); err == nil {
			t.Errorf("%s: accepted in a column", label)
		}
		if column.TypeColumn == TEMPLATE {
			continue
		}
		detail := DefDetail{Name: "items", Keys: map[string]string{"id": "bad_id"}, Columns: []Column{column}}
		if _, err := db.Define(Define{Schema: "v", Name: "bad", Details: []DefDetail{detail}}); err == nil {
			t.Errorf("%s: accepted in a detail", label)
		}
	}

	model, err := db.Define(Define{Schema: "v", Name: "good", Columns: []Column{{Name: "email", TypeColumn: COLUMN, TypeData: et.TEXT}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := model.DefineValidate("other", et.Json{"is_email": true}); err == nil {
		t.Error("a column that is not defined was accepted")
	}
	if err := model.DefineValidate("email", et.Json{"is_email": true}); err != nil {
		t.Fatal(err)
	}
	if err := model.DefineValidate("email", et.Json{"nope": true}); err == nil {
		t.Error("an unknown rule was accepted")
	}
	if got := model.Columns[0].Validate; !reflect.DeepEqual(got, et.Json{"is_email": true}) || model.rules == nil {
		t.Errorf("the failed definition changed the rules: %v", got)
	}
	if err := model.DefineValidate("email", et.Json{}); err != nil || model.rules != nil {
		t.Errorf("empty rules do not remove them: %v %v", err, model.rules)
	}
}

/**
* TestValidateJson: The rules go and come back in the json of the model, LoadModel and Replace included, and a model
* without rules has no validate key.
**/
func TestValidateJson(t *testing.T) {
	db := newTestDB(t)
	var define Define
	err := json.Unmarshal([]byte(`{"schema": "v", "name": "users", "columns": [
		{"name": "id", "type_column": "column", "type_data": "key"},
		{"name": "state", "type_column": "atrib", "type_data": "text", "validate": {"values": ["on", "off"], "max_length": 3}}]}`), &define)
	if err != nil {
		t.Fatal(err)
	}
	model, err := db.Define(define)
	if err != nil {
		t.Fatal(err)
	}

	def := model.ToJson()
	columns := def["columns"].([]et.Json)
	if columns[0].IsExist("validate") || !columns[1].IsExist("validate") {
		t.Errorf("columns = %v", columns)
	}
	if bt, _ := json.Marshal(model.Columns[0]); string(bt) != `{"name":"id","type_column":"column","type_data":"key","default":null}` {
		t.Errorf("a column without rules changed its json: %s", bt)
	}

	invalid := et.Json{"state": "xx"}
	loaded, err := db.LoadModel("v", def)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRules(loaded.rules, nil, invalid); !errors.Is(err, ErrInvalidData) {
		t.Errorf("LoadModel: %v", err)
	}
	other := db.NewModel("v", "other", 1, "")
	other.Replace(loaded)
	if err := checkRules(other.rules, nil, invalid); !errors.Is(err, ErrInvalidData) {
		t.Errorf("Replace: %v", err)
	}

	columns[1]["validate"] = et.Json{"nope": true}
	if _, err := db.LoadModel("v", def); err == nil {
		t.Error("LoadModel accepted an unknown rule")
	}
}

/**
* TestRuledValues: The nested keys of a record are applied over a copy of its fields, without touching the record.
**/
func TestRuledValues(t *testing.T) {
	rules, err := compileRules([]*Column{
		{Name: "a", TypeColumn: ATTRIB, Validate: et.Json{"no_code": true}},
		{Name: "a->b->c", TypeColumn: ATTRIB, Validate: et.Json{"no_code": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ record, want string }{
		{`{}`, `{}`},
		{`{"a": null}`, `{"a": null}`},
		{`{"a->b": 1}`, `{"a": {"b": 1}}`},
		{`{"a": {"x": 1}, "a->b": {"c": 2}, "a->b->d": 3}`, `{"a": {"x": 1, "b": {"c": 2, "d": 3}}, "a->b->c": 2}`},
		{`{"a": "text", "a->b->c": 1}`, `{"a": {"b": {"c": 1}}, "a->b->c": 1}`},
		{`{"a": [1, 2], "a->0": 5, "a->-1": 6, "a->9": 7}`, `{"a": [5, 6, 7]}`},
		{`{"z->b": 1}`, `{}`},
	}
	for _, c := range cases {
		var record, want et.Json
		json.Unmarshal([]byte(c.record), &record)
		json.Unmarshal([]byte(c.want), &want)
		got := ruledValues(rules, record)
		if got.ToString() != want.ToString() {
			t.Errorf("%s: got %s, want %s", c.record, got.ToString(), want.ToString())
		}
		var same et.Json
		json.Unmarshal([]byte(c.record), &same)
		if record.ToString() != same.ToString() {
			t.Errorf("%s: the record changed: %s", c.record, record.ToString())
		}
	}
}

/**
* TestValidateText: A column of text with rules takes neither an object nor a list, of any type; the other values, the
* other types of column and a column without rules stay as they were.
**/
func TestValidateText(t *testing.T) {
	anyText := et.Json{"pattern": "."} // validator does not apply it to an object
	columns := []*Column{{Name: "free", TypeColumn: COLUMN, TypeData: et.TEXT}}
	texts := []et.TypeData{et.TEXT, et.KEY, et.MEMO}
	others := []et.TypeData{et.JSON, et.ANY, et.ARRAY, et.ARRAY_STRING}
	for _, tp := range append(texts, others...) {
		columns = append(columns, &Column{Name: string(tp), TypeColumn: ATTRIB, TypeData: tp, Validate: anyText})
	}
	rules, err := compileRules(columns)
	if err != nil {
		t.Fatal(err)
	}

	notTexts := []any{et.Json{"a": "x"}, map[string]any{"a": "x"}, et.Json{}, []any{"x"}, []et.Json{{"a": "x"}}, []string{"x"},
		[]int{1}, []float64{1}, []map[string]any{{"a": "x"}}, map[string]string{"a": "x"}}
	for _, value := range notTexts {
		for _, tp := range texts {
			err := checkRules(rules, nil, et.Json{string(tp): value})
			if !errors.Is(err, ErrInvalidData) || !strings.Contains(err.Error(), fmt.Sprintf(MSG_VALIDATE_NOT_TEXT, tp)) {
				t.Errorf("%s with %#v: %v", tp, value, err)
			}
		}
		if err := checkRules(rules, nil, et.Json{"free": value}); err != nil {
			t.Errorf("without rules, %#v: %v", value, err)
		}
	}
	for _, value := range notTexts[:6] { // those that validator knows
		for _, tp := range others {
			if err := checkRules(rules, nil, et.Json{string(tp): value}); err != nil {
				t.Errorf("%s with %#v: %v", tp, value, err)
			}
		}
	}
	for _, value := range []any{"x", 5, int64(5), 2.5, true, time.Now(), nil, []byte("x")} {
		if err := checkRules(rules, nil, et.Json{"text": value}); err != nil {
			t.Errorf("text with %#v: %v", value, err)
		}
	}

	if err := checkRules(rules, nil, et.Json{"text": "x", "text->a": 1}); !errors.Is(err, ErrInvalidData) {
		t.Errorf("a path on a text: %v", err)
	}
	old := et.Json{"text": et.Json{"a": 1}}
	if err := checkRules(rules, old, et.Json{"text": map[string]any{"a": 1}, "key": "x"}); err != nil {
		t.Errorf("an object already stored that does not change: %v", err)
	}
}

/**
* TestValidateConcurrent: Rules are defined while others check data (run with -race).
**/
func TestValidateConcurrent(t *testing.T) {
	model, err := newTestDB(t).Define(Define{Schema: "v", Name: "users", Columns: []Column{
		{Name: "email", TypeColumn: COLUMN, TypeData: et.TEXT, Validate: et.Json{"is_email": true}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rules := model.rules
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			model.DefineValidate("email", et.Json{"max_length": i + 1})
		}()
		go func() {
			defer wg.Done()
			if err := checkRules(rules, nil, et.Json{"email": fmt.Sprint(i)}); err == nil {
				t.Error("the rules already read changed")
			}
		}()
	}
	wg.Wait()
}
