package sandbox

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// heavyTestGuard is a minimal heavy execution guard of the test: it bounds the
// commands it admits by capacity, counts the acquisitions it made and remembers
// the labels it was asked for.
type heavyTestGuard struct {
	slots chan struct{}

	mu       sync.Mutex
	acquires int
	queued   int
	labels   []string
}

func newHeavyTestGuard(capacity int) *heavyTestGuard {
	return &heavyTestGuard{slots: make(chan struct{}, capacity)}
}

func (g *heavyTestGuard) Acquire(ctx context.Context, label string) (func(), error) {
	select {
	case g.slots <- struct{}{}:
	default:
		g.noteQueue(1)
		select {
		case g.slots <- struct{}{}:
			g.noteQueue(-1)
		case <-ctx.Done():
			g.noteQueue(-1)
			return nil, ctx.Err()
		}
	}
	g.mu.Lock()
	g.acquires++
	g.labels = append(g.labels, label)
	g.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { <-g.slots }) }, nil
}

func (g *heavyTestGuard) noteQueue(delta int) {
	g.mu.Lock()
	g.queued += delta
	g.mu.Unlock()
}

func (g *heavyTestGuard) counts() (acquires int, queued int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.acquires, g.queued
}

func (g *heavyTestGuard) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.labels...)
}

// hold takes the only slot of a one slot guard so a following acquisition has to
// queue.
func (g *heavyTestGuard) hold(t *testing.T) func() {
	t.Helper()
	release, err := g.Acquire(context.Background(), "held")
	if err != nil {
		t.Fatalf("hold the slot: %v", err)
	}
	return release
}

// waitForQueued waits until the guard reports one waiter.
func (g *heavyTestGuard) waitForQueued(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, queued := g.counts()
		if queued > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no caller ever queued for the heavy execution slot")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestIsHeavyPresetClassifiesCompileAndTestCommands(t *testing.T) {
	cases := []struct {
		args  []string
		heavy bool
	}{
		{[]string{"go", "test", "./..."}, true},
		{[]string{"go", "build", "./..."}, true},
		{[]string{"go", "vet", "./..."}, true},
		{[]string{"go", "run", "./cmd/hc"}, true},
		{[]string{"/usr/local/go/bin/go", "Test", "./..."}, true},
		{[]string{"go", "env", "GOCACHE"}, false},
		{[]string{"go", "fmt", "./..."}, false},
		{[]string{"go"}, false},
		{[]string{"make"}, true},
		{[]string{"cmake", "--build", "build"}, true},
		{[]string{"cargo", "test"}, true},
		{[]string{"cargo", "fmt"}, false},
		{[]string{"npm", "run", "build"}, true},
		{[]string{"npm", "test"}, true},
		{[]string{"pnpm", "test"}, true},
		{[]string{"npx", "tsc", "-p", "."}, true},
		{[]string{"bunx", "vitest", "run"}, true},
		{[]string{"swift", "test"}, true},
		{[]string{"pytest", "-q"}, true},
		{[]string{"jest", "--ci"}, true},
		{[]string{"tsc", "-p", "."}, true},
		{[]string{"eslint", "."}, true},
		{[]string{"ruff", "check"}, true},
		{[]string{"ruff", "format"}, false},
		{[]string{"python3", "-m", "pytest"}, true},
		{[]string{"python3", "-m", "mypy", "."}, true},
		{[]string{"python3", "scripts/check.py"}, false},
		{[]string{"python3", "-c", "print(1)"}, false},
		{[]string{"uv", "run", "pytest"}, true},
		{[]string{"dotnet", "test"}, true},
		{[]string{"gofmt", "-l", "."}, false},
		{[]string{"echo", "go test"}, false},
		{[]string{"sh", "-c", "go test ./..."}, false},
		{[]string{"cat", "Makefile"}, false},
		{nil, false},
		{[]string{""}, false},
	}
	for _, tc := range cases {
		if got := IsHeavyPreset(tc.args); got != tc.heavy {
			t.Errorf("IsHeavyPreset(%q) = %t, want %t", tc.args, got, tc.heavy)
		}
	}
}

func TestHeavyExecLabelNamesProgramAndSubcommand(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"go", "test", "./..."}, "preset go test"},
		{[]string{"/usr/local/bin/go.exe", "vet"}, "preset go vet"},
		{[]string{"make", "verify"}, "preset make verify"},
		{[]string{"make"}, "preset make"},
		{nil, "preset"},
	}
	for _, tc := range cases {
		if got := HeavyExecLabel(tc.args); got != tc.want {
			t.Errorf("HeavyExecLabel(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// heavyPolicyHarness is a runner whose policy allows the heavy presets of the
// tests, so a heavy command reaches the guard instead of a policy refusal.
func heavyPolicyHarness(t *testing.T, guard HeavyExecGuard) testHarness {
	t.Helper()
	h := newTestHarness(t, func(p *Policy) {
		p.AllowedPresets = append(p.AllowedPresets, "go test", "go vet", "go build", "make")
	})
	h.runner.SetHeavyExecGuard(guard)
	return h
}

func TestRunnerHeavyPresetTakesASlotBeforeItStarts(t *testing.T) {
	guard := newHeavyTestGuard(2)
	h := heavyPolicyHarness(t, guard)

	// Execute runs into the OS isolation probe of this host, which may refuse
	// the command; the slot is taken before that, which is what this test is
	// about.
	_, _ = h.runner.Execute(context.Background(), []string{"go", "vet", "."}, nil, "")

	acquires, queued := guard.counts()
	if acquires != 1 {
		t.Fatalf("heavy presets acquired %d slots, want 1", acquires)
	}
	if queued != 0 {
		t.Fatalf("queued = %d after the run, want 0", queued)
	}
	if labels := guard.seen(); !slices.Equal(labels, []string{"preset go vet"}) {
		t.Fatalf("guard was asked for %q, want the labelled preset", labels)
	}
}

func TestRunnerLightPresetRunsWithoutASlot(t *testing.T) {
	guard := newHeavyTestGuard(1)
	h := heavyPolicyHarness(t, guard)
	release := guard.hold(t)
	defer release()

	_, _ = h.runner.Execute(context.Background(), []string{"echo", "hi"}, nil, "")

	if acquires, _ := guard.counts(); acquires != 1 {
		t.Fatalf("a light preset acquired a heavy slot: acquires = %d, want only the held one", acquires)
	}
	if labels := guard.seen(); !slices.Equal(labels, []string{"held"}) {
		t.Fatalf("guard was asked for %q, want only the held slot", labels)
	}
}

func TestRunnerHeavyPresetQueuesBehindAHeldSlot(t *testing.T) {
	guard := newHeavyTestGuard(1)
	h := heavyPolicyHarness(t, guard)
	release := guard.hold(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.runner.Execute(context.Background(), []string{"go", "build", "./..."}, nil, "")
	}()

	guard.waitForQueued(t)
	if acquires, _ := guard.counts(); acquires != 1 {
		t.Fatalf("a heavy preset started while the only slot was held: acquires = %d", acquires)
	}
	select {
	case <-done:
		t.Fatal("the heavy preset returned while it was queued for a slot")
	default:
	}

	release()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the heavy preset never ran after the slot was released")
	}
	if acquires, queued := guard.counts(); acquires != 2 || queued != 0 {
		t.Fatalf("after the run acquires = %d and queued = %d, want 2 and 0", acquires, queued)
	}
}

func TestRunnerHeavyPresetWaitHonorsACanceledContext(t *testing.T) {
	guard := newHeavyTestGuard(1)
	h := heavyPolicyHarness(t, guard)
	release := guard.hold(t)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err := h.runner.Execute(ctx, []string{"go", "test", "./..."}, nil, "")
	if !errors.Is(err, ErrHeavyExecCanceled) {
		t.Fatalf("Execute() error = %v, want ErrHeavyExecCanceled", err)
	}
	if acquires, queued := guard.counts(); acquires != 1 || queued != 0 {
		t.Fatalf("a canceled wait left acquires = %d and queued = %d, want 1 and 0", acquires, queued)
	}
}

func TestProcessHeavyExecGuardAppliesToRunnersWithoutTheirOwn(t *testing.T) {
	guard := newHeavyTestGuard(1)
	restore := SetProcessHeavyExecGuard(guard)
	defer restore()

	if ProcessHeavyExecGuard() == nil {
		t.Fatal("ProcessHeavyExecGuard() = nil after installing a guard")
	}
	h := newTestHarness(t, func(p *Policy) {
		p.AllowedPresets = append(p.AllowedPresets, "go test")
	})
	_, _ = h.runner.Execute(context.Background(), []string{"go", "test", "./..."}, nil, "")
	if acquires, _ := guard.counts(); acquires != 1 {
		t.Fatalf("the process guard admitted %d heavy presets, want 1", acquires)
	}

	restore()
	if installed := ProcessHeavyExecGuard(); installed != nil {
		t.Fatalf("ProcessHeavyExecGuard() = %v after the restore, want nil", installed)
	}
}

func TestSetProcessHeavyExecGuardRestoresOnlyItsOwnGuard(t *testing.T) {
	base := newHeavyTestGuard(1)
	restoreBase := SetProcessHeavyExecGuard(base)
	defer restoreBase()

	newer := newHeavyTestGuard(1)
	restoreNewer := SetProcessHeavyExecGuard(newer)
	if ProcessHeavyExecGuard() != HeavyExecGuard(newer) {
		t.Fatal("the newer guard is not the one the process reports")
	}

	// A restore by an older install must not take the newer guard away.
	restoreBase()
	if ProcessHeavyExecGuard() != HeavyExecGuard(newer) {
		t.Fatal("the restore of an older install replaced the newer guard")
	}

	restoreNewer()
	if ProcessHeavyExecGuard() != HeavyExecGuard(base) {
		t.Fatal("the restore of the newer install did not put the previous guard back")
	}
}

// TestIsHeavyPresetSkipsTheValueOfAFlag pins that the scan for the subcommand
// steps over the value of a flag that takes one, so a directory or a manifest
// path is never mistaken for the subcommand and never hides a heavy command from
// the execution slot.
func TestIsHeavyPresetSkipsTheValueOfAFlag(t *testing.T) {
	cases := []struct {
		args  []string
		heavy bool
	}{
		{[]string{"go", "-C", "sub", "test", "./..."}, true},
		{[]string{"go", "-C", "sub", "version"}, false},
		{[]string{"npm", "--prefix", "web", "test"}, true},
		{[]string{"npm", "--prefix=web", "test"}, true},
		{[]string{"npm", "--prefix", "web", "install"}, true},
		{[]string{"npm", "--prefix", "web", "outdated"}, false},
		{[]string{"pnpm", "--dir", "web", "test"}, true},
		{[]string{"pnpm", "-C", "web", "test"}, true},
		{[]string{"pnpm", "--prefix=web", "run", "build"}, true},
		{[]string{"yarn", "--cwd", "web", "build"}, true},
		{[]string{"bun", "--cwd", "web", "test"}, true},
		{[]string{"cargo", "--manifest-path", "x/Cargo.toml", "test"}, true},
		{[]string{"cargo", "--manifest-path=x/Cargo.toml", "build"}, true},
		{[]string{"cargo", "--manifest-path", "x/Cargo.toml", "fmt"}, false},
		{[]string{"go", "version"}, false},
		{[]string{"npm", "outdated"}, false},
	}
	for _, tc := range cases {
		if got := IsHeavyPreset(tc.args); got != tc.heavy {
			t.Errorf("IsHeavyPreset(%q) = %t, want %t", tc.args, got, tc.heavy)
		}
	}
}

// TestHeavyExecLabelNamesTheSubcommandBehindAFlag pins the label of a command
// that names its directory before its subcommand.
func TestHeavyExecLabelNamesTheSubcommandBehindAFlag(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"go", "-C", "sub", "test", "./..."}, "preset go test"},
		{[]string{"npm", "--prefix=web", "test"}, "preset npm test"},
		{[]string{"cargo", "--manifest-path", "x/Cargo.toml", "clippy"}, "preset cargo clippy"},
	}
	for _, tc := range cases {
		if got := HeavyExecLabel(tc.args); got != tc.want {
			t.Errorf("HeavyExecLabel(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
