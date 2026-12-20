package genui

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestStartupRepairFilesSessionArtifactsMissingFromTheIndex simulates the crash
// window where the session document reached the store but the ownership index
// did not. The runtime must file the artifact back under the session that holds
// it, so the id is reachable and no other session can render the same id and
// create a second owner.
func TestStartupRepairFilesSessionArtifactsMissingFromTheIndex(t *testing.T) {
	t.Parallel()
	store := newCountingStore()
	ctx := context.Background()

	orphan := persistedArtifact("art_orphan", "sess_a")
	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_a",
		Artifacts: []ArtifactRecord{{Artifact: orphan}},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if index, err := store.LoadArtifactIndex(ctx); err != nil || len(index.Owners) != 0 {
		t.Fatalf("fixture index = %+v, %v, want no owner at all", index, err)
	}

	clock := newFakeClock()
	rt, err := NewRuntime(store, WithClock(clock.Now), WithBootID("boot-repair"))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	// The repair read the session document exactly once, at startup.
	store.resetLoads()

	index, err := store.LoadArtifactIndex(ctx)
	if err != nil {
		t.Fatalf("LoadArtifactIndex: %v", err)
	}
	if owner := index.Owners["art_orphan"]; owner != "sess_a" {
		t.Fatalf("index owners = %v, want art_orphan filed under sess_a", index.Owners)
	}

	stored, found, err := rt.Artifact(ctx, "art_orphan")
	if err != nil {
		t.Fatalf("Artifact(art_orphan): %v", err)
	}
	if !found || stored.SessionID != "sess_a" {
		t.Fatalf("Artifact(art_orphan) = %+v, %v, want the artifact of sess_a", stored, found)
	}
	if loads := store.loads(); len(loads) != 1 || loads["sess_a"] != 1 {
		t.Fatalf("a lookup after the startup repair opened %v, want only sess_a once", loads)
	}

	// The recovered owner is enforced: another session cannot take the id over.
	if _, err := rt.Render(ctx, testArtifact("art_orphan", "sess_b", stackTree(textNode("badge", "hijack")))); !errors.Is(err, ErrArtifactConflict) {
		t.Fatalf("Render of the recovered id in another session = %v, want ErrArtifactConflict", err)
	}
}

// TestSessionLoadSkipsAnArtifactTheIndexFilesUnderAnotherSession simulates a
// document that still carries a stale copy of another session's artifact. The
// load skips that artifact and records the conflict instead of failing the
// session, so Snapshot and the session's own artifacts keep working.
func TestSessionLoadSkipsAnArtifactTheIndexFilesUnderAnotherSession(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	ctx := context.Background()

	staleCopy := persistedArtifact("art_shared", "sess_a")
	ownArtifact := persistedArtifact("art_own", "sess_a")
	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_a",
		Artifacts: []ArtifactRecord{{Artifact: staleCopy}, {Artifact: ownArtifact}},
	}); err != nil {
		t.Fatalf("SaveSession(sess_a): %v", err)
	}
	ownerCopy := persistedArtifact("art_shared", "sess_b")
	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_b",
		Artifacts: []ArtifactRecord{{Artifact: ownerCopy}},
	}); err != nil {
		t.Fatalf("SaveSession(sess_b): %v", err)
	}
	if err := store.SaveArtifactIndex(ctx, ArtifactIndex{
		Owners: map[string]string{"art_shared": "sess_b"},
	}); err != nil {
		t.Fatalf("SaveArtifactIndex: %v", err)
	}

	rt, err := NewRuntime(store, WithClock(newFakeClock().Now), WithBootID("boot-conflict"))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	snapshot, err := rt.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot over a conflicting store: %v", err)
	}
	got := make(map[string]string, len(snapshot.Artifacts))
	for _, artifact := range snapshot.Artifacts {
		got[artifact.ID] = artifact.SessionID
	}
	want := map[string]string{"art_own": "sess_a", "art_shared": "sess_b"}
	if len(got) != len(want) {
		t.Fatalf("snapshot artifacts = %v, want %v", got, want)
	}
	for id, sessionID := range want {
		if got[id] != sessionID {
			t.Fatalf("snapshot owner of %s = %q, want %q (all: %v)", id, got[id], sessionID, got)
		}
	}

	conflicts := rt.IndexConflicts()
	if len(conflicts) != 1 {
		t.Fatalf("recorded conflicts = %+v, want the one skipped artifact", conflicts)
	}
	if conflicts[0].ArtifactID != "art_shared" || conflicts[0].SessionID != "sess_a" || conflicts[0].Owner != "sess_b" {
		t.Fatalf("recorded conflict = %+v, want art_shared of sess_a owned by sess_b", conflicts[0])
	}
}

// TestSingleUseFormDecisionSurvivesARerenderWithoutTheForm pins that a decided
// single-use form stays decided while the tree temporarily stops carrying it:
// re-rendering the same form identity, even after a render without it, answers
// a resend under a new requestId with already_resolved and routes nothing.
func TestSingleUseFormDecisionSurvivesARerenderWithoutTheForm(t *testing.T) {
	t.Parallel()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	rt, _, _ := testRuntime(t, router)
	ctx := context.Background()

	withForm := func() protocol.UIArtifact {
		return testArtifact("art_form", "sess_1",
			stackTree(formNode("form", "act_submit", `{"singleUse":true,"formId":"intake-1"}`)),
			replyAction("act_submit", "Submit"))
	}
	rendered, err := rt.Render(ctx, withForm())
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

	// The agent re-renders the artifact without the form, then brings the same
	// form identity back.
	withoutForm, err := rt.Render(ctx, testArtifact("art_form", "sess_1", stackTree(textNode("badge", "thanks"))))
	if err != nil {
		t.Fatalf("Render(without the form): %v", err)
	}
	back, err := rt.Render(ctx, withForm())
	if err != nil {
		t.Fatalf("Render(the form again): %v", err)
	}
	if back.Revision <= withoutForm.Revision {
		t.Fatalf("revision after the re-render = %d, want it above %d", back.Revision, withoutForm.Revision)
	}

	resend := submit("req_2", back.Revision)
	if resend.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("resend of the old formId ack = %+v, want already_resolved", resend)
	}
	if router.count() != 1 {
		t.Fatalf("router calls = %d, want the submitted form to route once", router.count())
	}
}

// TestResolvedFormKeysStayBounded pins that the remembered single-use form
// decisions are bounded and that the oldest decision is the one dropped: the
// set no longer shrinks with the tree, so it must not grow without limit.
func TestResolvedFormKeysStayBounded(t *testing.T) {
	t.Parallel()
	keys := make(map[string]bool)
	var order []string
	for i := 0; i < MaxResolvedFormKeys+3; i++ {
		key := fmt.Sprintf("form\x00intake-%d", i)
		keys[key] = true
		order = append(order, key)
	}
	trimmed, trimmedOrder := trimResolvedFormKeys(keys, order)
	if len(trimmed) != MaxResolvedFormKeys || len(trimmedOrder) != MaxResolvedFormKeys {
		t.Fatalf("trimmed set = %d keys / %d ordered, want %d", len(trimmed), len(trimmedOrder), MaxResolvedFormKeys)
	}
	oldest := fmt.Sprintf("form\x00intake-%d", 0)
	if trimmed[oldest] {
		t.Fatalf("the oldest decided form key %q survived the bound", oldest)
	}
	newest := fmt.Sprintf("form\x00intake-%d", MaxResolvedFormKeys+2)
	if !trimmed[newest] {
		t.Fatalf("the newest decided form key %q was dropped", newest)
	}

	// Carrying the decisions over to a new version keeps every one of them.
	inherited, inheritedOrder := inheritResolved(trimmed, trimmedOrder)
	if len(inherited) != MaxResolvedFormKeys || len(inheritedOrder) != MaxResolvedFormKeys {
		t.Fatalf("inherited set = %d keys / %d ordered, want %d", len(inherited), len(inheritedOrder), MaxResolvedFormKeys)
	}
	if !inherited[newest] {
		t.Fatalf("the inherited set lost the decided key %q", newest)
	}
}

// TestQuarantinedConflictSurvivesTheNextSessionSave pins that a record skipped
// as an ownership conflict is not deleted when the session is saved again: it
// may be the only copy left if the index owner lost its own.
func TestQuarantinedConflictSurvivesTheNextSessionSave(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	ctx := context.Background()

	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_a",
		Artifacts: []ArtifactRecord{{Artifact: persistedArtifact("art_shared", "sess_a")}},
	}); err != nil {
		t.Fatalf("SaveSession(sess_a): %v", err)
	}
	if err := store.SaveArtifactIndex(ctx, ArtifactIndex{
		Owners: map[string]string{"art_shared": "sess_b"},
	}); err != nil {
		t.Fatalf("SaveArtifactIndex: %v", err)
	}

	rt, err := NewRuntime(store, WithClock(newFakeClock().Now), WithBootID("boot-quarantine"))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	// Rendering another artifact loads sess_a, skips the conflict and saves.
	if _, err := rt.Render(ctx, testArtifact("art_new", "sess_a", stackTree(textNode("badge", "new")))); err != nil {
		t.Fatalf("Render(art_new): %v", err)
	}
	if len(rt.IndexConflicts()) != 1 {
		t.Fatalf("recorded conflicts = %+v, want the skipped art_shared", rt.IndexConflicts())
	}
	record, err := store.LoadSession(ctx, "sess_a")
	if err != nil {
		t.Fatalf("LoadSession(sess_a): %v", err)
	}
	ids := map[string]bool{}
	for _, rec := range record.Artifacts {
		ids[rec.Artifact.ID] = true
	}
	if !ids["art_shared"] || !ids["art_new"] {
		t.Fatalf("sess_a document after save holds %v, want art_shared kept beside art_new", ids)
	}
}

// TestStartupRepairIgnoresARecordNamingAnotherSession pins that the repair
// applies the same rule as the session load: a stray copy in sess_a's document
// that names sess_z must not be filed under sess_a, or both sessions would skip
// it and sess_z's own artifact would become unreachable.
func TestStartupRepairIgnoresARecordNamingAnotherSession(t *testing.T) {
	t.Parallel()
	store := newRecordingStore()
	ctx := context.Background()

	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_a",
		Artifacts: []ArtifactRecord{{Artifact: persistedArtifact("art_x", "sess_z")}},
	}); err != nil {
		t.Fatalf("SaveSession(sess_a): %v", err)
	}
	if err := store.SaveSession(ctx, SessionRecord{
		SessionID: "sess_z",
		Artifacts: []ArtifactRecord{{Artifact: persistedArtifact("art_x", "sess_z")}},
	}); err != nil {
		t.Fatalf("SaveSession(sess_z): %v", err)
	}

	rt, err := NewRuntime(store, WithClock(newFakeClock().Now), WithBootID("boot-stray"))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	index, err := store.LoadArtifactIndex(ctx)
	if err != nil {
		t.Fatalf("LoadArtifactIndex: %v", err)
	}
	if owner := index.Owners["art_x"]; owner != "sess_z" {
		t.Fatalf("index owner of art_x = %q, want sess_z (sess_a sorts first but its copy names sess_z)", owner)
	}
	stored, found, err := rt.Artifact(ctx, "art_x")
	if err != nil || !found || stored.SessionID != "sess_z" {
		t.Fatalf("Artifact(art_x) = %+v, %v, %v, want sess_z's artifact", stored, found, err)
	}
}
