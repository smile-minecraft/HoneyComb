package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ErrGHUnavailable reports that the GitHub CLI is not installed, so the pull
// request panel falls back to its offline state.
var ErrGHUnavailable = errors.New("workspace: the GitHub CLI (gh) is not installed")

// PullRequest is one pull request of the panel.
type PullRequest struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	State          string    `json:"state"`
	URL            string    `json:"url"`
	HeadRefName    string    `json:"headRefName"`
	BaseRefName    string    `json:"baseRefName"`
	IsDraft        bool      `json:"isDraft"`
	ReviewDecision string    `json:"reviewDecision"`
	Additions      int       `json:"additions"`
	Deletions      int       `json:"deletions"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Author         struct {
		Login string `json:"login"`
	} `json:"author"`
}

// Runner runs one command in a directory and returns its standard output.
type Runner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// ExecRunner runs commands on the local machine.
func ExecRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		if name == "gh" {
			return nil, ErrGHUnavailable
		}
		return nil, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// prFields are the gh JSON fields the panel reads.
const prFields = "number,title,state,url,headRefName,baseRefName,isDraft,reviewDecision,additions,deletions,updatedAt,author"

// PullRequests lists the open pull requests of the repository at root
// through the local gh command, newest first.
func PullRequests(ctx context.Context, run Runner, root string, limit int) ([]PullRequest, error) {
	if run == nil {
		run = ExecRunner
	}
	if limit <= 0 {
		limit = 30
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := run(ctx, root, "gh", "pr", "list", "--state", "open", "--limit", fmt.Sprint(limit), "--json", prFields)
	if err != nil {
		return nil, err
	}
	var prs []PullRequest
	if err := json.Unmarshal(out, &prs); err != nil {
		return nil, fmt.Errorf("workspace: decode gh pr list: %w", err)
	}
	return prs, nil
}

// PRStatusLabel is the short status the panel shows for a pull request.
func PRStatusLabel(pr PullRequest) string {
	switch {
	case pr.IsDraft:
		return "Draft"
	case pr.ReviewDecision == "APPROVED":
		return "Approved"
	case pr.ReviewDecision == "CHANGES_REQUESTED":
		return "Changes requested"
	case strings.EqualFold(pr.State, "merged"):
		return "Merged"
	case strings.EqualFold(pr.State, "closed"):
		return "Closed"
	default:
		return "Open"
	}
}
