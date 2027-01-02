package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestParseMarkdownBlocksMatchesProtocolFences pins the isomorphism: the
// renderer's blocks and the validator's segments are cut at the same fences, so
// a document the validator screens as literal code is also drawn as code.
func TestParseMarkdownBlocksMatchesProtocolFences(t *testing.T) {
	source := "# Title\n\nIntro paragraph with **bold** text\n\n```go\nfunc main() { println(\"<svg viewBox=\" + \"0 0 24 24\">\") }\n```\n\n- one\n- two\n\n```\nunclosed fence body\nsecond line\n"

	blocks := parseMarkdownBlocks(source)
	segments := protocol.SplitMarkdownFences(source)

	var codeBlocks []mdBlock
	for _, block := range blocks {
		if block.Kind == mdCode {
			codeBlocks = append(codeBlocks, block)
		}
	}
	var literalSegments []protocol.MarkdownSegment
	for _, segment := range segments {
		if segment.Literal {
			literalSegments = append(literalSegments, segment)
		}
	}
	if len(codeBlocks) != len(literalSegments) {
		t.Fatalf("code blocks = %d, literal segments = %d", len(codeBlocks), len(literalSegments))
	}
	for i, segment := range literalSegments {
		if codeBlocks[i].Text != segment.Text {
			t.Fatalf("code block %d text = %q, want %q", i, codeBlocks[i].Text, segment.Text)
		}
		if codeBlocks[i].Lang != segment.Info {
			t.Fatalf("code block %d language = %q, want %q", i, codeBlocks[i].Lang, segment.Info)
		}
	}

	kinds := make([]mdBlockKind, 0, len(blocks))
	for _, block := range blocks {
		kinds = append(kinds, block.Kind)
	}
	want := []mdBlockKind{mdHeading, mdParagraph, mdCode, mdListItem, mdListItem, mdCode}
	if len(kinds) != len(want) {
		t.Fatalf("block kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("block kind %d = %q, want %q", i, kinds[i], want[i])
		}
	}
	if blocks[2].Lang != "go" {
		t.Fatalf("fenced language = %q, want go", blocks[2].Lang)
	}
	// An unclosed fence runs to the end of the document, so its body keeps the
	// trailing newline the protocol splitter keeps.
	if blocks[5].Text != "unclosed fence body\nsecond line\n" {
		t.Fatalf("unclosed fence body = %q", blocks[5].Text)
	}
}

// TestParseMarkdownBlocksKeepsProseWithoutFences ensures a document with no
// fence at all still parses through the prose path alone.
func TestParseMarkdownBlocksKeepsProseWithoutFences(t *testing.T) {
	blocks := parseMarkdownBlocks("## Heading\n\nBody text\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n")
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d, want heading, paragraph and table", len(blocks))
	}
	if blocks[0].Kind != mdHeading || blocks[0].Level != 2 || blocks[0].Text != "Heading" {
		t.Fatalf("heading block = %+v", blocks[0])
	}
	if blocks[1].Kind != mdParagraph || blocks[1].Text != "Body text" {
		t.Fatalf("paragraph block = %+v", blocks[1])
	}
	if blocks[2].Kind != mdTable || len(blocks[2].Rows) != 1 {
		t.Fatalf("table block = %+v", blocks[2])
	}
}
