package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

func TestSyncBaseToolForwardsTheRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	var seen worktree.SyncBaseRequest
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.SyncBase = func(_ context.Context, req worktree.SyncBaseRequest) (*worktree.SyncBaseResult, error) {
		seen = req
		return &worktree.SyncBaseResult{
			Action:        worktree.SyncActionFinish,
			Result:        worktree.SyncResultConflicts,
			Branch:        "feat/agent-loop",
			BaseBranch:    "main",
			Remote:        "origin",
			ConflictFiles: []string{"workbee/conflict.txt"},
		}, nil
	}
	session := newSession(t, cfg)

	result, err := session.Registry().Call(context.Background(), ToolSyncBase, toolCallJSON(t, map[string]any{
		"action":        "finish",
		"commitMessage": "feat: keep work before syncing",
		"allowFiles":    []map[string]string{{"path": "workbee/data.bin", "reason": "fixture needed by tests"}},
	}))
	if err != nil {
		t.Fatalf("syncBase error = %v", err)
	}
	if result.IsError {
		t.Fatalf("syncBase failed: %s", result.Text)
	}
	if seen.Action != "finish" || seen.CommitMessage != "feat: keep work before syncing" {
		t.Fatalf("sync request = %+v", seen)
	}
	if len(seen.AllowFiles) != 1 || seen.AllowFiles[0].Path != "workbee/data.bin" || seen.AllowFiles[0].Reason == "" {
		t.Fatalf("sync allowFiles = %+v", seen.AllowFiles)
	}
	if seen.WorktreePath != env.root || seen.HeadBranch != "feat/agent-loop" || seen.BaseBranch != "main" || seen.Remote != "origin" {
		t.Fatalf("sync workspace = %+v", seen)
	}
	if len(seen.ScopePaths) == 0 {
		t.Fatal("sync request lost the configured scope paths")
	}
	if !strings.Contains(result.Text, "workbee/conflict.txt") {
		t.Fatalf("result text = %q, want the conflict file list", result.Text)
	}
}

func TestSyncBaseToolIsUnavailableToTheReviewer(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient())
	cfg.SyncBase = func(context.Context, worktree.SyncBaseRequest) (*worktree.SyncBaseResult, error) {
		t.Fatal("the reviewer session reached the syncBase function")
		return nil, nil
	}
	session := newSession(t, cfg)

	if _, registered := session.Registry().Tool(ToolSyncBase); registered {
		t.Fatal("the reviewer registry exposes syncBase")
	}
	_, err := session.Registry().Call(context.Background(), ToolSyncBase, toolCallJSON(t, map[string]any{"action": "merge"}))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("syncBase error = %v, want ErrPolicyDenied", err)
	}
	_, err = session.toolSyncBase(context.Background(), Call{
		Name: ToolSyncBase,
		Args: toolCallJSON(t, map[string]any{"action": "merge"}),
	})
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("toolSyncBase error = %v, want ErrPolicyDenied", err)
	}
}
