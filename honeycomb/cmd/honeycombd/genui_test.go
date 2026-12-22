package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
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
	// New holds the data directory lock. Close it even when a test forgets to,
	// so the temporary directory can be removed on hosts that refuse to delete
	// files another handle still holds (Windows).
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := daemon.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return daemon
}

// genuiTestClient connects a local client to the daemon gateway over a loopback
// port, which is the same handler the desktop shell reaches over the unix
// socket.
func genuiTestClient(t *testing.T, daemon *Daemon) *client.LocalClient {
	t.Helper()
	server := httptest.NewServer(daemon.local.Handler())
	t.Cleanup(server.Close)
	gatewayClient, err := client.NewLocalClient(client.LocalConfig{
		Address: strings.TrimPrefix(server.URL, "http://"),
	})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = gatewayClient.Close() })
	return gatewayClient
}

// closeTestDaemon closes a daemon and fails the test when the close reports an
// error.
// cleanupDaemon closes daemon when the test ends, so tests that build one
// without starting it still release the data directory lock and any files it
// holds before temporary directories are removed.
func cleanupDaemon(t *testing.T, daemon *Daemon) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := daemon.Close(ctx); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
}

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

// TestDaemonRefusesAnApprovalDecisionWithNoEscalationCard is the end to end path
// of the wiring for a daemon that runs no supervision tree: a card renders, the
// snapshot names its boot, and a decision over genui.dispatchAction is refused
// with denied and a message that says the approval is no longer pending instead
// of being recorded as if it had been applied. The refusal is audited under the
// authenticated connection identity; the card stays pending; and a decision after
// a restart is refused the same way under a new boot id with the cursor
// restarted.
func TestDaemonRefusesAnApprovalDecisionWithNoEscalationCard(t *testing.T) {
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
	if ack.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack = %+v, want denied: this daemon runs no supervision tree to apply the decision", ack)
	}
	if !strings.Contains(ack.Message, "no longer pending in this daemon") {
		t.Fatalf("ack message = %q, want it to say the approval is no longer pending", ack.Message)
	}
	after, err := firstClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the decision error = %v", err)
	}
	if got := approvalStatusOf(t, artifactByID(t, after, genuiTestArtifactID)); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the refused decision = %q, want the card left pending", got)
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
	if audit[0].Target != protocol.UIActionTargetApprovalDecision || audit[0].Status != protocol.UIActionAckDenied ||
		audit[0].Outcome != "approval_refused" {
		t.Fatalf("audit record = %+v, want the refused approval decision", audit[0])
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
	if got := approvalStatusOf(t, restored); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the restart = %q, want the card left pending by the refused decision", got)
	}
	if restored.SessionID != genuiTestSessionID || restored.Revision != rendered.Revision {
		t.Fatalf("restored artifact = %+v, want the unchanged revision of the session", restored)
	}

	// The same decision over the new boot is refused the same way: the card of
	// the previous boot is not pending anywhere in this daemon either.
	again, err := secondClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_genui_approve_again",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: restored.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:claiming",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction() after the restart error = %v", err)
	}
	if again.Status != protocol.UIActionAckDenied {
		t.Fatalf("ack after the restart = %+v, want denied", again)
	}
	if !strings.Contains(again.Message, "no longer pending in this daemon") {
		t.Fatalf("ack message after the restart = %q, want it to say the approval is no longer pending", again.Message)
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

	seedGenUIIndexConflict(t, dir)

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

// seedGenUIIndexConflict writes a GenUI store holding one artifact the session
// document of another session still carries while the ownership index files it
// under its own session, which is the conflict the daemon reports on start.
func seedGenUIIndexConflict(t *testing.T, dir string) {
	t.Helper()
	ctx := testContext(t)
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
}

// TestDaemonReportsEveryGenUIIndexConflictOnceUnderConcurrency proves the
// conflict report survives the concurrent connections that call it: handlers
// serving snapshots and decisions at the same time neither race on the report nor
// repeat a line, and every skipped artifact is reported exactly once.
func TestDaemonReportsEveryGenUIIndexConflictOnceUnderConcurrency(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	log := &bytes.Buffer{}
	seedGenUIIndexConflict(t, dir)

	daemon := genuiTestDaemon(t, dir, log)
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)

	const (
		snapshotWorkers = 4
		dispatchWorkers = 4
	)
	failures := make(chan error, snapshotWorkers+dispatchWorkers)
	var wg sync.WaitGroup
	for i := 0; i < snapshotWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{}); err != nil {
				failures <- fmt.Errorf("GenUISnapshot(): %w", err)
			}
		}()
	}
	for i := 0; i < dispatchWorkers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ack, err := daemonClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
				RequestID:       fmt.Sprintf("req_conflict_%d", index),
				ArtifactID:      "art_own",
				ArtifactVersion: 1,
				NodeID:          genuiTestApprovalID,
				ActionID:        genuiTestApproveAct,
				Target:          protocol.UIActionTargetApprovalDecision,
				Actor:           "human:claiming",
				Timestamp:       testTime,
			})
			if err != nil {
				failures <- fmt.Errorf("DispatchGenUIAction(%d): %w", index, err)
				return
			}
			// This daemon runs no supervision tree, so no decision is applied;
			// a later duplicate of the same decision is answered already_resolved.
			if ack.Status != protocol.UIActionAckDenied && ack.Status != protocol.UIActionAckAlreadyResolved {
				failures <- fmt.Errorf("DispatchGenUIAction(%d) status = %q, want denied", index, ack.Status)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("%v", err)
	}

	line := log.String()
	if got := strings.Count(line, "genui index conflict"); got != 1 {
		t.Fatalf("conflict lines = %d, want the one skipped artifact once (log = %q)", got, line)
	}
	if !strings.Contains(line, "artifactId=art_shared") {
		t.Fatalf("log = %q, want the skipped artifact named", line)
	}
}

// genuiDecidingRouter is the action router of a seeded runtime that stands in for
// a daemon with a supervision tree: it applies every action and answers delivered.
func genuiDecidingRouter(context.Context, protocol.UIActionEvent, protocol.UIArtifact) (protocol.UIActionAck, error) {
	return protocol.UIActionAck{
		Status:  protocol.UIActionAckDelivered,
		Message: "the seeded host applied the action",
	}, nil
}

// TestDaemonServesADecidedApprovalCardAfterARestart is the recovery guarantee of
// the wiring: an approval decided once stays decided in the store across a
// restart, and the reopened daemon refuses a second decision on it instead of
// approving it twice. The card is decided by a runtime with an action router that
// applies actions, because the daemon under test runs no supervision tree and
// correctly refuses every decision of its own.
func TestDaemonServesADecidedApprovalCardAfterARestart(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	log := &bytes.Buffer{}

	store, err := genui.NewFileStore(filepath.Join(dir, genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	seed, err := genui.NewRuntime(store,
		genui.WithClock(func() time.Time { return testTime }),
		genui.WithActionRouter(genui.ActionRouterFunc(genuiDecidingRouter)))
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	rendered, err := seed.Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	ack, err := seed.HandleAction(ctx, "human:seed", protocol.UIActionEvent{
		RequestID:       "req_decided_once",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Values:          map[string]string{"note": "ship it"},
		Actor:           "human:seed",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if ack.Status != protocol.UIActionAckDelivered {
		t.Fatalf("ack = %+v, want the seeded decision applied", ack)
	}
	decided, found, err := seed.Artifact(ctx, genuiTestArtifactID)
	if err != nil || !found {
		t.Fatalf("Artifact() = %v, %v, want the decided artifact", found, err)
	}
	if got := approvalStatusOf(t, decided); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status before the restart = %q, want approved", got)
	}

	daemon := genuiTestDaemon(t, dir, log)
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	reopened, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	if reopened.BootID == "" {
		t.Fatal("the reopened snapshot carries no boot id")
	}
	restored := artifactByID(t, reopened, genuiTestArtifactID)
	if got := approvalStatusOf(t, restored); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the restart = %q, want the card still approved", got)
	}
	if restored.Revision != decided.Revision || restored.SessionID != genuiTestSessionID {
		t.Fatalf("restored artifact = %+v, want the decided revision of the session", restored)
	}

	// The reopened daemon cannot approve the card a second time.
	again, err := daemonClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_decided_twice",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: restored.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:claiming",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction() error = %v", err)
	}
	if again.Status != protocol.UIActionAckAlreadyResolved {
		t.Fatalf("second decision ack = %+v, want already_resolved", again)
	}
	if again.UpdatedRevision != 0 {
		t.Fatalf("second decision updated revision = %d, want 0", again.UpdatedRevision)
	}
	if records := genuiAuditRecords(t, daemon.events); len(records) != 0 {
		t.Fatalf("audit records = %+v, want none: a resolved approval never reaches the router", records)
	}
	still, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the second decision error = %v", err)
	}
	if got := approvalStatusOf(t, artifactByID(t, still, genuiTestArtifactID)); got != protocol.ApprovalStatusApproved {
		t.Fatalf("approval status after the second decision = %q, want approved", got)
	}
}

// genuiQueueingRouter is the action router of a seeded runtime that stands in for
// a router whose approval worker took a decision and never reported back: it
// answers queued, and nothing settles the decision.
func genuiQueueingRouter(context.Context, protocol.UIActionEvent, protocol.UIArtifact) (protocol.UIActionAck, error) {
	return protocol.UIActionAck{Status: protocol.UIActionAckQueued, Message: "the decision is queued"}, nil
}

// TestDaemonWithdrawsAQueuedDecisionLeftByAPreviousBoot is the restart guarantee
// of the queued decision: a decision queued by a router worker that died with its
// boot is found pending in the store, so the reopened daemon withdraws it - the
// card stays pending at the same revision, the terminal error resolution is on
// the event log, the host audit trail names the abandoned decision, and the card
// can be decided again under a new requestId.
func TestDaemonWithdrawsAQueuedDecisionLeftByAPreviousBoot(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	log := &bytes.Buffer{}

	store, err := genui.NewFileStore(filepath.Join(dir, genuiDirName))
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	seed, err := genui.NewRuntime(store,
		genui.WithClock(func() time.Time { return testTime }),
		genui.WithActionRouter(genui.ActionRouterFunc(genuiQueueingRouter)))
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	rendered, err := seed.Render(ctx, genuiApprovalArtifact(genuiTestSessionID, genuiTestArtifactID))
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	queuedAck, err := seed.HandleAction(ctx, "human:seed", protocol.UIActionEvent{
		RequestID:       "req_queued_once",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:seed",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("HandleAction() error = %v", err)
	}
	if queuedAck.Status != protocol.UIActionAckQueued || queuedAck.UpdatedRevision != 0 {
		t.Fatalf("ack = %+v, want the decision queued with no revision change", queuedAck)
	}
	queued, found, err := seed.Artifact(ctx, genuiTestArtifactID)
	if err != nil || !found {
		t.Fatalf("Artifact() = %v, %v, want the queued artifact", found, err)
	}
	if got := approvalStatusOf(t, queued); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status while queued = %q, want pending", got)
	}

	// The daemon restarts: the worker that queued the decision is gone.
	daemon := genuiTestDaemon(t, dir, log)
	t.Cleanup(func() { closeTestDaemon(t, daemon) })
	daemonClient := genuiTestClient(t, daemon)
	snapshot, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() error = %v", err)
	}
	restored := artifactByID(t, snapshot, genuiTestArtifactID)
	if got := approvalStatusOf(t, restored); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the restart = %q, want the card still pending", got)
	}
	if restored.Revision != rendered.Revision {
		t.Fatalf("revision after the restart = %d, want %d", restored.Revision, rendered.Revision)
	}

	records := genuiAuditRecords(t, daemon.events)
	if len(records) != 1 {
		t.Fatalf("audit records = %+v, want the one abandoned decision", records)
	}
	record := records[0]
	if record.Outcome != "approval_decision_abandoned" || record.RequestID != "req_queued_once" ||
		record.CardID != genuiTestApprovalID || record.Status != protocol.UIActionAckError ||
		record.Actor != "human:seed" || !strings.Contains(record.Detail, "restarted") ||
		!strings.Contains(record.Detail, "supervisor may already have applied it") {
		t.Fatalf("audit record = %+v, want the abandoned queued decision", record)
	}

	// The event log carries the error resolution of the abandoned requestId.
	stored, err := daemon.events.ListAfter(ctx, 0)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	resolved := 0
	for _, ev := range stored {
		if ev.Type != string(protocol.GenUIEventActionResolved) {
			continue
		}
		var payload protocol.UIActionResolved
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			t.Fatalf("decode the action resolved event: %v", err)
		}
		if payload.RequestID != "req_queued_once" {
			continue
		}
		if payload.Status != protocol.UIActionAckError || payload.Revision != 0 {
			t.Fatalf("abandoned resolution = %+v, want error with no revision change", payload)
		}
		resolved++
	}
	if resolved != 1 {
		t.Fatalf("resolutions of the abandoned requestId = %d, want 1", resolved)
	}

	// The abandoned requestId replays its error instead of being queued again.
	replay, err := daemonClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_queued_once",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:claiming",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction(replay) error = %v", err)
	}
	if replay.Status != protocol.UIActionAckError {
		t.Fatalf("replayed ack = %+v, want error", replay)
	}

	// The card is decidable again: this daemon runs no supervision tree, so the
	// new click is refused and the card stays pending rather than decided.
	again, err := daemonClient.DispatchGenUIAction(ctx, protocol.UIActionEvent{
		RequestID:       "req_queued_retry",
		ArtifactID:      genuiTestArtifactID,
		ArtifactVersion: rendered.Revision,
		NodeID:          genuiTestApprovalID,
		ActionID:        genuiTestApproveAct,
		Target:          protocol.UIActionTargetApprovalDecision,
		Actor:           "human:claiming",
		Timestamp:       testTime,
	})
	if err != nil {
		t.Fatalf("DispatchGenUIAction(retry) error = %v", err)
	}
	if again.Status != protocol.UIActionAckDenied {
		t.Fatalf("retry ack = %+v, want denied by the daemon with no escalation card", again)
	}
	after, err := daemonClient.GenUISnapshot(ctx, protocol.GenUISnapshotRequest{SessionID: genuiTestSessionID})
	if err != nil {
		t.Fatalf("GenUISnapshot() after the retry error = %v", err)
	}
	if got := approvalStatusOf(t, artifactByID(t, after, genuiTestArtifactID)); got != protocol.ApprovalStatusPending {
		t.Fatalf("approval status after the retry = %q, want pending", got)
	}
}
