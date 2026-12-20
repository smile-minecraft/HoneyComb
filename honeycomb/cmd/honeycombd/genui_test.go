package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Identifiers of the GenUI fixture the daemon tests render.
const (
	genuiTestSessionID   = "sess_genui_daemon"
	genuiTestArtifactID  = "art_genui_daemon"
	genuiTestStackNodeID = "stack_genui_daemon"
	genuiTestApprovalID  = "approval_genui_daemon"
	genuiTestApproveAct  = "act_genui_approve"
	genuiTestRejectAct   = "act_genui_reject"
)

// genuiApprovalArtifact is one inline approval card of the daemon tests. It is a
// valid artifact for the runtime: the approval node exposes the two decision
// actions its resolved actions name.
func genuiApprovalArtifact(sessionID, artifactID string) protocol.UIArtifact {
	props, err := json.Marshal(protocol.ApprovalProps{
		ApprovalID:      genuiTestApprovalID,
		Title:           "Release the rollout",
		Summary:         "The lead wants to start the rollout.",
		Risk:            protocol.ApprovalRiskLow,
		Status:          protocol.ApprovalStatusPending,
		ApproveActionID: genuiTestApproveAct,
		RejectActionID:  genuiTestRejectAct,
	})
	if err != nil {
		panic(err)
	}
	return protocol.UIArtifact{
		ID:          artifactID,
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   "prj_genui",
		SessionID:   sessionID,
		WorkID:      "work_genui",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       "Release approval",
		Tree: protocol.DeclarativeUINode{
			ID:    genuiTestStackNodeID,
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{ID: genuiTestApprovalID, Type: protocol.UINodeApproval, Props: props},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: genuiTestApproveAct, Label: "Approve", Target: protocol.UIActionTargetApprovalDecision},
			{ActionID: genuiTestRejectAct, Label: "Reject", Target: protocol.UIActionTargetApprovalDecision},
		},
	}
}

// genuiTestDaemon builds one daemon over a data directory. The GenUI runtime and
// its RPCs are built by New, so the tests never need a listening socket.
func genuiTestDaemon(t *testing.T, dir string, log *bytes.Buffer) *Daemon {
	t.Helper()
	daemon, err := New(Config{
		DataDir:    dir,
		SocketPath: filepath.Join(dir, "unused.sock"),
		Version:    "test",
		Now:        func() time.Time { return testTime },
		Log:        log,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return daemon
}

// genuiTestClient connects an in-process client to the daemon gateway.
func genuiTestClient(t *testing.T, daemon *Daemon) *client.InProcessClient {
	t.Helper()
	gatewayClient, err := client.NewInProcessClient(client.InProcessConfig{
		Server: daemon.local,
		Events: daemon.events,
	})
	if err != nil {
		t.Fatalf("NewInProcessClient() error = %v", err)
	}
	t.Cleanup(func() { _ = gatewayClient.Close() })
	return gatewayClient
}

// closeTestDaemon closes a daemon and fails the test when the close reports an
// error.
func closeTestDaemon(t *testing.T, daemon *Daemon) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

// approvalStatusOf reports the status prop of the approval node of one artifact.
func approvalStatusOf(t *testing.T, artifact protocol.UIArtifact) protocol.ApprovalStatus {
	t.Helper()
	node, ok := protocol.FindUINode(&artifact.Tree, genuiTestApprovalID)
	if !ok {
		t.Fatalf("the artifact has no approval node %q", genuiTestApprovalID)
	}
	var props protocol.ApprovalProps
	if err := json.Unmarshal(node.Props, &props); err != nil {
		t.Fatalf("decode the approval props: %v", err)
	}
	return props.Status
}

// genuiAuditRecords decodes every session action router audit record the event
// log holds.
func genuiAuditRecords(t *testing.T, events *gateway.MemoryEventSource) []orchestrator.AuditRecord {
	t.Helper()
	stored, err := events.ListAfter(context.Background(), 0)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	records := make([]orchestrator.AuditRecord, 0, len(stored))
	for _, ev := range stored {
		if ev.Type != eventGenUIAudit {
			continue
		}
		var record orchestrator.AuditRecord
		if err := json.Unmarshal(ev.Payload, &record); err != nil {
			t.Fatalf("decode the audit record %q: %v", ev.Type, err)
		}
		records = append(records, record)
	}
	return records
}

// artifactByID finds one artifact of a snapshot.
func artifactByID(t *testing.T, snapshot protocol.GenUISnapshot, artifactID string) protocol.UIArtifact {
	t.Helper()
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID == artifactID {
			return artifact
		}
	}
	t.Fatalf("snapshot holds %d artifacts and none is %q", len(snapshot.Artifacts), artifactID)
	return protocol.UIArtifact{}
}

// TestDaemonGenUIApprovalCardSurvivesARestart is the end to end path of the
// GenUI wiring: a daemon renders an approval card, a client approves it over
// genui.dispatchAction, the daemon is closed and reopened on the same data
// directory, and the reopened daemon still serves the card - approved - under a
// new boot id with the event cursor restarted.
func TestDaemonGenUIApprovalCardSurvivesARestart(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	log := &bytes.Buffer{}

	first := genuiTestDaemon(t, dir, log)
	firstClient := genuiTestClient(t, first)
	rendered, err := first.GenUI().Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Revision != 1 {
		t.Fatalf("rendered revision = %d, want 1", rendered.Revision)
	}

	before, err := firstClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if before.BootID == "" || before.BootID != first.local.EventBootID() {
		t.Fatalf("snapshot boot id = %q, want the gateway boot id %q", before.BootID, first.local.EventBootID())
	}
	if before.LastSeq != first.events.LastSeq() {
		t.Fatalf("snapshot last seq = %d, want the event log cursor %d", before.LastSeq, first.events.LastSeq())
	}
	if before.LastSeq == 0 {
		t.Fatal("the rendered card published no event, so the snapshot cursor is empty")
	}
	card := artifactByID(t, before, genuiTestArtifactID)
	if got := approvalStatusOf(t, card); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status before the decision = %q, want pending", got)
	}

	// The approval decision travels as a GenUI action over the gateway. The host
	// acts on the connection identity: the actor inside the event is ignored.
	ack, err := firstClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_genui_approve",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"note": "ship it"},
		Actor:           "not-the-connection-identity",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want the approval delivered", ack)
	}
	after, err := firstClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the decision error = %v", err)
	}
	if got := approvalStatusOf(t, artifactByID(t, after, genuiTestArtifactID)); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the decision = %q, want approved", got)
	}
	// The audit trail names the authenticated connection identity, never the
	// actor the dispatched event claimed for itself.
	audit := genuiAuditRecords(t, first.events)
	if len(audit) != 1 {
		t.Fatalf("audit records = %d, want the one approval decision", len(audit))
	}
	if audit[0].Actor == "not-the-connection-identity" || audit[0].Actor == "" {
		t.Fatalf("audit actor = %q, want the authenticated connection identity", audit[0].Actor)
	}
	if want := gateway.LocalIdentity().Actor(); audit[0].Actor != want {
		t.Fatalf("audit actor = %q, want the local connection actor %q", audit[0].Actor, want)
	}
	if audit[0].Target != protocol.UIActionTargetApprovalDecision || audit[0].Status != protocol.UIActionAckDelivered {
		t.Fatalf("audit record = %+v, want the delivered approval decision", audit[0])
	}
	lastSeqBeforeRestart := after.LastSeq
	closeTestDaemon(t, first)

	// The store lives in the genui/ subdirectory of the data directory.
	if _, err := genui.NewFileStore(filepath.Join(dir, genuiDirName)); err != nil {
		t.Fatalf("the GenUI store is not readable under the data directory: %v", err)
	}

	second := genuiTestDaemon(t, dir, log)
	t.Cleanup(func() { closeTestDaemon(t, second) })
	secondClient := genuiTestClient(t, second)
	reopened, err := secondClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the restart error = %v", err)
	}
	if reopened.BootID == before.BootID {
		t.Fatalf("snapshot boot id = %q after the restart, want a new boot", reopened.BootID)
	}
	if !protocol.ShouldResetEventCursor(before.BootID, reopened.BootID) {
		t.Fatalf("boot ids %q and %q do not report a restart", before.BootID, reopened.BootID)
	}
	if reopened.LastSeq >= lastSeqBeforeRestart {
		t.Fatalf("snapshot last seq = %d after the restart, want the cursor to restart below %d", reopened.LastSeq, lastSeqBeforeRestart)
	}
	if reopened.LastSeq != second.events.LastSeq() {
		t.Fatalf("snapshot last seq = %d, want the reopened event log cursor %d", reopened.LastSeq, second.events.LastSeq())
	}
	restored := artifactByID(t, reopened, genuiTestArtifactID)
	if got := approvalStatusOf(t, restored); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the restart = %q, want approved", got)
	}
	if restored.SessionID != genuiTestSessionID || restored.Revision < 2 {
		t.Fatalf("restored artifact = %+v, want the approved revision of the session", restored)
	}

	// A closed surface stays closed across the restart as well.
	closed, err := secondClient.CloseGenUISurface(ctx, genuiTestArtifactID)
	if err != nil {
		t.Fatalf("CloseGenUISurface() error = %v", err)
	}
	if !closed.Closed {
		t.Fatalf("CloseGenUISurface() = %+v, want the card retired", closed)
	}
	empty, err := secondClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the close error = %v", err)
	}
	if len(empty.Artifacts) != 0 {
		t.Fatalf("snapshot after the close holds %d artifacts, want none", len(empty.Artifacts))
	}
}

// TestDaemonReportsEveryGenUIIndexConflict proves a conflict the GenUI runtime
// works around is visible: one structured line per skipped artifact, naming the
// artifact, the session, the recorded owner and the reason.
func TestDaemonReportsEveryGenUIIndexConflict(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	log := &bytes.Buffer{}

	// Seed a store holding one artifact a session document still carries while
	// the ownership index files it under another session.
	store, err := genui.NewFileStore(filepath.Join(dir, genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	seed, err := genui.NewRuntime(store, genui.WithClock(func() time.Time { return testTime }))
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	if _, err := seed.Render(ctx, genuiApprovalArtifact("sess_b", "art_shared")); err != nil {
		t.Fatalf("Render(art_shared) error = %v", err)
	}
	if _, err := seed.Render(ctx, genuiApprovalArtifact("sess_a", "art_own")); err != nil {
		t.Fatalf("Render(art_own) error = %v", err)
	}
	stolen, found, err := seed.Artifact(ctx, "art_shared")
	if err != nil || !found {
		t.Fatalf("Artifact(art_shared) = %v, %v, want the rendered artifact", found, err)
	}
	record, err := store.LoadSession(ctx, "sess_a")
	if err != nil {
		t.Fatalf("LoadSession(sess_a) error = %v", err)
	}
	record.Artifacts = append(record.Artifacts, genui.ArtifactRecord{Artifact: stolen})
	if err := store.SaveSession(ctx, record); err != nil {
		t.Fatalf("SaveSession(sess_a) error = %v", err)
	}

	daemon := genuiTestDaemon(t, dir, log)
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if len(snapshot.Artifacts) != 2 {
		t.Fatalf("snapshot holds %d artifacts, want the two live ones", len(snapshot.Artifacts))
	}

	line := log.String()
	for _, want := range []string{
		"genui index conflict",
		"artifactId=art_shared",
		"session=sess_a",
		"owner=sess_b",
		`reason="the stored artifact names another session"`,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("log = %q, want it to contain %q", line, want)
		}
	}
	if got := strings.Count(line, "genui index conflict"); got != 1 {
		t.Fatalf("conflict lines = %d, want the one skipped artifact once (log = %q)", got, line)
	}
}
