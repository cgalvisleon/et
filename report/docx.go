package report

import (
	"archive/zip"
	"bytes"
	"fmt"
	"math"

	"github.com/cgalvisleon/et/et"
)

// El Word es un .docx mínimo que lleva el documento HTML como altChunk: Word lo convierte al abrirlo (se ve como el
// HTML; LibreOffice y Google Docs pueden mostrarlo peor). La sección tiene el tamaño, la orientación y los márgenes del
// template

// twipsPerMm: los twips (1/1440 pulgadas) de un mm
const twipsPerMm = 1440 / 25.4

const docxContentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="html" ContentType="text/html"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`

const docxRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

const docxDocumentRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="htmlChunk" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/aFChunk" Target="report.html"/></Relationships>`

const docxDocument = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body><w:altChunk r:id="htmlChunk"/><w:sectPr><w:pgSz w:w="%d" w:h="%d"%s/><w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="0" w:footer="0" w:gutter="0"/></w:sectPr></w:body></w:document>`

/**
* docxOf: El .docx con el documento HTML del reporte
* @param template et.Json, html string
* @return []byte, error
**/
func docxOf(template et.Json, html string) ([]byte, error) {
	page := template.Json("page")
	margins := page.Json("margins")
	size := pageMm[page.Str("size")]
	width, height := twipsOf(size[0]), twipsOf(size[1])
	orient := ""
	if page.Str("orientation") == "landscape" {
		width, height = height, width
		orient = ` w:orient="landscape"`
	}
	top := twipsOf(margins.Num("top"))
	right := twipsOf(margins.Num("right"))
	bottom := twipsOf(margins.Num("bottom"))
	left := twipsOf(margins.Num("left"))
	document := fmt.Sprintf(docxDocument, width, height, orient, top, right, bottom, left)

	parts := []struct{ name, content string }{
		{"[Content_Types].xml", docxContentTypes},
		{"_rels/.rels", docxRels},
		{"word/document.xml", document},
		{"word/_rels/document.xml.rels", docxDocumentRels},
		{"word/report.html", html},
	}

	result := &bytes.Buffer{}
	archive := zip.NewWriter(result)
	for _, part := range parts {
		file, err := archive.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := file.Write([]byte(part.content)); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}

	return result.Bytes(), nil
}

/**
* twipsOf: Una medida en mm como twips
* @param mm float64
* @return int
**/
func twipsOf(mm float64) int {
	return int(math.Round(mm * twipsPerMm))
}
