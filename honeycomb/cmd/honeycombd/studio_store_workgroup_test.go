package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSessionStorePersistsWorkGroupsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessionsFileName)
	now := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	store, err := loadSessions(path, clock)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	reserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "WorkGroup test"})
	if err != nil {
		t.Fatalf("Reserve() error = %v", err)
	}
	session, _, err := store.Add(reserved, nil)
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	ended := now.Add(2 * time.Second)
	group := protocol.TurnWorkGroup{
		ID:         session.ID + ":1",
		SessionID:  session.ID,
		TurnID:     "turn-1",
		Title:      "Agent turn 1",
		Status:     protocol.TurnStatusCompleted,
		StartedAt:  now,
		EndedAt:    &ended,
		DurationMs: 2000,
		Collapsed:  true,
		Steps: []protocol.TurnWorkStep{
			{
				ID:         "step-1",
				Kind:       "tool_call",
				Label:      "Run go test",
				Detail:     `{"command":"go test ./..."}`,
				ToolName:   "bash",
				Input:      "{\n  \"command\": \"go test ./...\"\n}",
				Output:     "PASS\nok  pkg/protocol 0.2s\n",
				DurationMs: 1500,
				Status:     protocol.TurnStatusCompleted,
			},
		},
		SubagentResults: []protocol.SubagentResultCard{
			{
				RunID:      "sub-1",
				Role:       protocol.RunRoleWorker,
				Title:      "Helper worker",
				Summary:    "Verified build",
				DurationMs: 500,
			},
		},
	}
	if err := store.RecordWorkGroup(session.ID, group); err != nil {
		t.Fatalf("RecordWorkGroup() error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, err := loadSessions(path, clock)
	if err != nil {
		t.Fatalf("reopen loadSessions() error = %v", err)
	}
	defer func() { _ = reopened.Close() }()

	groups, err := reopened.WorkGroups(session.ID, 0)
	if err != nil {
		t.Fatalf("WorkGroups() error = %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("WorkGroups() len = %d, want 1", len(groups))
	}
	if groups[0].ID != group.ID || len(groups[0].Steps) != 1 || len(groups[0].SubagentResults) != 1 {
		t.Fatalf("restored group = %+v, want %+v", groups[0], group)
	}
	step := groups[0].Steps[0]
	if step.ToolName != "bash" || step.Input != group.Steps[0].Input || step.Output != group.Steps[0].Output {
		t.Fatalf("restored step lost structured fields: %+v", step)
	}

	// Verify agentStore satisfies agentsession.WorkGroupStore.
	var _ agentsession.WorkGroupStore = agentStore{}

	// Clearing the conversation also clears persisted work groups.
	if _, err := reopened.clearConversation(session.ID); err != nil {
		t.Fatalf("clearConversation() error = %v", err)
	}
	afterClear, err := reopened.WorkGroups(session.ID, 0)
	if err != nil {
		t.Fatalf("WorkGroups() after clear error = %v", err)
	}
	if len(afterClear) != 0 {
		t.Fatalf("WorkGroups() after clear = %+v, want empty", afterClear)
	}
}

func TestLoadSessionsRecordsInterruptionNoticeForRunningSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sessionsFileName)
	now := time.Date(2026, 7, 2, 13, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	store, err := loadSessions(path, clock)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	runningReserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "Was running", Running: true})
	if err != nil {
		t.Fatalf("Reserve(running) error = %v", err)
	}
	runningSess, _, err := store.Add(runningReserved, &client.SessionSend{SessionID: runningReserved.ID, Text: "start work"})
	if err != nil {
		t.Fatalf("Add(running) error = %v", err)
	}
	idleReserved, err := store.Reserve(client.SessionCreate{ProjectID: "proj-1", Title: "Was idle", Running: false})
	if err != nil {
		t.Fatalf("Reserve(idle) error = %v", err)
	}
	idleSess, _, err := store.Add(idleReserved, &client.SessionSend{SessionID: idleReserved.ID, Text: "hello"})
	if err != nil {
		t.Fatalf("Add(idle) error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// First restart: Running:true resets to Running:false with a system notice.
	now = now.Add(time.Minute)
	reopened, err := loadSessions(path, clock)
	if err != nil {
		t.Fatalf("first restart loadSessions() error = %v", err)
	}
	runningRec, ok := reopened.Find(runningSess.ID)
	if !ok || runningRec.Session.Running {
		t.Fatalf("running session after restart = (%+v, %v), want Running=false", runningRec, ok)
	}
	msgs, err := reopened.Messages(runningSess.ID, 0)
	if err != nil {
		t.Fatalf("Messages(running) error = %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("Messages(running) len = %d, want 2 (%+v)", len(msgs), msgs)
	}
	notice := msgs[1]
	if notice.Role != client.SessionRoleSystem || !strings.Contains(strings.ToLower(notice.Text), "restart") {
		t.Fatalf("interruption notice = %+v, want system restart notice", notice)
	}

	// Idle session must not receive an interruption notice.
	idleMsgs, err := reopened.Messages(idleSess.ID, 0)
	if err != nil {
		t.Fatalf("Messages(idle) error = %v", err)
	}
	if len(idleMsgs) != 1 {
		t.Fatalf("Messages(idle) len = %d, want 1", len(idleMsgs))
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("Close(reopened) error = %v", err)
	}

	// Second restart: must NOT duplicate the interruption notice.
	now = now.Add(time.Minute)
	reopenedAgain, err := loadSessions(path, clock)
	if err != nil {
		t.Fatalf("second restart loadSessions() error = %v", err)
	}
	defer func() { _ = reopenedAgain.Close() }()
	msgsAgain, err := reopenedAgain.Messages(runningSess.ID, 0)
	if err != nil {
		t.Fatalf("Messages(running) on second restart error = %v", err)
	}
	if len(msgsAgain) != 2 {
		t.Fatalf("Messages(running) on second restart len = %d, want 2 (no duplicate notice)", len(msgsAgain))
	}
}
