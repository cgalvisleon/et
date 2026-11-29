package ia

import (
	"fmt"
	"strings"
	"testing"
)

func TestChunkMarkdownSections(t *testing.T) {
	text := "Intro del documento.\n\n# Cap. 1\n\nTexto uno.\n\n## 1.1\n\nTexto uno uno.\nSegunda línea.\n\n# Cap. 2\n\n## 2.3\n\n- a\n- b\n\n### Vacío\n"
	chunks := chunkMarkdown("Doc", text, 50, 5)

	want := []string{
		"Doc\n\nIntro del documento.",
		"Doc › Cap. 1\n\nTexto uno.",
		"Doc › Cap. 1 › 1.1\n\nTexto uno uno.\nSegunda línea.",
		"Doc › Cap. 2 › 2.3\n\n- a\n- b",
	}
	if len(chunks) != len(want) {
		t.Fatalf("chunks: %#v", chunks)
	}
	for i, chunk := range chunks {
		if chunk.Content != want[i] || chunk.Page != 0 {
			t.Fatalf("chunk %d = %q (page %d), want %q", i, chunk.Content, chunk.Page, want[i])
		}
	}
}

func TestChunkMarkdownPages(t *testing.T) {
	text := "<!-- página 1 -->\n\n# Título\n\nPrimera página.\n\n<!-- página 2 -->\n\nSegunda página.\n\n<!-- page 3 -->\n\n## Otro\n\nTercera."
	chunks := chunkMarkdown("", text, 3, 0)

	want := []Chunk{
		{Content: "Título\n\nPrimera página.", Page: 1},
		{Content: "Título\n\nSegunda página.", Page: 2},
		{Content: "Título › Otro\n\nTercera.", Page: 3},
	}
	if fmt.Sprint(chunks) != fmt.Sprint(want) {
		t.Fatalf("chunks:\n%#v\nwant:\n%#v", chunks, want)
	}
}

func TestChunkMarkdownTable(t *testing.T) {
	lines := []string{"| id | nombre |", "| --- | --- |"}
	for i := 1; i <= 7; i++ {
		lines = append(lines, fmt.Sprintf("| %d | fila %d |", i, i))
	}
	text := "# Datos\n\n" + strings.Join(lines, "\n")

	// The header and its separator have 10 words (each | counts), each row 6: 22 words fit the header and two rows
	chunks := chunkMarkdown("Libro", text, 22, 4)
	if len(chunks) != 4 {
		t.Fatalf("table chunks: %#v", chunks)
	}
	for i, chunk := range chunks {
		if !strings.HasPrefix(chunk.Content, "Libro › Datos\n\n| id | nombre |\n| --- | --- |\n| ") {
			t.Fatalf("chunk %d without the header: %q", i, chunk.Content)
		}
	}
	if !strings.HasSuffix(chunks[0].Content, "| 2 | fila 2 |") || !strings.HasSuffix(chunks[3].Content, "| 7 | fila 7 |") {
		t.Fatalf("rows: %#v", chunks)
	}

	// A table that fits is never cut
	small := chunkMarkdown("", "| a | b |\n|---|---|\n| 1 | 2 |", 100, 10)
	if len(small) != 1 || small[0].Content != "| a | b |\n|---|---|\n| 1 | 2 |" {
		t.Fatalf("small table: %#v", small)
	}
}

func TestChunkMarkdownOverlap(t *testing.T) {
	words := make([]string, 25)
	for i := range words {
		words[i] = fmt.Sprintf("w%d", i)
	}
	// Three paragraphs: 10, 10 and 5 words
	text := strings.Join(words[:10], " ") + "\n\n" + strings.Join(words[10:20], " ") + "\n\n" + strings.Join(words[20:], " ")
	chunks := chunkMarkdown("", text, 15, 3)
	if len(chunks) != 3 {
		t.Fatalf("chunks: %#v", chunks)
	}
	if chunks[0].Content != strings.Join(words[:10], " ") {
		t.Fatalf("first: %q", chunks[0].Content)
	}
	want := "w7 w8 w9\n\n" + strings.Join(words[10:20], " ")
	if chunks[1].Content != want {
		t.Fatalf("second with overlap: %q, want %q", chunks[1].Content, want)
	}
	if chunks[2].Content != "w17 w18 w19\n\n"+strings.Join(words[20:], " ") {
		t.Fatalf("third with overlap: %q", chunks[2].Content)
	}
}

func TestChunkMarkdownLongLine(t *testing.T) {
	words := make([]string, 12)
	for i := range words {
		words[i] = fmt.Sprintf("p%d", i)
	}
	chunks := chunkMarkdown("", strings.Join(words, " "), 5, 1)
	got := []string{}
	for _, chunk := range chunks {
		got = append(got, chunk.Content)
	}

	// Windows of 5 advancing 4; each later chunk also repeats one word of the previous one when it fits
	for _, chunk := range got {
		if wordCount(chunk) > 5 {
			t.Fatalf("a chunk larger than size: %q", got)
		}
	}
	if got[0] != "p0 p1 p2 p3 p4" || !strings.HasSuffix(got[len(got)-1], "p11") {
		t.Fatalf("windows: %q", got)
	}
}

func TestChunkMarkdownCode(t *testing.T) {
	text := "# Uso\n\n```sql\nSELECT 1;\n\n-- # no es un título\n```\n\nFin."
	chunks := chunkMarkdown("", text, 100, 0)
	if len(chunks) != 1 || chunks[0].Content != "Uso\n\n```sql\nSELECT 1;\n\n-- # no es un título\n```\n\nFin." {
		t.Fatalf("code: %#v", chunks)
	}
}

func TestChunkMarkdownEmpty(t *testing.T) {
	if chunks := chunkMarkdown("Doc", "<!-- página 1 -->\n\n# Solo título\n", 10, 0); len(chunks) != 0 {
		t.Fatalf("no content, no chunks: %#v", chunks)
	}
}
