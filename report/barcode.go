package report

import (
	"fmt"
	"strings"

	"github.com/boombuler/barcode/qr"
	"github.com/mailgun/raymond/v2"
)

// Los códigos de barras de la plantilla ({{barcode valor kind="qr|code128"}}), en SVG como en el navegador
// (reportTemplate.ts): qr con boombuler (modo byte, corrección M) y Code 128 B propio, para que las barras sean las mismas

// code128Widths: los anchos de barra y espacio de cada símbolo de Code 128 (0–106; 104 es Start B y 106 Stop)
var code128Widths = []string{
	"212222", "222122", "222221", "121223", "121322", "131222", "122213", "122312", "132212", "221213",
	"221312", "231212", "112232", "122132", "122231", "113222", "123122", "123221", "223211", "221132",
	"221231", "213212", "223112", "312131", "311222", "321122", "321221", "312212", "322112", "322211",
	"212123", "212321", "232121", "111323", "131123", "131321", "112313", "132113", "132311", "211313",
	"231113", "231311", "112133", "112331", "132131", "113123", "113321", "133121", "313121", "211331",
	"231131", "213113", "213311", "213131", "311123", "311321", "331121", "312113", "312311", "332111",
	"314111", "221411", "431111", "111224", "111422", "121124", "121421", "141122", "141221", "112214",
	"112412", "122114", "122411", "142112", "142211", "241211", "221114", "413111", "241112", "134111",
	"111242", "121142", "121241", "114212", "124112", "124211", "411212", "421112", "421211", "212141",
	"214121", "412121", "111143", "111341", "131141", "114113", "114311", "411113", "411311", "113141",
	"114131", "311141", "411131", "211412", "211214", "211232", "2331112",
}

// Símbolos de Code 128 B
const (
	code128StartB = 104
	code128Stop   = 106
)

// code128Module: el ancho de un módulo de Code 128, en px
const code128Module = 2

/**
* barcodeSvg: El SVG de un código: qr (size px de lado, 100 por defecto) o code128 (height px de alto, 50 por defecto);
* vacío si no hay valor o no se puede codificar
* @param value string, options *raymond.Options
* @return string
**/
func barcodeSvg(value string, options *raymond.Options) string {
	if value == "" {
		return ""
	}

	kind := options.HashStr("kind")
	if kind == "code128" {
		height := hashNumber(options, "height", 50)
		return code128Svg(value, height)
	}

	size := hashNumber(options, "size", 100)
	return qrSvg(value, size)
}

/**
* qrSvg: Un código QR en SVG: un rect blanco y uno negro por módulo
* @param value string, size float64
* @return string
**/
func qrSvg(value string, size float64) string {
	code, err := qr.Encode(value, qr.M, qr.Unicode)
	if err != nil {
		return ""
	}

	count := code.Bounds().Dx()
	module := size / float64(count)
	side := chartNumber(size)
	result := strings.Builder{}
	result.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s" class="barcode">`, side, side, side, side))
	result.WriteString(fmt.Sprintf(`<rect width="%s" height="%s" fill="#fff"/>`, side, side))
	for row := range count {
		for col := range count {
			r, _, _, _ := code.At(col, row).RGBA()
			if r != 0 {
				continue
			}
			x := chartNumber(float64(col) * module)
			y := chartNumber(float64(row) * module)
			width := chartNumber(module)
			result.WriteString(fmt.Sprintf(`<rect x="%s" y="%s" width="%s" height="%s" fill="#000"/>`, x, y, width, width))
		}
	}
	result.WriteString("</svg>")
	return result.String()
}

/**
* code128Svg: Un Code 128 B en SVG (caracteres ASCII 32–127; otro, vacío): Start B, los datos, el checksum y Stop, una
* barra por rect, sin zona en blanco
* @param value string, height float64
* @return string
**/
func code128Svg(value string, height float64) string {
	symbols := []int{code128StartB}
	checksum := code128StartB
	for i, char := range value {
		if char < 32 || char > 127 {
			return ""
		}
		symbol := int(char) - 32
		symbols = append(symbols, symbol)
		checksum += symbol * (i + 1)
	}
	symbols = append(symbols, checksum%103, code128Stop)

	bars := strings.Builder{}
	x := 0
	for _, symbol := range symbols {
		for i, width := range code128Widths[symbol] {
			modules := int(width - '0')
			if i%2 == 0 {
				left := chartNumber(float64(x * code128Module))
				size := chartNumber(float64(modules * code128Module))
				bars.WriteString(fmt.Sprintf(`<rect x="%s" y="0" width="%s" height="%s" fill="#000"/>`, left, size, chartNumber(height)))
			}
			x += modules
		}
	}

	width := chartNumber(float64(x * code128Module))
	tall := chartNumber(height)
	head := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s" class="barcode">`, width, tall, width, tall)
	return head + fmt.Sprintf(`<rect width="%s" height="%s" fill="#fff"/>`, width, tall) + bars.String() + "</svg>"
}
