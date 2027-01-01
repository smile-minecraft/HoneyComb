package browser

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

// releasedView is the view Release drives in a test: it records what the panel
// asked of it, in order.
type releasedView struct {
	calls []string
}

func (v *releasedView) Native() ui.NativeWebView { return nil }
func (v *releasedView) Load(string) error        { v.calls = append(v.calls, "load"); return nil }
func (v *releasedView) Back()                    { v.calls = append(v.calls, "back") }
func (v *releasedView) Forward()                 { v.calls = append(v.calls, "forward") }
func (v *releasedView) Reload()                  { v.calls = append(v.calls, "reload") }
func (v *releasedView) Stop()                    { v.calls = append(v.calls, "stop") }
func (v *releasedView) CanGoBack() bool          { return false }
func (v *releasedView) CanGoForward() bool       { return false }
func (v *releasedView) URL() string              { return "" }
func (v *releasedView) IsLoading() bool          { return false }
func (v *releasedView) SetZoom(float64)          { v.calls = append(v.calls, "zoom") }
func (v *releasedView) Destroy()                 { v.calls = append(v.calls, "destroy") }

// TestReleaseStopsTheLoadThenDestroysTheView holds the order the panel gives a
// page back in: the load stops while the view is still there to stop it, and the
// view is destroyed after, which is what drops its delegates, its script message
// handlers and its web content process, and with them its memory.
func TestReleaseStopsTheLoadThenDestroysTheView(t *testing.T) {
	view := &releasedView{}
	Release(view)
	if want := []string{"stop", "destroy"}; !slices.Equal(view.calls, want) {
		t.Errorf("Release asked of the view %v, want %v", view.calls, want)
	}
}

// TestReleaseOfNoViewDoesNothing covers the panel that has no page open: a
// window that never opened the Browser surface releases nothing.
func TestReleaseOfNoViewDoesNothing(t *testing.T) {
	Release(nil)
}

func TestReleaseOfAViewThatAlreadyEnded(t *testing.T) {
	view := &releasedView{}
	Release(view)
	Release(view)
	if got := len(view.calls); got != 4 {
		t.Errorf("two releases asked of the view %v, want each to stop and destroy it", view.calls)
	}
}
