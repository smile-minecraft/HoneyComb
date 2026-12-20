package genui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// countingStore wraps the recording store and counts every session document a
// runtime opens, so a test can pin that a lookup stays inside one session.
type countingStore struct {
	*recordingStore
	mu     sync.Mutex
	loaded map[string]int
}

func newCountingStore() *countingStore {
	return &countingStore{recordingStore: newRecordingStore(), loaded: make(map[string]int)}
}

func (s *countingStore) LoadSession(ctx context.Context, sessionID string) (SessionRecord, error) {
	s.mu.Lock()
	s.loaded[sessionID]++
	s.mu.Unlock()
	return s.recordingStore.LoadSession(ctx, sessionID)
}

func (s *countingStore) loads() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.loaded))
	for id, count := range s.loaded {
		out[id] = count
	}
	return out
}

func (s *countingStore) totalLoads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, count := range s.loaded {
		total += count
	}
	return total
}

func (s *countingStore) resetLoads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded = make(map[string]int)
}

func TestHandleActionKeepsAClosedArtifactReplayInsideItsSession(t *testing.T) {
	t.Parallel()
	store := newCountingStore()
	clock := newFakeClock()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	first, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-1"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()

	sessionA := testArtifact("art_a", "sess_a",
		stackTree(buttonNode("refresh", "Refresh", "act_refresh")), replyAction("act_refresh", "Refresh"))
	if _, err := first.Render(ctx, sessionA); err != nil {
		t.Fatalf("Render(session A): %v", err)
	}
	sessionB := testArtifact("art_b", "sess_b",
		stackTree(buttonNode("refresh", "Refresh", "act_refresh")), replyAction("act_refresh", "Refresh"))
	if _, err := first.Render(ctx, sessionB); err != nil {
		t.Fatalf("Render(session B): %v", err)
	}

	event := testEvent("req_a", "art_a", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	ack, err := first.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want delivered", ack)
	}
	if closed, err := first.Close(ctx, CloseRequest{ArtifactID: "art_a", SessionID: "sess_a"}); err != nil || !closed {
		t.Fatalf("Close = %v, %v", closed, err)
	}

	// A fresh runtime over the same store holds neither session in memory.
	second, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-2"), WithActionRouter(&fakeRouter{}))
	if err != nil {
		t.Fatalf("NewRuntime(second): %v", err)
	}
	store.resetLoads()

	// The closed artifact replays the ack its own session recorded, and only
	// that session document is opened.
	replay, err := second.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction(replay of a closed artifact): %v", err)
	}
	if replay != ack {
		t.Fatalf("replayed ack = %+v, want %+v", replay, ack)
	}
	if loads := store.loads(); len(loads) != 1 || loads["sess_a"] != 1 {
		t.Fatalf("the closed replay opened %v, want only sess_a once", loads)
	}

	// The same requestId with an artifact id the index does not know answers
	// "not open" and reads no session document at all: the other session's
	// ack can never come back here.
	store.resetLoads()
	foreign, err := second.HandleAction(ctx, testActor, testEvent("req_a", "art_unknown", 1, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(unknown artifact): %v", err)
	}
	if foreign.Status != protocol.UIActionAckError || !strings.Contains(foreign.Message, "not open") {
		t.Fatalf("unknown artifact ack = %+v, want an error saying the artifact is not open", foreign)
	}
	if loads := store.totalLoads(); loads != 0 {
		t.Fatalf("an unknown artifact id opened %d session documents, want 0", loads)
	}
	for _, leaked := range []string{"sess_a", "sess_b", "art_a", "art_b", "req_a"} {
		if strings.Contains(foreign.Message, leaked) {
			t.Fatalf("the refusal names %q: %s", leaked, foreign.Message)
		}
	}
}

func TestApprovalDecisionIsKeyedByApprovalIDNotNodeID(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()

	first := testArtifact("art_apr_a", "sess_1",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	renderedFirst, err := rt.Render(ctx, first)
	if err != nil {
		t.Fatalf("Render(first card): %v", err)
	}
	copyCard := testArtifact("art_apr_b", "sess_1",
		stackTree(approvalNode("approval_copy", "apr_1", "pending", "act_approve_b", "act_reject_b")),
		approveAction("act_approve_b"), approveAction("act_reject_b"))
	if _, err := rt.Render(ctx, copyCard); err != nil {
		t.Fatalf("Render(copy card): %v", err)
	}

	decided, err := rt.HandleAction(ctx, testActor, testEvent("req_approve", "art_apr_a", renderedFirst.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(apr_1): %v", err)
	}
	if decided.Status != protocol.UIActionAckDelivered || decided.UpdatedRevision != 2 {
		t.Fatalf("apr_1 ack = %+v, want delivered at revision 2", decided)
	}

	// The same node id now carries a new approvalId: apr_2 is a new approval
	// and must not inherit the decision of apr_1.
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      "apr_2",
		Title:           "Merge pull request 60",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          protocol.ApprovalStatusPending,
		Summary:         "Second approval",
		ApproveActionID: "act_approve",
		RejectActionID:  "act_reject",
	})
	if err != nil {
		t.Fatalf("encoding apr_2 props: %v", err)
	}
	patched, err := rt.Patch(ctx, PatchRequest{
		ArtifactID:   "art_apr_a",
		SessionID:    "sess_1",
		BaseRevision: decided.UpdatedRevision,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetProps, NodeID: "approval", Props: props},
		}},
	})
	if err != nil {
		t.Fatalf("Patch(apr_1 -> apr_2): %v", err)
	}
	if patched.Revision != 3 {
		t.Fatalf("patched revision = %d, want 3", patched.Revision)
	}

	second, err := rt.HandleAction(ctx, testActor, testEvent("req_approve_2", "art_apr_a", patched.Revision, "approval", "act_approve", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(apr_2): %v", err)
	}
	if second.Status != protocol.UIActionAckDelivered {
		t.Fatalf("apr_2 ack = %+v, want delivered: a new approvalId under the same node id is a new approval", second)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want 2", router.count())
	}

	// apr_1 stays decided wherever its card is rendered.
	still, err := rt.HandleAction(ctx, testActor, testEvent("req_approve_copy", "art_apr_b", 1, "approval_copy", "act_approve_b", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(apr_1 copy card): %v", err)
	}
	if still.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("apr_1 copy card ack = %+v, want already_resolved", still)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want the decided apr_1 to never route again", router.count())
	}
}

func TestSingleUseFormIdentityFollowsFormID(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()

	artifact := testArtifact("art_form", "sess_1",
		stackTree(formNode("form", "act_submit", `{"singleUse":true,"formId":"intake-1"}`)),
		replyAction("act_submit", "Submit"))
	rendered, err := rt.Render(ctx, artifact)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	submit := func(requestID string, revision int) protocol.UIActionAck {
		t.Helper()
		ack, err := rt.HandleAction(ctx, testActor, testEvent(requestID, "art_form", revision, "form", "act_submit", protocol.UIActionTargetAgentReply))
		if err != nil {
			t.Fatalf("HandleAction(%s): %v", requestID, err)
		}
		return ack
	}
	if ack := submit("req_1", rendered.Revision); ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("first submit ack = %+v, want delivered", ack)
	}
	if ack := submit("req_2", rendered.Revision); ack.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second submit ack = %+v, want already_resolved", ack)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the single-use form to route once", router.count())
	}

	// The same node id carrying a new formId is a new form.
	patched, err := rt.Patch(ctx, PatchRequest{
		ArtifactID:   "art_form",
		SessionID:    "sess_1",
		BaseRevision: rendered.Revision,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetProps, NodeID: "form", Props: json.RawMessage(`{"singleUse":true,"formId":"intake-2"}`)},
		}},
	})
	if err != nil {
		t.Fatalf("Patch(new formId): %v", err)
	}
	if ack := submit("req_3", patched.Revision); ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("submit of the new form ack = %+v, want delivered", ack)
	}
	if router.count() != 2 {
		t.Fatalf("router calls = %d, want the new formId to route again", router.count())
	}
}

func TestPendingPlaceholderExpiresIntoASettledErrorAck(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	clock := newFakeClock()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	first, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-1"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	rendered := renderReplyFixture(t, first)

	// The settled record cannot be written once, so the stored document keeps
	// the in-flight placeholder - the crash the placeholder exists for.
	failed := false
	store.setFailSave(func(record SessionRecord) error {
		if failed {
			return nil
		}
		for _, proc := range record.Processed {
			if proc.RequestID == "req_1" && !proc.Pending {
				failed = true
				return errors.New("simulated disk failure")
			}
		}
		return nil
	})
	event := testEvent("req_1", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := first.HandleAction(ctx, testActor, event); err == nil {
		t.Fatal("HandleAction returned nil error while the outcome could not be persisted")
	}
	store.setFailSave(nil)
	if placeholder, ok := store.savedProcessed(t, "req_1"); !ok || !placeholder.Pending {
		t.Fatalf("stored record = %+v, want the in-flight placeholder", placeholder)
	}

	// Two minutes later the placeholder is past its lifetime.
	clock.Advance(2 * time.Minute)
	routerTwo := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	second, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-2"), WithActionRouter(routerTwo),
		WithPendingRequestTTL(time.Minute), WithMaxProcessedRequests(1))
	if err != nil {
		t.Fatalf("NewRuntime(second): %v", err)
	}
	converged, err := second.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction(stale placeholder): %v", err)
	}
	if converged.Status != protocol.UIActionAckError || !strings.Contains(converged.Message, "did not settle in time") {
		t.Fatalf("converged ack = %+v, want the stale placeholder settled as an error", converged)
	}
	if routerTwo.count() != 0 {
		t.Fatalf("router calls = %d, want a stale placeholder to never deliver", routerTwo.count())
	}
	settled, ok := store.savedProcessed(t, "req_1")
	if !ok || settled.Pending {
		t.Fatalf("persisted record = %+v, want the settled error ack", settled)
	}

	// The settled record counts towards the cap like any other, so the session
	// can retire it and the requestId stops occupying the session.
	if _, err := second.HandleAction(ctx, testActor, testEvent("req_2", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)); err != nil {
		t.Fatalf("HandleAction(req_2): %v", err)
	}
	if routerTwo.count() != 1 {
		t.Fatalf("router calls = %d, want 1", routerTwo.count())
	}
	if _, err := second.HandleAction(ctx, testActor, event); err != nil {
		t.Fatalf("HandleAction(req_1 after the cap retired it): %v", err)
	}
	if routerTwo.count() != 2 {
		t.Fatalf("router calls = %d, want the retired requestId to route again", routerTwo.count())
	}
}

func TestHandleActionDoesNotRouteWhenThePlaceholderCannotBeSaved(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	clock := newFakeClock()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	store.setFailSave(func(record SessionRecord) error {
		for _, proc := range record.Processed {
			if proc.Pending {
				return errors.New("simulated disk failure")
			}
		}
		return nil
	})
	event := testEvent("req_unsaved", "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, testActor, event); err == nil {
		t.Fatal("HandleAction returned nil error while the in-flight placeholder could not be persisted")
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want no delivery when the placeholder was not persisted", router.count())
	}

	// Nothing was recorded, so the retry is delivered once the store recovers.
	store.setFailSave(nil)
	ack, err := rt.HandleAction(ctx, testActor, event)
	if err != nil {
		t.Fatalf("HandleAction(retry): %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered || router.count() != 1 {
		t.Fatalf("retry ack = %+v with %d calls, want one delivered route", ack, router.count())
	}
}

func TestHandleActionRejectsOversizedRequestID(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()
	rendered := renderReplyFixture(t, rt)

	tooLong := strings.Repeat("r", MaxRequestIDLength+1)
	event := testEvent(tooLong, "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, testActor, event); !errors.Is(err, ErrRequestIDInvalid) {
		t.Fatalf("HandleAction(oversized requestId) error = %v, want ErrRequestIDInvalid", err)
	}
	if router.count() != 0 {
		t.Fatalf("router calls = %d, want an oversized requestId to never route", router.count())
	}

	atLimit := testEvent(strings.Repeat("r", MaxRequestIDLength), "art_1", rendered.Revision, "refresh", "act_refresh", protocol.UIActionTargetAgentReply)
	if _, err := rt.HandleAction(ctx, testActor, atLimit); err != nil {
		t.Fatalf("HandleAction(requestId at the limit): %v", err)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want 1", router.count())
	}
}

func TestRenderRefusesAnEphemeralTTLAboveTheLimit(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, &fakeRouter{})
	ctx := context.Background()

	tooLong := testArtifact("art_eph_long", "sess_1", stackTree(textNode("badge", "Working")))
	tooLong.SurfaceKind = protocol.UISurfaceEphemeralSurface
	tooLong.TTLSeconds = int(MaxEphemeralTTL/time.Second) + 1
	if _, err := rt.Render(ctx, tooLong); !errors.Is(err, ErrTTLTooLong) {
		t.Fatalf("Render(ttl above the limit) error = %v, want ErrTTLTooLong", err)
	}

	atLimit := testArtifact("art_eph_ok", "sess_1", stackTree(textNode("badge", "Working")))
	atLimit.SurfaceKind = protocol.UISurfaceEphemeralSurface
	atLimit.TTLSeconds = int(MaxEphemeralTTL / time.Second)
	if _, err := rt.Render(ctx, atLimit); err != nil {
		t.Fatalf("Render(ttl at the limit): %v", err)
	}
}

func TestRenderCapsTheSessionArtifactCount(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, &fakeRouter{}, WithMaxSessionArtifacts(2))
	ctx := context.Background()

	render := func(id string) error {
		artifact := testArtifact(id, "sess_1", stackTree(textNode("badge", id)))
		_, err := rt.Render(ctx, artifact)
		return err
	}
	for _, id := range []string{"art_1", "art_2"} {
		if err := render(id); err != nil {
			t.Fatalf("Render(%s): %v", id, err)
		}
	}
	if err := render("art_3"); !errors.Is(err, ErrSessionArtifactLimit) {
		t.Fatalf("Render(third artifact) error = %v, want ErrSessionArtifactLimit", err)
	}
	// Replacing an artifact the session already holds is always allowed.
	if err := render("art_1"); err != nil {
		t.Fatalf("Render(replace art_1): %v", err)
	}
	// An ephemeral surface is bounded by its own cap and TTL instead.
	ephemeral := testArtifact("art_eph", "sess_1", stackTree(textNode("badge", "Working")))
	ephemeral.SurfaceKind = protocol.UISurfaceEphemeralSurface
	ephemeral.TTLSeconds = 30
	if _, err := rt.Render(ctx, ephemeral); err != nil {
		t.Fatalf("Render(ephemeral surface): %v", err)
	}
}
