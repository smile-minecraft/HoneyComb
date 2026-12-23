package studio

import (
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

// Blood (blood-lang.org) is a systems language whose files are named .blood.
// The MyGo editor ships its own languages only - LanguageFor and
// LanguageNamed know the built-in ones - so an app describes a language of
// its own, which the editor then paints ahead of them.
//
// The rules below are Blood's grammar as the language publishes it in its
// editors (editors/textmate/blood.tmLanguage.json and
// editors/tree-sitter/queries/highlights.scm):
//
//   - // starts a comment to the end of the line and /// its doc comment.
//     Blood has no /* */ comment, and a script may open with a #! line.
//   - A string's escapes are \" \' \\ \n \r \t \0 \xNN and \u{...}, $$ is a
//     dollar sign, and $name and ${expr} are interpolations.
//   - r"..." and r#"..."# are raw strings, crossing lines, holding neither
//     escapes nor interpolations; b"..." and c"..." are byte and C strings;
//     """ opens a block string and """ closes it; 'a' is a character.
//   - The keywords are pub namespace struct enum const test prop trait impl
//     type service shareable extern default layer bundle linear dyn requires
//     ensures needs fails where let mut move view is in from catch provide
//     defer errdefer fn, the control words if else match loop while for
//     continue return break try assert fail scope fork all race race_ok
//     with_timeout, and the constants true false self Self.
//   - The scalar types u8 u16 u32 u64 usize i8 i16 i32 i64 isize f32 f64 bool
//     char str are types, and so is every name that starts capitalized.
//   - @name, @#name and @a.b are attributes, and a raw identifier as r#fn is
//     one name that is never the keyword it spells.
const (
	// bloodName is how a language name or a fence tag asks for Blood.
	bloodName = "blood"
	// bloodExtension is the extension of Blood source files.
	bloodExtension = ".blood"
)

// bloodLanguage returns the language the editor highlights .blood files
// with, built once: the rules are constants.
var bloodLanguage = sync.OnceValue(newBloodLanguage)

// newBloodLanguage describes Blood for the MyGo editor.
func newBloodLanguage() *editor.Language {
	return &editor.Language{
		Name:        "Blood",
		Extensions:  []string{bloodExtension},
		LineComment: "//",
		Brackets: []editor.BracketPair{
			{Open: "(", Close: ")"},
			{Open: "[", Close: "]"},
			{Open: "{", Close: "}"},
		},
		AutoClose: []editor.BracketPair{
			{Open: "(", Close: ")"},
			{Open: "[", Close: "]"},
			{Open: "{", Close: "}"},
			{Open: "\"", Close: "\"", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
		},
		TabSize:   4,
		Tokenizer: editor.TokenizerFunc(tokenizeBloodLine),
	}
}

// bloodWords holds the kind each name Blood's grammar gives a meaning to is
// highlighted as.
var bloodWords = func() map[string]editor.TokenKind {
	words := make(map[string]editor.TokenKind, 64)
	for _, group := range []struct {
		kind  editor.TokenKind
		words string
	}{
		{editor.TokenKeyword, "pub namespace struct enum const test prop trait impl type service shareable extern default layer bundle linear dyn requires ensures needs fails where let mut move view is in from catch provide defer errdefer fn"},
		{editor.TokenKeyword, "if else match loop while for continue return break try assert fail scope fork all race race_ok with_timeout"},
		{editor.TokenConstant, "true false self Self"},
		{editor.TokenType, "u8 u16 u32 u64 usize i8 i16 i32 i64 isize f32 f64 bool char str"},
	} {
		for _, word := range strings.Fields(group.words) {
			words[word] = group.kind
		}
	}
	return words
}()

// The state a line of Blood starts in: code, or inside one of the strings
// that cross lines.
const (
	bloodCode          uint64 = iota
	bloodBlockString          // a """ block string
	bloodRawString            // a r"..." raw string
	bloodRawHashString        // a r#"..."# raw string
)

// tokenizeBloodLine tokenizes one line of Blood, starting in the state the
// line before ended in. The language carries its own tokenizer rather than
// the editor's lexer rules, which spell a string's escapes as one character
// and cannot read Blood's $$ as a dollar sign. editor.TokenizerFunc is
// MyGo's way for a language its rules leave out.
func tokenizeBloodLine(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	t := bloodTokens{line: line, tokens: tokens, state: state}
	if state == bloodCode && strings.HasPrefix(line, "#!") {
		// A script may open with a shebang, which Blood has no # comment to
		// end the line with.
		t.add(len(line), editor.TokenComment)
		return t.tokens, bloodCode
	}
	t.code(0, false)
	t.fill(len(line))
	return t.tokens, t.state
}

// bloodTokens collects the tokens of one line, in order, from where the
// token before ended.
type bloodTokens struct {
	line   string
	tokens []editor.Token
	pos    int    // where the token before ended
	state  uint64 // what the line ends in
}

// add appends a token of kind ending at end, and nothing when the token
// before still ends there.
func (t *bloodTokens) add(end int, kind editor.TokenKind) {
	if end <= t.pos {
		return
	}
	// Tokens of one kind side by side are one token, as the editor's own
	// lexer gives them.
	if n := len(t.tokens); n > 0 && t.tokens[n-1].Kind == kind {
		t.tokens[n-1].End = end
	} else {
		t.tokens = append(t.tokens, editor.Token{End: end, Kind: kind})
	}
	t.pos = end
}

// fill appends the text between the token before and start as plain text.
func (t *bloodTokens) fill(start int) {
	if start > t.pos {
		t.add(start, editor.TokenText)
	}
}

// code lexes Blood code from i to the end of the line, or, inside the
// expression of a ${...} interpolation, to the } that closes it, which the
// caller adds. It reports where it stopped.
func (t *bloodTokens) code(i int, interp bool) int {
	line := t.line
	depth := 0
	for i < len(line) {
		if t.state != bloodCode {
			i = t.closeString(i)
			continue
		}
		c := line[i]
		switch {
		case isBloodSpace(c):
			i++
		case strings.HasPrefix(line[i:], "//"):
			t.fill(i)
			t.add(len(line), editor.TokenComment)
			return len(line)
		case c == '}' && interp && depth == 0:
			return i
		case c == '{' || c == '}':
			if c == '{' {
				if interp {
					depth++
				}
			} else if depth > 0 {
				depth--
			}
			t.fill(i)
			t.add(i+1, editor.TokenPunctuation)
			i++
		case strings.HasPrefix(line[i:], "\"\"\""):
			// A block string opens on the """ that ends its line, and closes
			// on the """ that starts another.
			t.fill(i)
			t.add(i+3, editor.TokenString)
			t.state = bloodBlockString
			i = t.closeString(i + 3)
		case c == '"':
			i = t.quotedString(i, true)
		case c == '\'':
			i = t.charLiteral(i)
		case c == '@':
			i = t.attribute(i)
		case c >= '0' && c <= '9':
			i = t.number(i)
		case isBloodIdentStart(c):
			i = t.word(i)
		case isBloodOperator(c):
			i = t.operator(i)
		case isBloodPunctuation(c):
			t.fill(i)
			t.add(i+1, editor.TokenPunctuation)
			i++
		default:
			i++
		}
	}
	return i
}

// word lexes the name at i, a raw identifier as r#fn, or the string a prefix
// as r, b or c opens.
func (t *bloodTokens) word(i int) int {
	line := t.line
	rest := line[i:]
	switch {
	case strings.HasPrefix(rest, "r#\""):
		// A raw string with a hash: r#" opens it and "# closes it, over
		// lines, with neither escapes nor interpolations.
		t.fill(i)
		t.add(i+3, editor.TokenString)
		t.state = bloodRawHashString
		return t.closeString(i + 3)
	case strings.HasPrefix(rest, "r\""):
		t.fill(i)
		t.add(i+2, editor.TokenString)
		t.state = bloodRawString
		return t.closeString(i + 2)
	case strings.HasPrefix(rest, "b\""), strings.HasPrefix(rest, "c\""):
		// Byte and C strings: escapes, and no interpolation.
		t.fill(i)
		t.add(i+2, editor.TokenString)
		return t.quotedBody(i+2, false)
	case strings.HasPrefix(rest, "r#"):
		// A raw identifier: one name, never the keyword it spells.
		j := i + 2
		for j < len(line) && isBloodIdentByte(line[j]) {
			j++
		}
		t.fill(i)
		t.add(j, editor.TokenVariable)
		return j
	}
	word := rest[:bloodWordEnd(line, i)-i]
	kind := editor.TokenVariable
	switch {
	case !t.afterDot(i) && bloodWords[word] != 0:
		kind = bloodWords[word]
	case word[0] >= 'A' && word[0] <= 'Z':
		kind = editor.TokenType
	case bloodCall(line, i+len(word)):
		kind = editor.TokenFunction
	case t.afterDot(i):
		kind = editor.TokenProperty
	}
	t.fill(i)
	t.add(i+len(word), kind)
	return i + len(word)
}

// bloodWordEnd reports where the name starting at i ends.
func bloodWordEnd(line string, i int) int {
	j := i
	for j < len(line) && isBloodIdentByte(line[j]) {
		j++
	}
	return j
}

// afterDot reports whether the name at i follows a . with no space between,
// as a field or a method name does.
func (t *bloodTokens) afterDot(i int) bool {
	n := len(t.tokens)
	if i == 0 || n == 0 || t.line[i-1] != '.' {
		return false
	}
	return t.tokens[n-1].End == i && t.tokens[n-1].Kind == editor.TokenPunctuation
}

// bloodCall reports whether the name ending at j is called: whether a ( comes
// after it, spaces between.
func bloodCall(line string, j int) bool {
	for j < len(line) && isBloodSpace(line[j]) {
		j++
	}
	return j < len(line) && line[j] == '('
}

// quotedString lexes a "..." string from its opening quote at i.
func (t *bloodTokens) quotedString(i int, interp bool) int {
	t.fill(i)
	t.add(i+1, editor.TokenString)
	return t.quotedBody(i+1, interp)
}

// quotedBody lexes the text of a string from the byte after its opening
// quote at i: its escapes, its $$ dollar sign and, when interp, its $name and
// ${...} interpolations. A quoted string ends with its line.
func (t *bloodTokens) quotedBody(i int, interp bool) int {
	line := t.line
	j := i
	for j < len(line) {
		switch c := line[j]; {
		case c == '\\':
			t.add(j, editor.TokenString)
			e := bloodEscapeEnd(line, j)
			t.add(e, editor.TokenEscape)
			j = e
		case c == '"':
			t.add(j+1, editor.TokenString)
			return j + 1
		case c == '$' && j+1 < len(line) && line[j+1] == '$':
			// $$ is a dollar sign, not an interpolation.
			j += 2
		case interp && c == '$' && j+1 < len(line) && line[j+1] == '{':
			t.add(j, editor.TokenString)
			t.add(j+2, editor.TokenEscape)
			j = t.interpolation(j + 2)
		case interp && c == '$' && j+1 < len(line) && isBloodIdentStart(line[j+1]):
			e := j + 1
			for e < len(line) && isBloodIdentByte(line[e]) {
				e++
			}
			t.add(j, editor.TokenString)
			t.add(e, editor.TokenVariable)
			j = e
		default:
			j++
		}
	}
	t.add(len(line), editor.TokenString)
	return len(line)
}

// interpolation lexes the expression of a ${...} interpolation from i to the
// } that closes it, which it adds, and reports where it ends.
func (t *bloodTokens) interpolation(i int) int {
	end := t.code(i, true)
	if end < len(t.line) && t.line[end] == '}' {
		t.fill(end)
		t.add(end+1, editor.TokenEscape)
		return end + 1
	}
	return end
}

// charLiteral lexes a character literal as 'a' from its opening quote at i.
func (t *bloodTokens) charLiteral(i int) int {
	line := t.line
	t.fill(i)
	t.add(i+1, editor.TokenString)
	j := i + 1
	for j < len(line) {
		switch line[j] {
		case '\\':
			t.add(j, editor.TokenString)
			e := bloodEscapeEnd(line, j)
			t.add(e, editor.TokenEscape)
			j = e
		case '\'':
			t.add(j+1, editor.TokenString)
			return j + 1
		default:
			j++
		}
	}
	t.add(len(line), editor.TokenString)
	return len(line)
}

// attribute lexes an attribute at i: @name, @#name, or a path as @a.b, whose
// argument list follows as code.
func (t *bloodTokens) attribute(i int) int {
	line := t.line
	j := i + 1
	if j < len(line) && line[j] == '#' {
		j++
	}
	for j < len(line) && (isBloodIdentByte(line[j]) || line[j] == '.') {
		j++
	}
	t.fill(i)
	if j == i+1 {
		t.add(j, editor.TokenOperator)
		return j
	}
	t.add(j, editor.TokenMeta)
	return j
}

// number lexes a numeric literal from i: 42, 1_000, 0xff, 0b1010, 0o17, 1.5e-3,
// and the type suffix of one, as 42u8 or 3.0f32.
func (t *bloodTokens) number(i int) int {
	line := t.line
	j := i
	if line[j] == '0' && j+1 < len(line) && strings.IndexByte("xXbBoO", line[j+1]) >= 0 {
		j += 2
		for j < len(line) && (isBloodHexDigit(line[j]) || line[j] == '_') {
			j++
		}
	} else {
		for j < len(line) && (isBloodDecDigit(line[j]) || line[j] == '_') {
			j++
		}
		if j+1 < len(line) && line[j] == '.' && isBloodDecDigit(line[j+1]) {
			j++
			for j < len(line) && (isBloodDecDigit(line[j]) || line[j] == '_') {
				j++
			}
		}
		if j < len(line) && (line[j] == 'e' || line[j] == 'E') {
			k := j + 1
			if k < len(line) && (line[k] == '+' || line[k] == '-') {
				k++
			}
			if k < len(line) && isBloodDecDigit(line[k]) {
				for j = k; j < len(line) && isBloodDecDigit(line[j]); j++ {
				}
			}
		}
	}
	for j < len(line) && isBloodIdentByte(line[j]) {
		j++
	}
	t.fill(i)
	t.add(j, editor.TokenNumber)
	return j
}

// operator lexes one operator from i: a run of operator characters, as -> or
// ==.
func (t *bloodTokens) operator(i int) int {
	line := t.line
	j := i
	for j < len(line) && isBloodOperator(line[j]) {
		j++
	}
	t.fill(i)
	t.add(j, editor.TokenOperator)
	return j
}

// closeString appends the text of the string the line is inside, from i, to
// the delimiter that closes it, or to the end of the line it goes on over.
func (t *bloodTokens) closeString(i int) int {
	line := t.line
	if t.state == bloodBlockString {
		for j := i; j < len(line); {
			if line[j] == '\\' {
				t.add(j, editor.TokenString)
				e := bloodEscapeEnd(line, j)
				t.add(e, editor.TokenEscape)
				j = e
				continue
			}
			if strings.HasPrefix(line[j:], "\"\"\"") {
				t.add(j+3, editor.TokenString)
				t.state = bloodCode
				return j + 3
			}
			j++
		}
		t.add(len(line), editor.TokenString)
		return len(line)
	}
	close := "\""
	if t.state == bloodRawHashString {
		close = "\"#"
	}
	if end := strings.Index(line[i:], close); end >= 0 {
		t.add(i+end+len(close), editor.TokenString)
		t.state = bloodCode
		return i + end + len(close)
	}
	t.add(len(line), editor.TokenString)
	return len(line)
}

// bloodEscapeEnd reports where the escape at i ends: the \\ and what it
// escapes, which is two hexadecimal digits after x and a brace after u.
func bloodEscapeEnd(line string, i int) int {
	if i+1 >= len(line) {
		return len(line)
	}
	switch line[i+1] {
	case 'u':
		if i+2 < len(line) && line[i+2] == '{' {
			if end := strings.IndexByte(line[i+3:], '}'); end >= 0 {
				return i + 3 + end + 1
			}
		}
	case 'x':
		if i+3 < len(line) && isBloodHexDigit(line[i+2]) && isBloodHexDigit(line[i+3]) {
			return i + 4
		}
	}
	if line[i+1] >= utf8.RuneSelf {
		_, size := utf8.DecodeRuneInString(line[i+1:])
		return i + 1 + size
	}
	return i + 2
}

// languageForPath returns the language the editor shows a file in: the
// languages HoneyComb adds itself, which MyGo's LanguageFor does not know,
// before the ones MyGo ships.
func languageForPath(name string) *editor.Language {
	if isBloodPath(name) {
		return bloodLanguage()
	}
	if lang := moreLanguageForPath(name); lang != nil {
		return lang
	}
	return editor.LanguageFor(name)
}

// languageForText returns the language the editor shows a file in, by its
// name or, where the name alone can't tell, by the text it holds: the #! line
// of a script, and a .v file that is the V language rather than Verilog. The
// languages MyGo ships read the text themselves, as languageForText of MyGo's
// does.
func languageForText(name, text string) *editor.Language {
	if lang := moreLanguageForText(name, text); lang != nil {
		return lang
	}
	if lang := languageForPath(name); lang != nil {
		return lang
	}
	return editor.LanguageForText(name, text)
}

// languageNamed returns the language a language name or a fence tag asks
// for, as "go" or "blood": first the languages HoneyComb adds, then the
// ones MyGo ships.
func languageNamed(name string) *editor.Language {
	if strings.EqualFold(strings.TrimSpace(name), bloodName) {
		return bloodLanguage()
	}
	if lang := moreLanguageNamed(name); lang != nil {
		return lang
	}
	return editor.LanguageNamed(name)
}

// languageForFence returns the language of a fenced code block: by the tag
// it carries, else by the extension that tag spells, as a c++ fence does.
func languageForFence(tag string) *editor.Language {
	if lang := languageNamed(tag); lang != nil {
		return lang
	}
	return editor.LanguageFor("file." + tag)
}

// codeBuffer returns a code buffer of text in the language tag names, which
// the Markdown code blocks and the conversation's code cards both draw.
func codeBuffer(text, tag string) *editor.Buffer {
	buf := editor.NewBuffer(text)
	if tag != "" {
		if lang := languageForFence(tag); lang != nil {
			buf.SetLanguage(lang)
		}
	}
	return buf
}

// isBloodPath reports whether name is the path of a Blood source file.
func isBloodPath(name string) bool {
	return strings.EqualFold(path.Ext(name), bloodExtension)
}

// isBloodSpace reports whether c separates tokens.
func isBloodSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r'
}

// isBloodIdentStart reports whether c starts a name.
func isBloodIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// isBloodIdentByte reports whether c may be part of a name.
func isBloodIdentByte(c byte) bool {
	return isBloodIdentStart(c) || isBloodDecDigit(c)
}

// isBloodDecDigit reports whether c is a decimal digit.
func isBloodDecDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// isBloodHexDigit reports whether c is a hexadecimal digit.
func isBloodHexDigit(c byte) bool {
	return isBloodDecDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// isBloodOperator reports whether c is one of the characters an operator is
// spelled with.
func isBloodOperator(c byte) bool {
	return strings.IndexByte("+-*/%=<>!&|^~?:@", c) >= 0
}

// isBloodPunctuation reports whether c is punctuation of the grammar rather
// than part of an operator.
func isBloodPunctuation(c byte) bool {
	return strings.IndexByte("()[]{},;.", c) >= 0
}
