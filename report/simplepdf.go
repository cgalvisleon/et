package report

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/timezone"
)

// El PDF simple: lo que se genera sin Gotenberg (un entorno de desarrollo sin él). No pinta la plantilla: el nombre del
// reporte, los parámetros y una tabla por fuente con sus campos, en Helvetica (WinAnsi), con el tamaño, la orientación
// y los márgenes del template y el número de página al pie

// ptPerMm: los puntos PDF de un mm
const ptPerMm = 72 / 25.4

// Las medidas de la tabla, en puntos
const (
	pdfRowHeight = 11.0
	pdfFontSize  = 8.0
	pdfMinColumn = 51.0
	pdfCharWidth = 0.55
)

// pdfOp: un texto o una línea de una página
type pdfOp struct {
	text   string
	x, y   float64
	size   float64
	bold   bool
	gray   bool
	line   bool
	x2, y2 float64
}

// pdfLayout: las páginas que se van llenando de arriba abajo
type pdfLayout struct {
	width, height            float64
	top, right, bottom, left float64
	pages                    [][]pdfOp
	y                        float64
}

/**
* SimplePdf: El PDF simple de un reporte con sus datos
* @param definition, report et.Json, data et.Item
* @return []byte, error
**/
func SimplePdf(definition, report et.Json, data et.Item) ([]byte, error) {
	page := definition.Json("template").Json("page")
	size, ok := pageMm[page.Str("size")]
	if !ok {
		size = pageMm["A4"]
	}
	width, height := size[0]*ptPerMm, size[1]*ptPerMm
	if page.Str("orientation") == "landscape" {
		width, height = height, width
	}
	margins := page.Json("margins")
	l := &pdfLayout{
		width: width, height: height,
		top: margins.ValNum(10, "top") * ptPerMm, right: margins.ValNum(10, "right") * ptPerMm,
		bottom: margins.ValNum(10, "bottom")*ptPerMm + 12, left: margins.ValNum(10, "left") * ptPerMm,
	}
	l.newPage()

	title := report.Str("name")
	if title == "" {
		title = report.Str("code")
	}
	l.text(title, 14, true, false)
	l.text(strings.TrimSpace(report.Str("code")+"  "+timezone.Now().Format("2006-01-02 15:04")), 9, false, true)
	params := data.Result.Json("params")
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		l.text(fmt.Sprintf("%s: %s", key, csvCell(params[key])), 9, false, true)
	}
	l.y -= 6

	plain, err := plainOf(data.Result.Json("data"))
	if err != nil {
		return nil, err
	}
	sources, _ := plain.(map[string]any)
	failed := data.Result.Json("errors")
	for _, source := range definition.ArrayJson("sources") {
		name := source.Str("name")
		rows := rowsList(sources[name])
		l.space(pdfRowHeight * 3)
		l.text(fmt.Sprintf("%s (%d)", name, len(rows)), 11, true, false)
		if message := failed.Str(name); message != "" {
			l.text(message, pdfFontSize, false, true)
			continue
		}
		l.table(rows)
		l.y -= 8
	}

	return l.bytes(), nil
}

/**
* newPage: Empieza una página
**/
func (l *pdfLayout) newPage() {
	l.pages = append(l.pages, []pdfOp{})
	l.y = l.height - l.top
}

/**
* space: Pasa a otra página si no queda ese alto
* @param needed float64
**/
func (l *pdfLayout) space(needed float64) {
	if l.y-needed < l.bottom {
		l.newPage()
	}
}

/**
* add: Suma una operación a la página actual
* @param op pdfOp
**/
func (l *pdfLayout) add(op pdfOp) {
	last := len(l.pages) - 1
	l.pages[last] = append(l.pages[last], op)
}

/**
* text: Una línea de texto a lo ancho, recortada
* @param text string, size float64, bold, gray bool
**/
func (l *pdfLayout) text(text string, size float64, bold, gray bool) {
	height := size * 1.4
	l.space(height)
	l.y -= height
	l.add(pdfOp{text: fit(text, l.width-l.left-l.right, size), x: l.left, y: l.y, size: size, bold: bold, gray: gray})
}

/**
* table: Las filas en columnas iguales (las que caben); el encabezado se repite en cada página
* @param rows []any
**/
func (l *pdfLayout) table(rows []any) {
	columns := RowsColumns(rows)
	if len(columns) == 0 {
		return
	}
	available := l.width - l.left - l.right
	most := max(int(available/pdfMinColumn), 1)
	hidden := 0
	if len(columns) > most {
		hidden = len(columns) - most
		columns = columns[:most]
	}
	column := available / float64(len(columns))

	header := func() {
		l.space(pdfRowHeight * 2)
		l.y -= pdfRowHeight
		for i, name := range columns {
			l.add(pdfOp{text: fit(name, column-4, pdfFontSize), x: l.left + float64(i)*column, y: l.y, size: pdfFontSize, bold: true})
		}
		l.add(pdfOp{line: true, x: l.left, y: l.y - 3, x2: l.width - l.right, y2: l.y - 3})
		l.y -= 3
	}
	header()
	for _, row := range rows {
		if l.y-pdfRowHeight < l.bottom {
			l.newPage()
			header()
		}
		l.y -= pdfRowHeight
		object, _ := row.(map[string]any)
		for i, name := range columns {
			l.add(pdfOp{text: fit(csvCell(object[name]), column-4, pdfFontSize), x: l.left + float64(i)*column, y: l.y, size: pdfFontSize})
		}
	}
	if hidden > 0 {
		l.text(fmt.Sprintf("+%d …", hidden), pdfFontSize, false, true)
	}
}

/**
* fit: Un texto en una línea recortado a un ancho aproximado
* @param text string, width, size float64
* @return string
**/
func fit(text string, width, size float64) string {
	text = strings.Join(strings.Fields(text), " ")
	most := int(width / (size * pdfCharWidth))
	runes := []rune(text)
	if most <= 1 || len(runes) <= most {
		return text
	}

	return string(runes[:most-1]) + "…"
}

/**
* bytes: El documento PDF: catálogo, páginas, las dos fuentes y una página con su contenido por cada una
* @return []byte
**/
func (l *pdfLayout) bytes() []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>",
	}
	kids := []string{}
	total := len(l.pages)
	for i, ops := range l.pages {
		pageId := len(objects) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageId))
		footer := pdfOp{text: fmt.Sprintf("%d / %d", i+1, total), size: pdfFontSize, gray: true, y: l.bottom - 12}
		footer.x = l.width - l.right - float64(len(footer.text))*pdfFontSize*pdfCharWidth
		content := l.stream(append(ops, footer))
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", num(l.width), num(l.height), pageId+1),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		)
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), total)

	buffer := &bytes.Buffer{}
	buffer.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = buffer.Len()
		fmt.Fprintf(buffer, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := buffer.Len()
	fmt.Fprintf(buffer, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(buffer, "%010d 00000 n \n", offset)
	}
	info := time.Now().UTC().Format("20060102150405")
	fmt.Fprintf(buffer, "trailer\n<< /Size %d /Root 1 0 R /ID [<%s> <%s>] >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, info, info, xref)
	return buffer.Bytes()
}

/**
* stream: El contenido de una página
* @param ops []pdfOp
* @return string
**/
func (l *pdfLayout) stream(ops []pdfOp) string {
	result := strings.Builder{}
	for _, op := range ops {
		if op.line {
			fmt.Fprintf(&result, "0.6 G 0.5 w %s %s m %s %s l S\n", num(op.x), num(op.y), num(op.x2), num(op.y2))
			continue
		}
		font := "F1"
		if op.bold {
			font = "F2"
		}
		color := "0 g"
		if op.gray {
			color = "0.4 g"
		}
		fmt.Fprintf(&result, "BT %s /%s %s Tf %s %s Td (%s) Tj ET\n", color, font, num(op.size), num(op.x), num(op.y), winAnsi(op.text))
	}

	return result.String()
}

/**
* num: Un número del PDF con dos decimales como máximo
* @param value float64
* @return string
**/
func num(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

// winAnsiExtra: los caracteres de WinAnsi fuera de Latin-1
var winAnsiExtra = map[rune]byte{
	'€': 0x80, '‚': 0x82, '„': 0x84, '…': 0x85, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96,
	'—': 0x97, '™': 0x99,
}

/**
* winAnsi: Un texto en WinAnsi escapado para una cadena del PDF (lo que no tiene, ?)
* @param text string
* @return string
**/
func winAnsi(text string) string {
	result := []byte{}
	for _, r := range text {
		var b byte
		switch {
		case r == '(' || r == ')' || r == '\\':
			result = append(result, '\\', byte(r))
			continue
		case r < 32:
			b = ' '
		case r < 127 || (r >= 160 && r <= 255):
			b = byte(r)
		default:
			extra, ok := winAnsiExtra[r]
			if !ok {
				extra = '?'
			}
			b = extra
		}
		result = append(result, b)
	}

	return string(result)
}
