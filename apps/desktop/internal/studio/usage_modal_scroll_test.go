package studio

import (
	"testing"
)

// TestUsageModalScrollsToItsLastQuotaCard proves the Usage modal can be read to
// the end: the scroll area stays inside the modal, and scrolling reaches the
// last quota card the page holds.
func TestUsageModalScrollsToItsLastQuotaCard(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()
	press(t, tt, "Usage")
	tt.Frame()
	if !model.usagePageOpen.Peek() {
		t.Fatal("Usage page did not open")
	}

	modal, ok := tt.Find("Usage modal")
	if !ok {
		t.Fatalf("the Usage modal is not in the window: %q", tt.Texts())
	}
	page, ok := tt.Find("Usage page")
	if !ok {
		t.Fatalf("the Usage page scroll area is not in the window: %q", tt.Texts())
	}
	if page.Y+page.H > modal.Y+modal.H+0.5 {
		t.Errorf("the Usage scroll area %+v runs past the bottom of the modal %+v", page, modal)
	}
	if page.H < 200 {
		t.Fatalf("the Usage scroll area is only %v tall, too short to read a quota card", page.H)
	}

	last, ok := tt.Find("Quota WorkBee Monthly")
	if !ok {
		t.Fatalf("the last quota card of the page is not drawn: %q", tt.Texts())
	}
	if last.Y+last.H <= page.Y+page.H {
		t.Fatalf("the page fits without scrolling (%+v in %+v), so the test proves nothing", last, page)
	}
	tt.Scroll(page.Center(), 0, 4000)
	tt.Frame()
	page, ok = tt.Find("Usage page")
	if !ok {
		t.Fatal("the Usage page scroll area is gone after scrolling")
	}
	last, ok = tt.Find("Quota WorkBee Monthly")
	if !ok {
		t.Fatalf("the last quota card is not drawn after scrolling: %q", tt.Texts())
	}
	if last.Y < page.Y-0.5 || last.Y+last.H > page.Y+page.H+0.5 {
		t.Errorf("the last quota card %+v is not inside the viewport %+v after scrolling to the end", last, page)
	}
}
