package mergetrain

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeGh is a stand-in for the gh CLI: it records the arguments it was called
// with and answers with canned output, so the driver can be checked without a
// network or a token.
type fakeGh struct {
	calls   [][]string
	outputs []string
	errs    []error
}

func (f *fakeGh) run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	index := len(f.calls) - 1
	var out string
	if index < len(f.outputs) {
		out = f.outputs[index]
	}
	var err error
	if index < len(f.errs) {
		err = f.errs[index]
	}
	return out, err
}

func (f *fakeGh) lastCall() []string {
	if len(f.calls) == 0 {
		return nil
	}
	return f.calls[len(f.calls)-1]
}

func TestGhDriverReadsAPullRequest(t *testing.T) {
	gh := &fakeGh{outputs: []string{`{
		"number": 42,
		"headRefOid": "0123456789abcdef0123456789abcdef01234567",
		"headRefName": "feat/train",
		"baseRefName": "main",
		"title": "Add the merge train",
		"author": {"login": "lead-a"},
		"state": "OPEN",
		"mergeable": "MERGEABLE",
		"mergeStateStatus": "CLEAN",
		"mergeCommit": null
	}`}}
	driver := NewGhForgeDriver().WithRunner(gh.run)

	pr, err := driver.PullRequest(context.Background(), "honeycomb/honeycomb", 42)
	if err != nil {
		t.Fatalf("PullRequest: %v", err)
	}
	if pr.Number != 42 {
		t.Errorf("number = %d, want 42", pr.Number)
	}
	if pr.HeadSHA != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("head = %s, want the head ref oid", pr.HeadSHA)
	}
	if pr.HeadRef != "refs/pull/42/head" {
		t.Errorf("head ref = %q, want the pull request ref", pr.HeadRef)
	}
	if pr.Branch != "feat/train" || pr.BaseBranch != "main" {
		t.Errorf("branches = %q -> %q, want feat/train -> main", pr.Branch, pr.BaseBranch)
	}
	if pr.Author != "lead-a" || pr.Title != "Add the merge train" {
		t.Errorf("author/title = %q/%q, want lead-a/Add the merge train", pr.Author, pr.Title)
	}
	if pr.State != PRStateOpen || !pr.Mergeable {
		t.Errorf("state = %q mergeable = %v, want open and mergeable", pr.State, pr.Mergeable)
	}
	call := strings.Join(gh.lastCall(), " ")
	if !strings.Contains(call, "pr view 42") || !strings.Contains(call, "--repo honeycomb/honeycomb") {
		t.Errorf("gh was called as %q, want pr view for the repository", call)
	}
}

func TestGhDriverReadsAMergedPullRequest(t *testing.T) {
	pr, err := parseGhPullRequest("honeycomb/honeycomb", 7, `{
		"number": 7,
		"headRefOid": "fedcba9876543210fedcba9876543210fedcba98",
		"state": "MERGED",
		"mergeable": "UNKNOWN",
		"mergeCommit": {"oid": "1111111111111111111111111111111111111111"}
	}`)
	if err != nil {
		t.Fatalf("parseGhPullRequest: %v", err)
	}
	if pr.State != PRStateMerged {
		t.Errorf("state = %q, want %q", pr.State, PRStateMerged)
	}
	if pr.MergeCommit != "1111111111111111111111111111111111111111" {
		t.Errorf("merge commit = %q, want the oid the forge reported", pr.MergeCommit)
	}
	if pr.Mergeable {
		t.Error("mergeable = true for a merged pull request, want false")
	}
}

func TestGhDriverReadsChecks(t *testing.T) {
	gh := &fakeGh{outputs: []string{"build\tcompleted\tsuccess\ntest\tcompleted\tfailure\nlint\tin_progress\t\n"}}
	driver := NewGhForgeDriver().WithRunner(gh.run)

	checks, err := driver.Checks(context.Background(), "honeycomb/honeycomb", "0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatalf("Checks: %v", err)
	}
	if len(checks) != 3 {
		t.Fatalf("checks = %+v, want 3", checks)
	}
	if checks[0].Name != "build" || checks[0].Conclusion != CheckSuccess {
		t.Errorf("first check = %+v, want build/success", checks[0])
	}
	if checks[1].Name != "test" || checks[1].Conclusion != "failure" {
		t.Errorf("second check = %+v, want test/failure", checks[1])
	}
	if checks[2].Name != "lint" || checks[2].Status != "in_progress" || checks[2].Conclusion != "" {
		t.Errorf("third check = %+v, want lint/in_progress with no conclusion", checks[2])
	}
	call := strings.Join(gh.lastCall(), " ")
	if !strings.Contains(call, "repos/honeycomb/honeycomb/commits/0123456789abcdef0123456789abcdef01234567/check-runs") {
		t.Errorf("gh was called as %q, want the check runs of the commit", call)
	}
}

func TestGhDriverReadsChangedFiles(t *testing.T) {
	gh := &fakeGh{outputs: []string{"honeycomb/internal/mergetrain/train.go\nhoneycomb/internal/mergetrain/batch.go\n\n"}}
	driver := NewGhForgeDriver().WithRunner(gh.run)

	files, err := driver.ChangedFiles(context.Background(), "honeycomb/honeycomb", 9)
	if err != nil {
		t.Fatalf("ChangedFiles: %v", err)
	}
	if want := []string{"honeycomb/internal/mergetrain/train.go", "honeycomb/internal/mergetrain/batch.go"}; len(files) != len(want) || files[0] != want[0] || files[1] != want[1] {
		t.Fatalf("files = %v, want %v", files, want)
	}
}

func TestGhDriverMergesWithTheExpectedHead(t *testing.T) {
	gh := &fakeGh{outputs: []string{`{"sha":"2222222222222222222222222222222222222222","merged":true,"message":"Pull Request successfully merged"}`}}
	driver := NewGhForgeDriver().WithRunner(gh.run)

	result, err := driver.Merge(context.Background(), "honeycomb/honeycomb", 12, "0123456789abcdef0123456789abcdef01234567", "squash")
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if !result.Merged || result.MergeCommit != "2222222222222222222222222222222222222222" {
		t.Fatalf("result = %+v, want a merged result with its commit", result)
	}
	call := strings.Join(gh.lastCall(), " ")
	if !strings.Contains(call, "sha=0123456789abcdef0123456789abcdef01234567") {
		t.Errorf("gh was called as %q, want the expected head sent with the merge", call)
	}
	if !strings.Contains(call, "merge_method=squash") {
		t.Errorf("gh was called as %q, want the merge method sent with the merge", call)
	}
}

func TestGhDriverRefusesToMergeWithoutAnExpectedHead(t *testing.T) {
	driver := NewGhForgeDriver().WithRunner((&fakeGh{}).run)
	if _, err := driver.Merge(context.Background(), "honeycomb/honeycomb", 12, "", "squash"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Merge = %v, want an ErrInvalidRequest", err)
	}
}

func TestGhDriverClassifiesMergeFailures(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantMoved  bool
		wantClash  bool
		wantMerged bool
	}{
		{
			name:      "the head moved",
			err:       errors.New("gh api: exit status 1: gh: Head branch was modified. Review and try the merge again. (HTTP 409)"),
			wantMoved: true,
		},
		{
			name:      "the pull request does not merge",
			err:       errors.New("gh api: exit status 1: gh: Pull Request is not mergeable (HTTP 405)"),
			wantClash: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			driver := NewGhForgeDriver().WithRunner((&fakeGh{errs: []error{tc.err}}).run)
			result, err := driver.Merge(context.Background(), "honeycomb/honeycomb", 12, "0123456789abcdef0123456789abcdef01234567", "squash")
			if err != nil {
				t.Fatalf("Merge returned an error %v, want the failure classified into the result", err)
			}
			if result.Merged != tc.wantMerged {
				t.Errorf("merged = %v, want %v", result.Merged, tc.wantMerged)
			}
			if result.HeadMoved != tc.wantMoved {
				t.Errorf("headMoved = %v, want %v", result.HeadMoved, tc.wantMoved)
			}
			if result.Conflict != tc.wantClash {
				t.Errorf("conflict = %v, want %v", result.Conflict, tc.wantClash)
			}
		})
	}
}

func TestParseGhMergeResultReadsAnUnmergedAnswer(t *testing.T) {
	result := parseGhMergeResult(`{"merged":false,"message":"Head branch was modified. Review and try the merge again."}`)
	if result.Merged {
		t.Fatal("merged = true, want false")
	}
	if !result.HeadMoved {
		t.Errorf("result = %+v, want the moved head recognised", result)
	}
}
