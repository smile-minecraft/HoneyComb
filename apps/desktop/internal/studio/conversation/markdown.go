// Package conversation holds pure presentation components, Markdown parsing,
// attachment classification, and stream layout helpers for the Studio
// conversation surface, keeping them decoupled from *studio.Model.
package conversation

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// BlockKind classifies one parsed Markdown block.
type BlockKind string

const (
	BlockHeading   BlockKind = "heading"
	BlockParagraph BlockKind = "paragraph"
	BlockCode      BlockKind = "code"
	BlockListItem  BlockKind = "list"
	BlockQuote     BlockKind = "quote"
	BlockRule      BlockKind = "rule"
	BlockTable     BlockKind = "table"
)

// Block is one renderable Markdown block produced by ParseBlocks.
type Block struct {
	Kind       BlockKind
	Level      int
	Marker     string
	Lang       string
	Text       string
	Rows       [][]string
	Headers    []string
	Separators []string
}

// SpanKind classifies one inline Markdown span.
type SpanKind uint8

const (
	SpanPlain SpanKind = iota
	SpanBold
	SpanItalic
	SpanCode
	SpanLink
	// SpanImage is a picture: Text holds its alt text and URL holds its
	// address (or "" for reference-style images).
	SpanImage
)

// Span is one inline Markdown fragment.
type Span struct {
	Kind SpanKind
	Text string
	URL  string
}

// CodeKey names one fenced code block for copy confirmation state.
func CodeKey(b Block) string { return b.Lang + "\n" + b.Text }

// ParseBlocks splits a Markdown document into renderable blocks. Fence
// boundaries come straight from protocol.SplitMarkdownFences so the renderer
// and validator always agree on code blocks.
func ParseBlocks(source string) []Block {
	var blocks []Block
	for _, segment := range protocol.SplitMarkdownFences(source) {
		if segment.Literal {
			blocks = append(blocks, Block{Kind: BlockCode, Lang: segment.Info, Text: segment.Text})
			continue
		}
		blocks = append(blocks, ParseProseBlocks(segment.Text)...)
	}
	return blocks
}

// ParseProseBlocks parses the prose between fenced code blocks.
func ParseProseBlocks(source string) []Block {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var blocks []Block
	var para []string

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		blocks = append(blocks, Block{Kind: BlockParagraph, Text: strings.Join(para, " ")})
		para = nil
	}

	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if trimmed == "" {
			flushPara()
			i++
			continue
		}

		if isRuleLine(trimmed) {
			flushPara()
			blocks = append(blocks, Block{Kind: BlockRule})
			i++
			continue
		}

		if level, heading := parseHeadingLine(trimmed); level > 0 {
			flushPara()
			blocks = append(blocks, Block{Kind: BlockHeading, Level: level, Text: heading})
			i++
			continue
		}

		if strings.HasPrefix(trimmed, ">") {
			flushPara()
			var quoteLines []string
			for i < len(lines) {
				qt := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(qt, ">") {
					break
				}
				quoteLines = append(quoteLines, strings.TrimSpace(strings.TrimPrefix(qt, ">")))
				i++
			}
			blocks = append(blocks, Block{Kind: BlockQuote, Text: strings.Join(quoteLines, " ")})
			continue
		}

		if isTableRow(trimmed) && i+1 < len(lines) && isTableSeparator(strings.TrimSpace(lines[i+1])) {
			headers := SplitTableRow(trimmed)
			separators := SplitTableRow(strings.TrimSpace(lines[i+1]))
			if len(headers) != len(separators) {
				para = append(para, trimmed)
				i++
				continue
			}
			flushPara()
			i += 2
			var rows [][]string
			for i < len(lines) && isTableRow(strings.TrimSpace(lines[i])) {
				rows = append(rows, SplitTableRow(strings.TrimSpace(lines[i])))
				i++
			}
			blocks = append(blocks, Block{Kind: BlockTable, Headers: headers, Rows: rows, Separators: separators})
			continue
		}

		if marker, itemText, indent, ok := parseListItem(line); ok {
			flushPara()
			blocks = append(blocks, Block{Kind: BlockListItem, Level: indent, Marker: marker, Text: itemText})
			i++
			continue
		}

		para = append(para, trimmed)
		i++
	}
	flushPara()
	return blocks
}

func isRuleLine(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == ' ' {
			continue
		}
		if trimmed[i] != ch {
			return false
		}
		count++
	}
	return count >= 3
}

func parseHeadingLine(trimmed string) (int, string) {
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' && level < 6 {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, ""
	}
	return level, strings.TrimSpace(trimmed[level+1:])
}

func parseListItem(line string) (marker, text string, indent int, ok bool) {
	spaces := 0
	for spaces < len(line) && line[spaces] == ' ' {
		spaces++
	}
	rest := line[spaces:]
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
		return "-", strings.TrimSpace(rest[2:]), spaces / 2, true
	}
	dot := strings.Index(rest, ". ")
	if dot > 0 && dot <= 3 {
		allDigits := true
		for i := 0; i < dot; i++ {
			if rest[i] < '0' || rest[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return rest[:dot+1], strings.TrimSpace(rest[dot+2:]), spaces / 2, true
		}
	}
	return "", "", 0, false
}

func isTableRow(trimmed string) bool {
	return strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") && strings.Count(trimmed, "|") >= 2
}

func isTableSeparator(trimmed string) bool {
	if !isTableRow(trimmed) {
		return false
	}
	cells := SplitTableRow(trimmed)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.Trim(strings.TrimSpace(cell), ":-")
		if c != "" || !strings.Contains(cell, "-") {
			return false
		}
	}
	return true
}

// SplitTableRow splits a pipe-delimited Markdown table row into trimmed cells,
// respecting escaped pipes and inline code spans.
func SplitTableRow(trimmed string) []string {
	inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|")
	var cells []string
	var cell strings.Builder
	flush := func() { cells = append(cells, strings.TrimSpace(cell.String())); cell.Reset() }
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\\':
			if i+1 < len(inner) && (inner[i+1] == '|' || inner[i+1] == '\\') {
				i++
				if inner[i] == '\\' {
					cell.WriteByte('\\')
				}
			}
		case '`':
			if n := strings.IndexByte(inner[i+1:], '`'); n >= 0 {
				end := i + n + 2
				cell.WriteString(strings.ReplaceAll(inner[i:end], "\\|", "|"))
				i = end - 1
				continue
			}
		case '|':
			flush()
			continue
		}
		cell.WriteByte(inner[i])
	}
	flush()
	return cells
}

// TableMeasure counts wide CJK glyphs as two Latin characters for column sizing.
func TableMeasure(text string) int {
	n := 0
	for _, r := range text {
		n++
		if r >= 0x2e80 {
			n++
		}
	}
	return n
}

// TableColumnWidths computes per-column DIP widths and total width for a
// Markdown table.
func TableColumnWidths(headers []string, rows [][]string) ([]float32, float32) {
	widths := make([]float32, len(headers))
	var total float32
	for i, h := range headers {
		n := TableMeasure(h)
		for _, row := range rows {
			if i < len(row) {
				n = max(n, TableMeasure(row[i]))
			}
		}
		widths[i] = float32(min(250, max(78, 22+n*7)))
		total += widths[i]
	}
	return widths, total
}

// HasWords reports whether spans hold more than blank space.
func HasWords(spans []Span) bool {
	for _, sp := range spans {
		if sp.Kind == SpanImage || strings.TrimSpace(sp.Text) != "" {
			return true
		}
	}
	return false
}

// ImageCaption returns a short caption for an image span from its alt text or
// file basename.
func ImageCaption(sp Span) string {
	if text := strings.TrimSpace(sp.Text); text != "" {
		return text
	}
	address, _, _ := strings.Cut(sp.URL, "?")
	if name := path.Base(address); name != "." && name != "/" && !strings.HasPrefix(address, "data:") {
		return name
	}
	return "no description"
}

// ImageStandIn is the fallback text shown when an image cannot be rendered.
func ImageStandIn(sp Span) string { return "Image: " + ImageCaption(sp) }

// NameImages replaces Markdown image syntax with plain-text stand-in labels.
func NameImages(text string) string {
	if !strings.Contains(text, "![") {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		if sp, end, ok := ParseImage(text, i); ok {
			out.WriteString(ImageStandIn(sp))
			i = end
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

// ParseImage reads a Markdown image starting at text[i], including linked
// images ([![alt](img)](href)), and returns the parsed span and ending index.
func ParseImage(text string, i int) (Span, int, bool) {
	rest := text[i:]
	if strings.HasPrefix(rest, "[![") {
		sp, end, ok := ParseImage(text, i+1)
		if !ok || !strings.HasPrefix(text[end:], "](") {
			return Span{}, 0, false
		}
		link := strings.IndexByte(text[end:], ')')
		if link < 0 {
			return Span{}, 0, false
		}
		return sp, end + link + 1, true
	}
	if !strings.HasPrefix(rest, "![") {
		return Span{}, 0, false
	}
	alt := strings.IndexByte(rest, ']')
	if alt < 0 || alt+1 >= len(rest) {
		return Span{}, 0, false
	}
	sp := Span{Kind: SpanImage, Text: rest[2:alt]}
	var closing byte
	switch rest[alt+1] {
	case '(':
		closing = ')'
	case '[':
		closing = ']'
	default:
		return Span{}, 0, false
	}
	length := strings.IndexByte(rest[alt+2:], closing)
	if length < 0 {
		return Span{}, 0, false
	}
	if closing == ')' {
		sp.URL = ImageAddress(rest[alt+2 : alt+2+length])
	}
	return sp, i + alt + 2 + length + 1, true
}

// ImageAddress extracts the URL between image parentheses without any trailing
// title.
func ImageAddress(inside string) string {
	inside = strings.TrimSpace(inside)
	if strings.HasPrefix(inside, "<") {
		if end := strings.IndexByte(inside, '>'); end > 0 {
			return inside[1:end]
		}
	}
	if fields := strings.Fields(inside); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

// Images lists unique image URLs referenced by prose blocks in source order.
func Images(source string) []string {
	var addresses []string
	seen := map[string]bool{}
	for _, block := range ParseBlocks(source) {
		switch block.Kind {
		case BlockParagraph, BlockListItem, BlockQuote:
		default:
			continue
		}
		for _, sp := range ParseInline(block.Text) {
			if sp.Kind == SpanImage && sp.URL != "" && !seen[sp.URL] {
				seen[sp.URL] = true
				addresses = append(addresses, sp.URL)
			}
		}
	}
	return addresses
}

// ParseInline parses inline Markdown spans (bold, italic, inline code, links,
// images, and backslash escapes).
func ParseInline(text string) []Span {
	var spans []Span
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, Span{Kind: SpanPlain, Text: plain.String()})
			plain.Reset()
		}
	}

	for i := 0; i < len(text); {
		if text[i] == '\\' && i+1 < len(text) {
			plain.WriteByte(text[i+1])
			i += 2
			continue
		}
		if sp, end, ok := ParseImage(text, i); ok {
			flushPlain()
			spans = append(spans, sp)
			i = end
			continue
		}
		if text[i] == '`' {
			if end := strings.IndexByte(text[i+1:], '`'); end >= 0 {
				flushPlain()
				spans = append(spans, Span{Kind: SpanCode, Text: text[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		if strings.HasPrefix(text[i:], "**") {
			if end := strings.Index(text[i+2:], "**"); end >= 0 {
				flushPlain()
				spans = append(spans, Span{Kind: SpanBold, Text: text[i+2 : i+2+end]})
				i += end + 4
				continue
			}
		}
		if text[i] == '*' && !strings.HasPrefix(text[i:], "**") {
			if end := strings.IndexByte(text[i+1:], '*'); end > 0 {
				flushPlain()
				spans = append(spans, Span{Kind: SpanItalic, Text: text[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		if text[i] == '[' {
			if closeBracket := strings.IndexByte(text[i+1:], ']'); closeBracket >= 0 {
				after := i + 1 + closeBracket + 1
				if after < len(text) && text[after] == '(' {
					if closeParen := strings.IndexByte(text[after+1:], ')'); closeParen >= 0 {
						flushPlain()
						label := text[i+1 : i+1+closeBracket]
						href := text[after+1 : after+1+closeParen]
						spans = append(spans, Span{Kind: SpanLink, Text: label, URL: href})
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		}
		plain.WriteByte(text[i])
		i++
	}
	flushPlain()
	if len(spans) == 0 {
		spans = append(spans, Span{Kind: SpanPlain, Text: ""})
	}
	return spans
}

// ProjectPathWithin returns the slash-separated path of full inside root, or
// false if full is outside root.
func ProjectPathWithin(root, full string) (string, bool) {
	rel, err := filepath.Rel(root, full)
	if err != nil || filepath.IsAbs(rel) {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// FileAddress strips URL fragments, query strings, and trailing line numbers
// (":12", ":12-20") from a Markdown file link target.
func FileAddress(address string) string {
	address = strings.TrimSpace(address)
	if i := strings.IndexAny(address, "#?"); i >= 0 {
		address = address[:i]
	}
	if i := LineSuffix(address); i >= 0 {
		address = address[:i]
	}
	return strings.TrimSpace(address)
}

// LineSuffix returns the byte index where a ":12" or ":12-20" suffix starts,
// or -1 when address carries no line suffix.
func LineSuffix(address string) int {
	i := strings.LastIndex(address, ":")
	if i <= 0 || i == len(address)-1 {
		return -1
	}
	head, tail, ranged := strings.Cut(address[i+1:], "-")
	if !AllDigits(head) || (ranged && !AllDigits(tail)) {
		return -1
	}
	return i
}

// AllDigits reports whether s is one or more ASCII digits.
func AllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
