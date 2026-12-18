package theme

import (
	"encoding/json"
	"fmt"
)

// StripJSONC removes JSONC comments and trailing commas from src.
//
// The scanner is string-aware: "//", "/*" and "," inside string literals are
// preserved verbatim, and escaped quotes (and escaped backslashes before a
// quote) are handled correctly. A leading UTF-8 BOM is dropped. Line comments
// keep their terminating newline so error line numbers stay meaningful.
func StripJSONC(src []byte) ([]byte, error) {
	out := make([]byte, 0, len(src))
	index := 0
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		index = 3
	}
	for index < len(src) {
		switch {
		case src[index] == '"':
			out = append(out, src[index])
			index++
			for index < len(src) {
				out = append(out, src[index])
				if src[index] == '\\' && index+1 < len(src) {
					out = append(out, src[index+1])
					index += 2
					continue
				}
				if src[index] == '"' {
					index++
					break
				}
				index++
			}
		case src[index] == '/' && index+1 < len(src) && src[index+1] == '/':
			index += 2
			for index < len(src) && src[index] != '\n' {
				index++
			}
		case src[index] == '/' && index+1 < len(src) && src[index+1] == '*':
			index += 2
			closed := false
			for index+1 < len(src) {
				if src[index] == '*' && src[index+1] == '/' {
					index += 2
					closed = true
					break
				}
				index++
			}
			if !closed {
				return nil, fmt.Errorf("jsonc: unterminated block comment")
			}
		default:
			out = append(out, src[index])
			index++
		}
	}
	return trimTrailingCommas(out), nil
}

// trimTrailingCommas drops commas that directly precede a closing brace or
// bracket, ignoring commas inside string literals.
func trimTrailingCommas(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inString := false
	for index := 0; index < len(src); index++ {
		ch := src[index]
		if inString {
			out = append(out, ch)
			if ch == '\\' && index+1 < len(src) {
				out = append(out, src[index+1])
				index++
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}
		if ch == ',' {
			next := index + 1
			for next < len(src) && isJSONSpace(src[next]) {
				next++
			}
			if next < len(src) && (src[next] == '}' || src[next] == ']') {
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}

func isJSONSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\r':
		return true
	default:
		return false
	}
}

// ParseJSONC decodes JSONC source into v.
func ParseJSONC(src []byte, v any) error {
	cleaned, err := StripJSONC(src)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(cleaned, v); err != nil {
		return fmt.Errorf("jsonc: %w", err)
	}
	return nil
}
