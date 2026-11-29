package ia

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Files are converted to Markdown before they are indexed: headings (#), lists and tables survive the conversion and
// the chunker (chunk.go) splits by them. A table is a Markdown table whose first row is the header; a PDF marks the
// start of each page with PageMark

// Table: a table of a file (a sheet of an Excel workbook or a CSV): its name, the header (the first non-empty row) and
// the data rows, each with as many cells as the header
type Table struct {
	Name   string
	Header []string
	Rows   [][]string
}

// pageMarkPattern: the page mark PageMark writes (also «page» and «pagina», as a model or a person editing the
// Markdown may write it)
var pageMarkPattern = regexp.MustCompile(`^<!--\s*(?i:página|pagina|page)\s+(\d+)\s*-->$`)

/**
* PageMark: The mark before the content of page n of a PDF: <!-- página n -->
* @param n int
* @return string
**/
func PageMark(n int) string {
	return fmt.Sprintf("<!-- página %d -->", n)
}

/**
* pageOf: The page number of a line that is a page mark; 0 when it is not one
* @param line string
* @return int
**/
func pageOf(line string) int {
	match := pageMarkPattern.FindStringSubmatch(strings.TrimSpace(line))
	if match == nil {
		return 0
	}

	n, _ := strconv.Atoi(match[1])
	return n
}

/**
* cellText: The text of a cell inside a Markdown table: trimmed, with the pipe escaped and line breaks as <br>
* @param value string
* @return string
**/
func cellText(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "|", `\|`)
	return strings.ReplaceAll(value, "\n", "<br>")
}

/**
* tableRow: A row of a Markdown table: | a | b |
* @param cells []string
* @return string
**/
func tableRow(cells []string) string {
	parts := make([]string, len(cells))
	for i, cell := range cells {
		parts[i] = cellText(cell)
	}

	return "| " + strings.Join(parts, " | ") + " |"
}

/**
* MarkdownTable: A Markdown table: the header, its separator line and the rows, each padded or cut to the width of the
* header. Without a header, empty
* @param header []string, rows [][]string
* @return string
**/
func MarkdownTable(header []string, rows [][]string) string {
	if len(header) == 0 {
		return ""
	}

	separator := make([]string, len(header))
	for i := range separator {
		separator[i] = "---"
	}

	lines := []string{tableRow(header), "| " + strings.Join(separator, " | ") + " |"}
	for _, row := range rows {
		lines = append(lines, tableRow(fitRow(row, len(header))))
	}

	return strings.Join(lines, "\n")
}

/**
* fitRow: A row with exactly width cells
* @param row []string, width int
* @return []string
**/
func fitRow(row []string, width int) []string {
	result := make([]string, width)
	copy(result, row)
	return result
}

/**
* emptyRow: Whether every cell of a row is empty
* @param row []string
* @return bool
**/
func emptyRow(row []string) bool {
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}

	return true
}

/**
* tableOf: A table from the rows of a sheet or a CSV: empty rows dropped, the first one is the header and the width is
* that of the widest row (a header cell without a name becomes «Columna n»). Without rows, ok false
* @param name string, rows [][]string
* @return Table, bool
**/
func tableOf(name string, rows [][]string) (Table, bool) {
	kept := [][]string{}
	width := 0
	for _, row := range rows {
		if emptyRow(row) {
			continue
		}
		kept = append(kept, row)
		width = max(width, len(row))
	}

	if len(kept) == 0 {
		return Table{}, false
	}

	header := fitRow(kept[0], width)
	for i, cell := range header {
		if strings.TrimSpace(cell) == "" {
			header[i] = fmt.Sprintf("Columna %d", i+1)
		}
	}

	data := make([][]string, 0, len(kept)-1)
	for _, row := range kept[1:] {
		data = append(data, fitRow(row, width))
	}

	return Table{Name: name, Header: header, Rows: data}, true
}

/**
* Markdown: The table as Markdown
* @return string
**/
func (t Table) Markdown() string {
	return MarkdownTable(t.Header, t.Rows)
}
