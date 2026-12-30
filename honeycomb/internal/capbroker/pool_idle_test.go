package capbroker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeClock is a race-safe injectable clock for the idle timeout tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// blockingUpstream stalls ListTools and Ping until it is released, so a test
// can call EvictIdle while a request is still running.
type blockingUpstream struct {
	mu      sync.Mutex
	tools   []ToolDescriptor
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	closes  int
}

func newBlockingUpstream(tools []ToolDescriptor) *blockingUpstream {
	return &blockingUpstream{
		tools:   tools,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (b *blockingUpstream) ListTools(context.Context) ([]ToolDescriptor, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return append([]ToolDescriptor(nil), b.tools...), nil
}

func (b *blockingUpstream) CallTool(context.Context, string, map[string]any) (ToolResult, error) {
	return TextResult("ok"), nil
}

func (b *blockingUpstream) Ping(context.Context) error {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return nil
}

func (b *blockingUpstream) Close() error {
	b.mu.Lock()
	b.closes++
	b.mu.Unlock()
	return nil
}

func (b *blockingUpstream) closeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closes
}

// setTools changes the tool list handed to later launches of one server.
func (l *mockLauncher) setTools(name string, tools []ToolDescriptor) {
	l.mu.Lock()
	l.tools[name] = tools
	l.mu.Unlock()
}

func toolNamesOf(tools []ToolDescriptor) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestPoolEvictIdleClosesUnusedUpstream(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Minute), WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if got := pool.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after ListTools = %d, want 1", got)
	}
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle before the timeout = %d, want 0", got)
	}

	clock.Advance(time.Minute)

	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle after the timeout = %d, want 1", got)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 1 {
		t.Fatalf("upstream close calls = %d, want 1", got)
	}
	if got := pool.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after eviction = %d, want 0", got)
	}
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("second EvictIdle = %d, want 0", got)
	}
}

func TestPoolEvictIdleDisabledByDefault(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec}, WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	clock.Advance(24 * time.Hour)

	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle without an idle timeout = %d, want 0", got)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 0 {
		t.Fatalf("upstream close calls = %d, want 0", got)
	}
	if got := pool.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount = %d, want 1", got)
	}
}

func TestPoolSetIdleTTLEnablesAndDisablesSleep(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec}, WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle before SetIdleTTL = %d, want 0", got)
	}

	pool.SetIdleTTL(time.Minute)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle after SetIdleTTL = %d, want 1", got)
	}

	// Disabling the timeout leaves the evicted entry asleep: ListTools keeps
	// answering from the remembered schema, so only a real CallTool wakes the
	// upstream again.
	pool.SetIdleTTL(0)
	sleeping, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("ListTools while sleeping: %v", err)
	}
	if got := toolNamesOf(sleeping); len(got) != 1 || got[0] != "list_issues" {
		t.Fatalf("tools while sleeping = %v, want [list_issues]", got)
	}
	if got := pool.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount while sleeping = %d, want 0", got)
	}
	if _, err := pool.CallTool(context.Background(), "github", "list_issues", nil); err != nil {
		t.Fatalf("CallTool after disabling sleep: %v", err)
	}
	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle after SetIdleTTL(0) = %d, want 0", got)
	}
	if got := pool.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount = %d, want 1", got)
	}
}

func TestPoolSleepingEntryServesKnownToolsWithoutWaking(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}, {Name: "create_issue"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Minute), WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	clock.Advance(2 * time.Minute)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle = %d, want 1", got)
	}

	sleeping, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("ListTools while sleeping: %v", err)
	}
	if got := toolNamesOf(sleeping); len(got) != 2 || got[0] != "list_issues" || got[1] != "create_issue" {
		t.Fatalf("tools while sleeping = %v, want [list_issues create_issue]", got)
	}
	if got := launcher.launchCount(); got != 1 {
		t.Fatalf("launches while sleeping = %d, want 1", got)
	}
	if got := launcher.firstUpstream().listCountValue(); got != 1 {
		t.Fatalf("upstream tools/list calls = %d, want 1", got)
	}

	sleeping[0].Name = "tampered"
	again, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("second ListTools while sleeping: %v", err)
	}
	if got := again[0].Name; got != "list_issues" {
		t.Fatalf("cached tool name = %q, want the cached schema to be a copy", got)
	}

	if _, err := pool.CallTool(context.Background(), "github", "list_issues", nil); err != nil {
		t.Fatalf("CallTool while sleeping: %v", err)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches after CallTool = %d, want 2", got)
	}
	upstreams := launcher.upstreams()
	if got := upstreams[1].callCount(); got != 1 {
		t.Fatalf("calls on the woken upstream = %d, want 1", got)
	}
	if got := pool.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount after wake = %d, want 1", got)
	}
}

func TestPoolEvictIdleKeepsInFlightCallTool(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	launcher.configure = func(_ int, upstream *mockUpstream) {
		upstream.handler = func(name string, _ map[string]any) (ToolResult, error) {
			once.Do(func() { close(started) })
			<-release
			return TextResult("ok:" + name), nil
		}
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Second), WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	clock.Advance(time.Hour)

	done := make(chan error, 1)
	go func() {
		_, err := pool.CallTool(context.Background(), "github", "list_issues", nil)
		done <- err
	}()
	<-started

	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle during an in-flight CallTool = %d, want 0", got)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 0 {
		t.Fatalf("upstream close calls during the call = %d, want 0", got)
	}
	if got := pool.ActiveCount(); got != 1 {
		t.Fatalf("ActiveCount during the call = %d, want 1", got)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if got := launcher.launchCount(); got != 1 {
		t.Fatalf("launches during the call = %d, want 1", got)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 0 {
		t.Fatalf("upstream close calls after the call = %d, want 0", got)
	}

	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle after the call finished = %d, want 1", got)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 1 {
		t.Fatalf("upstream close calls = %d, want 1", got)
	}
}

func TestPoolEvictIdleKeepsInFlightListTools(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	upstream := newBlockingUpstream([]ToolDescriptor{{Name: "slow_tool"}})
	launcher := Launcher(func(context.Context, protocol.MCPServerSpec) (Upstream, error) {
		return upstream, nil
	})
	pool := newTestPool(t, launcher, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Second), WithPoolClock(clock.Now))
	defer pool.Close()

	done := make(chan error, 1)
	go func() {
		_, err := pool.ListTools(context.Background(), "github")
		done <- err
	}()
	<-upstream.entered

	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle during an in-flight ListTools = %d, want 0", got)
	}
	if got := upstream.closeCount(); got != 0 {
		t.Fatalf("upstream close calls during the call = %d, want 0", got)
	}

	close(upstream.release)
	if err := <-done; err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle after the call finished = %d, want 1", got)
	}
	if got := upstream.closeCount(); got != 1 {
		t.Fatalf("upstream close calls = %d, want 1", got)
	}
}

func TestPoolEvictIdleKeepsInFlightPing(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	upstream := newBlockingUpstream([]ToolDescriptor{{Name: "slow_tool"}})
	launcher := Launcher(func(context.Context, protocol.MCPServerSpec) (Upstream, error) {
		return upstream, nil
	})
	pool := newTestPool(t, launcher, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Second), WithPoolClock(clock.Now))
	defer pool.Close()

	done := make(chan []HealthStatus, 1)
	go func() {
		done <- pool.HealthCheck(context.Background())
	}()
	<-upstream.entered

	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 0 {
		t.Fatalf("EvictIdle during an in-flight Ping = %d, want 0", got)
	}
	if got := upstream.closeCount(); got != 0 {
		t.Fatalf("upstream close calls during the ping = %d, want 0", got)
	}

	close(upstream.release)
	statuses := <-done
	if len(statuses) != 1 || !statuses[0].Healthy {
		t.Fatalf("HealthCheck statuses = %+v, want one healthy server", statuses)
	}

	clock.Advance(time.Hour)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle after the ping finished = %d, want 1", got)
	}
	if got := upstream.closeCount(); got != 1 {
		t.Fatalf("upstream close calls = %d, want 1", got)
	}
}

func TestPoolDropClearsKnownTools(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Minute), WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	launcher.firstUpstream().setListErr(errors.New("mock upstream: transport down"))
	launcher.setTools("github", []ToolDescriptor{{Name: "fresh_tool"}})
	// Expire the tool cache so the next ListTools hits the broken upstream.
	clock.Advance(31 * time.Second)

	if _, err := pool.ListTools(context.Background(), "github"); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("ListTools on a broken upstream = %v, want ErrUpstreamDown", err)
	}

	tools, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("ListTools after the drop: %v", err)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches after the drop = %d, want 2", got)
	}
	if got := toolNamesOf(tools); len(got) != 1 || got[0] != "fresh_tool" {
		t.Fatalf("tools after the drop = %v, want [fresh_tool]", got)
	}
}

func TestPoolResetClearsKnownTools(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(time.Minute), WithPoolClock(clock.Now))
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	clock.Advance(2 * time.Minute)
	if got := pool.EvictIdle(); got != 1 {
		t.Fatalf("EvictIdle = %d, want 1", got)
	}

	launcher.setTools("github", []ToolDescriptor{{Name: "fresh_tool"}})
	changed := testSpec(t, "github", []string{"domain:code"}, false)
	if err := pool.Reconcile([]protocol.MCPServerSpec{changed}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	tools, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("ListTools after Reconcile: %v", err)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches after Reconcile = %d, want 2", got)
	}
	if got := toolNamesOf(tools); len(got) != 1 || got[0] != "fresh_tool" {
		t.Fatalf("tools after Reconcile = %v, want [fresh_tool]", got)
	}
}

func TestPoolIdleEvictionIsSafeUnderConcurrentUse(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithIdleTTL(20*time.Millisecond), WithPoolClock(clock.Now))
	defer pool.Close()

	stop := make(chan struct{})
	var advancer sync.WaitGroup
	advancer.Add(1)
	go func() {
		defer advancer.Done()
		for {
			select {
			case <-stop:
				return
			default:
				clock.Advance(5 * time.Millisecond)
			}
		}
	}()

	var workers sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			for i := 0; i < 40; i++ {
				switch (worker + i) % 3 {
				case 0:
					pool.EvictIdle()
				case 1:
					if _, err := pool.ListTools(context.Background(), "github"); err != nil {
						t.Errorf("ListTools: %v", err)
					}
				default:
					if _, err := pool.CallTool(context.Background(), "github", "list_issues", nil); err != nil {
						t.Errorf("CallTool: %v", err)
					}
				}
			}
		}(worker)
	}
	workers.Wait()
	close(stop)
	advancer.Wait()

	clock.Advance(time.Hour)
	active := pool.ActiveCount()
	if got := pool.EvictIdle(); got != active {
		t.Fatalf("EvictIdle = %d, want %d (every live upstream)", got, active)
	}
	if got := pool.ActiveCount(); got != 0 {
		t.Fatalf("ActiveCount after the final eviction = %d, want 0", got)
	}
}
