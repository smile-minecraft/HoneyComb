package studio

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// followedDaemon is a window over a real daemon that a test can end and bring
// back.
type followedDaemon struct {
	t      *testing.T
	daemon *daemontest.Daemon
	model  *Model
	tt     *ui.Tester
	// asked receives a value whenever the window starts the daemon, and ready
	// lets that start finish.
	asked chan struct{}
	ready chan struct{}
}

func followDaemon(t *testing.T, flags ...string) *followedDaemon {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix socket daemon tests require POSIX")
	}
	socketDir, err := os.MkdirTemp("", "hcs-lost-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	f := &followedDaemon{t: t, asked: make(chan struct{}, 8), ready: make(chan struct{}, 8)}
	f.daemon = daemontest.StartIn(t, daemontest.Binary(t), t.TempDir(), filepath.Join(socketDir, "hc.sock"), flags...)
	f.model, err = Open(daemontest.Context(t), Options{
		Platform: app.PlatformMacOS, Link: f.dial(), DataDir: f.daemon.DataDir,
		StartDaemon: func(ctx context.Context) (*daemonlink.Link, error) {
			f.asked <- struct{}{}
			select {
			case <-f.ready:
				return daemonlink.Dial(app.Endpoint{SocketPath: f.daemon.Socket}, 5*time.Second)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.model.Close)
	f.tt = ui.NewTesterWith(f.model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true})
	t.Cleanup(f.tt.Close)
	f.tt.Frame()
	return f
}

func (f *followedDaemon) dial() *daemonlink.Link {
	f.t.Helper()
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: f.daemon.Socket}, 5*time.Second)
	if err != nil {
		f.t.Fatal(err)
	}
	return link
}

// restart brings the daemon back in its data directory and lets the start the
// window waits for finish.
func (f *followedDaemon) restart(flags ...string) {
	f.t.Helper()
	f.daemon = daemontest.StartIn(f.t, daemontest.Binary(f.t), f.daemon.DataDir, f.daemon.Socket, flags...)
	f.ready <- struct{}{}
}

// follows proves that the window sees what happens on the daemon now.
func (f *followedDaemon) follows(title string) {
	f.t.Helper()
	waitUntil(f.t, f.tt, 10*time.Second, func() bool { return f.model.ServiceState() == serviceConnected }, "the window reaches the daemon again")
	if f.tt.HasText("Background service: Connected") {
		f.t.Error("the notice about the lost daemon stays")
	}
	link := f.dial()
	defer func() { _ = link.Close() }()
	ctx := daemontest.Context(f.t)
	var project daemonlink.Project
	if err := link.Call(ctx, daemonlink.MethodProjectRegister, map[string]string{"name": title, "rootPath": f.t.TempDir()}, &project); err != nil {
		f.t.Fatal(err)
	}
	waitUntil(f.t, f.tt, 5*time.Second, func() bool {
		for _, known := range f.model.Snapshot().Projects {
			if known.ID == project.ID {
				return true
			}
		}
		return false
	}, "the window shows what happened after the restart")
}

// asks counts the starts the window asked for within the pause.
func (f *followedDaemon) asks(pause time.Duration) int {
	f.t.Helper()
	count := 0
	for end := time.Now().Add(pause); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		f.tt.Frame()
		select {
		case <-f.asked:
			count++
		default:
		}
	}
	return count
}

// TestACrashedDaemonIsStartedAgain kills the daemon a Studio started. The
// window says so, starts it again and goes on with what the new one tells.
func TestACrashedDaemonIsStartedAgain(t *testing.T) {
	f := followDaemon(t, "-managed")
	if got := f.model.ServiceState(); got != serviceConnected {
		t.Fatalf("service state = %q before anything happened", got)
	}
	f.daemon.Kill()
	waitUntil(t, f.tt, 5*time.Second, func() bool { return len(f.asked) == 1 }, "the window starts the daemon again")
	f.tt.Frame()
	if !f.tt.HasText("Background service: Starting") {
		t.Errorf("the window does not say that the daemon is starting again: %q", f.tt.Texts())
	}
	f.restart("-managed")
	f.follows("After the crash")
}

// TestADaemonOfTheUserIsTheirsToStart kills a daemon the user runs. The window
// says so and leaves it alone until the user presses the button.
func TestADaemonOfTheUserIsTheirsToStart(t *testing.T) {
	f := followDaemon(t)
	f.daemon.Kill()
	waitUntil(t, f.tt, 5*time.Second, func() bool { return f.tt.HasText("Background service: Offline") }, "the window says that the daemon is gone")
	if got := f.asks(300 * time.Millisecond); got != 0 {
		t.Fatalf("the window started the daemon of the user %d times", got)
	}
	press(t, f.tt, "Start the background service again")
	waitUntil(t, f.tt, 5*time.Second, func() bool { return len(f.asked) == 1 }, "the button starts the daemon")
	f.restart()
	f.follows("After the button")
}

// TestADaemonThatKeepsEndingIsLeftAlone crashes the daemon more often than the
// window starts it by itself.
func TestADaemonThatKeepsEndingIsLeftAlone(t *testing.T) {
	f := followDaemon(t, "-managed")
	f.model.daemon.lost.pauses = []time.Duration{0}
	f.daemon.Kill()
	waitUntil(t, f.tt, 5*time.Second, func() bool { return len(f.asked) == 1 }, "the window starts the daemon again")
	<-f.asked
	f.restart("-managed")
	f.follows("Between two crashes")
	f.daemon.Kill()
	waitUntil(t, f.tt, 5*time.Second, func() bool { return f.tt.HasText("Background service: Offline") }, "the window gives up")
	if got := f.asks(300 * time.Millisecond); got != 0 {
		t.Errorf("the window started a daemon that keeps ending %d more times", got)
	}
	if got := f.model.ServiceDetail(); !strings.Contains(got, "keeps stopping") || !strings.Contains(got, "honeycombd.log") {
		t.Errorf("service detail = %q, want the reason and the log", got)
	}
}

// TestQuittingDoesNotStartTheDaemonAgain ends the daemon the way quitting does.
func TestQuittingDoesNotStartTheDaemonAgain(t *testing.T) {
	f := followDaemon(t, "-managed")
	f.model.StopFollowing()
	f.daemon.Kill()
	if got := f.asks(lostDaemonGrace + 500*time.Millisecond); got != 0 {
		t.Errorf("a window that is closing started the daemon %d times", got)
	}
}
