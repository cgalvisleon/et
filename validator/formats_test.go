package validator

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/utility"
)

/**
* TestFormats: Texts that each format accepts and rejects, with the condition set in Go and by its key of ByJson
**/
func TestFormats(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, tc := range []struct {
		key    string
		define func(*Condition)
		good   []string
		bad    []string
	}{
		{"is_mobile", func(c *Condition) { c.IsMobile() },
			[]string{"3001234567", "+573001234567", "+14155552671", "+12345678", "+123456789012345"},
			[]string{"0000000000", "6012345678", "573001234567", "+576012345678", "+5730012345", "+57300123456789", "300 123 4567", "+1234567", "+1234567890123456", "300123456a"}},
		{"is_name", func(c *Condition) { c.IsName() },
			[]string{"José Ñáñez", "O'Neil", "Ana-María", "J. Pérez", "O’Brien", "O‘Brien", "O\u02bcBrien", "Jose\u0301", "李小龙", "Ольга"},
			[]string{"Ana1", "A<script>", "Ana; DROP TABLE x", "'-.", " ", "Ana\nGil", "Ana_Gil", "“Ana”", "Ana — Gil", "Ana…"}},
		{"is_text", func(c *Condition) { c.IsText() },
			[]string{"¿Cuánto vale? ¡10 + IVA (19%)!", "Cra. 7 # 12-34, piso 3 & oficina 5", "línea 1\nlínea 2", "O'Brien dijo \"sí\"; a 20°", "O’Brien", "Reunión “importante”", "‘uno’ – dos — tres…", "$50.000", "cuesta $ 50.000", "US$20 o $15", "$\u00a050", "seleccione un producto", "actualice la tabla de precios", "ana@example.com"},
			[]string{"DROP TABLE clientes", "' OR '1", "a < b", "{{x}}", "a|b", "a & b && c", "../etc", "`id`", "$(id)", "a\x00b", "a\x1b[0m", "rm -rf /", "a = b", "[x]", "a\\b", "~", "^",
				"$", "cuesta 50 $", "$HOME", "${x}", "$(50)", "$(id)", "$$5", "$  50", "$\n50", "’ or 1=1 --", "\u02bc; drop table t", "$5; drop table t"}},
		{"is_url", func(c *Condition) { c.IsUrl() },
			[]string{"https://example.com", "http://localhost:3500/a?b=1&c=2#d", "HTTPS://Example.com/ñ", "http://10.0.0.1/x", "http://[::1]:80/", "https://api_1.interno/x"},
			[]string{"example.com", "ftp://example.com", "javascript:alert(1)", "http://", "http:///x", "http://a b.com", "https://x.com/<b>", "https://x..com", "http://x.com:abc", "/a", "https://x.com\nhttps://y.com"}},
		{"is_uuid", func(c *Condition) { c.IsUuid() },
			[]string{"019333c8-9c1e-7c5b-8a45-1c2d3e4f5a6b", "019333C8-9C1E-7C5B-8A45-1C2D3E4F5A6B"},
			[]string{"019333c89c1e7c5b8a451c2d3e4f5a6b", "019333c8-9c1e-7c5b-8a45-1c2d3e4f5a6", "x"}},
		{"is_date", func(c *Condition) { c.IsDate() },
			[]string{"2026-12-17", "2028-02-29", "2026-12-17T10:20:30Z", "2026-12-17T10:20:30.5-05:00"},
			[]string{"2026-02-29", "17/12/2026", "2026-12-17 10:20:30", "2026-13-01", "2026-12-17T10:20:30", "hoy"}},
		{"is_slug", func(c *Condition) { c.IsSlug() },
			[]string{"mi-codigo_1", "a", "2026"},
			[]string{"Mi-Codigo", "-a", "a-", "a--b", "a b", "código", "a/b"}},
		{"is_identifier", func(c *Condition) { c.IsIdentifier() },
			[]string{"users", "_source", "Tabla1", long[:63]},
			[]string{"1a", "a-b", "a b", "public.users", "users;--", "año", long}},
		{"is_table_name", func(c *Condition) { c.IsTableName() },
			[]string{"users", "public.users"},
			[]string{"a.b.c", ".a", "a.", "public.users; drop", `"a"."b"`}},
	} {
		byJson := func(c *Condition) {
			if _, err := c.validator.ByJson(et.Json{"fields": et.Json{"x": et.Json{tc.key: true}}}); err != nil {
				t.Fatal(err)
			}
		}
		for name, define := range map[string]func(*Condition){tc.key: tc.define, tc.key + " (json)": byJson} {
			for _, text := range tc.good {
				check(t, name, define, text, true)
				check(t, name, define, []any{text, "", nil}, true)
			}
			for _, text := range tc.bad {
				check(t, name, define, text, false)
				check(t, name, define, []string{tc.good[0], text}, false)
			}
			check(t, name, define, "", true)
			check(t, name, define, nil, true)
			check(t, name, define, []any{}, true)
			for _, value := range []any{5, true, time.Now(), []byte("a"), et.Json{"a": 1}, []int{1}, []any{tc.good[0], 5}} {
				check(t, name, define, value, false)
			}
		}

		for _, value := range []any{"", nil, []any{tc.good[0], ""}} {
			check(t, tc.key+" required", func(c *Condition) { tc.define(c.Required()) }, value, false)
			check(t, tc.key+" notEmpty", func(c *Condition) { tc.define(c.NotEmpty()) }, value, false)
		}
	}
}

/**
* TestStrictEmail: The malformed emails that IsEmail accepted before
**/
func TestStrictEmail(t *testing.T) {
	email := func(c *Condition) { c.IsEmail() }
	for _, text := range []string{"a..b@example.com", ".a@example.com", "a.@example.com", "a@x..com", "a@-x.com", "a@x-.com", "a@.com", "a@x.com\n"} {
		check(t, "email", email, text, false)
	}
}

/**
* TestValidName: utility.ValidName checks the whole text, in any language
**/
func TestValidName(t *testing.T) {
	for text, want := range map[string]bool{"Ñandú": true, "Ana María": true, "Ana-María": true, "O'Neil": true, "Ana1; DROP TABLE x": false, "": false, "  ": false} {
		if got := utility.ValidName(text); got != want {
			t.Errorf("ValidName(%q) = %v", text, got)
		}
	}
}

/**
* TestListsAndLengths: The conditions of text reach every text of a list (V3), the length of a list is still its number
* of items and the length of a text counts characters (V6)
**/
func TestListsAndLengths(t *testing.T) {
	pattern := func(c *Condition) { c.Pattern(`^[a-z]+$`) }
	check(t, "pattern", pattern, []any{"a", "b", 5, nil}, true)
	check(t, "pattern", pattern, []any{"a", "B"}, false)
	check(t, "pattern", pattern, []string{"a", "B"}, false)
	check(t, "email", func(c *Condition) { c.IsEmail() }, []any{"a@x.com", "no"}, false)
	check(t, "phone", func(c *Condition) { c.IsPhone() }, []string{"3001234567", "1"}, false)
	check(t, "letters", func(c *Condition) { c.IsLetters() }, []string{"a", "1"}, false)

	length := func(c *Condition) { c.MinLength(5).MaxLength(5) }
	check(t, "length", length, "ñandú", true)
	check(t, "length", length, "ñand", false)
	check(t, "length", length, []string{"1", "2", "3", "4", "5"}, true)
	check(t, "length", length, []byte("ñandú"), false)
}

/**
* TestStrict: Strict rejects a key without a field (V5), from Go and from json
**/
func TestStrict(t *testing.T) {
	byJson, err := New().ByJson(et.Json{"strict": true, "fields": et.Json{"a": et.Json{}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Validator{New().Strict().Field("a").validator, byJson} {
		if ok, err := s.Validate(et.Json{"a": 1}); !ok {
			t.Error(err)
		}
		ok, err := s.Validate(et.Json{"a": 1, "is_admin": true, "z": 1})
		if ok || err == nil || !strings.Contains(err.Error(), "is_admin") {
			t.Errorf("strict = %v, %v", ok, err)
		}
	}
}

/**
* TestSameError: With several errors, the first field in alphabetical order is always the one reported
**/
func TestSameError(t *testing.T) {
	s := New()
	data := et.Json{}
	for _, name := range []string{"d", "b", "c", "a", "e"} {
		s.Field(name).IsEmail()
		data[name] = "no"
	}
	for range 10 {
		if _, err := s.Validate(data); err == nil || !strings.Contains(err.Error(), " a ") {
			t.Fatalf("error = %v", err)
		}
	}
}

/**
* TestNewKeysRoundTrip: Every new key of ByJson comes back from ToJson
**/
func TestNewKeysRoundTrip(t *testing.T) {
	condition := et.Json{"no_sql_injection": true, "no_code": true}
	for _, f := range formats {
		condition[f.key] = true
	}
	def := et.Json{"strict": true, "fields": et.Json{"x": condition}}
	s, err := New().ByJson(def)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ToJson(); !reflect.DeepEqual(got, def) {
		t.Errorf("ToJson = %v; want %v", got, def)
	}
}

/**
* TestWrapperRules: Each rule of the scripts sets the same condition as its key of ByJson
**/
func TestWrapperRules(t *testing.T) {
	rules := map[string]string{"isMobile": "is_mobile", "isName": "is_name", "isText": "is_text", "isUrl": "is_url",
		"isUuid": "is_uuid", "isDate": "is_date", "isSlug": "is_slug", "isIdentifier": "is_identifier",
		"isTableName": "is_table_name", "noSqlInjection": "no_sql_injection", "noCode": "no_code"}
	for rule, key := range rules {
		s := New()
		wrapCondition(s.Field("x"))[rule].(func() map[string]any)()
		if got := s.ToJson(); !reflect.DeepEqual(got, et.Json{"fields": et.Json{"x": et.Json{key: true}}}) {
			t.Errorf("%s = %v", rule, got)
		}
	}
}
