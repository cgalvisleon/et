package report

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/timezone"
)

// Los formatos de un reporte: PDF (Gotenberg o el PDF simple), Excel (excelize, desde los datos y el layout), Word (el
// HTML como altChunk), JSON y CSV (los datos para exportar) y el HTML tal cual
const (
	ExportPdf  = "pdf"
	ExportXlsx = "xlsx"
	ExportDocx = "docx"
	ExportJson = "json"
	ExportCsv  = "csv"
	ExportHtml = "html"
)

// ExportFormats: los formatos que se pueden permitir en exports.formats (html siempre se puede)
var ExportFormats = []string{ExportPdf, ExportXlsx, ExportDocx, ExportJson, ExportCsv}

// DefaultFormats: los formatos de un reporte sin exports.formats (todos; un consumidor puede dejar menos al arrancar)
var DefaultFormats = []string{ExportPdf, ExportXlsx, ExportDocx, ExportJson, ExportCsv}

// exportTypes: el content type de cada formato
var exportTypes = map[string]string{
	ExportPdf:  "application/pdf",
	ExportXlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	ExportDocx: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	ExportJson: "application/json; charset=utf-8",
	ExportCsv:  "text/csv; charset=utf-8",
	ExportHtml: "text/html; charset=utf-8",
}

// pageMm: el ancho y el alto de cada tamaño de página en vertical, en mm
var pageMm = map[string][2]float64{
	"A4":     {210, 297},
	"Letter": {215.9, 279.4},
	"Legal":  {215.9, 355.6},
	"A3":     {297, 420},
	"A5":     {148, 210},
}

/**
* ContentType: El content type de un formato
* @param format string
* @return string
**/
func ContentType(format string) string {
	return exportTypes[format]
}

/**
* FileName: El nombre del archivo: el code del reporte (o report) y la extensión del formato
* @param report et.Json, format string
* @return string
**/
func FileName(report et.Json, format string) string {
	name := report.Str("code")
	if name == "" {
		name = "report"
	}

	return name + "." + format
}

/**
* rootOf: Ejecuta las fuentes y arma la raíz de la plantilla {fuentes…, params, report, now}, con los datos
* @param definition, report et.Json, runner Runner, input et.Json
* @return et.Json, et.Item, error
**/
func rootOf(definition, report et.Json, runner Runner, input et.Json) (et.Json, et.Item, error) {
	data, err := Data(definition, runner, input)
	if err != nil {
		return nil, et.Item{}, err
	}

	root := et.Json{}
	for name, rows := range data.Result.Json("data") {
		root[name] = rows
	}
	root["params"] = data.Result.Json("params")
	root["report"] = report
	root["now"] = timezone.Now().Format(time.RFC3339)

	return root, data, nil
}

/**
* documentOf: El documento HTML completo de la plantilla con la raíz dada
* @param template, root et.Json
* @return string, error
**/
func documentOf(template, root et.Json) (string, error) {
	body, err := Render(template, root)
	if err != nil {
		return "", err
	}

	return Document(template, body), nil
}

/**
* RenderHtml: El HTML de una definición validada: {html, errors, truncated}
* @param definition, report et.Json, runner Runner, input et.Json
* @return et.Item, error
**/
func RenderHtml(definition, report et.Json, runner Runner, input et.Json) (et.Item, error) {
	root, data, err := rootOf(definition, report, runner, input)
	if err != nil {
		return et.Item{}, err
	}

	html, err := documentOf(definition.Json("template"), root)
	if err != nil {
		return et.Item{}, err
	}

	result := et.Json{"html": html, "errors": data.Result["errors"], "truncated": data.Result["truncated"]}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* Export: Una definición validada exportada: {file (base64), filename, contentType, errors, truncated, engine}
* @param definition, report et.Json, runner Runner, input et.Json, format string
* @return et.Item, error
**/
func Export(definition, report et.Json, runner Runner, input et.Json, format string) (et.Item, error) {
	file, data, engine, err := ExportFile(definition, report, runner, input, format)
	if err != nil {
		return et.Item{}, err
	}

	result := et.Json{
		"file":        base64.StdEncoding.EncodeToString(file),
		"filename":    FileName(report, format),
		"contentType": exportTypes[format],
		"errors":      data.Result["errors"],
		"truncated":   data.Result["truncated"],
	}
	if engine != "" {
		result["engine"] = engine
	}
	return et.Item{Ok: true, Result: result}, nil
}

/**
* ExportFile: Ejecuta las fuentes y arma el archivo del formato; da también los datos y, en pdf, el motor usado
* @param definition, report et.Json, runner Runner, input et.Json, format string
* @return []byte, et.Item, string, error
**/
func ExportFile(definition, report et.Json, runner Runner, input et.Json, format string) ([]byte, et.Item, string, error) {
	formats := definition.Json("exports").ArrayStr("formats")
	if format != ExportHtml && !slices.Contains(formats, format) {
		return nil, et.Item{}, "", fmt.Errorf(MSG_EXPORT_NOT_ALLOWED, format)
	}

	root, data, err := rootOf(definition, report, runner, input)
	if err != nil {
		return nil, et.Item{}, "", err
	}

	template := definition.Json("template")
	engine := ""
	var file []byte
	switch format {
	case ExportXlsx:
		file, err = xlsxOf(definition, data.Result.Json("data"))
	case ExportJson:
		file, err = jsonOf(definition, report, data)
	case ExportCsv:
		file, err = csvOf(definition, data.Result.Json("data"))
	case ExportPdf:
		file, engine, err = pdfOf(definition, report, root, data)
	default:
		html, errDoc := documentOf(template, root)
		file, err = []byte(html), errDoc
		if err == nil && format == ExportDocx {
			file, err = docxOf(template, html)
		}
	}
	if err != nil {
		return nil, et.Item{}, "", err
	}

	return file, data, engine, nil
}

/**
* jsonOf: El conjunto de datos en JSON: {report, params, generated_at, data, errors, truncated}
* @param definition, report et.Json, data et.Item
* @return []byte, error
**/
func jsonOf(definition, report et.Json, data et.Item) ([]byte, error) {
	sources := et.Json{}
	for _, source := range definition.ArrayJson("sources") {
		name := source.Str("name")
		if rows, ok := data.Result.Json("data")[name]; ok {
			sources[name] = rows
		}
	}

	result := et.Json{
		"report":       report,
		"params":       data.Result.Json("params"),
		"generated_at": timezone.Now().Format(time.RFC3339),
		"data":         sources,
		"errors":       data.Result["errors"],
		"truncated":    data.Result["truncated"],
	}
	return json.MarshalIndent(result, "", "  ")
}

/**
* csvOf: Las filas de una fuente en CSV (exports.csv.source o la primera): encabezado con sus campos y una línea por fila
* @param definition, data et.Json
* @return []byte, error
**/
func csvOf(definition, data et.Json) ([]byte, error) {
	options := definition.Json("exports").Json("csv")
	name := options.Str("source")
	if name == "" {
		for _, source := range definition.ArrayJson("sources") {
			name = source.Str("name")
			break
		}
	}

	plain, err := plainOf(et.Json{"rows": data[name]})
	if err != nil {
		return nil, err
	}
	rows := rowsList(plain.(map[string]any)["rows"])
	columns := RowsColumns(rows)

	buffer := &bytes.Buffer{}
	if options.ValBool(true, "bom") {
		buffer.WriteString("\uFEFF")
	}
	writer := csv.NewWriter(buffer)
	separator := []rune(options.ValStr(",", "separator"))
	if len(separator) == 1 {
		writer.Comma = separator[0]
	}
	if len(columns) > 0 {
		if err := writer.Write(columns); err != nil {
			return nil, err
		}
	}
	for _, row := range rows {
		object, _ := row.(map[string]any)
		line := make([]string, len(columns))
		for i, column := range columns {
			line[i] = csvCell(object[column])
		}
		if err := writer.Write(line); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}

	return buffer.Bytes(), nil
}

/**
* csvCell: El texto de una celda: vacío para nulo, JSON para objetos y listas
* @param value any
* @return string
**/
func csvCell(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any, []any:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(raw)
	}

	return textOf(value)
}
