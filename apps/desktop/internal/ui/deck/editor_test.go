package deck

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestEditorModeSwitching(t *testing.T) {
	state := NewEditorState()
	if got := state.Mode(); got != EditorModeCode {
		t.Fatalf("new editor mode = %q, want %q", got, EditorModeCode)
	}
	state.SetContent("main.go", "package main\n\nfunc main() {}\n")
	if got := state.LineCount(); got != 3 {
		t.Fatalf("line count = %d, want 3", got)
	}
	if got := state.RowCount(); got != 3 {
		t.Fatalf("code row count = %d, want 3", got)
	}

	if err := state.SetMode(EditorModeDiff); err != nil {
		t.Fatalf("SetMode(diff) error = %v", err)
	}
	if got := state.Mode(); got != EditorModeDiff {
		t.Fatalf("mode = %q, want %q", got, EditorModeDiff)
	}
	if got := state.RowCount(); got != 0 {
		t.Fatalf("diff row count without a loaded diff = %d, want 0", got)
	}

	if err := state.SetMode(EditorModeCode); err != nil {
		t.Fatalf("SetMode(code) error = %v", err)
	}
	if got := state.RowCount(); got != 3 {
		t.Fatalf("code row count after switching back = %d, want 3", got)
	}
}

func TestEditorModeRejectsUnknownMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode EditorMode
	}{
		{name: "empty", mode: EditorMode("")},
		{name: "unknown", mode: EditorMode("graph")},
		{name: "wrong case", mode: EditorMode("Code")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewEditorState()
			err := state.SetMode(tc.mode)
			if !errors.Is(err, ErrUnknownEditorMode) {
				t.Fatalf("SetMode(%q) error = %v, want %v", tc.mode, err, ErrUnknownEditorMode)
			}
			if state.Mode() != EditorModeCode {
				t.Fatalf("mode changed to %q after a rejected switch", state.Mode())
			}
		})
	}
}

// sampleUnifiedDiff is the fixture shared by the diff layout tests.
func sampleUnifiedDiff() string {
	return strings.Join([]string{
		"diff --git a/main.go b/main.go",
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -1,3 +1,4 @@",
		" package main",
		"-func old() {}",
		"+func fresh() {}",
		"+func extra() {}",
		" // tail",
	}, "\n")
}

func TestParseUnifiedDiff(t *testing.T) {
	lines := ParseUnifiedDiff(sampleUnifiedDiff())
	want := []DiffLine{
		{Kind: DiffLineMeta, Text: "diff --git a/main.go b/main.go"},
		{Kind: DiffLineMeta, Text: "--- a/main.go"},
		{Kind: DiffLineMeta, Text: "+++ b/main.go"},
		{Kind: DiffLineHunk, Text: "@@ -1,3 +1,4 @@"},
		{Kind: DiffLineContext, OldLineNo: 1, NewLineNo: 1, Text: "package main"},
		{Kind: DiffLineRemoved, OldLineNo: 2, Text: "func old() {}"},
		{Kind: DiffLineAdded, NewLineNo: 2, Text: "func fresh() {}"},
		{Kind: DiffLineAdded, NewLineNo: 3, Text: "func extra() {}"},
		{Kind: DiffLineContext, OldLineNo: 3, NewLineNo: 4, Text: "// tail"},
	}
	if len(lines) != len(want) {
		t.Fatalf("parsed %d lines, want %d", len(lines), len(want))
	}
	for i, line := range lines {
		if line != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, line, want[i])
		}
	}

	if got := ParseUnifiedDiff(""); got != nil {
		t.Fatalf("ParseUnifiedDiff(empty) = %+v, want nil", got)
	}
}

func TestBuildDiffRowsUnified(t *testing.T) {
	rows := BuildDiffRows(ParseUnifiedDiff(sampleUnifiedDiff()), DiffLayoutUnified)
	if len(rows) != 9 {
		t.Fatalf("unified rows = %d, want 9", len(rows))
	}
	if rows[4].Kind != DiffLineContext || rows[4].Old != (DiffCell{LineNo: 1, Text: "package main"}) {
		t.Errorf("row 4 = %+v, want context row at line 1", rows[4])
	}
	if rows[5].Kind != DiffLineRemoved || rows[5].Old != (DiffCell{LineNo: 2, Text: "func old() {}"}) {
		t.Errorf("row 5 = %+v, want removed row at line 2", rows[5])
	}
	if rows[6].Kind != DiffLineAdded || rows[6].Old != (DiffCell{LineNo: 2, Text: "func fresh() {}"}) {
		t.Errorf("row 6 = %+v, want added row at line 2", rows[6])
	}
	if rows[6].New != (DiffCell{}) {
		t.Errorf("unified row 6 has a right cell: %+v", rows[6].New)
	}
}

func TestBuildDiffRowsSplit(t *testing.T) {
	rows := BuildDiffRows(ParseUnifiedDiff(sampleUnifiedDiff()), DiffLayoutSplit)
	if len(rows) != 8 {
		t.Fatalf("split rows = %d, want 8", len(rows))
	}
	want := []DiffRow{
		{Kind: DiffLineMeta, Old: DiffCell{Text: "diff --git a/main.go b/main.go"}},
		{Kind: DiffLineMeta, Old: DiffCell{Text: "--- a/main.go"}},
		{Kind: DiffLineMeta, Old: DiffCell{Text: "+++ b/main.go"}},
		{Kind: DiffLineHunk, Old: DiffCell{Text: "@@ -1,3 +1,4 @@"}},
		{
			Kind: DiffLineContext,
			Old:  DiffCell{LineNo: 1, Text: "package main"},
			New:  DiffCell{LineNo: 1, Text: "package main"},
		},
		{
			Kind: DiffLineRemoved,
			Old:  DiffCell{LineNo: 2, Text: "func old() {}"},
			New:  DiffCell{LineNo: 2, Text: "func fresh() {}"},
		},
		{
			Kind: DiffLineAdded,
			New:  DiffCell{LineNo: 3, Text: "func extra() {}"},
		},
		{
			Kind: DiffLineContext,
			Old:  DiffCell{LineNo: 3, Text: "// tail"},
			New:  DiffCell{LineNo: 4, Text: "// tail"},
		},
	}
	for i, row := range rows {
		if row != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, row, want[i])
		}
	}
}

func TestEditorDiffLayoutSwitching(t *testing.T) {
	state := NewEditorState()
	state.LoadUnifiedDiff("main.go", sampleUnifiedDiff())
	if state.Path() != "main.go" {
		t.Fatalf("path = %q, want main.go", state.Path())
	}
	if err := state.SetMode(EditorModeDiff); err != nil {
		t.Fatalf("SetMode(diff) error = %v", err)
	}
	if got := state.DiffLayout(); got != DiffLayoutUnified {
		t.Fatalf("default diff layout = %q, want %q", got, DiffLayoutUnified)
	}
	if got := state.RowCount(); got != 9 {
		t.Fatalf("unified row count = %d, want 9", got)
	}
	if err := state.SetDiffLayout(DiffLayoutSplit); err != nil {
		t.Fatalf("SetDiffLayout(split) error = %v", err)
	}
	if got := state.RowCount(); got != 8 {
		t.Fatalf("split row count = %d, want 8", got)
	}
	state.SetViewport(200)
	rows := state.VisibleDiffRows()
	if len(rows) != 8 {
		t.Fatalf("visible diff rows = %d, want 8", len(rows))
	}
	if rows[5].New.Text != "func fresh() {}" {
		t.Errorf("split row 5 right cell = %q, want %q", rows[5].New.Text, "func fresh() {}")
	}
	if got := state.VisibleCodeLines(); got != nil {
		t.Errorf("VisibleCodeLines in diff mode = %+v, want nil", got)
	}

	for _, layout := range []DiffLayout{DiffLayout(""), DiffLayout("columns")} {
		if err := state.SetDiffLayout(layout); !errors.Is(err, ErrUnknownDiffLayout) {
			t.Errorf("SetDiffLayout(%q) error = %v, want %v", layout, err, ErrUnknownDiffLayout)
		}
	}
	if got := state.DiffLayout(); got != DiffLayoutSplit {
		t.Fatalf("diff layout changed to %q after a rejected switch", got)
	}
}

func TestEditorCodeModeHidesDiffRows(t *testing.T) {
	state := NewEditorState()
	state.SetContent("main.go", "package main")
	if got := state.VisibleDiffRows(); got != nil {
		t.Fatalf("VisibleDiffRows in code mode = %+v, want nil", got)
	}
	if got := state.VisibleCodeLines(); len(got) != 1 {
		t.Fatalf("visible code lines = %d, want 1", len(got))
	}
}

func TestEditorSetContentSplitsLines(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    int
	}{
		{name: "empty", content: "", want: 0},
		{name: "single line without newline", content: "package main", want: 1},
		{name: "trailing newline", content: "a\nb\n", want: 2},
		{name: "crlf", content: "a\r\nb\r\nc", want: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewEditorState()
			state.SetContent("file.txt", tc.content)
			if got := state.LineCount(); got != tc.want {
				t.Fatalf("line count = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSyntaxHighlighterMapsTokenColourRules(t *testing.T) {
	rules := []protocol.TokenColorRule{
		{Name: "Comment", Scope: []string{"comment"}, Foreground: "theme.comment.fg", FontStyle: "italic"},
		{Name: "Keyword", Scope: []string{"keyword"}, Foreground: "theme.keyword.fg"},
		{Name: "String", Scope: []string{"string"}, Foreground: "theme.string.fg"},
		{Name: "Number", Scope: []string{"constant.numeric"}, Foreground: "theme.number.fg"},
		{Name: "Function", Scope: []string{"entity.name.function"}, Foreground: "theme.function.fg"},
		{Name: "Type", Scope: []string{"entity.name.type"}, Foreground: "theme.type.fg"},
		{Name: "Operator", Scope: []string{"keyword.operator"}, Foreground: "theme.operator.fg", Background: "theme.operator.bg"},
	}
	highlighter := NewSyntaxHighlighter(rules)
	if got := len(highlighter.Rules()); got != len(rules) {
		t.Fatalf("accepted rules = %d, want %d", got, len(rules))
	}
	for _, tc := range []struct {
		name  string
		class TokenClass
		want  TokenStyle
	}{
		{
			name:  "comment",
			class: TokenClassComment,
			want:  TokenStyle{Class: TokenClassComment, Foreground: "theme.comment.fg", FontStyle: "italic"},
		},
		{
			name:  "keyword",
			class: TokenClassKeyword,
			want:  TokenStyle{Class: TokenClassKeyword, Foreground: "theme.keyword.fg"},
		},
		{
			name:  "string",
			class: TokenClassString,
			want:  TokenStyle{Class: TokenClassString, Foreground: "theme.string.fg"},
		},
		{
			name:  "number",
			class: TokenClassNumber,
			want:  TokenStyle{Class: TokenClassNumber, Foreground: "theme.number.fg"},
		},
		{
			name:  "function",
			class: TokenClassFunction,
			want:  TokenStyle{Class: TokenClassFunction, Foreground: "theme.function.fg"},
		},
		{
			name:  "type",
			class: TokenClassType,
			want:  TokenStyle{Class: TokenClassType, Foreground: "theme.type.fg"},
		},
		{
			name:  "operator prefers keyword.operator over keyword",
			class: TokenClassOperator,
			want: TokenStyle{
				Class:      TokenClassOperator,
				Foreground: "theme.operator.fg",
				Background: "theme.operator.bg",
			},
		},
		{
			name:  "unmatched class resolves to an empty style",
			class: TokenClassVariable,
			want:  TokenStyle{Class: TokenClassVariable},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := highlighter.StyleFor(tc.class)
			if got != tc.want {
				t.Fatalf("StyleFor(%q) = %+v, want %+v", tc.class, got, tc.want)
			}
		})
	}
}

func TestSyntaxHighlighterNestedScopeAndInvalidRules(t *testing.T) {
	highlighter := NewSyntaxHighlighter([]protocol.TokenColorRule{
		{Name: "", Scope: []string{"string"}, Foreground: "theme.dropped.fg"},
		{Name: "No scope", Scope: nil, Foreground: "theme.dropped.fg"},
		{Name: "No effect", Scope: []string{"comment"}},
		{Name: "Line comment", Scope: []string{"comment.line.double-slash"}, Foreground: "theme.comment.fg"},
	})
	if got := len(highlighter.Rules()); got != 1 {
		t.Fatalf("valid rules = %d, want 1", got)
	}
	if got := highlighter.StyleFor(TokenClassComment); got.Foreground != "theme.comment.fg" {
		t.Fatalf("nested comment scope foreground = %q, want theme.comment.fg", got.Foreground)
	}
	if got := highlighter.StyleFor(TokenClassString); !got.IsZero() {
		t.Fatalf("string style = %+v, want zero style", got)
	}
	if got := len(TokenClassValues()); got != 10 {
		t.Fatalf("token class values = %d, want 10", got)
	}
}

func TestHighlightLineSpans(t *testing.T) {
	highlighter := NewSyntaxHighlighter(nil)
	for _, tc := range []struct {
		name string
		line string
		want []Span
	}{
		{
			name: "declaration with trailing comment",
			line: "func main() { // entry",
			want: []Span{
				{Text: "func", Class: TokenClassKeyword},
				{Text: " ", Class: TokenClassPlain},
				{Text: "main", Class: TokenClassFunction},
				{Text: "(", Class: TokenClassPunctuation},
				{Text: ")", Class: TokenClassPunctuation},
				{Text: " ", Class: TokenClassPlain},
				{Text: "{", Class: TokenClassPunctuation},
				{Text: " ", Class: TokenClassPlain},
				{Text: "// entry", Class: TokenClassComment},
			},
		},
		{
			name: "comment marker inside a string stays a string",
			line: "msg := \"hello // not a comment\"",
			want: []Span{
				{Text: "msg", Class: TokenClassVariable},
				{Text: " ", Class: TokenClassPlain},
				{Text: ":=", Class: TokenClassOperator},
				{Text: " ", Class: TokenClassPlain},
				{Text: "\"hello // not a comment\"", Class: TokenClassString},
			},
		},
		{
			name: "numeric literal",
			line: "limit := 42",
			want: []Span{
				{Text: "limit", Class: TokenClassVariable},
				{Text: " ", Class: TokenClassPlain},
				{Text: ":=", Class: TokenClassOperator},
				{Text: " ", Class: TokenClassPlain},
				{Text: "42", Class: TokenClassNumber},
			},
		},
		{
			name: "type identifier",
			line: "var deck *Deck",
			want: []Span{
				{Text: "var", Class: TokenClassKeyword},
				{Text: " ", Class: TokenClassPlain},
				{Text: "deck", Class: TokenClassVariable},
				{Text: " ", Class: TokenClassPlain},
				{Text: "*", Class: TokenClassOperator},
				{Text: "Deck", Class: TokenClassType},
			},
		},
		{
			name: "hash comment",
			line: "# note",
			want: []Span{
				{Text: "# note", Class: TokenClassComment},
			},
		},
		{
			name: "empty line",
			line: "",
			want: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := highlighter.HighlightLine(tc.line)
			if len(got) != len(tc.want) {
				t.Fatalf("spans = %+v, want %+v", got, tc.want)
			}
			for i, span := range got {
				if span != tc.want[i] {
					t.Errorf("span %d = %+v, want %+v", i, span, tc.want[i])
				}
			}
		})
	}
}

func TestEditorThemeRulesDriveHighlighting(t *testing.T) {
	state := NewEditorState()
	state.SetThemeRules([]protocol.TokenColorRule{
		{Name: "Keyword", Scope: []string{"keyword"}, Foreground: "theme.keyword.fg"},
	})
	state.SetContent("main.go", "func run() {}")
	lines := state.VisibleCodeLines()
	if len(lines) != 1 {
		t.Fatalf("visible code lines = %d, want 1", len(lines))
	}
	if got := state.Highlighter().StyleFor(TokenClassKeyword).Foreground; got != "theme.keyword.fg" {
		t.Fatalf("keyword foreground = %q, want theme.keyword.fg", got)
	}
	if lines[0].Spans[0].Class != TokenClassKeyword {
		t.Fatalf("first span = %+v, want keyword", lines[0].Spans[0])
	}
}

func TestComputeVisibleLines(t *testing.T) {
	for _, tc := range []struct {
		name           string
		total          int
		scrollTop      int
		viewportHeight int
		lineHeight     int
		want           VisibleLines
	}{
		{
			name:           "top of a large file",
			total:          1000,
			scrollTop:      0,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 1000, Start: 0, End: 20, Count: 20, Offset: 0},
		},
		{
			name:           "scrolled into the middle",
			total:          1000,
			scrollTop:      4000,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 1000, Start: 200, End: 220, Count: 20, Offset: 0},
		},
		{
			name:           "partial first row",
			total:          1000,
			scrollTop:      10,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 1000, Start: 0, End: 21, Count: 21, Offset: 10},
		},
		{
			name:           "far scroll clamps to the last page",
			total:          1000,
			scrollTop:      1000000,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 1000, Start: 980, End: 1000, Count: 20, Offset: 0},
		},
		{
			name:           "negative scroll clamps to the top",
			total:          100,
			scrollTop:      -50,
			viewportHeight: 200,
			lineHeight:     20,
			want:           VisibleLines{Total: 100, Start: 0, End: 10, Count: 10, Offset: 0},
		},
		{
			name:           "document shorter than the viewport",
			total:          5,
			scrollTop:      40,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 5, Start: 0, End: 5, Count: 5, Offset: 0},
		},
		{
			name:           "empty document",
			total:          0,
			scrollTop:      0,
			viewportHeight: 400,
			lineHeight:     20,
			want:           VisibleLines{Total: 0},
		},
		{
			name:           "collapsed viewport",
			total:          100,
			scrollTop:      0,
			viewportHeight: 0,
			lineHeight:     20,
			want:           VisibleLines{Total: 100},
		},
		{
			name:           "invalid line height",
			total:          100,
			scrollTop:      0,
			viewportHeight: 400,
			lineHeight:     0,
			want:           VisibleLines{Total: 100},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeVisibleLines(tc.total, tc.scrollTop, tc.viewportHeight, tc.lineHeight)
			if got != tc.want {
				t.Fatalf("ComputeVisibleLines(%d, %d, %d, %d) = %+v, want %+v",
					tc.total, tc.scrollTop, tc.viewportHeight, tc.lineHeight, got, tc.want)
			}
		})
	}
}

func TestEditorVirtualisesLargeDocument(t *testing.T) {
	const lineCount = 1500
	lines := make([]string, 0, lineCount)
	for i := 0; i < lineCount; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i+1))
	}
	state := NewEditorState()
	state.SetContent("large.go", strings.Join(lines, "\n"))
	if got := state.LineCount(); got != lineCount {
		t.Fatalf("line count = %d, want %d", got, lineCount)
	}
	state.SetViewport(400)

	if got := state.ScrollTo(0); got.Count != 20 {
		t.Fatalf("top window count = %d, want 20", got.Count)
	}
	visible := state.VisibleCodeLines()
	if len(visible) != 20 {
		t.Fatalf("visible code lines = %d, want 20", len(visible))
	}
	if visible[0].Number != 1 || visible[0].Text != "line 1" {
		t.Errorf("first visible line = %+v, want line 1", visible[0])
	}

	window := state.ScrollTo(lineCount * state.LineHeight())
	if window.Start != lineCount-20 || window.End != lineCount {
		t.Fatalf("bottom window = %+v, want rows %d..%d", window, lineCount-20, lineCount)
	}
	visible = state.VisibleCodeLines()
	if len(visible) != 20 || visible[len(visible)-1].Number != lineCount {
		t.Fatalf("last visible line = %+v, want number %d", visible[len(visible)-1], lineCount)
	}

	for _, offset := range []int{0, 100, 1000, 12345, 999999} {
		window := state.ScrollTo(offset)
		if window.Count > 21 {
			t.Fatalf("window at offset %d materialised %d rows, want at most 21", offset, window.Count)
		}
		if got := len(state.VisibleCodeLines()); got != window.Count {
			t.Fatalf("visible code lines at offset %d = %d, want %d", offset, got, window.Count)
		}
	}

	state.ScrollBy(400)
	if got := state.Visible(); got.Offset%state.LineHeight() != 0 {
		t.Fatalf("ScrollBy left a partial row offset: %+v", got)
	}
}
