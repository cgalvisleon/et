package ia

import (
	"errors"
	"fmt"
	"strings"
)

const (
	SourcePDF  = "pdf"
	SourceDOCX = "docx"
	SourceXLSX = "xlsx"
	SourceCSV  = "csv"
	SourceTXT  = "txt"
	SourceMD   = "md"
	SourceSQL  = "sql"
)

// Converted: what a file becomes before it is indexed: its source (by the extension), its Markdown and, depending on
// the format, the pages of a PDF (Scanned when they have almost no text: images, they need a model with vision) and
// the tables of a workbook or a CSV (also rendered in the Markdown)
type Converted struct {
	Source   string
	Markdown string
	Pages    int
	Scanned  bool
	Tables   []Table
}

/**
* sourceFromFilename: Infers the Source constant from a filename's extension. A .doc (Word 97-2003) is refused with
* MSG_DOC_UNSUPPORTED: it has to be saved as DOCX or PDF first.
* @param filename string
* @return string, error
**/
func sourceFromFilename(filename string) (string, error) {
	ext := strings.ToLower(filename)
	if idx := strings.LastIndex(ext, "."); idx != -1 {
		ext = ext[idx+1:]
	}

	switch ext {
	case "pdf":
		return SourcePDF, nil
	case "docx":
		return SourceDOCX, nil
	case "xlsx":
		return SourceXLSX, nil
	case "csv":
		return SourceCSV, nil
	case "txt":
		return SourceTXT, nil
	case "md", "markdown":
		return SourceMD, nil
	case "doc":
		return "", errors.New(MSG_DOC_UNSUPPORTED)
	default:
		return "", fmt.Errorf(MSG_UNSUPPORTED_SOURCE, ext)
	}
}

/**
* tablesMarkdown: The Markdown of some tables, each under a heading (## name) when there are several or withNames
* @param tables []Table, withNames bool
* @return string
**/
func tablesMarkdown(tables []Table, withNames bool) string {
	parts := []string{}
	for _, table := range tables {
		if withNames || len(tables) > 1 {
			parts = append(parts, "## "+table.Name)
		}
		parts = append(parts, table.Markdown())
	}

	return strings.Join(parts, "\n\n")
}

/**
* convert: Converts data to Markdown according to source: csv and xlsx as tables (a workbook with a heading per
* sheet), docx with its headings, lists and tables, pdf page by page; txt and md as they are.
* @param name, source string, data []byte
* @return Converted, error
**/
func convert(name, source string, data []byte) (Converted, error) {
	result := Converted{Source: source}
	switch source {
	case SourceTXT, SourceMD:
		result.Markdown = string(data)
	case SourceCSV:
		tables, err := csvTable(name, data)
		if err != nil {
			return Converted{}, err
		}
		result.Tables = tables
		result.Markdown = tablesMarkdown(tables, false)
	case SourceXLSX:
		tables, err := xlsxTables(data)
		if err != nil {
			return Converted{}, err
		}
		result.Tables = tables
		result.Markdown = tablesMarkdown(tables, true)
	case SourceDOCX:
		markdown, err := docxMarkdown(data)
		if err != nil {
			return Converted{}, err
		}
		result.Markdown = markdown
	case SourcePDF:
		pages, err := pdfPages(data)
		if err != nil {
			return Converted{}, err
		}
		result.Pages = len(pages)
		result.Markdown = pdfMarkdown(pages)
		result.Scanned = scanned(pages)
	default:
		return Converted{}, fmt.Errorf(MSG_UNSUPPORTED_SOURCE, source)
	}

	return result, nil
}

/**
* ConvertFile: Converts a file to Markdown, detecting its source by the extension of name (pdf, docx, xlsx, csv, txt,
* md; doc is refused with MSG_DOC_UNSUPPORTED). It is what IngestFile indexes.
* @param name string, data []byte
* @return Converted, error
**/
func ConvertFile(name string, data []byte) (Converted, error) {
	source, err := sourceFromFilename(name)
	if err != nil {
		return Converted{}, err
	}

	return convert(name, source, data)
}

/**
* HasText: Whether some Markdown has text to index (page marks alone do not count)
* @param markdown string
* @return bool
**/
func HasText(markdown string) bool {
	for line := range strings.SplitSeq(markdown, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && pageOf(line) == 0 {
			return true
		}
	}

	return false
}
