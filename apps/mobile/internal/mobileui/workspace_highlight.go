package mobileui

import (
	"path"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

type codeTokenClass uint8

const (
	codeTokenPlain codeTokenClass = iota
	codeTokenComment
	codeTokenKeyword
	codeTokenString
	codeTokenNumber
	codeTokenFunction
	codeTokenType
	codeTokenKey
	codeTokenOperator
	codeTokenPunctuation
)

type codeSpan struct {
	text  string
	class codeTokenClass
}

type codeLang uint8

const (
	codeLangPlain codeLang = iota
	codeLangCode
	codeLangHashCode
	codeLangJSON
	codeLangConfig
	codeLangMarkdown
	codeLangMarkup
)

func codeLangForPath(filePath string) codeLang {
	base := strings.ToLower(path.Base(filePath))
	switch base {
	case "makefile", "dockerfile", "justfile", "gemfile", "rakefile":
		return codeLangHashCode
	case "go.mod":
		return codeLangConfig
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".rs",
		".c", ".h", ".cc", ".cpp", ".hpp", ".java", ".kt", ".swift",
		".cs", ".php", ".css", ".scss", ".less", ".proto", ".zig":
		return codeLangCode
	case ".py", ".rb", ".sh", ".bash", ".zsh", ".fish", ".pl", ".r":
		return codeLangHashCode
	case ".json", ".jsonc":
		return codeLangJSON
	case ".yaml", ".yml", ".toml", ".ini", ".conf", ".cfg", ".env":
		return codeLangConfig
	case ".md", ".markdown", ".mdx":
		return codeLangMarkdown
	case ".html", ".htm", ".xml", ".svg", ".xhtml":
		return codeLangMarkup
	default:
		return codeLangPlain
	}
}

func highlightCodeLines(filePath string, lines []string) [][]codeSpan {
	lang := codeLangForPath(filePath)
	out := make([][]codeSpan, len(lines))
	var inBlockComment, inBacktick, inFence bool
	for i, line := range lines {
		switch lang {
		case codeLangCode:
			out[i] = lexCodeLine(line, false, &inBlockComment, &inBacktick)
		case codeLangHashCode:
			out[i] = lexCodeLine(line, true, &inBlockComment, &inBacktick)
		case codeLangJSON:
			out[i] = lexJSONLine(line)
		case codeLangConfig:
			out[i] = lexConfigLine(line)
		case codeLangMarkdown:
			out[i] = lexMarkdownLine(line, &inFence)
		case codeLangMarkup:
			out[i] = lexMarkupLine(line, &inBlockComment)
		default:
			if line != "" {
				out[i] = []codeSpan{{text: line, class: codeTokenPlain}}
			}
		}
	}
	return out
}

func appendCodeSpan(spans []codeSpan, text string, class codeTokenClass) []codeSpan {
	if text == "" {
		return spans
	}
	if n := len(spans); n > 0 && spans[n-1].class == class {
		spans[n-1].text += text
		return spans
	}
	return append(spans, codeSpan{text: text, class: class})
}

func lexCodeLine(line string, hashComment bool, inBlockComment, inBacktick *bool) []codeSpan {
	if line == "" {
		return nil
	}
	runes := []rune(line)
	spans := make([]codeSpan, 0, 8)
	for i := 0; i < len(runes); {
		if *inBlockComment {
			start := i
			for i < len(runes) {
				if runes[i] == '*' && i+1 < len(runes) && runes[i+1] == '/' {
					i += 2
					*inBlockComment = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenComment)
			continue
		}
		if *inBacktick {
			start := i
			for i < len(runes) {
				if runes[i] == '`' {
					i++
					*inBacktick = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenString)
			continue
		}

		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			start := i
			for i < len(runes) && unicode.IsSpace(runes[i]) {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenPlain)
		case hashComment && r == '#':
			spans = appendCodeSpan(spans, string(runes[i:]), codeTokenComment)
			i = len(runes)
		case !hashComment && r == '/' && i+1 < len(runes) && runes[i+1] == '/':
			spans = appendCodeSpan(spans, string(runes[i:]), codeTokenComment)
			i = len(runes)
		case !hashComment && r == '/' && i+1 < len(runes) && runes[i+1] == '*':
			start := i
			i += 2
			*inBlockComment = true
			for i < len(runes) {
				if runes[i] == '*' && i+1 < len(runes) && runes[i+1] == '/' {
					i += 2
					*inBlockComment = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenComment)
		case r == '"' || r == '\'':
			start := i
			quote := r
			i++
			for i < len(runes) {
				if runes[i] == '\\' && i+1 < len(runes) {
					i += 2
					continue
				}
				if runes[i] == quote {
					i++
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenString)
		case r == '`':
			start := i
			i++
			*inBacktick = true
			for i < len(runes) {
				if runes[i] == '`' {
					i++
					*inBacktick = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenString)
		case unicode.IsDigit(r):
			start := i
			for i < len(runes) && isCodeNumberPart(runes[i]) {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenNumber)
		case isCodeIdentStart(r):
			start := i
			for i < len(runes) && isCodeIdentPart(runes[i]) {
				i++
			}
			word := string(runes[start:i])
			spans = appendCodeSpan(spans, word, classifyCodeIdent(word, runes, i))
		case strings.ContainsRune("+-*/%=<>!&|^~?:", r):
			start := i
			for i < len(runes) && strings.ContainsRune("+-*/%=<>!&|^~?:", runes[i]) {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenOperator)
		case strings.ContainsRune("(){}[],.;", r):
			spans = appendCodeSpan(spans, string(r), codeTokenPunctuation)
			i++
		default:
			spans = appendCodeSpan(spans, string(r), codeTokenPlain)
			i++
		}
	}
	return spans
}

func lexJSONLine(line string) []codeSpan {
	if line == "" {
		return nil
	}
	runes := []rune(line)
	spans := make([]codeSpan, 0, 8)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			start := i
			for i < len(runes) && unicode.IsSpace(runes[i]) {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenPlain)
		case r == '/' && i+1 < len(runes) && runes[i+1] == '/':
			spans = appendCodeSpan(spans, string(runes[i:]), codeTokenComment)
			i = len(runes)
		case r == '"':
			start := i
			i++
			for i < len(runes) {
				if runes[i] == '\\' && i+1 < len(runes) {
					i += 2
					continue
				}
				if runes[i] == '"' {
					i++
					break
				}
				i++
			}
			look := i
			for look < len(runes) && unicode.IsSpace(runes[look]) {
				look++
			}
			class := codeTokenString
			if look < len(runes) && runes[look] == ':' {
				class = codeTokenKey
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), class)
		case unicode.IsDigit(r) || (r == '-' && i+1 < len(runes) && unicode.IsDigit(runes[i+1])):
			start := i
			i++
			for i < len(runes) && (isCodeNumberPart(runes[i]) || runes[i] == '+' || runes[i] == '-') {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenNumber)
		case unicode.IsLetter(r):
			start := i
			for i < len(runes) && unicode.IsLetter(runes[i]) {
				i++
			}
			word := string(runes[start:i])
			class := codeTokenPlain
			if word == "true" || word == "false" || word == "null" {
				class = codeTokenKeyword
			}
			spans = appendCodeSpan(spans, word, class)
		case strings.ContainsRune("{}[],:", r):
			spans = appendCodeSpan(spans, string(r), codeTokenPunctuation)
			i++
		default:
			spans = appendCodeSpan(spans, string(r), codeTokenPlain)
			i++
		}
	}
	return spans
}

func lexConfigLine(line string) []codeSpan {
	if line == "" {
		return nil
	}
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return []codeSpan{{text: line, class: codeTokenComment}}
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return []codeSpan{{text: line, class: codeTokenKeyword}}
	}
	if idx := strings.IndexAny(line, ":="); idx > 0 {
		left := line[:idx]
		if !strings.ContainsAny(left, `"'`) {
			var dummy1, dummy2 bool
			spans := appendCodeSpan(nil, left, codeTokenKey)
			spans = appendCodeSpan(spans, line[idx:idx+1], codeTokenPunctuation)
			spans = append(spans, lexCodeLine(line[idx+1:], true, &dummy1, &dummy2)...)
			return spans
		}
	}
	var dummy1, dummy2 bool
	return lexCodeLine(line, true, &dummy1, &dummy2)
}

func lexMarkdownLine(line string, inFence *bool) []codeSpan {
	if line == "" {
		return nil
	}
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") {
		*inFence = !*inFence
		return []codeSpan{{text: line, class: codeTokenComment}}
	}
	if *inFence {
		return []codeSpan{{text: line, class: codeTokenString}}
	}
	if strings.HasPrefix(trimmed, "#") {
		return []codeSpan{{text: line, class: codeTokenKey}}
	}
	if strings.HasPrefix(trimmed, ">") {
		return []codeSpan{{text: line, class: codeTokenComment}}
	}
	runes := []rune(line)
	spans := make([]codeSpan, 0, 4)
	for i := 0; i < len(runes); {
		if runes[i] == '`' {
			start := i
			i++
			for i < len(runes) && runes[i] != '`' {
				i++
			}
			if i < len(runes) {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenString)
			continue
		}
		start := i
		for i < len(runes) && runes[i] != '`' {
			i++
		}
		spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenPlain)
	}
	return spans
}

func lexMarkupLine(line string, inComment *bool) []codeSpan {
	if line == "" {
		return nil
	}
	runes := []rune(line)
	spans := make([]codeSpan, 0, 8)
	for i := 0; i < len(runes); {
		if *inComment {
			start := i
			for i < len(runes) {
				if runes[i] == '-' && i+2 < len(runes) && runes[i+1] == '-' && runes[i+2] == '>' {
					i += 3
					*inComment = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenComment)
			continue
		}
		if runes[i] == '<' && i+3 < len(runes) && runes[i+1] == '!' && runes[i+2] == '-' && runes[i+3] == '-' {
			start := i
			i += 4
			*inComment = true
			for i < len(runes) {
				if runes[i] == '-' && i+2 < len(runes) && runes[i+1] == '-' && runes[i+2] == '>' {
					i += 3
					*inComment = false
					break
				}
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenComment)
			continue
		}
		if runes[i] == '<' {
			spans = appendCodeSpan(spans, "<", codeTokenPunctuation)
			i++
			if i < len(runes) && (runes[i] == '/' || runes[i] == '!' || runes[i] == '?') {
				spans = appendCodeSpan(spans, string(runes[i]), codeTokenPunctuation)
				i++
			}
			start := i
			for i < len(runes) && (isCodeIdentPart(runes[i]) || runes[i] == '-' || runes[i] == ':') {
				i++
			}
			spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenKeyword)
			for i < len(runes) && runes[i] != '>' {
				switch {
				case unicode.IsSpace(runes[i]):
					ws := i
					for i < len(runes) && unicode.IsSpace(runes[i]) {
						i++
					}
					spans = appendCodeSpan(spans, string(runes[ws:i]), codeTokenPlain)
				case runes[i] == '"' || runes[i] == '\'':
					q := runes[i]
					st := i
					i++
					for i < len(runes) && runes[i] != q {
						i++
					}
					if i < len(runes) {
						i++
					}
					spans = appendCodeSpan(spans, string(runes[st:i]), codeTokenString)
				case runes[i] == '=' || runes[i] == '/':
					spans = appendCodeSpan(spans, string(runes[i]), codeTokenPunctuation)
					i++
				default:
					attr := i
					for i < len(runes) && !unicode.IsSpace(runes[i]) && runes[i] != '=' && runes[i] != '>' && runes[i] != '/' {
						i++
					}
					spans = appendCodeSpan(spans, string(runes[attr:i]), codeTokenKey)
				}
			}
			if i < len(runes) && runes[i] == '>' {
				spans = appendCodeSpan(spans, ">", codeTokenPunctuation)
				i++
			}
			continue
		}
		start := i
		for i < len(runes) && runes[i] != '<' {
			i++
		}
		spans = appendCodeSpan(spans, string(runes[start:i]), codeTokenPlain)
	}
	return spans
}

func isCodeNumberPart(r rune) bool {
	return unicode.IsDigit(r) || unicode.IsLetter(r) || r == '.' || r == '_'
}

func isCodeIdentStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func isCodeIdentPart(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func classifyCodeIdent(word string, runes []rune, next int) codeTokenClass {
	if _, ok := codeKeywords[word]; ok {
		return codeTokenKeyword
	}
	if _, ok := codeBuiltinTypes[word]; ok {
		return codeTokenType
	}
	look := next
	for look < len(runes) && unicode.IsSpace(runes[look]) {
		look++
	}
	if look < len(runes) && runes[look] == '(' {
		return codeTokenFunction
	}
	if first := []rune(word)[0]; unicode.IsUpper(first) {
		return codeTokenType
	}
	return codeTokenPlain
}

var codeKeywords = map[string]struct{}{
	"as": {}, "async": {}, "await": {}, "break": {}, "case": {}, "catch": {},
	"chan": {}, "class": {}, "const": {}, "continue": {}, "def": {}, "default": {},
	"defer": {}, "elif": {}, "else": {}, "enum": {}, "export": {}, "extends": {},
	"fallthrough": {}, "false": {}, "finally": {}, "fn": {}, "for": {}, "from": {},
	"func": {}, "function": {}, "go": {}, "goto": {}, "if": {}, "impl": {},
	"import": {}, "in": {}, "interface": {}, "let": {}, "loop": {}, "map": {},
	"match": {}, "mod": {}, "mut": {}, "new": {}, "nil": {}, "none": {}, "None": {},
	"not": {}, "null": {}, "or": {}, "package": {}, "pass": {}, "pub": {},
	"raise": {}, "range": {}, "return": {}, "select": {}, "self": {}, "static": {},
	"struct": {}, "super": {}, "switch": {}, "this": {}, "throw": {}, "trait": {},
	"true": {}, "True": {}, "False": {}, "try": {}, "type": {}, "undefined": {},
	"use": {}, "var": {}, "void": {}, "where": {}, "while": {}, "with": {}, "yield": {},
}

var codeBuiltinTypes = map[string]struct{}{
	"any": {}, "bool": {}, "byte": {}, "comparable": {}, "error": {},
	"float32": {}, "float64": {}, "int": {}, "int8": {}, "int16": {},
	"int32": {}, "int64": {}, "rune": {}, "string": {}, "uint": {},
	"uint8": {}, "uint16": {}, "uint32": {}, "uint64": {}, "uintptr": {},
	"number": {}, "boolean": {}, "unknown": {}, "never": {},
	"usize": {}, "isize": {}, "u8": {}, "u16": {}, "u32": {}, "u64": {},
	"i8": {}, "i16": {}, "i32": {}, "i64": {}, "f32": {}, "f64": {}, "str": {},
}

// styleCodeSpans maps pre-tokenized syntax spans onto semantic palette tokens
// so dark, light, and custom themes repaint highlighted source immediately.
func (m *Model) styleCodeSpans(spans []codeSpan) []ui.Span {
	pal := m.pal.Get()
	if len(spans) == 0 {
		return []ui.Span{{Text: " ", Style: s.TextColor(pal.Color(app.TokenTextPrimary))}}
	}
	out := make([]ui.Span, len(spans))
	for i, sp := range spans {
		var attr s.Attr
		switch sp.class {
		case codeTokenComment:
			attr = s.Of(s.TextColor(pal.Color(app.TokenTextMuted)), s.Italic(true))
		case codeTokenKeyword:
			attr = s.Of(s.TextColor(pal.Color(app.TokenAccentBot)), s.FontWeight(s.Semibold))
		case codeTokenString:
			attr = s.TextColor(pal.Color(app.TokenStatusSuccess))
		case codeTokenNumber:
			attr = s.TextColor(pal.Color(app.TokenAccentHoney))
		case codeTokenFunction:
			attr = s.TextColor(pal.Color(app.TokenStatusReview))
		case codeTokenType:
			attr = s.TextColor(pal.Color(app.TokenSignalRed))
		case codeTokenKey:
			attr = s.Of(s.TextColor(pal.Color(app.TokenStatusReview)), s.FontWeight(s.Semibold))
		case codeTokenOperator, codeTokenPunctuation:
			attr = s.TextColor(pal.Color(app.TokenTextSecondary))
		default:
			attr = s.TextColor(pal.Color(app.TokenTextPrimary))
		}
		out[i] = ui.Span{Text: sp.text, Style: attr}
	}
	return out
}
