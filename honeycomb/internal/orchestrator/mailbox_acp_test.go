package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// acpPrompt is one turn a recording host answered, with the session it ran on.
type acpPrompt struct {
	sessionID string
	text      string
}

// recordingACP is a session host that records the session id and the text of
// every prompt it answers, so a test can tell which session a message reached.
type recordingACP struct {
	mu sync.Mutex
	// provider names the provider of the host and prefixes its session ids.
	provider  string
	sessions  int
	prompts   []acpPrompt
	failCount int
	// gate, when set, holds every prompt until the channel yields or the turn
	// context ends, so a test can keep one session busy on purpose.
	gate chan struct{}
	// inflight is the number of prompts running at this moment, closed and
	// closedWithInflight record whether the host was closed under a turn.
	inflight           int
	closed             bool
	closedWithInflight int
}

// Capabilities reports the provider capabilities of the host.
func (h *recordingACP) Capabilities() acp.ProviderCapabilities {
	return acp.ProviderCapabilities{ID: "rec-" + h.provider, SupportsSessionLoad: true}
}

// NewSession opens one in-memory session.
func (h *recordingACP) NewSession(_ context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessions++
	return fmt.Sprintf("%s-session-%d", h.provider, h.sessions), nil
}

// LoadSession resumes the session it is handed.
func (h *recordingACP) LoadSession(_ context.Context, sessionID string) (string, error) {
	if sessionID == "" {
		return "", errors.New("recording host: session/load needs a session id")
	}
	return sessionID, nil
}

// Prompt answers one turn and records what it was asked.
func (h *recordingACP) Prompt(ctx context.Context, sessionID string, text string) (acp.PromptResult, error) {
	h.mu.Lock()
	gate := h.gate
	h.inflight++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.inflight--
		h.mu.Unlock()
	}()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return acp.PromptResult{}, ctx.Err()
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failCount > 0 {
		h.failCount--
		return acp.PromptResult{}, errors.New("recording host: session/prompt failed")
	}
	h.prompts = append(h.prompts, acpPrompt{sessionID: sessionID, text: text})
	return acp.PromptResult{StopReason: "end_turn"}, nil
}

// Close records the state the provider connection was closed in, so a test can
// prove a host is never closed while a turn is still running on it.
func (h *recordingACP) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	if h.inflight > 0 {
		h.closedWithInflight++
	}
	return nil
}

// records reports every prompt the host answered.
func (h *recordingACP) records() []acpPrompt {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]acpPrompt(nil), h.prompts...)
}

// last reports the newest prompt the host answered.
func (h *recordingACP) last() (acpPrompt, bool) {
	records := h.records()
	if len(records) == 0 {
		return acpPrompt{}, false
	}
	return records[len(records)-1], true
}

// hasPrompt reports whether one prompt carried the text.
func (h *recordingACP) hasPrompt(text string) bool {
	for _, record := range h.records() {
		if record.text == text {
			return true
		}
	}
	return false
}

// promptCount reports how many turns the host answered.
func (h *recordingACP) promptCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.prompts)
}

// inflightTurns reports how many turns the host is running at this moment.
func (h *recordingACP) inflightTurns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.inflight
}

// setGate makes every turn the host runs from now on hold until gate yields.
func (h *recordingACP) setGate(gate chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gate = gate
}

// setFailPrompt makes the next count turns of the host fail.
func (h *recordingACP) setFailPrompt(count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failCount = count
}

// closeState reports whether the host was closed and how many times it was
// closed under a running turn.
func (h *recordingACP) closeState() (bool, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed, h.closedWithInflight
}

// recordingHosts hands out one recording host per bot session.
type recordingHosts struct {
	mu    sync.Mutex
	hosts []*recordingACP
	gate  chan struct{}
}

// Host implements SessionHostFactory.
func (f *recordingHosts) Host(_ context.Context, cfg SessionConfig) (acp.SessionHost, error) {
	host := &recordingACP{provider: cfg.ProviderID, gate: f.gate}
	f.mu.Lock()
	f.hosts = append(f.hosts, host)
	f.mu.Unlock()
	return host, nil
}

// host reports the host the factory built for one provider.
func (f *recordingHosts) host(provider string) *recordingACP {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, host := range f.hosts {
		if host.provider == provider {
			return host
		}
	}
	return nil
}

// TestACPMailboxRegistryDeliversToTheAddressedSession proves the mounted mailbox
// dispatches one message to the session it names and nowhere else, and reports a
// session that holds no mailbox as inactive.
func TestACPMailboxRegistryDeliversToTheAddressedSession(t *testing.T) {
	ctx := testContext(t)
	registry := NewACPMailboxRegistry()
	hostA := &recordingACP{provider: "alpha"}
	hostB := &recordingACP{provider: "beta"}
	sessionA, err := hostA.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession(alpha) error = %v", err)
	}
	sessionB, err := hostB.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession(beta) error = %v", err)
	}
	if registry.OpenMailbox(hostA, sessionA, nil, 4) == nil {
		t.Fatal("OpenMailbox(alpha) = nil, want a mailbox")
	}
	if registry.OpenMailbox(hostB, sessionB, nil, 4) == nil {
		t.Fatal("OpenMailbox(beta) = nil, want a mailbox")
	}
	t.Cleanup(func() {
		registry.Close(sessionA)
		registry.Close(sessionB)
	})

	delivery, err := registry.Deliver(ctx, SessionMessage{SessionID: sessionA, Text: "to alpha", Actor: DefaultRouterActor})
	if err != nil {
		t.Fatalf("Deliver(alpha) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("Deliver(alpha) = %+v, want queued for acp", delivery)
	}
	if _, err := registry.Deliver(ctx, SessionMessage{SessionID: sessionB, Text: "to beta", Actor: DefaultRouterActor}); err != nil {
		t.Fatalf("Deliver(beta) error = %v", err)
	}

	waitFor(t, testTimeout, func() bool {
		return len(hostA.records()) == 1 && len(hostB.records()) == 1
	})
	gotA := hostA.records()[0]
	if gotA.sessionID != sessionA || gotA.text != "to alpha" {
		t.Fatalf("alpha host prompt = %+v, want to alpha on %q", gotA, sessionA)
	}
	gotB := hostB.records()[0]
	if gotB.sessionID != sessionB || gotB.text != "to beta" {
		t.Fatalf("beta host prompt = %+v, want to beta on %q", gotB, sessionB)
	}

	// A session that holds no mailbox is reported inactive: the router falls back
	// to the L1 bot of the session instead of dropping the message here.
	if _, err := registry.Deliver(ctx, SessionMessage{SessionID: "session-absent", Text: "nowhere"}); !errors.Is(err, ErrSessionInactive) {
		t.Fatalf("Deliver(session-absent) error = %v, want ErrSessionInactive", err)
	}

	// Closing one session detaches its mailbox and leaves the other one alone.
	registry.Close(sessionA)
	if _, ok := registry.Mailbox(sessionA); ok {
		t.Fatal("Mailbox(alpha) is still registered after Close")
	}
	if _, err := registry.Deliver(ctx, SessionMessage{SessionID: sessionA, Text: "after close"}); !errors.Is(err, ErrSessionInactive) {
		t.Fatalf("Deliver(alpha) after close error = %v, want ErrSessionInactive", err)
	}
	if _, ok := registry.Mailbox(sessionB); !ok {
		t.Fatal("closing the alpha session detached the mailbox of the beta session")
	}
}

// TestACPMailboxRefusesAFullMailboxWithoutWaiting proves a mailbox accepts what
// it has room for, refuses the rest with denied, and returns at once: the router
// calls Deliver from inside the GenUI runtime lock.
func TestACPMailboxRefusesAFullMailboxWithoutWaiting(t *testing.T) {
	ctx := testContext(t)
	gate := make(chan struct{})
	host := &recordingACP{provider: "alpha", gate: gate}
	sessionID, err := host.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	registry := NewACPMailboxRegistry()
	if registry.OpenMailbox(host, sessionID, nil, 1) == nil {
		t.Fatal("OpenMailbox() = nil, want a mailbox")
	}
	t.Cleanup(func() { registry.Close(sessionID) })

	sent, refused := 0, 0
	deadline := time.After(testTimeout)
	for i := 0; i < 6 && refused == 0; i++ {
		answers := make(chan AgentDelivery, 1)
		go func(n int) {
			delivery, err := registry.Deliver(ctx, SessionMessage{
				SessionID: sessionID,
				Text:      fmt.Sprintf("message %d", n),
				Actor:     DefaultRouterActor,
			})
			if err != nil {
				t.Errorf("Deliver(%d) error = %v", n, err)
			}
			answers <- delivery
		}(i)
		select {
		case delivery := <-answers:
			if delivery.State == DeliveryDenied {
				if delivery.Target != "acp" {
					t.Fatalf("denied delivery = %+v, want the acp target", delivery)
				}
				refused++
				continue
			}
			if delivery.State != DeliveryQueued {
				t.Fatalf("delivery = %+v, want queued or denied", delivery)
			}
			sent++
		case <-deadline:
			t.Fatal("Deliver waited for room in a full mailbox")
		}
	}
	if sent == 0 {
		t.Fatal("the mailbox accepted no message at all")
	}
	if refused == 0 {
		t.Fatal("a mailbox with no room accepted every message, want denied")
	}

	// The turn the mailbox held open finishes once the session answers again.
	close(gate)
	waitFor(t, testTimeout, func() bool { return len(host.records()) >= 1 })
}

// TestACPMailboxWithdrawsItselfWhenItsTurnFails proves a mailbox whose session
// refuses a turn detaches itself, so the next message of that session falls back
// to the L1 bot instead of queueing behind a session that no longer answers.
func TestACPMailboxWithdrawsItselfWhenItsTurnFails(t *testing.T) {
	ctx := testContext(t)
	host := &recordingACP{provider: "alpha", failCount: 1}
	sessionID, err := host.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	registry := NewACPMailboxRegistry()
	mailbox := registry.OpenMailbox(host, sessionID, nil, 2)
	if mailbox == nil {
		t.Fatal("OpenMailbox() = nil, want a mailbox")
	}
	t.Cleanup(func() { registry.Close(sessionID) })

	if _, err := registry.Deliver(ctx, SessionMessage{SessionID: sessionID, Text: "boom", Actor: DefaultRouterActor}); err != nil {
		t.Fatalf("Deliver() error = %v", err)
	}
	waitFor(t, testTimeout, func() bool {
		_, ok := registry.Mailbox(sessionID)
		return !ok
	})
	status := mailbox.Status()
	if status.Failed != 1 || status.LastError == "" {
		t.Fatalf("mailbox status = %+v, want one failed turn with its error", status)
	}
	if _, err := registry.Deliver(ctx, SessionMessage{SessionID: sessionID, Text: "after the failure"}); !errors.Is(err, ErrSessionInactive) {
		t.Fatalf("Deliver() after a failed turn error = %v, want ErrSessionInactive", err)
	}
}

// TestACPMailboxSettlesEveryQueuedMessageWhenItCloses proves a mailbox reports
// every message it took, including the ones that never ran: a message waiting in
// the queue when the mailbox closes ends with an error instead of hanging as a
// reply the router answered queued and never resolved.
func TestACPMailboxSettlesEveryQueuedMessageWhenItCloses(t *testing.T) {
	ctx := testContext(t)
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	host := &recordingACP{provider: "alpha", gate: gate}
	sessionID, err := host.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	registry := NewACPMailboxRegistry()
	if registry.OpenMailbox(host, sessionID, nil, 4) == nil {
		t.Fatal("OpenMailbox() = nil, want a mailbox")
	}

	var mu sync.Mutex
	var settled []error
	onSettle := func(err error) {
		mu.Lock()
		settled = append(settled, err)
		mu.Unlock()
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(settled)
	}

	if _, err := registry.Deliver(ctx, SessionMessage{
		SessionID: sessionID, Text: "in flight", Actor: DefaultRouterActor, settle: onSettle,
	}); err != nil {
		t.Fatalf("Deliver(in flight) error = %v", err)
	}
	waitFor(t, testTimeout, func() bool { return host.inflightTurns() == 1 })
	if _, err := registry.Deliver(ctx, SessionMessage{
		SessionID: sessionID, Text: "waiting", Actor: DefaultRouterActor, settle: onSettle,
	}); err != nil {
		t.Fatalf("Deliver(waiting) error = %v", err)
	}

	// Closing the mailbox cancels the turn in flight and reports both messages:
	// the one the session was running and the one that never ran.
	registry.Close(sessionID)
	if got := count(); got != 2 {
		t.Fatalf("settled messages = %d, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, err := range settled {
		if err == nil {
			t.Fatalf("settled[%d] = nil, want the error of a message the closed session never delivered", i)
		}
	}
}

// TestACPMailboxTurnTimesOutLikeABotTurn proves a mailbox turn is bounded the way
// a turn of the L1 bot is: a provider session that never answers gives the turn
// up, counts it as a failed turn and detaches the mailbox instead of holding the
// turn of the session for ever.
func TestACPMailboxTurnTimesOutLikeABotTurn(t *testing.T) {
	ctx := testContext(t)
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	host := &recordingACP{provider: "alpha", gate: gate}
	sessionID, err := host.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	registry := NewACPMailboxRegistry()
	registry.TurnTimeout = 40 * time.Millisecond
	mailbox := registry.OpenMailbox(host, sessionID, nil, 2)
	if mailbox == nil {
		t.Fatal("OpenMailbox() = nil, want a mailbox")
	}
	t.Cleanup(func() { registry.Close(sessionID) })

	settled := make(chan error, 1)
	delivery, err := registry.Deliver(ctx, SessionMessage{
		SessionID: sessionID,
		Text:      "the session never answers",
		Actor:     DefaultRouterActor,
		settle:    func(err error) { settled <- err },
	})
	if err != nil {
		t.Fatalf("Deliver() error = %v", err)
	}
	if delivery.State != DeliveryQueued {
		t.Fatalf("Deliver() = %+v, want queued", delivery)
	}
	select {
	case err := <-settled:
		if err == nil {
			t.Fatal("a turn the session never answered was reported as delivered")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("settled error = %v, want a bounded turn", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("a mailbox turn outlived the bound of the mailbox")
	}
	if status := mailbox.Status(); status.Failed != 1 || status.LastError == "" {
		t.Fatalf("mailbox status = %+v, want one failed turn", status)
	}
	waitFor(t, testTimeout, func() bool {
		_, ok := registry.Mailbox(sessionID)
		return !ok
	})
}

// TestACPMailboxStopsItsWorkerBeforeTheHostIsClosed proves the mailbox worker is
// joined before the provider host of its session is closed, so a host is never
// closed under a turn that is still running on it.
func TestACPMailboxStopsItsWorkerBeforeTheHostIsClosed(t *testing.T) {
	ctx := testContext(t)
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	hosts := &recordingHosts{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Hosts = hosts })

	// The first turn of the bot opens its ACP session and mounts its mailbox.
	if _, err := env.bot("work").Prompt(ctx, "open the session"); err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	host := hosts.host("fake")
	if host == nil {
		t.Fatal("the bot opened no recording host")
	}
	status, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if status.SessionID == "" {
		t.Fatal("the bot holds no ACP session after its first turn")
	}

	// One message of the session keeps a turn running on the provider host.
	host.setGate(gate)
	if _, err := env.sup.Mailboxes().Deliver(ctx, SessionMessage{
		SessionID: status.SessionID,
		Text:      "hold the turn",
		Actor:     DefaultRouterActor,
	}); err != nil {
		t.Fatalf("Deliver() error = %v", err)
	}
	waitFor(t, testTimeout, func() bool { return host.inflightTurns() == 1 })

	// Closing the tree drops the session: the worker ends before the host of the
	// session is closed, and the held turn never completed.
	if err := env.sup.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	closed, closedWithInflight := host.closeState()
	if !closed {
		t.Fatal("the host of the session was never closed")
	}
	if closedWithInflight != 0 {
		t.Fatalf("the host was closed %d times with a turn still running", closedWithInflight)
	}
	if host.hasPrompt("hold the turn") {
		t.Fatal("the turn the mailbox held was answered, want it canceled with the mailbox")
	}
	if got := host.promptCount(); got != 1 {
		t.Fatalf("prompt count = %d, want the one turn that opened the session", got)
	}
}

// TestSessionActionRouterDispatchesToTheMailboxOfTheLiveSession proves the
// router hands a session message to the mailbox of the ACP session it names,
// that two live sessions never cross a message, and that a closed session is
// reported inactive.
func TestSessionActionRouterDispatchesToTheMailboxOfTheLiveSession(t *testing.T) {
	ctx := testContext(t)
	hosts := &recordingHosts{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Hosts = hosts
		cfg.Bots = []BotConfig{
			{DomainID: "work", Name: "Work Bot", ProviderID: "alpha", Goal: "keep work moving"},
			{DomainID: "ops", Name: "Ops Bot", ProviderID: "beta", Goal: "keep ops moving"},
		}
	})
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	// Every bot opens its own ACP session on its first turn.
	for _, domain := range []string{"work", "ops"} {
		if _, err := env.bot(domain).Prompt(ctx, "open "+domain); err != nil {
			t.Fatalf("Prompt(%q) error = %v", domain, err)
		}
	}
	workStatus, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	opsStatus, err := env.bot("ops").Status(ctx)
	if err != nil {
		t.Fatalf("Status(ops) error = %v", err)
	}
	if workStatus.SessionID == "" || opsStatus.SessionID == "" {
		t.Fatalf("sessions = %q and %q, want one live session per bot", workStatus.SessionID, opsStatus.SessionID)
	}
	if workStatus.SessionID == opsStatus.SessionID {
		t.Fatalf("both bots hold session %q, want one session each", workStatus.SessionID)
	}
	for _, sessionID := range []string{workStatus.SessionID, opsStatus.SessionID} {
		if _, ok := env.sup.Mailboxes().Mailbox(sessionID); !ok {
			t.Fatalf("opening the session %q mounted no mailbox", sessionID)
		}
	}

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: workStatus.SessionID,
		Text:      "for the work session",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(work) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("delivery(work) = %+v, want queued for acp", delivery)
	}
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: opsStatus.SessionID,
		Text:      "for the ops session",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(ops) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("delivery(ops) = %+v, want queued for acp", delivery)
	}

	alphaHost := hosts.host("alpha")
	betaHost := hosts.host("beta")
	if alphaHost == nil || betaHost == nil {
		t.Fatalf("hosts = %v and %v, want one host per bot", alphaHost, betaHost)
	}
	waitFor(t, testTimeout, func() bool {
		return len(alphaHost.records()) == 2 && len(betaHost.records()) == 2
	})
	workPrompt, _ := alphaHost.last()
	if workPrompt.sessionID != workStatus.SessionID || workPrompt.text != "for the work session" {
		t.Fatalf("work host prompt = %+v, want the work session", workPrompt)
	}
	opsPrompt, _ := betaHost.last()
	if opsPrompt.sessionID != opsStatus.SessionID || opsPrompt.text != "for the ops session" {
		t.Fatalf("ops host prompt = %+v, want the ops session", opsPrompt)
	}

	// No bot owns a session that is not one of theirs, so a message for an
	// unknown session is refused instead of being guessed onto one of them.
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "session-absent",
		Text:      "nowhere",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(session-absent) error = %v", err)
	}
	if delivery.State != DeliverySessionInactive {
		t.Fatalf("delivery(session-absent) = %+v, want session_inactive", delivery)
	}

	// Closing the tree ends every session, and the mailbox of each one goes with
	// it: the next message of that session is reported inactive.
	if err := env.sup.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, ok := env.sup.Mailboxes().Mailbox(workStatus.SessionID); ok {
		t.Fatal("the mailbox of a closed session is still mounted")
	}
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: workStatus.SessionID,
		Text:      "after the session closed",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(closed) error = %v", err)
	}
	if delivery.State != DeliverySessionInactive {
		t.Fatalf("delivery(closed) = %+v, want session_inactive", delivery)
	}
}

// TestSessionActionRouterDeliversStudioSessionMessagesToItsACPMailbox proves the
// production path end to end: session.send and a GenUI agent_reply carry the
// studio session id of the session the user is in, so the first message of a
// studio session travels the L1 bot path, which opens the ACP session, and binds
// that studio session id to the mailbox of the session it opened. Every later
// message of the studio session reaches the ACP session directly, and once that
// session is gone the studio session falls back to the L1 bot.
func TestSessionActionRouterDeliversStudioSessionMessagesToItsACPMailbox(t *testing.T) {
	ctx := testContext(t)
	hosts := &recordingHosts{}
	env := newTestEnv(t, func(cfg *Config) { cfg.Hosts = hosts })
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	// The first message of the studio session has no ACP session to reach yet:
	// the L1 bot takes it and opens the ACP session on its turn.
	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "session-1",
		ProjectID: "proj-1",
		Text:      "open the session",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(studio) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "bot:work" {
		t.Fatalf("delivery(studio) = %+v, want queued for bot:work", delivery)
	}
	waitFor(t, testTimeout, func() bool {
		host := hosts.host("fake")
		return host != nil && host.hasPrompt("open the session")
	})
	host := hosts.host("fake")
	opened, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	if opened.SessionID == "" {
		t.Fatal("the bot holds no ACP session after its first turn")
	}
	sessionID := opened.SessionID

	// The second message of the studio session is bound to the mailbox of the ACP
	// session the bot opened and reaches it without another bot turn.
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "session-1",
		ProjectID: "proj-1",
		Text:      "second message",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(studio) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("delivery(studio) = %+v, want queued for acp", delivery)
	}
	waitFor(t, testTimeout, func() bool { return host.hasPrompt("second message") })

	// A third message goes to the mailbox by the bound studio session id.
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "session-1",
		ProjectID: "proj-1",
		Text:      "third message",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(studio) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("delivery(studio) = %+v, want queued for acp", delivery)
	}
	waitFor(t, testTimeout, func() bool { return host.hasPrompt("third message") })

	// Every turn ran on the ACP session the bot opened, and the bot ran one turn
	// only: the one that opened the session.
	for _, prompt := range host.records() {
		if prompt.sessionID != sessionID {
			t.Fatalf("prompt %+v, want the ACP session %q", prompt, sessionID)
		}
	}
	status, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	if status.Prompts != 1 {
		t.Fatalf("bot prompts = %d, want the one turn that opened the session", status.Prompts)
	}

	// Once the mailbox of the session is gone, the studio session falls back to
	// the L1 bot path instead of reporting a session that no longer exists.
	env.sup.Mailboxes().Close(sessionID)
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "session-1",
		ProjectID: "proj-1",
		Text:      "back to the bot",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(studio) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "bot:work" {
		t.Fatalf("delivery(studio) after the mailbox closed = %+v, want queued for bot:work", delivery)
	}
	waitFor(t, testTimeout, func() bool { return host.hasPrompt("back to the bot") })
}

// TestSessionActionRouterBindsEachStudioSessionToItsOwnACPSession proves two
// studio sessions bound to two different bots never cross: the message of one
// studio session reaches the ACP session of its own bot and nowhere else.
func TestSessionActionRouterBindsEachStudioSessionToItsOwnACPSession(t *testing.T) {
	ctx := testContext(t)
	hosts := &recordingHosts{}
	env := newTestEnv(t, func(cfg *Config) {
		cfg.Hosts = hosts
		cfg.Bots = []BotConfig{
			{DomainID: "work", Name: "Work Bot", ProviderID: "alpha", Goal: "keep work moving"},
			{DomainID: "ops", Name: "Ops Bot", ProviderID: "beta", Goal: "keep ops moving"},
		}
	})
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
		ResolveAgent: func(sessionID, _ string) (*Bot, bool) {
			switch sessionID {
			case "session-1":
				return env.bot("work"), true
			case "session-2":
				return env.bot("ops"), true
			}
			return nil, false
		},
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	// The first message of each studio session opens the ACP session of its bot.
	for _, studio := range []struct{ sessionID, text, target string }{
		{"session-1", "open work", "bot:work"},
		{"session-2", "open ops", "bot:ops"},
	} {
		delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
			SessionID: studio.sessionID,
			ProjectID: "proj-1",
			Text:      studio.text,
			Actor:     DefaultRouterActor,
		})
		if err != nil {
			t.Fatalf("DeliverAgentMessage(%s) error = %v", studio.sessionID, err)
		}
		if delivery.State != DeliveryQueued || delivery.Target != studio.target {
			t.Fatalf("delivery(%s) = %+v, want queued for %s", studio.sessionID, delivery, studio.target)
		}
	}
	// Every bot opens its host and its ACP session on its own turn.
	var alphaHost, betaHost *recordingACP
	waitFor(t, testTimeout, func() bool {
		alphaHost = hosts.host("alpha")
		betaHost = hosts.host("beta")
		return alphaHost != nil && betaHost != nil &&
			alphaHost.hasPrompt("open work") && betaHost.hasPrompt("open ops")
	})
	workStatus, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	opsStatus, err := env.bot("ops").Status(ctx)
	if err != nil {
		t.Fatalf("Status(ops) error = %v", err)
	}
	if workStatus.SessionID == "" || opsStatus.SessionID == "" {
		t.Fatalf("sessions = %q and %q, want one live session per bot", workStatus.SessionID, opsStatus.SessionID)
	}

	// The second message of each studio session reaches the ACP session of its
	// own bot.
	for _, studio := range []struct{ sessionID, text string }{
		{"session-1", "for the work session"},
		{"session-2", "for the ops session"},
	} {
		delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
			SessionID: studio.sessionID,
			ProjectID: "proj-1",
			Text:      studio.text,
			Actor:     DefaultRouterActor,
		})
		if err != nil {
			t.Fatalf("DeliverAgentMessage(%s) error = %v", studio.sessionID, err)
		}
		if delivery.State != DeliveryQueued || delivery.Target != "acp" {
			t.Fatalf("delivery(%s) = %+v, want queued for acp", studio.sessionID, delivery)
		}
	}
	waitFor(t, testTimeout, func() bool {
		return alphaHost.hasPrompt("for the work session") && betaHost.hasPrompt("for the ops session")
	})
	workPrompt, _ := alphaHost.last()
	if workPrompt.sessionID != workStatus.SessionID || workPrompt.text != "for the work session" {
		t.Fatalf("work host prompt = %+v, want the work session %q", workPrompt, workStatus.SessionID)
	}
	opsPrompt, _ := betaHost.last()
	if opsPrompt.sessionID != opsStatus.SessionID || opsPrompt.text != "for the ops session" {
		t.Fatalf("ops host prompt = %+v, want the ops session %q", opsPrompt, opsStatus.SessionID)
	}
	if alphaHost.hasPrompt("for the ops session") || betaHost.hasPrompt("for the work session") {
		t.Fatal("a message of one studio session reached the ACP session of another bot")
	}
}

// TestSessionActionRouterResolvesAMailboxTurnOnTheEventLog proves a reply the
// router answered queued for an ACP session mailbox is resolved and audited once
// the mailbox finished the turn, the way a reply the bot path ran is.
func TestSessionActionRouterResolvesAMailboxTurnOnTheEventLog(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
		Publisher:  publisher,
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	artifact := routerArtifact("apr-unused", routerActions()...)
	// The first reply of the studio session opens the ACP session through the bot.
	ack, err := router.RouteAction(ctx, routerEvent("req-open", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "open the ACP session"}), artifact)
	if err != nil {
		t.Fatalf("RouteAction(open) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack(open) = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool {
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("open the ACP session")
	})
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 1 })

	// The next reply of the same studio session reaches the mailbox of that ACP
	// session and resolves there.
	ack, err = router.RouteAction(ctx, routerEvent("req-acp", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "to the ACP session"}), artifact)
	if err != nil {
		t.Fatalf("RouteAction(acp) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack(acp) = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool {
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("to the ACP session")
	})
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 2 })
	resolved := publisher.terminals()[1]
	if resolved.RequestID != "req-acp" || resolved.Status != protocol.UIActionAckDelivered {
		t.Fatalf("terminal resolution = %+v, want req-acp delivered", resolved)
	}
	waitFor(t, testTimeout, func() bool {
		for _, record := range audits.all() {
			if record.Outcome == "agent_reply_delivered" && record.RequestID == "req-acp" {
				return true
			}
		}
		return false
	})
	status, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	if status.Prompts != 1 {
		t.Fatalf("bot prompts = %d, want the one turn that opened the ACP session", status.Prompts)
	}
}

// TestSessionActionRouterReportsAFailedMailboxTurn proves a turn the ACP session
// refuses ends as an error resolution and an agent_reply_error audit, and counts
// toward the consecutive failures of the bot that holds the session.
func TestSessionActionRouterReportsAFailedMailboxTurn(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	publisher := &recordingGenUIPublisher{}
	audits := &auditLog{}
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
		Publisher:  publisher,
		Audit:      audits.record,
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	artifact := routerArtifact("apr-unused", routerActions()...)
	ack, err := router.RouteAction(ctx, routerEvent("req-open", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "warm up"}), artifact)
	if err != nil {
		t.Fatalf("RouteAction(open) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack(open) = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool {
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("warm up")
	})
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 1 })

	// The provider refuses the next turn of the session the bot opened.
	host, _ := env.hosts.latest()
	host.setFailPrompt(1)
	ack, err = router.RouteAction(ctx, routerEvent("req-fail", routerButtonID, routerReplyAct,
		protocol.UIActionTargetAgentReply, map[string]string{"text": "this one fails"}), artifact)
	if err != nil {
		t.Fatalf("RouteAction(fail) error = %v", err)
	}
	if ack.Status != protocol.UIActionAckQueued {
		t.Fatalf("ack(fail) = %+v, want queued", ack)
	}
	waitFor(t, testTimeout, func() bool { return len(publisher.terminals()) == 2 })
	if got := publisher.terminals()[1].Status; got != protocol.UIActionAckError {
		t.Fatalf("terminal resolution status = %q, want error", got)
	}
	waitFor(t, testTimeout, func() bool {
		for _, record := range audits.all() {
			if record.Outcome == "agent_reply_error" && record.RequestID == "req-fail" {
				return true
			}
		}
		return false
	})
	// The failed turn of the mailbox counts as a failed message of the bot.
	waitFor(t, testTimeout, func() bool {
		status, err := env.bot("work").Status(ctx)
		return err == nil && status.ConsecutiveFailures >= 1
	})
}
