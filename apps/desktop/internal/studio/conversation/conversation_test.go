package conversation

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestParseBlocksAndInline(t *testing.T) {
	source := "# Heading\n\nSee **bold**, *italic*, `code`, [link](https://example.com), and ![shot](docs/a.png).\n\n| Name | Value |\n| :--- | ---: |\n| foo | 42 |\n\n```go\nfmt.Println(\"hi\")\n```\n"
	blocks := ParseBlocks(source)
	if len(blocks) != 4 {
		t.Fatalf("blocks = %d, want 4", len(blocks))
	}
	if blocks[0].Kind != BlockHeading || blocks[0].Level != 1 || blocks[0].Text != "Heading" {
		t.Fatalf("heading = %+v", blocks[0])
	}
	if blocks[1].Kind != BlockParagraph {
		t.Fatalf("paragraph = %+v", blocks[1])
	}
	if blocks[2].Kind != BlockTable || len(blocks[2].Headers) != 2 || len(blocks[2].Rows) != 1 {
		t.Fatalf("table = %+v", blocks[2])
	}
	if blocks[3].Kind != BlockCode || blocks[3].Lang != "go" {
		t.Fatalf("code = %+v", blocks[3])
	}

	imgs := Images(source)
	if len(imgs) != 1 || imgs[0] != "docs/a.png" {
		t.Fatalf("images = %v, want [docs/a.png]", imgs)
	}
	widths, total := TableColumnWidths(blocks[2].Headers, blocks[2].Rows)
	if len(widths) != 2 || total <= 0 {
		t.Fatalf("table widths = %v total = %v", widths, total)
	}
	if got := FileAddress("docs/guide.md:12-20"); got != "docs/guide.md" {
		t.Fatalf("FileAddress = %q, want docs/guide.md", got)
	}
}

func TestAttachmentHelpers(t *testing.T) {
	if got := AttachmentMIMEType("notes.go", "", []byte("package main\n")); got != "text/x-go" {
		t.Fatalf("go mime = %q, want text/x-go", got)
	}
	if got := AttachmentMIMEType("doc.pdf", "", []byte("%PDF-1.7\n")); got != MimePDF {
		t.Fatalf("pdf mime = %q, want %q", got, MimePDF)
	}
	if got := AttachmentKindLabel("server.log", "text/plain"); got != "Log" {
		t.Fatalf("log label = %q, want Log", got)
	}
	if got := AttachmentIcon("run.sh", "text/x-shellscript"); got != "terminal" {
		t.Fatalf("sh icon = %q, want terminal", got)
	}
	if !NamesAnImage("shot.PNG") || NamesAnImage("notes.md") {
		t.Fatalf("NamesAnImage mismatch")
	}
	w, h := MessageThumbSize(400, 200, 180)
	if w != 180 || h != 90 {
		t.Fatalf("MessageThumbSize = (%v, %v), want (180, 90)", w, h)
	}
	if filters := AttachmentDialogFilters(); len(filters) < 5 {
		t.Fatalf("filters = %d, want >= 5", len(filters))
	}
}

func TestStreamHelpers(t *testing.T) {
	top, h, shown := ScrollThumbMetrics(1000, 250, 0)
	if !shown || h != 62.5 || top != 187.5 {
		t.Fatalf("ScrollThumbMetrics = (%v, %v, %v), want (187.5, 62.5, true)", top, h, shown)
	}
	if _, _, shown := ScrollThumbMetrics(200, 250, 0); shown {
		t.Fatalf("expected hidden thumb when content fits viewport")
	}
	if id := EntryID(stage.ConversationEntry{Kind: stage.EntryBotMessage, Message: stage.BotMessage{ID: "m1"}}); id != "m1" {
		t.Fatalf("EntryID = %q, want m1", id)
	}
	if tok := VerdictToken(protocol.VerdictApprove); tok != "statusSuccess" {
		t.Fatalf("VerdictToken = %q, want statusSuccess", tok)
	}
	if !GenUIAckRefused(protocol.UIActionAck{Status: protocol.UIActionAckDenied}) {
		t.Fatalf("expected denied ack to be refused")
	}
	if msg := GenUIAckReason(protocol.UIActionAck{Status: protocol.UIActionAckDenied}, fmt.Sprintf); msg == "" {
		t.Fatalf("expected non-empty refusal reason")
	}

	propsBytes, err := json.Marshal(protocol.ApprovalProps{ApprovalID: "ap-1"})
	if err != nil {
		t.Fatal(err)
	}
	tree := protocol.DeclarativeUINode{
		ID: "root",
		Children: []protocol.DeclarativeUINode{{
			ID:    "node-ap",
			Type:  protocol.UINodeApproval,
			Props: propsBytes,
		}},
	}
	nodeID, props, ok := GenUIApprovalNode(tree, "ap-1")
	if !ok || nodeID != "node-ap" || props.ApprovalID != "ap-1" {
		t.Fatalf("GenUIApprovalNode = (%q, %+v, %v)", nodeID, props, ok)
	}
}
