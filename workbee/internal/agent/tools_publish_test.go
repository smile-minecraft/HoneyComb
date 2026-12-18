package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// publishingSession builds a worker session whose publishPr is served by a fake.
func publishingSession(t *testing.T, env *testEnv, publish PublishFunc) *Session {
	t.Helper()
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.Publish = publish
	return newSession(t, cfg)
}

func TestPublishPrRecordsThePullRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	var seen worktree.PublishRequest
	session := publishingSession(t, env, func(_ context.Context, req worktree.PublishRequest) (*worktree.PublishResult, error) {
		seen = req
		return &worktree.PublishResult{
			Branch:      req.HeadBranch,
			BaseBranch:  req.BaseBranch,
			Remote:      req.Remote,
			CommitSHA:   "deadbeef",
			Pushed:      true,
			StagedFiles: []string{"src/feature.go"},
			Action:      worktree.ActionCreated,
			PR:          &worktree.PR{Number: 12, URL: "https://example.test/pr/12", Branch: req.HeadBranch, BaseBranch: req.BaseBranch},
		}, nil
	})

	result, err := session.Registry().Call(context.Background(), ToolPublishPR, toolCallJSON(t, map[string]any{
		"commitMessage": "feat: add the feature",
		"title":         "Add the feature",
		"body":          "Adds the feature module.",
		"draft":         true,
		"files":         []string{"src/feature.go"},
	}))
	if err != nil {
		t.Fatalf("publishPr error = %v", err)
	}
	if result.IsError {
		t.Fatalf("publishPr failed: %s", result.Text)
	}
	if seen.CommitMessage != "feat: add the feature" || seen.PRTitle != "Add the feature" || seen.PRBody != "Adds the feature module." {
		t.Fatalf("publish request = %+v", seen)
	}
	if !seen.Draft {
		t.Fatal("the draft flag was not forwarded")
	}
	if len(seen.Files) != 1 || seen.Files[0] != "src/feature.go" {
		t.Fatalf("publish files = %v", seen.Files)
	}
	if seen.WorktreePath != env.root || seen.HeadBranch != "feat/agent-loop" || seen.BaseBranch != "main" {
		t.Fatalf("publish workspace = %+v", seen)
	}
	if !strings.Contains(result.Text, "https://example.test/pr/12") {
		t.Fatalf("result text = %q, want the pull request URL", result.Text)
	}
	if len(session.PullRequests()) != 1 {
		t.Fatalf("PullRequests = %+v, want one entry", session.PullRequests())
	}
	if got := session.PullRequests()[0]; got.Number != 12 || got.CommitSHA != "deadbeef" || got.Action != worktree.ActionCreated {
		t.Fatalf("recorded pull request = %+v", got)
	}
	if got := session.Telemetry().CompletedCommit; got != "deadbeef" {
		t.Fatalf("telemetry completed commit = %q", got)
	}
}

func TestPublishPrValidatesItsArguments(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	called := false
	session := publishingSession(t, env, func(context.Context, worktree.PublishRequest) (*worktree.PublishResult, error) {
		called = true
		return nil, nil
	})

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{name: "missing commit message", args: map[string]any{"title": "Add"}, want: "commitMessage is required"},
		{name: "missing title", args: map[string]any{"commitMessage": "feat: add"}, want: "title is required"},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			result, err := session.Registry().Call(context.Background(), ToolPublishPR, toolCallJSON(t, testCase.args))
			if err != nil {
				t.Fatalf("publishPr error = %v, want a tool level failure", err)
			}
			if !result.IsError || !strings.Contains(result.Text, testCase.want) {
				t.Fatalf("result = %+v, want %q", result, testCase.want)
			}
		})
	}
	if called {
		t.Fatal("an invalid publish request still reached the publish function")
	}
	if len(session.PullRequests()) != 0 {
		t.Fatalf("PullRequests = %+v, want none", session.PullRequests())
	}
}

func TestPublishPrFailureBecomesAToolError(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := publishingSession(t, env, func(context.Context, worktree.PublishRequest) (*worktree.PublishResult, error) {
		return nil, errors.New("remote rejected the push")
	})

	result, err := session.Registry().Call(context.Background(), ToolPublishPR, toolCallJSON(t, map[string]any{
		"commitMessage": "feat: add",
		"title":         "Add",
	}))
	if err != nil {
		t.Fatalf("publishPr error = %v, want the failure as a tool result", err)
	}
	if !result.IsError || !strings.Contains(result.Text, "remote rejected the push") {
		t.Fatalf("result = %+v, want the publish failure text", result)
	}
	if len(session.PullRequests()) != 0 {
		t.Fatalf("PullRequests = %+v, want none after a failure", session.PullRequests())
	}
}

func TestPublishPrRequiresAHeadBranch(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.HeadBranch = " "
	session := newSession(t, cfg)

	result, err := session.Registry().Call(context.Background(), ToolPublishPR, toolCallJSON(t, map[string]any{
		"commitMessage": "feat: add",
		"title":         "Add",
	}))
	if err != nil {
		t.Fatalf("publishPr error = %v", err)
	}
	if !result.IsError || !strings.Contains(result.Text, "head branch") {
		t.Fatalf("result = %+v, want a head branch failure", result)
	}
}

func TestPublishPrIsUnavailableToTheReviewer(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient())
	cfg.Publish = func(context.Context, worktree.PublishRequest) (*worktree.PublishResult, error) {
		t.Fatal("the reviewer session reached the publish function")
		return nil, nil
	}
	session := newSession(t, cfg)

	if _, registered := session.Registry().Tool(ToolPublishPR); registered {
		t.Fatal("the reviewer registry exposes publishPr")
	}
	_, err := session.Registry().Call(context.Background(), ToolPublishPR, toolCallJSON(t, map[string]any{
		"commitMessage": "feat: add",
		"title":         "Add",
	}))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("publishPr error = %v, want ErrPolicyDenied", err)
	}

	// The handler keeps the same rule, so a registry mistake cannot publish.
	_, err = session.toolPublishPR(context.Background(), Call{
		Name: ToolPublishPR,
		Args: toolCallJSON(t, map[string]any{"commitMessage": "feat: add", "title": "Add"}),
	})
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("toolPublishPR error = %v, want ErrPolicyDenied", err)
	}
	if len(session.PullRequests()) != 0 {
		t.Fatalf("PullRequests = %+v, want none for a reviewer", session.PullRequests())
	}
}
