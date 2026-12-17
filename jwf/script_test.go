package jwf

import (
	"fmt"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/validator"
)

/**
* TestRun: Run with an et.Json binding changed in place and reassigned, ctx of RunCode, the names of before (str, set,
* omit) and the standard bindings
**/
func TestRun(t *testing.T) {
	record := et.Json{"name": "Ana", "user": et.Json{"email": "a@x.com"}}
	code := `
		NEW.code = "C1";
		const email = NEW.user.Str("email") + "|" + NEW.str("name");
		NEW.set({city: "Bogotá"});
		NEW.omit("name");
		OLD = {replaced: true};
		email + "|" + typeof UUID();
	`
	result, globals, err := Run(code, Bindings(map[string]any{"NEW": record, "OLD": et.Json{}}), "OLD", "NEW")
	if err != nil {
		t.Fatal(err)
	}
	if result != "a@x.com|Ana|string" {
		t.Errorf("result = %v", result)
	}
	if record.Str("code") != "C1" || record.Str("city") != "Bogotá" || record.IsExist("name") {
		t.Errorf("NEW not changed in place: %v", record)
	}
	if !globals.Json("OLD").Bool("replaced") {
		t.Errorf("OLD reassigned not read back: %v", globals)
	}

	value, err := RunCode(`({total: ctx.Int("a") + ctx.b})`, et.Json{"a": 2, "b": 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	object, ok := value.(et.Json)
	if !ok || object.Int("total") != 5 {
		t.Errorf("RunCode = %v (%T)", value, value)
	}

	// if:condition: a list of conditions (WheresField) bound with ctx, in order
	ifCode := `
		const wheres = bind(params.condition, ctx);
		evaluateObject(ctx, wheres);
	`
	condition := []any{et.Json{"age": et.Json{"more_eq": "{{min}}"}}, et.Json{"and": et.Json{"status": et.Json{"eq": "active"}}}}
	for _, tc := range []struct {
		ctx  et.Json
		want bool
	}{
		{et.Json{"min": 18, "age": 20, "status": "active"}, true},
		{et.Json{"min": 18, "age": 20, "status": "archived"}, false},
		{et.Json{"min": 18, "age": 10, "status": "active"}, false},
	} {
		bindings := Bindings(map[string]any{"params": et.Json{"condition": condition}, "bind": bindLike})
		got, err := RunCode(ifCode, tc.ctx, bindings)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("evaluateObject(%v) = %v, want %v", tc.ctx, got, tc.want)
		}
	}
}

// bindLike: {{key}} of ctx in the string values of a list of conditions (bind of jsql, which jwf cannot import)
func bindLike(source any, vars et.Json) any {
	var walk func(value any) any
	walk = func(value any) any {
		switch v := value.(type) {
		case et.Json:
			result := et.Json{}
			for key, item := range v {
				result[key] = walk(item)
			}
			return result
		case []any:
			result := make([]any, len(v))
			for i, item := range v {
				result[i] = walk(item)
			}
			return result
		case string:
			if len(v) > 4 && v[:2] == "{{" && v[len(v)-2:] == "}}" {
				return vars[v[2:len(v)-2]]
			}
		}
		return value
	}
	return walk(source)
}

/**
* TestScriptTimeout: With SetScriptTimeout a script that never ends is interrupted; without it there is no limit.
* @param t *testing.T
**/
func TestScriptTimeout(t *testing.T) {
	SetScriptTimeout(100 * time.Millisecond)
	defer SetScriptTimeout(0)

	start := time.Now()
	_, _, err := Run("while (true) {}", nil)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("not interrupted: %v after %v", err, time.Since(start))
	}
	if value, _, err := Run("1 + 1", nil); err != nil || value != int64(2) {
		t.Errorf("a short script: %v %v", value, err)
	}
}

/**
* TestValidatorInScript: The error of the validator binding reaches the catch of the script, and what is right passes
**/
func TestValidatorInScript(t *testing.T) {
	code := `
		const errorOf = (check) => { try { check(); return ""; } catch (e) { return e.message; } };
		const safe = () => validator().strict().field("name").isName().field("note").noSqlInjection().noCode();
		const byJson = {strict: true, fields: {phone: {is_mobile: true}, tags: {no_sql_injection: true}}};
		[
			errorOf(() => safe().validate({name: "José", note: {text: "O'Brien", tags: ["select a product", 5, null]}})),
			errorOf(() => validator(byJson).validate({phone: "+573001234567", tags: ["a"]})),
			errorOf(() => safe().validate({name: "Ana1"})),
			errorOf(() => safe().validate({note: {tags: ["x'; DROP TABLE t; --"]}})),
			errorOf(() => safe().validate({note: "<script>"})),
			errorOf(() => safe().validate({role: "admin"})),
			errorOf(() => validator(byJson).validate({phone: "6011234567"})),
			errorOf(() => validator(byJson).validate({tags: ["' OR 1=1"]})),
			errorOf(() => validator().field("user").noCode().validate({user: ctx.user})),
			errorOf(() => validator().field("text").isText().validate(ctx)),
		];
	`
	value, err := RunCode(code, et.Json{"text": "DROP TABLE t", "user": et.Json{"name": "Ana"}}, Bindings(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "",
		fmt.Sprintf(validator.MSG_VALIDATOR_NAME, "name"),
		fmt.Sprintf(validator.MSG_VALIDATOR_SQL_INJECTION, "note"),
		fmt.Sprintf(validator.MSG_VALIDATOR_CODE, "note"),
		fmt.Sprintf(validator.MSG_VALIDATOR_UNKNOWN_FIELD, "role"),
		fmt.Sprintf(validator.MSG_VALIDATOR_MOBILE, "phone"),
		fmt.Sprintf(validator.MSG_VALIDATOR_SQL_INJECTION, "tags"),
		"",
		fmt.Sprintf(validator.MSG_VALIDATOR_TEXT, "text"),
	}
	got, _ := value.([]any)
	if len(got) != len(want) {
		t.Fatalf("value = %v (%T)", value, value)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %q; want %q", i, got[i], want[i])
		}
	}
}
