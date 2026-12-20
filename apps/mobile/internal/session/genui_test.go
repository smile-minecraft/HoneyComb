package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiBroker is a honeycombd stand-in that serves the companion stream, the
// boot health probe and the GenUI snapshot route on one loopback origin.
type genuiBroker struct {
	t      *testing.T
	server *httptest.Server

	mu        sync.Mutex
	boots     []string
	probes    int
	streams   int
	lastSeqs  []string
	snapshots int
	artifacts map[string][]protocol.UIArtifact
	first     []protocol.Event

	// next is the batch the second stream sends before it closes, hold keeps
	// that stream open until the test releases it, and snapshotSkip lets that
	// many genui.snapshot calls through before snapshotDown of them fail.
	next         []protocol.Event
	hold         chan struct{}
	snapshotSkip int
	snapshotDown int
	snapshotErrs int

	// dispatchCode is the JSON-RPC error the broker answers genui.dispatchAction
	// with. Zero keeps the method not found answer of the remote gateway.
	dispatchCode int
	dispatchMsg  string
}

// newGenUIBroker starts the stand-in. The health probe reports boots in order
// and repeats the last one, the snapshot route answers with the artifacts of
// the boot the probe last named, and the first stream sends first and drops.
func newGenUIBroker(t *testing.T, boots []string, artifacts map[string][]protocol.UIArtifact, first []protocol.Event) *genuiBroker {
	t.Helper()
	b := &genuiBroker{t: t, boots: boots, artifacts: artifacts, first: first}
	mux := http.NewServeMux()
	mux.HandleFunc("/events", b.events)
	mux.HandleFunc(remote.BootPath, b.health)
	mux.HandleFunc(remote.RPCPath, b.rpc)
	b.server = httptest.NewServer(mux)
	t.Cleanup(b.server.Close)
	return b
}

// endpoint returns the loopback stream address of the stand-in.
func (b *genuiBroker) endpoint() string { return b.server.URL + "/events" }

// bootAt returns the boot of one probe number, one based.
func (b *genuiBroker) bootAt(probe int) string {
	if len(b.boots) == 0 {
		return ""
	}
	index := probe - 1
	if index < 0 {
		index = 0
	}
	if index >= len(b.boots) {
		index = len(b.boots) - 1
	}
	return b.boots[index]
}

// authorized checks the pairing credential of a request.
func (b *genuiBroker) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+testSecret
}

// events serves the companion event stream.
func (b *genuiBroker) events(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		http.Error(w, "pairing required", http.StatusUnauthorized)
		return
	}
	b.mu.Lock()
	b.streams++
	stream := b.streams
	b.lastSeqs = append(b.lastSeqs, r.URL.Query().Get(remote.LastSeqParam))
	b.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	switch {
	case stream == 1:
		b.writeEvents(w, flusher, b.first)
	case stream == 2 && (len(b.next) > 0 || b.hold != nil):
		b.writeEvents(w, flusher, b.next)
		if b.hold != nil {
			select {
			case <-b.hold:
			case <-r.Context().Done():
			}
		}
	default:
		<-r.Context().Done()
	}
}

// writeEvents sends one batch of events on an open stream.
func (b *genuiBroker) writeEvents(w http.ResponseWriter, flusher http.Flusher, events []protocol.Event) {
	for _, e := range events {
		raw, err := json.Marshal(e)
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

// health names the broker boot of the current probe.
func (b *genuiBroker) health(w http.ResponseWriter, _ *http.Request) {
	b.mu.Lock()
	b.probes++
	boot := b.bootAt(b.probes)
	b.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "bootId": boot})
}

// rpc answers genui.snapshot with the artifacts of the current boot.
func (b *genuiBroker) rpc(w http.ResponseWriter, r *http.Request) {
	if !b.authorized(r) {
		http.Error(w, "pairing required", http.StatusUnauthorized)
		return
	}
	var request struct {
		Method string `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		b.t.Errorf("decode rpc request: %v", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	b.mu.Lock()
	dispatchCode, dispatchMsg := b.dispatchCode, b.dispatchMsg
	if request.Method != protocol.GenUIMethodSnapshot {
		b.mu.Unlock()
		code := dispatchCode
		if code == 0 {
			code = -32601
		}
		message := dispatchMsg
		if message == "" {
			message = "method not found: " + request.Method
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"error":   map[string]any{"code": code, "message": message},
		})
		return
	}
	b.snapshots++
	if b.snapshots > b.snapshotSkip && b.snapshotDown > 0 {
		b.snapshotDown--
		b.snapshotErrs++
		b.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"error":   map[string]any{"code": -32000, "message": "snapshot temporarily unavailable"},
		})
		return
	}
	boot := b.bootAt(b.probes)
	artifacts := append([]protocol.UIArtifact(nil), b.artifacts[boot]...)
	b.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"result":  protocol.GenUISnapshot{BootID: boot, LastSeq: 0, Artifacts: artifacts},
	})
}

// genuiArtifact returns a valid artifact that waits for a human decision.
func genuiArtifact(t *testing.T, id, title string) protocol.UIArtifact {
	t.Helper()
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      "appr_" + id,
		Title:           title,
		Summary:         "The lead wants to start the rollout.",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          protocol.ApprovalStatusPending,
		ApproveActionID: "act_" + id + "_approve",
		RejectActionID:  "act_" + id + "_reject",
	})
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	artifact := protocol.UIArtifact{
		ID:          id,
		SurfaceKind: protocol.UISurfaceNotificationAction,
		ProjectID:   "prj_mobile",
		SessionID:   "sess_mobile",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       title,
		Revision:    1,
		Tree: protocol.DeclarativeUINode{
			ID:   id + "_root",
			Type: protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{
				{ID: id + "_approval", Type: protocol.UINodeApproval, Props: props},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "act_" + id + "_approve", Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: "act_" + id + "_reject", Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
		},
		CreatedAt: testTime,
		UpdatedAt: testTime,
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s is not valid: %v", id, err)
	}
	return artifact
}

// TestSessionRefetchesSnapshotAfterABootChange checks the mobile reconnection
// contract of a restarted broker: the boot probe notices the new boot, the
// cursor is rewound, the snapshot is refetched before the stream is reopened,
// and the artifacts of the old boot never survive the resync.
func TestSessionRefetchesSnapshotAfterABootChange(t *testing.T) {
	oldArtifact := genuiArtifact(t, "art_old", "Old boot approval")
	newArtifact := genuiArtifact(t, "art_new", "New boot approval")
	b := newGenUIBroker(t,
		[]string{"boot-a", "boot-b"},
		map[string][]protocol.UIArtifact{
			"boot-a": {oldArtifact},
			"boot-b": {newArtifact},
		},
		[]protocol.Event{event(t, 1, string(protocol.GenUIEventArtifactUpserted), oldArtifact)},
	)
	c := startCompanion(t, b.endpoint(), testSecret)

	deadline := time.After(waitLimit)
	for {
		store := c.ctl.GenUI()
		if store.BootID() == "boot-b" && store.Len() == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("store = boot %q with %d artifacts; stats %+v",
				store.BootID(), store.Len(), c.session.Stats())
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}

	store := c.ctl.GenUI()
	if _, ok := store.Artifact("art_new"); !ok {
		t.Fatalf("artifacts after the boot change = %+v, want the new boot artifact", store.Artifacts())
	}
	if _, ok := store.Artifact("art_old"); ok {
		t.Fatal("an artifact of the previous boot survived the snapshot refetch")
	}
	cards := c.ctl.DecisionCards(3)
	if len(cards) != 1 || cards[0].ArtifactID != "art_new" {
		t.Fatalf("decision cards = %+v, want the new boot card", cards)
	}

	// The snapshot is refetched before the stream is reopened, so wait for the
	// resubscription the refetch unlocks.
	reopen := time.After(waitLimit)
	for {
		b.mu.Lock()
		streams := b.streams
		b.mu.Unlock()
		if streams >= 2 {
			break
		}
		select {
		case <-reopen:
			t.Fatalf("subscriptions = %d; stats %+v", streams, c.session.Stats())
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}

	b.mu.Lock()
	seqs := append([]string(nil), b.lastSeqs...)
	snapshots := b.snapshots
	b.mu.Unlock()
	if len(seqs) < 2 {
		t.Fatalf("subscriptions = %q, want a resubscription after the boot change", seqs)
	}
	if seqs[0] != "" && seqs[0] != "0" {
		t.Fatalf("first subscription last_seq = %q, want 0", seqs[0])
	}
	if seqs[1] != "" && seqs[1] != "0" {
		t.Fatalf("resubscription last_seq = %q, want 0 after the boot change", seqs[1])
	}
	if snapshots < 2 {
		t.Fatalf("snapshot fetches = %d, want the snapshot refetched for the new boot", snapshots)
	}
	if got := c.session.Stats().BootResets; got != 1 {
		t.Fatalf("BootResets = %d, want 1", got)
	}
	if got := c.session.Stats().BootID; got != "boot-b" {
		t.Fatalf("BootID = %q, want boot-b", got)
	}
}

// TestSessionKeepsItsCursorWhenTheBrokerBootIsUnknown checks that a broker
// which does not serve the health probe keeps the pairing on the old rules: the
// stream resumes at its cursor and no snapshot is refetched.
func TestSessionKeepsItsCursorWhenTheBrokerBootIsUnknown(t *testing.T) {
	artifact := genuiArtifact(t, "art_one", "Release approval")
	b := newBroker(t,
		[]protocol.Event{event(t, 1, string(protocol.GenUIEventArtifactUpserted), artifact)},
		[]protocol.Event{event(t, 2, app.KindBadgeUpdated, badge(4))},
	)
	c := startCompanion(t, b.endpoint(), testSecret)
	c.waitApplied(t, 2)

	if got := c.session.Stats().BootResets; got != 0 {
		t.Fatalf("BootResets = %d, want 0 without a boot probe", got)
	}
	if got := c.session.Stats().BootID; got != "" {
		t.Fatalf("BootID = %q, want empty without a boot probe", got)
	}
	b.mu.Lock()
	seqs := append([]string(nil), b.lastSeqs...)
	b.mu.Unlock()
	if len(seqs) < 2 {
		t.Fatalf("subscriptions = %v, want a resubscription", seqs)
	}
	if seqs[1] != "1" {
		t.Fatalf("resubscription last_seq = %q, want the cursor 1", seqs[1])
	}
}

// TestSessionDispatchesActionsOverTheValidatedOrigin checks the action path of
// the companion: a broker that refuses device actions is reported as
// genui.ErrNotAuthorised, so the view rolls its optimistic lock back.
func TestSessionDispatchesActionsOverTheValidatedOrigin(t *testing.T) {
	artifact := genuiArtifact(t, "art_one", "Release approval")
	b := newGenUIBroker(t,
		[]string{"boot-a"},
		map[string][]protocol.UIArtifact{"boot-a": {artifact}},
		nil,
	)
	c := startCompanion(t, b.endpoint(), testSecret)
	action := protocol.UIActionEvent{
		RequestID:       "mob_once",
		ArtifactID:      artifact.ID,
		ArtifactVersion: artifact.Revision,
		NodeID:          artifact.ID + "_approval",
		ActionID:        "act_art_one_approve",
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"approvalId": "appr_art_one", "decision": "approved"},
		Actor:           "mobile-companion",
		Timestamp:       testTime,
	}
	if _, err := c.session.DispatchGenUIAction(t.Context(), action); !errors.Is(err, genui.ErrNotAuthorised) {
		t.Fatalf("DispatchGenUIAction() error = %v, want genui.ErrNotAuthorised", err)
	}
}

// TestSessionReportsABrokerRefusalAsRejected checks that a JSON-RPC error the
// broker itself answered is a refusal of that very request: the operator is not
// asked to tap again, because the same request id can only be refused again.
func TestSessionReportsABrokerRefusalAsRejected(t *testing.T) {
	artifact := genuiArtifact(t, "art_one", "Release approval")
	b := newGenUIBroker(t,
		[]string{"boot-a"},
		map[string][]protocol.UIArtifact{"boot-a": {artifact}},
		nil,
	)
	b.dispatchCode = -32602
	b.dispatchMsg = "invalid params: approvalId is unknown"
	c := startCompanion(t, b.endpoint(), testSecret)
	action := protocol.UIActionEvent{
		RequestID:       "mob_refused",
		ArtifactID:      artifact.ID,
		ArtifactVersion: artifact.Revision,
		NodeID:          artifact.ID + "_approval",
		ActionID:        "act_art_one_approve",
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"approvalId": "appr_art_one", "decision": "approved"},
		Actor:           "mobile-companion",
		Timestamp:       testTime,
	}
	_, err := c.session.DispatchGenUIAction(t.Context(), action)
	if !errors.Is(err, genui.ErrActionRejected) {
		t.Fatalf("DispatchGenUIAction() error = %v, want genui.ErrActionRejected", err)
	}
	if errors.Is(err, genui.ErrRetryable) {
		t.Fatalf("DispatchGenUIAction() error = %v, must not be classified as retryable", err)
	}
}

// genuiArtifactAtRevision is the decision artifact of the companion fixture at
// one artifact revision.
func genuiArtifactAtRevision(t *testing.T, id, title string, revision int) protocol.UIArtifact {
	t.Helper()
	artifact := genuiArtifact(t, id, title)
	artifact.Revision = revision
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact %s at revision %d is not valid: %v", id, revision, err)
	}
	return artifact
}

// waitGenUIArtifact waits for the store to hold one artifact with the given
// title at the given revision.
func waitGenUIArtifact(t *testing.T, store *genui.Store, id, title string, revision int) {
	t.Helper()
	deadline := time.After(waitLimit)
	for {
		held, ok := store.Artifact(id)
		if ok && held.Title == title && held.Revision == revision {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("artifact %s = %+v (%v), want %q at revision %d", id, held, ok, title, revision)
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
}

// TestSessionRefetchesSnapshotAfterABootChangeWhenTheFirstRefetchFails checks
// the boot change of a broker that restarts while the phone is not looking: the
// artifacts of the old boot are dropped as soon as the new boot is observed, the
// fresh revision 1 the new boot publishes is applied, and the snapshot refetch
// that failed once is retried on the next session instead of being dropped.
func TestSessionRefetchesSnapshotAfterABootChangeWhenTheFirstRefetchFails(t *testing.T) {
	stale := genuiArtifactAtRevision(t, "art_one", "Old boot approval", 3)
	fresh := genuiArtifactAtRevision(t, "art_one", "New boot approval", 1)
	settled := genuiArtifactAtRevision(t, "art_one", "New boot approval v2", 2)
	b := newGenUIBroker(t,
		[]string{"boot-a", "boot-b"},
		map[string][]protocol.UIArtifact{
			"boot-a": {stale},
			"boot-b": {settled},
		},
		nil,
	)
	b.next = []protocol.Event{event(t, 1, string(protocol.GenUIEventArtifactUpserted), fresh)}
	b.snapshotSkip = 1
	b.snapshotDown = 1
	b.hold = make(chan struct{})
	c := startCompanion(t, b.endpoint(), testSecret)

	// The old boot survives the pairing snapshot, then the boot change drops it
	// and the new boot's revision 1 upsert lands on an empty store.
	waitGenUIArtifact(t, c.ctl.GenUI(), "art_one", "New boot approval", 1)
	store := c.ctl.GenUI()
	if store.BootID() != "boot-b" {
		t.Fatalf("store boot = %q, want boot-b", store.BootID())
	}
	if cards := c.ctl.DecisionCards(3); len(cards) != 1 || cards[0].Title != "New boot approval" {
		t.Fatalf("decision cards = %+v, want only the card of the new boot", cards)
	}
	if len(store.Artifacts()) != 1 {
		t.Fatalf("artifacts after the boot change = %+v, want only the new boot artifact", store.Artifacts())
	}

	// The second stream now ends, so the next session retries the snapshot
	// refetch that failed and the new boot's own revision wins.
	close(b.hold)
	waitGenUIArtifact(t, store, "art_one", "New boot approval v2", 2)
	if cards := c.ctl.DecisionCards(3); len(cards) != 1 || cards[0].Title != "New boot approval v2" {
		t.Fatalf("decision cards = %+v, want the refetched card of the new boot", cards)
	}
	b.mu.Lock()
	snapshots, snapshotErrs := b.snapshots, b.snapshotErrs
	b.mu.Unlock()
	if snapshotErrs != 1 {
		t.Fatalf("failed snapshot refetches = %d, want 1", snapshotErrs)
	}
	if snapshots < 3 {
		t.Fatalf("snapshot fetches = %d, want the failed refetch retried", snapshots)
	}
	if got := c.session.Stats().BootResets; got != 1 {
		t.Fatalf("BootResets = %d, want 1", got)
	}
	if got := c.session.Stats().BootID; got != "boot-b" {
		t.Fatalf("BootID = %q, want boot-b", got)
	}
}
