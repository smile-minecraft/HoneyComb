package sessionstore

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func sampleWorkGroup(id, sessionID string, started time.Time) protocol.TurnWorkGroup {
	ended := started.Add(1500 * time.Millisecond)
	return protocol.TurnWorkGroup{
		ID:         id,
		SessionID:  sessionID,
		TurnID:     "turn-" + id,
		Title:      "Agent turn " + id,
		Status:     protocol.TurnStatusCompleted,
		StartedAt:  started,
		EndedAt:    &ended,
		DurationMs: 1500,
		Collapsed:  true,
		Steps: []protocol.TurnWorkStep{
			{
				ID:         "step-1",
				Kind:       "tool_call",
				Label:      "Run tests",
				Detail:     `{"command":"go test ./..."}`,
				ToolName:   "bash",
				Input:      "{\n  \"command\": \"go test ./...\"\n}",
				Output:     "ok  github.com/smile-minecraft/HoneyComb/pkg/protocol\n",
				DurationMs: 1200,
				Status:     protocol.TurnStatusCompleted,
			},
			{
				ID:         "step-2",
				Kind:       "file_change",
				Label:      "Edit a.go",
				Detail:     "+2 -1",
				FilePath:   "a.go",
				Diff:       "--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n+line\n",
				DurationMs: 50,
				Status:     protocol.TurnStatusCompleted,
			},
		},
		SubagentResults: []protocol.SubagentResultCard{
			{
				RunID:      "run-1",
				Role:       protocol.RunRoleReviewer,
				Model:      "reviewer-model",
				Title:      "Code review",
				Verdict:    protocol.VerdictApprove,
				Summary:    "Looks good",
				DurationMs: 250,
			},
		},
	}
}

func TestWorkGroupsPersistAcrossReopenAndUpsert(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opts := Options{
		IndexPath:     dir + "/sessions.db",
		TranscriptDir: dir + "/sessions",
	}
	store, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	stamp := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	if err := store.Save(ctx, 1, Record{
		Session: client.Session{ID: "session-1", ProjectID: "proj-1", Title: "Demo", CreatedAt: stamp, UpdatedAt: stamp},
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	g1 := sampleWorkGroup("grp-1", "session-1", stamp)
	g2 := sampleWorkGroup("grp-2", "session-1", stamp.Add(time.Minute))
	g2.Status = protocol.TurnStatusFailed
	g2.Collapsed = false
	g2.Steps[0].IsError = true
	g2.Steps[0].Status = protocol.TurnStatusFailed

	if err := store.AppendWorkGroup(ctx, "session-1", g1); err != nil {
		t.Fatalf("AppendWorkGroup(g1) error = %v", err)
	}
	if err := store.AppendWorkGroup(ctx, "session-1", g2); err != nil {
		t.Fatalf("AppendWorkGroup(g2) error = %v", err)
	}
	// Upserting the same ID updates in place rather than duplicating.
	g1Updated := g1
	g1Updated.Title = "Agent turn grp-1 updated"
	if err := store.AppendWorkGroup(ctx, "session-1", g1Updated); err != nil {
		t.Fatalf("AppendWorkGroup(g1Updated) error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("reopen Open() error = %v", err)
	}
	defer func() { _ = reopened.Close() }()

	snapshots, err := reopened.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions() error = %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want 1", len(snapshots))
	}
	got := snapshots[0].WorkGroups
	if len(got) != 2 {
		t.Fatalf("WorkGroups len = %d, want 2", len(got))
	}
	if got[0].ID != "grp-1" || got[0].Title != "Agent turn grp-1 updated" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[0].Steps[0].ToolName != "bash" || got[0].Steps[0].Input != g1.Steps[0].Input || got[0].Steps[0].Output != g1.Steps[0].Output {
		t.Fatalf("structured tool step lost on reopen: %+v", got[0].Steps[0])
	}
	if got[0].Steps[1].Diff != g1.Steps[1].Diff {
		t.Fatalf("diff lost on reopen: %q", got[0].Steps[1].Diff)
	}
	if len(got[0].SubagentResults) != 1 || got[0].SubagentResults[0].RunID != "run-1" {
		t.Fatalf("subagent results lost on reopen: %+v", got[0].SubagentResults)
	}
	if got[1].Status != protocol.TurnStatusFailed || !got[1].Steps[0].IsError {
		t.Fatalf("failed status/isError lost on reopen: %+v", got[1])
	}
}

func TestWorkGroupsBoundsSizeAndRepairsCorruptTail(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opts := Options{
		IndexPath:     dir + "/sessions.db",
		TranscriptDir: dir + "/sessions",
	}
	store, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	stamp := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	if err := store.Save(ctx, 1, Record{
		Session: client.Session{ID: "session-big", ProjectID: "proj-1", Title: "Big", CreatedAt: stamp, UpdatedAt: stamp},
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	huge := sampleWorkGroup("grp-big", "session-big", stamp)
	huge.Steps = nil
	for i := 0; i < 20; i++ {
		huge.Steps = append(huge.Steps, protocol.TurnWorkStep{
			ID:       "step-" + string(rune('a'+i)),
			Kind:     "tool_call",
			Label:    "Big step",
			ToolName: "bash",
			Input:    strings.Repeat("i", 30<<10),
			Output:   strings.Repeat("o", 60<<10),
			Status:   protocol.TurnStatusCompleted,
		})
	}
	if err := store.AppendWorkGroup(ctx, "session-big", huge); err != nil {
		t.Fatalf("AppendWorkGroup(huge) error = %v", err)
	}
	stored, err := store.WorkGroups(ctx, "session-big")
	if err != nil {
		t.Fatalf("WorkGroups() error = %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("WorkGroups len = %d, want 1", len(stored))
	}
	raw, err := json.Marshal(stored[0])
	if err != nil {
		t.Fatalf("marshal stored group: %v", err)
	}
	if len(raw) > MaxWorkGroupBytes {
		t.Fatalf("persisted work group bytes = %d, want <= %d", len(raw), MaxWorkGroupBytes)
	}
	if err := stored[0].Validate(); err != nil {
		t.Fatalf("bounded group failed validation: %v", err)
	}

	// Simulate a crash leaving a partial trailing JSON line.
	wgPath := store.workGroupsPath("session-big")
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	f, err := os.OpenFile(wgPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open workgroups file: %v", err)
	}
	if _, err := f.WriteString(`{"id":"partial-crash"`); err != nil {
		_ = f.Close()
		t.Fatalf("write partial line: %v", err)
	}
	_ = f.Close()

	reopened, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("reopen after partial line error = %v", err)
	}
	defer func() { _ = reopened.Close() }()
	recovered, err := reopened.WorkGroups(ctx, "session-big")
	if err != nil {
		t.Fatalf("WorkGroups() after recovery error = %v", err)
	}
	if len(recovered) != 1 || recovered[0].ID != "grp-big" {
		t.Fatalf("recovered = %+v, want [grp-big]", recovered)
	}

	// Delete removes the work groups file too.
	if err := reopened.Delete(ctx, "session-big"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := os.Stat(wgPath); !os.IsNotExist(err) {
		t.Fatalf("work groups file still exists after Delete: %v", err)
	}
}
