package xls

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/cgalvisleon/et/et"
)

/**
* TestRoundTrip: Writes a workbook to a buffer, a file and an http response and reads it back.
* @param t *testing.T
**/
func TestRoundTrip(t *testing.T) {
	data := []et.Json{
		{"name": "Ana", "age": 30},
		{"name": "Luis", "age": 41},
	}
	book := NewXls(data, "People",
		Column{Key: "name", Title: "Name", Width: 20},
		Column{Key: "age", Align: "right"},
	)
	book.Add([]et.Json{{"b": "2", "a": "1"}}, "Other", nil)

	var buf bytes.Buffer
	if err := book.ToWriter(&buf); err != nil {
		t.Fatalf("ToWriter: %v", err)
	}

	reader, err := ReadXls(buf.Bytes())
	if err != nil {
		t.Fatalf("ReadXls: %v", err)
	}
	defer reader.Close()

	rows, err := reader.GetRows("People")
	if err != nil {
		t.Fatalf("GetRows: %v", err)
	}
	want := [][]string{{"Name", "age"}, {"Ana", "30"}, {"Luis", "41"}}
	if len(rows) != len(want) {
		t.Fatalf("rows = %v, want %v", rows, want)
	}
	for i := range want {
		for j := range want[i] {
			if rows[i][j] != want[i][j] {
				t.Fatalf("rows[%d][%d] = %q, want %q", i, j, rows[i][j], want[i][j])
			}
		}
	}

	items, err := reader.GetSheet("Other", nil)
	if err != nil {
		t.Fatalf("GetSheet: %v", err)
	}
	if len(items) != 1 || items[0]["a"] != "1" || items[0]["b"] != "2" {
		t.Fatalf("GetSheet = %v", items)
	}

	if _, err := reader.GetRows("Sheet1"); err == nil {
		t.Fatal("the default sheet should have been removed")
	}

	path := filepath.Join(t.TempDir(), "book.xlsx")
	if err := book.ToFile(path); err != nil {
		t.Fatalf("ToFile: %v", err)
	}
	fromFile, err := ReadXlsFile(path)
	if err != nil {
		t.Fatalf("ReadXlsFile: %v", err)
	}
	defer fromFile.Close()
	if items, err := fromFile.GetSheet("People", []string{"Name"}); err != nil || len(items) != 2 || items[1]["Name"] != "Luis" {
		t.Fatalf("GetSheet from file = %v, %v", items, err)
	}

	rec := httptest.NewRecorder()
	if err := book.ToHttp(rec, "book.xlsx"); err != nil {
		t.Fatalf("ToHttp: %v", err)
	}
	if _, err := ReadXls(rec.Body.Bytes()); err != nil {
		t.Fatalf("ReadXls from http: %v", err)
	}
}
