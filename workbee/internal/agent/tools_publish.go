package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// publishSchema describes the publishPr arguments.
var publishSchema = json.RawMessage(`{"type":"object","properties":{"commitMessage":{"type":"string","description":"English Conventional Commit message describing the change."},"title":{"type":"string","description":"English pull request title."},"body":{"type":"string","description":"English pull request body."},"draft":{"type":"boolean","description":"Open the pull request as a draft."},"files":{"type":"array","description":"Extra changed paths to publish. The worktree status is always scanned.","items":{"type":"string"}}},"required":["commitMessage","title"]}`)

// toolPublishPR implements the publishPr tool. It commits the scoped change,
// pushes the head branch and opens or updates the pull request. It never
// merges: the worktree.PRClient interface offers no merge or approve call.
func (s *Session) toolPublishPR(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	// Defence in depth: the reviewer role never publishes, even if a handler
	// were somehow registered for it.
	if s.cfg.Role != protocol.RoleWorker {
		return Result{}, &PolicyDenyError{Tool: ToolPublishPR, Reason: "only the worker role may publish a pull request"}
	}
	var args struct {
		CommitMessage string   `json:"commitMessage"`
		Title         string   `json:"title"`
		Body          string   `json:"body"`
		Draft         bool     `json:"draft"`
		Files         []string `json:"files"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(args.CommitMessage) == "" {
		return Result{Text: "publishPr failed: commitMessage is required", IsError: true}, nil
	}
	if strings.TrimSpace(args.Title) == "" {
		return Result{Text: "publishPr failed: title is required", IsError: true}, nil
	}
	if strings.TrimSpace(s.cfg.HeadBranch) == "" {
		return Result{Text: "publishPr failed: the session has no head branch to push", IsError: true}, nil
	}

	request := worktree.PublishRequest{
		RepoRoot:      s.cfg.RepoRoot,
		WorktreePath:  s.cfg.WorktreePath,
		Remote:        s.cfg.Remote,
		BaseBranch:    s.cfg.BaseBranch,
		HeadBranch:    s.cfg.HeadBranch,
		ScopePaths:    append([]string(nil), s.cfg.ScopePaths...),
		CommitMessage: args.CommitMessage,
		PRTitle:       args.Title,
		PRBody:        args.Body,
		Draft:         args.Draft,
		Files:         args.Files,
		Client:        s.cfg.PRClient,
		Git:           s.cfg.Git,
	}
	publish := s.cfg.Publish
	if publish == nil {
		publish = worktree.PublishPR
	}
	outcome, err := publish(ctx, request)
	if err != nil {
		return Result{Text: "publishPr failed: " + err.Error(), IsError: true}, nil
	}
	if outcome == nil {
		return Result{Text: "publishPr failed: no publish result was returned", IsError: true}, nil
	}

	record := PullRequestResult{
		Branch:     outcome.Branch,
		BaseBranch: outcome.BaseBranch,
		CommitSHA:  outcome.CommitSHA,
		Action:     outcome.Action,
	}
	if outcome.PR != nil {
		record.URL = outcome.PR.URL
		record.Number = outcome.PR.Number
	}
	s.mu.Lock()
	s.pullRequests = append(s.pullRequests, record)
	if outcome.CommitSHA != "" {
		s.completedCommit = outcome.CommitSHA
	}
	s.mu.Unlock()

	summary := map[string]any{
		"branch":      record.Branch,
		"baseBranch":  record.BaseBranch,
		"commit":      record.CommitSHA,
		"pushed":      outcome.Pushed,
		"action":      record.Action,
		"url":         record.URL,
		"number":      record.Number,
		"stagedFiles": outcome.StagedFiles,
	}
	encoded, encodeErr := json.MarshalIndent(summary, "", "  ")
	if encodeErr != nil {
		return Result{}, fmt.Errorf("agent: encode publish summary: %w", encodeErr)
	}
	return Result{
		Text:          "publish result:\n" + string(encoded),
		ModifiedFiles: outcome.StagedFiles,
	}, nil
}
