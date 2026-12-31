package studio

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// markdownView renders a Markdown document natively using MyGo elements and the
// active Studio theme palette. Used by the Browser preview pane for both
// Markdown files and HTML pages converted to Markdown. The document is one
// selectable column, so its words can be dragged into a selection.
//
// images gives the pictures of the document by the address the document names
// them with.
func (m *Model) markdownView(source string, images map[string]*ui.Bitmap) {
	m.markdownBlocksElement(source, 12, images, false).Selectable()
}

// markdownColumn renders a Markdown document natively at the given block gap.
// It is the single entry the GenUI markdown primitive and the browser preview
// share, so both draw the same blocks with the same typography. When a project
// root is open, relative project image paths are loaded safely within the root;
// outside or missing paths stay named as text.
func (m *Model) markdownColumn(source string, gap float32) {
	m.markdownBlocks(source, gap, nil, true)
}

func (m *Model) markdownBlocks(source string, gap float32, images map[string]*ui.Bitmap, focusBack bool) {
	m.markdownBlocksElement(source, gap, images, focusBack)
}

// markdownBlocksElement draws the blocks of a document in one column. It is the
// column the preview makes selectable, and the one the conversation stands on.
func (m *Model) markdownBlocksElement(source string, gap float32, images map[string]*ui.Bitmap, focusBack bool) ui.Element {
	blocks := parseMarkdownBlocks(source)
	return ui.Column().Style(s.Width(s.Fill), s.Gap(max(8, gap))).Children(func() {
		for _, block := range blocks {
			m.renderMarkdownBlock(block, images, focusBack)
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
	kind       mdBlockKind
	level      int
	marker     string
	lang       string
	text       string
	rows       [][]string
	headers    []string
	separators []string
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
			headers := splitTableRow(trimmed)
			separators := splitTableRow(strings.TrimSpace(lines[i+1]))
			if len(headers) != len(separators) {
				para = append(para, trimmed)
				i++
				continue
			}
			flushPara()
			i += 2
			var rows [][]string
			for i < len(lines) && isTableRow(strings.TrimSpace(lines[i])) {
				rows = append(rows, splitTableRow(strings.TrimSpace(lines[i])))
				i++
			}
			blocks = append(blocks, mdBlock{kind: mdTable, headers: headers, rows: rows, separators: separators})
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

// markdownCopyShown is how long the Copy button of a code block says that it
// copied before it offers to copy again.
const markdownCopyShown = 2 * time.Second

// markdownCodeHeaderHeight is the height of the bar a fenced code block wears
// above its lines: the language it is written in and its Copy button.
const markdownCodeHeaderHeight = 26

// markdownCopiedBlock names the code block whose Copy button is saying that it
// copied. The window holds no field for every block it paints, so the
// confirmation lives here, keyed by the block's own language and text.
var markdownCopiedBlock = ui.NewSignal("")

// markdownCodeKey names one fenced code block, for the button that copies it.
func markdownCodeKey(b mdBlock) string { return b.lang + "\n" + b.text }

// markdownCodeHeader draws the title bar of a fenced code block: the language
// the fence names, when it names one, and the button that copies the code.
func (m *Model) markdownCodeHeader(b mdBlock) {
	ui.Row().Style(
		s.Width(s.Fill), s.Height(markdownCodeHeaderHeight), s.NoShrink(true),
		s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
		s.Background(m.tok("bgSurface")),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		lang := strings.TrimSpace(b.lang)
		if lang == "" {
			ui.Box().Style(s.Grow(1))
		} else {
			ui.Text(lang).Style(
				m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0),
				s.TextColor(m.tok("textSecondary")),
			)
		}
		m.markdownCopyButton(b)
	})
}

// markdownCopyButton is the button that puts the code of one block on the
// clipboard. It takes the focus and carries a name of its own, so the keyboard
// and a screen reader reach it, and it says that it copied for a moment after
// the code lands.
func (m *Model) markdownCopyButton(b mdBlock) {
	key := markdownCodeKey(b)
	ui.Dynamic(func() {
		copied := markdownCopiedBlock.Get() == key
		label := m.t("Copy")
		icon := "copy"
		if copied {
			label = m.t("Copied")
			icon = "check"
		}
		button := asButton(ui.Row()).Label(label).Tooltip(label).Style(
			s.Height(22), s.Padding(0, 9), s.Gap(5), s.Radius(cornerPill), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Background(m.tok("bgElevated")), jellyButtonMotion(),
		).OnClick(func() { m.copyMarkdownCode(b) })
		m.hoverFill(button, cornerPill)
		button.Children(func() {
			m.iconView(icon, 12, "textSecondary")
			ui.Text(label).Style(
				m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true)),
				s.TextColor(m.tok("textSecondary")),
			)
		})
	})
}

// copyMarkdownCode puts the text of a fenced code block on the clipboard. The
// button that was pressed confirms the copy for a moment; a window without a
// clipboard, and a clipboard that refuses the text, say in the status line what
// went wrong.
func (m *Model) copyMarkdownCode(b mdBlock) {
	if m.ctx == nil {
		m.status.Set(m.t("Could not copy the code: this window has no clipboard."))
		return
	}
	key := markdownCodeKey(b)
	m.status.Set("")
	m.ctx.WriteClipboardThen(b.text, func(err error) {
		if err != nil {
			m.status.Set(m.tf("Could not copy the code: %s", err.Error()))
			return
		}
		copied := markdownCopiedBlock
		copied.Set(key)
		m.ctx.After(markdownCopyShown, func() {
			if copied.Peek() == key {
				copied.Set("")
			}
		})
	})
}

func (m *Model) renderMarkdownBlock(b mdBlock, images map[string]*ui.Bitmap, focusBack bool) {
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
		ui.Text(nameImages(b.text)).Style(
			m.uiText(size, s.LineHeight(1.3)), s.FontWeight(s.Semibold), s.SingleLine(false),
			s.TextColor(m.tok("textPrimary")), s.Padding(8, 0, 4, 0),
		)
	case mdRule:
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(m.tok("borderHairline")))
	case mdQuote:
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(10, 14), s.Background(m.tok("bgHover")), s.Radius(cornerControl),
			s.BorderWidth(0, 0, 0, 3), s.BorderColor(m.tok("accentHoney")),
		).Children(func() {
			m.markdownProse(b.text, "textSecondary", images, focusBack)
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
		buf := codeBuffer(b.text, b.lang)
		theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
		theme.Background = pal.Canvas
		ui.Column().Style(
			s.Width(s.Fill), s.Radius(cornerCard), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
		).Children(func() {
			m.markdownCodeHeader(b)
			ui.Box().Style(s.Width(s.Fill), s.Height(height), s.Overflow(s.Clip)).Children(func() {
				editor.View(&editor.State{Buffer: buf, ReadOnly: true, SoftWrap: true, Theme: theme, Font: m.editorFont()}).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
	case mdListItem:
		indent := float32(b.level*14 + 4)
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, indent), s.Gap(8), s.Align(s.Start)).Children(func() {
			marker := b.marker
			if marker == "-" {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Margin(7, 0, 0, 0), s.NoShrink(true), s.Background(m.tok("accentHoney")))
			} else {
				ui.Text(marker).Style(m.codeText(11, s.SingleLine(true)), s.NoShrink(true), s.TextColor(m.tok("accentHoney")))
			}
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				m.markdownProse(b.text, "textSecondary", images, focusBack)
			})
		})
	case mdTable:
		m.markdownTable(b)
	default:
		m.markdownProse(b.text, "textSecondary", images, focusBack)
	}
}

// Count wide CJK glyphs as two Latin characters for column sizing.
func tableMeasure(text string) int {
	n := 0
	for _, r := range text {
		n++
		if r >= 0x2e80 {
			n++
		}
	}
	return n
}

// Each column shares a measure across rows. Give path-heavy columns more
// space, and scroll the grid horizontally before short columns become slivers.
func (m *Model) markdownTable(b mdBlock) {
	widths := make([]float32, len(b.headers))
	var total float32
	for i, h := range b.headers {
		n := tableMeasure(h)
		for _, row := range b.rows {
			if i < len(row) {
				n = max(n, tableMeasure(row[i]))
			}
		}
		widths[i] = float32(min(250, max(78, 22+n*7)))
		total += widths[i]
	}
	ui.Column().Style(s.Width(s.Fill), s.Overflow(s.ScrollX), s.Align(s.Start)).Children(func() {
		ui.Column().Role(ui.RoleTable).Style(s.Width(s.Fill), s.MinWidth(total), s.NoShrink(true), s.Radius(cornerCard), s.Overflow(s.Clip), m.jellyCardShadow()).Children(func() {
			m.renderMarkdownTableRow(b.headers, b.separators, widths, true)
			for _, row := range b.rows {
				m.renderMarkdownTableRow(row, b.separators, widths, false)
			}
		})
	})
}

func (m *Model) renderMarkdownTableRow(cells, separators []string, widths []float32, header bool) {
	bg, fg, weight, role := "bgSurface", "textSecondary", s.Regular, ui.RoleCell
	if header {
		bg, fg, weight, role = "bgElevated", "textPrimary", s.Semibold, ui.RoleColumnHeader
	}
	ui.Row().Role(ui.RoleRow).Style(s.Width(s.Fill), s.Align(s.Start), s.Background(m.tok(bg)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline"))).Children(func() {
		for i, width := range widths {
			text := ""
			if i < len(cells) {
				text = cells[i]
			}
			align := s.Start
			if i < len(separators) && strings.HasSuffix(separators[i], ":") {
				align = s.End
				if strings.HasPrefix(separators[i], ":") {
					align = s.Center
				}
			}
			ui.Column().Role(role).Style(s.Basis(width), s.Grow(1), s.MinWidth(0), s.Padding(7, 9)).Children(func() {
				m.richMarkdownText(parseMarkdownInline(text), fg).Style(s.FontSize(12), s.FontWeight(weight), s.TextAlign(align), s.SingleLine(false), s.Width(s.Fill))
			})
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
	// mdSpanImage is a picture: its text says what it shows, and its url is
	// where it is, or "" when the document names it some other way.
	mdSpanImage
)

type mdSpan struct {
	kind mdSpanKind
	text string
	url  string
}

type resolvedMarkdownImage struct {
	bitmap *ui.Bitmap
	svg    *ui.SVG
	bytes  int
}

func (m *Model) resolveMarkdownImage(sp mdSpan, images map[string]*ui.Bitmap) (resolvedMarkdownImage, bool) {
	if sp.kind != mdSpanImage {
		return resolvedMarkdownImage{}, false
	}
	if bitmap := images[sp.url]; bitmap != nil {
		return resolvedMarkdownImage{bitmap: bitmap}, true
	}
	if images != nil || m.ws == nil || m.ws.root == "" || m.files == nil {
		return resolvedMarkdownImage{}, false
	}
	rel, ok := workspace.ImagePath(".", sp.url)
	if !ok || !workspace.IsImagePath(rel) {
		return resolvedMarkdownImage{}, false
	}
	asset := m.files.image(rel)
	if asset == nil || asset.problem != "" || asset.problemKey != "" {
		return resolvedMarkdownImage{}, false
	}
	if asset.svg != nil {
		return resolvedMarkdownImage{svg: asset.svg, bytes: asset.meta.Bytes}, true
	}
	if asset.preview != nil {
		return resolvedMarkdownImage{bitmap: asset.preview, bytes: asset.meta.Bytes}, true
	}
	return resolvedMarkdownImage{}, false
}

// markdownProse draws the words of one block and the pictures between them. A
// picture that is at hand stands on a line of its own, as wide as it is and no
// wider than the text, and opens in the lightbox when clicked; any other is
// named in its place.
func (m *Model) markdownProse(text, defaultColor string, images map[string]*ui.Bitmap, focusBack bool) {
	spans := parseMarkdownInline(text)
	resolved := make([]resolvedMarkdownImage, len(spans))
	hasResolved := make([]bool, len(spans))
	pictures := false
	for i, sp := range spans {
		if pic, ok := m.resolveMarkdownImage(sp, images); ok {
			resolved[i] = pic
			hasResolved[i] = true
			pictures = true
		}
	}
	if !pictures {
		m.richMarkdownText(spans, defaultColor)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
		var words []mdSpan
		flush := func() {
			if hasWords(words) {
				m.richMarkdownText(words, defaultColor)
			}
			words = nil
		}
		for i, sp := range spans {
			if !hasResolved[i] {
				words = append(words, sp)
				continue
			}
			flush()
			pic := resolved[i]
			caption := imageCaption(sp)
			url := sp.url
			if pic.svg != nil {
				w, h := pic.svg.Size()
				if w <= 0 || h <= 0 {
					w, h = 160, 120
				}
				el := ui.Image(pic.svg).Label(caption).Tooltip(m.tf("Open %s", caption)).Style(
					s.Width(w), s.MaxWidth(s.Percent(100)), s.Height(s.Auto), s.AspectRatio(w/h),
					s.Radius(cornerControl), s.Cursor(s.CursorPointer),
				)
				el.OnClick(func() {
					m.openMarkdownImageLightbox(caption, url, nil, pic.svg, pic.bytes, focusBack)
				})
				continue
			}
			width, height := pic.bitmap.Size()
			el := ui.Image(pic.bitmap).Label(caption).Tooltip(m.tf("Open %s", caption)).Style(
				s.Width(float32(width)), s.MaxWidth(s.Percent(100)), s.Height(s.Auto), s.AspectRatio(float32(width)/float32(height)),
				s.Radius(cornerControl), s.Cursor(s.CursorPointer),
			)
			el.OnClick(func() {
				m.openMarkdownImageLightbox(caption, url, pic.bitmap, nil, pic.bytes, focusBack)
			})
		}
		flush()
	})
}

// hasWords reports whether spans hold more than blank space.
func hasWords(spans []mdSpan) bool {
	for _, sp := range spans {
		if sp.kind == mdSpanImage || strings.TrimSpace(sp.text) != "" {
			return true
		}
	}
	return false
}

// imageCaption is what a picture shows in a few words: what the document says
// of it, or else the name of its file.
func imageCaption(sp mdSpan) string {
	if text := strings.TrimSpace(sp.text); text != "" {
		return text
	}
	address, _, _ := strings.Cut(sp.url, "?")
	if name := path.Base(address); name != "." && name != "/" && !strings.HasPrefix(address, "data:") {
		return name
	}
	return "no description"
}

// imageStandIn is what stands where a picture is not shown.
func imageStandIn(sp mdSpan) string { return "Image: " + imageCaption(sp) }

// nameImages puts the name of every picture of a line in its place, for a line
// that is drawn as plain text.
func nameImages(text string) string {
	if !strings.Contains(text, "![") {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		if sp, end, ok := parseMarkdownImage(text, i); ok {
			out.WriteString(imageStandIn(sp))
			i = end
			continue
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func (m *Model) richMarkdownText(spans []mdSpan, defaultColor string) ui.Element {
	return ui.RichText(func() {
		for _, sp := range spans {
			switch sp.kind {
			case mdSpanBold:
				ui.Text(sp.text).Style(s.FontWeight(s.Bold), s.TextColor(m.tok("textPrimary")))
			case mdSpanItalic:
				ui.Text(sp.text).Style(s.Italic(true), s.TextColor(m.tok(defaultColor)))
			case mdSpanCode:
				if rel := m.markdownCodeFileTarget(sp.text); rel != "" {
					m.markdownFileChip(sp.text, rel)
					continue
				}
				ui.Text(sp.text).Style(
					m.codeText(12), s.Padding(1, 4), s.Radius(4),
					s.Background(m.chipFill("accentHoney")), s.TextColor(m.tok("textPrimary")),
				)
			case mdSpanLink:
				if rel := m.markdownFileRelPath(sp.url); rel != "" {
					m.markdownFileLink(sp.text, rel)
					continue
				}
				if ui.SafeToOpen(sp.url) {
					ui.Link(sp.text, sp.url).Style(s.TextColor(m.tok("accentHoney")))
				} else {
					ui.Text(sp.text).Style(s.TextColor(m.tok("accentHoney")))
				}
			case mdSpanImage:
				ui.Text(imageStandIn(sp)).Style(
					m.uiText(12), s.Padding(1, 6), s.Radius(4), s.Background(m.tok("bgElevated")), s.TextColor(m.tok("textMuted")),
				)
			default:
				ui.Text(sp.text).Style(s.TextColor(m.tok(defaultColor)))
			}
		}
	}).Style(m.uiText(13, s.LineHeight(1.5)), s.TextColor(m.tok(defaultColor)))
}

// parseMarkdownImage reads the picture that starts at text[i], as
// ![what it shows](where "title"), ![what it shows][name], or either of them as
// the words of a link. It answers where the picture ends.
func parseMarkdownImage(text string, i int) (mdSpan, int, bool) {
	rest := text[i:]
	if strings.HasPrefix(rest, "[![") {
		sp, end, ok := parseMarkdownImage(text, i+1)
		if !ok || !strings.HasPrefix(text[end:], "](") {
			return mdSpan{}, 0, false
		}
		link := strings.IndexByte(text[end:], ')')
		if link < 0 {
			return mdSpan{}, 0, false
		}
		return sp, end + link + 1, true
	}
	if !strings.HasPrefix(rest, "![") {
		return mdSpan{}, 0, false
	}
	alt := strings.IndexByte(rest, ']')
	if alt < 0 || alt+1 >= len(rest) {
		return mdSpan{}, 0, false
	}
	sp := mdSpan{kind: mdSpanImage, text: rest[2:alt]}
	var closing byte
	switch rest[alt+1] {
	case '(':
		closing = ')'
	case '[':
		closing = ']'
	default:
		return mdSpan{}, 0, false
	}
	length := strings.IndexByte(rest[alt+2:], closing)
	if length < 0 {
		return mdSpan{}, 0, false
	}
	if closing == ')' {
		sp.url = imageAddress(rest[alt+2 : alt+2+length])
	}
	return sp, i + alt + 2 + length + 1, true
}

// imageAddress is the address between the parentheses of a picture, without the
// title that may follow it.
func imageAddress(inside string) string {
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

// markdownImages lists the addresses of the pictures a document shows, each
// once, in the order they come.
func markdownImages(source string) []string {
	var addresses []string
	seen := map[string]bool{}
	for _, block := range parseMarkdownBlocks(source) {
		switch block.kind {
		case mdParagraph, mdListItem, mdQuote:
		default:
			continue
		}
		for _, sp := range parseMarkdownInline(block.text) {
			if sp.kind == mdSpanImage && sp.url != "" && !seen[sp.url] {
				seen[sp.url] = true
				addresses = append(addresses, sp.url)
			}
		}
	}
	return addresses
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
		if sp, end, ok := parseMarkdownImage(text, i); ok {
			flushPlain()
			spans = append(spans, sp)
			i = end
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

// markdownFileChip draws the inline code of a file the project holds: the chip
// plain code wears, made clickable, with the path it opens in its tooltip.
func (m *Model) markdownFileChip(text, rel string) {
	el := ui.Text(text).Tooltip(m.tf("Open %s", rel)).Style(
		m.codeText(12), s.Padding(1, 4), s.Radius(4), s.Cursor(s.CursorPointer),
		s.Background(m.chipFill("accentHoney")), s.TextColor(m.tok("textPrimary")),
	)
	el.OnClick(func() { m.openProjectFileInDeck(rel) })
}

// markdownFileLink draws a link that names a file of the project: it reads like
// the links of the document and opens the file in the deck editor instead of a
// browser.
func (m *Model) markdownFileLink(text, rel string) {
	el := ui.Text(text).Tooltip(m.tf("Open %s", rel)).Style(
		s.TextColor(m.tok("accentHoney")), s.Cursor(s.CursorPointer),
	)
	el.OnClick(func() { m.openProjectFileInDeck(rel) })
}

// markdownFileRelPath answers the slash path of the project file an address of a
// document names, and "" when the address names no file of the open project. It
// reads the addresses a document gives a file: "file://" addresses of the
// project and paths from the project root, either of them with the line it
// points at ("#L12", "#L12-L20", ":12"), which is no part of the name. Addresses
// of the web and paths that leave the project name no file of it.
func (m *Model) markdownFileRelPath(address string) string {
	for _, rel := range m.markdownFileCandidates(address) {
		if m.markdownProjectFileExists(rel) {
			return rel
		}
	}
	return ""
}

// markdownCodeFileTarget answers the project file an inline code span names: the
// file the span is the path of, or the only file of the project that goes by the
// name the span gives. A span that names no file of the project stays code like
// any other.
func (m *Model) markdownCodeFileTarget(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsAny(text, " \t\n\r\\\x00") {
		return ""
	}
	if rel := m.markdownFileRelPath(text); rel != "" {
		return rel
	}
	name := markdownFileAddress(text)
	if name == "" || strings.ContainsAny(name, "/:") {
		return ""
	}
	rel := m.markdownFileNamed(name)
	if rel == "" || !m.markdownProjectFileExists(rel) {
		return ""
	}
	return rel
}

// markdownFileNamed answers the only file of the scanned project that goes by a
// name, and "" when the project holds none of that name or more than one.
func (m *Model) markdownFileNamed(name string) string {
	if m.ws == nil || name == "" {
		return ""
	}
	match := ""
	for _, entry := range m.ws.tree.Entries {
		if path.Base(entry.Path) != name {
			continue
		}
		if match != "" && match != entry.Path {
			return ""
		}
		match = entry.Path
	}
	return match
}

// markdownFileCandidates lists the project paths an address may name, in the
// order they are tried.
func (m *Model) markdownFileCandidates(address string) []string {
	if m.ws == nil || m.ws.root == "" {
		return nil
	}
	raw := strings.TrimSpace(address)
	if raw == "" || strings.ContainsAny(raw, "\\\x00") {
		return nil
	}
	address = markdownFileAddress(raw)
	if address == "" {
		return nil
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return nil
	}
	switch {
	case parsed.Scheme == "file":
		rel, ok := m.markdownFileURLPath(parsed)
		if !ok {
			return nil
		}
		return []string{rel}
	case parsed.Scheme != "" || parsed.Host != "":
		return nil
	}
	target := strings.TrimLeft(parsed.Path, "/")
	if target == "" {
		return nil
	}
	clean := path.Clean(target)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil
	}
	return []string{clean}
}

// markdownFileURLPath is the project path a "file://" address names. An address
// only names a file of the project when it points inside the open root.
func (m *Model) markdownFileURLPath(u *url.URL) (string, bool) {
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	path := u.Path
	if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	full := filepath.FromSlash(path)
	if !filepath.IsAbs(full) {
		return "", false
	}
	root, err := filepath.Abs(m.ws.root)
	if err != nil {
		return "", false
	}
	if rel, ok := projectPathWithin(root, full); ok {
		return rel, true
	}
	realRoot, rootErr := filepath.EvalSymlinks(root)
	realFull, fullErr := filepath.EvalSymlinks(full)
	if rootErr != nil || fullErr != nil {
		return "", false
	}
	return projectPathWithin(realRoot, realFull)
}

// projectPathWithin answers the slash path of full inside root.
func projectPathWithin(root, full string) (string, bool) {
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

// markdownFileAddress is the path an address of a document gives a file, without
// the line and the fragment the address points at: "docs/guide.md#L12" and
// "docs/guide.md:12" both name "docs/guide.md".
func markdownFileAddress(address string) string {
	address = strings.TrimSpace(address)
	if i := strings.IndexAny(address, "#?"); i >= 0 {
		address = address[:i]
	}
	if i := markdownLineSuffix(address); i >= 0 {
		address = address[:i]
	}
	return strings.TrimSpace(address)
}

// markdownLineSuffix is where the line an address points at starts (":12",
// ":12-20"), or -1 when the address names no line.
func markdownLineSuffix(address string) int {
	i := strings.LastIndex(address, ":")
	if i <= 0 || i == len(address)-1 {
		return -1
	}
	head, tail, ranged := strings.Cut(address[i+1:], "-")
	if !allDigits(head) || (ranged && !allDigits(tail)) {
		return -1
	}
	return i
}

// allDigits reports whether s is one or more digits.
func allDigits(s string) bool {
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

// markdownProjectFileExists reports whether the open project holds the file a
// path names.
func (m *Model) markdownProjectFileExists(rel string) bool {
	if m.ws == nil || m.ws.root == "" {
		return false
	}
	full, err := workspace.Resolve(m.ws.root, rel)
	if err != nil {
		return false
	}
	info, err := os.Stat(full)
	return err == nil && info.Mode().IsRegular()
}
