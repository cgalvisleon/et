package ia

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// A long PDF is converted by a model in blocks of pages (a model's answer has a maximum of output tokens): SplitPdf
// cuts it with pdfcpu and ShiftPageMarks puts the page numbers of each block in the numbering of the whole document

// PdfBlock: a block of pages of a PDF, From to Thru (from 1), as a PDF of its own
type PdfBlock struct {
	From int
	Thru int
	Data []byte
}

// pdfcpuOnce: pdfcpu without its configuration folder (it would create one in the user's folder)
var pdfcpuOnce sync.Once

/**
* SplitPdf: The PDF in blocks of size pages (the last one with the rest); a PDF of size pages or fewer is one block with
* the same data
* @param data []byte, size int
* @return []PdfBlock, error
**/
func SplitPdf(data []byte, size int) ([]PdfBlock, error) {
	if size <= 0 {
		return nil, fmt.Errorf(MSG_PDF_BLOCK_SIZE, size)
	}

	total, err := PdfPageCount(data)
	if err != nil {
		return nil, err
	}

	if total <= size {
		return []PdfBlock{{From: 1, Thru: total, Data: data}}, nil
	}

	pdfcpuOnce.Do(api.DisableConfigDir)
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	spans, err := api.SplitRaw(bytes.NewReader(data), size, conf)
	if err != nil {
		return nil, fmt.Errorf(MSG_PDF_SPLIT_FAILED, err.Error())
	}

	result := make([]PdfBlock, 0, len(spans))
	for _, span := range spans {
		block, err := io.ReadAll(span.Reader)
		if err != nil {
			return nil, fmt.Errorf(MSG_PDF_SPLIT_FAILED, err.Error())
		}
		result = append(result, PdfBlock{From: span.From, Thru: span.Thru, Data: block})
	}

	return result, nil
}

// pageMarkInline: a page mark anywhere in a line (pageMarkPattern is the whole line)
var pageMarkInline = regexp.MustCompile(`<!--\s*(?i:página|pagina|page)\s+(\d+)\s*-->`)

/**
* ShiftPageMarks: The Markdown of a block of pages that starts at page from, with its page marks in the numbering of the
* whole document: a block numbered from 1 moves by from - 1 (a mark already in the document's range stays). Without
* marks, the block starts with the mark of its first page
* @param markdown string, from, thru int
* @return string
**/
func ShiftPageMarks(markdown string, from, thru int) string {
	marks := pageMarkInline.FindAllStringSubmatch(markdown, -1)
	if len(marks) == 0 {
		return PageMark(from) + "\n\n" + strings.TrimSpace(markdown)
	}

	// A model told the first page of the block may already number from it: then nothing moves
	first, _ := strconv.Atoi(marks[0][1])
	offset := from - 1
	if first >= from && first <= thru {
		offset = 0
	}

	return pageMarkInline.ReplaceAllStringFunc(markdown, func(mark string) string {
		n, _ := strconv.Atoi(pageMarkInline.FindStringSubmatch(mark)[1])
		return PageMark(n + offset)
	})
}
