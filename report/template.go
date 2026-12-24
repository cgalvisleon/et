package report

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/mailgun/raymond/v2"
)

// La plantilla de un reporte es Handlebars (decisión 45): aquí con raymond y en el navegador con handlebars.js
// (webapp/src/common/lib/reportTemplate.ts), con los mismos helpers y el mismo documento, para que la vista previa sea
// igual a lo exportado. Un cambio en un helper se hace en los dos lados

// dateText: una fecha o fecha y hora en su texto (YYYY-MM-DD, con THH:mm[:ss] opcional), sin zona horaria
var dateText = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2}))?)?`)

// dateTokens: los tokens de un formato de fecha, en el orden en que se reemplazan
var dateTokens = []string{"YYYY", "MM", "DD", "HH", "mm", "ss"}

/**
* Render: El cuerpo HTML de la plantilla (template.html) con la raíz dada ({fuentes…, params, report, now}) y los helpers
* con el formato del template
* @param template, root et.Json
* @return string, error
**/
func Render(template, root et.Json) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf(MSG_TEMPLATE_ERROR, fmt.Sprint(r))
		}
	}()

	tpl, err := raymond.Parse(template.Str("html"))
	if err != nil {
		return "", fmt.Errorf(MSG_TEMPLATE_ERROR, err.Error())
	}

	format := template.Json("format")
	tpl.RegisterHelpers(templateHelpers(format))
	ctx, err := plainOf(root)
	if err != nil {
		return "", err
	}

	result, err = tpl.Exec(ctx)
	if err != nil {
		return "", fmt.Errorf(MSG_TEMPLATE_ERROR, err.Error())
	}

	return result, nil
}

/**
* Document: El documento HTML completo: la página (@page con tamaño, orientación y márgenes en mm), el salto de página,
* el css del template y el cuerpo
* @param template et.Json, body string
* @return string
**/
func Document(template et.Json, body string) string {
	page := template.Json("page")
	margins := page.Json("margins")
	size := page.ValStr("A4", "size")
	orientation := page.ValStr("portrait", "orientation")
	sides := []any{}
	for _, side := range pageMargins {
		margin := margins.ValNum(10, side)
		sides = append(sides, strconv.FormatFloat(margin, 'f', -1, 64))
	}
	margin := fmt.Sprintf("%smm %smm %smm %smm", sides...)
	css := template.Str("css")

	return fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><style>@page { size: %s %s; margin: %s; }
.page-break { break-after: page; }
%s</style></head><body>%s</body></html>`, size, orientation, margin, css, body)
}

/**
* plainOf: La raíz como JSON plano (map[string]any, []any, float64…), igual a lo que ve handlebars.js en el navegador
* @param root et.Json
* @return any, error
**/
func plainOf(root et.Json) (any, error) {
	bt, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}

	var result any
	if err := json.Unmarshal(bt, &result); err != nil {
		return nil, err
	}

	return result, nil
}

/**
* templateHelpers: Los helpers de la plantilla con el formato dado: number, currency, date, sum, avg, count, min, max,
* groupBy, chart, barcode, pageBreak, pageNumber, totalPages, eq, ne, gt y lt (if y each son los de Handlebars)
* @param format et.Json
* @return map[string]any
**/
func templateHelpers(format et.Json) map[string]any {
	return map[string]any{
		// {{number v [decimales=2]}}
		"number": func(args ...any) any {
			value, ok := numberOf(argOf(args, 0))
			if !ok {
				return textOf(argOf(args, 0))
			}
			decimals := decimalsOf(args)
			return formatNumber(value, decimals, format)
		},
		// {{currency v [decimales=2]}}: el símbolo y el número; un negativo, -$1.234,50
		"currency": func(args ...any) any {
			value, ok := numberOf(argOf(args, 0))
			if !ok {
				return textOf(argOf(args, 0))
			}
			decimals := decimalsOf(args)
			text := formatNumber(math.Abs(value), decimals, format)
			symbol := format.Str("currency")
			if value < 0 {
				return "-" + symbol + text
			}
			return symbol + text
		},
		// {{date v [formato]}}: tokens YYYY MM DD HH mm ss sobre el texto de la fecha
		"date": func(args ...any) any {
			text := textOf(argOf(args, 0))
			layout := format.Str("date")
			if len(args) > 1 {
				layout = textOf(args[1])
			}
			return formatDate(text, layout)
		},
		"sum": func(rows any, field string) any {
			values := valuesOf(rows, field)
			total := 0.0
			for _, value := range values {
				total += value
			}
			return total
		},
		"avg": func(rows any, field string) any {
			values := valuesOf(rows, field)
			if len(values) == 0 {
				return 0.0
			}
			total := 0.0
			for _, value := range values {
				total += value
			}
			return total / float64(len(values))
		},
		"count": func(rows any) any {
			return len(rowsList(rows))
		},
		"min": func(rows any, field string) any {
			values := valuesOf(rows, field)
			if len(values) == 0 {
				return 0.0
			}
			result := values[0]
			for _, value := range values {
				result = math.Min(result, value)
			}
			return result
		},
		"max": func(rows any, field string) any {
			values := valuesOf(rows, field)
			if len(values) == 0 {
				return 0.0
			}
			result := values[0]
			for _, value := range values {
				result = math.Max(result, value)
			}
			return result
		},
		// {{#groupBy rows "campo"}}{{key}} {{#each items}}…{{/each}}{{else}}sin filas{{/groupBy}}: los grupos en el orden
		// en que aparecen
		"groupBy": func(rows any, field string, options *raymond.Options) any {
			keys := []string{}
			groups := map[string][]any{}
			for _, row := range rowsList(rows) {
				key := textOf(fieldOf(row, field))
				if _, ok := groups[key]; !ok {
					keys = append(keys, key)
				}
				groups[key] = append(groups[key], row)
			}
			if len(keys) == 0 {
				return raymond.SafeString(options.Inverse())
			}

			result := strings.Builder{}
			for _, key := range keys {
				ctx := map[string]any{"key": key, "items": groups[key]}
				result.WriteString(options.FnWith(ctx))
			}
			return raymond.SafeString(result.String())
		},
		// {{chart filas kind="bar|line|pie" label="campo" value="campo" width=400 height=200 color="#4f46e5"}}
		"chart": func(rows any, options *raymond.Options) any {
			return raymond.SafeString(chartSvg(rows, options))
		},
		// {{barcode valor kind="qr|code128" size=100 height=50}}
		"barcode": func(value any, options *raymond.Options) any {
			text := textOf(value)
			return raymond.SafeString(barcodeSvg(text, options))
		},
		"pageBreak": func() any {
			return raymond.SafeString(`<div class="page-break"></div>`)
		},
		// {{pageNumber}} y {{totalPages}}: Chromium los llena en el encabezado y pie del PDF; en el cuerpo quedan vacíos
		"pageNumber": func() any {
			return raymond.SafeString(`<span class="pageNumber"></span>`)
		},
		"totalPages": func() any {
			return raymond.SafeString(`<span class="totalPages"></span>`)
		},
		"eq": func(a, b any) any {
			return compare(a, b) == 0
		},
		"ne": func(a, b any) any {
			return compare(a, b) != 0
		},
		"gt": func(a, b any) any {
			return compare(a, b) > 0
		},
		"lt": func(a, b any) any {
			return compare(a, b) < 0
		},
	}
}

/**
* argOf: El argumento i de un helper variádico (nil si no está)
* @param args []any, i int
* @return any
**/
func argOf(args []any, i int) any {
	if i >= len(args) {
		return nil
	}

	// raymond pasa un nil como un []any vacío a un helper variádico
	if list, ok := args[i].([]any); ok && list == nil {
		return nil
	}

	return args[i]
}

/**
* decimalsOf: Los decimales de number y currency: el segundo argumento o 2
* @param args []any
* @return int
**/
func decimalsOf(args []any) int {
	value, ok := numberOf(argOf(args, 1))
	if !ok || value < 0 {
		return 2
	}

	return int(value)
}

/**
* numberOf: Un valor como número (un texto que parsea también); vacío o nil no lo es
* @param value any
* @return float64, bool
**/
func numberOf(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return 0, false
		}
		number, err := strconv.ParseFloat(text, 64)
		return number, err == nil
	}

	return 0, false
}

/**
* textOf: Un valor como texto (nil, vacío)
* @param value any
* @return string
**/
func textOf(value any) string {
	if value == nil {
		return ""
	}

	if number, ok := value.(float64); ok {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}

	return fmt.Sprintf("%v", value)
}

/**
* formatNumber: Un número redondeado a sus decimales, con separador de miles y decimal del formato
* @param value float64, decimals int, format et.Json
* @return string
**/
func formatNumber(value float64, decimals int, format et.Json) string {
	// Redondea la mitad hacia arriba, como toFixed en el navegador (FormatFloat redondea al par: 1234.5 → 1234)
	scale := math.Pow(10, float64(decimals))
	rounded := math.Round(math.Abs(value)*scale) / scale
	text := strconv.FormatFloat(rounded, 'f', decimals, 64)
	whole, fraction, _ := strings.Cut(text, ".")
	thousands := format.Str("thousands")
	grouped := strings.Builder{}
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteString(thousands)
		}
		grouped.WriteRune(digit)
	}

	result := grouped.String()
	if fraction != "" {
		result += format.Str("decimal") + fraction
	}
	if value < 0 {
		result = "-" + result
	}

	return result
}

/**
* formatDate: Una fecha en su texto con el formato dado; si el texto no es una fecha, tal cual
* @param text, layout string
* @return string
**/
func formatDate(text, layout string) string {
	parts := dateText.FindStringSubmatch(text)
	if parts == nil {
		return text
	}

	result := layout
	for i, token := range dateTokens {
		value := parts[i+1]
		if value == "" {
			value = "00"
		}
		result = strings.ReplaceAll(result, token, value)
	}

	return result
}

/**
* rowsList: Las filas de un valor (una lista; otra cosa, ninguna)
* @param rows any
* @return []any
**/
func rowsList(rows any) []any {
	list, ok := rows.([]any)
	if !ok {
		return []any{}
	}

	return list
}

/**
* fieldOf: El valor de un campo de una fila (con . para anidados)
* @param row any, field string
* @return any
**/
func fieldOf(row any, field string) any {
	value := row
	for _, key := range strings.Split(field, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}

	return value
}

/**
* valuesOf: Los valores numéricos de un campo en las filas (los que no son números se ignoran)
* @param rows any, field string
* @return []float64
**/
func valuesOf(rows any, field string) []float64 {
	result := []float64{}
	for _, row := range rowsList(rows) {
		value, ok := numberOf(fieldOf(row, field))
		if ok {
			result = append(result, value)
		}
	}

	return result
}

/**
* compare: Compara dos valores: como números si ambos lo son, si no como texto
* @param a, b any
* @return int
**/
func compare(a, b any) int {
	x, okA := numberOf(a)
	y, okB := numberOf(b)
	if okA && okB {
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	}

	textA := textOf(a)
	textB := textOf(b)
	return strings.Compare(textA, textB)
}
