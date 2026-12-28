package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// markdownCodeBlockOf returns the text of the one fenced code block of a
// document, the way the renderer cuts it out of the fence.
func markdownCodeBlockOf(t *testing.T, source string) string {
	t.Helper()
	for _, block := range parseMarkdownBlocks(source) {
		if block.kind == mdCode {
			return block.text
		}
	}
	t.Fatalf("no fenced code block in %q", source)
	return ""
}

// TestMarkdownCodeCopyPutsTheCodeOnTheClipboard proves the Copy button of a
// fenced code block puts the whole code of the block on the clipboard and says
// on itself that it copied.
func TestMarkdownCodeCopyPutsTheCodeOnTheClipboard(t *testing.T) {
	model, window := newTestWindow(t)
	// The window is the one that hands the model its context, and with it the
	// clipboard a code block copies to.
	window.Frame()
	window.SetClipboard("")
	t.Cleanup(func() { markdownCopiedBlock.Set("") })

	source := "Build it first:\n\n" + "```go\nfunc main() {\n\tprintln(\"hello\")\n}\n```\n"
	want := markdownCodeBlockOf(t, source)
	if !strings.Contains(want, "func main() {") || !strings.Contains(want, "println(\"hello\")") {
		t.Fatalf("the code block holds %q, want the whole program", want)
	}

	tt := markdownTester(t, model, source)
	if !tt.HasText("go") {
		t.Errorf("the code block names no language: %q", tt.Texts())
	}
	if !tt.HasText("Copy") {
		t.Fatalf("no Copy button on the code block: %q", tt.Texts())
	}

	press(t, tt, "Copy")
	waitUntil(t, window, 5*time.Second, func() bool {
		return window.Clipboard() == want
	}, "the code of the block on the clipboard")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Copied")
	}, "the Copy button to say that it copied")

	info, ok := tt.AccessByRole(ui.RoleButton, "Copied")
	if !ok {
		t.Fatalf("the button says it copied and is not a button: %q", readAloud(tt))
	}
	if !info.Focusable {
		t.Errorf("the Copy button %q takes no focus", info.Name)
	}

	// The offer to copy comes back once the confirmation has had its moment,
	// and the window that owns the timer has to keep painting for it to run
	// out.
	waitUntil(t, tt, 5*time.Second, func() bool {
		window.Frame()
		return tt.HasText("Copy") && !tt.HasText("Copied")
	}, "the Copy button to offer the copy again")
}

// TestMarkdownCodeCopyWithoutAClipboardSaysWhy proves a Copy button whose
// window has no clipboard says so in the status line instead of failing
// quietly.
func TestMarkdownCodeCopyWithoutAClipboardSaysWhy(t *testing.T) {
	// A model that was never mounted has no window context, so no clipboard.
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	t.Cleanup(func() { markdownCopiedBlock.Set("") })
	model.status.Set("")

	tt := markdownTester(t, model, "```sh\necho hi\n```\n")
	press(t, tt, "Copy")

	got := model.status.Peek()
	if !strings.Contains(got, "Could not copy the code") || !strings.Contains(got, "clipboard") {
		t.Fatalf("status after a copy with no clipboard = %q, want it to say why", got)
	}
	if tt.HasText("Copied") {
		t.Errorf("the button says it copied though nothing was copied: %q", tt.Texts())
	}
}
