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
			Action:                  worktree.SyncActionFinish,
			Result:                  worktree.SyncResultConflicts,
			Branch:                  "feat/agent-loop",
			BaseBranch:              "main",
			Remote:                  "origin",
			ConflictFiles:           []string{"workbee/conflict.txt"},
			OutOfScopeConflictFiles: []string{"docs/guide.md"},
			ResolvedFiles:           []string{"workbee/conflict.txt"},
			UnlistedChanges:         []string{"workbee/scratch.txt"},
		}, nil
	}
	session := newSession(t, cfg)

	result, err := session.Registry().Call(context.Background(), ToolSyncBase, toolCallJSON(t, map[string]any{
		"action":        "finish",
		"commitMessage": "feat: keep work before syncing",
		"resolvedFiles": []string{"workbee/conflict.txt"},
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
	if len(seen.ResolvedFiles) != 1 || seen.ResolvedFiles[0] != "workbee/conflict.txt" {
		t.Fatalf("sync resolvedFiles = %v, want the forwarded resolution list", seen.ResolvedFiles)
	}
	if seen.WorktreePath != env.root || seen.HeadBranch != "feat/agent-loop" || seen.BaseBranch != "main" || seen.Remote != "origin" {
		t.Fatalf("sync workspace = %+v", seen)
	}
	if len(seen.ScopePaths) == 0 {
		t.Fatal("sync request lost the configured scope paths")
	}
	for _, want := range []string{"workbee/conflict.txt", "outOfScopeConflictFiles", "docs/guide.md", "resolvedFiles", "unlistedChanges", "conflictNote", "outOfScopeNote"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("result text = %q, want %q in the sync summary", result.Text, want)
		}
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
