package genui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func textPtr(s string) *string { return &s }

func TestRuntimeRenderCreatesAndBumpsRevision(t *testing.T) {
	t.Parallel()
	rt, clock, pub := testRuntime(t, nil)
	ctx := context.Background()
	tree := stackTree(textNode("badge", "first"), buttonNode("refresh", "Refresh", "act_refresh"))
	artifact := testArtifact("art_1", "sess_1", tree, replyAction("act_refresh", "Refresh"))

	created, err := rt.Render(ctx, artifact)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if created.Revision != 1 {
		t.Fatalf("created.Revision = %d, want 1", created.Revision)
	}
	if !created.CreatedAt.Equal(testEpoch) || !created.UpdatedAt.Equal(testEpoch) {
		t.Fatalf("created timestamps = %v / %v, want %v", created.CreatedAt, created.UpdatedAt, testEpoch)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactUpserted {
		t.Fatalf("events = %+v, want one genui.artifact.upserted", events)
	}
	upserted, ok := events[0].payload.(protocol.UIArtifact)
	if !ok {
		t.Fatalf("payload type = %T, want protocol.UIArtifact", events[0].payload)
	}
	if upserted.ID != "art_1" || upserted.Revision != 1 {
		t.Fatalf("upserted = %+v, want art_1 at revision 1", upserted)
	}

	clock.Advance(time.Minute)
	update := artifact
	update.Title = "Swarm summary, refreshed"
	update.Tree = stackTree(textNode("badge", "second"), buttonNode("refresh", "Refresh", "act_refresh"))
	second, err := rt.Render(ctx, update)
	if err != nil {
		t.Fatalf("Render update: %v", err)
	}
	if second.Revision != 2 {
		t.Fatalf("second.Revision = %d, want 2", second.Revision)
	}
	if !second.CreatedAt.Equal(testEpoch) || !second.UpdatedAt.Equal(testEpoch.Add(time.Minute)) {
		t.Fatalf("second timestamps = %v / %v, want creation preserved and update advanced", second.CreatedAt, second.UpdatedAt)
	}
	if second.Title != "Swarm summary, refreshed" {
		t.Fatalf("second.Title = %q", second.Title)
	}
	events = pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactUpserted {
		t.Fatalf("events = %+v, want one genui.artifact.upserted", events)
	}

	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snapshot.BootID != "boot-test" || snapshot.LastSeq != 2 {
		t.Fatalf("snapshot boot/seq = %q/%d, want boot-test/2", snapshot.BootID, snapshot.LastSeq)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].Revision != 2 {
		t.Fatalf("snapshot artifacts = %+v, want one artifact at revision 2", snapshot.Artifacts)
	}
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("snapshot.Validate: %v", err)
	}
}

func TestRuntimeRenderEnforcesActionBindings(t *testing.T) {
	t.Parallel()
	reply := replyAction("act_refresh", "Refresh")
	cases := []struct {
		name       string
		tree       protocol.DeclarativeUINode
		actions    []protocol.UIResolvedAction
		wantErr    error
		wantDetail string
	}{
		{
			name:    "button action is unbound",
			tree:    stackTree(buttonNode("refresh", "Refresh", "act_missing")),
			actions: []protocol.UIResolvedAction{reply},
			wantErr: ErrActionUnbound, wantDetail: "act_missing",
		},
		{
			name:    "form submit action is unbound",
			tree:    stackTree(formNode("form", "act_submit", "")),
			actions: []protocol.UIResolvedAction{reply},
			wantErr: ErrActionUnbound, wantDetail: "act_submit",
		},
		{
			name: "approval reject action is unbound",
			tree: stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
			actions: []protocol.UIResolvedAction{
				approveAction("act_approve"),
			},
			wantErr: ErrActionUnbound, wantDetail: "act_reject",
		},
		{
			name: "approval action targets the agent instead of the decision",
			tree: stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
			actions: []protocol.UIResolvedAction{
				replyAction("act_approve", "Approve"),
				approveAction("act_reject"),
			},
			wantErr: ErrActionTargetMismatch, wantDetail: "approval_decision",
		},
		{
			name: "approval reuses one action id for both decisions",
			tree: stackTree(approvalNode("approval", "apr_1", "pending", "act_decide", "act_decide")),
			actions: []protocol.UIResolvedAction{
				approveAction("act_decide"),
			},
			wantErr: ErrInvalidArtifact, wantDetail: "approve and reject",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, _, pub := testRuntime(t, nil)
			_, err := rt.Render(context.Background(), testArtifact("art_1", "sess_1", tc.tree, tc.actions...))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Render error = %v, want %v", err, tc.wantErr)
			}
			if want := tc.wantDetail; want != "" && !contains(err.Error(), want) {
				t.Fatalf("Render error = %v, want it to mention %q", err, want)
			}
			if len(pub.take()) != 0 {
				t.Fatal("a refused render published an event")
			}
			snapshot, snapErr := rt.Snapshot(context.Background(), "", "")
			if snapErr != nil {
				t.Fatalf("Snapshot: %v", snapErr)
			}
			if len(snapshot.Artifacts) != 0 {
				t.Fatalf("snapshot artifacts = %+v, want none after a refused render", snapshot.Artifacts)
			}
		})
	}
}

func TestRuntimeRenderAcceptsBoundApprovalActions(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil)
	tree := stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject"))
	actions := []protocol.UIResolvedAction{approveAction("act_approve"), approveAction("act_reject")}
	if _, err := rt.Render(context.Background(), testArtifact("art_1", "sess_1", tree, actions...)); err != nil {
		t.Fatalf("Render: %v", err)
	}
}

func TestRuntimeRenderRefusesForgedApprovalStatus(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil)
	ctx := context.Background()
	actions := []protocol.UIResolvedAction{approveAction("act_approve"), approveAction("act_reject")}

	forged := testArtifact("art_forged", "sess_1", stackTree(approvalNode("approval", "apr_1", "approved", "act_approve", "act_reject")), actions...)
	if _, err := rt.Render(ctx, forged); !errors.Is(err, ErrForgedApproval) {
		t.Fatalf("Render(forged approved) = %v, want ErrForgedApproval", err)
	}

	pending := testArtifact("art_1", "sess_1", stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")), actions...)
	if _, err := rt.Render(ctx, pending); err != nil {
		t.Fatalf("Render(pending): %v", err)
	}

	// Re-rendering the stored approval as rejected is a status change too.
	rejected := pending
	rejected.Tree = stackTree(approvalNode("approval", "apr_1", "rejected", "act_approve", "act_reject"))
	if _, err := rt.Render(ctx, rejected); !errors.Is(err, ErrForgedApproval) {
		t.Fatalf("Render(forged rejected) = %v, want ErrForgedApproval", err)
	}

	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != "art_1" || snapshot.Artifacts[0].Revision != 1 {
		t.Fatalf("snapshot = %+v, want only the pending artifact at revision 1", snapshot.Artifacts)
	}
}

// setApprovalStatusForTest rewrites the status prop of raw approval props.
func setApprovalStatusForTest(t *testing.T, props json.RawMessage, status string) json.RawMessage {
	t.Helper()
	var bag map[string]json.RawMessage
	if err := json.Unmarshal(props, &bag); err != nil {
		t.Fatalf("unmarshal approval props: %v", err)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	bag["status"] = encoded
	out, err := json.Marshal(bag)
	if err != nil {
		t.Fatalf("marshal approval props: %v", err)
	}
	return out
}

func TestRuntimeRenderRequiresTTLForEphemeralSurface(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil)
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "Working")))
	artifact.SurfaceKind = protocol.UISurfaceEphemeralSurface
	if _, err := rt.Render(context.Background(), artifact); !errors.Is(err, ErrTTLRequired) {
		t.Fatalf("Render(ephemeral without ttl) = %v, want ErrTTLRequired", err)
	}
	artifact.TTLSeconds = 30
	if _, err := rt.Render(context.Background(), artifact); err != nil {
		t.Fatalf("Render(ephemeral with ttl): %v", err)
	}
}

func TestRuntimePatchAppliesAgainstExactBaseRevision(t *testing.T) {
	t.Parallel()
	rt, clock, pub := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "first"), buttonNode("refresh", "Refresh", "act_refresh")), replyAction("act_refresh", "Refresh"))
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()
	clock.Advance(time.Minute)

	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("second")},
	}}
	patched, err := rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", SessionID: "sess_1", BaseRevision: 1, Patch: patch})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if patched.Revision != 2 || patched.Tree.Children[0].Text != "second" {
		t.Fatalf("patched = rev %d text %q, want rev 2 with updated text", patched.Revision, patched.Tree.Children[0].Text)
	}
	if !patched.UpdatedAt.Equal(testEpoch.Add(time.Minute)) {
		t.Fatalf("patched.UpdatedAt = %v", patched.UpdatedAt)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactPatched {
		t.Fatalf("events = %+v, want one genui.artifact.patched", events)
	}
	payload, ok := events[0].payload.(protocol.UIArtifactPatched)
	if !ok {
		t.Fatalf("payload type = %T", events[0].payload)
	}
	if payload.ArtifactID != "art_1" || payload.BaseRevision != 1 || payload.Revision != 2 || payload.Patch.Len() != 1 {
		t.Fatalf("payload = %+v", payload)
	}
	if err := payload.Validate(); err != nil {
		t.Fatalf("payload.Validate: %v", err)
	}

	// Replaying the same base revision must fail without touching the tree.
	_, err = rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", BaseRevision: 1, Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("stale")},
	}}})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("Patch(stale base) = %v, want ErrRevisionConflict", err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("a refused patch published an event")
	}
	stored, ok, err := rt.Artifact(ctx, "art_1")
	if err != nil || !ok {
		t.Fatalf("Artifact = ok %v err %v", ok, err)
	}
	if stored.Revision != 2 || stored.Tree.Children[0].Text != "second" {
		t.Fatalf("stored = rev %d text %q, want the failed patch to change nothing", stored.Revision, stored.Tree.Children[0].Text)
	}
}

func TestRuntimePatchIsAtomicOnInvalidResult(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "first")), replyAction("act_refresh", "Refresh"))
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()

	// An insert that exposes an unbound action id must be refused whole.
	unbound := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("second")},
		{Op: protocol.UIPatchOpInsert, ParentID: "root", Node: &protocol.DeclarativeUINode{ID: "extra", Type: protocol.UINodeButton, Text: "Go", ActionID: "act_missing"}},
	}}
	if _, err := rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", BaseRevision: 1, Patch: unbound}); !errors.Is(err, ErrActionUnbound) {
		t.Fatalf("Patch(unbound action) = %v, want ErrActionUnbound", err)
	}
	// An operation against a missing node is refused whole as well.
	missing := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("second")},
		{Op: protocol.UIPatchOpSetText, NodeID: "ghost", Text: textPtr("boo")},
	}}
	if _, err := rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", BaseRevision: 1, Patch: missing}); !errors.Is(err, ErrInvalidPatch) {
		t.Fatalf("Patch(missing node) = %v, want ErrInvalidPatch", err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("a refused patch published an event")
	}
	stored, ok, err := rt.Artifact(ctx, "art_1")
	if err != nil || !ok {
		t.Fatalf("Artifact = ok %v err %v", ok, err)
	}
	if stored.Revision != 1 || stored.Tree.Children[0].Text != "first" || len(stored.Tree.Children) != 1 {
		t.Fatalf("stored = %+v, want the artifact unchanged by failed patches", stored)
	}
}

func TestRuntimePatchRefusesForgedApprovalStatus(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil)
	ctx := context.Background()
	actions := []protocol.UIResolvedAction{approveAction("act_approve"), approveAction("act_reject")}
	artifact := testArtifact("art_1", "sess_1", stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")), actions...)
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()
	props := setApprovalStatusForTest(t, artifact.Tree.Children[0].Props, "approved")
	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpSetProps, NodeID: "approval", Props: props},
	}}
	if _, err := rt.Patch(ctx, PatchRequest{ArtifactID: "art_1", BaseRevision: 1, Patch: patch}); !errors.Is(err, ErrForgedApproval) {
		t.Fatalf("Patch(forged approval) = %v, want ErrForgedApproval", err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("a refused patch published an event")
	}
	stored, _, _ := rt.Artifact(ctx, "art_1")
	propsNow, err := decodeApprovalProps(&stored.Tree.Children[0])
	if err != nil {
		t.Fatalf("decodeApprovalProps: %v", err)
	}
	if propsNow.Status != protocol.ApprovalStatusPending || stored.Revision != 1 {
		t.Fatalf("stored status = %q rev %d, want pending at rev 1", propsNow.Status, stored.Revision)
	}
}

func TestRuntimeCloseRetiresArtifactOnce(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "hi")))
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()
	closed, err := rt.Close(ctx, CloseRequest{ArtifactID: "art_1", SessionID: "sess_1", Reason: "user_dismissed"})
	if err != nil || !closed {
		t.Fatalf("Close = %v, %v, want true, nil", closed, err)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactClosed {
		t.Fatalf("events = %+v, want one genui.artifact.closed", events)
	}
	payload, ok := events[0].payload.(protocol.UIArtifactClosed)
	if !ok || payload.ArtifactID != "art_1" || payload.SessionID != "sess_1" || payload.Reason != "user_dismissed" {
		t.Fatalf("payload = %+v", events[0].payload)
	}
	closed, err = rt.Close(ctx, CloseRequest{ArtifactID: "art_1", SessionID: "sess_1"})
	if err != nil || closed {
		t.Fatalf("second Close = %v, %v, want false, nil", closed, err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("closing an absent artifact published an event")
	}
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 0 {
		t.Fatalf("snapshot artifacts = %+v, want none", snapshot.Artifacts)
	}
	// A different session may not close an artifact it does not own.
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render again: %v", err)
	}
	pub.take()
	if _, err := rt.Close(ctx, CloseRequest{ArtifactID: "art_1", SessionID: "sess_other"}); !errors.Is(err, ErrSessionMismatch) {
		t.Fatalf("Close(other session) = %v, want ErrSessionMismatch", err)
	}
}

func TestRuntimeSnapshotFiltersByProjectAndSession(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil)
	ctx := context.Background()
	first := testArtifact("art_a", "sess_1", stackTree(textNode("badge", "one")))
	if _, err := rt.Render(ctx, first); err != nil {
		t.Fatalf("Render first: %v", err)
	}
	second := testArtifact("art_b", "sess_2", stackTree(textNode("badge", "two")))
	second.ProjectID = "prj_1"
	if _, err := rt.Render(ctx, second); err != nil {
		t.Fatalf("Render second: %v", err)
	}
	third := testArtifact("art_c", "sess_3", stackTree(textNode("badge", "three")))
	third.ProjectID = "prj_2"
	if _, err := rt.Render(ctx, third); err != nil {
		t.Fatalf("Render third: %v", err)
	}

	snapshot, err := rt.Snapshot(ctx, "prj_1", "sess_2")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != "art_b" {
		t.Fatalf("snapshot = %+v, want only art_b", snapshot.Artifacts)
	}
	snapshot, err = rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot all: %v", err)
	}
	if len(snapshot.Artifacts) != 3 {
		t.Fatalf("snapshot all = %d artifacts, want 3", len(snapshot.Artifacts))
	}
	if snapshot.Artifacts[0].SessionID > snapshot.Artifacts[1].SessionID || snapshot.Artifacts[1].SessionID > snapshot.Artifacts[2].SessionID {
		t.Fatalf("snapshot is not sorted by session: %+v", snapshot.Artifacts)
	}
	snapshot, err = rt.Snapshot(ctx, "prj_2", "")
	if err != nil {
		t.Fatalf("Snapshot prj_2: %v", err)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != "art_c" {
		t.Fatalf("snapshot prj_2 = %+v, want only art_c", snapshot.Artifacts)
	}
}

func TestRuntimeEphemeralSurfaceExpiresWithTTL(t *testing.T) {
	t.Parallel()
	rt, clock, pub := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_eph", "sess_1", stackTree(textNode("badge", "Working")))
	artifact.SurfaceKind = protocol.UISurfaceEphemeralSurface
	artifact.TTLSeconds = 30
	if _, err := rt.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	pub.take()

	clock.Advance(29 * time.Second)
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 1 {
		t.Fatalf("at t+29s snapshot = %+v, want the surface alive", snapshot.Artifacts)
	}

	clock.Advance(2 * time.Second)
	snapshot, err = rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot after ttl: %v", err)
	}
	if len(snapshot.Artifacts) != 0 {
		t.Fatalf("after ttl snapshot = %+v, want the surface expired", snapshot.Artifacts)
	}
	events := pub.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactClosed {
		t.Fatalf("events = %+v, want one genui.artifact.closed", events)
	}
	payload, ok := events[0].payload.(protocol.UIArtifactClosed)
	if !ok || payload.ArtifactID != "art_eph" || payload.Reason != "expired" {
		t.Fatalf("closed payload = %+v, want art_eph expired", events[0].payload)
	}
	// A second sweep does not publish the close twice.
	if _, err := rt.Snapshot(ctx, "", ""); err != nil {
		t.Fatalf("Snapshot again: %v", err)
	}
	if len(pub.take()) != 0 {
		t.Fatal("the expired surface was closed twice")
	}
}

func TestRuntimeEphemeralLRUEvictsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil, WithMaxEphemeralSurfaces(2))
	ctx := context.Background()
	renderEphemeral := func(id string) {
		t.Helper()
		artifact := testArtifact(id, "sess_1", stackTree(textNode("badge", id)))
		artifact.SurfaceKind = protocol.UISurfaceEphemeralSurface
		artifact.TTLSeconds = 600
		if _, err := rt.Render(ctx, artifact); err != nil {
			t.Fatalf("Render(%s): %v", id, err)
		}
	}
	renderEphemeral("art_a")
	renderEphemeral("art_b")
	// Touching art_a makes art_b the least recently used surface even though
	// the fake clock never advanced between the three operations.
	renderEphemeral("art_a")
	pub.take()
	renderEphemeral("art_c")

	events := pub.take()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want one upsert and one close", events)
	}
	if events[0].kind != protocol.GenUIEventArtifactUpserted {
		t.Fatalf("events[0] = %v, want the upsert first", events[0].kind)
	}
	if events[1].kind != protocol.GenUIEventArtifactClosed {
		t.Fatalf("events[1] = %v, want the eviction close", events[1].kind)
	}
	payload, ok := events[1].payload.(protocol.UIArtifactClosed)
	if !ok || payload.ArtifactID != "art_b" || payload.Reason != "evicted" || payload.SessionID != "sess_1" {
		t.Fatalf("evicted payload = %+v, want art_b evicted", events[1].payload)
	}
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 2 {
		t.Fatalf("snapshot = %+v, want art_a and art_c", snapshot.Artifacts)
	}
	ids := map[string]bool{}
	for _, artifact := range snapshot.Artifacts {
		ids[artifact.ID] = true
	}
	if !ids["art_a"] || !ids["art_c"] || ids["art_b"] {
		t.Fatalf("snapshot ids = %v, want art_a and art_c only", ids)
	}
}

func TestRuntimeEphemeralCapIgnoresOtherSurfaces(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil, WithMaxEphemeralSurfaces(1))
	ctx := context.Background()
	for _, id := range []string{"art_inline_1", "art_inline_2"} {
		if _, err := rt.Render(ctx, testArtifact(id, "sess_1", stackTree(textNode("badge", id)))); err != nil {
			t.Fatalf("Render(%s): %v", id, err)
		}
	}
	for _, id := range []string{"art_eph_1", "art_eph_2"} {
		artifact := testArtifact(id, "sess_1", stackTree(textNode("badge", id)))
		artifact.SurfaceKind = protocol.UISurfaceEphemeralSurface
		artifact.TTLSeconds = 600
		if _, err := rt.Render(ctx, artifact); err != nil {
			t.Fatalf("Render(%s): %v", id, err)
		}
	}
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 3 {
		t.Fatalf("snapshot = %d artifacts, want both inline artifacts and one ephemeral", len(snapshot.Artifacts))
	}
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID == "art_eph_1" {
			t.Fatalf("art_eph_1 should have been evicted: %+v", snapshot.Artifacts)
		}
	}
}

func TestRuntimePublisherErrorIsReturnedAfterTheStateChange(t *testing.T) {
	t.Parallel()
	rt, _, pub := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "hi")))
	pub.err = errors.New("event stream is down")
	rendered, err := rt.Render(ctx, artifact)
	if err == nil {
		t.Fatal("Render with a failing publisher returned nil error")
	}
	if !contains(err.Error(), "event stream is down") {
		t.Fatalf("Render error = %v, want the publisher failure", err)
	}
	if rendered.Revision != 1 {
		t.Fatalf("rendered revision = %d, want the committed state to be returned", rendered.Revision)
	}
	pub.err = nil
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 1 {
		t.Fatalf("snapshot = %+v, want the committed artifact", snapshot.Artifacts)
	}
}

func TestRuntimePublishSequenceCountsEveryEvent(t *testing.T) {
	t.Parallel()
	rt, _, _ := testRuntime(t, nil)
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_1", stackTree(textNode("badge", "hi")))
	for i := 0; i < 3; i++ {
		if _, err := rt.Render(ctx, artifact); err != nil {
			t.Fatalf("Render %d: %v", i, err)
		}
	}
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snapshot.LastSeq != 3 {
		t.Fatalf("LastSeq = %d, want 3", snapshot.LastSeq)
	}
}

// contains reports whether haystack carries needle.
func contains(haystack, needle string) bool { return strings.Contains(haystack, needle) }
