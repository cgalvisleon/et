package ia

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// A DOCX is a zip: word/document.xml holds the body (paragraphs <w:p> and tables <w:tbl>), word/styles.xml the styles
// (which ones are headings) and word/numbering.xml the lists (bullet or numbered by level)

// xnode: an XML element read whole: its name, its attributes, its children and its text
type xnode struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Nodes   []xnode    `xml:",any"`
	Text    string     `xml:",chardata"`
}

/**
* attr: The value of an attribute by its local name (w:val → val)
* @param name string
* @return string
**/
func (n xnode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}

	return ""
}

/**
* child: The first child with that local name
* @param name string
* @return xnode, bool
**/
func (n xnode) child(name string) (xnode, bool) {
	for _, c := range n.Nodes {
		if c.XMLName.Local == name {
			return c, true
		}
	}

	return xnode{}, false
}

/**
* path: The descendant reached through the children with those local names
* @param names ...string
* @return xnode, bool
**/
func (n xnode) path(names ...string) (xnode, bool) {
	current := n
	for _, name := range names {
		next, ok := current.child(name)
		if !ok {
			return xnode{}, false
		}
		current = next
	}

	return current, true
}

// headingStyle: the ids and names of the built-in heading styles (Heading1, «heading 1»); Title is a level 1 heading
var headingStyle = regexp.MustCompile(`^(?i)heading\s*([1-6])$`)

// docx: what the conversion of a DOCX needs: the heading level of each style and the format of each list level
type docx struct {
	headings map[string]int    // styleId → level 1..6
	lists    map[string]string // numId:ilvl → numFmt (bullet, decimal…)
}

/**
* readZip: The content of a file of the zip; missing, nil
* @param zr *zip.Reader, name string
* @return []byte, error
**/
func readZip(zr *zip.Reader, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}

	return nil, nil
}

/**
* parseXml: An XML document read whole; empty data, an empty node
* @param data []byte
* @return xnode, error
**/
func parseXml(data []byte) (xnode, error) {
	var root xnode
	if len(data) == 0 {
		return root, nil
	}

	err := xml.Unmarshal(data, &root)
	return root, err
}

/**
* headingLevel: The heading level of a style: Title is 1, «heading n» is n and a style with an outline level (w:outlineLvl
* 0..5) is that level + 1; 0 when it is not a heading
* @param style xnode
* @return int
**/
func headingLevel(style xnode) int {
	name := ""
	if node, ok := style.child("name"); ok {
		name = node.attr("val")
	}

	if strings.EqualFold(name, "title") {
		return 1
	}

	if match := headingStyle.FindStringSubmatch(name); match != nil {
		level, _ := strconv.Atoi(match[1])
		return level
	}

	if node, ok := style.path("pPr", "outlineLvl"); ok {
		if level, err := strconv.Atoi(node.attr("val")); err == nil && level >= 0 && level < 6 {
			return level + 1
		}
	}

	return 0
}

/**
* loadDocx: The headings of word/styles.xml and the list formats of word/numbering.xml
* @param zr *zip.Reader
* @return docx, error
**/
func loadDocx(zr *zip.Reader) (docx, error) {
	result := docx{headings: map[string]int{}, lists: map[string]string{}}
	data, err := readZip(zr, "word/styles.xml")
	if err != nil {
		return result, err
	}

	styles, err := parseXml(data)
	if err != nil {
		return result, err
	}

	for _, style := range styles.Nodes {
		if style.XMLName.Local != "style" || style.attr("type") != "paragraph" {
			continue
		}
		if level := headingLevel(style); level > 0 {
			result.headings[style.attr("styleId")] = level
		}
	}

	data, err = readZip(zr, "word/numbering.xml")
	if err != nil {
		return result, err
	}

	numbering, err := parseXml(data)
	if err != nil {
		return result, err
	}

	// abstractNumId:ilvl → numFmt, then each numId takes the formats of its abstract numbering
	abstract := map[string]string{}
	for _, node := range numbering.Nodes {
		if node.XMLName.Local != "abstractNum" {
			continue
		}
		id := node.attr("abstractNumId")
		for _, lvl := range node.Nodes {
			if lvl.XMLName.Local != "lvl" {
				continue
			}
			if format, ok := lvl.child("numFmt"); ok {
				abstract[id+":"+lvl.attr("ilvl")] = format.attr("val")
			}
		}
	}

	for _, node := range numbering.Nodes {
		if node.XMLName.Local != "num" {
			continue
		}
		ref, ok := node.child("abstractNumId")
		if !ok {
			continue
		}
		prefix := ref.attr("val") + ":"
		for key, format := range abstract {
			if level, found := strings.CutPrefix(key, prefix); found {
				result.lists[node.attr("numId")+":"+level] = format
			}
		}
	}

	return result, nil
}

/**
* runsText: The text of the runs of a paragraph (also inside hyperlinks, insertions and content controls): w:t as it
* is, tabs and breaks as a space; drawings, text boxes and deleted text are left out
* @param node xnode, sb *strings.Builder
**/
func runsText(node xnode, sb *strings.Builder) {
	for _, c := range node.Nodes {
		switch c.XMLName.Local {
		case "t":
			sb.WriteString(c.Text)
		case "tab", "br", "cr":
			sb.WriteString(" ")
		case "r", "hyperlink", "ins", "smartTag", "sdt", "sdtContent", "fldSimple":
			runsText(c, sb)
		}
	}
}

/**
* paragraphText: The text of a paragraph, its spaces collapsed
* @param p xnode
* @return string
**/
func paragraphText(p xnode) string {
	var sb strings.Builder
	runsText(p, &sb)
	return strings.Join(strings.Fields(sb.String()), " ")
}

/**
* paragraph: A paragraph as Markdown: a heading (# by its style), a list item (- or 1. indented by its level) or text
* @param p xnode
* @return string
**/
func (d docx) paragraph(p xnode) string {
	text := paragraphText(p)
	if text == "" {
		return ""
	}

	if style, ok := p.path("pPr", "pStyle"); ok {
		id := style.attr("val")
		level := d.headings[id]
		if level == 0 {
			if match := headingStyle.FindStringSubmatch(id); match != nil {
				level, _ = strconv.Atoi(match[1])
			} else if strings.EqualFold(id, "title") {
				level = 1
			}
		}
		if level > 0 {
			return strings.Repeat("#", level) + " " + text
		}
	}

	if numPr, ok := p.path("pPr", "numPr"); ok {
		numId, level := "", "0"
		if node, ok := numPr.child("numId"); ok {
			numId = node.attr("val")
		}
		if node, ok := numPr.child("ilvl"); ok {
			level = node.attr("val")
		}
		// numId 0 removes the numbering of the paragraph
		if numId != "" && numId != "0" {
			depth, _ := strconv.Atoi(level)
			marker := "1."
			if format, ok := d.lists[numId+":"+level]; !ok || format == "bullet" || format == "none" {
				marker = "-"
			}
			return strings.Repeat("  ", depth) + marker + " " + text
		}
	}

	return text
}

/**
* docxCellText: The text of a table cell: its paragraphs (and those of nested tables) joined with a space
* @param cell xnode
* @return string
**/
func docxCellText(cell xnode) string {
	parts := []string{}
	var walk func(node xnode)
	walk = func(node xnode) {
		for _, c := range node.Nodes {
			switch c.XMLName.Local {
			case "p":
				if text := paragraphText(c); text != "" {
					parts = append(parts, text)
				}
			case "tbl", "tr", "tc", "sdt", "sdtContent":
				walk(c)
			}
		}
	}
	walk(cell)
	return strings.Join(parts, " ")
}

/**
* table: A table as Markdown: its first row is the header
* @param tbl xnode
* @return string
**/
func (d docx) table(tbl xnode) string {
	rows := [][]string{}
	for _, tr := range tbl.Nodes {
		if tr.XMLName.Local != "tr" {
			continue
		}
		row := []string{}
		for _, tc := range tr.Nodes {
			if tc.XMLName.Local == "tc" {
				row = append(row, docxCellText(tc))
			}
		}
		rows = append(rows, row)
	}

	table, ok := tableOf("", rows)
	if !ok {
		return ""
	}

	return table.Markdown()
}

/**
* blocks: The Markdown blocks of the body (or of a content control inside it), in order; consecutive list items stay
* together in one block
* @param node xnode, out *[]string
**/
func (d docx) blocks(node xnode, out *[]string) {
	for _, c := range node.Nodes {
		switch c.XMLName.Local {
		case "p":
			text := d.paragraph(c)
			if text == "" {
				continue
			}
			last := len(*out) - 1
			if last >= 0 && isListItem(text) && isListItem(lastLine((*out)[last])) {
				(*out)[last] += "\n" + text
				continue
			}
			*out = append(*out, text)
		case "tbl":
			if text := d.table(c); text != "" {
				*out = append(*out, text)
			}
		case "sdt", "sdtContent", "customXml":
			d.blocks(c, out)
		}
	}
}

// listItem: a Markdown list item (- text or 1. text, indented)
var listItem = regexp.MustCompile(`^\s*(-|\d+\.)\s`)

/**
* isListItem: Whether a line is a list item
* @param line string
* @return bool
**/
func isListItem(line string) bool {
	return listItem.MatchString(line)
}

/**
* lastLine: The last line of a block
* @param block string
* @return string
**/
func lastLine(block string) string {
	if idx := strings.LastIndex(block, "\n"); idx != -1 {
		return block[idx+1:]
	}

	return block
}

/**
* docxMarkdown: The Markdown of a .docx document: headings by their style (Title and Heading 1..6, also localized
* styles with an outline level), bullet and numbered lists by their level, and tables with their first row as header
* @param data []byte
* @return string, error
**/
func docxMarkdown(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}

	raw, err := readZip(zr, "word/document.xml")
	if err != nil {
		return "", err
	}
	if raw == nil {
		return "", fmt.Errorf(MSG_UNSUPPORTED_SOURCE, "docx without word/document.xml")
	}

	d, err := loadDocx(zr)
	if err != nil {
		return "", err
	}

	document, err := parseXml(raw)
	if err != nil {
		return "", err
	}

	body, _ := document.child("body")
	blocks := []string{}
	d.blocks(body, &blocks)
	return strings.Join(blocks, "\n\n"), nil
}
