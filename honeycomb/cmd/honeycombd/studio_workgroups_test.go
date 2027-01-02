package main

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSessionWorkGroupsRPCMultiTurnRestartPersistence(t *testing.T) {
	dataDir := t.TempDir()
	first := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dataDir })

	var project struct {
		ID string `json:"id"`
	}
	call(t, first, client.MethodProjectRegister, map[string]string{
		"name":     "garden",
		"rootPath": t.TempDir(),
	}, &project)

	var session client.Session
	call(t, first, client.MethodSessionCreate, map[string]string{
		"projectId": project.ID,
		"title":     "multi-turn workgroups",
	}, &session)

	var empty []protocol.TurnWorkGroup
	call(t, first, client.MethodSessionWorkGroups, client.SessionWorkGroupsParams{
		SessionID: session.ID,
	}, &empty)
	if len(empty) != 0 {
		t.Fatalf("empty session workgroups len = %d, want 0", len(empty))
	}

	if _, err := first.client.Call(testContext(t), client.MethodSessionWorkGroups, client.SessionWorkGroupsParams{
		SessionID: "missing-session",
	}); rpcCode(err) != codeNotFound {
		t.Fatalf("unknown session error = %v (code %d), want %d", err, rpcCode(err), codeNotFound)
	}

	t1Start := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	t1End := t1Start.Add(3 * time.Second)
	t2Start := t1End.Add(10 * time.Second)
	t2End := t2Start.Add(5 * time.Second)

	turn1 := protocol.TurnWorkGroup{
		ID:         "turn-1",
		SessionID:  session.ID,
		TurnID:     "turn-1",
		Title:      "Turn 1",
		Status:     protocol.TurnStatusCompleted,
		StartedAt:  t1Start,
		EndedAt:    &t1End,
		DurationMs: 3000,
		Collapsed:  true,
		Steps: []protocol.TurnWorkStep{{
			ID:       "s1",
			Kind:     "tool_call",
			Label:    "Run go test",
			ToolName: "bash",
			Input:    "go test ./...",
			Output:   "ok",
			Status:   protocol.TurnStatusCompleted,
		}},
	}
	turn2 := protocol.TurnWorkGroup{
		ID:         "turn-2",
		SessionID:  session.ID,
		TurnID:     "turn-2",
		Title:      "Turn 2",
		Status:     protocol.TurnStatusCompleted,
		StartedAt:  t2Start,
		EndedAt:    &t2End,
		DurationMs: 5000,
		Collapsed:  true,
		Steps: []protocol.TurnWorkStep{{
			ID:       "s2",
			Kind:     "file_change",
			Label:    "Edit main.go",
			FilePath: "main.go",
			Diff:     "@@ -1 +1 @@\n-old\n+new\n",
			Status:   protocol.TurnStatusCompleted,
		}},
	}

	if err := first.daemon.sessions.RecordWorkGroup(session.ID, turn1); err != nil {
		t.Fatalf("RecordWorkGroup(turn1) error = %v", err)
	}
	if err := first.daemon.sessions.RecordWorkGroup(session.ID, turn2); err != nil {
		t.Fatalf("RecordWorkGroup(turn2) error = %v", err)
	}

	// Shut down and reopen the daemon against the same data directory to verify
	// multi-turn history survives restart.
	if err := first.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	second := startTestDaemon(t, func(cfg *Config) { cfg.DataDir = dataDir })

	got, err := second.client.SessionWorkGroups(testContext(t), session.ID, 0)
	if err != nil {
		t.Fatalf("SessionWorkGroups() after restart error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("SessionWorkGroups() len = %d, want 2", len(got))
	}
	if got[0].ID != "turn-1" || got[1].ID != "turn-2" {
		t.Fatalf("SessionWorkGroups() order = [%s, %s], want [turn-1, turn-2]", got[0].ID, got[1].ID)
	}
	if len(got[0].Steps) != 1 || got[0].Steps[0].Input != "go test ./..." || got[0].Steps[0].Output != "ok" {
		t.Fatalf("turn-1 steps = %+v, want preserved structured input/output", got[0].Steps)
	}
	if len(got[1].Steps) != 1 || got[1].Steps[0].Diff != "@@ -1 +1 @@\n-old\n+new\n" || got[1].Steps[0].FilePath != "main.go" {
		t.Fatalf("turn-2 steps = %+v, want preserved diff and filePath", got[1].Steps)
	}

	limited, err := second.client.SessionWorkGroups(testContext(t), session.ID, 1)
	if err != nil {
		t.Fatalf("SessionWorkGroups(limit=1) error = %v", err)
	}
	if len(limited) != 1 || limited[0].ID != "turn-2" {
		t.Fatalf("SessionWorkGroups(limit=1) = %+v, want only newest turn-2", limited)
	}
}
