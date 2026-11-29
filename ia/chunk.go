package ia

import (
	"regexp"
	"strings"
)

// The chunker splits Markdown by sections: a heading always starts a new chunk and the chunks of a section carry, as
// their first line, the path of headings that leads to it («Doc › Cap. 2 › 2.3»). Inside a section the blocks
// (paragraphs, lists, code, tables) are packed up to size words; a block larger than size is cut by lines (a table by
// rows, repeating its header in every chunk) and a line larger than size by words. Between two chunks of the same
// section the next one repeats the last overlap words of text of the previous one (never a piece of a table). Each
// chunk keeps the page it starts on (the last PageMark before it; 0 without marks). size and overlap count words of
// the content, not of the heading path

// chunkerVersion: enters the hash of a document, so a change of the chunker indexes everything again
const chunkerVersion = "md1"

// defaultChunkSize: the size of a chunk when none is given
const defaultChunkSize = 500

// pathSeparator: between the headings of the path in front of a chunk
const pathSeparator = " › "

// Chunk: a fragment of a document: its content (the heading path first) and the page it starts on (0 = no pages)
type Chunk struct {
	Content string
	Page    int
}

// The kinds of block of the Markdown
const (
	blockText = iota
	blockTable
	blockHeading
)

// mdBlock: a block of the Markdown: its kind, its lines, the level and text of a heading and the page it is on
type mdBlock struct {
	kind  int
	level int
	lines []string
	page  int
}

var (
	headingLine   = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	separatorLine = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?$`)
)

/**
* isFence: Whether a line opens or closes a code block
* @param line string
* @return bool
**/
func isFence(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

/**
* parseBlocks: The blocks of some Markdown: headings, tables (consecutive lines that start with |), code blocks and
* the rest split by blank lines. Page marks are not blocks: they set the page of the blocks after them
* @param text string
* @return []mdBlock
**/
func parseBlocks(text string) []mdBlock {
	result := []mdBlock{}
	page := 0
	var current *mdBlock
	inFence := false
	flush := func() {
		if current != nil && len(current.lines) > 0 {
			result = append(result, *current)
		}
		current = nil
	}

	text = strings.ReplaceAll(text, "\r\n", "\n")
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if inFence {
			current.lines = append(current.lines, line)
			if isFence(line) {
				inFence = false
				flush()
			}
			continue
		}

		if n := pageOf(trimmed); n > 0 {
			flush()
			page = n
			continue
		}

		switch {
		case isFence(line):
			flush()
			current = &mdBlock{kind: blockText, lines: []string{line}, page: page}
			inFence = true
		case trimmed == "":
			flush()
		case headingLine.MatchString(trimmed):
			flush()
			match := headingLine.FindStringSubmatch(trimmed)
			result = append(result, mdBlock{kind: blockHeading, level: len(match[1]), lines: []string{match[2]}, page: page})
		case strings.HasPrefix(trimmed, "|"):
			if current == nil || current.kind != blockTable {
				flush()
				current = &mdBlock{kind: blockTable, page: page}
			}
			current.lines = append(current.lines, trimmed)
		default:
			if current == nil || current.kind != blockText {
				flush()
				current = &mdBlock{kind: blockText, page: page}
			}
			current.lines = append(current.lines, line)
		}
	}
	flush()

	return result
}

// unit: what the packer places in a chunk: some lines with their words, the page and whether they are (part of) a
// table, which is never repeated as overlap
type unit struct {
	text  string
	words int
	page  int
	table bool
}

/**
* wordCount: How many words a text has
* @param text string
* @return int
**/
func wordCount(text string) int {
	return len(strings.Fields(text))
}

/**
* wordWindows: A line larger than size cut into windows of size words that advance size - overlap words
* @param line string, size, overlap int
* @return []string
**/
func wordWindows(line string, size, overlap int) []string {
	words := strings.Fields(line)
	step := size - overlap
	result := []string{}
	for start := 0; start < len(words); start += step {
		end := min(start+size, len(words))
		result = append(result, strings.Join(words[start:end], " "))
		if end == len(words) {
			break
		}
	}

	return result
}

/**
* textUnits: The units of a text block: the whole block if it fits in size, else its lines (a line larger than size,
* by words)
* @param block mdBlock, size, overlap int
* @return []unit
**/
func textUnits(block mdBlock, size, overlap int) []unit {
	text := strings.Join(block.lines, "\n")
	words := wordCount(text)
	if words <= size {
		return []unit{{text: text, words: words, page: block.page}}
	}

	result := []unit{}
	for _, line := range block.lines {
		count := wordCount(line)
		if count == 0 {
			continue
		}
		if count <= size {
			result = append(result, unit{text: line, words: count, page: block.page})
			continue
		}
		for _, window := range wordWindows(line, size, overlap) {
			result = append(result, unit{text: window, words: wordCount(window), page: block.page})
		}
	}

	return result
}

/**
* tableUnits: The units of a table: the whole table if it fits in size, else groups of rows that fit, each with the
* header (and its separator line) in front
* @param block mdBlock, size int
* @return []unit
**/
func tableUnits(block mdBlock, size int) []unit {
	text := strings.Join(block.lines, "\n")
	words := wordCount(text)
	if words <= size {
		return []unit{{text: text, words: words, page: block.page, table: true}}
	}

	header := block.lines[:1]
	if len(block.lines) > 1 && separatorLine.MatchString(block.lines[1]) {
		header = block.lines[:2]
	}
	headerWords := wordCount(strings.Join(header, "\n"))

	result := []unit{}
	rows := []string{}
	rowWords := 0
	flush := func() {
		if len(rows) == 0 {
			return
		}
		lines := append(append([]string{}, header...), rows...)
		result = append(result, unit{text: strings.Join(lines, "\n"), words: headerWords + rowWords, page: block.page, table: true})
		rows = []string{}
		rowWords = 0
	}

	for _, row := range block.lines[len(header):] {
		count := wordCount(row)
		if len(rows) > 0 && headerWords+rowWords+count > size {
			flush()
		}
		rows = append(rows, row)
		rowWords += count
	}
	flush()

	return result
}

/**
* tailWords: The last n words of the text units at the end of a chunk (stopping at a table), as one line
* @param units []unit, n int
* @return string
**/
func tailWords(units []unit, n int) string {
	if n <= 0 {
		return ""
	}

	words := []string{}
	for i := len(units) - 1; i >= 0 && len(words) < n; i-- {
		if units[i].table {
			break
		}
		words = append(strings.Fields(units[i].text), words...)
	}

	if len(words) > n {
		words = words[len(words)-n:]
	}

	return strings.Join(words, " ")
}

// packer: builds the chunks of a document section by section
type packer struct {
	size    int
	overlap int
	title   string
	path    []string
	levels  []int
	units   []unit
	words   int
	carried bool
	result  []Chunk
}

/**
* prefix: The heading path in front of the chunks of the current section: the title of the document and its headings
* @return string
**/
func (p *packer) prefix() string {
	parts := []string{}
	if p.title != "" {
		parts = append(parts, p.title)
	}
	for _, heading := range p.path {
		if heading != "" && (len(parts) == 0 || parts[len(parts)-1] != heading) {
			parts = append(parts, heading)
		}
	}

	return strings.Join(parts, pathSeparator)
}

/**
* emit: Closes the current chunk (a chunk with only the overlap of the previous one is not emitted)
**/
func (p *packer) emit() {
	if len(p.units) == 0 || (p.carried && len(p.units) == 1) {
		p.units, p.words, p.carried = nil, 0, false
		return
	}

	parts := []string{}
	if prefix := p.prefix(); prefix != "" {
		parts = append(parts, prefix)
	}
	for _, u := range p.units {
		parts = append(parts, u.text)
	}

	page := p.units[0].page
	if p.carried {
		page = p.units[1].page
	}
	p.result = append(p.result, Chunk{Content: strings.Join(parts, "\n\n"), Page: page})
	p.units, p.words, p.carried = nil, 0, false
}

/**
* add: Places a unit in the current chunk; when it does not fit, closes the chunk and starts the next one with the
* overlap of text of the closed one (if the unit leaves room for it)
* @param u unit
**/
func (p *packer) add(u unit) {
	if len(p.units) > 0 && p.words+u.words > p.size {
		previous := p.units
		p.emit()
		if tail := tailWords(previous, p.overlap); tail != "" && !u.table {
			if count := wordCount(tail); count+u.words <= p.size {
				p.units = []unit{{text: tail, words: count, page: u.page}}
				p.words = count
				p.carried = true
			}
		}
	}

	p.units = append(p.units, u)
	p.words += u.words
}

/**
* heading: A heading closes the current chunk and replaces, in the path, the headings of its level and below
* @param level int, text string
**/
func (p *packer) heading(level int, text string) {
	p.emit()
	for len(p.levels) > 0 && p.levels[len(p.levels)-1] >= level {
		p.levels = p.levels[:len(p.levels)-1]
		p.path = p.path[:len(p.path)-1]
	}
	p.levels = append(p.levels, level)
	p.path = append(p.path, text)
}

/**
* chunkMarkdown: Splits Markdown into chunks by sections (see the comment at the top of the file). title (the name of
* the document) heads the path of every chunk. size <= 0 is defaultChunkSize; an overlap out of [0, size) is none.
* Empty text yields no chunks
* @param title, text string, size, overlap int
* @return []Chunk
**/
func chunkMarkdown(title, text string, size, overlap int) []Chunk {
	if size <= 0 {
		size = defaultChunkSize
	}
	if overlap < 0 || overlap >= size {
		overlap = 0
	}

	p := &packer{size: size, overlap: overlap, title: strings.TrimSpace(title)}
	for _, block := range parseBlocks(text) {
		switch block.kind {
		case blockHeading:
			p.heading(block.level, block.lines[0])
		case blockTable:
			for _, u := range tableUnits(block, size) {
				p.add(u)
			}
		default:
			for _, u := range textUnits(block, size, overlap) {
				p.add(u)
			}
		}
	}
	p.emit()

	if p.result == nil {
		return []Chunk{}
	}

	return p.result
}

/**
* chunkContents: The contents of some chunks
* @param chunks []Chunk
* @return []string
**/
func chunkContents(chunks []Chunk) []string {
	result := make([]string, len(chunks))
	for i, chunk := range chunks {
		result[i] = chunk.Content
	}

	return result
}
