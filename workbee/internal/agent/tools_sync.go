package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// SyncBaseFunc runs the syncBase tool. Nil uses worktree.SyncBase.
type SyncBaseFunc func(ctx context.Context, req worktree.SyncBaseRequest) (*worktree.SyncBaseResult, error)

// syncBaseSchema describes the syncBase arguments.
var syncBaseSchema = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["merge","finish","abort"],"description":"merge fetches and merges the base branch (default), finish completes a conflicted merge after resolving it, abort runs git merge --abort to return to the pre-merge state."},"commitMessage":{"type":"string","description":"Required when the worktree has uncommitted changes: the changes pass the publish checks and are committed before the merge."},"resolvedFiles":{"type":"array","items":{"type":"string"},"description":"finish only: every conflicted path you resolved on disk, after editing the files. It must list all conflicted paths; SyncBase stages them itself, since you cannot run git add. Other worktree changes stay out of the merge commit. Modify/delete and binary conflicts have no conflict markers and count as resolved only when listed here."},"allowFiles":{"type":"array","description":"Waive the new file artifact, size and binary checks for specific paths in the dirty commit.","items":{"type":"object","properties":{"path":{"type":"string","description":"Repository relative path to allow."},"reason":{"type":"string","description":"Why the file must be committed."}},"required":["path","reason"]}}},"required":[]}`)

// toolSyncBase implements the syncBase tool. It merges the remote base branch
// into the current branch with git merge and never stashes, rebases, resets or
// force pushes.
func (s *Session) toolSyncBase(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	// Defence in depth: the reviewer role never changes repository state.
	if s.cfg.Role != protocol.RoleWorker {
		return Result{}, &PolicyDenyError{Tool: ToolSyncBase, Reason: "only the worker role may sync the base branch"}
	}
	var args struct {
		Action        string                 `json:"action"`
		CommitMessage string                 `json:"commitMessage"`
		ResolvedFiles []string               `json:"resolvedFiles"`
		AllowFiles    []worktree.AllowedFile `json:"allowFiles"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	sync := s.cfg.SyncBase
	if sync == nil {
		sync = worktree.SyncBase
	}
	outcome, err := sync(ctx, worktree.SyncBaseRequest{
		RepoRoot:      s.cfg.RepoRoot,
		WorktreePath:  s.cfg.WorktreePath,
		Remote:        s.cfg.Remote,
		BaseBranch:    s.cfg.BaseBranch,
		HeadBranch:    s.cfg.HeadBranch,
		ScopePaths:    append([]string(nil), s.cfg.ScopePaths...),
		CommitMessage: args.CommitMessage,
		ResolvedFiles: args.ResolvedFiles,
		AllowFiles:    args.AllowFiles,
		Action:        args.Action,
		Git:           s.cfg.Git,
	})
	if err != nil {
		return Result{Text: "syncBase failed: " + err.Error(), IsError: true}, nil
	}
	if outcome == nil {
		return Result{Text: "syncBase failed: no sync result was returned", IsError: true}, nil
	}
	conflicts := stringList(outcome.ConflictFiles)
	outOfScope := stringList(outcome.OutOfScopeConflictFiles)
	staged := stringList(outcome.StagedFiles)
	resolved := stringList(outcome.ResolvedFiles)
	unlisted := stringList(outcome.UnlistedChanges)
	summary := map[string]any{
		"action":                  outcome.Action,
		"result":                  outcome.Result,
		"branch":                  outcome.Branch,
		"baseBranch":              outcome.BaseBranch,
		"remote":                  outcome.Remote,
		"commit":                  outcome.CommitSHA,
		"commitCreated":           outcome.CommitCreated,
		"merged":                  outcome.Merged,
		"stagedFiles":             staged,
		"conflictFiles":           conflicts,
		"outOfScopeConflictFiles": outOfScope,
		"resolvedFiles":           resolved,
		"unlistedChanges":         unlisted,
	}
	if len(outOfScope) > 0 {
		summary["outOfScopeNote"] = "conflicted files outside scopePaths cannot be edited by the worker; only action abort and a handoff report are possible"
	}
	if outcome.Result == worktree.SyncResultConflicts {
		summary["conflictNote"] = "resolve every conflicted file inside scopePaths, then call syncBase with action finish and resolvedFiles listing every conflicted path; use action abort for conflicts outside scopePaths"
	}
	encoded, encodeErr := json.MarshalIndent(summary, "", "  ")
	if encodeErr != nil {
		return Result{}, fmt.Errorf("agent: encode syncBase summary: %w", encodeErr)
	}
	return Result{
		Text:          "syncBase result:\n" + string(encoded),
		ModifiedFiles: outcome.StagedFiles,
	}, nil
}

// stringList returns a non nil copy so JSON renders [] instead of null.
func stringList(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
