package mobileui

import (
	"strings"
	"testing"
)

func TestHighlightCodeLinesPreservesTextAndClassifiesGo(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(workspaceExampleSource, "\n"), "\n")
	highlighted := highlightCodeLines("cmd/inventory/main.go", lines)
	if len(highlighted) != len(lines) {
		t.Fatalf("highlighted lines = %d, want %d", len(highlighted), len(lines))
	}
	for i, spans := range highlighted {
		var joined strings.Builder
		for _, sp := range spans {
			joined.WriteString(sp.text)
		}
		if joined.String() != lines[i] {
			t.Fatalf("line %d text = %q, want %q", i+1, joined.String(), lines[i])
		}
	}
	wantClass := func(lineIdx int, token string, want codeTokenClass) {
		t.Helper()
		for _, sp := range highlighted[lineIdx] {
			if strings.TrimSpace(sp.text) == token && sp.class == want {
				return
			}
		}
		t.Fatalf("line %d missing token %q with class %d in %+v", lineIdx+1, token, want, highlighted[lineIdx])
	}
	wantClass(0, "package", codeTokenKeyword)
	wantClass(2, `"fmt"`, codeTokenString)
	wantClass(4, "// Inventory prints our herbs.", codeTokenComment)
	wantClass(5, "func", codeTokenKeyword)
	wantClass(5, "Inventory", codeTokenFunction)
	wantClass(6, "string", codeTokenType)
	wantClass(8, "Println", codeTokenFunction)
}

func TestHighlightCodeLinesJSONAndPlainText(t *testing.T) {
	jsonLines := []string{`{"name": "honeycomb", "count": 3, "ok": true}`}
	got := highlightCodeLines("config.json", jsonLines)[0]
	var hasKey, hasString, hasNum, hasBool bool
	for _, sp := range got {
		switch {
		case sp.text == `"name"` && sp.class == codeTokenKey:
			hasKey = true
		case sp.text == `"honeycomb"` && sp.class == codeTokenString:
			hasString = true
		case sp.text == "3" && sp.class == codeTokenNumber:
			hasNum = true
		case sp.text == "true" && sp.class == codeTokenKeyword:
			hasBool = true
		}
	}
	if !hasKey || !hasString || !hasNum || !hasBool {
		t.Fatalf("JSON classification incomplete: %+v", got)
	}

	logLines := []string{"for func true 123"}
	logSpans := highlightCodeLines("truncated.log", logLines)[0]
	if len(logSpans) != 1 || logSpans[0].class != codeTokenPlain {
		t.Fatalf("plain log should stay unhighlighted, got %+v", logSpans)
	}
}
