package deck

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Editor mode and diff layout errors.
var (
	ErrUnknownEditorMode = errors.New("deck: unknown editor mode")
	ErrUnknownDiffLayout = errors.New("deck: unknown diff layout")
)

// EditorMode selects which view the editor tab renders.
type EditorMode string

const (
	// EditorModeCode renders highlighted source lines.
	EditorModeCode EditorMode = "code"
	// EditorModeDiff renders a parsed diff.
	EditorModeDiff EditorMode = "diff"
)

// IsValid reports whether mode is a defined editor mode.
func (m EditorMode) IsValid() bool {
	return m == EditorModeCode || m == EditorModeDiff
}

// DiffLayout selects how diff rows are arranged.
type DiffLayout string

const (
	// DiffLayoutUnified renders removed and added lines in a single column.
	DiffLayoutUnified DiffLayout = "unified"
	// DiffLayoutSplit renders removed lines on the left and added lines on the right.
	DiffLayoutSplit DiffLayout = "split"
)

// IsValid reports whether layout is a defined diff layout.
func (l DiffLayout) IsValid() bool {
	return l == DiffLayoutUnified || l == DiffLayoutSplit
}

// TokenClass is the coarse syntax class produced by the line tokenizer.
type TokenClass string

const (
	TokenClassComment     TokenClass = "comment"
	TokenClassKeyword     TokenClass = "keyword"
	TokenClassString      TokenClass = "string"
	TokenClassNumber      TokenClass = "number"
	TokenClassFunction    TokenClass = "function"
	TokenClassType        TokenClass = "type"
	TokenClassVariable    TokenClass = "variable"
	TokenClassOperator    TokenClass = "operator"
	TokenClassPunctuation TokenClass = "punctuation"
	TokenClassPlain       TokenClass = "plain"
)

// TokenClassValues returns every defined token class.
func TokenClassValues() []TokenClass {
	return []TokenClass{
		TokenClassComment,
		TokenClassKeyword,
		TokenClassString,
		TokenClassNumber,
		TokenClassFunction,
		TokenClassType,
		TokenClassVariable,
		TokenClassOperator,
		TokenClassPunctuation,
		TokenClassPlain,
	}
}

// tokenClassScopes lists, most specific first, the TextMate scopes that a token
// class answers to when matching theme token colour rules.
var tokenClassScopes = map[TokenClass][]string{
	TokenClassComment:     {"comment"},
	TokenClassKeyword:     {"keyword", "storage"},
	TokenClassString:      {"string"},
	TokenClassNumber:      {"constant.numeric", "constant"},
	TokenClassFunction:    {"entity.name.function", "support.function"},
	TokenClassType:        {"entity.name.type", "support.type", "entity.name.class"},
	TokenClassVariable:    {"variable"},
	TokenClassOperator:    {"keyword.operator", "operator"},
	TokenClassPunctuation: {"punctuation"},
	TokenClassPlain:       {"source", "text"},
}

// TokenStyle is the resolved style of one token class. Every value comes from
// the active theme token colour rules; the deck never invents a colour.
type TokenStyle struct {
	Class      TokenClass
	Foreground string
	Background string
	FontStyle  string
}

// IsZero reports whether no theme rule matched the token class.
func (s TokenStyle) IsZero() bool {
	return s.Foreground == "" && s.Background == "" && s.FontStyle == ""
}

// Span is one highlighted run of text inside a single source line.
type Span struct {
	Text  string
	Class TokenClass
}

// Tokenizer rune constants keep escape sequences out of the lexer switch.
const (
	runeDoubleQuote = 0x22
	runeSingleQuote = 0x27
	runeBacktick    = 0x60
	runeBackslash   = 0x5C
)

// SyntaxHighlighter maps coarse token classes onto the token colour rules of
// the active VS Code theme.
type SyntaxHighlighter struct {
	rules []protocol.TokenColorRule
}

// NewSyntaxHighlighter builds a highlighter from theme token colour rules.
// Rules that fail protocol validation are dropped so a malformed theme cannot
// poison matching.
func NewSyntaxHighlighter(rules []protocol.TokenColorRule) *SyntaxHighlighter {
	valid := make([]protocol.TokenColorRule, 0, len(rules))
	for _, rule := range rules {
		if err := rule.Validate(); err != nil {
			continue
		}
		valid = append(valid, rule)
	}
	return &SyntaxHighlighter{rules: valid}
}

// Rules returns a copy of the rules the highlighter was built from.
func (h *SyntaxHighlighter) Rules() []protocol.TokenColorRule {
	if h == nil {
		return nil
	}
	return append([]protocol.TokenColorRule(nil), h.rules...)
}

// StyleFor resolves class against the loaded token colour rules. The most
// specific matching rule wins: an exact scope match outranks a nested match and
// a longer rule scope outranks a shorter one. When nothing matches, an empty
// style carrying only the class is returned so the renderer can fall back to
// the editor foreground token.
func (h *SyntaxHighlighter) StyleFor(class TokenClass) TokenStyle {
	style := TokenStyle{Class: class}
	if h == nil {
		return style
	}
	bestIndex, bestScore, bestLength := -1, 0, 0
	for _, scope := range tokenClassScopes[class] {
		for i, rule := range h.rules {
			score, matched := ruleMatchScore(rule, scope)
			if score == 0 {
				continue
			}
			if score > bestScore || (score == bestScore && matched > bestLength) {
				bestIndex, bestScore, bestLength = i, score, matched
			}
		}
	}
	if bestIndex < 0 {
		return style
	}
	rule := h.rules[bestIndex]
	style.Foreground = rule.Foreground
	style.Background = rule.Background
	style.FontStyle = rule.FontStyle
	return style
}

// ruleMatchScore ranks how well one rule matches a candidate scope: 3 for an
// exact match, 2 when the rule scope is a nested child of the candidate, 1 when
// the candidate is a nested child of the rule scope, and 0 for no match.
func ruleMatchScore(rule protocol.TokenColorRule, scope string) (score, matchedLength int) {
	for _, candidate := range rule.Scope {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || scope == "" {
			continue
		}
		switch {
		case trimmed == scope:
			if score < 3 {
				score = 3
				matchedLength = len(trimmed)
			}
		case strings.HasPrefix(trimmed, scope+"."):
			if score < 2 {
				score = 2
				matchedLength = len(trimmed)
			}
		case strings.HasPrefix(scope, trimmed+"."):
			if score < 1 {
				score = 1
				matchedLength = len(trimmed)
			}
		}
	}
	return score, matchedLength
}

// HighlightLine tokenizes a source line and classifies every run. The tokenizer
// is deliberately language agnostic: it recognises line comments, quoted
// strings, numbers, identifiers, operators, and punctuation.
func (h *SyntaxHighlighter) HighlightLine(line string) []Span {
	if line == "" {
		return nil
	}
	runes := []rune(line)
	spans := make([]Span, 0, 8)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			start := i
			for i < len(runes) && unicode.IsSpace(runes[i]) {
				i++
			}
			spans = append(spans, Span{Text: string(runes[start:i]), Class: TokenClassPlain})
		case r == '#' || (r == '/' && i+1 < len(runes) && runes[i+1] == '/'):
			spans = append(spans, Span{Text: string(runes[i:]), Class: TokenClassComment})
			i = len(runes)
		case r == runeDoubleQuote || r == runeSingleQuote || r == runeBacktick:
			start := i
			quote := r
			i++
			for i < len(runes) {
				if runes[i] == runeBackslash && quote != runeBacktick && i+1 < len(runes) {
					i += 2
					continue
				}
				if runes[i] == quote {
					i++
					break
				}
				i++
			}
			spans = append(spans, Span{Text: string(runes[start:i]), Class: TokenClassString})
		case unicode.IsDigit(r):
			start := i
			for i < len(runes) && isNumberPart(runes[i]) {
				i++
			}
			spans = append(spans, Span{Text: string(runes[start:i]), Class: TokenClassNumber})
		case isIdentifierStart(r):
			start := i
			for i < len(runes) && isIdentifierPart(runes[i]) {
				i++
			}
			word := string(runes[start:i])
			spans = append(spans, Span{Text: word, Class: classifyIdentifier(word, runes, i)})
		case isOperatorRune(r):
			start := i
			for i < len(runes) && isOperatorRune(runes[i]) {
				i++
			}
			spans = append(spans, Span{Text: string(runes[start:i]), Class: TokenClassOperator})
		case isPunctuationRune(r):
			spans = append(spans, Span{Text: string(r), Class: TokenClassPunctuation})
			i++
		default:
			spans = append(spans, Span{Text: string(r), Class: TokenClassPlain})
			i++
		}
	}
	return spans
}

func isNumberPart(r rune) bool {
	return unicode.IsDigit(r) || unicode.IsLetter(r) || r == '.' || r == '_'
}

func isIdentifierStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func isIdentifierPart(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func isOperatorRune(r rune) bool {
	return strings.ContainsRune("+-*/%=<>!&|^~?:", r)
}

func isPunctuationRune(r rune) bool {
	return strings.ContainsRune("(){}[],.;", r)
}

func classifyIdentifier(word string, runes []rune, next int) TokenClass {
	if _, ok := languageKeywords[word]; ok {
		return TokenClassKeyword
	}
	lookahead := next
	for lookahead < len(runes) && unicode.IsSpace(runes[lookahead]) {
		lookahead++
	}
	if lookahead < len(runes) && runes[lookahead] == '(' {
		return TokenClassFunction
	}
	if first := []rune(word)[0]; unicode.IsUpper(first) {
		return TokenClassType
	}
	return TokenClassVariable
}

// languageKeywords is the shared keyword set used by the generic tokenizer.
var languageKeywords = map[string]struct{}{
	"async": {}, "await": {}, "break": {}, "case": {}, "catch": {}, "chan": {},
	"class": {}, "const": {}, "continue": {}, "def": {}, "default": {}, "defer": {},
	"else": {}, "enum": {}, "export": {}, "extends": {}, "false": {}, "finally": {},
	"fn": {}, "for": {}, "func": {}, "function": {}, "go": {}, "if": {}, "impl": {},
	"import": {}, "interface": {}, "let": {}, "map": {}, "match": {}, "mod": {},
	"new": {}, "nil": {}, "null": {}, "package": {}, "pub": {}, "range": {},
	"return": {}, "select": {}, "static": {}, "struct": {}, "switch": {}, "this": {},
	"throw": {}, "true": {}, "try": {}, "type": {}, "undefined": {}, "use": {},
	"var": {}, "void": {}, "while": {},
}

// DiffLineKind classifies one line of a unified diff.
type DiffLineKind string

const (
	DiffLineMeta    DiffLineKind = "meta"
	DiffLineHunk    DiffLineKind = "hunk"
	DiffLineContext DiffLineKind = "context"
	DiffLineAdded   DiffLineKind = "added"
	DiffLineRemoved DiffLineKind = "removed"
)

// DiffLine is one parsed line of a unified diff.
type DiffLine struct {
	Kind      DiffLineKind
	OldLineNo int
	NewLineNo int
	Text      string
}

// DiffCell is one side of a rendered diff row.
type DiffCell struct {
	LineNo int
	Text   string
}

// DiffRow is one rendered row of the diff view. The unified layout stores the
// row content in Old; the split layout renders Old on the left and New on the
// right.
type DiffRow struct {
	Kind DiffLineKind
	Old  DiffCell
	New  DiffCell
}

// ParseUnifiedDiff parses a unified diff into typed lines, tracking the old and
// new line numbers inside every hunk.
func ParseUnifiedDiff(diff string) []DiffLine {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	normalized := strings.ReplaceAll(diff, "\r\n", "\n")
	raw := strings.Split(normalized, "\n")
	lines := make([]DiffLine, 0, len(raw))
	oldNo, newNo := 0, 0
	for _, text := range raw {
		switch {
		case strings.HasPrefix(text, "@@"):
			oldNo, newNo = parseHunkHeader(text)
			lines = append(lines, DiffLine{Kind: DiffLineHunk, Text: text})
		case strings.HasPrefix(text, "+++"), strings.HasPrefix(text, "---"),
			strings.HasPrefix(text, "diff "), strings.HasPrefix(text, "index "),
			strings.HasPrefix(text, "new file"), strings.HasPrefix(text, "deleted file"),
			strings.HasPrefix(text, "\\"):
			lines = append(lines, DiffLine{Kind: DiffLineMeta, Text: text})
		case strings.HasPrefix(text, "+"):
			newNo++
			lines = append(lines, DiffLine{Kind: DiffLineAdded, NewLineNo: newNo, Text: text[1:]})
		case strings.HasPrefix(text, "-"):
			oldNo++
			lines = append(lines, DiffLine{Kind: DiffLineRemoved, OldLineNo: oldNo, Text: text[1:]})
		case strings.HasPrefix(text, " "):
			oldNo++
			newNo++
			lines = append(lines, DiffLine{
				Kind:      DiffLineContext,
				OldLineNo: oldNo,
				NewLineNo: newNo,
				Text:      text[1:],
			})
		default:
			lines = append(lines, DiffLine{Kind: DiffLineContext, OldLineNo: oldNo, NewLineNo: newNo, Text: text})
		}
	}
	if strings.HasSuffix(normalized, "\n") && len(lines) > 0 {
		last := lines[len(lines)-1]
		if last.Kind == DiffLineContext && last.Text == "" && last.OldLineNo == oldNo && last.NewLineNo == newNo {
			lines = lines[:len(lines)-1]
		}
	}
	return lines
}

// parseHunkHeader reads the old and new start lines of a "@@ -a,b +c,d @@" header
// and returns the counters to continue from, one line before the first hunk
// line.
func parseHunkHeader(header string) (oldNo, newNo int) {
	oldNo, newNo = -1, -1
	for _, field := range strings.Fields(header) {
		switch {
		case strings.HasPrefix(field, "-"):
			oldNo = parseLineNumber(field[1:]) - 1
		case strings.HasPrefix(field, "+"):
			newNo = parseLineNumber(field[1:]) - 1
		}
	}
	return oldNo, newNo
}

func parseLineNumber(spec string) int {
	if idx := strings.IndexByte(spec, ','); idx >= 0 {
		spec = spec[:idx]
	}
	number, err := strconv.Atoi(spec)
	if err != nil {
		return 0
	}
	return number
}

// BuildDiffRows converts parsed diff lines into renderable rows for the given
// layout. The split layout pairs every run of removed lines with the following
// run of added lines.
func BuildDiffRows(lines []DiffLine, layout DiffLayout) []DiffRow {
	rows := make([]DiffRow, 0, len(lines))
	if layout != DiffLayoutSplit {
		for _, line := range lines {
			lineNo := line.NewLineNo
			if lineNo == 0 {
				lineNo = line.OldLineNo
			}
			rows = append(rows, DiffRow{
				Kind: line.Kind,
				Old:  DiffCell{LineNo: lineNo, Text: line.Text},
			})
		}
		return rows
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		if line.Kind == DiffLineRemoved {
			removedStart := i
			for i < len(lines) && lines[i].Kind == DiffLineRemoved {
				i++
			}
			addedStart := i
			for i < len(lines) && lines[i].Kind == DiffLineAdded {
				i++
			}
			removed := lines[removedStart:addedStart]
			added := lines[addedStart:i]
			for k := 0; k < len(removed) || k < len(added); k++ {
				row := DiffRow{Kind: DiffLineRemoved}
				if k < len(removed) {
					row.Old = DiffCell{LineNo: removed[k].OldLineNo, Text: removed[k].Text}
				}
				if k < len(added) {
					row.New = DiffCell{LineNo: added[k].NewLineNo, Text: added[k].Text}
					if k >= len(removed) {
						row.Kind = DiffLineAdded
					}
				}
				rows = append(rows, row)
			}
			continue
		}
		switch line.Kind {
		case DiffLineAdded:
			rows = append(rows, DiffRow{
				Kind: DiffLineAdded,
				New:  DiffCell{LineNo: line.NewLineNo, Text: line.Text},
			})
		case DiffLineContext:
			rows = append(rows, DiffRow{
				Kind: DiffLineContext,
				Old:  DiffCell{LineNo: line.OldLineNo, Text: line.Text},
				New:  DiffCell{LineNo: line.NewLineNo, Text: line.Text},
			})
		default:
			rows = append(rows, DiffRow{Kind: line.Kind, Old: DiffCell{Text: line.Text}})
		}
		i++
	}
	return rows
}

// VisibleLines describes the slice of rows that fits in an editor viewport.
// Start is inclusive, End is exclusive, Count is End minus Start, and Offset is
// how many pixels the first visible row is scrolled past the top edge.
type VisibleLines struct {
	Total  int
	Start  int
	End    int
	Count  int
	Offset int
}

// ComputeVisibleLines returns the virtualised row window for a document of
// total rows rendered at lineHeight inside a viewport of viewportHeight pixels
// scrolled to scrollTop. scrollTop is clamped into the reachable scroll range,
// so a large document never forces a renderer to materialise every row.
func ComputeVisibleLines(total, scrollTop, viewportHeight, lineHeight int) VisibleLines {
	if total < 0 {
		total = 0
	}
	window := VisibleLines{Total: total}
	if total == 0 || viewportHeight <= 0 || lineHeight <= 0 {
		return window
	}
	maxScroll := total*lineHeight - viewportHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scrollTop < 0 {
		scrollTop = 0
	}
	if scrollTop > maxScroll {
		scrollTop = maxScroll
	}
	start := scrollTop / lineHeight
	offset := scrollTop % lineHeight
	visible := (offset + viewportHeight + lineHeight - 1) / lineHeight
	if visible < 1 {
		visible = 1
	}
	end := start + visible
	if end > total {
		end = total
	}
	if start > total {
		start = total
	}
	window.Start = start
	window.End = end
	window.Count = end - start
	window.Offset = offset
	return window
}

// Editor viewport defaults.
const (
	// DefaultEditorLineHeight is the default rendered row height in pixels.
	DefaultEditorLineHeight = 20
	// DefaultEditorViewportHeight is the default editor viewport height in pixels.
	DefaultEditorViewportHeight = 480
)

// CodeLine is one rendered source line with resolved token spans.
type CodeLine struct {
	Number int
	Text   string
	Spans  []Span
}

// EditorState is the state model of the editor and diff tab.
type EditorState struct {
	mode           EditorMode
	layout         DiffLayout
	path           string
	lines          []string
	diff           []DiffLine
	rows           []DiffRow
	highlighter    *SyntaxHighlighter
	scrollTop      int
	viewportHeight int
	lineHeight     int
}

// NewEditorState builds an editor in code mode with the unified diff layout.
func NewEditorState() *EditorState {
	return &EditorState{
		mode:           EditorModeCode,
		layout:         DiffLayoutUnified,
		highlighter:    NewSyntaxHighlighter(nil),
		viewportHeight: DefaultEditorViewportHeight,
		lineHeight:     DefaultEditorLineHeight,
	}
}

// SetContent replaces the rendered source document and rewinds the scroll
// offset. The diff buffer is left untouched so the tab can switch modes without
// reloading either document.
func (e *EditorState) SetContent(path, content string) {
	e.path = path
	e.lines = splitLines(content)
	e.scrollTop = 0
}

// LoadUnifiedDiff parses a unified diff and stores it as the diff buffer.
func (e *EditorState) LoadUnifiedDiff(path, diffText string) {
	e.path = path
	e.diff = ParseUnifiedDiff(diffText)
	e.rows = BuildDiffRows(e.diff, e.layout)
	e.scrollTop = 0
}

// SetDiff stores already parsed diff lines as the diff buffer.
func (e *EditorState) SetDiff(path string, lines []DiffLine) {
	e.path = path
	e.diff = append([]DiffLine(nil), lines...)
	e.rows = BuildDiffRows(e.diff, e.layout)
	e.scrollTop = 0
}

// SetMode switches between the code and diff views.
func (e *EditorState) SetMode(mode EditorMode) error {
	if !mode.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownEditorMode, string(mode))
	}
	e.mode = mode
	e.scrollTop = 0
	return nil
}

// Mode returns the active editor mode.
func (e *EditorState) Mode() EditorMode { return e.mode }

// SetDiffLayout switches between the unified and split diff layouts.
func (e *EditorState) SetDiffLayout(layout DiffLayout) error {
	if !layout.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownDiffLayout, string(layout))
	}
	e.layout = layout
	e.rows = BuildDiffRows(e.diff, e.layout)
	e.scrollTop = 0
	return nil
}

// DiffLayout returns the active diff layout.
func (e *EditorState) DiffLayout() DiffLayout { return e.layout }

// SetThemeRules rebuilds the syntax highlighter from theme token colour rules.
func (e *EditorState) SetThemeRules(rules []protocol.TokenColorRule) {
	e.highlighter = NewSyntaxHighlighter(rules)
}

// Highlighter returns the syntax highlighter used by the code view.
func (e *EditorState) Highlighter() *SyntaxHighlighter { return e.highlighter }

// Path returns the workspace path the editor is showing.
func (e *EditorState) Path() string { return e.path }

// LineCount returns the number of source lines in the code buffer.
func (e *EditorState) LineCount() int { return len(e.lines) }

// RowCount returns the number of rows in the active view.
func (e *EditorState) RowCount() int {
	if e.mode == EditorModeDiff {
		return len(e.rows)
	}
	return len(e.lines)
}

// SetViewport sets the viewport height in pixels and reclamps the scroll offset.
func (e *EditorState) SetViewport(height int) {
	if height < 0 {
		height = 0
	}
	e.viewportHeight = height
	e.ScrollTo(e.scrollTop)
}

// ViewportHeight returns the viewport height in pixels.
func (e *EditorState) ViewportHeight() int { return e.viewportHeight }

// LineHeight returns the rendered row height in pixels.
func (e *EditorState) LineHeight() int { return e.lineHeight }

// Visible returns the virtualised window for the current scroll offset.
func (e *EditorState) Visible() VisibleLines {
	return ComputeVisibleLines(e.RowCount(), e.scrollTop, e.viewportHeight, e.lineHeight)
}

// ScrollTo clamps offset into the reachable scroll range and returns the
// resulting visible window.
func (e *EditorState) ScrollTo(offset int) VisibleLines {
	e.scrollTop = offset
	window := e.Visible()
	e.scrollTop = window.Start*e.lineHeight + window.Offset
	return window
}

// ScrollBy moves the scroll offset by delta pixels and returns the visible
// window.
func (e *EditorState) ScrollBy(delta int) VisibleLines {
	return e.ScrollTo(e.scrollTop + delta)
}

// VisibleCodeLines returns the highlighted lines inside the visible window. It
// returns nil when the editor is not in code mode or the document is empty.
func (e *EditorState) VisibleCodeLines() []CodeLine {
	if e.mode != EditorModeCode || len(e.lines) == 0 {
		return nil
	}
	window := e.Visible()
	if window.Count == 0 {
		return nil
	}
	out := make([]CodeLine, 0, window.Count)
	for i := window.Start; i < window.End; i++ {
		text := e.lines[i]
		out = append(out, CodeLine{
			Number: i + 1,
			Text:   text,
			Spans:  e.highlighter.HighlightLine(text),
		})
	}
	return out
}

// VisibleDiffRows returns the diff rows inside the visible window. It returns
// nil when the editor is not in diff mode or the diff is empty.
func (e *EditorState) VisibleDiffRows() []DiffRow {
	if e.mode != EditorModeDiff || len(e.rows) == 0 {
		return nil
	}
	window := e.Visible()
	if window.Count == 0 {
		return nil
	}
	out := make([]DiffRow, 0, window.Count)
	out = append(out, e.rows[window.Start:window.End]...)
	return out
}

// splitLines splits document text into lines, tolerating CRLF endings and a
// trailing newline. Empty content has no lines.
func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	return strings.Split(normalized, "\n")
}
