package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// markdownView renders a Markdown document natively using MyGo elements and the
// active Studio theme palette. Used by the Browser preview pane for both
// Markdown files and HTML pages converted to Markdown.
func (m *Model) markdownView(source string) {
	m.markdownColumn(source, 10)
}

// markdownColumn renders a Markdown document natively at the given block gap.
// It is the single entry the GenUI markdown primitive and the browser preview
// share, so both draw the same blocks with the same typography.
func (m *Model) markdownColumn(source string, gap float32) {
	blocks := parseMarkdownBlocks(source)
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		for _, block := range blocks {
			m.renderMarkdownBlock(block)
		}
	})
}

type mdBlockKind string

const (
	mdHeading   mdBlockKind = "heading"
	mdParagraph mdBlockKind = "paragraph"
	mdCode      mdBlockKind = "code"
	mdListItem  mdBlockKind = "list"
	mdQuote     mdBlockKind = "quote"
	mdRule      mdBlockKind = "rule"
	mdTable     mdBlockKind = "table"
)

type mdBlock struct {
	kind    mdBlockKind
	level   int
	marker  string
	lang    string
	text    string
	rows    [][]string
	headers []string
}

// parseMarkdownBlocks splits a document into renderable blocks. Fence
// boundaries come straight from protocol.SplitMarkdownFences, so the blocks
// the renderer paints and the segments the tree validator screens are always
// the same split of one document.
func parseMarkdownBlocks(source string) []mdBlock {
	var blocks []mdBlock
	for _, segment := range protocol.SplitMarkdownFences(source) {
		if segment.Literal {
			blocks = append(blocks, mdBlock{kind: mdCode, lang: segment.Info, text: segment.Text})
			continue
		}
		blocks = append(blocks, parseMarkdownProseBlocks(segment.Text)...)
	}
	return blocks
}

// parseMarkdownProseBlocks parses the prose between two fenced blocks.
func parseMarkdownProseBlocks(source string) []mdBlock {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var blocks []mdBlock
	var para []string

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		blocks = append(blocks, mdBlock{kind: mdParagraph, text: strings.Join(para, " ")})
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
			blocks = append(blocks, mdBlock{kind: mdRule})
			i++
			continue
		}

		if level, heading := parseHeadingLine(trimmed); level > 0 {
			flushPara()
			blocks = append(blocks, mdBlock{kind: mdHeading, level: level, text: heading})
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
			blocks = append(blocks, mdBlock{kind: mdQuote, text: strings.Join(quoteLines, " ")})
			continue
		}

		if isTableRow(trimmed) && i+1 < len(lines) && isTableSeparator(strings.TrimSpace(lines[i+1])) {
			flushPara()
			headers := splitTableRow(trimmed)
			i += 2
			var rows [][]string
			for i < len(lines) && isTableRow(strings.TrimSpace(lines[i])) {
				rows = append(rows, splitTableRow(strings.TrimSpace(lines[i])))
				i++
			}
			blocks = append(blocks, mdBlock{kind: mdTable, headers: headers, rows: rows})
			continue
		}

		if marker, itemText, indent, ok := parseListItem(line); ok {
			flushPara()
			blocks = append(blocks, mdBlock{kind: mdListItem, level: indent, marker: marker, text: itemText})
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
	cells := splitTableRow(trimmed)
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

func splitTableRow(trimmed string) []string {
	inner := strings.TrimPrefix(trimmed, "|")
	inner = strings.TrimSuffix(inner, "|")
	parts := strings.Split(inner, "|")
	out := make([]string, len(parts))
	for i, part := range parts {
		out[i] = strings.TrimSpace(part)
	}
	return out
}

func (m *Model) renderMarkdownBlock(b mdBlock) {
	switch b.kind {
	case mdHeading:
		size := float32(13)
		switch b.level {
		case 1:
			size = 20
		case 2:
			size = 17
		case 3:
			size = 15
		case 4:
			size = 14
		}
		ui.Text(b.text).Style(
			s.FontSize(size), s.FontWeight(s.Bold), s.SingleLine(false),
			s.TextColor(m.tok("textPrimary")), s.Padding(4, 0, 2, 0),
		)
	case mdRule:
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(m.tok("borderHairline")))
	case mdQuote:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Radius(6),
			s.Background(m.tok("bgElevated")), s.BorderWidth(0, 0, 0, 3), s.BorderColor(m.tok("accentHoney")),
		).Children(func() {
			m.richMarkdownText(b.text, "textSecondary")
		})
	case mdCode:
		lineCount := strings.Count(b.text, "\n") + 1
		height := float32(lineCount*18 + 16)
		if height > 240 {
			height = 240
		}
		if height < 44 {
			height = 44
		}
		pal := m.pal.Peek()
		buf := editor.NewBuffer(b.text)
		if b.lang != "" {
			if lang := editor.LanguageNamed(b.lang); lang != nil {
				buf.SetLanguage(lang)
			} else {
				buf.SetLanguage(editor.LanguageFor("file." + b.lang))
			}
		}
		theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
		theme.Background = pal.Elevated
		ui.Box().Style(
			s.Width(s.Fill), s.Height(height), s.Radius(8), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			editor.View(&editor.State{Buffer: buf, ReadOnly: true, Theme: theme, Font: m.editorFont()}).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	case mdListItem:
		indent := float32(b.level*14 + 4)
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, indent), s.Gap(8), s.Align(s.Start)).Children(func() {
			marker := b.marker
			if marker == "-" {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Margin(7, 0, 0, 0), s.NoShrink(true), s.Background(m.tok("accentHoney")))
			} else {
				ui.Text(marker).Style(m.metaText(), s.Font("monospace"), s.NoShrink(true), s.TextColor(m.tok("accentHoney")))
			}
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				m.richMarkdownText(b.text, "textSecondary")
			})
		})
	case mdTable:
		ui.Column().Style(
			s.Width(s.Fill), s.Radius(8), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			m.renderMarkdownTableRow(b.headers, true)
			for _, row := range b.rows {
				m.renderMarkdownTableRow(row, false)
			}
		})
	default:
		m.richMarkdownText(b.text, "textSecondary")
	}
}

func (m *Model) renderMarkdownTableRow(cells []string, header bool) {
	bg := "bgSurface"
	fg := "textSecondary"
	weight := s.Regular
	if header {
		bg = "bgElevated"
		fg = "textPrimary"
		weight = s.Semibold
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(6, 10), s.Gap(8),
		s.Background(m.tok(bg)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		for _, cell := range cells {
			ui.Text(cell).Style(s.FontSize(12), s.FontWeight(weight), s.Grow(1), s.Basis(0), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok(fg)))
		}
	})
}

type mdSpanKind uint8

const (
	mdSpanPlain mdSpanKind = iota
	mdSpanBold
	mdSpanItalic
	mdSpanCode
	mdSpanLink
)

type mdSpan struct {
	kind mdSpanKind
	text string
	url  string
}

func (m *Model) richMarkdownText(text, defaultColor string) {
	spans := parseMarkdownInline(text)
	ui.RichText(func() {
		for _, sp := range spans {
			switch sp.kind {
			case mdSpanBold:
				ui.Text(sp.text).Style(s.FontWeight(s.Bold), s.TextColor(m.tok("textPrimary")))
			case mdSpanItalic:
				ui.Text(sp.text).Style(s.Italic(true), s.TextColor(m.tok(defaultColor)))
			case mdSpanCode:
				ui.Text(sp.text).Style(
					s.Font("monospace"), s.FontSize(12), s.Padding(1, 4), s.Radius(4),
					s.Background(m.tok("bgElevated")), s.TextColor(m.tok("accentHoney")),
				)
			case mdSpanLink:
				if ui.SafeToOpen(sp.url) {
					ui.Link(sp.text, sp.url).Style(s.TextColor(m.tok("accentHoney")))
				} else {
					ui.Text(sp.text).Style(s.TextColor(m.tok("accentHoney")))
				}
			default:
				ui.Text(sp.text).Style(s.TextColor(m.tok(defaultColor)))
			}
		}
	}).Style(s.FontSize(13), s.TextColor(m.tok(defaultColor)))
}

func parseMarkdownInline(text string) []mdSpan {
	var spans []mdSpan
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, mdSpan{kind: mdSpanPlain, text: plain.String()})
			plain.Reset()
		}
	}

	for i := 0; i < len(text); {
		if text[i] == '\\' && i+1 < len(text) {
			plain.WriteByte(text[i+1])
			i += 2
			continue
		}
		if text[i] == '`' {
			if end := strings.IndexByte(text[i+1:], '`'); end >= 0 {
				flushPlain()
				spans = append(spans, mdSpan{kind: mdSpanCode, text: text[i+1 : i+1+end]})
				i += end + 2
				continue
			}
		}
		if strings.HasPrefix(text[i:], "**") {
			if end := strings.Index(text[i+2:], "**"); end >= 0 {
				flushPlain()
				spans = append(spans, mdSpan{kind: mdSpanBold, text: text[i+2 : i+2+end]})
				i += end + 4
				continue
			}
		}
		if text[i] == '*' && !strings.HasPrefix(text[i:], "**") {
			if end := strings.IndexByte(text[i+1:], '*'); end > 0 {
				flushPlain()
				spans = append(spans, mdSpan{kind: mdSpanItalic, text: text[i+1 : i+1+end]})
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
						spans = append(spans, mdSpan{kind: mdSpanLink, text: label, url: href})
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
		spans = append(spans, mdSpan{kind: mdSpanPlain, text: ""})
	}
	return spans
}
