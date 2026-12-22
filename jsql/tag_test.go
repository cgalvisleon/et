package jsql

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
)

/**
* tagServer: A REST service for the tags: /estado/<doc> answers {result: {estado, doc, auth, body}}, /fail 500,
* /missing 404, /slow waits 2 s, /text a plain text; it counts the calls and the most at once.
* @param t *testing.T
* @return *httptest.Server, *int64, *int64
**/
func tagServer(t *testing.T) (*httptest.Server, *int64, *int64) {
	t.Helper()
	var calls, running, most int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		now := atomic.AddInt64(&running, 1)
		defer atomic.AddInt64(&running, -1)
		for {
			prev := atomic.LoadInt64(&most)
			if now <= prev || atomic.CompareAndSwapInt64(&most, prev, now) {
				break
			}
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/estado/"):
			time.Sleep(20 * time.Millisecond)
			doc := strings.TrimPrefix(r.URL.Path, "/estado/")
			data, _ := io.ReadAll(r.Body)
			var body any
			json.Unmarshal(data, &body)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(et.Json{"result": et.Json{
				"estado": "activo-" + doc,
				"doc":    doc,
				"q":      r.URL.Query().Get("q"),
				"auth":   r.Header.Get("Authorization"),
				"body":   body,
				"method": r.Method,
			}})
		case r.URL.Path == "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"boom"}`))
		case r.URL.Path == "/missing":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/slow":
			time.Sleep(2 * time.Second)
			w.Write([]byte(`{"result":{"estado":"tarde"}}`))
		case r.URL.Path == "/text":
			w.Write([]byte("hola"))
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls, &most
}

/**
* tagModel: A model with id, document, an attribute city in _source and the tag estado over /estado/{{doc}}.
* @param t *testing.T, base string, config TagConfig
* @return *DB, *Model
**/
func tagModel(t *testing.T, config TagConfig) (*DB, *Model) {
	t.Helper()
	db := newTestDB(t)
	model, err := db.Define(Define{
		Schema:      "tags",
		Name:        "clients",
		Version:     1,
		SourceField: SOURCE,
		Columns: []Column{
			{Name: ID, TypeColumn: COLUMN, TypeData: et.KEY},
			{Name: "document", TypeColumn: COLUMN, TypeData: et.TEXT},
			{Name: "city", TypeColumn: ATTRIB, TypeData: et.TEXT},
			{Name: SOURCE, TypeColumn: COLUMN, TypeData: et.JSON},
			{Name: "estado", TypeColumn: TAG, TypeData: et.ANY, Tag: &config},
		},
	})
	if err != nil {
		t.Fatal("define:", err)
	}
	return db, model
}

/**
* TestTagDefine: DefineTag checks the method, url, result, timeout and the {{campo}} it uses; a definition with a tag
* goes to JSON and back with all its config (its test included).
**/
func TestTagDefine(t *testing.T) {
	invalid := map[string]TagConfig{
		"method":  {Method: "TRACE", Url: "http://x"},
		"url":     {Url: "ftp://x"},
		"spaces":  {Url: "http://x/a b"},
		"result":  {Url: "http://x", Result: "a..b"},
		"timeout": {Url: "http://x", Timeout: 61},
		"field":   {Url: "http://x/{{nope}}"},
		"body":    {Method: "POST", Url: "http://x", Body: et.Json{"a": "{{nope}}"}},
		"header":  {Url: "http://x", Headers: et.Json{"X": "{{auth}}"}},
		"self":    {Url: "http://x/{{estado}}"},
	}
	for label, config := range invalid {
		db := newTestDB(t)
		_, err := db.Define(Define{Schema: "tags", Name: "bad", Columns: []Column{
			{Name: "document", TypeColumn: COLUMN, TypeData: et.TEXT},
			{Name: "estado", TypeColumn: TAG, TypeData: et.ANY, Tag: &config},
		}})
		if err == nil {
			t.Errorf("%s: accepted", label)
		}
	}

	db := newTestDB(t)
	if _, err := db.Define(Define{Schema: "tags", Name: "nocfg", Columns: []Column{{Name: "estado", TypeColumn: TAG, TypeData: et.ANY}}}); err == nil {
		t.Error("a tag without config was accepted")
	}

	config := TagConfig{
		Method:  "post",
		Url:     "{{base}}/estado/{{doc}}?q={{city}}",
		Params:  et.Json{"base": "{{auth.base}}", "doc": "{{document}}"},
		Headers: et.Json{"Authorization": "{{auth.Authorization}}"},
		Body:    et.Json{"id": "{{id}}", "list": []any{"{{city}}"}},
		Result:  "result.estado",
		Default: "sin dato",
		Test:    &TagTest{Values: et.Json{"document": "1"}, Ok: true, Status: 200, Value: "x", TestedAt: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)},
	}
	_, model := tagModel(t, config)
	column, err := model.tagColumn("estado")
	if err != nil {
		t.Fatal(err)
	}
	if column.Tag.Method != "POST" || column.Tag.Timeout != TAG_TIMEOUT {
		t.Errorf("not normalized: %+v", column.Tag)
	}

	// A Define in JSON (the JSQL define, a saved definition) brings the tag back with all its config
	def := Define{Schema: "tags", Name: "clients2", Version: 1, SourceField: SOURCE, Columns: []Column{
		{Name: ID, TypeColumn: COLUMN, TypeData: et.KEY},
		{Name: "document", TypeColumn: COLUMN, TypeData: et.TEXT},
		{Name: "city", TypeColumn: ATTRIB, TypeData: et.TEXT},
		*column,
	}}
	defData, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	var back Define
	if err := json.Unmarshal(defData, &back); err != nil {
		t.Fatal(err)
	}
	again, err := newTestDB(t).Define(back)
	if err != nil {
		t.Fatal("define from json:", err)
	}
	restored, err := again.tagColumn("estado")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(restored.Tag)
	want, _ := json.Marshal(column.Tag)
	if string(got) != string(want) {
		t.Errorf("tag after json:\n%s\nwant\n%s", got, want)
	}

	// The model in JSON (ToJson) keeps it too
	data, err := json.Marshal(model.ToJson())
	if err != nil {
		t.Fatal(err)
	}
	var reread Model
	if err := json.Unmarshal(data, &reread); err != nil {
		t.Fatal(err)
	}
	if idx := reread.idxColumn("estado"); idx == -1 || reread.Columns[idx].Tag == nil || reread.Columns[idx].Tag.Result != "result.estado" {
		t.Error("Model.UnmarshalJSON lost the tag")
	}

	if _, err := model.DefineTemplate("txt", "{{estado}}"); err == nil {
		t.Error("a template used a tag")
	}
}

/**
* TestTagRun: the url, params, headers and body take the {{campo}} of the row and the {{auth.x}}; result goes inside
* the response; without result the whole response; errors (500, 404, timeout, a path that is not there) fail.
**/
func TestTagRun(t *testing.T) {
	server, _, _ := tagServer(t)
	row := et.Json{"id": "c1", "document": "a/1", "city": "Cali y Bogotá", "n": 3}
	auth := et.Json{"Authorization": "Bearer t", "base": server.URL}

	config, err := normalizeTag("estado", TagConfig{
		Method:  "POST",
		Url:     "{{base}}/estado/{{doc}}?q={{city}}",
		Params:  et.Json{"base": "{{auth.base}}", "doc": "{{document}}"},
		Headers: et.Json{"Authorization": "{{auth.Authorization}}", "X-Empty": "{{auth.none}}"},
		Body:    et.Json{"n": "{{n}}", "text": "doc {{document}}", "list": []any{"{{city}}"}},
		Result:  "result",
	})
	if err != nil {
		t.Fatal(err)
	}
	call := runTag(t.Context(), "estado", config, row, auth)
	if call.err != nil || !call.ok {
		t.Fatal(call.err)
	}
	value := et.Json(call.value.(map[string]any))
	if value.Str("doc") != "a/1" || value.Str("q") != "Cali y Bogotá" || value.Str("auth") != "Bearer t" || value.Str("method") != "POST" {
		t.Errorf("value: %v", value)
	}
	body := et.Json(value["body"].(map[string]any))
	if body["n"] != float64(3) || body.Str("text") != "doc a/1" {
		t.Errorf("body: %v", body)
	}
	if strings.Contains(call.url, "?") || !strings.HasSuffix(call.url, "/estado/a%2F1") {
		t.Errorf("url: %s", call.url)
	}

	config.Result = "result.estado"
	if call := runTag(t.Context(), "estado", config, row, auth); call.value != "activo-a/1" {
		t.Errorf("nested: %v %v", call.value, call.err)
	}
	config.Result = "result.nada"
	if call := runTag(t.Context(), "estado", config, row, auth); call.err == nil {
		t.Error("a missing path did not fail")
	}

	// Without auth the {{auth.x}} are empty: the base is missing and the url is not valid
	config.Result = ""
	if call := runTag(t.Context(), "estado", config, row, nil); call.err == nil {
		t.Error("without auth the url was valid")
	}

	cases := map[string]TagConfig{
		"500":     {Url: server.URL + "/fail"},
		"404":     {Url: server.URL + "/missing"},
		"timeout": {Url: server.URL + "/slow", Timeout: 1},
	}
	for label, config := range cases {
		config, _ = normalizeTag(label, config)
		call := runTag(t.Context(), label, config, row, nil)
		if call.ok || call.err == nil {
			t.Errorf("%s: did not fail", label)
		}
	}

	text, _ := normalizeTag("text", TagConfig{Url: server.URL + "/text"})
	if call := runTag(t.Context(), "text", text, row, nil); call.value != "hola" {
		t.Errorf("text: %v %v", call.value, call.err)
	}
	text.Result = "a"
	if call := runTag(t.Context(), "text", text, row, nil); call.err == nil {
		t.Error("a path over a text did not fail")
	}
}

/**
* TestTagTest: TestTag keeps the outcome in the config of the column (it goes with the definition); TestTagConfig only
* answers.
**/
func TestTagTest(t *testing.T) {
	server, _, _ := tagServer(t)
	_, model := tagModel(t, TagConfig{Url: server.URL + "/estado/{{document}}", Result: "result.estado"})

	result, err := model.TestTag("estado", et.Json{"document": "9"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Bool("ok") || result.Str("value") != "activo-9" || result.Int("status") != 200 {
		t.Errorf("result: %v", result)
	}
	column, _ := model.tagColumn("estado")
	test := column.Tag.Test
	if test == nil || !test.Ok || test.Value != "activo-9" || test.Values.Str("document") != "9" || test.TestedAt.IsZero() || test.Response == "" {
		t.Errorf("test kept: %+v", test)
	}
	if !strings.Contains(model.ToJson().ToString(), `"tested_at"`) {
		t.Error("the test is not in the definition")
	}

	if _, err := model.TestTag("document", nil, nil); err == nil {
		t.Error("a column that is not a tag was tested")
	}

	result, err = model.TestTagConfig(TagConfig{Url: server.URL + "/fail"}, nil, nil)
	if err != nil || result.Bool("ok") || result.Int("status") != 500 || result.Str("error") == "" {
		t.Errorf("config: %v %v", result, err)
	}
	if _, err := model.TestTagConfig(TagConfig{Method: "TRACE", Url: "http://x"}, nil, nil); err == nil {
		t.Error("an invalid config was tested")
	}
	if column, _ := model.tagColumn("estado"); column.Tag.Test.Value != "activo-9" {
		t.Error("TestTagConfig changed the kept test")
	}
}

/**
* TestTagQuery: a tag is computed only when the select names it, brings the fields it uses and removes them, takes its
* default when the consumption fails, cannot be filtered or ordered by, and the calls run in parallel with a limit.
**/
func TestTagQuery(t *testing.T) {
	server, calls, most := tagServer(t)
	_, model := tagModel(t, TagConfig{
		Url:     server.URL + "/estado/{{document}}?q={{city}}",
		Headers: et.Json{"Authorization": "{{auth.Authorization}}"},
		Result:  "result",
		Default: "sin dato",
	})

	query := model.Select("id", "estado").Auth(et.Json{"Authorization": "Bearer q"})
	if err := query.prepareTags(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(query.Selects, ",") != "id,estado,document,city" {
		t.Errorf("selects: %v", query.Selects)
	}
	if err := query.prepareTags(); err != nil || len(query.Selects) != 4 {
		t.Errorf("run again: %v %v", query.Selects, err)
	}

	items := []et.Json{}
	for i := range 40 {
		items = append(items, et.Json{"id": i, "document": strings.Repeat("d", i%3+1), "city": "x"})
	}
	items = append(items, et.Json{"id": "nil"})
	query.setTags(items)
	for _, item := range items {
		query.removeTagKeys(item)
		if _, has := item["document"]; has {
			t.Fatalf("document came back: %v", item)
		}
		value, ok := item["estado"].(map[string]any)
		if !ok || value["auth"] != "Bearer q" {
			t.Fatalf("estado: %v", item)
		}
	}
	if *calls != 41 {
		t.Errorf("calls: %d", *calls)
	}
	if *most > TAG_CONCURRENCY || *most < 2 {
		t.Errorf("most at once: %d (limit %d)", *most, TAG_CONCURRENCY)
	}

	// Without the tag in selects, without selects or with *: no tag
	for _, query := range []*Query{model.Select("id"), model.Select(), model.Select(STAR)} {
		if err := query.prepareTags(); err != nil || len(query.tags) != 0 {
			t.Errorf("%v: tags %d %v", query.Selects, len(query.tags), err)
		}
	}

	// A failure takes the default
	_, failing := tagModel(t, TagConfig{Url: server.URL + "/fail", Default: "sin dato"})
	failed := failing.Select("id", "estado")
	failed.prepareTags()
	rows := []et.Json{{"id": 1}}
	failed.setTags(rows)
	if rows[0]["estado"] != "sin dato" {
		t.Errorf("default: %v", rows[0])
	}

	// Only a tag that uses no field: it also brings the first column so the SQL has fields
	only := failing.Select("estado")
	only.prepareTags()
	if strings.Join(only.Selects, ",") != "estado,"+ID || strings.Join(only.tagKeys, ",") != ID {
		t.Errorf("only the tag: %v %v", only.Selects, only.tagKeys)
	}

	if err := model.Select("id").Where(Eq("estado", "x")).prepareTags(); err == nil {
		t.Error("a where on a tag was accepted")
	}
	if err := model.Select("id").OrderBy("estado", true).prepareTags(); err == nil {
		t.Error("an order by a tag was accepted")
	}
}
