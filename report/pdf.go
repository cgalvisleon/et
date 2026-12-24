package report

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cgalvisleon/et/envar"
	"github.com/cgalvisleon/et/et"
)

// El PDF sale de Gotenberg: Chromium imprime el documento HTML con el tamaño, la orientación y los márgenes
// del template, y el encabezado y pie de exports.pdf en los márgenes superior e inferior de cada página

// pdfTimeout: lo que se espera a Gotenberg
const pdfTimeout = 60 * time.Second

// pdfRoute: la ruta de Gotenberg que convierte HTML con Chromium
const pdfRoute = "/forms/chromium/convert/html"

// errGotenbergDown: Gotenberg no respondió (sin conexión): se usa el PDF simple
type errGotenbergDown struct{ err error }

/**
* Error: El mensaje del error de exportación
* @return string
**/
/**
* Error: El mensaje del error de exportación
* @return string
**/
func (e errGotenbergDown) Error() string { return fmt.Sprintf(MSG_EXPORT_FAILED, e.err.Error()) }

/**
* pdfOf: El PDF del reporte con Gotenberg; si no responde y REPORT_PDF_FALLBACK no es false, el PDF simple con los datos
* @param definition, report, root et.Json, data et.Item
* @return []byte, string (gotenberg o simple), error
**/
func pdfOf(definition, report, root et.Json, data et.Item) ([]byte, string, error) {
	file, err := gotenbergPdf(definition, root)
	if err == nil {
		return file, "gotenberg", nil
	}
	if _, down := err.(errGotenbergDown); !down || !envar.GetBool("REPORT_PDF_FALLBACK", true) {
		return nil, "", err
	}

	file, err = SimplePdf(definition, report, data)
	if err != nil {
		return nil, "", err
	}
	return file, "simple", nil
}

/**
* gotenbergPdf: El documento, el encabezado y el pie renderizados y enviados a Gotenberg (GOTENBERG_URL)
* @param definition, root et.Json
* @return []byte, error
**/
func gotenbergPdf(definition, root et.Json) ([]byte, error) {
	template := definition.Json("template")
	html, err := documentOf(template, root)
	if err != nil {
		return nil, err
	}

	files := map[string]string{"index.html": html}
	pdf := definition.Json("exports").Json("pdf")
	for _, part := range []string{"header", "footer"} {
		source := pdf.Str(part)
		if strings.TrimSpace(source) == "" {
			continue
		}
		partTemplate := template.Clone()
		partTemplate["html"] = source
		body, err := Render(partTemplate, root)
		if err != nil {
			return nil, err
		}
		files[part+".html"] = pdfPart(template, body)
	}

	page := template.Json("page")
	fields := pageFields(page)
	return gotenberg(files, fields)
}

/**
* HtmlPdf: Un documento HTML convertido a PDF por Gotenberg; page es {size, orientation, margins} como el page de un
* template (sin size, A4; sin orientation, vertical; sin margins, 0)
* @param html string, page et.Json
* @return []byte, error
**/
func HtmlPdf(html string, page et.Json) ([]byte, error) {
	files := map[string]string{"index.html": html}
	return gotenberg(files, pageFields(page))
}

/**
* pageFields: Los campos de Gotenberg de la página: tamaño (A4 si no es uno de pageMm), orientación y márgenes en mm
* @param page et.Json
* @return map[string]string
**/
func pageFields(page et.Json) map[string]string {
	margins := page.Json("margins")
	size, ok := pageMm[page.Str("size")]
	if !ok {
		size = pageMm["A4"]
	}

	return map[string]string{
		"paperWidth":      mmOf(size[0]),
		"paperHeight":     mmOf(size[1]),
		"landscape":       strconv.FormatBool(page.Str("orientation") == "landscape"),
		"marginTop":       mmOf(margins.Num("top")),
		"marginRight":     mmOf(margins.Num("right")),
		"marginBottom":    mmOf(margins.Num("bottom")),
		"marginLeft":      mmOf(margins.Num("left")),
		"printBackground": "true",
	}
}

/**
* pdfPart: El documento del encabezado o pie de Chromium: con el css del template, su tamaño de letra y los márgenes
* laterales; el cuerpo en un div a lo ancho
* @param template et.Json, body string
* @return string
**/
func pdfPart(template et.Json, body string) string {
	margins := template.Json("page").Json("margins")
	right := mmOf(margins.Num("right"))
	left := mmOf(margins.Num("left"))
	css := template.Str("css")

	return fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><style>html, body { margin: 0; padding: 0; }
body { width: 100%%; padding: 0 %s 0 %s; box-sizing: border-box; font-size: 9pt; -webkit-print-color-adjust: exact; }
%s</style></head><body><div style="width: 100%%">%s</div></body></html>`, right, left, css, body)
}

/**
* mmOf: Una medida en mm como la lee Gotenberg (10mm)
* @param value float64
* @return string
**/
func mmOf(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64) + "mm"
}

/**
* gotenberg: Envía los archivos y campos a la ruta de Chromium de Gotenberg y devuelve el PDF
* @param files, fields map[string]string
* @return []byte, error
**/
func gotenberg(files, fields map[string]string) ([]byte, error) {
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	for name, content := range files {
		part, err := form.CreateFormFile("files", name)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write([]byte(content)); err != nil {
			return nil, err
		}
	}
	for name, value := range fields {
		if err := form.WriteField(name, value); err != nil {
			return nil, err
		}
	}
	if err := form.Close(); err != nil {
		return nil, err
	}

	url := strings.TrimRight(envar.GetStr("GOTENBERG_URL", "http://localhost:3000"), "/") + pdfRoute
	req, err := http.NewRequest(http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())

	client := &http.Client{Timeout: pdfTimeout}
	res, err := client.Do(req)
	if err != nil {
		return nil, errGotenbergDown{err: err}
	}
	defer res.Body.Close()

	result, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf(MSG_EXPORT_FAILED, err.Error())
	}
	if res.StatusCode != http.StatusOK {
		message := strings.TrimSpace(string(result))
		return nil, fmt.Errorf(MSG_EXPORT_FAILED, fmt.Sprintf("%d %s", res.StatusCode, message))
	}

	return result, nil
}
