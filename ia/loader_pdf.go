package ia

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// A PDF has no structure: only glyphs placed on each page with their font size. The conversion rebuilds the lines (the
// glyphs that share a baseline, in the order of the page), joins the close lines of the same size into paragraphs,
// takes as headings the short lines clearly larger than the body text and writes PageMark before each page. Columns,
// tables and scanned pages (images) are not detected: those need «Convertir con el modelo»

// pdfLine: a line of a page: its text, its font size (the largest of its glyphs) and its baseline (Y grows upwards)
type pdfLine struct {
	text string
	size float64
	y    float64
}

// pdfPage: the lines of a page, in the order they are drawn
type pdfPage struct {
	lines []pdfLine
}

// Thresholds of the conversion: a heading is at least headingRatio times the body size and at most headingMaxChars
// long; a line joins the paragraph above when it is at most paragraphGap times its size below it; a PDF whose pages
// have on average fewer than scannedWords words is scanned
const (
	headingRatio    = 1.2
	headingMaxChars = 120
	paragraphGap    = 1.7
	scannedWords    = 10
)

/**
* pageContent: The glyphs of a page; a page the library cannot read gives none (it panics on some malformed streams)
* @param page pdf.Page
* @return []pdf.Text, error
**/
func pageContent(page pdf.Page) (texts []pdf.Text, err error) {
	defer func() {
		if r := recover(); r != nil {
			texts = nil
			err = fmt.Errorf("%v", r)
		}
	}()

	return page.Content().Text, nil
}

/**
* pageLines: The lines of a page from its glyphs: a glyph starts a new line when its baseline moves more than half its
* size; inside a line, a space goes where the page leaves a gap the glyphs do not fill
* @param texts []pdf.Text
* @return []pdfLine
**/
func pageLines(texts []pdf.Text) []pdfLine {
	lines := []pdfLine{}
	var sb strings.Builder
	current := pdfLine{}
	started := false
	lastEnd := 0.0

	flush := func() {
		text := strings.Join(strings.Fields(sb.String()), " ")
		if text != "" {
			current.text = text
			lines = append(lines, current)
		}
		sb.Reset()
		current = pdfLine{}
		started = false
	}

	for _, t := range texts {
		size := t.FontSize
		if started && math.Abs(t.Y-current.y) > max(current.size, size, 1)*0.5 {
			flush()
		}

		if strings.TrimSpace(t.S) == "" {
			sb.WriteString(" ")
			continue
		}

		if !started {
			current = pdfLine{y: t.Y, size: size}
			started = true
		} else {
			gap := t.X - lastEnd
			if gap > size*0.15 || t.X < lastEnd-size {
				sb.WriteString(" ")
			}
			current.size = max(current.size, size)
		}

		sb.WriteString(t.S)
		lastEnd = t.X + t.W
	}
	flush()

	return lines
}

/**
* plainLines: The lines of a page from its plain text, without sizes (when the glyphs cannot be read)
* @param page pdf.Page
* @return []pdfLine
**/
func plainLines(page pdf.Page) []pdfLine {
	text, err := page.GetPlainText(nil)
	if err != nil {
		return nil
	}

	lines := []pdfLine{}
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, pdfLine{text: line})
		}
	}

	return lines
}

/**
* pdfPages: The lines of every page of a PDF
* @param data []byte
* @return []pdfPage, error
**/
func pdfPages(data []byte) ([]pdfPage, error) {
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	total := reader.NumPage()
	result := make([]pdfPage, 0, total)
	for n := 1; n <= total; n++ {
		page := reader.Page(n)
		if page.V.IsNull() {
			result = append(result, pdfPage{})
			continue
		}

		texts, err := pageContent(page)
		lines := pageLines(texts)
		if err != nil || len(lines) == 0 {
			lines = plainLines(page)
		}
		result = append(result, pdfPage{lines: lines})
	}

	return result, nil
}

/**
* PdfPageCount: How many pages a PDF has
* @param data []byte
* @return int, error
**/
func PdfPageCount(data []byte) (int, error) {
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return 0, err
	}

	total := reader.NumPage()
	if total <= 0 {
		return 0, errors.New(MSG_DOCUMENT_EMPTY)
	}

	return total, nil
}

/**
* sizeKey: A font size rounded to half a point, to group the sizes
* @param size float64
* @return float64
**/
func sizeKey(size float64) float64 {
	return math.Round(size*2) / 2
}

/**
* bodySize: The size of the body text: the one with the most characters
* @param pages []pdfPage
* @return float64
**/
func bodySize(pages []pdfPage) float64 {
	chars := map[float64]int{}
	for _, page := range pages {
		for _, line := range page.lines {
			chars[sizeKey(line.size)] += len([]rune(line.text))
		}
	}

	result, most := 0.0, 0
	for size, count := range chars {
		if count > most || (count == most && size < result) {
			result, most = size, count
		}
	}

	return result
}

/**
* isHeadingLine: Whether a line looks like a heading: clearly larger than the body, short and with letters
* @param line pdfLine, body float64
* @return bool
**/
func isHeadingLine(line pdfLine, body float64) bool {
	if body <= 0 || line.size < body*headingRatio {
		return false
	}

	if len([]rune(line.text)) > headingMaxChars {
		return false
	}

	return strings.IndexFunc(line.text, unicode.IsLetter) != -1
}

/**
* headingLevels: The level of each heading size: the largest is 1, the next 2 and the rest 3
* @param pages []pdfPage, body float64
* @return map[float64]int
**/
func headingLevels(pages []pdfPage, body float64) map[float64]int {
	sizes := []float64{}
	for _, page := range pages {
		for _, line := range page.lines {
			key := sizeKey(line.size)
			if isHeadingLine(line, body) && !slices.Contains(sizes, key) {
				sizes = append(sizes, key)
			}
		}
	}

	slices.SortFunc(sizes, func(a, b float64) int { return cmp.Compare(b, a) })
	result := map[float64]int{}
	for i, size := range sizes {
		result[size] = min(i+1, 3)
	}

	return result
}

// bullets: the characters a PDF list item starts with
const bullets = "•◦▪▫●○■□–-*·"

/**
* bulletText: The text of a list item without its bullet; ok false when the line is not one
* @param text string
* @return string, bool
**/
func bulletText(text string) (string, bool) {
	first, rest, found := strings.Cut(text, " ")
	if !found || len([]rune(first)) != 1 || !strings.Contains(bullets, first) {
		return "", false
	}

	return strings.TrimSpace(rest), true
}

/**
* joinLine: A paragraph with one more line: a word cut with a hyphen at the end of a line is joined again
* @param paragraph, line string
* @return string
**/
func joinLine(paragraph, line string) string {
	if paragraph == "" {
		return line
	}

	if before, found := strings.CutSuffix(paragraph, "-"); found && line != "" && unicode.IsLower([]rune(line)[0]) {
		return before + line
	}

	return paragraph + " " + line
}

/**
* pageMarkdown: The Markdown blocks of a page: headings by their size, list items and paragraphs of close lines
* @param page pdfPage, body float64, levels map[float64]int
* @return []string
**/
func pageMarkdown(page pdfPage, body float64, levels map[float64]int) []string {
	blocks := []string{}
	paragraph := ""
	var previous *pdfLine
	flush := func() {
		if paragraph != "" {
			blocks = append(blocks, paragraph)
		}
		paragraph = ""
		previous = nil
	}

	for i := range page.lines {
		line := page.lines[i]
		if isHeadingLine(line, body) {
			flush()
			level := cmp.Or(levels[sizeKey(line.size)], 3)
			blocks = append(blocks, strings.Repeat("#", level)+" "+line.text)
			continue
		}

		if text, ok := bulletText(line.text); ok {
			flush()
			blocks = append(blocks, "- "+text)
			continue
		}

		if previous != nil {
			gap := previous.y - line.y
			size := max(line.size, previous.size, 1)
			sameSize := math.Abs(line.size-previous.size) <= 1
			if gap <= 0 || gap > size*paragraphGap || !sameSize {
				flush()
			}
		}

		paragraph = joinLine(paragraph, line.text)
		previous = &page.lines[i]
	}
	flush()

	// Consecutive list items go together in one block
	result := []string{}
	for _, block := range blocks {
		last := len(result) - 1
		if last >= 0 && strings.HasPrefix(block, "- ") && strings.HasPrefix(lastLine(result[last]), "- ") {
			result[last] += "\n" + block
			continue
		}
		result = append(result, block)
	}

	return result
}

/**
* pdfMarkdown: The Markdown of the pages of a PDF, each after its PageMark
* @param pages []pdfPage
* @return string
**/
func pdfMarkdown(pages []pdfPage) string {
	body := bodySize(pages)
	levels := headingLevels(pages, body)
	parts := []string{}
	for i, page := range pages {
		parts = append(parts, PageMark(i+1))
		parts = append(parts, pageMarkdown(page, body, levels)...)
	}

	return strings.Join(parts, "\n\n")
}

/**
* scanned: Whether the pages have almost no text (on average fewer than scannedWords words): a scanned PDF
* @param pages []pdfPage
* @return bool
**/
func scanned(pages []pdfPage) bool {
	if len(pages) == 0 {
		return false
	}

	words := 0
	for _, page := range pages {
		for _, line := range page.lines {
			words += len(strings.Fields(line.text))
		}
	}

	return words < len(pages)*scannedWords
}
