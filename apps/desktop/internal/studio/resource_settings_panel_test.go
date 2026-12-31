package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// resourceStub answers resource.budget.get, resource.budget.set and
// resource.status in front of a seeded daemon, so a window over it reads the
// resource control plane the way it reads a daemon that serves it. An older stub
// answers method-not-found for all three, the way a daemon that predates them
// does.
type resourceStub struct {
	mu sync.Mutex
	// budget and status are what the stub holds, as honeycombd would.
	budget daemonlink.ResourceBudgetView
	status daemonlink.ResourceStatus
	// older makes the stub a daemon that predates the resource control plane.
	older bool
	// refuse fails a change with that message.
	refuse string
	// calls holds every change the window sent.
	calls []protocol.ResourceBudgetPolicy
	// reads counts the reads of the budget.
	reads int
}

// newResourceStub is a stub that holds the budget a daemon that stores none
// applies, changed by change before the window opens.
func newResourceStub(change func(*resourceStub)) *resourceStub {
	stub := &resourceStub{
		budget: daemonlink.DefaultResourceBudgetView(),
		status: daemonlink.DefaultResourceStatus(),
	}
	if change != nil {
		change(stub)
	}
	return stub
}

// theBudget the stub holds now.
func (s *resourceStub) theBudget() daemonlink.ResourceBudgetView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budget
}

// changes is every resource.budget.set the window sent.
func (s *resourceStub) changes() []protocol.ResourceBudgetPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.ResourceBudgetPolicy(nil), s.calls...)
}

// front serves the stub in front of a seeded daemon: the three resource methods
// come from the stub, everything else from the daemon.
func (s *resourceStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			proxy.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &request)
		result, rpcErr, handled := s.answer(request.Method, request.Params)
		if !handled {
			r.Header.Set("X-Stub-Method", request.Method)
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			proxy.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if rpcErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": request.ID,
				"error": map[string]any{"code": rpcErr.Code, "message": rpcErr.Message},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("stub listens on %v", server.Listener.Addr())
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: address.IP.String(), Port: address.Port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial stub: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// answer holds what the stub says about the resource control plane. It reports
// false for a method the stub does not answer, so the request goes on to the
// daemon behind it.
func (s *resourceStub) answer(method string, params json.RawMessage) (any, *daemonlink.RPCError, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	notFound := &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
	switch method {
	case daemonlink.MethodResourceBudgetGet:
		if s.older {
			return nil, notFound, true
		}
		s.reads++
		return s.budget, nil, true
	case daemonlink.MethodResourceStatus:
		if s.older {
			return nil, notFound, true
		}
		return s.status, nil, true
	case daemonlink.MethodResourceBudgetSet:
		if s.older {
			return nil, notFound, true
		}
		if s.refuse != "" {
			return nil, &daemonlink.RPCError{Code: -32603, Message: s.refuse}, true
		}
		var policy protocol.ResourceBudgetPolicy
		if err := json.Unmarshal(params, &policy); err != nil {
			return nil, &daemonlink.RPCError{Code: -32602, Message: err.Error()}, true
		}
		policy = policy.Normalize()
		s.calls = append(s.calls, policy)
		s.budget.Policy = policy
		s.status.Policy = policy
		return s.budget, nil, true
	default:
		return nil, nil, false
	}
}

// resourceWindow is a live window in front of a daemon that keeps the resource
// budget and reports the resource telemetry.
type resourceWindow struct {
	*Model
	t    *testing.T
	stub *resourceStub
	tt   *ui.Tester
}

// openResourceWindow opens the Resources page of the settings panel over a
// daemon that answers the resource control plane the way change says.
func openResourceWindow(t *testing.T, change func(*resourceStub)) *resourceWindow {
	t.Helper()
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := newResourceStub(change)
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	tt.Frame()
	press(t, tt, "Settings")
	press(t, tt, "Open the Resources settings page")
	tt.Frame()
	return &resourceWindow{Model: model, t: t, stub: stub, tt: tt}
}

// reveal scrolls the settings page to an element of the Resources page.
func (w *resourceWindow) reveal(name string) {
	w.t.Helper()
	reveal(w.t, w.tt, "Settings body", name)
}

// click scrolls to an element of the Resources page and clicks it.
func (w *resourceWindow) click(name string) {
	w.t.Helper()
	w.reveal(name)
	press(w.t, w.tt, name)
}

// pressSwitch clicks the switch named name, which the text beside it names too.
func (w *resourceWindow) pressSwitch(name string) {
	w.t.Helper()
	w.reveal(name)
	info, ok := w.tt.AccessByRole(ui.RoleSwitch, name)
	if !ok {
		w.t.Fatalf("no switch reads %q: %q", name, w.tt.Texts())
	}
	w.tt.ClickAt(info.Bounds.Center())
	w.tt.Frame()
}

// wait waits for a condition the window reaches in answer to the stub.
func (w *resourceWindow) wait(msg string, cond func() bool) {
	w.t.Helper()
	waitUntil(w.t, w.tt, 5*time.Second, cond, msg)
}

// telemetry fills the status of the stub with every counter the summary card
// shows, so the assertions can tell one row from another.
func telemetry(status *daemonlink.ResourceStatus) {
	status.LiveAgentProcesses = 7
	status.EmbeddedWorkBeeSessions = 9
	status.EmbeddedWorkBeeEnabled = true
	status.PooledMCPServers = 4
	status.HealthyMCPServers = 3
	status.ExecGateCapacity = 5
	status.ExecGateInUse = 2
	status.ExecGateQueued = 1
	status.FreeMemoryBytes = 6 << 30
}

// TestResourceSettingsPanelShowsTheTelemetryAndStoresTheLimits drives the
// Resource efficiency panel: the summary card reports what the daemon observed,
// the switches and the numeric limits reach the daemon, and the answer is shown.
func TestResourceSettingsPanelShowsTheTelemetryAndStoresTheLimits(t *testing.T) {
	w := openResourceWindow(t, func(s *resourceStub) { telemetry(&s.status) })
	w.wait("the telemetry card", func() bool { return w.tt.HasText("3 of 4 answering") })

	for _, want := range []string{
		"Resource efficiency",
		"How the background service shares one computer between agents, and what it observes right now.",
		"Live resource telemetry",
		"Agent processes running", "7",
		"Embedded WorkBee sessions", "9",
		"Shared MCP servers", "3 of 4 answering",
		"Heavy compile slots", "2 of 5 in use, 1 waiting",
		"Free memory on this computer", "6.0 GiB",
	} {
		if !w.tt.HasText(want) {
			t.Errorf("missing telemetry %q", want)
		}
	}
	if w.tt.HasText("Memory is low: heavy work waits until memory is free again.") {
		t.Error("unexpected memory warning")
	}
	press(t, w.tt, "Settings section Resource limits")
	for _, want := range []string{
		"Run WorkBee inside the background service",
		"Share one HTTP MCP server between agents",
		"Share one build cache between agents",
		"Idle seconds before a subagent sleeps",
		"Heavy compile slots for the whole computer",
		"Compile threads per agent",
	} {
		if !w.tt.HasText(want) {
			t.Errorf("the Resource efficiency panel is missing %q: %q", want, w.tt.Texts())
		}
	}
	if w.tt.HasText("Memory is low: heavy work waits until memory is free again.") {
		t.Error("the low memory notice shows while the daemon reports memory above the watermark")
	}

	// The three shared-resource switches start the way the daemon holds them.
	for _, name := range []string{
		"Run WorkBee inside the background service",
		"Share one HTTP MCP server between agents",
		"Share one build cache between agents",
	} {
		info, ok := w.tt.AccessByRole(ui.RoleSwitch, name)
		if !ok {
			t.Fatalf("no switch reads %q: %q", name, w.tt.Texts())
		}
		if !info.Checked {
			t.Errorf("the switch %q shows off while the daemon holds it on", name)
		}
	}

	// Turning the shared build cache off and storing the limits sends the six
	// controls to the daemon.
	w.pressSwitch("Share one build cache between agents")
	w.click("Save the resource limits")
	w.wait("the saved notice", func() bool { return w.tt.HasText("Resource limits saved.") })
	changes := w.stub.changes()
	if len(changes) != 1 {
		t.Fatalf("resource.budget.set arrived %d times, want once", len(changes))
	}
	sent := changes[0]
	if sent.ShareToolchainCache == nil || sent.ShareToolchainCacheEnabled() {
		t.Errorf("sent shareToolchainCache = %v, want an explicit false", sent.ShareToolchainCache)
	}
	if !sent.InProcessWorkBeeEnabled() || !sent.PreferHTTPVirtualMCPEnabled() {
		t.Errorf("sent policy = %+v, want the two switches that were left alone on", sent)
	}
	if sent.SubagentIdleSeconds != protocol.DefaultSubagentIdleSeconds {
		t.Errorf("sent subagent idle seconds = %d, want the value the field showed %d",
			sent.SubagentIdleSeconds, protocol.DefaultSubagentIdleSeconds)
	}
	if sent.GlobalHeavyExecSlots != protocol.DefaultGlobalHeavyExecSlots ||
		sent.ToolchainJobsPerAgent != protocol.DefaultToolchainJobsPerAgent {
		t.Errorf("sent policy = %+v, want the limits the fields showed", sent)
	}
	if got := w.stub.theBudget().Policy.ShareToolchainCacheEnabled(); got {
		t.Error("the stub holds the shared build cache on after the change")
	}
	if info, ok := w.tt.AccessByRole(ui.RoleSwitch, "Share one build cache between agents"); ok && info.Checked {
		t.Error("the switch shows on after the daemon stored it off")
	}
}

// TestResourceSettingsPanelRefusesANumberOutsideItsRange proves a limit a
// person typed outside the bounds the daemon accepts never reaches it, and that
// the panel says which field it is and what it takes.
func TestResourceSettingsPanelRefusesANumberOutsideItsRange(t *testing.T) {
	w := openResourceWindow(t, nil)
	press(t, w.tt, "Settings section Resource limits")
	w.wait("the numeric limits", func() bool { return w.tt.HasText("Compile threads per agent") })

	w.resourcePanel().fields.heavySlots.Set("99")
	w.click("Save the resource limits")
	w.wait("the refusal", func() bool {
		return w.tt.HasText("The heavy compile slots must be a number between 1 and 32.")
	})
	if changes := w.stub.changes(); len(changes) != 0 {
		t.Errorf("the daemon received %d changes, want none for a limit it refuses", len(changes))
	}
	if w.resourcePanel().err == "" {
		t.Error("the panel kept no reason after refusing the limit")
	}
}

// TestResourceSettingsPanelResetsToTheDefaults proves the reset button stores
// the budget a daemon that stores none applies, whatever the fields held.
func TestResourceSettingsPanelResetsToTheDefaults(t *testing.T) {
	w := openResourceWindow(t, func(s *resourceStub) {
		policy := protocol.DefaultResourceBudgetPolicy()
		policy.SubagentIdleSeconds = 45
		policy.GlobalHeavyExecSlots = 9
		policy.ToolchainJobsPerAgent = 5
		off := false
		policy.ShareToolchainCache = &off
		s.budget.Policy = policy
		s.status.Policy = policy
	})
	press(t, w.tt, "Settings section Resource limits")
	w.wait("the limits the daemon holds", func() bool {
		state := w.resourcePanel()
		return state.known && state.fields.heavySlots.Peek() == "9"
	})
	if got := w.resourcePanel().fields.subagentIdle.Peek(); got != "45" {
		t.Errorf("the idle seconds field shows %q, want the 45 the daemon holds", got)
	}
	if got := w.resourcePanel().fields.jobsPerAgent.Peek(); got != "5" {
		t.Errorf("the compile threads field shows %q, want the 5 the daemon holds", got)
	}

	w.click("Reset the resource limits to defaults")
	w.wait("the reset notice", func() bool { return w.tt.HasText("Resource limits reset to defaults.") })
	changes := w.stub.changes()
	if len(changes) != 1 {
		t.Fatalf("resource.budget.set arrived %d times, want once", len(changes))
	}
	sent := changes[0]
	if sent.SubagentIdleSeconds != protocol.DefaultSubagentIdleSeconds ||
		sent.GlobalHeavyExecSlots != protocol.DefaultGlobalHeavyExecSlots ||
		sent.ToolchainJobsPerAgent != protocol.DefaultToolchainJobsPerAgent {
		t.Errorf("sent policy = %+v, want the default limits", sent)
	}
	if !sent.ShareToolchainCacheEnabled() {
		t.Error("sent shareToolchainCache = false, want the default true")
	}
	if got := w.resourcePanel().fields.heavySlots.Peek(); got != "4" {
		t.Errorf("the heavy slots field shows %q after the reset, want the default 4", got)
	}
}

// TestResourceSettingsPanelSaysWhyASaveWasRefused proves a refusal of the daemon
// reaches the panel instead of being swallowed.
func TestResourceSettingsPanelSaysWhyASaveWasRefused(t *testing.T) {
	w := openResourceWindow(t, func(s *resourceStub) { s.refuse = "the disk is full" })
	press(t, w.tt, "Settings section Resource limits")
	w.wait("the numeric limits", func() bool { return w.tt.HasText("Compile threads per agent") })

	w.click("Save the resource limits")
	w.wait("the refusal", func() bool {
		return w.tt.HasText("Could not save the resource limits.") && w.tt.HasText("the disk is full")
	})
	if got := w.resourcePanel().notice; got != "" {
		t.Errorf("the notice reads %q after a refused save, want none", got)
	}
}

// TestResourceSettingsPanelExplainsAnOlderDaemon proves a honeycombd that
// predates the resource control plane leaves the panel saying so instead of
// failing it, and that no limit is offered for a budget the daemon cannot hold.
func TestResourceSettingsPanelExplainsAnOlderDaemon(t *testing.T) {
	w := openResourceWindow(t, func(s *resourceStub) { s.older = true })
	w.wait("the explanation", func() bool {
		return w.tt.HasText("In this background service the resource limits cannot be set yet. Update the background service to use it.")
	})
	if _, ok := w.tt.AccessByRole(ui.RoleSwitch, "Run WorkBee inside the background service"); ok {
		t.Error("the panel offers a switch for a budget the daemon cannot hold")
	}
	if w.tt.HasText("Live resource telemetry") {
		t.Error("the panel reports telemetry a daemon that predates it never sent")
	}
	if got := w.resourcePanel().budget; got.Policy.GlobalHeavyExecSlots != protocol.DefaultGlobalHeavyExecSlots {
		t.Errorf("the panel holds %+v after the method-not-found answer, want the defaults", got.Policy)
	}
}

// TestResourceSettingsPanelReportsAMissingDaemon proves the page stays readable
// without a background service and never invents a telemetry row.
func TestResourceSettingsPanelReportsAMissingDaemon(t *testing.T) {
	_, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Resources settings page")
	if !tt.HasText("This setting shows here once the background service runs.") {
		t.Errorf("the page is missing the explanation of a missing service: %q", tt.Texts())
	}
	if tt.HasText("Live resource telemetry") {
		t.Error("the page reports telemetry without a background service")
	}
	if _, ok := tt.AccessByRole(ui.RoleSwitch, "Run WorkBee inside the background service"); ok {
		t.Error("the page offers a switch without a background service")
	}
}

// TestResourcePolicyFromInputKeepsTheLimitsThisSectionDoesNotShow proves a save
// of the six controls leaves the limits the panel does not show exactly as the
// daemon holds them, so a screen can never lower a limit it never displayed.
func TestResourcePolicyFromInputKeepsTheLimitsThisSectionDoesNotShow(t *testing.T) {
	base := protocol.DefaultResourceBudgetPolicy()
	base.UpstreamMCPIdleSeconds = 90
	base.MaxToolResultBytes = 4096
	base.LeadIdleSeconds = 300
	base.EphemeralIdleSeconds = 20
	base.MinFreeMemoryRatio = 0.25
	base.CleanWorktreeTTLSeconds = 45
	limits := daemonlink.DefaultResourceBudgetLimits()
	policy, refusal := resourcePolicyFromInput(resourcePolicyInput{
		subagentIdle:        " 45 ",
		heavySlots:          "6",
		jobsPerAgent:        "3",
		inProcessWorkBee:    false,
		preferHTTPMCP:       true,
		shareToolchainCache: false,
	}, base, limits)
	if refusal.key != "" {
		t.Fatalf("resourcePolicyFromInput refused a valid policy: %+v", refusal)
	}
	if policy.SubagentIdleSeconds != 45 || policy.GlobalHeavyExecSlots != 6 || policy.ToolchainJobsPerAgent != 3 {
		t.Errorf("policy = %+v, want the three limits the fields held", policy)
	}
	if policy.InProcessWorkBee == nil || policy.InProcessWorkBeeEnabled() {
		t.Errorf("policy inProcessWorkBee = %v, want an explicit false", policy.InProcessWorkBee)
	}
	if !policy.PreferHTTPVirtualMCPEnabled() || policy.ShareToolchainCacheEnabled() {
		t.Errorf("policy = %+v, want only the two switches the person set", policy)
	}
	for name, got := range map[string]int{
		"upstreamMcpIdleSeconds":  policy.UpstreamMCPIdleSeconds,
		"leadIdleSeconds":         policy.LeadIdleSeconds,
		"ephemeralIdleSeconds":    policy.EphemeralIdleSeconds,
		"cleanWorktreeTtlSeconds": policy.CleanWorktreeTTLSeconds,
		"maxToolResultBytes":      policy.MaxToolResultBytes,
	} {
		want := map[string]int{
			"upstreamMcpIdleSeconds":  base.UpstreamMCPIdleSeconds,
			"leadIdleSeconds":         base.LeadIdleSeconds,
			"ephemeralIdleSeconds":    base.EphemeralIdleSeconds,
			"cleanWorktreeTtlSeconds": base.CleanWorktreeTTLSeconds,
			"maxToolResultBytes":      base.MaxToolResultBytes,
		}[name]
		if got != want {
			t.Errorf("%s = %d, want the %d the daemon holds", name, got, want)
		}
	}
	if policy.MinFreeMemoryRatio != base.MinFreeMemoryRatio {
		t.Errorf("minFreeMemoryRatio = %v, want the %v the daemon holds", policy.MinFreeMemoryRatio, base.MinFreeMemoryRatio)
	}
	if err := policy.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want a policy the daemon accepts", err)
	}

	cases := []struct {
		name  string
		input resourcePolicyInput
		key   string
		low   int
		high  int
	}{
		{"idle seconds that are no number", resourcePolicyInput{subagentIdle: "soon", heavySlots: "4", jobsPerAgent: "2"}, resourceIdleRefused, limits.MinSeconds, limits.MaxSeconds},
		{"idle seconds below the floor", resourcePolicyInput{subagentIdle: "0", heavySlots: "4", jobsPerAgent: "2"}, resourceIdleRefused, limits.MinSeconds, limits.MaxSeconds},
		{"heavy slots above the ceiling", resourcePolicyInput{subagentIdle: "30", heavySlots: "99", jobsPerAgent: "2"}, resourceSlotsRefused, limits.MinGlobalHeavyExecSlots, limits.MaxGlobalHeavyExecSlots},
		{"compile threads below the floor", resourcePolicyInput{subagentIdle: "30", heavySlots: "4", jobsPerAgent: "0"}, resourceJobsRefused, limits.MinToolchainJobsPerAgent, limits.MaxToolchainJobsPerAgent},
	}
	for _, tc := range cases {
		_, refusal := resourcePolicyFromInput(tc.input, base, limits)
		if refusal.key != tc.key {
			t.Errorf("%s: refusal = %q, want %q", tc.name, refusal.key, tc.key)
		}
		if refusal.low != tc.low || refusal.high != tc.high {
			t.Errorf("%s: bounds = %d..%d, want %d..%d", tc.name, refusal.low, refusal.high, tc.low, tc.high)
		}
	}
}

// TestResourceBytesLabelFormatsTheFreeMemory pins the size a person reads for
// the free memory of the telemetry card.
func TestResourceBytesLabelFormatsTheFreeMemory(t *testing.T) {
	cases := []struct {
		bytes uint64
		want  string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{2 << 20, "2 MiB"},
		{3 << 30 / 2, "1.5 GiB"},
		{6 << 30, "6.0 GiB"},
	}
	for _, tc := range cases {
		if got := resourceBytesLabel(tc.bytes); got != tc.want {
			t.Errorf("resourceBytesLabel(%d) = %q, want %q", tc.bytes, got, tc.want)
		}
	}
}
