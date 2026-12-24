package report

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/xuri/excelize/v2"
)

// El Excel sale de los datos y del layout, no del HTML (REP-8): cada table del diseño es una hoja con sus columnas, y
// cada detail con fuente es una hoja con sus campos (en orden de x, con el título del texto del pageHeader que está en
// la misma x). Sin ninguno de los dos, una hoja por fuente con todos sus campos. Los números quedan como números y
// number, currency y date llevan su formato de Excel

// sheetName: lo que Excel no acepta en el nombre de una hoja
var sheetName = regexp.MustCompile(`[\[\]:*?/\\]`)

// xlsxColumn: una columna de una hoja (width en mm; 0, a lo ancho del título)
type xlsxColumn struct {
	field    string
	title    string
	width    float64
	format   string
	decimals int
	layout   string
}

// xlsxSheet: una hoja: su fuente, sus columnas y sus filas
type xlsxSheet struct {
	source  string
	columns []xlsxColumn
	rows    []any
}

/**
* xlsxOf: El libro de Excel del reporte con sus datos ({fuente: filas})
* @param definition, data et.Json
* @return []byte, error
**/
func xlsxOf(definition, data et.Json) ([]byte, error) {
	plain, err := plainOf(data)
	if err != nil {
		return nil, err
	}
	sources, _ := plain.(map[string]any)

	sheets := sheetsOf(definition.Json("layout"), sources)
	if len(sheets) == 0 {
		names := []string{}
		for name := range sources {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			rows := rowsList(sources[name])
			sheets = append(sheets, xlsxSheet{source: name, columns: columnsOfRows(rows), rows: rows})
		}
	}

	format := definition.Json("template").Json("format")
	file := excelize.NewFile()
	defer file.Close()

	used := []string{}
	for _, sheet := range sheets {
		name := uniqueSheet(sheet.source, used)
		used = append(used, name)
		if _, err := file.NewSheet(name); err != nil {
			return nil, err
		}
		if err := writeSheet(file, name, sheet, format); err != nil {
			return nil, err
		}
	}
	if len(used) > 0 && !slices.Contains(used, "Sheet1") {
		if err := file.DeleteSheet("Sheet1"); err != nil {
			return nil, err
		}
	}
	file.SetActiveSheet(0)

	buffer, err := file.WriteToBuffer()
	if err != nil {
		return nil, err
	}

	return buffer.Bytes(), nil
}

/**
* RowsXlsx: Un libro con una sola hoja de las filas: el encabezado son sus campos (RowsColumns) y una fila por cada una
* (el export de los buckets en el engine)
* @param sheet string, rows []any
* @return []byte, error
**/
func RowsXlsx(sheet string, rows []any) ([]byte, error) {
	file := excelize.NewFile()
	defer file.Close()

	if err := file.SetSheetName("Sheet1", sheet); err != nil {
		return nil, err
	}

	data := xlsxSheet{source: sheet, columns: columnsOfRows(rows), rows: rows}
	if err := writeSheet(file, sheet, data, et.Json{}); err != nil {
		return nil, err
	}

	buffer, err := file.WriteToBuffer()
	if err != nil {
		return nil, err
	}

	return buffer.Bytes(), nil
}

/**
* RowsColumns: Los campos de las filas en el orden en que aparecen (los de cada fila, ordenados)
* @param rows []any
* @return []string
**/
func RowsColumns(rows []any) []string {
	result := []string{}
	for _, column := range columnsOfRows(rows) {
		result = append(result, column.field)
	}

	return result
}

/**
* sheetsOf: Las hojas del layout: una por table y una por detail con fuente
* @param layout et.Json, sources map[string]any
* @return []xlsxSheet
**/
func sheetsOf(layout et.Json, sources map[string]any) []xlsxSheet {
	result := []xlsxSheet{}
	bands := layout.ArrayJson("bands")
	titles := map[int]string{}
	for _, band := range bands {
		if band.Str("type") != "pageHeader" {
			continue
		}
		for _, item := range band.ArrayJson("items") {
			if item.Str("type") == "text" {
				x := int(math.Round(item.Num("x")))
				titles[x] = strings.TrimSpace(item.Json("props").Str("text"))
			}
		}
	}

	for _, band := range bands {
		items := band.ArrayJson("items")
		for _, item := range items {
			props := item.Json("props")
			source := props.Str("source")
			if item.Str("type") != "table" || sources[source] == nil {
				continue
			}
			columns := []xlsxColumn{}
			for _, column := range props.ArrayJson("columns") {
				columns = append(columns, xlsxColumn{
					field:    column.Str("field"),
					title:    column.ValStr(column.Str("field"), "title"),
					width:    column.Num("width"),
					format:   column.Str("format"),
					decimals: column.ValInt(2, "decimals"),
				})
			}
			result = append(result, xlsxSheet{source: source, columns: columns, rows: rowsList(sources[source])})
		}

		source := band.Str("source")
		if band.Str("type") != "detail" || sources[source] == nil {
			continue
		}
		fields := []et.Json{}
		for _, item := range items {
			if item.Str("type") == "field" && item.Json("props").Str("field") != "" {
				fields = append(fields, item)
			}
		}
		if len(fields) == 0 {
			continue
		}
		slices.SortStableFunc(fields, func(a, b et.Json) int {
			return compare(a.Num("x"), b.Num("x"))
		})
		columns := []xlsxColumn{}
		for _, item := range fields {
			props := item.Json("props")
			field := props.Str("field")
			x := int(math.Round(item.Num("x")))
			title := titles[x]
			if title == "" {
				title = field
			}
			columns = append(columns, xlsxColumn{
				field:    field,
				title:    title,
				width:    item.Num("w"),
				format:   props.Str("format"),
				decimals: props.ValInt(2, "decimals"),
				layout:   props.Str("layout"),
			})
		}
		result = append(result, xlsxSheet{source: source, columns: columns, rows: rowsList(sources[source])})
	}

	return result
}

/**
* columnsOfRows: Las columnas de una fuente sin diseño: los campos de sus filas en el orden en que aparecen
* @param rows []any
* @return []xlsxColumn
**/
func columnsOfRows(rows []any) []xlsxColumn {
	result := []xlsxColumn{}
	seen := map[string]bool{}
	for _, row := range rows {
		object, ok := row.(map[string]any)
		if !ok {
			continue
		}
		keys := []string{}
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if !seen[key] {
				seen[key] = true
				result = append(result, xlsxColumn{field: key, title: key, decimals: 2})
			}
		}
	}

	return result
}

/**
* uniqueSheet: El nombre de una hoja: sin los caracteres que Excel no acepta, de 31 caracteres como máximo y sin repetir
* @param name string, used []string
* @return string
**/
func uniqueSheet(name string, used []string) string {
	base := sheetName.ReplaceAllString(name, "_")
	if base == "" {
		base = "Sheet"
	}
	base = truncate(base, 31)
	result := base
	for i := 2; slices.Contains(used, result); i++ {
		suffix := " (" + textOf(float64(i)) + ")"
		result = truncate(base, 31-len(suffix)) + suffix
	}

	return result
}

/**
* truncate: Un texto con a lo más size caracteres
* @param text string, size int
* @return string
**/
func truncate(text string, size int) string {
	runes := []rune(text)
	if len(runes) <= size {
		return text
	}

	return string(runes[:size])
}

/**
* writeSheet: Escribe la hoja: los títulos en negrita con la fila fija y los valores con el formato de su columna
* @param file *excelize.File, name string, sheet xlsxSheet, format et.Json
* @return error
**/
func writeSheet(file *excelize.File, name string, sheet xlsxSheet, format et.Json) error {
	head, err := file.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true},
		Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"#F4F4F5"}},
	})
	if err != nil {
		return err
	}

	for i, column := range sheet.columns {
		cell, err := excelize.CoordinatesToCellName(i+1, 1)
		if err != nil {
			return err
		}
		if err := file.SetCellValue(name, cell, column.title); err != nil {
			return err
		}
		if err := file.SetCellStyle(name, cell, cell, head); err != nil {
			return err
		}

		width := math.Max(float64(len([]rune(column.title)))+2, 10)
		if column.width > 0 {
			width = column.width * 0.55
		}
		letter, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			return err
		}
		if err := file.SetColWidth(name, letter, letter, math.Min(width, 80)); err != nil {
			return err
		}

		style, err := columnStyle(file, column, format)
		if err != nil {
			return err
		}
		for j, row := range sheet.rows {
			cell, err := excelize.CoordinatesToCellName(i+1, j+2)
			if err != nil {
				return err
			}
			value := cellValue(fieldOf(row, column.field), column.format)
			if err := file.SetCellValue(name, cell, value); err != nil {
				return err
			}
			if style == 0 {
				continue
			}
			if err := file.SetCellStyle(name, cell, cell, style); err != nil {
				return err
			}
		}
	}

	return file.SetPanes(name, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
}

/**
* columnStyle: El estilo del formato de una columna (number, currency o date); 0 si no tiene
* @param file *excelize.File, column xlsxColumn, format et.Json
* @return int, error
**/
func columnStyle(file *excelize.File, column xlsxColumn, format et.Json) (int, error) {
	digits := "#,##0"
	if column.decimals > 0 {
		digits += "." + strings.Repeat("0", column.decimals)
	}

	code := ""
	switch column.format {
	case "number":
		code = digits
	case "currency":
		symbol := strings.ReplaceAll(format.Str("currency"), `"`, "")
		code = `"` + symbol + `"` + digits
	case "date":
		layout := column.layout
		if layout == "" {
			layout = format.Str("date")
		}
		code = excelDate(layout)
	}
	if code == "" {
		return 0, nil
	}

	return file.NewStyle(&excelize.Style{CustomNumFmt: &code})
}

/**
* excelDate: Un formato de fecha de la plantilla (YYYY MM DD HH mm ss) como formato de Excel
* @param layout string
* @return string
**/
func excelDate(layout string) string {
	replacer := strings.NewReplacer("YYYY", "yyyy", "MM", "mm", "DD", "dd", "HH", "hh")
	return replacer.Replace(layout)
}

/**
* cellValue: El valor de una celda: un número como número (también si viene como texto en number o currency), una fecha
* de date como fecha, un objeto o lista como su JSON y lo demás tal cual
* @param value any, format string
* @return any
**/
func cellValue(value any, format string) any {
	switch format {
	case "number", "currency":
		if number, ok := numberOf(value); ok {
			return number
		}
	case "date":
		parts := dateText.FindStringSubmatch(textOf(value))
		if parts != nil {
			layout := "2006-01-02T15:04:05"
			text := parts[1] + "-" + parts[2] + "-" + parts[3] + "T" + valueOr(parts[4]) + ":" + valueOr(parts[5]) + ":" + valueOr(parts[6])
			date, err := time.Parse(layout, text)
			if err == nil {
				return date
			}
		}
	}

	switch v := value.(type) {
	case map[string]any, []any:
		bt, _ := json.Marshal(v)
		return string(bt)
	}

	return value
}

/**
* valueOr: Una parte de la hora; vacía, 00
* @param part string
* @return string
**/
func valueOr(part string) string {
	if part == "" {
		return "00"
	}

	return part
}
