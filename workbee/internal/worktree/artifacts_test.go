package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// violationsByPath indexes violations by their Path for readable assertions.
func violationsByPath(violations []GuardViolation) map[string][]GuardViolation {
	index := map[string][]GuardViolation{}
	for _, violation := range violations {
		index[violation.Path] = append(index[violation.Path], violation)
	}
	return index
}

func hasViolationCode(violations []GuardViolation, path, code string) bool {
	for _, violation := range violations {
		if violation.Path == path && violation.Code == code {
			return true
		}
	}
	return false
}

func TestPublishGuardRejectsGeneratedAndEditorFiles(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"**"}
	paths := map[string]string{
		"workbee/node_modules/pkg/index.js": CodeCacheArtifact,
		"workbee/.gocache/aa/bb-d":          CodeCacheArtifact,
		"workbee/go-build123/item":          CodeCacheArtifact,
		"workbee/__pycache__/mod.pyc":       CodeCacheArtifact,
		"workbee/.pytest_cache/README.md":   CodeCacheArtifact,
		"workbee/.gradle/daemon.bin":        CodeCacheArtifact,
		"workbee/target/debug/app":          CodeCacheArtifact,
		"workbee/build/bundle.js":           CodeCacheArtifact,
		"workbee/dist/app.css":              CodeCacheArtifact,
		"workbee/.venv/lib/python/site.py":  CodeCacheArtifact,
		"workbee/py.egg-info/PKG-INFO":      CodeCacheArtifact,
		".DS_Store":                         CodeEditorArtifact,
		"workbee/Thumbs.db":                 CodeEditorArtifact,
		"workbee/.idea/workspace.xml":       CodeEditorArtifact,
		"workbee/notes.swp":                 CodeEditorArtifact,
		"workbee/notes~":                    CodeEditorArtifact,
	}
	for path := range paths {
		writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), "generated\n")
	}
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	for path, code := range paths {
		if !hasViolationCode(guardErr.Violations, path, code) {
			t.Errorf("violations = %+v, want code %s for %s", guardErr.Violations, code, path)
		}
		for _, violation := range guardErr.Violations {
			if violation.Path == path && violation.Code == code {
				if !strings.Contains(violation.Message, path) {
					t.Errorf("violation message %q does not name %s", violation.Message, path)
				}
				if !strings.Contains(violation.Message, "gitignore") {
					t.Errorf("violation message %q does not explain how to ignore the file", violation.Message)
				}
			}
		}
	}
}

func TestPublishGuardAllowsTrackedBuildDirectory(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, "build", "README.md"), "tracked build scripts\n")
	mustGit(t, repo.git, repo.work, "add", "--", "build/README.md")
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore: track build directory")
	// The pull request compares against the remote base branch, so the tracked
	// directory only counts as tracked once the base commit reached the remote.
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "build", "assets.txt"), "legit tracked asset\n")
	writeFile(t, filepath.Join(repo.work, "node_modules", "pkg", "index.js"), "dep\n")
	req := publishRequestFor(repo)
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError for node_modules", err)
	}
	if hasViolationCode(guardErr.Violations, "build/assets.txt", CodeCacheArtifact) {
		t.Errorf("build/ is tracked by HEAD and must not be flagged: %+v", guardErr.Violations)
	}
	if !hasViolationCode(guardErr.Violations, "node_modules/pkg/index.js", CodeCacheArtifact) {
		t.Errorf("node_modules violation missing: %+v", guardErr.Violations)
	}
}

func TestPublishGuardRejectsOversizedAndBinaryNewFiles(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"**"}
	oversized := filepath.Join(repo.work, "workbee", "huge.txt")
	if err := os.WriteFile(oversized, bytes.Repeat([]byte("a"), int(DefaultMaxNewFileBytes)+10), 0o644); err != nil {
		t.Fatalf("write oversized file: %v", err)
	}
	elf := filepath.Join(repo.work, "workbee", "app.elf")
	if err := os.WriteFile(elf, append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 32)...), 0o644); err != nil {
		t.Fatalf("write elf: %v", err)
	}
	macho := filepath.Join(repo.work, "workbee", "app.macho")
	if err := os.WriteFile(macho, append([]byte{0xcf, 0xfa, 0xed, 0xfe}, make([]byte, 32)...), 0o644); err != nil {
		t.Fatalf("write macho: %v", err)
	}
	pe := make([]byte, 0x120)
	pe[0], pe[1] = 'M', 'Z'
	pe[0x3c] = 0x80
	copy(pe[0x80:], []byte{'P', 'E', 0, 0})
	pePath := filepath.Join(repo.work, "workbee", "app.exe")
	if err := os.WriteFile(pePath, pe, 0o644); err != nil {
		t.Fatalf("write pe: %v", err)
	}
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	if !hasViolationCode(guardErr.Violations, "workbee/huge.txt", CodeOversizedFile) {
		t.Errorf("oversized violation missing: %+v", guardErr.Violations)
	}
	for path, kind := range map[string]string{
		"workbee/app.elf":   "ELF",
		"workbee/app.macho": "Mach-O",
		"workbee/app.exe":   "PE",
	} {
		if !hasViolationCode(guardErr.Violations, path, CodeBinaryFile) {
			t.Errorf("binary violation missing for %s: %+v", path, guardErr.Violations)
		}
		for _, violation := range guardErr.Violations {
			if violation.Path == path && violation.Code == CodeBinaryFile && !strings.Contains(violation.Message, kind) {
				t.Errorf("binary message %q does not name %s", violation.Message, kind)
			}
		}
	}
}

func TestPublishGuardRejectsTooManyNewFiles(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"**"}
	for index := 0; index < DefaultMaxNewFiles+1; index++ {
		writeFile(t, filepath.Join(repo.work, "workbee", "many", fmt.Sprintf("file-%03d.txt", index)), "x\n")
	}
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	found := false
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeTooManyFiles {
			found = true
			if !strings.Contains(violation.Message, fmt.Sprintf("%d", DefaultMaxNewFiles)) {
				t.Errorf("too many files message %q does not mention the limit", violation.Message)
			}
		}
	}
	if !found {
		t.Errorf("too_many_files violation missing: %+v", guardErr.Violations)
	}
}

func TestPublishPreviewListsFilesAndViolationsWithoutMutating(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"**"}
	req.Preview = true
	writeFile(t, filepath.Join(repo.work, "workbee", "node_modules", "dep.js"), "dep\n")
	writeFile(t, filepath.Join(repo.work, "workbee", "ok.go"), "package workbee\n")
	if err := os.WriteFile(filepath.Join(repo.work, "workbee", "huge.txt"), bytes.Repeat([]byte("z"), int(DefaultMaxNewFileBytes)+5), 0o644); err != nil {
		t.Fatalf("write huge: %v", err)
	}
	beforeHead := repo.head(t, repo.work)
	beforeStatus := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1")
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR preview error = %v", err)
	}
	if !result.Preview || result.Ready {
		t.Fatalf("result = %+v, want preview that is not ready", result)
	}
	if len(result.Files) == 0 {
		t.Fatalf("preview returned no files")
	}
	sizes := map[string]int64{}
	for _, file := range result.Files {
		if file.Path == "" || file.Status == "" {
			t.Errorf("preview file missing path or status: %+v", file)
		}
		sizes[file.Path] = file.Size
	}
	if sizes["workbee/ok.go"] <= 0 {
		t.Errorf("preview did not report size for workbee/ok.go: %+v", result.Files)
	}
	for _, code := range []string{CodeCacheArtifact, CodeOversizedFile} {
		found := false
		for _, violation := range result.Violations {
			if violation.Code == code {
				found = true
			}
		}
		if !found {
			t.Errorf("preview violations = %+v, want code %s", result.Violations, code)
		}
	}
	if got := repo.head(t, repo.work); got != beforeHead {
		t.Errorf("preview changed HEAD from %s to %s", beforeHead, got)
	}
	if got := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1"); got != beforeStatus {
		t.Errorf("preview changed worktree status:\n%s\nwant:\n%s", got, beforeStatus)
	}
}

func TestPublishAllowFilesWaivesLargeFileAndIsRecorded(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.Preview = true
	req.AllowFiles = []AllowedFile{{Path: "workbee/internal/worktree/pool.go", Reason: "generated lookup table required at runtime"}}
	if err := os.WriteFile(filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), bytes.Repeat([]byte("p"), int(DefaultMaxNewFileBytes)+1), 0o644); err != nil {
		t.Fatalf("write large pool: %v", err)
	}
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR preview error = %v", err)
	}
	if !result.Ready {
		t.Fatalf("preview result = %+v, want ready with allowed large file", result)
	}
	if len(result.AllowedFiles) != 1 || result.AllowedFiles[0].Path != "workbee/internal/worktree/pool.go" {
		t.Fatalf("AllowedFiles = %+v, want the allowed path", result.AllowedFiles)
	}
	if result.AllowedFiles[0].Reason != "generated lookup table required at runtime" {
		t.Errorf("AllowedFiles reason = %q", result.AllowedFiles[0].Reason)
	}
}

func TestPublishAllowFilesCannotOverrideForbiddenOrOutOfScope(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.ScopePaths = []string{"workbee/**", ".env*", "**"}
	writeFile(t, filepath.Join(repo.work, "workbee", ".env"), "SECRET=x\n")
	writeFile(t, filepath.Join(repo.work, "workbee", ".project-doc", "design.md"), "internal\n")
	req.AllowFiles = []AllowedFile{
		{Path: "workbee/.env", Reason: "needed for tests"},
		{Path: "workbee/.project-doc/design.md", Reason: "needed for docs"},
	}
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	if !hasViolationCode(guardErr.Violations, "workbee/.env", CodeForbiddenFile) {
		t.Errorf("forbidden sensitive file was allowed: %+v", guardErr.Violations)
	}
	if !hasViolationCode(guardErr.Violations, "workbee/.project-doc/design.md", CodeForbiddenFile) {
		t.Errorf("forbidden directory was allowed: %+v", guardErr.Violations)
	}

	repo2, req2 := newGuardRepo(t)
	req2.AllowFiles = []AllowedFile{{Path: "hivework/cmd/main.go", Reason: "needed"}}
	writeFile(t, filepath.Join(repo2.work, "hivework", "cmd", "main.go"), "package main\n")
	err = ValidatePublishRequest(context.Background(), req2)
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	if !hasViolationCode(guardErr.Violations, "hivework/cmd/main.go", CodeOutOfScope) {
		t.Errorf("out of scope file was allowed: %+v", guardErr.Violations)
	}
}
