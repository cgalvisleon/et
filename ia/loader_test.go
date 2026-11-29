package ia

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestConvertXlsx(t *testing.T) {
	f := excelize.NewFile()
	defer f.Close()
	f.SetCellValue("Sheet1", "A1", "name")
	f.SetCellValue("Sheet1", "B1", "amount")
	f.SetCellValue("Sheet1", "A2", "widget | small")
	f.SetCellValue("Sheet1", "B2", 42)
	f.SetCellValue("Sheet1", "A4", "gadget")
	f.NewSheet("Empty")
	f.NewSheet("Prices")
	f.SetCellValue("Prices", "A1", "sku")
	f.SetCellValue("Prices", "A2", "X-1")

	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatalf("write xlsx: %v", err)
	}

	converted, err := ConvertFile("book.xlsx", buf.Bytes())
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}

	want := "## Sheet1\n\n| name | amount |\n| --- | --- |\n| widget \\| small | 42 |\n| gadget |  |\n\n## Prices\n\n| sku |\n| --- |\n| X-1 |"
	if converted.Markdown != want {
		t.Fatalf("xlsx markdown:\n%s\nwant:\n%s", converted.Markdown, want)
	}
	if len(converted.Tables) != 2 || len(converted.Tables[0].Rows) != 2 || converted.Tables[1].Name != "Prices" {
		t.Fatalf("xlsx tables: %+v", converted.Tables)
	}
}

func TestConvertCsv(t *testing.T) {
	converted, err := ConvertFile("data.csv", []byte("id,name\n1,Ana\n\n2,\"Luis\nPérez\"\n"))
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}

	want := "| id | name |\n| --- | --- |\n| 1 | Ana |\n| 2 | Luis<br>Pérez |"
	if converted.Markdown != want {
		t.Fatalf("csv markdown:\n%s", converted.Markdown)
	}
	if len(converted.Tables) != 1 || len(converted.Tables[0].Rows) != 2 {
		t.Fatalf("csv tables: %+v", converted.Tables)
	}
}

// docxFile: a .docx with the given body and, if not empty, styles.xml and numbering.xml
func docxFile(t *testing.T, body, styles, numbering string) []byte {
	t.Helper()

	const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	files := map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ` + ns + `><w:body>` + body + `</w:body></w:document>`,
	}
	if styles != "" {
		files["word/styles.xml"] = `<w:styles ` + ns + `>` + styles + `</w:styles>`
	}
	if numbering != "" {
		files["word/numbering.xml"] = `<w:numbering ` + ns + `>` + numbering + `</w:numbering>`
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	return buf.Bytes()
}

// wp: a paragraph with a style (or none) and a numbering (numId, ilvl; empty for none)
func wp(style, numId, ilvl, text string) string {
	pPr := ""
	if style != "" {
		pPr += `<w:pStyle w:val="` + style + `"/>`
	}
	if numId != "" {
		pPr += `<w:numPr><w:ilvl w:val="` + ilvl + `"/><w:numId w:val="` + numId + `"/></w:numPr>`
	}
	if pPr != "" {
		pPr = "<w:pPr>" + pPr + "</w:pPr>"
	}
	return `<w:p>` + pPr + `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r></w:p>`
}

func TestConvertDocx(t *testing.T) {
	styles := `<w:style w:type="paragraph" w:styleId="Ttulo1"><w:name w:val="heading 1"/></w:style>` +
		`<w:style w:type="paragraph" w:styleId="Subtitulo"><w:name w:val="Subtítulo propio"/><w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>`
	numbering := `<w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/></w:lvl><w:lvl w:ilvl="1"><w:numFmt w:val="bullet"/></w:lvl></w:abstractNum>` +
		`<w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/></w:lvl></w:abstractNum>` +
		`<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num><w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>`
	table := `<w:tbl><w:tr><w:tc>` + wp("", "", "", "Campo") + `</w:tc><w:tc>` + wp("", "", "", "Valor") + `</w:tc></w:tr>` +
		`<w:tr><w:tc>` + wp("", "", "", "Tensión") + `</w:tc><w:tc>` + wp("", "", "", "13,2 kV") + wp("", "", "", "trifásica") + `</w:tc></w:tr></w:tbl>`
	body := wp("Ttulo1", "", "", "Manual") +
		wp("", "", "", "Hola   mundo") +
		wp("Subtitulo", "", "", "Alcance") +
		wp("", "1", "0", "uno") + wp("", "1", "1", "uno punto uno") +
		wp("", "2", "0", "primero") +
		wp("Heading3", "", "", "Detalle") +
		table +
		`<w:p><w:r><w:delText>borrado</w:delText></w:r></w:p>`

	converted, err := ConvertFile("manual.docx", docxFile(t, body, styles, numbering))
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}

	want := "# Manual\n\nHola mundo\n\n## Alcance\n\n- uno\n  - uno punto uno\n1. primero\n\n### Detalle\n\n" +
		"| Campo | Valor |\n| --- | --- |\n| Tensión | 13,2 kV trifásica |"
	if converted.Markdown != want {
		t.Fatalf("docx markdown:\n%s\nwant:\n%s", converted.Markdown, want)
	}
}

func TestConvertDocxWithoutStyles(t *testing.T) {
	converted, err := ConvertFile("a.docx", docxFile(t, wp("", "", "", "Hola mundo")+wp("", "", "", "Segundo parrafo"), "", ""))
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}
	if converted.Markdown != "Hola mundo\n\nSegundo parrafo" {
		t.Fatalf("docx markdown: %q", converted.Markdown)
	}
}

// pdfFile: a PDF with one page per content stream, Helvetica with widths (so the glyphs have their place)
func pdfFile(pages ...string) []byte {
	widths := strings.TrimSpace(strings.Repeat("500 ", 95))
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // the page tree, once the pages are known
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /FirstChar 32 /LastChar 126 /Widths [" + widths + "] /Encoding /WinAnsiEncoding >>",
	}
	kids := []string{}
	for _, content := range pages {
		pageId := len(objects) + 1
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", pageId+1))
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
		kids = append(kids, fmt.Sprintf("%d 0 R", pageId))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages))

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, object := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	start := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return buf.Bytes()
}

// pdfText: a line of text at y with that size
func pdfText(size, y int, text string) string {
	return fmt.Sprintf("BT /F1 %d Tf 72 %d Td (%s) Tj ET\n", size, y, text)
}

func TestConvertPdf(t *testing.T) {
	page1 := pdfText(24, 720, "Introduccion") +
		pdfText(12, 680, "La primera linea del cuerpo sigue en una pala-") +
		pdfText(12, 666, "bra cortada y termina aqui.") +
		pdfText(12, 630, "Otro parrafo de la primera pagina.") +
		pdfText(18, 600, "Alcance") +
		pdfText(12, 570, "- un punto de la lista") +
		pdfText(12, 556, "- otro punto de la lista")
	page2 := pdfText(12, 720, "Texto de la segunda pagina con varias palabras para el cuerpo.")

	converted, err := ConvertFile("doc.pdf", pdfFile(page1, page2))
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}

	want := "<!-- página 1 -->\n\n# Introduccion\n\nLa primera linea del cuerpo sigue en una palabra cortada y termina aqui.\n\n" +
		"Otro parrafo de la primera pagina.\n\n## Alcance\n\n- un punto de la lista\n- otro punto de la lista\n\n" +
		"<!-- página 2 -->\n\nTexto de la segunda pagina con varias palabras para el cuerpo."
	if converted.Markdown != want {
		t.Fatalf("pdf markdown:\n%s\nwant:\n%s", converted.Markdown, want)
	}
	if converted.Pages != 2 || converted.Scanned {
		t.Fatalf("pdf pages %d scanned %v", converted.Pages, converted.Scanned)
	}

	count, err := PdfPageCount(pdfFile(page1, page2, page2))
	if err != nil || count != 3 {
		t.Fatalf("PdfPageCount = %d, %v", count, err)
	}
}

func TestConvertScannedPdf(t *testing.T) {
	converted, err := ConvertFile("scan.pdf", pdfFile("0 0 m 100 100 l S", "0 0 m 50 50 l S"))
	if err != nil {
		t.Fatalf("ConvertFile: %v", err)
	}
	if !converted.Scanned || converted.Pages != 2 || HasText(converted.Markdown) {
		t.Fatalf("scanned pdf: %+v", converted)
	}
}

func TestSourceFromFilename(t *testing.T) {
	cases := map[string]string{
		"report.pdf": SourcePDF,
		"doc.DOCX":   SourceDOCX,
		"sheet.xlsx": SourceXLSX,
		"data.csv":   SourceCSV,
		"notes.txt":  SourceTXT,
		"readme.md":  SourceMD,
	}
	for filename, want := range cases {
		got, err := sourceFromFilename(filename)
		if err != nil {
			t.Fatalf("sourceFromFilename(%q): %v", filename, err)
		}
		if got != want {
			t.Fatalf("sourceFromFilename(%q) = %q, want %q", filename, got, want)
		}
	}

	if _, err := sourceFromFilename("archive.zip"); err == nil {
		t.Fatal("expected an error for an unsupported extension")
	}

	if _, err := ConvertFile("old.DOC", []byte("x")); err == nil || err.Error() != MSG_DOC_UNSUPPORTED {
		t.Fatalf("a .doc must ask for DOCX or PDF: %v", err)
	}
}

func TestHasText(t *testing.T) {
	if HasText("<!-- página 1 -->\n\n<!-- page 2 -->\n") {
		t.Fatal("page marks alone are not text")
	}
	if !HasText("<!-- página 1 -->\n\nHola") {
		t.Fatal("text after a mark")
	}
}
