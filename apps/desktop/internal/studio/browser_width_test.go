package studio

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// seenWidth is the width a page of the fake view lays out in: the room it
// stands in, divided by the zoom the panel drew it at.
func seenWidth(t *testing.T, tt *ui.Tester, view *fakeBrowserView) float64 {
	t.Helper()
	box, ok := tt.Find("Web page")
	if !ok {
		t.Fatalf("the web view is not on the screen (texts %q)", tt.Texts())
	}
	zoom := view.zoom
	if zoom == 0 {
		zoom = 1
	}
	return float64(box.W) / zoom
}

// frames lets a size that a frame laid out reach what follows it.
func frames(tt *ui.Tester) {
	tt.Frame()
	tt.Frame()
	tt.Frame()
}

// TestBrowserWidthsAreThoseOfRealDevices opens a page in the narrowest deck: a
// phone has its whole width there, and a page on a tablet still sees the width
// of a tablet, drawn smaller, with the panel saying so.
func TestBrowserWidthsAreThoseOfRealDevices(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com")
	host.finish()
	frames(tt)
	if got := model.shell.Deck().Width(); got != app.DeckDefaultWidth {
		t.Fatalf("deck width = %d, want the default, %d", got, app.DeckDefaultWidth)
	}

	click(t, tt, "Width: mobile")
	frames(tt)
	if box, _ := tt.Find("Web page"); box.W != browserMobileWidth {
		t.Errorf("a phone is shown %.1f px wide, want %d", box.W, browserMobileWidth)
	}
	if got := seenWidth(t, tt, host.view()); got != browserMobileWidth {
		t.Errorf("the page sees %.1f px, want %d", got, browserMobileWidth)
	}
	if !tt.HasText("390 px") {
		t.Errorf("the panel does not say how wide the page is (texts %q)", tt.Texts())
	}

	click(t, tt, "Width: tablet")
	frames(tt)
	body, _ := tt.Find("Browser body")
	frame, _ := tt.Find("Browser frame")
	if frame.X < body.X || frame.X+frame.W > body.X+body.W {
		t.Errorf("the tablet spans %.0f..%.0f, outside the panel at %.0f..%.0f", frame.X, frame.X+frame.W, body.X, body.X+body.W)
	}
	if got := seenWidth(t, tt, host.view()); math.Abs(got-browserTabletWidth) > 0.01 {
		t.Errorf("the page sees %.2f px, want %d", got, browserTabletWidth)
	}
	if !hasTextWith(tt, "768 px at ") {
		t.Errorf("the panel does not say the page is drawn smaller (texts %q)", tt.Texts())
	}

	click(t, tt, "Width: desktop")
	frames(tt)
	if zoom := host.view().zoom; zoom != 1 {
		t.Errorf("zoom = %v, want the page at its own size again", zoom)
	}
}

// TestBrowserPreviewSaysHowMuchOfTheWidthFits covers a document of the project,
// which the panel draws itself and does not shrink.
func TestBrowserPreviewSaysHowMuchOfTheWidthFits(t *testing.T) {
	model, tt := newTestWindow(t)
	model.act(func() error { return model.shell.Deck().Activate(deck.TabBrowser) })
	model.act(func() error { return model.shell.Deck().Browser().SetViewport(deck.BrowserViewportTablet) })
	frames(tt)
	frame, ok := tt.Find("Preview frame")
	if !ok {
		t.Fatalf("the preview is not on the screen (texts %q)", tt.Texts())
	}
	if frame.W >= browserTabletWidth {
		t.Fatalf("the frame is %.0f px wide, so this test shows nothing", frame.W)
	}
	if !hasTextWith(tt, "393 of 768 px") {
		t.Errorf("the panel does not say how much of the width fits (texts %q)", tt.Texts())
	}
}

// TestBrowserPagesGrowWithTheInterface zooms the window in: the page grows with
// the panel around it and still sees the width of the chosen device.
func TestBrowserPagesGrowWithTheInterface(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com/start")
	host.finish()
	frames(tt)
	if _, err := model.Shell().SetUIScale(1.25); err != nil {
		t.Fatalf("SetUIScale: %v", err)
	}
	model.refresh()
	frames(tt)
	if zoom := host.view().zoom; math.Abs(zoom-1.25) > 0.001 {
		t.Errorf("zoom = %v, want the page as large as the interface, 1.25", zoom)
	}
	click(t, tt, "Width: tablet")
	frames(tt)
	if got := seenWidth(t, tt, host.view()); math.Abs(got-browserTabletWidth) > 0.5 {
		t.Errorf("the page sees %.2f px, want %d", got, browserTabletWidth)
	}
}

func TestBrowserZoomNeverEnlarges(t *testing.T) {
	for _, test := range []struct {
		room, device float32
		want         float64
	}{
		{room: 384, device: 768, want: 0.5},
		{room: 768, device: 768, want: 1},
		{room: 900, device: 768, want: 1},
		{room: 412, device: 0, want: 1},
		{room: 0, device: 768, want: 1},
	} {
		if got := browserZoom(test.room, test.device); got != test.want {
			t.Errorf("browserZoom(%v, %v) = %v, want %v", test.room, test.device, got, test.want)
		}
	}
}

// TestBrowserCardsKeepTheirButtonsInside checks the actions of a card stay in
// it at every width of the panel, down to one far narrower than the deck gets.
func TestBrowserCardsKeepTheirButtonsInside(t *testing.T) {
	for _, width := range []float32{190, 218, 260, 320, 395} {
		model, tt := newTestWindow(t)
		tt.Frame()
		card := ui.NewTester(func() {
			model.browserCard("Page did not load", "https://example.com/ did not load: the host did not answer", func() {
				model.textButton("Try again", browserNeverActive, func() {})
				model.textButton("Open in system browser", browserNeverActive, func() {})
			})
		}, width, 400)
		card.Frame()
		for _, name := range []string{"Try again", "Open in system browser"} {
			box, ok := card.Find(name)
			if !ok {
				t.Fatalf("%s is missing", name)
			}
			if inset := float32(16 + 12); box.X < inset || box.X+box.W > width-inset {
				t.Errorf("at %.0f px %s spans %.0f..%.0f, outside the card", width, name, box.X, box.X+box.W)
			}
		}
		card.Close()
	}
}

// TestBrowserDocumentsAreWholeInTheNarrowestDeck opens the list of project
// documents and checks that nothing of the row or of the list is cut.
func TestBrowserDocumentsAreWholeInTheNarrowestDeck(t *testing.T) {
	model, tt, _ := openBrowserPanel(t)
	docs := model.previewDocFiles()
	if len(docs) == 0 {
		t.Fatal("the demo project has no document")
	}
	body, _ := tt.Find("Browser body")
	for _, name := range []string{"Project documents", "Width: desktop", "Width: tablet", "Width: mobile", "Clear browsing data"} {
		box, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%s is not on the screen (texts %q)", name, tt.Texts())
		}
		if box.X < body.X+9 || box.X+box.W > body.X+body.W-9 {
			t.Errorf("%s spans %.0f..%.0f, outside the row at %.0f..%.0f", name, box.X, box.X+box.W, body.X, body.X+body.W)
		}
	}
	click(t, tt, "Project documents")
	tt.Frame()
	list, ok := tt.Find("Project documents to preview")
	if !ok {
		t.Fatalf("the list did not open (texts %q)", tt.Texts())
	}
	for _, doc := range docs {
		box, ok := tt.Find("Preview " + doc)
		if !ok {
			t.Fatalf("%s is not in the list (texts %q)", doc, tt.Texts())
		}
		if box.X < list.X || box.X+box.W > list.X+list.W {
			t.Errorf("%s spans %.0f..%.0f, outside the list at %.0f..%.0f", doc, box.X, box.X+box.W, list.X, list.X+list.W)
		}
	}
	click(t, tt, "Preview "+docs[0])
	tt.Frame()
	if got := model.ws.preview.Source; got != docs[0] {
		t.Errorf("preview = %q, want %q", got, docs[0])
	}
	if _, open := tt.Find("Project documents to preview"); open {
		t.Error("the list stays open after a document was picked")
	}
}

// TestBrowserReturnsToThePageAfterABlockedDownload follows a link that turns
// out to be a download, with the engine naming the address of the download as
// its own until it gives the navigation up.
func TestBrowserReturnsToThePageAfterABlockedDownload(t *testing.T) {
	model, tt, host := openBrowserPanel(t)
	model.browserSubmit("example.com/start")
	host.hooks.Address("https://example.com/start")
	host.title("Start page")
	host.finish()
	tt.Frame()

	if !host.hooks.Navigate("https://example.com/file") {
		t.Fatal("the link was refused")
	}
	host.view().url = "https://example.com/file"
	host.download("file.bin")
	host.view().url = "https://example.com/start"
	host.fail("https://example.com/file", "frame load interrupted")
	tt.Frame()

	if got := model.web.draft.Peek(); got != "https://example.com/start" {
		t.Errorf("address bar = %q, want the page still shown", got)
	}
	if !tt.HasText("Start page") {
		t.Errorf("the title of the page still shown is gone (texts %q)", tt.Texts())
	}
	if model.web.state.Notice() == "" {
		t.Error("nothing says the download was blocked")
	}
}
