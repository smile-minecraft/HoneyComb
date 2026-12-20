package genui

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testEpoch is the fixed instant every test starts its fake clock at.
var testEpoch = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// fakeClock is a deterministic clock for TTL and timestamp assertions.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: testEpoch}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// recordedEvent is one event the runtime published.
type recordedEvent struct {
	kind    protocol.GenUIEventType
	payload any
}

// recordingPublisher captures every event in order.
type recordingPublisher struct {
	mu     sync.Mutex
	events []recordedEvent
	err    error
}

func (p *recordingPublisher) Publish(_ context.Context, kind protocol.GenUIEventType, payload any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.events = append(p.events, recordedEvent{kind: kind, payload: payload})
	return nil
}

func (p *recordingPublisher) take() []recordedEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := append([]recordedEvent(nil), p.events...)
	p.events = nil
	return out
}

func (p *recordingPublisher) kinds() []protocol.GenUIEventType {
	p.mu.Lock()
	defer p.mu.Unlock()
	kinds := make([]protocol.GenUIEventType, 0, len(p.events))
	for _, event := range p.events {
		kinds = append(kinds, event.kind)
	}
	return kinds
}

// routeCall is one action handed to the fake router.
type routeCall struct {
	event    protocol.UIActionEvent
	artifact protocol.UIArtifact
}

// fakeRouter records every routed action and answers with a canned ack.
type fakeRouter struct {
	mu    sync.Mutex
	calls []routeCall
	ack   protocol.UIActionAck
	err   error
}

// nextAck is the ack a fakeRouter answers when nothing was configured.
func deliveredAck() protocol.UIActionAck {
	return protocol.UIActionAck{Status: protocol.UIActionAckDelivered}
}

func (r *fakeRouter) RouteAction(_ context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, routeCall{event: event, artifact: artifact})
	if r.err != nil {
		return protocol.UIActionAck{Status: protocol.UIActionAckError, Message: r.err.Error()}, r.err
	}
	ack := r.ack
	if ack.Status == "" {
		ack = deliveredAck()
	}
	return ack, nil
}

func (r *fakeRouter) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *fakeRouter) last(t *testing.T) routeCall {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		t.Fatal("the action router was not called")
	}
	return r.calls[len(r.calls)-1]
}

// testRuntime builds a Runtime over a fresh MemoryStore with a fake clock, a
// recording publisher and the given router (which may be nil).
func testRuntime(t *testing.T, router ActionRouter, opts ...Option) (*Runtime, *fakeClock, *recordingPublisher) {
	t.Helper()
	clock := newFakeClock()
	pub := &recordingPublisher{}
	base := []Option{WithClock(clock.Now), WithPublisher(pub), WithBootID("boot-test")}
	if router != nil {
		base = append(base, WithActionRouter(router))
	}
	rt, err := NewRuntime(NewMemoryStore(), append(base, opts...)...)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt, clock, pub
}

// stackTree builds a root stack node with the given children.
func stackTree(children ...protocol.DeclarativeUINode) protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID:       "root",
		Type:     protocol.UINodeStack,
		Props:    json.RawMessage(`{"gap":8}`),
		Children: children,
	}
}

// textNode builds a badge node, the simplest text-carrying node.
func textNode(id, text string) protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{ID: id, Type: protocol.UINodeBadge, Text: text}
}

// buttonNode builds a button bound to an action id.
func buttonNode(id, text, actionID string) protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{ID: id, Type: protocol.UINodeButton, Text: text, ActionID: actionID}
}

// formNode builds a form node bound to an action id with optional props.
func formNode(id, actionID string, props string) protocol.DeclarativeUINode {
	node := protocol.DeclarativeUINode{ID: id, Type: protocol.UINodeForm, ActionID: actionID}
	if props != "" {
		node.Props = json.RawMessage(props)
	}
	return node
}

// approvalNode builds a pending approval node with its two decision actions.
func approvalNode(id, approvalID, status, approveAction, rejectAction string) protocol.DeclarativeUINode {
	props := protocol.ApprovalProps{
		ApprovalID:      approvalID,
		Title:           "Merge pull request 59",
		Risk:            protocol.ApprovalRiskHigh,
		Status:          protocol.ApprovalStatus(status),
		Summary:         "Touches the plugin host",
		ApproveActionID: approveAction,
		RejectActionID:  rejectAction,
	}
	raw, err := json.Marshal(props)
	if err != nil {
		panic(fmt.Sprintf("approvalNode: %v", err))
	}
	return protocol.DeclarativeUINode{ID: id, Type: protocol.UINodeApproval, Props: raw}
}

// testArtifact builds a valid inline artifact fixture. Revision and
// timestamps are left to the Runtime.
func testArtifact(id, sessionID string, tree protocol.DeclarativeUINode, actions ...protocol.UIResolvedAction) protocol.UIArtifact {
	return protocol.UIArtifact{
		ID:              id,
		SurfaceKind:     protocol.UISurfaceInline,
		ProjectID:       "prj_1",
		SessionID:       sessionID,
		WorkID:          "work_1",
		OwnerActor:      "honeycombd",
		OwnerTier:       protocol.TierLead,
		Title:           "Swarm summary",
		Tree:            tree,
		ResolvedActions: actions,
	}
}

// replyAction is a resolved action that replies to the agent.
func replyAction(id, label string) protocol.UIResolvedAction {
	return protocol.UIResolvedAction{ActionID: id, Target: protocol.UIActionTargetAgentReply, Label: label}
}

// navigateAction is a resolved action that only navigates the client.
func navigateAction(id, label string) protocol.UIResolvedAction {
	return protocol.UIResolvedAction{ActionID: id, Target: protocol.UIActionTargetUINavigate, Label: label}
}

// approveAction is a resolved action that answers an approval decision.
func approveAction(id string) protocol.UIResolvedAction {
	return protocol.UIResolvedAction{ActionID: id, Target: protocol.UIActionTargetApprovalDecision, RequiresConfirmation: true}
}

// testActor is the identity the trusted transport layer hands to HandleAction
// in these tests. spoofedActor is what the event itself claims, so every action
// test also pins that the trusted actor overwrites the client claim.
const (
	testActor    = "human:alice"
	spoofedActor = "spoofed-client"
)

// recordingStore wraps a MemoryStore and keeps every saved record so a test can
// inspect what is on disk at the moment the ActionRouter runs. failSave lets a
// test make the next save fail, which is how a crash between delivery and the
// final save is simulated.
type recordingStore struct {
	inner    *MemoryStore
	mu       sync.Mutex
	saved    []SessionRecord
	failSave func(SessionRecord) error
}

func newRecordingStore() *recordingStore {
	return &recordingStore{inner: NewMemoryStore()}
}

func (s *recordingStore) ListSessions(ctx context.Context) ([]string, error) {
	return s.inner.ListSessions(ctx)
}

func (s *recordingStore) LoadSession(ctx context.Context, sessionID string) (SessionRecord, error) {
	return s.inner.LoadSession(ctx, sessionID)
}

func (s *recordingStore) LoadArtifactIndex(ctx context.Context) (ArtifactIndex, error) {
	return s.inner.LoadArtifactIndex(ctx)
}

func (s *recordingStore) SaveArtifactIndex(ctx context.Context, index ArtifactIndex) error {
	return s.inner.SaveArtifactIndex(ctx, index)
}

func (s *recordingStore) SaveSession(ctx context.Context, record SessionRecord) error {
	s.mu.Lock()
	hook := s.failSave
	s.mu.Unlock()
	if hook != nil {
		if err := hook(record); err != nil {
			return err
		}
	}
	if err := s.inner.SaveSession(ctx, record); err != nil {
		return err
	}
	s.mu.Lock()
	s.saved = append(s.saved, cloneSessionRecord(record))
	s.mu.Unlock()
	return nil
}

// setFailSave installs (or clears) the save hook.
func (s *recordingStore) setFailSave(fn func(SessionRecord) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failSave = fn
}

// lastSaved returns the newest saved record.
func (s *recordingStore) lastSaved(t *testing.T) SessionRecord {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saved) == 0 {
		t.Fatal("no session record was saved")
	}
	return s.saved[len(s.saved)-1]
}

// savedProcessed returns the persisted idempotency record of one requestId.
func (s *recordingStore) savedProcessed(t *testing.T, requestID string) (ProcessedRequest, bool) {
	t.Helper()
	record := s.lastSaved(t)
	for _, proc := range record.Processed {
		if proc.RequestID == requestID {
			return proc, true
		}
	}
	return ProcessedRequest{}, false
}

// inspectingRouter answers through a callback, so a test can inspect the stored
// session while the action is in flight.
type inspectingRouter struct {
	mu      sync.Mutex
	calls   int
	ack     protocol.UIActionAck
	onRoute func(event protocol.UIActionEvent, artifact protocol.UIArtifact)
}

func (r *inspectingRouter) RouteAction(_ context.Context, event protocol.UIActionEvent, artifact protocol.UIArtifact) (protocol.UIActionAck, error) {
	r.mu.Lock()
	r.calls++
	cb := r.onRoute
	r.mu.Unlock()
	if cb != nil {
		cb(event, artifact)
	}
	ack := r.ack
	if ack.Status == "" {
		ack = deliveredAck()
	}
	return ack, nil
}

func (r *inspectingRouter) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// testEvent builds a UIActionEvent stamped with the fake clock epoch.
func testEvent(requestID, artifactID string, version int, nodeID, actionID string, target protocol.UIActionTarget) protocol.UIActionEvent {
	return protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      artifactID,
		ArtifactVersion: version,
		NodeID:          nodeID,
		ActionID:        actionID,
		Target:          target,
		Actor:           spoofedActor,
		Timestamp:       testEpoch,
	}
}
