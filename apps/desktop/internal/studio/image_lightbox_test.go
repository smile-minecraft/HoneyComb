package studio

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestImageLightboxZoomSwitchAndDismiss(t *testing.T) {
	model, _ := newTestWindow(t)
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(func() bool { return model.openedImage.Get() != "" }, model.imageLightboxView)
		})
	}, 900, 640)
	t.Cleanup(tt.Close)

	bmp := decodeWorkspaceBitmap(testImage(t, 120, 60), imagePreviewSide)
	if bmp == nil {
		t.Fatal("failed to decode test bitmap")
	}
	model.openImageLightbox(lightboxImage{
		ID:     "test-photo",
		Name:   "photo.png",
		Width:  120,
		Height: 60,
		Bytes:  2048,
		Bitmap: bmp,
		Source: lightboxSourceDeck,
	})
	tt.Frame()

	if !tt.HasText("photo.png") || !tt.HasText("120 x 60") || !tt.HasText("2 KB") {
		t.Errorf("lightbox toolbar missing metadata (texts %q)", tt.Texts())
	}
	if lb := model.activeLightbox(); lb == nil || lb.Zoom != lightboxZoomFit {
		t.Fatalf("initial lightbox zoom = %+v, want Fit", lb)
	}

	// Switch to Actual size (100%).
	click(t, tt, "Actual size")
	tt.Frame()
	if lb := model.activeLightbox(); lb == nil || lb.Zoom != lightboxZoomActual {
		t.Fatalf("lightbox zoom after clicking Actual size = %+v, want Actual", lb)
	}
	if _, ok := tt.Find("Actual size image"); !ok {
		t.Errorf("Actual size scroll view not rendered (texts %q)", tt.Texts())
	}

	// Switch back to Fit.
	click(t, tt, "Fit")
	tt.Frame()
	if lb := model.activeLightbox(); lb == nil || lb.Zoom != lightboxZoomFit {
		t.Fatalf("lightbox zoom after clicking Fit = %+v, want Fit", lb)
	}

	// Clicking backdrop dismisses lightbox.
	click(t, tt, "Close image backdrop")
	tt.Frame()
	if model.openedImage.Peek() != "" || model.activeLightbox() != nil {
		t.Errorf("clicking backdrop did not close lightbox")
	}

	// Re-open with an SVG and verify Escape closes it.
	svg, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle cx="16" cy="16" r="10"/></svg>`))
	if err != nil {
		t.Fatalf("ParseSVG: %v", err)
	}
	model.openImageLightbox(lightboxImage{
		ID:     "test-svg",
		Name:   "mark.svg",
		Width:  32,
		Height: 32,
		Bytes:  128,
		SVG:    svg,
		Source: lightboxSourceDeck,
	})
	tt.Frame()
	if !tt.HasText("mark.svg") || !tt.HasText("32 x 32") {
		t.Errorf("SVG lightbox missing metadata (texts %q)", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Errorf("Escape did not close SVG lightbox")
	}
}
