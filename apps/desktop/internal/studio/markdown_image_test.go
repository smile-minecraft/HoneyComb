package studio

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPicturesAreReadOutOfTheText(t *testing.T) {
	for _, test := range []struct {
		source string
		want   []mdSpan
	}{
		{"![A shot](docs/x.png)", []mdSpan{{kind: mdSpanImage, text: "A shot", url: "docs/x.png"}}},
		{"see ![A shot](<docs/my x.png> \"Title\") here", []mdSpan{
			{text: "see "}, {kind: mdSpanImage, text: "A shot", url: "docs/my x.png"}, {text: " here"},
		}},
		{"[![Build](https://ci.example/b.svg)](https://ci.example)", []mdSpan{{kind: mdSpanImage, text: "Build", url: "https://ci.example/b.svg"}}},
		{"![A shot][shot]", []mdSpan{{kind: mdSpanImage, text: "A shot"}}},
		{"Wow! [a link](https://example.com)", []mdSpan{{text: "Wow! "}, {kind: mdSpanLink, text: "a link", url: "https://example.com"}}},
		{"no picture ![here", []mdSpan{{text: "no picture ![here"}}},
	} {
		got := parseMarkdownInline(test.source)
		same := len(got) == len(test.want)
		for i := 0; same && i < len(got); i++ {
			same = got[i] == test.want[i]
		}
		if !same {
			t.Errorf("%q = %+v, want %+v", test.source, got, test.want)
		}
	}
}

// pictureProject is a project whose README shows one picture of its own, one
// behind a link that leaves the project, one that is not there and one from the
// web.
func pictureProject(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	picture := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for i := range picture.Pix {
		picture.Pix[i] = 0xff
	}
	for y := range 20 {
		for x := range 40 {
			picture.Set(x, y, color.RGBA{R: 0xff, B: 0xff, A: 0xff})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, picture); err != nil {
		t.Fatal(err)
	}
	readme := strings.Join([]string{
		"# Project",
		"![Ours](docs/x.png)",
		"![Escaped](docs/escaped.png)",
		"![Missing](docs/missing.png)",
		"![Remote](https://example.invalid/remote.png)",
	}, "\n\n")
	for path, content := range map[string][]byte{
		filepath.Join(root, "docs", "x.png"): data.Bytes(),
		filepath.Join(base, "outside.png"):   data.Bytes(),
		filepath.Join(root, "README.md"):     []byte(readme),
	} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "outside.png"), filepath.Join(root, "docs", "escaped.png")); err != nil {
		t.Skipf("this machine makes no links: %v", err)
	}
	return root
}

func TestThePreviewShowsThePicturesOfTheProject(t *testing.T) {
	model, tt, _ := openBrowserPanel(t)
	model.setRoot(pictureProject(t))
	model.browserSubmit("README.md")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.ws.prevImages) > 0 }, "the picture to be read")
	tt.Frame()
	if len(model.ws.prevImages) != 1 || model.ws.prevImages["docs/x.png"] == nil {
		t.Errorf("pictures = %v, want only the one of the project", model.ws.prevImages)
	}
	box, ok := tt.Find("Ours")
	if !ok || box.W != 40 || box.H != 20 {
		t.Fatalf("the picture shows at %+v, %v, want its own 40 by 20", box, ok)
	}
	shot := tt.Image()
	if got := shot.RGBAAt(int(box.X+box.W/2), int(box.Y+box.H/2)); got != (color.RGBA{R: 0xff, B: 0xff, A: 0xff}) {
		t.Errorf("the middle of the picture is %v, want the colour of the file", got)
	}
	for _, name := range []string{"Escaped", "Missing", "Remote"} {
		if !tt.HasText("Image: " + name) {
			t.Errorf("nothing stands in for %q: %q", name, tt.Texts())
		}
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "!") {
			t.Errorf("a loose mark is left in %q", text)
		}
	}
}

// TestAConversationNamesPicturesAndReadsNone covers text that comes from an
// agent or from GitHub: it can name any file, so none is opened for it.
func TestAConversationNamesPicturesAndReadsNone(t *testing.T) {
	model, _ := newTestWindow(t)
	tt := ui.NewTester(func() { model.markdownColumn("Look: ![Ours](docs/x.png) and ![](shots/end.png)", 8) }, 400, 200)
	t.Cleanup(tt.Close)
	tt.Frame()
	got := strings.Join(tt.Texts(), " ")
	if !strings.Contains(got, "Image: Ours") || !strings.Contains(got, "Image: end.png") || strings.Contains(got, "!") {
		t.Errorf("texts = %q, want both pictures named", got)
	}
}

func TestBrowserMarkdownImageOpensLightboxOnClick(t *testing.T) {
	model, tt, _ := openBrowserPanel(t)
	model.setRoot(pictureProject(t))
	model.browserSubmit("README.md")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.ws.prevImages) > 0 }, "the picture to be read")
	tt.Frame()

	click(t, tt, "Ours")
	tt.Frame()
	lb := model.activeLightbox()
	if lb == nil || lb.Source != lightboxSourceDeck || lb.Name != "Ours" {
		t.Fatalf("clicking Browser markdown image did not open deck lightbox: %+v", lb)
	}
	if _, ok := tt.Find("Close the image"); !ok {
		t.Errorf("markdown lightbox missing close button (texts %q)", tt.Texts())
	}
	click(t, tt, "Close the image")
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Errorf("markdown lightbox stayed open as %q", model.openedImage.Peek())
	}
}

func TestConversationMarkdownLoadsProjectImageAndRefusesOutside(t *testing.T) {
	model, _ := newTestWindow(t)
	model.setRoot(pictureProject(t))
	tt := ui.NewTester(func() {
		model.markdownColumn("![Ours](docs/x.png)\n\n![Escaped](docs/escaped.png)\n\n![Outside](../outside.png)", 8)
	}, 500, 300)
	t.Cleanup(tt.Close)
	tt.Frame()

	box, ok := tt.Find("Ours")
	if !ok || box.W != 40 || box.H != 20 {
		t.Fatalf("project markdown image = %+v, %v, want 40x20", box, ok)
	}
	for _, blocked := range []string{"Escaped", "Outside"} {
		if !tt.HasText("Image: " + blocked) {
			t.Errorf("outside/escaped markdown image %q was not kept as text stand-in (texts %q)", blocked, tt.Texts())
		}
	}

	click(t, tt, "Ours")
	tt.Frame()
	lb := model.activeLightbox()
	if lb == nil || lb.Source != lightboxSourceConversation || lb.Name != "Ours" {
		t.Fatalf("clicking conversation markdown image did not open conversation lightbox: %+v", lb)
	}
}
