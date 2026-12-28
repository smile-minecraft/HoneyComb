package capbroker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestPoolReusesOneUpstreamAcrossSessions(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	const sessions = 10
	var wg sync.WaitGroup
	errCh := make(chan error, sessions)
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := pool.Acquire(context.Background(), "github")
			if err != nil {
				errCh <- err
				return
			}
			if _, err := conn.CallTool(context.Background(), "list_issues", map[string]any{"page": 1}); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent session call failed: %v", err)
	}
	if got := launcher.launchCount(); got != 1 {
		t.Fatalf("launches = %d, want 1 shared upstream", got)
	}
	upstream := launcher.firstUpstream()
	if got := upstream.callCount(); got != sessions {
		t.Fatalf("upstream calls = %d, want %d", got, sessions)
	}
}

func TestPoolToolListCache(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}, {Name: "create_issue"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer pool.Close()

	for i := 0; i < 3; i++ {
		tools, err := pool.ListTools(context.Background(), "github")
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		if len(tools) != 2 {
			t.Fatalf("tools = %d, want 2", len(tools))
		}
	}
	if got := launcher.firstUpstream().listCountValue(); got != 1 {
		t.Fatalf("upstream tools/list calls = %d, want 1 cached call", got)
	}

	uncachedLauncher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	uncached := newTestPool(t, uncachedLauncher.Launch, []protocol.MCPServerSpec{spec}, WithToolCacheTTL(0))
	defer uncached.Close()
	for i := 0; i < 3; i++ {
		if _, err := uncached.ListTools(context.Background(), "github"); err != nil {
			t.Fatalf("ListTools: %v", err)
		}
	}
	if got := uncachedLauncher.firstUpstream().listCountValue(); got != 3 {
		t.Fatalf("uncached upstream tools/list calls = %d, want 3", got)
	}
}

func TestPoolHealthCheckReconnectsFailedUpstream(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer pool.Close()

	if _, err := pool.Acquire(context.Background(), "github"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	first := launcher.firstUpstream()
	first.setPingErr(errors.New("ping timeout"))

	statuses := pool.HealthCheck(context.Background())
	if len(statuses) != 1 {
		t.Fatalf("statuses = %d, want 1", len(statuses))
	}
	status := statuses[0]
	if !status.Healthy {
		t.Fatalf("status = %+v, want healthy after reconnect", status)
	}
	if !status.Reconnected {
		t.Errorf("status.Reconnected = false, want true")
	}
	if status.Launches != 2 {
		t.Errorf("status.Launches = %d, want 2", status.Launches)
	}
	if status.Reconnects != 1 {
		t.Errorf("status.Reconnects = %d, want 1", status.Reconnects)
	}
	if status.Failures == 0 {
		t.Error("status.Failures = 0, want at least one recorded failure")
	}
	if got := first.closeCountValue(); got != 1 {
		t.Errorf("broken upstream close count = %d, want 1", got)
	}

	healthy := pool.HealthCheck(context.Background())
	if len(healthy) != 1 || !healthy[0].Healthy {
		t.Fatalf("second health check = %+v, want healthy", healthy)
	}
	if healthy[0].Reconnected {
		t.Error("second health check reported a reconnect without a failure")
	}
	if got := launcher.launchCount(); got != 2 {
		t.Errorf("launches = %d, want 2 (no extra relaunch)", got)
	}
}

func TestPoolCallToolReconnectsAfterTransportFailure(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.configure = func(attempt int, upstream *mockUpstream) {
		if attempt == 1 {
			upstream.setCallErr(errors.New("connection reset by peer"))
		}
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer pool.Close()

	result, err := pool.CallTool(context.Background(), "github", "list_issues", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "ok:list_issues" {
		t.Fatalf("result = %+v", result)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches = %d, want 2 (one relaunch)", got)
	}
	upstreams := launcher.upstreams()
	if got := upstreams[0].closeCountValue(); got != 1 {
		t.Errorf("first upstream close count = %d, want 1", got)
	}
	if got := upstreams[1].callCount(); got != 1 {
		t.Errorf("second upstream call count = %d, want 1", got)
	}
}

func TestPoolCallToolReturnsUpstreamDownWhenRelaunchFails(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.configure = func(attempt int, upstream *mockUpstream) {
		if attempt == 1 {
			upstream.setCallErr(errors.New("socket closed"))
		}
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer pool.Close()

	if _, err := pool.Acquire(context.Background(), "github"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	launcher.mu.Lock()
	launcher.failAll = true
	launcher.mu.Unlock()

	_, err := pool.CallTool(context.Background(), "github", "list_issues", nil)
	if err == nil {
		t.Fatal("CallTool = nil error, want ErrUpstreamDown")
	}
	if !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("error = %v, want ErrUpstreamDown", err)
	}
}

func TestPoolLaunchRetriesWithExponentialBackoff(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.mu.Lock()
	launcher.failNext = 2
	launcher.mu.Unlock()

	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec}, WithMaxAttempts(3))
	defer pool.Close()

	conn, err := pool.Acquire(context.Background(), "github")
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if conn == nil {
		t.Fatal("Acquire returned a nil upstream")
	}
	if got := launcher.attemptCount(); got != 3 {
		t.Fatalf("launch attempts = %d, want 3", got)
	}
	if got := launcher.launchCount(); got != 1 {
		t.Fatalf("successful launches = %d, want 1", got)
	}
}

func TestPoolLaunchGivesUpAfterMaxAttempts(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(nil)
	launcher.mu.Lock()
	launcher.failAll = true
	launcher.mu.Unlock()

	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec}, WithMaxAttempts(3))
	defer pool.Close()

	_, err := pool.Acquire(context.Background(), "github")
	if !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("Acquire error = %v, want ErrUpstreamDown", err)
	}
	if got := launcher.attemptCount(); got != 3 {
		t.Fatalf("launch attempts = %d, want 3", got)
	}
	statuses := pool.Snapshot()
	if len(statuses) != 1 || statuses[0].Healthy {
		t.Fatalf("snapshot = %+v, want one unhealthy server", statuses)
	}
	if statuses[0].Failures != 3 {
		t.Errorf("snapshot failures = %d, want 3", statuses[0].Failures)
	}
}

func TestPoolUnknownServerAndClose(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})

	if _, err := pool.Acquire(context.Background(), "nope"); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("Acquire(unknown) = %v, want ErrUnknownServer", err)
	}
	if _, err := pool.ListTools(context.Background(), "nope"); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("ListTools(unknown) = %v, want ErrUnknownServer", err)
	}
	if _, err := pool.CallTool(context.Background(), "nope", "x", nil); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("CallTool(unknown) = %v, want ErrUnknownServer", err)
	}
	if names := pool.Names(); len(names) != 1 || names[0] != "github" {
		t.Fatalf("Names = %v", names)
	}
	if got, ok := pool.Spec("github"); !ok || got.Name != "github" {
		t.Fatalf("Spec(github) = %+v, ok=%v", got, ok)
	}

	if _, err := pool.Acquire(context.Background(), "github"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := launcher.firstUpstream().closeCountValue(); got != 1 {
		t.Fatalf("upstream close count = %d, want 1", got)
	}
	if _, err := pool.Acquire(context.Background(), "github"); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("Acquire after Close = %v, want ErrPoolClosed", err)
	}
}

func TestPoolWithoutLauncher(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	pool, err := NewPool(nil, []protocol.MCPServerSpec{spec})
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Acquire(context.Background(), "github"); !errors.Is(err, ErrNoLauncher) {
		t.Fatalf("Acquire = %v, want ErrNoLauncher", err)
	}
}

func TestPoolRejectsInvalidSpecs(t *testing.T) {
	t.Parallel()
	t.Run("duplicate server", func(t *testing.T) {
		t.Parallel()
		spec := testSpec(t, "github", nil, false)
		if _, err := NewPool(nil, []protocol.MCPServerSpec{spec, spec}); err == nil {
			t.Fatal("expected an error for duplicate server names")
		}
	})
	t.Run("missing transport", func(t *testing.T) {
		t.Parallel()
		spec := protocol.MCPServerSpec{Name: "github"}
		if _, err := NewPool(nil, []protocol.MCPServerSpec{spec}); err == nil {
			t.Fatal("expected an error for a spec without command or url")
		}
	})
	t.Run("invalid scope", func(t *testing.T) {
		t.Parallel()
		spec := protocol.MCPServerSpec{Name: "github", Command: "mock", Scopes: []string{"role:overlord"}}
		if _, err := NewPool(nil, []protocol.MCPServerSpec{spec}); err == nil {
			t.Fatal("expected an error for an invalid scope")
		}
	})
}

func TestPoolListToolsDropsBrokenConnection(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(map[string][]ToolDescriptor{
		"github": {{Name: "list_issues"}},
	})
	launcher.configure = func(attempt int, upstream *mockUpstream) {
		if attempt == 1 {
			upstream.setListErr(errors.New("upstream handshake failed"))
		}
	}
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec})
	defer pool.Close()

	if _, err := pool.ListTools(context.Background(), "github"); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("ListTools = %v, want ErrUpstreamDown", err)
	}
	tools, err := pool.ListTools(context.Background(), "github")
	if err != nil {
		t.Fatalf("second ListTools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "list_issues" {
		t.Fatalf("tools = %+v", tools)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches = %d, want 2", got)
	}
}

func TestPoolHealthCheckRespectsContextCancellation(t *testing.T) {
	t.Parallel()
	spec := testSpec(t, "github", nil, false)
	launcher := newMockLauncher(nil)
	launcher.mu.Lock()
	launcher.failAll = true
	launcher.mu.Unlock()

	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{spec},
		WithMaxAttempts(1000), WithBaseBackoff(50*time.Millisecond))
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	statuses := pool.HealthCheck(ctx)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("HealthCheck blocked for %v instead of honouring the context", elapsed)
	}
	if len(statuses) != 1 || statuses[0].Healthy {
		t.Fatalf("statuses = %+v, want one unhealthy server", statuses)
	}
	if !strings.Contains(statuses[0].Error, "unavailable") && !strings.Contains(statuses[0].Error, "context") {
		t.Fatalf("status error = %q, want an availability or context error", statuses[0].Error)
	}
}
func TestPoolReconcileKeepsUntouchedConnections(t *testing.T) {
	t.Parallel()
	alpha := testSpec(t, "alpha", []string{"domain:dev"}, false)
	beta := testSpec(t, "beta", []string{"domain:dev"}, true)
	launcher := newMockLauncher(nil)
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{alpha, beta})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	connAlpha, err := pool.Acquire(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Acquire alpha: %v", err)
	}
	connBeta, err := pool.Acquire(context.Background(), "beta")
	if err != nil {
		t.Fatalf("Acquire beta: %v", err)
	}
	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches = %d, want 2", got)
	}

	if err := pool.Reconcile([]protocol.MCPServerSpec{beta, alpha}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	if got := launcher.launchCount(); got != 2 {
		t.Fatalf("launches after Reconcile = %d, want the existing connections to be kept", got)
	}
	for _, upstream := range launcher.upstreams() {
		if got := upstream.closeCountValue(); got != 0 {
			t.Fatalf("upstream close count = %d, want 0 for an unchanged spec", got)
		}
	}
	again, err := pool.Acquire(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Acquire alpha after Reconcile: %v", err)
	}
	if again != connAlpha {
		t.Fatal("alpha was relaunched even though its spec did not change")
	}
	again, err = pool.Acquire(context.Background(), "beta")
	if err != nil {
		t.Fatalf("Acquire beta after Reconcile: %v", err)
	}
	if again != connBeta {
		t.Fatal("beta was relaunched even though its spec did not change")
	}
	if got := pool.Names(); len(got) != 2 || got[0] != "beta" || got[1] != "alpha" {
		t.Fatalf("Names after Reconcile = %v, want the declaration order of the new specs", got)
	}
}

func TestPoolReconcileAddsUpdatesAndRemovesServers(t *testing.T) {
	t.Parallel()
	alpha := testSpec(t, "alpha", []string{"domain:dev"}, false)
	beta := testSpec(t, "beta", []string{"domain:dev"}, false)
	launcher := newMockLauncher(nil)
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{alpha, beta})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	connAlpha, err := pool.Acquire(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Acquire alpha: %v", err)
	}
	connBeta, err := pool.Acquire(context.Background(), "beta")
	if err != nil {
		t.Fatalf("Acquire beta: %v", err)
	}

	gamma := testSpec(t, "gamma", []string{"domain:dev"}, true)
	if err := pool.Reconcile([]protocol.MCPServerSpec{beta, gamma}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	if got := pool.Names(); len(got) != 2 || got[0] != "beta" || got[1] != "gamma" {
		t.Fatalf("Names after Reconcile = %v, want [beta gamma]", got)
	}
	if _, ok := pool.Spec("alpha"); ok {
		t.Fatal("removed server alpha is still pooled")
	}
	if _, err := pool.Acquire(context.Background(), "alpha"); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("Acquire of a removed server = %v, want ErrUnknownServer", err)
	}
	if got := upstreamFor(t, launcher, alpha.Name).closeCountValue(); got != 1 {
		t.Fatalf("removed server close count = %d, want 1", got)
	}
	if got := upstreamFor(t, launcher, beta.Name).closeCountValue(); got != 0 {
		t.Fatalf("untouched server close count = %d, want 0", got)
	}
	kept, err := pool.Acquire(context.Background(), "beta")
	if err != nil {
		t.Fatalf("Acquire beta after Reconcile: %v", err)
	}
	if kept != connBeta {
		t.Fatal("beta was relaunched even though it stayed in the pool")
	}
	added, err := pool.Acquire(context.Background(), "gamma")
	if err != nil {
		t.Fatalf("Acquire gamma after Reconcile: %v", err)
	}
	if added == connAlpha {
		t.Fatal("gamma reused the connection of a removed server")
	}

	// A spec change closes the old connection and rebuilds the entry.
	updated := gamma
	updated.Command = "mock-upstream-v2"
	if err := pool.Reconcile([]protocol.MCPServerSpec{beta, updated}); err != nil {
		t.Fatalf("Reconcile after spec change: %v", err)
	}
	if got := upstreamFor(t, launcher, gamma.Name).closeCountValue(); got != 1 {
		t.Fatalf("replaced server close count = %d, want 1", got)
	}
	spec, ok := pool.Spec("gamma")
	if !ok || spec.Command != "mock-upstream-v2" {
		t.Fatalf("Spec gamma after Reconcile = %+v (ok=%v), want the new command", spec, ok)
	}
	rebuilt, err := pool.Acquire(context.Background(), "gamma")
	if err != nil {
		t.Fatalf("Acquire gamma after spec change: %v", err)
	}
	if rebuilt == added {
		t.Fatal("gamma kept the connection of the replaced spec")
	}
	if got := upstreamFor(t, launcher, beta.Name).closeCountValue(); got != 0 {
		t.Fatalf("untouched server close count = %d, want 0 after the spec change", got)
	}
}

func TestPoolReconcileFailsClosedOnInvalidBatch(t *testing.T) {
	t.Parallel()
	alpha := testSpec(t, "alpha", []string{"domain:dev"}, false)
	launcher := newMockLauncher(nil)
	pool := newTestPool(t, launcher.Launch, []protocol.MCPServerSpec{alpha})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	conn, err := pool.Acquire(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Acquire alpha: %v", err)
	}

	broken := []protocol.MCPServerSpec{
		alpha,
		{Name: "missing-transport", Scopes: []string{"domain:dev"}},
	}
	if err := pool.Reconcile(broken); err == nil {
		t.Fatal("Reconcile accepted a spec without command or url")
	}
	duplicated := []protocol.MCPServerSpec{alpha, alpha}
	if err := pool.Reconcile(duplicated); err == nil {
		t.Fatal("Reconcile accepted a duplicated server name")
	}
	badScope := testSpec(t, "alpha", nil, false)
	badScope.Scopes = []string{"unknown:value"}
	if err := pool.Reconcile([]protocol.MCPServerSpec{badScope}); err == nil {
		t.Fatal("Reconcile accepted an unknown scope")
	}

	if got := pool.Names(); len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("Names after rejected Reconcile = %v, want [alpha]", got)
	}
	if got := launcher.launchCount(); got != 1 {
		t.Fatalf("launches = %d, want the rejected batch to leave the pool untouched", got)
	}
	if got := upstreamFor(t, launcher, alpha.Name).closeCountValue(); got != 0 {
		t.Fatalf("upstream close count = %d, want 0 after a rejected batch", got)
	}
	again, err := pool.Acquire(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Acquire alpha after a rejected batch: %v", err)
	}
	if again != conn {
		t.Fatal("a rejected batch replaced a healthy connection")
	}
}

func TestPoolReconcileAfterClose(t *testing.T) {
	t.Parallel()
	alpha := testSpec(t, "alpha", []string{"domain:dev"}, false)
	pool := newTestPool(t, newMockLauncher(nil).Launch, []protocol.MCPServerSpec{alpha})
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pool.Reconcile([]protocol.MCPServerSpec{alpha}); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("Reconcile after Close = %v, want ErrPoolClosed", err)
	}
}

// upstreamFor returns the first mock upstream launched for a server name.
func upstreamFor(t *testing.T, launcher *mockLauncher, name string) *mockUpstream {
	t.Helper()
	for _, upstream := range launcher.upstreams() {
		if upstream.spec.Name == name {
			return upstream
		}
	}
	t.Fatalf("no upstream was launched for %q", name)
	return nil
}
