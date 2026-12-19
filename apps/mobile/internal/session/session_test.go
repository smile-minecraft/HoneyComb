package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/mobileui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	testSessionID = "pair-session-1"
	testSecret    = "pair-secret-1"
	waitLimit     = 10 * time.Second
)

var testTime = time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)

const testPatch = `diff --git a/apps/mobile/main.go b/apps/mobile/main.go
--- a/apps/mobile/main.go
+++ b/apps/mobile/main.go
@@ -1,2 +1,3 @@
 package main
+import "os"
 func main() {}
`

// broker is a local honeycombd stand-in: it serves the companion event
// stream as server-sent events and the diff behind an approval card.
type broker struct {
	t      *testing.T
	server *httptest.Server

	mu         sync.Mutex
	streams    int
	lastSeqs   []string
	diffAuth   []string
	unauthored int
	firstBatch []protocol.Event
	replay     []protocol.Event
}

// newBroker starts the stand-in. The first stream sends firstBatch and then
// drops; every later stream sends replay and stays open until the client
// leaves.
func newBroker(t *testing.T, firstBatch, replay []protocol.Event) *broker {
	t.Helper()
	b := &broker{t: t, firstBatch: firstBatch, replay: replay}
	mux := http.NewServeMux()
	mux.HandleFunc("/events", b.events)
	mux.HandleFunc("/diff/1", b.diff)
	b.server = httptest.NewServer(mux)
	t.Cleanup(b.server.Close)
	return b
}

// endpoint returns the loopback stream address of the stand-in.
func (b *broker) endpoint() string { return b.server.URL + "/events" }

// authorized checks the pairing credential of a request.
func (b *broker) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+testSecret
}

func (b *broker) events(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		b.mu.Lock()
		b.unauthored++
		b.mu.Unlock()
		http.Error(w, "pairing required", http.StatusUnauthorized)
		return
	}
	b.mu.Lock()
	b.streams++
	first := b.streams == 1
	b.lastSeqs = append(b.lastSeqs, r.URL.Query().Get(remote.LastSeqParam))
	b.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	send := func(events []protocol.Event) {
		for _, event := range events {
			raw, err := json.Marshal(event)
			if err != nil {
				b.t.Errorf("marshal event: %v", err)
				return
			}
			fmt.Fprintf(w, ": keep-alive\ndata: %s\n\n", raw)
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	if first {
		send(b.firstBatch)
		return
	}
	send(b.replay)
	<-r.Context().Done()
}

func (b *broker) diff(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	b.diffAuth = append(b.diffAuth, r.Header.Get("Authorization"))
	b.mu.Unlock()
	if !b.authorized(r) {
		http.Error(w, "pairing required", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff")
	_, _ = fmt.Fprint(w, testPatch)
}

// event wraps a payload into a stream event.
func event(t *testing.T, seq int64, kind string, payload any) protocol.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", kind, err)
	}
	return protocol.Event{Seq: seq, EventID: fmt.Sprintf("event-%d", seq), Kind: kind, Payload: raw, CreatedAt: testTime}
}

func pendingCard(id, title, diffURL string) protocol.ApprovalCard {
	return protocol.ApprovalCard{
		ID: id, Kind: protocol.ApprovalPRMerge, Status: protocol.ApprovalStatusPending,
		Title: title, DiffURL: diffURL, CreatedBy: "bee-api", CreatedAt: testTime,
	}
}

func planSnapshot() protocol.PlanHexMapSnapshot {
	bee := &protocol.WorkBeeInstance{
		RunID: "run-api", Name: "Bee run-api", Role: "worker", Variant: protocol.BeeVisualWorkerAmber,
		TaskID: "task-api", Status: protocol.WorkBeeStatusRunning, ElapsedMs: 42000,
	}
	return protocol.PlanHexMapSnapshot{
		ProjectID: "project-core", PlanID: "plan-companion", PlanTitle: "Companion rollout",
		Tiles: []protocol.HexTile{
			{Coord: protocol.AxialCoord{Q: 0, R: 0}, WorkID: "task-root", ShortTitle: "Plan root", State: protocol.HexTileOpen},
			{Coord: protocol.AxialCoord{Q: 1, R: 0}, WorkID: "task-api", ShortTitle: "Companion API", State: protocol.HexTileInProgress, Bee: bee},
		},
		ActiveBees: []protocol.WorkBeeInstance{*bee},
		UpdatedAt:  testTime,
	}
}

func usageSnapshot() protocol.UsageAndContextSnapshot {
	return protocol.UsageAndContextSnapshot{
		SessionID: "session-core",
		ProjectID: "project-core",
		Context:   protocol.ContextThreshold{UsedTokens: 50000, MaxTokens: 200000, Percent: 25, PruneThresholdPercent: 65, CompactThresholdPercent: 80},
		Quotas: []protocol.QuotaBucket{
			{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour, Used: 30, Limit: 100, Percent: 30, PaceMarkerPercent: 50},
		},
		UpdatedAt: testTime,
	}
}

func badge(total int64) protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{TotalUnread: total, UpdatedAt: testTime}
}

// companion is the controller, view and session of one end-to-end run.
type companion struct {
	ctl     *app.Controller
	model   *mobileui.Model
	tt      *ui.Tester
	session *Session
	applied chan protocol.Event
	failed  chan error
	cancel  context.CancelFunc
	done    chan error
}

// startCompanion pairs a controller and its MyGo view with the stand-in and
// runs the stream in the background, as the phone app does.
func startCompanion(t *testing.T, endpoint, secret string) *companion {
	t.Helper()
	theme, err := mobileui.DefaultTheme()
	if err != nil {
		t.Fatalf("DefaultTheme: %v", err)
	}
	c := &companion{
		ctl:     app.NewController(theme, nil),
		applied: make(chan protocol.Event, 64),
		failed:  make(chan error, 64),
		done:    make(chan error, 1),
	}
	c.session, err = New(c.ctl, Config{
		Endpoint:  endpoint,
		Policy:    remote.Policy{AllowInsecureLoopback: true},
		SessionID: testSessionID,
		Secret:    secret,
		Backoff:   remote.Backoff{Base: time.Millisecond, Max: 5 * time.Millisecond},
	}, Hooks{
		OnApplied: func(e protocol.Event) {
			c.model.Changed()
			c.applied <- e
		},
		OnState: func(state remote.ConnectionState) {
			c.model.SetLink(mobileui.LinkState{Label: string(state), Online: state == remote.StateConnected})
		},
		OnApplyError: func(_ protocol.Event, err error) { c.failed <- err },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.model, err = mobileui.NewModel(c.ctl, mobileui.Options{Diffs: c.session, Async: func(fn func()) { fn() }})
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	c.tt = ui.NewTester(c.model.View, 390, 844)
	t.Cleanup(c.tt.Close)
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go func() { c.done <- c.session.Run(ctx) }()
	t.Cleanup(c.stop)
	return c
}

// stop ends the stream and waits for Run to return.
func (c *companion) stop() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	c.cancel = nil
	<-c.done
}

// waitApplied waits until n events reached the controller.
func (c *companion) waitApplied(t *testing.T, n int) []protocol.Event {
	t.Helper()
	var got []protocol.Event
	deadline := time.After(waitLimit)
	for len(got) < n {
		select {
		case e := <-c.applied:
			got = append(got, e)
		case <-deadline:
			var errs []error
			for len(c.failed) > 0 {
				errs = append(errs, <-c.failed)
			}
			t.Fatalf("applied %d of %d events; stats %+v; apply errors %v", len(got), n, c.session.Stats(), errs)
		}
	}
	return got
}

// click taps one element and settles the motion.
func (c *companion) click(t *testing.T, label string) {
	t.Helper()
	if err := c.tt.Click(label); err != nil {
		t.Fatalf("click %q: %v (texts %q)", label, err, c.tt.Texts())
	}
	c.tt.Advance(time.Second)
}

// want fails unless the view shows text.
func (c *companion) want(t *testing.T, text string) {
	t.Helper()
	if !c.tt.HasText(text) {
		t.Fatalf("view does not show %q; texts %q", text, c.tt.Texts())
	}
}

func TestStreamDrivesControllerAndView(t *testing.T) {
	first := []protocol.Event{
		event(t, 1, app.KindBadgeUpdated, badge(3)),
		event(t, 2, app.KindPlanHexMapUpdated, planSnapshot()),
		event(t, 3, app.KindApprovalUpdated, pendingCard("approval-1", "Merge companion shell", "/diff/1")),
	}
	replay := []protocol.Event{
		// Seq 3 is replayed by the broker after the reconnect and must be
		// dropped as a duplicate.
		event(t, 3, app.KindApprovalUpdated, pendingCard("approval-1", "Merge companion shell", "/diff/1")),
		event(t, 4, app.KindUsageUpdated, usageSnapshot()),
		event(t, 5, app.KindApprovalUpdated, pendingCard("approval-2", "Merge usage meters", "")),
	}
	b := newBroker(t, first, replay)
	c := startCompanion(t, b.endpoint(), testSecret)

	applied := c.waitApplied(t, 5)
	for i, e := range applied {
		if e.Seq != int64(i+1) {
			t.Fatalf("applied event %d has seq %d", i, e.Seq)
		}
	}
	// The reconnector records the applied sequence only after the handler
	// returns, so the stream can trail the OnApplied notification that
	// reported the last event. Wait for the stats to catch up.
	stats := c.session.Stats()
	deadline := time.Now().Add(waitLimit)
	for stats.LastSeq != 5 || stats.Duplicates < 1 || stats.Reconnects < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("stream stats = %+v", stats)
		}
		time.Sleep(5 * time.Millisecond)
		stats = c.session.Stats()
	}
	b.mu.Lock()
	lastSeqs := append([]string(nil), b.lastSeqs...)
	b.mu.Unlock()
	if len(lastSeqs) < 2 || lastSeqs[0] != "" || lastSeqs[1] != "3" {
		t.Fatalf("broker saw last_seq %q, want a fresh open then a resume after 3", lastSeqs)
	}

	// The posted refreshes reach the view on its next frame.
	c.tt.Frame()
	if got := c.ctl.Bots().TotalUnread(); got != 3 {
		t.Fatalf("controller unread = %d", got)
	}
	c.want(t, "connected")

	c.click(t, "Hive")
	c.want(t, "Companion rollout")
	c.want(t, "Companion API")

	c.click(t, "Usage")
	c.want(t, "Claude Max")
	c.want(t, "30%")
	c.want(t, "50K of 200K tokens")

	c.click(t, "Approvals")
	c.want(t, "2 pending")
	c.want(t, "Merge companion shell")
	c.want(t, "Merge usage meters")

	// The diff link is relative to the broker and carries the credential.
	c.click(t, "View diff Merge companion shell")
	c.want(t, "apps/mobile/main.go")
	c.want(t, "+1")
	b.mu.Lock()
	diffAuth := append([]string(nil), b.diffAuth...)
	b.mu.Unlock()
	if len(diffAuth) != 1 || diffAuth[0] != "Bearer "+testSecret {
		t.Fatalf("diff requests carried %q", diffAuth)
	}
	c.click(t, "Close diff")

	c.click(t, "Approve Merge companion shell")
	c.click(t, "Reject Merge usage meters")
	decisions := c.ctl.Approvals().Decisions()
	if len(decisions) != 2 || decisions[0].Action != app.ApprovalApprove || decisions[1].Action != app.ApprovalReject {
		t.Fatalf("decisions = %+v", decisions)
	}
	c.want(t, "Nothing to approve")

	c.stop()
	if c.session.ApplyErrors() != 0 {
		t.Fatalf("apply errors = %d", c.session.ApplyErrors())
	}
}

func TestMalformedEventKeepsStreamRunning(t *testing.T) {
	broken := protocol.Event{Seq: 1, EventID: "event-1", Kind: app.KindApprovalUpdated, Payload: json.RawMessage(`{"id":"approval-x"}`), CreatedAt: testTime}
	first := []protocol.Event{
		broken,
		event(t, 2, app.KindApprovalUpdated, pendingCard("approval-1", "Merge companion shell", "")),
	}
	b := newBroker(t, first, nil)
	c := startCompanion(t, b.endpoint(), testSecret)
	c.waitApplied(t, 1)
	select {
	case err := <-c.failed:
		if !errors.Is(err, app.ErrInvalidApproval) {
			t.Fatalf("apply error = %v, want ErrInvalidApproval", err)
		}
	case <-time.After(waitLimit):
		t.Fatal("the malformed card was not reported")
	}
	if got := c.ctl.Approvals().Pending(); got != 1 {
		t.Fatalf("pending = %d, want the valid card only", got)
	}
	// The reconnector records the applied sequence only after the handler
	// returns, so the stream can trail the OnApplied notification that
	// reported the malformed event. Wait for the sequence to catch up.
	deadline := time.Now().Add(waitLimit)
	for {
		lastSeq := c.session.Stats().LastSeq
		if lastSeq >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last seq = %d, want the stream to move past the malformed event", lastSeq)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWrongSecretNeverDeliversEvents(t *testing.T) {
	b := newBroker(t, []protocol.Event{event(t, 1, app.KindBadgeUpdated, badge(3))}, nil)
	c := startCompanion(t, b.endpoint(), "wrong-secret")
	deadline := time.Now().Add(waitLimit)
	for {
		b.mu.Lock()
		rejected := b.unauthored
		b.mu.Unlock()
		if rejected >= 2 || time.Now().After(deadline) {
			break
		}
		select {
		case e := <-c.applied:
			t.Fatalf("an unpaired client received event %d", e.Seq)
		case <-time.After(5 * time.Millisecond):
		}
	}
	c.stop()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unauthored < 2 || b.streams != 0 {
		t.Fatalf("broker rejected %d opens and served %d streams", b.unauthored, b.streams)
	}
	if c.session.Stats().Delivered != 0 {
		t.Fatalf("stats = %+v", c.session.Stats())
	}
}

func TestNewValidatesPairing(t *testing.T) {
	theme, err := mobileui.DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	cases := []struct {
		name string
		ctl  *app.Controller
		cfg  Config
		want error
	}{
		{name: "no controller", cfg: Config{Endpoint: "https://broker.example/events", SessionID: "s", Secret: "x"}, want: ErrNoController},
		{name: "plaintext remote", ctl: ctl, cfg: Config{Endpoint: "http://broker.example/events", SessionID: "s", Secret: "x"}, want: remote.ErrInsecureEndpoint},
		{name: "loopback without opt in", ctl: ctl, cfg: Config{Endpoint: "http://127.0.0.1:9/events", SessionID: "s", Secret: "x"}, want: remote.ErrInsecureEndpoint},
		{name: "missing secret", ctl: ctl, cfg: Config{Endpoint: "https://broker.example/events", SessionID: "s"}, want: remote.ErrMissingToken},
		{name: "missing session", ctl: ctl, cfg: Config{Endpoint: "wss://broker.example/events", Secret: "x"}, want: remote.ErrMissingToken},
	}
	for _, tc := range cases {
		if _, err := New(tc.ctl, tc.cfg, Hooks{}); !errors.Is(err, tc.want) {
			t.Errorf("%s: New = %v, want %v", tc.name, err, tc.want)
		}
	}
	s, err := New(ctl, Config{Endpoint: "wss://broker.example/events", SessionID: "s", Secret: "x"}, Hooks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := s.Endpoint().String(); got != "wss://broker.example/events" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestFetchDiffPolicy(t *testing.T) {
	var otherAuth []string
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth = append(otherAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("+", MaxDiffBytes+1)))
		case "/missing":
			http.NotFound(w, r)
		default:
			_, _ = fmt.Fprint(w, testPatch)
		}
	}))
	t.Cleanup(other.Close)
	b := newBroker(t, nil, nil)
	theme, err := mobileui.DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(app.NewController(theme, nil), Config{
		Endpoint: b.endpoint(), Policy: remote.Policy{AllowInsecureLoopback: true},
		SessionID: testSessionID, Secret: testSecret,
	}, Hooks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	// Relative and absolute links to the broker carry the credential.
	for _, link := range []string{"/diff/1", b.server.URL + "/diff/1"} {
		text, err := s.FetchDiff(ctx, link)
		if err != nil || text != testPatch {
			t.Fatalf("FetchDiff(%q) = %q, %v", link, text, err)
		}
	}
	// Another origin gets the diff without the credential.
	if _, err := s.FetchDiff(ctx, other.URL+"/diff"); err != nil {
		t.Fatalf("FetchDiff(other) = %v", err)
	}
	mu.Lock()
	if len(otherAuth) != 1 || otherAuth[0] != "" {
		t.Fatalf("another origin received Authorization %q", otherAuth)
	}
	mu.Unlock()
	if _, err := s.FetchDiff(ctx, other.URL+"/big"); !errors.Is(err, ErrDiffTooLarge) {
		t.Fatalf("oversized diff = %v, want ErrDiffTooLarge", err)
	}
	if _, err := s.FetchDiff(ctx, other.URL+"/missing"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("missing diff = %v, want a 404 error", err)
	}
	if _, err := s.FetchDiff(ctx, "http://diffs.example/1"); !errors.Is(err, remote.ErrInsecureEndpoint) {
		t.Fatalf("plaintext remote diff = %v, want ErrInsecureEndpoint", err)
	}
	if _, err := s.FetchDiff(ctx, "https://user:pass@diffs.example/1"); !errors.Is(err, remote.ErrInvalidEndpoint) {
		t.Fatalf("diff link with credentials = %v, want ErrInvalidEndpoint", err)
	}
	if _, err := s.FetchDiff(ctx, "  "); !errors.Is(err, ErrDiffURL) {
		t.Fatalf("empty diff link = %v, want ErrDiffURL", err)
	}
}
