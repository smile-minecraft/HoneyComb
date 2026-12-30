package mergetrain

import (
	"fmt"
	"reflect"
	"testing"
)

func TestPlanBatchPicksOnlyDisjointPullRequests(t *testing.T) {
	candidates := []batchCandidate{
		{Number: 1, Files: []string{"a/one.go", "a/shared.go"}},
		{Number: 2, Files: []string{"a/shared.go"}},
		{Number: 3, Files: []string{"b/three.go"}},
		{Number: 4, Files: []string{"b/three.go", "c/four.go"}},
		{Number: 5, Files: []string{"d/five.go"}},
	}

	plan := planBatch(candidates, 3)

	chosen := make([]int, 0, len(plan.Chosen))
	for _, candidate := range plan.Chosen {
		chosen = append(chosen, candidate.Number)
	}
	if want := []int{1, 3, 5}; !reflect.DeepEqual(chosen, want) {
		t.Fatalf("chosen = %v, want %v", chosen, want)
	}
	if len(plan.Violations) != 0 {
		t.Errorf("violations = %v, want none", plan.Violations)
	}
	// Overlapping and over-the-cap pull requests wait for a later round; they are
	// skipped, never rejected.
	if want := []int{2, 4}; !reflect.DeepEqual(plan.Skipped, want) {
		t.Errorf("skipped = %v, want %v", plan.Skipped, want)
	}
}

func TestPlanBatchRejectsOutOfScopePullRequests(t *testing.T) {
	candidates := []batchCandidate{
		{Number: 1, Files: []string{"pkg/a/one.go"}, ScopePaths: []string{"pkg/a/**"}},
		{Number: 2, Files: []string{"pkg/a/one.go", "secrets/key.txt"}, ScopePaths: []string{"pkg/a/**"}},
		{Number: 3, Files: []string{"pkg/b/three.go"}, ScopePaths: []string{"pkg/b/**"}},
	}

	plan := planBatch(candidates, 4)

	chosen := make([]int, 0, len(plan.Chosen))
	for _, candidate := range plan.Chosen {
		chosen = append(chosen, candidate.Number)
	}
	if want := []int{1, 3}; !reflect.DeepEqual(chosen, want) {
		t.Fatalf("chosen = %v, want %v", chosen, want)
	}
	if len(plan.Violations) != 1 {
		t.Fatalf("violations = %v, want exactly one", plan.Violations)
	}
	if plan.Violations[0].Number != 2 {
		t.Errorf("violation on #%d, want #2", plan.Violations[0].Number)
	}
	if want := []string{"secrets/key.txt"}; !reflect.DeepEqual(plan.Violations[0].Files, want) {
		t.Errorf("violation files = %v, want %v", plan.Violations[0].Files, want)
	}
	// The pull request that broke its scope is not in the batch, and it does not
	// hold back the ones behind it.
	if len(plan.Skipped) != 0 {
		t.Errorf("skipped = %v, want none", plan.Skipped)
	}
}

func TestPlanBatchHonoursTheCap(t *testing.T) {
	candidates := make([]batchCandidate, 0, 5)
	for i := 1; i <= 5; i++ {
		candidates = append(candidates, batchCandidate{Number: i, Files: []string{fmt.Sprintf("file%d", i)}})
	}
	plan := planBatch(candidates, 2)
	if len(plan.Chosen) != 2 {
		t.Fatalf("chosen %d pull requests, want the cap of 2", len(plan.Chosen))
	}
	if len(plan.Skipped) != 3 {
		t.Errorf("skipped %d pull requests, want 3 left in the queue", len(plan.Skipped))
	}
}

func TestPlanBatchWithoutADeclaredScopeGatesNothing(t *testing.T) {
	// An empty scope list means the caller declared no scope, so nothing can be
	// a violation.
	plan := planBatch([]batchCandidate{{Number: 1, Files: []string{"anything/at/all.txt"}}}, 4)
	if len(plan.Chosen) != 1 || len(plan.Violations) != 0 {
		t.Fatalf("plan = %+v, want the candidate chosen and no violation", plan)
	}
}

func TestScopeViolations(t *testing.T) {
	cases := []struct {
		name    string
		scopes  []string
		files   []string
		wantOut []string
	}{
		{
			name:   "package glob covers everything below it",
			scopes: []string{"honeycomb/internal/mergetrain/**"},
			files:  []string{"honeycomb/internal/mergetrain/train.go", "honeycomb/internal/mergetrain/sub/deep.go"},
		},
		{
			name:    "package glob does not cover a sibling",
			scopes:  []string{"honeycomb/internal/mergetrain/**"},
			files:   []string{"honeycomb/internal/gateway/device_store.go"},
			wantOut: []string{"honeycomb/internal/gateway/device_store.go"},
		},
		{
			name:   "double star in the middle",
			scopes: []string{"honeycomb/**/mergetrain/*.go"},
			files:  []string{"honeycomb/internal/mergetrain/train.go", "honeycomb/mergetrain/store.go"},
		},
		{
			name:   "double star prefix matches every Go file",
			scopes: []string{"**/*.go"},
			files:  []string{"a/b/c.go", "main.go"},
		},
		{
			name:    "double star prefix still checks the suffix",
			scopes:  []string{"**/*.go"},
			files:   []string{"a/b/c.md"},
			wantOut: []string{"a/b/c.md"},
		},
		{
			name:   "single star stays inside one directory",
			scopes: []string{"docs/*.md"},
			files:  []string{"docs/readme.md"},
		},
		{
			name:    "single star does not cross a directory",
			scopes:  []string{"docs/*.md"},
			files:   []string{"docs/deep/readme.md"},
			wantOut: []string{"docs/deep/readme.md"},
		},
		{
			name:   "exact file",
			scopes: []string{"files/p1.txt"},
			files:  []string{"files/p1.txt"},
		},
		{
			name:    "exact file does not cover a neighbour",
			scopes:  []string{"files/p1.txt"},
			files:   []string{"files/p2.txt"},
			wantOut: []string{"files/p2.txt"},
		},
		{
			name:   "trailing slash means the whole directory",
			scopes: []string{"honeycomb/internal/mergetrain/"},
			files:  []string{"honeycomb/internal/mergetrain/train.go"},
		},
		{
			name:   "several scopes are a union",
			scopes: []string{"pkg/a/**", "docs/*.md"},
			files:  []string{"pkg/a/x.go", "docs/notes.md"},
		},
		{
			name:    "one file outside every scope is enough",
			scopes:  []string{"pkg/a/**", "docs/*.md"},
			files:   []string{"pkg/a/x.go", "pkg/b/y.go"},
			wantOut: []string{"pkg/b/y.go"},
		},
		{
			name:   "no declared scope means no gate",
			scopes: nil,
			files:  []string{"anything/at/all.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scopeViolations(tc.scopes, tc.files)
			if len(got) == 0 && len(tc.wantOut) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.wantOut) {
				t.Fatalf("scopeViolations(%v, %v) = %v, want %v", tc.scopes, tc.files, got, tc.wantOut)
			}
		})
	}
}

func TestNormalizeFilesSortsAndDeduplicates(t *testing.T) {
	got := normalizeFiles([]string{"b/two.go", "./a/one.go", "b/two.go", " a/one.go ", ""})
	want := []string{"a/one.go", "b/two.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeFiles = %v, want %v", got, want)
	}
	if got := normalizeFiles(nil); got != nil {
		t.Errorf("normalizeFiles(nil) = %v, want nil", got)
	}
}

func TestCheckVerdict(t *testing.T) {
	cases := []struct {
		name     string
		checks   []Check
		required []string
		want     verdict
	}{
		{
			name:     "every required check is green",
			checks:   []Check{{Name: "build", Conclusion: "success"}, {Name: "test", Conclusion: "success"}},
			required: []string{"build", "test"},
			want:     verdictGreen,
		},
		{
			name:     "a required check failed",
			checks:   []Check{{Name: "build", Conclusion: "success"}, {Name: "test", Conclusion: "failure"}},
			required: []string{"build", "test"},
			want:     verdictFailed,
		},
		{
			name:     "a required check has not reported yet",
			checks:   []Check{{Name: "build", Conclusion: "success"}},
			required: []string{"build", "test"},
			want:     verdictPending,
		},
		{
			name:     "a check that is still running is pending",
			checks:   []Check{{Name: "build", Status: "in_progress", Conclusion: ""}},
			required: []string{"build"},
			want:     verdictPending,
		},
		{
			name:     "no required list falls back to every reported check",
			checks:   []Check{{Name: "build", Conclusion: "success"}, {Name: "lint", Conclusion: "failure"}},
			required: nil,
			want:     verdictFailed,
		},
		{
			name:     "no checks at all is never green",
			checks:   nil,
			required: nil,
			want:     verdictPending,
		},
		{
			name:     "a skipped check does not block the merge",
			checks:   []Check{{Name: "build", Conclusion: "success"}, {Name: "docs", Conclusion: "skipped"}},
			required: []string{"build", "docs"},
			want:     verdictGreen,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkVerdict(tc.checks, tc.required); got != tc.want {
				t.Fatalf("checkVerdict = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSameCommitAcceptsAbbreviations(t *testing.T) {
	full := "0123456789abcdef0123456789abcdef01234567"
	if !sameCommit(full, full) {
		t.Error("sameCommit(full, full) = false, want true")
	}
	if !sameCommit(full, full[:10]) {
		t.Error("sameCommit(full, short) = false, want true")
	}
	if sameCommit(full, "fedcba9876543210fedcba9876543210fedcba98") {
		t.Error("sameCommit(two different commits) = true, want false")
	}
	if sameCommit("", full) {
		t.Error("sameCommit(empty, full) = true, want false")
	}
}
