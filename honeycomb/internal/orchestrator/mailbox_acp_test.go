package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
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
	h.mu.Unlock()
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

// TestSessionActionRouterKeepsTheBotPathForASessionWithoutAMailbox proves the
// mailbox of a live ACP session does not take the messages of another session:
// a studio session id stays on the L1 bot path, which is the path that opens an
// ACP session in the first place.
func TestSessionActionRouterKeepsTheBotPathForASessionWithoutAMailbox(t *testing.T) {
	ctx := testContext(t)
	env := newTestEnv(t, nil)
	router := NewSessionActionRouter(SessionActionRouterConfig{
		Supervisor: func() *Supervisor { return env.sup },
		Mailbox:    NewSupervisorMailboxes(func() *Supervisor { return env.sup }),
	})
	t.Cleanup(func() { _ = router.Close(context.Background()) })

	delivery, err := router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "studio-session-1",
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
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("open the session")
	})
	status, err := env.bot("work").Status(ctx)
	if err != nil {
		t.Fatalf("Status(work) error = %v", err)
	}
	if status.SessionID == "" {
		t.Fatal("the bot holds no ACP session after its first turn")
	}
	if _, ok := env.sup.Mailboxes().Mailbox(status.SessionID); !ok {
		t.Fatalf("the open session %q mounted no mailbox", status.SessionID)
	}

	// A message addressed to the live ACP session goes to its mailbox.
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: status.SessionID,
		Text:      "to the acp session",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(acp) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "acp" {
		t.Fatalf("delivery(acp) = %+v, want queued for acp", delivery)
	}
	waitFor(t, testTimeout, func() bool {
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("to the acp session")
	})

	// The studio session id still reaches the bot, mailbox mounted or not.
	delivery, err = router.DeliverAgentMessage(ctx, SessionMessage{
		SessionID: "studio-session-1",
		ProjectID: "proj-1",
		Text:      "back to the bot",
		Actor:     DefaultRouterActor,
	})
	if err != nil {
		t.Fatalf("DeliverAgentMessage(studio) error = %v", err)
	}
	if delivery.State != DeliveryQueued || delivery.Target != "bot:work" {
		t.Fatalf("delivery(studio) = %+v, want queued for bot:work", delivery)
	}
	waitFor(t, testTimeout, func() bool {
		host, _ := env.hosts.latest()
		return host != nil && host.hasPrompt("back to the bot")
	})
}
