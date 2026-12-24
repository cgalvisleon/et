package report

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

// sample: una definición con una fuente json de dos filas
func sample(t *testing.T) et.Json {
	t.Helper()
	definition, err := Definition(et.Json{
		"sources": []any{map[string]any{"name": "rows", "kind": "json", "data": []any{
			map[string]any{"name": "Ana (1)", "amount": 10.5, "city": "Bogotá"},
			map[string]any{"name": "Luis", "amount": 3, "tags": []any{"a", "b"}},
		}}},
		"params":   []any{map[string]any{"name": "title", "type": "text", "default": "Hola"}},
		"template": map[string]any{"html": "<h1>{{params.title}}</h1>{{#each rows}}<p>{{name}}</p>{{/each}}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func TestDefinitionDefaults(t *testing.T) {
	definition := sample(t)
	formats := definition.Json("exports").ArrayStr("formats")
	if strings.Join(formats, ",") != "pdf,xlsx,docx,json,csv" {
		t.Fatalf("formats %v", formats)
	}
	if _, err := Definition(et.Json{"sources": []any{map[string]any{"name": "x", "kind": "sql"}}}); err == nil {
		t.Fatal("sql source accepted")
	}
	if _, err := Definition(et.Json{"exports": map[string]any{"csv": map[string]any{"source": "nope"}}}); err == nil {
		t.Fatal("unknown csv source accepted")
	}
}

func TestExports(t *testing.T) {
	definition := sample(t)
	report := et.Json{"code": "REP-00000001", "name": "Prueba"}
	cases := map[string][]byte{
		ExportXlsx: []byte("PK"),
		ExportDocx: []byte("PK"),
		ExportJson: []byte("{"),
		ExportCsv:  []byte("\uFEFFamount,city,name,tags"),
		ExportHtml: []byte("<!doctype html>"),
	}
	for format, prefix := range cases {
		file, _, _, err := ExportFile(definition, report, Runner{}, et.Json{}, format)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		if !bytes.HasPrefix(file, prefix) {
			t.Fatalf("%s starts with %q", format, file[:min(len(file), 40)])
		}
	}

	file, _, _, err := ExportFile(definition, report, Runner{}, et.Json{}, ExportCsv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(file), `"[""a"",""b""]"`) {
		t.Fatalf("csv %s", file)
	}
}

func TestSimplePdf(t *testing.T) {
	definition := sample(t)
	data, err := Data(definition, Runner{}, et.Json{})
	if err != nil {
		t.Fatal(err)
	}
	file, err := SimplePdf(definition, et.Json{"code": "REP-1", "name": "Año (prueba)"}, data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(file, []byte("%PDF-1.4")) || !bytes.HasSuffix(file, []byte("%%EOF\n")) {
		t.Fatal("not a pdf")
	}
	if !bytes.Contains(file, []byte("A\xF1o \\(prueba\\)")) {
		t.Fatal("title not encoded")
	}
}

func TestRenderHelpers(t *testing.T) {
	root := et.Json{
		"rows":   []any{map[string]any{"k": "a", "v": 2.5}, map[string]any{"k": "b", "v": 1000}},
		"params": map[string]any{"when": "2026-12-24T10:30:00"},
	}
	template := et.Json{
		"html":   `{{number 1234.5 2}}|{{currency 10}}|{{date params.when "DD/MM/YYYY HH:mm"}}|{{sum rows "v"}}|{{count rows}}|{{chart rows label="k" value="v"}}|{{barcode "ABC" kind="code128"}}|{{barcode "ABC"}}`,
		"format": DefaultFormat,
	}
	html, err := Render(template, root)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(html, "|")
	if parts[0] != "1.234,50" || parts[1] != "$10,00" || parts[2] != "24/12/2026 10:30" || parts[3] != "1002.5" || parts[4] != "2" {
		t.Fatalf("helpers %q", parts[:5])
	}
	for i := 5; i < 8; i++ {
		if !strings.HasPrefix(parts[i], "<svg") {
			t.Fatalf("part %d is not svg: %.40s", i, parts[i])
		}
	}
	if _, err := Render(et.Json{"html": "{{#each}}"}, root); err == nil {
		t.Fatal("bad template accepted")
	}
}

func TestRegisteredSource(t *testing.T) {
	RegisterSource("fake", Source{
		Check: func(source et.Json) error {
			if source.Str("query") == "" {
				return errors.New("query required")
			}
			return nil
		},
		Rows: func(source et.Json, runner Runner, vars et.Json) ([]et.Json, error) {
			return []et.Json{{"user": vars.Str("user_id"), "app": vars.Str("app_id"), "q": source.Str("query")}}, nil
		},
	})
	if !slices.Contains(SourceKinds(), "fake") {
		t.Fatal("kind not listed")
	}
	if _, err := Definition(et.Json{"sources": []any{map[string]any{"name": "x", "kind": "fake"}}}); err == nil {
		t.Fatal("check not applied")
	}
	definition, err := Definition(et.Json{"sources": []any{map[string]any{"name": "x", "kind": "fake", "query": "q1"}}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := Data(definition, Runner{UserId: "u1", AppId: "a1"}, et.Json{})
	if err != nil {
		t.Fatal(err)
	}
	row := data.Result.Json("data").ArrayJson("x")[0]
	if row.Str("user") != "u1" || row.Str("app") != "a1" || row.Str("q") != "q1" {
		t.Fatalf("row %v", row)
	}
}

func TestRestSource(t *testing.T) {
	var seen http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"result": {"rows": [{"id": "` + r.URL.Query().Get("q") + `"}]}}`))
	}))
	defer server.Close()

	if _, err := Definition(et.Json{"sources": []any{map[string]any{"name": "r", "kind": "rest", "url": server.URL, "headers": map[string]any{"Authorization": "x"}}}}); err == nil {
		t.Fatal("authorization header accepted")
	}
	definition, err := Definition(et.Json{
		"params":  []any{map[string]any{"name": "q", "type": "text"}},
		"sources": []any{map[string]any{"name": "r", "kind": "rest", "url": server.URL + "/?q={{q}}", "path": "result.rows"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := Runner{Auth: "Bearer t", Headers: map[string]string{"App-Id": "app1"}}
	data, err := Data(definition, runner, et.Json{"q": "a b"})
	if err != nil {
		t.Fatal(err)
	}
	rows := data.Result.Json("data").ArrayJson("r")
	if len(rows) != 1 || rows[0].Str("id") != "a b" {
		t.Fatalf("rows %v errors %v", rows, data.Result["errors"])
	}
	if seen.Get("Authorization") != "Bearer t" || seen.Get("App-Id") != "app1" {
		t.Fatalf("headers %v", seen)
	}

	other, err := Definition(et.Json{"sources": []any{map[string]any{"name": "r", "kind": "rest", "url": "http://example.invalid/x"}}})
	if err != nil {
		t.Fatal(err)
	}
	data, _ = Data(other, Runner{}, et.Json{})
	if !strings.Contains(data.Result.Json("errors").Str("r"), "example.invalid") {
		t.Fatalf("host not refused: %v", data.Result["errors"])
	}
	if !slices.Contains(allowedHosts(Runner{Hosts: []string{" Example.Invalid "}}), "example.invalid") {
		t.Fatal("runner hosts not allowed")
	}
}

func TestParamsOf(t *testing.T) {
	defs := []et.Json{
		{"name": "n", "type": "number"},
		{"name": "b", "type": "boolean"},
		{"name": "d", "type": "date", "required": true},
		{"name": "t", "type": "text", "default": "x"},
	}
	params, err := ParamsOf(defs, et.Json{"n": "2.5", "b": "true", "d": "2026-12-24"})
	if err != nil {
		t.Fatal(err)
	}
	if params["n"] != 2.5 || params["b"] != true || params["t"] != "x" {
		t.Fatalf("params %v", params)
	}
	if _, err := ParamsOf(defs, et.Json{}); err == nil {
		t.Fatal("required not checked")
	}
	if _, err := ParamsOf(defs, et.Json{"d": "24/12/2026"}); err == nil {
		t.Fatal("bad date accepted")
	}
}

func TestPdfEngines(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != pdfRoute {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte("%PDF-gotenberg"))
	}))
	defer envar.SetStr("GOTENBERG_URL", "")

	definition := sample(t)
	report := et.Json{"code": "REP-1", "name": "Prueba"}
	envar.SetStr("GOTENBERG_URL", server.URL)
	result, err := Export(definition, report, Runner{}, et.Json{}, ExportPdf)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result.Str("engine") != "gotenberg" {
		t.Fatalf("engine %v", result.Result["engine"])
	}
	file, err := HtmlPdf("<p>x</p>", et.Json{})
	if err != nil || string(file) != "%PDF-gotenberg" {
		t.Fatalf("html pdf %q %v", file, err)
	}

	server.Close()
	result, err = Export(definition, report, Runner{}, et.Json{}, ExportPdf)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result.Str("engine") != "simple" {
		t.Fatalf("engine %v", result.Result["engine"])
	}
}

func TestDefaultFormats(t *testing.T) {
	saved := DefaultFormats
	defer func() { DefaultFormats = saved }()
	DefaultFormats = []string{ExportPdf, ExportXlsx, ExportDocx}
	definition := sample(t)
	if got := strings.Join(definition.Json("exports").ArrayStr("formats"), ","); got != "pdf,xlsx,docx" {
		t.Fatalf("formats %s", got)
	}
	if _, _, _, err := ExportFile(definition, et.Json{}, Runner{}, et.Json{}, ExportCsv); err == nil {
		t.Fatal("csv export allowed")
	}
}

func TestSchedules(t *testing.T) {
	ok := et.Json{"schedules": []any{map[string]any{"name": "s", "cron": "0 8 * * 1", "format": "pdf", "subject": "S", "to": []any{"a@b.co"}}}}
	definition, err := Definition(ok)
	if err != nil {
		t.Fatal(err)
	}
	schedule := definition.ArrayJson("schedules")[0]
	if schedule.Str("id") == "" || !schedule.Bool("active") {
		t.Fatalf("schedule %v", schedule)
	}
	for _, bad := range []map[string]any{
		{"name": "s", "cron": "bad", "format": "pdf", "subject": "S", "to": []any{"a@b.co"}},
		{"name": "s", "cron": "0 8 * * 1", "format": "pdf", "subject": "S", "to": []any{"no-mail"}},
		{"name": "s", "cron": "0 8 * * 1", "format": "pdf", "subject": "S", "to": []any{}},
	} {
		if _, err := Definition(et.Json{"schedules": []any{bad}}); err == nil {
			t.Fatalf("schedule accepted: %v", bad)
		}
	}

	monday := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	if !Due("0 8 * * 1", monday) || Due("0 8 * * 1", monday.Add(time.Minute)) || Due("bad", monday) {
		t.Fatal("due")
	}
}

func TestHelpers(t *testing.T) {
	if err := JsqlQueryOk(et.Json{"from": "a.b", "where": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := JsqlQueryOk(et.Json{"from": "a.b", "delete": true}); err == nil {
		t.Fatal("delete accepted")
	}
	if err := JsqlQueryOk(et.Json{"where": []any{}}); err == nil {
		t.Fatal("query without from accepted")
	}
	if got := BindSql("SELECT * FROM t WHERE a = {{ a }} AND b = {{b}}", et.Json{"a": "x'y", "b": 2}); got != "SELECT * FROM t WHERE a = 'x''y' AND b = 2" {
		t.Fatalf("bind %s", got)
	}

	definition := et.Json{"access": et.Json{"roles": []string{"r1"}}}
	if !CanRun(definition, "r1") || CanRun(definition, "r2") || !CanRun(definition, "admin", "admin") || !CanRun(et.Json{}, "r2") {
		t.Fatal("can run")
	}
}

func TestSend(t *testing.T) {
	definition := sample(t)
	report := et.Json{"code": "REP-1", "name": "Prueba <1>"}
	mails := []Mail{}
	sender := func(mail Mail) error {
		mails = append(mails, mail)
		return nil
	}
	result, err := Send(definition, report, Runner{}, et.Json{}, ExportCsv, []string{"a@b.co", "c@d.co"}, "", "", sender)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result.Int("sent") != 2 || len(mails) != 2 || mails[0].Subject != "Prueba <1>" || mails[0].Message != "<p>Prueba &lt;1&gt;</p>" || mails[0].Filename != "REP-1.csv" || len(mails[0].Content) == 0 {
		t.Fatalf("send %v %+v", result, mails[0])
	}
	if _, err := Send(definition, report, Runner{}, et.Json{}, ExportCsv, []string{"x"}, "", "", sender); err == nil {
		t.Fatal("bad email accepted")
	}
	failing := func(mail Mail) error { return errors.New("down") }
	if _, err := Send(definition, report, Runner{}, et.Json{}, ExportCsv, []string{"a@b.co"}, "", "", failing); err == nil {
		t.Fatal("sender error lost")
	}
	if _, err := Send(definition, report, Runner{}, et.Json{}, ExportCsv, []string{"a@b.co"}, "", "", nil); err == nil {
		t.Fatal("nil sender accepted")
	}
}
