package board

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/uikit"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestComposerRectAndHelpers(t *testing.T) {
	rect, ok := ComposerRect(stage.Rect{X: 10, Y: 20, Width: 800, Height: 600}, 16)
	if !ok || rect.Width != ComposerWidth || rect.Height != ComposerHeight {
		t.Fatalf("ComposerRect = (%+v, %v), want width=%d height=%d", rect, ok, ComposerWidth, ComposerHeight)
	}
	narrow, ok := ComposerRect(stage.Rect{X: 0, Y: 0, Width: 240, Height: 400}, 16)
	if !ok || narrow.Width != 208 {
		t.Fatalf("narrow ComposerRect = (%+v, %v), want width=208", narrow, ok)
	}
	if _, ok := ComposerRect(stage.Rect{Width: 20, Height: 100}, 16); ok {
		t.Fatal("too-narrow canvas unexpectedly placed composer")
	}
	if got, ok := ValidateTitle("  Ship wave 1  "); !ok || got != "Ship wave 1" {
		t.Fatalf("ValidateTitle = (%q, %v), want (Ship wave 1, true)", got, ok)
	}
	if _, ok := ValidateTitle("   "); ok {
		t.Fatal("ValidateTitle accepted blank string")
	}
	if got := StatusToneToken(protocol.WorkStatusBlocked); got != "signalRed" {
		t.Fatalf("StatusToneToken(blocked) = %q, want signalRed", got)
	}
}

func TestComposerViewInteractive(t *testing.T) {
	th := uikit.Theme{}
	draft := ui.NewSignal("")
	submitted := ""
	canceled := false

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(th.Token("bgCanvas"))).Children(func() {
			rect, _ := ComposerRect(stage.Rect{X: 0, Y: 0, Width: 600, Height: 300}, 16)
			ComposerView(th, ComposerProps{
				Rect:     rect,
				Draft:    draft,
				OnSubmit: func() { submitted = draft.Peek() },
				OnCancel: func() { canceled = true },
			})
		})
	}, 600, 300)
	t.Cleanup(tt.Close)
	tt.Frame()

	if err := tt.Focus("Task title"); err != nil {
		t.Fatalf("Focus(Task title): %v", err)
	}
	tt.Type("Split studio panels")
	if err := tt.Click("Add task"); err != nil {
		t.Fatalf("Click(Add task): %v", err)
	}
	if err := tt.Click("Cancel the new task"); err != nil {
		t.Fatalf("Click(Cancel): %v", err)
	}
	tt.Frame()
	if submitted != "Split studio panels" {
		t.Fatalf("submitted = %q, want Split studio panels", submitted)
	}
	if !canceled {
		t.Fatal("cancel callback was not invoked")
	}
	if img := tt.Image(); img == nil || img.Bounds().Empty() {
		t.Fatal("rendered image is empty")
	}
}
