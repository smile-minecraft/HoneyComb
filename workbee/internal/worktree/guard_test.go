package worktree

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// publishRequestBranch is the feature branch the publish tests commit on.
const publishRequestBranch = "feat/publish-guard"

// publishRequestFor builds a publish request that passes every guardrail.
func publishRequestFor(repo testRepo) PublishRequest {
	return PublishRequest{
		RepoRoot:      repo.work,
		WorktreePath:  repo.work,
		Remote:        "origin",
		BaseBranch:    "main",
		HeadBranch:    publishRequestBranch,
		ScopePaths:    []string{"workbee/**"},
		CommitMessage: "feat(workbee): add warm worktree pool",
		PRTitle:       "feat: add warm worktree pool",
		PRBody:        "Adds a warm linked worktree pool with guarded publishing.",
		Git:           repo.git,
	}
}

// newGuardRepo prepares a repository with one in-scope change on a feature
// branch together with a request that should pass every guardrail.
func newGuardRepo(t *testing.T) (testRepo, PublishRequest) {
	t.Helper()
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")
	return repo, publishRequestFor(repo)
}

// sampleWorkID builds an internal work identifier at runtime so the literal
// never appears in the repository.
func sampleWorkID() string {
	return fmt.Sprintf("work-%s-%s-%s-%s-%s", "1a2b3c4d", "5e6f", "7a8b", "9c0d", "1e2f3a4b5c6d")
}

// sampleSessionID builds an internal session identifier at runtime.
func sampleSessionID() string { return "sess_" + strings.Repeat("a1b2c3d4", 4) }

// samplePlanID builds an internal plan identifier at runtime.
func samplePlanID() string { return "plan-" + "1a2b3c4d" }

// violationHasCode reports whether the violations contain code.
func violationHasCode(violations []GuardViolation, code string) bool {
	for _, violation := range violations {
		if violation.Code == code {
			return true
		}
	}
	return false
}

// guardCodes extracts the violation codes of a guard error.
func guardCodes(t *testing.T, err error) []string {
	t.Helper()
	if err == nil {
		return nil
	}
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("error %v is not a *GuardError", err)
	}
	return guardErr.Codes()
}

func TestGuardPatternsCompile(t *testing.T) {
	groups := map[string][]string{
		"ai brand":      aiBrandPatternSources,
		"ai contextual": aiContextualPatternSources,
		"internal id":   internalIDPatternSources,
	}
	for name, sources := range groups {
		if len(sources) == 0 {
			t.Errorf("%s pattern group is empty", name)
			continue
		}
		for _, pattern := range sources {
			if _, err := regexp.Compile(pattern); err != nil {
				t.Errorf("%s pattern %q does not compile: %v", name, pattern, err)
			}
		}
	}
	if got, want := len(aiAttributionPatterns), len(aiBrandPatternSources)+len(aiContextualPatternSources); got != want {
		t.Errorf("compiled ai attribution patterns = %d, want %d", got, want)
	}
	if got, want := len(internalIDPatterns), len(internalIDPatternSources); got != want {
		t.Errorf("compiled internal identifier patterns = %d, want %d", got, want)
	}
}

func TestValidatePublishRequestAllowsValidRequest(t *testing.T) {
	_, req := newGuardRepo(t)
	if err := ValidatePublishRequest(context.Background(), req); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
}

func TestValidatePublishRequestRejectsProtectedBranches(t *testing.T) {
	_, req := newGuardRepo(t)
	cases := []struct {
		branch    string
		protected bool
	}{
		{"main", true},
		{"master", true},
		{"MAIN", true},
		{"Master", true},
		{" refs/heads/main ", true},
		{"refs/heads/master", true},
		{"refs/heads/Main", true},
		{"feat/main-fix", false},
		{"mainline", false},
		{"refs/heads/feat/master-pool", false},
		{"release/1.0", false},
	}
	for _, tc := range cases {
		t.Run(tc.branch, func(t *testing.T) {
			candidate := req
			candidate.HeadBranch = tc.branch
			codes := guardCodes(t, ValidatePublishRequest(context.Background(), candidate))
			got := containsString(codes, CodeProtectedBranch)
			if got != tc.protected {
				t.Errorf("branch %q protected = %v, want %v (codes %v)", tc.branch, got, tc.protected, codes)
			}
		})
	}
}

func TestValidatePublishRequestRejectsEmptyBranch(t *testing.T) {
	_, req := newGuardRepo(t)
	req.HeadBranch = "  "
	codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
	if !containsString(codes, CodeEmptyField) {
		t.Errorf("codes = %v, want %s", codes, CodeEmptyField)
	}
}

func TestValidatePublishRequestRejectsBaseBranchConflict(t *testing.T) {
	_, req := newGuardRepo(t)
	req.HeadBranch = "release/1.0"
	req.BaseBranch = "release/1.0"
	codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
	if !containsString(codes, CodeBaseBranchConflict) {
		t.Errorf("codes = %v, want %s", codes, CodeBaseBranchConflict)
	}
}

func TestValidatePublishRequestRejectsForbiddenFiles(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"internal documents", ".project-doc/design.md"},
		{"nested internal documents", "workbee/.project-doc/design.md"},
		{"smilework state", ".smilework/state.json"},
		{"ultrawork state", ".ultrawork/session.json"},
		{"workbee pool directory", ".workbee/worktrees/standby-0/file.go"},
		{"honeycomb cache", ".honeycomb/cache.json"},
		{"env file", ".env"},
		{"nested env file", "config/.env"},
		{"env local", ".env.local"},
		{"env production", ".env.production"},
		{"sqlite database", "data/app.db"},
		{"sqlite wal", "data/app.db-wal"},
		{"sqlite shm", "data/app.db-shm"},
		{"sqlite file", "data/app.sqlite"},
		{"sqlite3 file", "data/app.sqlite3"},
		{"private key pem", "certs/server.pem"},
		{"private key", "certs/server.key"},
		{"log file", "logs/server.log"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, req := newGuardRepo(t)
			req.ScopePaths = []string{"**"}
			writeFile(t, filepath.Join(repo.work, filepath.FromSlash(tc.path)), "secret\n")
			codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
			if !containsString(codes, CodeForbiddenFile) {
				t.Errorf("path %q codes = %v, want %s", tc.path, codes, CodeForbiddenFile)
			}
		})
	}
}

func TestValidatePublishRequestAllowsEnvExample(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"**"}
	writeFile(t, filepath.Join(repo.work, ".env.example"), "API_URL=http://localhost\n")
	if err := ValidatePublishRequest(context.Background(), req); err != nil {
		t.Fatalf(".env.example rejected: %v", err)
	}
}

func TestValidatePublishRequestRejectsOutOfScopeFiles(t *testing.T) {
	repo, req := newGuardRepo(t)
	writeFile(t, filepath.Join(repo.work, "hivework", "cmd", "main.go"), "package main\n")
	codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
	if !containsString(codes, CodeOutOfScope) {
		t.Errorf("codes = %v, want %s", codes, CodeOutOfScope)
	}
}

func TestValidatePublishRequestRequiresScope(t *testing.T) {
	_, req := newGuardRepo(t)
	req.ScopePaths = nil
	codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
	if !containsString(codes, CodeMissingScope) {
		t.Errorf("codes = %v, want %s", codes, CodeMissingScope)
	}
}

func TestValidatePublishRequestRequiresChanges(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	req := publishRequestFor(repo)
	codes := guardCodes(t, ValidatePublishRequest(context.Background(), req))
	if !containsString(codes, CodeNoChanges) {
		t.Errorf("codes = %v, want %s", codes, CodeNoChanges)
	}
}

func TestValidatePublishRequestReportsEveryViolation(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.HeadBranch = "main"
	req.CommitMessage = "修正工作樹池"
	req.PRBody = "Generated with ChatGPT"
	writeFile(t, filepath.Join(repo.work, ".env"), "TOKEN=1\n")
	writeFile(t, filepath.Join(repo.work, ".project-doc", "design.md"), "notes\n")
	writeFile(t, filepath.Join(repo.work, "hivework", "cmd", "main.go"), "package main\n")

	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("error = %v, want a *GuardError", err)
	}
	for _, want := range []string{
		CodeProtectedBranch,
		CodeForbiddenFile,
		CodeOutOfScope,
		CodeNonEnglish,
		CodeAIAttribution,
	} {
		if !guardErr.HasCode(want) {
			t.Errorf("codes = %v, want %s", guardErr.Codes(), want)
		}
	}
	forbidden := 0
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeForbiddenFile {
			forbidden++
		}
	}
	if forbidden != 2 {
		t.Errorf("forbidden file violations = %d, want 2", forbidden)
	}
	if !strings.Contains(guardErr.Error(), CodeProtectedBranch) {
		t.Errorf("GuardError message %q does not mention the protected branch", guardErr.Error())
	}
}

func TestValidateContentRejectsUnsafeText(t *testing.T) {
	cases := []struct {
		name      string
		field     string
		value     string
		wantCodes []string
	}{
		{"empty commit message", FieldCommitMessage, "   ", []string{CodeEmptyField}},
		{"empty title", FieldPRTitle, "", []string{CodeEmptyField}},
		{"empty body", FieldPRBody, "\n", []string{CodeEmptyField}},
		{"chinese commit message", FieldCommitMessage, "修正工作樹池的錯誤", []string{CodeNonEnglish}},
		{"mixed chinese commit message", FieldCommitMessage, "fix: 修正 README 錯字", []string{CodeNonEnglish}},
		{"chinese title", FieldPRTitle, "新增預熱池", []string{CodeNonEnglish}},
		{"japanese body", FieldPRBody, "作業ツリーのプールを追加しました", []string{CodeNonEnglish}},
		{"placeholder wip", FieldCommitMessage, "WIP", []string{CodePlaceholder}},
		{"placeholder update", FieldPRTitle, "Update", []string{CodePlaceholder}},
		{"placeholder dots", FieldPRBody, "...", []string{CodePlaceholder}},
		{"placeholder fix", FieldCommitMessage, "fix", []string{CodePlaceholder}},
		{"placeholder todo", FieldPRBody, "TODO", []string{CodePlaceholder}},
		{"co-authored-by trailer", FieldCommitMessage, "feat(workbee): add warm pool\n\nCo-Authored-By: Claude <bot@example.com>", []string{CodeAIAttribution}},
		{"co-authored-by lowercase", FieldPRBody, "Co-authored-by: Sample Author <author@example.com>", []string{CodeAIAttribution}},
		{"generated with chatgpt", FieldPRBody, "Generated with ChatGPT", []string{CodeAIAttribution}},
		{"claude code trailer", FieldCommitMessage, "feat: add guard\n\nGenerated with Claude Code", []string{CodeAIAttribution}},
		{"opencode attribution", FieldPRBody, "This change was generated by opencode.", []string{CodeAIAttribution}},
		{"workbee agent attribution", FieldPRBody, "WorkBee agent opened this pull request.", []string{CodeAIAttribution}},
		{"antigravity attribution", FieldCommitMessage, "feat: add pool\n\npowered by antigravity", []string{CodeAIAttribution}},
		{"openai attribution", FieldPRBody, "Drafted with OpenAI models.", []string{CodeAIAttribution}},
		{"anthropic address", FieldCommitMessage, "feat: add pool\n\nCo-Authored-By: bot <noreply@anthropic.com>", []string{CodeAIAttribution}},
		{"gemini attribution", FieldPRBody, "Gemini wrote this description.", []string{CodeAIAttribution}},
		{"copilot attribution", FieldPRTitle, "Add pool (GitHub Copilot)", []string{CodeAIAttribution}},
		{"robot emoji", FieldPRBody, "🤖 automated change", []string{CodeAIAttribution}},
		{"ai generated phrase", FieldPRBody, "AI-generated summary of the change.", []string{CodeAIAttribution}},
		{"ai assisted phrase", FieldCommitMessage, "feat: add pool (AI assisted)", []string{CodeAIAttribution}},
		{"work identifier", FieldCommitMessage, "feat: publish " + sampleWorkID(), []string{CodeInternalIdentifier}},
		{"work identifier uppercase", FieldPRBody, "Fixes " + strings.ToUpper(sampleWorkID()), []string{CodeInternalIdentifier}},
		{"session identifier", FieldPRBody, "Session " + sampleSessionID() + " pushed this.", []string{CodeInternalIdentifier}},
		{"plan identifier", FieldCommitMessage, "feat: implement " + samplePlanID(), []string{CodeInternalIdentifier}},
		{"task identifier", FieldPRBody, "Refs task-1a2b3c4d5e.", []string{CodeInternalIdentifier}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations := validateContent(tc.field, tc.value)
			for _, want := range tc.wantCodes {
				if !violationHasCode(violations, want) {
					t.Errorf("validateContent(%s, %q) codes = %v, want %s",
						tc.field, tc.value, violationCodesOf(violations), want)
				}
			}
		})
	}
}

func TestValidateContentAllowsEnglishText(t *testing.T) {
	values := []string{
		"feat(workbee): add git worktree warm pool",
		"feat(workbee): add git worktree warm pool and publishPr guardrails",
		"fix(workbee): reject environment files in publishPr",
		"Adds a warm linked worktree pool and a publish guardrail.",
		"Refs GH-1234",
		"Signed-off-by: Test Author <author@example.com>",
		"The guardrail blocks protected branches and out-of-scope files.",
		"Update the pool to reuse standby worktrees",
		"chore: refresh README screenshots",
	}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			if violations := validateContent(FieldCommitMessage, value); len(violations) != 0 {
				t.Errorf("validateContent(%q) = %v, want no violations", value, violationCodesOf(violations))
			}
		})
	}
}

func TestPathInScope(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		path   string
		want   bool
	}{
		{"double star spans directories", []string{"workbee/**"}, "workbee/internal/worktree/pool.go", true},
		{"double star matches direct child", []string{"workbee/**"}, "workbee/pool.go", true},
		{"double star rejects sibling", []string{"workbee/**"}, "hivework/pool.go", false},
		{"leading double star segment", []string{"**/pool.go"}, "workbee/internal/pool.go", true},
		{"single star stays in one segment", []string{"workbee/*.go"}, "workbee/pool.go", true},
		{"single star rejects nested path", []string{"workbee/*.go"}, "workbee/internal/pool.go", false},
		{"trailing slash means subtree", []string{"workbee/internal/worktree/"}, "workbee/internal/worktree/guard.go", true},
		{"bare directory means subtree", []string{"workbee/internal/worktree"}, "workbee/internal/worktree/guard.go", true},
		{"exact file", []string{"README.md"}, "README.md", true},
		{"exact file rejects suffix", []string{"README.md"}, "README.md.bak", false},
		{"second pattern matches", []string{"docs/**", "workbee/**"}, "workbee/guard.go", true},
		{"question mark", []string{"workbee/?.go"}, "workbee/a.go", true},
		{"no scopes", nil, "workbee/guard.go", false},
		{"leading dot slash", []string{"workbee/**"}, "./workbee/guard.go", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pathInScope("", tc.scopes, tc.path); got != tc.want {
				t.Errorf("pathInScope(%v, %q) = %v, want %v", tc.scopes, tc.path, got, tc.want)
			}
		})
	}
}

func TestParsePorcelainZ(t *testing.T) {
	output := " M workbee/pool.go\x00?? workbee/new.go\x00A  workbee/added.go\x00D  workbee/old.go\x00"
	got, err := parsePorcelainZ(output)
	if err != nil {
		t.Fatalf("parsePorcelainZ: %v", err)
	}
	want := []string{"workbee/pool.go", "workbee/new.go", "workbee/added.go", "workbee/old.go"}
	if len(got) != len(want) {
		t.Fatalf("parsePorcelainZ = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("parsePorcelainZ[%d] = %q, want %q", index, got[index], want[index])
		}
	}
	if _, err := parsePorcelainZ("R  workbee/renamed.go\x00workbee/old.go\x00"); err == nil {
		t.Error("parsePorcelainZ accepted a rename status; git status must run with --no-renames")
	}
}

// violationCodesOf renders the violation codes for failure messages.
func violationCodesOf(violations []GuardViolation) []string {
	codes := make([]string, 0, len(violations))
	for _, violation := range violations {
		codes = append(codes, violation.Code)
	}
	return codes
}

// containsString reports whether values contains want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
