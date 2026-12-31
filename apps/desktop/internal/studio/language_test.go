package studio

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// tokenSpan is one token of a line: the text it covers and the kind the theme
// colors it as.
type tokenSpan struct {
	text string
	kind editor.TokenKind
}

// tokenizeLines tokenizes src in lang, carrying the state from line to line
// the way the editor paints a buffer.
func tokenizeLines(t *testing.T, lang *editor.Language, src string) [][]tokenSpan {
	t.Helper()
	if lang == nil || lang.Tokenizer == nil {
		t.Fatal("language has no tokenizer")
	}
	lines := strings.Split(src, "\n")
	tokens := make([]editor.Token, 0, 16)
	out := make([][]tokenSpan, 0, len(lines))
	var state uint64
	for _, line := range lines {
		tokens, state = lang.Tokenizer.Tokenize(line, state, tokens[:0])
		spans := make([]tokenSpan, 0, len(tokens))
		start := 0
		for _, token := range tokens {
			spans = append(spans, tokenSpan{text: line[start:token.End], kind: token.Kind})
			start = token.End
		}
		out = append(out, spans)
	}
	return out
}

// visibleSpans drops the tokens of plain text: the spaces between tokens, and
// what the grammar gives no meaning, are not tokens a theme colors.
func visibleSpans(spans []tokenSpan) []tokenSpan {
	out := make([]tokenSpan, 0, len(spans))
	for _, span := range spans {
		if span.kind != editor.TokenText {
			out = append(out, span)
		}
	}
	return out
}

// kindName names a token kind as the tests spell it.
func kindName(kind editor.TokenKind) string {
	names := map[editor.TokenKind]string{
		editor.TokenKeyword:     "keyword",
		editor.TokenType:        "type",
		editor.TokenFunction:    "function",
		editor.TokenVariable:    "variable",
		editor.TokenProperty:    "property",
		editor.TokenConstant:    "constant",
		editor.TokenNumber:      "number",
		editor.TokenString:      "string",
		editor.TokenEscape:      "escape",
		editor.TokenComment:     "comment",
		editor.TokenOperator:    "operator",
		editor.TokenPunctuation: "punctuation",
		editor.TokenMeta:        "meta",
	}
	if name, ok := names[kind]; ok {
		return name
	}
	return fmt.Sprintf("kind(%d)", kind)
}

// spansText writes spans out as kind:text pairs.
func spansText(spans []tokenSpan) string {
	parts := make([]string, 0, len(spans))
	for _, span := range spans {
		parts = append(parts, fmt.Sprintf("%s:%q", kindName(span.kind), span.text))
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// TestBloodLanguageHighlights checks the tokens the editor paints Blood with
// against the grammar Blood's editors describe: its comments, its strings and
// their escapes and interpolations, its attributes, its raw identifiers, and
// the names the grammar gives a meaning to.
func TestBloodLanguageHighlights(t *testing.T) {
	lang := bloodLanguage()
	if lang == nil {
		t.Fatal("studio registers no Blood language")
	}
	if lang.Name != "Blood" {
		t.Fatalf("language name = %q, want Blood", lang.Name)
	}
	if got := lang.Extensions; len(got) != 1 || got[0] != ".blood" {
		t.Fatalf("language extensions = %v, want [.blood]", got)
	}
	cases := []struct {
		name   string
		source string
		want   [][]tokenSpan
	}{
		{
			name:   "comments",
			source: "// note\n/// doc",
			want: [][]tokenSpan{
				{{"// note", editor.TokenComment}},
				{{"/// doc", editor.TokenComment}},
			},
		},
		{
			// Blood has no /* */ comment: a slash is an operator.
			name:   "no block comment",
			source: "/* not a comment */",
			want: [][]tokenSpan{
				{{"/*", editor.TokenOperator}, {"not", editor.TokenVariable}, {"a", editor.TokenVariable}, {"comment", editor.TokenVariable}, {"*/", editor.TokenOperator}},
			},
		},
		{
			name:   "shebang",
			source: "#!/usr/bin/env blood\nfn main() {}",
			want: [][]tokenSpan{
				{{"#!/usr/bin/env blood", editor.TokenComment}},
				{{"fn", editor.TokenKeyword}, {"main", editor.TokenFunction}, {"()", editor.TokenPunctuation}, {"{}", editor.TokenPunctuation}},
			},
		},
		{
			name:   "string escapes",
			source: `let s = "a\tb\"c"`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`"a`, editor.TokenString}, {`\t`, editor.TokenEscape}, {"b", editor.TokenString}, {`\"`, editor.TokenEscape}, {`c"`, editor.TokenString}},
			},
		},
		{
			name:   "interpolation",
			source: `let s = "hi $name and ${count + 1}!"`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`"hi `, editor.TokenString}, {"$name", editor.TokenVariable}, {" and ", editor.TokenString}, {"${", editor.TokenEscape}, {"count", editor.TokenVariable}, {"+", editor.TokenOperator}, {"1", editor.TokenNumber}, {"}", editor.TokenEscape}, {`!"`, editor.TokenString}},
			},
		},
		{
			// $$ is one dollar sign, and never opens an interpolation.
			name:   "escaped dollar",
			source: `let s = "cost: $$5"`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`"cost: $$5"`, editor.TokenString}},
			},
		},
		{
			name:   "raw string over lines",
			source: "let s = r\"first\nsecond\"",
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`r"first`, editor.TokenString}},
				{{"second\"", editor.TokenString}},
			},
		},
		{
			name:   "raw string with a hash",
			source: `let s = r#"a "quoted" b"#`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`r#"a "quoted" b"#`, editor.TokenString}},
			},
		},
		{
			name:   "block string",
			source: "let s = \"\"\"\nfirst line\n\"\"\"",
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`"""`, editor.TokenString}},
				{{"first line", editor.TokenString}},
				{{"\"\"\"", editor.TokenString}},
			},
		},
		{
			name:   "block string escapes",
			source: "let s = \"\"\"\nfirst \\n line\n\"\"\"",
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"s", editor.TokenVariable}, {"=", editor.TokenOperator}, {`"""`, editor.TokenString}},
				{{"first ", editor.TokenString}, {`\n`, editor.TokenEscape}, {" line", editor.TokenString}},
				{{"\"\"\"", editor.TokenString}},
			},
		},
		{
			// r#fn is one name, and never the keyword it spells.
			name:   "raw identifier",
			source: `r#fn main() {}`,
			want: [][]tokenSpan{
				{{"r#fn", editor.TokenVariable}, {"main", editor.TokenFunction}, {"()", editor.TokenPunctuation}, {"{}", editor.TokenPunctuation}},
			},
		},
		{
			name:   "attributes",
			source: "@derive\n@#inline\n@a.b(1)",
			want: [][]tokenSpan{
				{{"@derive", editor.TokenMeta}},
				{{"@#inline", editor.TokenMeta}},
				{{"@a.b", editor.TokenMeta}, {"(", editor.TokenPunctuation}, {"1", editor.TokenNumber}, {")", editor.TokenPunctuation}},
			},
		},
		{
			name:   "byte and C strings",
			source: "let b = b\"bytes\"\nlet c = c\"cstring\"",
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"b", editor.TokenVariable}, {"=", editor.TokenOperator}, {`b"bytes"`, editor.TokenString}},
				{{"let", editor.TokenKeyword}, {"c", editor.TokenVariable}, {"=", editor.TokenOperator}, {`c"cstring"`, editor.TokenString}},
			},
		},
		{
			name:   "character",
			source: `let ch = 'a'`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"ch", editor.TokenVariable}, {"=", editor.TokenOperator}, {"'a'", editor.TokenString}},
			},
		},
		{
			name:   "types",
			source: `let p: Point = Point{}`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"p", editor.TokenVariable}, {":", editor.TokenOperator}, {"Point", editor.TokenType}, {"=", editor.TokenOperator}, {"Point", editor.TokenType}, {"{}", editor.TokenPunctuation}},
			},
		},
		{
			name:   "scalar types and constants",
			source: `let x: u8 = 1; let ok = true;`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"x", editor.TokenVariable}, {":", editor.TokenOperator}, {"u8", editor.TokenType}, {"=", editor.TokenOperator}, {"1", editor.TokenNumber}, {";", editor.TokenPunctuation}, {"let", editor.TokenKeyword}, {"ok", editor.TokenVariable}, {"=", editor.TokenOperator}, {"true", editor.TokenConstant}, {";", editor.TokenPunctuation}},
			},
		},
		{
			name:   "self and Self",
			source: `let me = self; let brand = Self`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"me", editor.TokenVariable}, {"=", editor.TokenOperator}, {"self", editor.TokenConstant}, {";", editor.TokenPunctuation}, {"let", editor.TokenKeyword}, {"brand", editor.TokenVariable}, {"=", editor.TokenOperator}, {"Self", editor.TokenConstant}},
			},
		},
		{
			name:   "property",
			source: `let x = point.x`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"x", editor.TokenVariable}, {"=", editor.TokenOperator}, {"point", editor.TokenVariable}, {".", editor.TokenPunctuation}, {"x", editor.TokenProperty}},
			},
		},
		{
			name:   "method call",
			source: `point.take(x)`,
			want: [][]tokenSpan{
				{{"point", editor.TokenVariable}, {".", editor.TokenPunctuation}, {"take", editor.TokenFunction}, {"(", editor.TokenPunctuation}, {"x", editor.TokenVariable}, {")", editor.TokenPunctuation}},
			},
		},
		{
			name:   "control word before a bracket",
			source: `if (x) {}`,
			want: [][]tokenSpan{
				{{"if", editor.TokenKeyword}, {"(", editor.TokenPunctuation}, {"x", editor.TokenVariable}, {")", editor.TokenPunctuation}, {"{}", editor.TokenPunctuation}},
			},
		},
		{
			name:   "numbers",
			source: `let n = 0xff + 1_000 + 1.5e-3 + 42u8`,
			want: [][]tokenSpan{
				{{"let", editor.TokenKeyword}, {"n", editor.TokenVariable}, {"=", editor.TokenOperator}, {"0xff", editor.TokenNumber}, {"+", editor.TokenOperator}, {"1_000", editor.TokenNumber}, {"+", editor.TokenOperator}, {"1.5e-3", editor.TokenNumber}, {"+", editor.TokenOperator}, {"42u8", editor.TokenNumber}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tokenizeLines(t, lang, tc.source)
			if len(got) != len(tc.want) {
				t.Fatalf("source %q has tokens on %d lines, want %d", tc.source, len(got), len(tc.want))
			}
			for i, want := range tc.want {
				if text, wantText := spansText(visibleSpans(got[i])), spansText(want); text != wantText {
					t.Errorf("source %q line %d tokens = %s, want %s", tc.source, i, text, wantText)
				}
			}
		})
	}
}

// TestBloodLanguageInViews checks that Studio shows Blood in the file view,
// the diff viewer and a ```blood fence of the conversation, and that every
// other language resolves exactly as MyGo resolves it.
func TestBloodLanguageInViews(t *testing.T) {
	blood := bloodLanguage()
	buffers := newDeckBuffers(Demo{
		Contents: map[string]string{
			"src/main.blood": "fn main() {}\n",
		},
		DiffPath: "src/main.blood",
		DiffOld:  "let s = \"a\"\n",
		DiffNew:  "let s = \"b\"\n",
	})
	if got := buffers.codeState("src/main.blood", nil).Buffer.Language(); got != blood {
		t.Errorf("file view language = %v, want Blood", got)
	}
	diff := buffers.diffState("", nil)
	if diff.Old.Language() != blood || diff.New.Language() != blood {
		t.Errorf("diff viewer languages = %v and %v, want Blood", diff.Old.Language(), diff.New.Language())
	}
	if got := codeBuffer("fn main() {}", "blood").Language(); got != blood {
		t.Errorf("```blood fence language = %v, want Blood", got)
	}
	if got := languageForFence(" blood "); got != blood {
		t.Errorf("languageForFence(\" blood \") = %v, want Blood", got)
	}
	if got := codeBuffer("fn main() {}", "go").Language(); got != editor.LanguageNamed("go") {
		t.Errorf("```go fence language = %v, want the Go MyGo ships", got)
	}
	for _, name := range []string{"src/main.go", "src/app.ts", "src/lib.rs", "README.md", "data.json", "style.css", "Makefile", "notes.txt"} {
		if got, want := languageForPath(name), editor.LanguageFor(name); got != want {
			t.Errorf("languageForPath(%q) = %v, want %v", name, got, want)
		}
	}
	for _, name := range []string{"go", "rust", "json", "c++", "nonsense"} {
		if got, want := languageNamed(name), editor.LanguageNamed(name); got != want {
			t.Errorf("languageNamed(%q) = %v, want %v", name, got, want)
		}
		want := editor.LanguageNamed(name)
		if want == nil {
			want = editor.LanguageFor("file." + name)
		}
		if got := languageForFence(name); got != want {
			t.Errorf("languageForFence(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestLanguagePacksTranslateAvatarAndAttachmentText proves the profile avatar
// settings and the attachment notices read in every built-in language: each
// phrase the avatar section and the composer's attachment notice show has a
// translation of its own, and the avatar section paints in the language the
// window is set to.
func TestLanguagePacksTranslateAvatarAndAttachmentText(t *testing.T) {
	keys := []string{
		"Profile",
		"Your avatar",
		"Shown beside every message you send.",
		"Choose avatar",
		"Reset to default",
		"The picture could not be picked: %s",
		"This window keeps its settings in memory, so it has nowhere to keep an avatar.",
		"The avatar could not be removed: %s",
		"The attachments are still being prepared.",
	}
	for _, locale := range []i18n.Locale{i18n.LocaleEN, i18n.LocaleZhTW, i18n.LocaleZhCN, i18n.LocaleJA} {
		for _, key := range keys {
			if got := i18n.T(locale, key); strings.TrimSpace(got) == "" {
				t.Errorf("T(%q, %q) is empty", locale, key)
			}
		}
	}
	for _, locale := range []i18n.Locale{i18n.LocaleZhTW, i18n.LocaleZhCN, i18n.LocaleJA} {
		for _, key := range keys {
			if got := i18n.T(locale, key); got == key {
				t.Errorf("T(%q, %q) = %q, want a translation", locale, key, got)
			}
		}
	}

	model, tt := sizedWindow(t, 1280, 800)
	model.setLocale(i18n.LocaleZhTW)
	model.openSettingsPage(settingsTabAppearance)
	tt.Frame()
	press(t, tt, "Settings section Profile")
	for _, want := range []string{"個人檔案", "選擇頭像", "會顯示在你送出的每則訊息旁。"} {
		if !tt.HasText(want) {
			t.Errorf("the avatar section does not show the zh-TW text %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Choose avatar") {
		t.Error("the avatar section still shows the English button in zh-TW")
	}
	model.setLocale(i18n.LocaleJA)
	tt.Frame()
	if !tt.HasText("アバターを選択") {
		t.Errorf("the avatar section does not show the Japanese button: %q", tt.Texts())
	}
}
