package studio

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/browser"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

type clearDataHost struct{ cleared int }

func (h *clearDataHost) NewView(browser.Hooks) (browser.View, error) {
	return nil, errors.New("no web view in tests")
}

func (h *clearDataHost) OpenExternal(string) error { return nil }

func (h *clearDataHost) ClearBrowsingData() error {
	h.cleared++
	return nil
}

// TestClearDataInDocumentPreviewShowsItsNotice covers the preview mode of the
// browser panel: clearing data must still show the notice above the document.
func TestClearDataInDocumentPreviewShowsItsNotice(t *testing.T) {
	model, tt := newTestWindow(t)
	host := &clearDataHost{}
	model.web.host = host
	model.web.document = true
	model.ws.preview = workspace.Preview{Source: "README.md", Markdown: "# Document"}
	model.ws.loading = false
	click(t, tt, "Browser")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Document") && tt.HasText("Clear browsing data")
	}, "the document preview")
	click(t, tt, "Clear browsing data")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Browsing data cleared: the cookies and site data of this panel are gone.")
	}, "the notice above the document")
	if host.cleared != 1 {
		t.Fatalf("ClearBrowsingData called %d times, want 1", host.cleared)
	}
}

// TestRefuseDownloadDropsAStaleStop checks a refused download clears the stop
// flag so the next real failure is still reported.
func TestRefuseDownloadDropsAStaleStop(t *testing.T) {
	model, _ := newTestWindow(t)
	model.web.stopping = true
	if got := model.browserRefuseDownload("report.csv"); got {
		t.Fatal("browserRefuseDownload accepted a download, want false")
	}
	if model.web.stopping {
		t.Fatal("stopping stayed true after refusing a download")
	}
	if model.web.state.Notice() == "" {
		t.Fatal("refusing a download left no notice")
	}
}

// TestSyncDraftPrefersThePageUnderTheDocument fills an empty address bar with
// the web page the document covers, not the document path.
func TestSyncDraftPrefersThePageUnderTheDocument(t *testing.T) {
	model, _ := newTestWindow(t)
	model.web.document = true
	model.ws.preview = workspace.Preview{Source: "docs/README.md", Markdown: "# Document"}
	if err := model.shell.Deck().Browser().Navigate("https://under.example/page"); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	model.web.draft.Set("")
	model.browserSyncDraft()
	if got := model.web.draft.Peek(); got != "https://under.example/page" {
		t.Fatalf("draft = %q, want the page under the document", got)
	}
}

// TestSwitchingProjectResetsTheBrowserDocument clears the document preview
// when the window moves to another project.
func TestSwitchingProjectResetsTheBrowserDocument(t *testing.T) {
	model, _ := newTestWindow(t)
	model.web.document = true
	root := filepath.Join(t.TempDir(), "next-project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	model.setRoot(root)
	if model.web.document {
		t.Fatal("setRoot kept the document preview of the old project")
	}
}

// TestSwitchingProjectLeavesAnEmptyAddressBarEmpty switches project while the
// page under the document is about:blank and checks the address bar is cleared
// instead of showing about:blank.
func TestSwitchingProjectLeavesAnEmptyAddressBarEmpty(t *testing.T) {
	model, _ := newTestWindow(t)
	model.web.document = true
	model.web.state.Commit("about:blank")
	model.browserShowAddress("about:blank")
	root := filepath.Join(t.TempDir(), "next-project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	model.setRoot(root)
	if got := model.web.draft.Peek(); got != "" {
		t.Fatalf("address bar = %q, want empty after leaving about:blank", got)
	}
	if got := model.web.shown; got != "" {
		t.Fatalf("shown address = %q, want empty after leaving about:blank", got)
	}
}

// TestRefusedDownloadKeepsALateFailureQuiet covers the failure the engine
// reports for the navigation that became a refused download: it must not turn
// the page's notice into an error.
func TestRefusedDownloadKeepsALateFailureQuiet(t *testing.T) {
	model, _ := newTestWindow(t)
	model.web.stopping = true
	model.browserRefuseDownload("report.csv")
	model.browserFailed("https://example.test/report.csv", "net::ERR_ABORTED")
	if got := model.web.state.Failure(); got != "" {
		t.Fatalf("a refused download reported a failure: %q", got)
	}
	if got := model.web.state.Notice(); !strings.Contains(got, "report.csv") {
		t.Fatalf("notice = %q, want the download notice", got)
	}
}
