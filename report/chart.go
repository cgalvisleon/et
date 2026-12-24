package report

import (
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"

	"github.com/mailgun/raymond/v2"
)

// Los gráficos de la plantilla ({{chart filas kind="bar|line|pie" label="campo" value="campo"}}), en SVG con el mismo
// algoritmo que el navegador (reportTemplate.ts): un cambio va en los dos

// chartColors: los colores de las porciones de un pie
var chartColors = []string{"#4f46e5", "#16a34a", "#ea580c", "#0891b2", "#db2777", "#ca8a04", "#7c3aed", "#dc2626"}

// chartMaxRows: las filas que dibuja un gráfico como máximo
const chartMaxRows = 50

/**
* chartNumber: Un número del SVG con dos decimales como máximo (sin ceros de más)
* @param value float64
* @return string
**/
func chartNumber(value float64) string {
	rounded := math.Round(value*100) / 100
	if rounded == 0 {
		rounded = 0 // sin -0
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

/**
* hashNumber: Un número del hash de un helper o su valor por defecto
* @param options *raymond.Options, name string, def float64
* @return float64
**/
func hashNumber(options *raymond.Options, name string, def float64) float64 {
	value, ok := numberOf(options.HashProp(name))
	if !ok {
		return def
	}

	return value
}

/**
* hashText: Un texto del hash de un helper o su valor por defecto
* @param options *raymond.Options, name, def string
* @return string
**/
func hashText(options *raymond.Options, name, def string) string {
	value := options.HashStr(name)
	if value == "" {
		return def
	}

	return value
}

/**
* chartSvg: El SVG de un gráfico de barras (por defecto), líneas o pie sobre las filas
* @param rows any, options *raymond.Options
* @return string
**/
func chartSvg(rows any, options *raymond.Options) string {
	kind := hashText(options, "kind", "bar")
	label := options.HashStr("label")
	field := options.HashStr("value")
	color := hashText(options, "color", "#4f46e5")
	width := hashNumber(options, "width", 400)
	height := hashNumber(options, "height", 200)

	list := rowsList(rows)
	if len(list) > chartMaxRows {
		list = list[:chartMaxRows]
	}
	values := []float64{}
	labels := []string{}
	for _, row := range list {
		value, _ := numberOf(fieldOf(row, field))
		values = append(values, value)
		labels = append(labels, textOf(fieldOf(row, label)))
	}

	w := chartNumber(width)
	h := chartNumber(height)
	result := strings.Builder{}
	result.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s" class="chart">`, w, h, w, h))
	if kind == "pie" {
		result.WriteString(pieSvg(values, width, height))
	} else {
		result.WriteString(barsSvg(kind, values, labels, color, width, height))
	}
	result.WriteString("</svg>")
	return result.String()
}

/**
* barsSvg: Las barras (bar) o la línea (line) de un gráfico y sus etiquetas debajo
* @param kind string, values []float64, labels []string, color string, width, height float64
* @return string
**/
func barsSvg(kind string, values []float64, labels []string, color string, width, height float64) string {
	if len(values) == 0 {
		return ""
	}

	top := 0.0
	for _, value := range values {
		top = math.Max(top, value)
	}
	if top == 0 {
		top = 1
	}

	pad := 20.0
	slot := width / float64(len(values))
	area := height - pad - 8
	result := strings.Builder{}
	points := []string{}
	for i, value := range values {
		size := math.Max(value, 0) / top * area
		y := chartNumber(height - pad - size)
		if kind == "line" {
			x := chartNumber(float64(i)*slot + slot/2)
			points = append(points, x+","+y)
			continue
		}
		x := chartNumber(float64(i)*slot + slot*0.15)
		bar := chartNumber(slot * 0.7)
		result.WriteString(fmt.Sprintf(`<rect x="%s" y="%s" width="%s" height="%s" fill="%s"/>`, x, y, bar, chartNumber(size), html.EscapeString(color)))
	}
	if kind == "line" {
		result.WriteString(fmt.Sprintf(`<polyline fill="none" stroke="%s" stroke-width="2" points="%s"/>`, html.EscapeString(color), strings.Join(points, " ")))
	}

	for i, label := range labels {
		x := chartNumber(float64(i)*slot + slot/2)
		y := chartNumber(height - 6)
		result.WriteString(fmt.Sprintf(`<text x="%s" y="%s" font-size="10" text-anchor="middle">%s</text>`, x, y, html.EscapeString(label)))
	}

	return result.String()
}

/**
* pieSvg: Las porciones de un pie (solo los valores positivos), desde arriba en el sentido del reloj
* @param values []float64, width, height float64
* @return string
**/
func pieSvg(values []float64, width, height float64) string {
	total := 0.0
	for _, value := range values {
		if value > 0 {
			total += value
		}
	}
	if total == 0 {
		return ""
	}

	cx := width / 2
	cy := height / 2
	r := math.Min(width, height)/2 - 4
	angle := -math.Pi / 2
	result := strings.Builder{}
	slice := 0
	for _, value := range values {
		if value <= 0 {
			continue
		}
		color := chartColors[slice%len(chartColors)]
		slice++
		if value == total {
			result.WriteString(fmt.Sprintf(`<circle cx="%s" cy="%s" r="%s" fill="%s"/>`, chartNumber(cx), chartNumber(cy), chartNumber(r), color))
			continue
		}

		sweep := value / total * 2 * math.Pi
		x1 := chartNumber(cx + r*math.Cos(angle))
		y1 := chartNumber(cy + r*math.Sin(angle))
		angle += sweep
		x2 := chartNumber(cx + r*math.Cos(angle))
		y2 := chartNumber(cy + r*math.Sin(angle))
		large := 0
		if sweep > math.Pi {
			large = 1
		}
		path := fmt.Sprintf("M %s %s L %s %s A %s %s 0 %d 1 %s %s Z", chartNumber(cx), chartNumber(cy), x1, y1, chartNumber(r), chartNumber(r), large, x2, y2)
		result.WriteString(fmt.Sprintf(`<path d="%s" fill="%s"/>`, path, color))
	}

	return result.String()
}
