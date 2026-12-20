package genui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const storeTestSession = "sess_store_1"

// persistedArtifact builds an artifact that already carries a revision and
// timestamps, so it passes Validate without a Runtime.
func persistedArtifact(id, sessionID string) protocol.UIArtifact {
	artifact := testArtifact(id, sessionID, stackTree(textNode("badge", "stored"), buttonNode("refresh", "Refresh", "act_refresh")),
		replyAction("act_refresh", "Refresh"))
	artifact.Revision = 1
	artifact.CreatedAt = testEpoch
	artifact.UpdatedAt = testEpoch
	return artifact
}

func storedArtifactRecord(t *testing.T, artifact protocol.UIArtifact) ArtifactRecord {
	t.Helper()
	if err := artifact.Validate(); err != nil {
		t.Fatalf("fixture artifact is invalid: %v", err)
	}
	expires := testEpoch.Add(time.Hour)
	return ArtifactRecord{
		Artifact:        artifact,
		ExpiresAt:       &expires,
		UseSeq:          7,
		ResolvedNodeIDs: []string{"refresh"},
	}
}

func TestFileStoreRoundTripsAndReopens(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	record := SessionRecord{
		SessionID: storeTestSession,
		Artifacts: []ArtifactRecord{storedArtifactRecord(t, persistedArtifact("art_1", storeTestSession))},
		Processed: []ProcessedRequest{{
			RequestID: "req_1",
			Ack:       protocol.UIActionAck{RequestID: "req_1", Status: protocol.UIActionAckDelivered},
		}},
	}
	if err := store.SaveSession(context.Background(), record); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("store directory holds %d entries, want one document per session", len(entries))
	}
	if strings.Contains(entries[0].Name(), "sess_store_1") || strings.Contains(entries[0].Name(), "/") {
		t.Fatalf("session file name %q leaks the raw session id", entries[0].Name())
	}

	// Reopen the store as a restarted daemon would.
	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(reopen): %v", err)
	}
	ids, err := reopened.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if !reflect.DeepEqual(ids, []string{storeTestSession}) {
		t.Fatalf("ListSessions = %v, want [%s]", ids, storeTestSession)
	}
	loaded, err := reopened.LoadSession(context.Background(), storeTestSession)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.Version != recordVersion || loaded.SessionID != storeTestSession {
		t.Fatalf("loaded header = %d/%q", loaded.Version, loaded.SessionID)
	}
	if len(loaded.Artifacts) != 1 || loaded.Artifacts[0].Artifact.ID != "art_1" {
		t.Fatalf("loaded artifacts = %+v", loaded.Artifacts)
	}
	got := loaded.Artifacts[0]
	want := record.Artifacts[0]
	if !reflect.DeepEqual(got.Artifact, want.Artifact) {
		t.Fatalf("artifact round trip mismatch: got %+v, want %+v", got.Artifact, want.Artifact)
	}
	if got.UseSeq != want.UseSeq || len(got.ResolvedNodeIDs) != 1 || got.ResolvedNodeIDs[0] != "refresh" {
		t.Fatalf("artifact bookkeeping = useSeq %d resolved %v", got.UseSeq, got.ResolvedNodeIDs)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(*want.ExpiresAt) {
		t.Fatalf("expiresAt = %v, want %v", got.ExpiresAt, want.ExpiresAt)
	}
	if len(loaded.Processed) != 1 || loaded.Processed[0].RequestID != "req_1" || loaded.Processed[0].Ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("processed round trip = %+v", loaded.Processed)
	}

	// Replacing the session document leaves exactly one file behind.
	record.Artifacts[0].Artifact.Title = "Updated title"
	if err := reopened.SaveSession(context.Background(), record); err != nil {
		t.Fatalf("SaveSession(replace): %v", err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir after replace: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("store directory holds %d entries after replace, want 1", len(entries))
	}
	loaded, err = reopened.LoadSession(context.Background(), storeTestSession)
	if err != nil {
		t.Fatalf("LoadSession(replace): %v", err)
	}
	if loaded.Artifacts[0].Artifact.Title != "Updated title" {
		t.Fatalf("replaced title = %q", loaded.Artifacts[0].Artifact.Title)
	}
}

func TestFileStoreKeepsEverySessionInsideItsDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir := filepath.Join(base, "store")
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	sessions := []string{
		"../../escape",
		"/etc/passwd",
		"..",
		"a/b",
		"with space",
		"dots.and-dashes_ok",
		"sess_plain",
	}
	for i, sessionID := range sessions {
		record := SessionRecord{
			SessionID: sessionID,
			Artifacts: []ArtifactRecord{storedArtifactRecord(t, persistedArtifact("art_"+string(rune('a'+i)), sessionID))},
		}
		if err := store.SaveSession(context.Background(), record); err != nil {
			t.Fatalf("SaveSession(%q): %v", sessionID, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != len(sessions) {
		t.Fatalf("store directory holds %d entries, want %d", len(entries), len(sessions))
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		names = append(names, name)
		if entry.IsDir() {
			t.Fatalf("a session wrote a directory %q", name)
		}
		if strings.ContainsAny(name, "/\\:") || strings.Contains(name, "..") {
			t.Fatalf("session file name %q carries path syntax", name)
		}
		if _, ok := decodeSessionID(name); !ok {
			t.Fatalf("session file name %q does not decode", name)
		}
	}
	// Nothing escaped into the parent of the store directory.
	outside, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("ReadDir(base): %v", err)
	}
	if len(outside) != 1 || outside[0].Name() != "store" {
		names = names[:0]
		for _, entry := range outside {
			names = append(names, entry.Name())
		}
		t.Fatalf("store directory parent holds %v, want only the store", names)
	}
	ids, err := store.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	sorted := append([]string(nil), sessions...)
	sort.Strings(sorted)
	if !reflect.DeepEqual(ids, sorted) {
		t.Fatalf("ListSessions = %v, want %v", ids, sorted)
	}
	for _, sessionID := range sessions {
		loaded, err := store.LoadSession(context.Background(), sessionID)
		if err != nil {
			t.Fatalf("LoadSession(%q): %v", sessionID, err)
		}
		if loaded.SessionID != sessionID || len(loaded.Artifacts) != 1 {
			t.Fatalf("LoadSession(%q) = %+v", sessionID, loaded)
		}
	}
	if _, err := encodeSessionID("   "); err == nil {
		t.Fatal("encodeSessionID(blank) returned nil error")
	}
	if err := store.SaveSession(context.Background(), SessionRecord{Artifacts: []ArtifactRecord{storedArtifactRecord(t, persistedArtifact("art_x", "x"))}}); err == nil {
		t.Fatal("SaveSession without a sessionId returned nil error")
	}
}

func TestFileStoreHandlesMissingCorruptAndInvalidDocuments(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	loaded, err := store.LoadSession(context.Background(), "sess_missing")
	if err != nil {
		t.Fatalf("LoadSession(missing): %v", err)
	}
	if loaded.SessionID != "sess_missing" || len(loaded.Artifacts) != 0 || len(loaded.Processed) != 0 {
		t.Fatalf("LoadSession(missing) = %+v, want an empty record", loaded)
	}

	invalid := persistedArtifact("art_bad", "sess_bad")
	invalid.Tree = protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Children: []protocol.DeclarativeUINode{
		{ID: "bad", Type: protocol.UINodeType("unknown_widget"), Text: "bad"},
	}}
	err = store.SaveSession(context.Background(), SessionRecord{
		SessionID: "sess_bad",
		Artifacts: []ArtifactRecord{{Artifact: invalid}},
	})
	if !errors.Is(err, ErrInvalidArtifact) {
		t.Fatalf("SaveSession(invalid artifact) = %v, want ErrInvalidArtifact", err)
	}
	if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) != 0 {
		t.Fatalf("refused session still wrote %d files", len(entries))
	}

	name, err := encodeSessionID("sess_corrupt")
	if err != nil {
		t.Fatalf("encodeSessionID: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := store.LoadSession(context.Background(), "sess_corrupt"); err == nil {
		t.Fatal("LoadSession(corrupt) returned nil error")
	}

	future, err := encodeSessionID("sess_future")
	if err != nil {
		t.Fatalf("encodeSessionID: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, future), []byte(`{"version":99,"sessionId":"sess_future"}`), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := store.LoadSession(context.Background(), "sess_future"); err == nil {
		t.Fatal("LoadSession(newer version) returned nil error")
	}
}

func TestRuntimeSurvivesDaemonRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	firstStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	clock := newFakeClock()
	routerOne := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	pubOne := &recordingPublisher{}
	first, err := NewRuntime(firstStore, WithClock(clock.Now), WithPublisher(pubOne), WithBootID("boot-1"), WithActionRouter(routerOne))
	if err != nil {
		t.Fatalf("NewRuntime(first): %v", err)
	}
	ctx := context.Background()
	artifact := testArtifact("art_1", "sess_restart", stackTree(textNode("badge", "first"), buttonNode("refresh", "Refresh", "act_refresh")), replyAction("act_refresh", "Refresh"))
	if _, err := first.Render(ctx, artifact); err != nil {
		t.Fatalf("Render: %v", err)
	}
	clock.Advance(time.Minute)
	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "badge", Text: textPtr("second")}}}
	if _, err := first.Patch(ctx, PatchRequest{ArtifactID: "art_1", SessionID: "sess_restart", BaseRevision: 1, Patch: patch}); err != nil {
		t.Fatalf("Patch: %v", err)
	}
	ack, err := first.HandleAction(ctx, testActor, testEvent("req_1", "art_1", 2, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered || routerOne.count() != 1 {
		t.Fatalf("first ack = %+v, want one delivered route", ack)
	}
	beforeRestart, err := first.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot(before): %v", err)
	}

	// A fresh Runtime over the same directory stands in for a daemon restart.
	secondStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(second): %v", err)
	}
	clock.Set(testEpoch.Add(2 * time.Minute))
	routerTwo := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	pubTwo := &recordingPublisher{}
	second, err := NewRuntime(secondStore, WithClock(clock.Now), WithPublisher(pubTwo), WithBootID("boot-2"), WithActionRouter(routerTwo))
	if err != nil {
		t.Fatalf("NewRuntime(second): %v", err)
	}
	afterRestart, err := second.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot(after): %v", err)
	}
	if len(afterRestart.Artifacts) != 1 {
		t.Fatalf("after restart artifacts = %+v, want the rendered artifact", afterRestart.Artifacts)
	}
	restored := afterRestart.Artifacts[0]
	if restored.ID != "art_1" || restored.Revision != 2 || restored.Tree.Children[0].Text != "second" {
		t.Fatalf("restored artifact = rev %d text %q, want rev 2 with the patched text", restored.Revision, restored.Tree.Children[0].Text)
	}
	if afterRestart.BootID != "boot-2" || afterRestart.LastSeq != 0 {
		t.Fatalf("after restart boot/seq = %q/%d, want boot-2/0", afterRestart.BootID, afterRestart.LastSeq)
	}
	if beforeRestart.Artifacts[0].ID != restored.ID || beforeRestart.Artifacts[0].Revision != restored.Revision {
		t.Fatalf("snapshot changed across restart: %+v -> %+v", beforeRestart.Artifacts, afterRestart.Artifacts)
	}

	// The requestId handled before the restart replays its ack and routes nothing.
	replay, err := second.HandleAction(ctx, testActor, testEvent("req_1", "art_1", 2, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(replay): %v", err)
	}
	if replay != ack {
		t.Fatalf("replayed ack = %+v, want %+v", replay, ack)
	}
	if routerTwo.count() != 0 {
		t.Fatalf("router calls after replay = %d, want 0", routerTwo.count())
	}
	if len(pubTwo.take()) != 0 {
		t.Fatal("a replayed requestId published an event after restart")
	}
	// A new requestId on the restored artifact still routes.
	fresh, err := second.HandleAction(ctx, testActor, testEvent("req_2", "art_1", 2, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(fresh): %v", err)
	}
	if fresh.Status != protocol.UIActionAckDelivered || routerTwo.count() != 1 {
		t.Fatalf("fresh ack = %+v calls %d, want delivered and one route", fresh, routerTwo.count())
	}

	// Closing removes the artifact from the document, yet the recorded
	// requestIds remain replayable after the next restart.
	if closed, err := second.Close(ctx, CloseRequest{ArtifactID: "art_1", SessionID: "sess_restart"}); err != nil || !closed {
		t.Fatalf("Close = %v, %v", closed, err)
	}
	thirdStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(third): %v", err)
	}
	routerThree := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	third, err := NewRuntime(thirdStore, WithClock(clock.Now), WithBootID("boot-3"), WithActionRouter(routerThree))
	if err != nil {
		t.Fatalf("NewRuntime(third): %v", err)
	}
	empty, err := third.Snapshot(ctx, "", "")
	if err != nil {
		t.Fatalf("Snapshot(third): %v", err)
	}
	if len(empty.Artifacts) != 0 {
		t.Fatalf("after close and restart artifacts = %+v, want none", empty.Artifacts)
	}
	replayAfterClose, err := third.HandleAction(ctx, testActor, testEvent("req_1", "art_1", 2, "refresh", "act_refresh", protocol.UIActionTargetAgentReply))
	if err != nil {
		t.Fatalf("HandleAction(replay after close): %v", err)
	}
	if replayAfterClose != ack {
		t.Fatalf("replay after close = %+v, want %+v", replayAfterClose, ack)
	}
	if routerThree.count() != 0 {
		t.Fatalf("router calls after close replay = %d, want 0", routerThree.count())
	}
}

func TestRuntimeRestartKeepsDecisionAndEphemeralTTL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	firstStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	clock := newFakeClock()
	router := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	first, err := NewRuntime(firstStore, WithClock(clock.Now), WithBootID("boot-1"), WithActionRouter(router))
	if err != nil {
		t.Fatalf("NewRuntime(first): %v", err)
	}
	ctx := context.Background()
	approval := testArtifact("art_apr", "sess_ttl",
		stackTree(approvalNode("approval", "apr_1", "pending", "act_approve", "act_reject")),
		approveAction("act_approve"), approveAction("act_reject"))
	if _, err := first.Render(ctx, approval); err != nil {
		t.Fatalf("Render approval: %v", err)
	}
	ephemeral := testArtifact("art_eph", "sess_ttl", stackTree(textNode("badge", "Working")))
	ephemeral.SurfaceKind = protocol.UISurfaceEphemeralSurface
	ephemeral.TTLSeconds = 30
	if _, err := first.Render(ctx, ephemeral); err != nil {
		t.Fatalf("Render ephemeral: %v", err)
	}
	decision, err := first.HandleAction(ctx, testActor, testEvent("req_approve", "art_apr", 1, "approval", "act_approve", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction: %v", err)
	}
	if decision.Status != protocol.UIActionAckDelivered || decision.UpdatedRevision != 2 {
		t.Fatalf("decision ack = %+v", decision)
	}

	// Restart five seconds later: the artifact is approved and the decision holds.
	clock.Set(testEpoch.Add(5 * time.Second))
	secondStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(second): %v", err)
	}
	routerTwo := &fakeRouter{ack: protocol.UIActionAck{Status: protocol.UIActionAckDelivered}}
	second, err := NewRuntime(secondStore, WithClock(clock.Now), WithBootID("boot-2"), WithActionRouter(routerTwo))
	if err != nil {
		t.Fatalf("NewRuntime(second): %v", err)
	}
	snapshot, err := second.Snapshot(ctx, "", "sess_ttl")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snapshot.Artifacts) != 2 {
		t.Fatalf("snapshot after restart at t+5s = %d artifacts, want approval and live ephemeral", len(snapshot.Artifacts))
	}
	restoredApproval, ok, err := second.Artifact(ctx, "art_apr")
	if err != nil || !ok {
		t.Fatalf("Artifact(art_apr) = ok %v err %v", ok, err)
	}
	props, err := decodeApprovalProps(&restoredApproval.Tree.Children[0])
	if err != nil || props.Status != protocol.ApprovalStatusApproved {
		t.Fatalf("restored approval status = %q err %v, want approved", props.Status, err)
	}
	if restoredApproval.Revision != 2 {
		t.Fatalf("restored approval revision = %d, want 2", restoredApproval.Revision)
	}
	again, err := second.HandleAction(ctx, testActor, testEvent("req_approve_2", "art_apr", 2, "approval", "act_reject", protocol.UIActionTargetApprovalDecision))
	if err != nil {
		t.Fatalf("HandleAction(second decision): %v", err)
	}
	if again.Status != protocol.UIActionAckAlreadyResolved || routerTwo.count() != 0 {
		t.Fatalf("second decision after restart = %+v calls %d, want already_resolved", again, routerTwo.count())
	}

	// Restart past the TTL: the ephemeral surface expires on its persisted clock.
	clock.Set(testEpoch.Add(31 * time.Second))
	thirdStore, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(third): %v", err)
	}
	pubThree := &recordingPublisher{}
	third, err := NewRuntime(thirdStore, WithClock(clock.Now), WithBootID("boot-3"), WithPublisher(pubThree))
	if err != nil {
		t.Fatalf("NewRuntime(third): %v", err)
	}
	snapshot, err = third.Snapshot(ctx, "", "sess_ttl")
	if err != nil {
		t.Fatalf("Snapshot(third): %v", err)
	}
	if len(snapshot.Artifacts) != 1 || snapshot.Artifacts[0].ID != "art_apr" {
		t.Fatalf("snapshot at t+31s = %+v, want only the approval", snapshot.Artifacts)
	}
	events := pubThree.take()
	if len(events) != 1 || events[0].kind != protocol.GenUIEventArtifactClosed {
		t.Fatalf("events = %+v, want one genui.artifact.closed", events)
	}
	if payload := events[0].payload.(protocol.UIArtifactClosed); payload.ArtifactID != "art_eph" || payload.Reason != "expired" {
		t.Fatalf("expired payload = %+v", payload)
	}
}

// TestFileStoreRoundTripsTheArtifactIndex pins that the ownership index
// survives a reopen and that the index document is never reported as a session.
func TestFileStoreRoundTripsTheArtifactIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ctx := context.Background()
	index := ArtifactIndex{
		Owners: map[string]string{"art_1": "sess_1"},
		Closed: []ClosedArtifact{{ArtifactID: "art_old", SessionID: "sess_2"}},
	}
	if err := store.SaveArtifactIndex(ctx, index); err != nil {
		t.Fatalf("SaveArtifactIndex: %v", err)
	}

	reopened, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore(reopen): %v", err)
	}
	loaded, err := reopened.LoadArtifactIndex(ctx)
	if err != nil {
		t.Fatalf("LoadArtifactIndex: %v", err)
	}
	if !reflect.DeepEqual(loaded.Owners, index.Owners) || !reflect.DeepEqual(loaded.Closed, index.Closed) {
		t.Fatalf("loaded index = %+v, want %+v", loaded, index)
	}
	if loaded.Version != recordVersion {
		t.Fatalf("loaded index version = %d, want %d", loaded.Version, recordVersion)
	}

	ids, err := reopened.ListSessions(ctx)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("ListSessions = %v, want the index document to stay out of the session list", ids)
	}

	// A missing index reads as empty rather than as an error.
	empty, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore(empty): %v", err)
	}
	if loaded, err := empty.LoadArtifactIndex(ctx); err != nil || len(loaded.Owners) != 0 || len(loaded.Closed) != 0 {
		t.Fatalf("empty index = %+v, %v", loaded, err)
	}
}
