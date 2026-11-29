package ia

import (
	"fmt"
	"strings"
	"testing"
)

func TestSplitPdf(t *testing.T) {
	pages := []string{}
	for i := 1; i <= 23; i++ {
		pages = append(pages, pdfText(12, 720, fmt.Sprintf("Texto de la pagina %d con varias palabras", i)))
	}
	data := pdfFile(pages...)

	blocks, err := SplitPdf(data, 10)
	if err != nil {
		t.Fatalf("SplitPdf: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d", len(blocks))
	}
	wants := [][2]int{{1, 10}, {11, 20}, {21, 23}}
	for i, block := range blocks {
		if block.From != wants[i][0] || block.Thru != wants[i][1] {
			t.Fatalf("block %d = %d-%d", i, block.From, block.Thru)
		}
		count, err := PdfPageCount(block.Data)
		if err != nil || count != block.Thru-block.From+1 {
			t.Fatalf("block %d pages = %d, %v", i, count, err)
		}
		converted, err := ConvertFile("b.pdf", block.Data)
		if err != nil {
			t.Fatalf("ConvertFile block %d: %v", i, err)
		}
		if !strings.Contains(converted.Markdown, fmt.Sprintf("pagina %d con", block.From)) {
			t.Fatalf("block %d text:\n%s", i, converted.Markdown)
		}
	}

	single, err := SplitPdf(pdfFile(pages[:4]...), 10)
	if err != nil || len(single) != 1 || single[0].Thru != 4 {
		t.Fatalf("single block = %v, %v", single, err)
	}

	if _, err := SplitPdf(data, 0); err == nil {
		t.Fatal("size 0 should fail")
	}
}

func TestShiftPageMarks(t *testing.T) {
	cases := []struct {
		markdown   string
		from, thru int
		want       string
	}{
		{"<!-- página 1 -->\n\nA\n\n<!-- page 2 -->\n\nB", 11, 20, "<!-- página 11 -->\n\nA\n\n<!-- página 12 -->\n\nB"},
		{"<!-- página 11 -->\n\nA", 11, 20, "<!-- página 11 -->\n\nA"},
		{"Sin marcas", 21, 23, "<!-- página 21 -->\n\nSin marcas"},
		{"<!-- página 1 -->\n\nA", 1, 10, "<!-- página 1 -->\n\nA"},
	}
	for _, c := range cases {
		if got := ShiftPageMarks(c.markdown, c.from, c.thru); got != c.want {
			t.Fatalf("ShiftPageMarks(%q, %d) = %q", c.markdown, c.from, got)
		}
	}
}
