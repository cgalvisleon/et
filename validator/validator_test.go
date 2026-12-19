package validator

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

/**
* check: Validates value as the field "x" of a validator built by define and compares the answer.
* @param t *testing.T, name string, define func(*Condition), value any, want bool
**/
func check(t *testing.T, name string, define func(*Condition), value any, want bool) {
	t.Helper()
	condition := New().Field("x")
	define(condition)
	ok, err := condition.Validate(et.Json{"x": value})
	if ok != want || (err == nil) != want {
		t.Errorf("%s(%#v) = %v, %v; want %v", name, value, ok, err, want)
	}
}

/**
* TestExistingConditions: What the conditions of before F-74 accept and reject, which must not change
**/
func TestExistingConditions(t *testing.T) {
	required := func(c *Condition) { c.Required() }
	notEmpty := func(c *Condition) { c.NotEmpty() }
	between := func(c *Condition) { c.Between(0, 10) }
	length := func(c *Condition) { c.MinLength(2).MaxLength(3) }
	pattern := func(c *Condition) { c.Pattern(`^[a-z]+$`) }
	values := func(c *Condition) { c.Values("a", 1) }
	email := func(c *Condition) { c.IsEmail() }
	phone := func(c *Condition) { c.IsPhone() }
	letters := func(c *Condition) { c.IsLetters() }
	password := func(c *Condition) { c.IsLetters().IsNumbers().IsSpecialCharacters() }

	for _, tc := range []struct {
		name   string
		define func(*Condition)
		value  any
		want   bool
	}{
		{"required", required, "a", true},
		{"required", required, "", false},
		{"required", required, " ", true},
		{"required", required, 0, false},
		{"required", required, false, false},
		{"required", required, nil, false},
		{"required", required, time.Time{}, false},
		{"required", required, []any{}, false},
		{"required", required, et.Json{}, false},
		{"notEmpty", notEmpty, " ", false},
		{"notEmpty", notEmpty, nil, true},
		{"notEmpty", notEmpty, 0, true},
		{"notEmpty", notEmpty, []any{""}, true},
		{"between", between, 0, true},
		{"between", between, int64(10), true},
		{"between", between, 10.5, false},
		{"between", between, -1, false},
		{"between", between, "99", true},
		{"length", length, "ab", true},
		{"length", length, "a", false},
		{"length", length, "abcd", false},
		{"length", length, []any{"abcdef", 1}, true},
		{"length", length, []string{"ab"}, false},
		{"length", length, []byte("abcd"), false},
		{"length", length, et.Json{"a": 1}, false},
		{"pattern", pattern, "abc", true},
		{"pattern", pattern, "ab1", false},
		{"pattern", pattern, "", false},
		{"pattern", pattern, 5, true},
		{"values", values, "a", true},
		{"values", values, 1.0, true},
		{"values", values, "b", false},
		{"values", values, []any{"a", 1}, true},
		{"values", values, []any{"a", "b"}, false},
		{"values", values, nil, true},
		{"email", email, "ana.gil+x@mail.example.com", true},
		{"email", email, "a_b%c-d@x-y.co", true},
		{"email", email, "ana@example", false},
		{"email", email, "ana example.com", false},
		{"email", email, "", false},
		{"email", email, nil, true},
		{"email", email, 5, true},
		{"phone", phone, "3001234567", true},
		{"phone", phone, "0000000000", true},
		{"phone", phone, "+573001234567", false},
		{"phone", phone, "300 123 4567", false},
		{"phone", phone, "", false},
		{"phone", phone, 3001234567, true},
		{"letters", letters, "a1; DROP", true},
		{"letters", letters, "123", false},
		{"password", password, "ñ1!", true},
		{"password", password, "a1", false},
		{"unknown type", func(*Condition) {}, struct{}{}, false},
	} {
		check(t, tc.name, tc.define, tc.value, tc.want)
	}
}

/**
* TestValidator: The rules of the whole validator: not empty, required fields that do not come and undeclared keys
**/
func TestValidator(t *testing.T) {
	if ok, err := New().NotEmpty().Validate(et.Json{}); ok || err == nil || err.Error() != MSG_VALIDATOR_EMPTY {
		t.Errorf("NotEmpty = %v, %v", ok, err)
	}
	if ok, _ := New().Field("a").Required().Validate(et.Json{"b": 1}); ok {
		t.Error("a missing required field passed")
	}
	if ok, err := New().Field("a").NotEmpty().Validate(et.Json{"b": 1}); !ok {
		t.Errorf("an undeclared key failed: %v", err)
	}
	if ok, _ := New().Field("a").Pattern("(").Validate(et.Json{"a": "x"}); ok {
		t.Error("an invalid pattern passed")
	}
}

/**
* TestValuesMessage: The error of values shows at most the first ten allowed values (F-67, N1)
**/
func TestValuesMessage(t *testing.T) {
	many := make([]any, 200)
	for i := range many {
		many[i] = i
	}
	_, err := New().Field("x").Values(many...).Validate(et.Json{"x": -1})
	if err == nil || err.Error() != fmt.Sprintf(MSG_VALIDATOR_VALUES, "x", "[0 1 2 3 4 5 6 7 8 9 …]") {
		t.Errorf("200 values: %v", err)
	}
	_, err = New().Field("x").Values("a", 1).Validate(et.Json{"x": "b"})
	if err == nil || err.Error() != fmt.Sprintf(MSG_VALIDATOR_VALUES, "x", "[a 1]") {
		t.Errorf("two values: %v", err)
	}
}

/**
* TestByJson: The definition goes to ByJson and comes back the same from ToJson; what it does not know is an error
**/
func TestByJson(t *testing.T) {
	def := et.Json{"not_empty": true, "fields": et.Json{
		"a": et.Json{"required": true, "not_empty": true, "is_letters": true, "is_numbers": true, "is_special_characters": true},
		"b": et.Json{"is_email": true, "is_phone": true, "min": 0.0, "max": 5.0, "min_length": 1, "max_length": 9, "pattern": "^a"},
		"c": et.Json{"values": []any{"x", "y"}},
	}}
	s, err := New().ByJson(def)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ToJson(); !reflect.DeepEqual(got, def) {
		t.Errorf("ToJson = %v; want %v", got, def)
	}

	for _, bad := range []et.Json{{"nope": true}, {"pattern": "("}} {
		if _, err := New().ByJson(et.Json{"fields": et.Json{"a": bad}}); err == nil {
			t.Errorf("ByJson(%v) did not fail", bad)
		}
	}
}

/**
* TestValidateFields: Only the named fields are checked; a missing one or one without conditions passes.
**/
func TestValidateFields(t *testing.T) {
	v := New().NotEmpty().Strict().Field("email").Required().IsEmail().Field("age").Min(18).validator
	data := et.Json{"email": "nope", "age": 20, "other": 1}
	for _, names := range [][]string{nil, {"age"}, {"age", "other"}, {"missing"}} {
		if ok, err := v.ValidateFields(data, names...); !ok || err != nil {
			t.Errorf("%v: %v", names, err)
		}
	}
	if ok, err := v.ValidateFields(data, "age", "email"); ok || err == nil {
		t.Error("the invalid email passed")
	}
	if ok, err := v.ValidateFields(et.Json{}, "email"); !ok || err != nil {
		t.Errorf("a field that does not come: %v", err)
	}
}
