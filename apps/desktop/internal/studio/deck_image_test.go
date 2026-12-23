package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

func imageWorkspaceProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	assets := filepath.Join(root, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "banner.png"), testImage(t, 32, 16), 0o600); err != nil {
		t.Fatal(err)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" fill="#ff9900"/></svg>`
	if err := os.WriteFile(filepath.Join(assets, "logo.svg"), []byte(svg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "broken.svg"), []byte("not valid svg"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestDeckFilesAndEditorPreviewImagesNatively(t *testing.T) {
	model, tt := newTestWindow(t)
	root := imageWorkspaceProject(t)
	model.setRoot(root)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Deck().Files().Rows()) > 0
	}, "workspace file tree to load")

	// Select PNG in Files pane -> inline preview shows native image viewer, never binary file error.
	model.act(func() error {
		if err := model.Shell().Deck().Activate(deck.TabFiles); err != nil {
			return err
		}
		model.openFileInEditor("assets/banner.png")
		_, err := model.Shell().Deck().FileClick("assets/banner.png")
		return err
	})
	tt.Frame()

	texts := strings.Join(tt.Texts(), " ")
	if strings.Contains(texts, "binary file") || strings.Contains(texts, "file is not text") {
		t.Fatalf("inline preview fell back to text editor error: %q", texts)
	}
	if !tt.HasText("banner.png") || !tt.HasText("32 x 16") {
		t.Errorf("inline preview missing filename or dimensions (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Preview banner.png"); !ok {
		t.Errorf("inline preview did not render clickable image preview (texts %q)", tt.Texts())
	}

	// Open PNG into Editor tab (Code mode) and open Lightbox via Expand button.
	model.act(func() error {
		model.openFileInEditor("assets/banner.png")
		_, err := model.Shell().Deck().FileActivate("assets/banner.png")
		return err
	})
	tt.Frame()

	if model.Shell().Deck().Active() != deck.TabEditor {
		t.Fatalf("active deck tab = %q, want %q", model.Shell().Deck().Active(), deck.TabEditor)
	}
	if !tt.HasText("banner.png") || !tt.HasText("32 x 16") {
		t.Errorf("editor image view missing metadata (texts %q)", tt.Texts())
	}
	click(t, tt, "Expand image")
	tt.Frame()
	if model.openedImage.Peek() == "" {
		t.Fatal("clicking Expand image in Editor did not open lightbox")
	}
	if _, ok := tt.Find("Close the image"); !ok {
		t.Errorf("lightbox did not render inside deck (texts %q)", tt.Texts())
	}
	click(t, tt, "Close the image")
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Errorf("lightbox did not close, openedImage = %q", model.openedImage.Peek())
	}

	// Verify caching: second lookup returns the exact same cached asset pointer.
	first := model.files.image("assets/banner.png")
	second := model.files.image("assets/banner.png")
	if first == nil || first != second {
		t.Errorf("deckBuffers.image did not cache decoded asset")
	}
}

func TestDeckEditorRendersSVGAndDegradesBrokenSVGAndImageDiff(t *testing.T) {
	model, tt := newTestWindow(t)
	root := imageWorkspaceProject(t)
	model.setRoot(root)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Deck().Files().Rows()) > 0
	}, "workspace file tree to load")

	// Valid SVG in Editor renders vector preview and opens lightbox on click.
	model.act(func() error {
		model.openFileInEditor("assets/logo.svg")
		_, err := model.Shell().Deck().FileActivate("assets/logo.svg")
		return err
	})
	tt.Frame()
	if _, ok := tt.Find("Preview logo.svg"); !ok {
		t.Fatalf("SVG editor preview did not render clickable SVG (texts %q)", tt.Texts())
	}
	click(t, tt, "Preview logo.svg")
	tt.Frame()
	if lb := model.activeLightbox(); lb == nil || lb.SVG == nil {
		t.Fatalf("clicking SVG preview did not open SVG in lightbox: %+v", lb)
	}
	model.closeImageLightbox()
	tt.Frame()

	// Invalid SVG shows short error without panicking.
	model.act(func() error {
		model.openFileInEditor("assets/broken.svg")
		_, err := model.Shell().Deck().FileActivate("assets/broken.svg")
		return err
	})
	tt.Frame()
	if !tt.HasText("Could not render SVG image.") {
		t.Errorf("broken SVG did not show error message (texts %q)", tt.Texts())
	}

	// Image file in Diff mode degrades cleanly without garbled binary diff.
	model.files.diffPath = "assets/banner.png"
	model.act(func() error {
		return model.Shell().Deck().Editor().SetMode(deck.EditorModeDiff)
	})
	tt.Frame()
	if !tt.HasText("Image file") {
		t.Errorf("image diff mode did not degrade cleanly (texts %q)", tt.Texts())
	}
}
