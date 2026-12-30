package mergetrain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// GhForgeDriver is the default ForgeDriver: it drives the gh CLI, which carries
// the operator's own credentials. The train never stores a token of its own.
type GhForgeDriver struct {
	ghPath string
	env    []string
	run    func(ctx context.Context, args ...string) (string, error)
}

// NewGhForgeDriver returns a driver that runs the gh on PATH.
//
// The environment is the process environment plus GH_PROMPT_DISABLED=1, so a
// command that would ask a question fails instead of hanging the daemon.
func NewGhForgeDriver() *GhForgeDriver {
	return &GhForgeDriver{
		ghPath: "gh",
		env:    append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0"),
	}
}

// WithGhPath returns a copy of the driver that runs another gh binary.
func (d *GhForgeDriver) WithGhPath(path string) *GhForgeDriver {
	clone := *d
	clone.ghPath = path
	return &clone
}

// WithRunner returns a copy of the driver that calls run instead of starting a
// process. Tests use it to check the parsing without touching the network.
func (d *GhForgeDriver) WithRunner(run func(ctx context.Context, args ...string) (string, error)) *GhForgeDriver {
	clone := *d
	clone.run = run
	return &clone
}

// exec runs one gh command and returns its standard output.
func (d *GhForgeDriver) exec(ctx context.Context, args ...string) (string, error) {
	if d.run != nil {
		return d.run(ctx, args...)
	}
	cmd := exec.CommandContext(ctx, d.ghPath, args...)
	cmd.Env = d.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("gh %s: %v: %s", strings.Join(args, " "), err, detail)
	}
	return stdout.String(), nil
}

// ghPullRequest is the shape of "gh pr view --json".
type ghPullRequest struct {
	Number           int    `json:"number"`
	HeadRefOid       string `json:"headRefOid"`
	HeadRefName      string `json:"headRefName"`
	BaseRefName      string `json:"baseRefName"`
	Title            string `json:"title"`
	State            string `json:"state"`
	Mergeable        string `json:"mergeable"`
	MergeStateStatus string `json:"mergeStateStatus"`
	Author           struct {
		Login string `json:"login"`
	} `json:"author"`
	MergeCommit *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
}

// PullRequest reads one pull request from the forge.
func (d *GhForgeDriver) PullRequest(ctx context.Context, repo string, number int) (ForgePR, error) {
	fields := "number,headRefOid,headRefName,baseRefName,title,author,state,mergeable,mergeStateStatus,mergeCommit"
	out, err := d.exec(ctx, "pr", "view", strconv.Itoa(number), "--repo", repo, "--json", fields)
	if err != nil {
		return ForgePR{}, err
	}
	return parseGhPullRequest(repo, number, out)
}

// parseGhPullRequest turns the gh JSON into the driver's view of a pull
// request.
func parseGhPullRequest(repo string, number int, out string) (ForgePR, error) {
	var raw ghPullRequest
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return ForgePR{}, fmt.Errorf("mergetrain: parse gh pr view output: %v", err)
	}
	if raw.Number == 0 {
		raw.Number = number
	}
	state := PRStateOpen
	switch strings.ToUpper(strings.TrimSpace(raw.State)) {
	case "MERGED":
		state = PRStateMerged
	case "CLOSED":
		state = PRStateClosed
	}
	headRef := fmt.Sprintf("refs/pull/%d/head", raw.Number)
	pr := ForgePR{
		Number:     raw.Number,
		HeadSHA:    strings.TrimSpace(raw.HeadRefOid),
		HeadRef:    headRef,
		Branch:     strings.TrimSpace(raw.HeadRefName),
		BaseBranch: strings.TrimSpace(raw.BaseRefName),
		Title:      raw.Title,
		Author:     raw.Author.Login,
		State:      state,
		Mergeable:  strings.EqualFold(strings.TrimSpace(raw.Mergeable), "MERGEABLE"),
		MergeState: strings.TrimSpace(raw.MergeStateStatus),
	}
	if raw.MergeCommit != nil {
		pr.MergeCommit = strings.TrimSpace(raw.MergeCommit.Oid)
	}
	if repo == "" {
		return ForgePR{}, fmt.Errorf("%w: no repository given for pull request #%d", ErrInvalidRequest, number)
	}
	return pr, nil
}

// ChangedFiles lists the files the pull request touches.
func (d *GhForgeDriver) ChangedFiles(ctx context.Context, repo string, number int) ([]string, error) {
	out, err := d.exec(ctx, "pr", "diff", strconv.Itoa(number), "--repo", repo, "--name-only")
	if err != nil {
		return nil, err
	}
	return parseGhChangedFiles(out), nil
}

// parseGhChangedFiles reads the one-path-per-line output of "gh pr diff
// --name-only".
func parseGhChangedFiles(out string) []string {
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			files = append(files, trimmed)
		}
	}
	return files
}

// Checks reports the check runs the forge holds for one commit.
func (d *GhForgeDriver) Checks(ctx context.Context, repo string, sha string) ([]Check, error) {
	if strings.TrimSpace(sha) == "" {
		return nil, fmt.Errorf("%w: no commit given to read checks for", ErrInvalidRequest)
	}
	out, err := d.exec(ctx, "api",
		fmt.Sprintf("repos/%s/commits/%s/check-runs", repo, sha),
		"--paginate",
		"--jq", ".check_runs[] | [.name, .status, (.conclusion // \"\")] | @tsv",
	)
	if err != nil {
		return nil, err
	}
	return parseGhChecks(out), nil
}

// parseGhChecks reads the tab separated name, status, conclusion lines.
func parseGhChecks(out string) []Check {
	var checks []Check
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		check := Check{Name: strings.TrimSpace(parts[0])}
		if len(parts) > 1 {
			check.Status = strings.TrimSpace(parts[1])
		}
		if len(parts) > 2 {
			check.Conclusion = strings.TrimSpace(parts[2])
		}
		if check.Name == "" {
			continue
		}
		checks = append(checks, check)
	}
	return checks
}

// Merge asks the forge to merge the pull request, but only if its head is still
// headSHA. The forge checks that condition itself, so a pull request that moved
// between the check read and the merge is never merged.
func (d *GhForgeDriver) Merge(ctx context.Context, repo string, number int, headSHA string, method string) (ForgeMergeResult, error) {
	if strings.TrimSpace(headSHA) == "" {
		return ForgeMergeResult{}, fmt.Errorf("%w: pull request #%d has no expected head to merge", ErrInvalidRequest, number)
	}
	if strings.TrimSpace(method) == "" {
		method = "squash"
	}
	out, err := d.exec(ctx, "api", "--method", "PUT",
		fmt.Sprintf("repos/%s/pulls/%d/merge", repo, number),
		"-f", "sha="+headSHA,
		"-f", "merge_method="+method,
	)
	if err != nil {
		return classifyGhMergeError(err), nil
	}
	return parseGhMergeResult(out), nil
}

// parseGhMergeResult reads the response of the merge endpoint.
func parseGhMergeResult(out string) ForgeMergeResult {
	var raw struct {
		SHA     string `json:"sha"`
		Merged  bool   `json:"merged"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return ForgeMergeResult{Merged: false, Message: strings.TrimSpace(out)}
	}
	result := ForgeMergeResult{Merged: raw.Merged, MergeCommit: strings.TrimSpace(raw.SHA), Message: raw.Message}
	if !result.Merged && strings.Contains(strings.ToLower(raw.Message), "head branch was modified") {
		result.HeadMoved = true
	}
	if !result.Merged && strings.Contains(strings.ToLower(raw.Message), "not mergeable") {
		result.Conflict = true
	}
	return result
}

// classifyGhMergeError turns a failed merge call into the outcome the train
// reasons about. The forge reports a moved head and an unmergeable pull request
// with different messages, and the train treats them differently: one is stale,
// the other is a real conflict.
func classifyGhMergeError(err error) ForgeMergeResult {
	message := err.Error()
	lowered := strings.ToLower(message)
	switch {
	case strings.Contains(lowered, "head branch was modified"), strings.Contains(lowered, "head sha"):
		return ForgeMergeResult{Merged: false, HeadMoved: true, Message: message}
	case strings.Contains(lowered, "not mergeable"), strings.Contains(lowered, "merge conflict"),
		strings.Contains(lowered, "method not allowed"), strings.Contains(lowered, "cannot be merged"):
		return ForgeMergeResult{Merged: false, Conflict: true, Message: message}
	}
	return ForgeMergeResult{Merged: false, Message: message}
}
