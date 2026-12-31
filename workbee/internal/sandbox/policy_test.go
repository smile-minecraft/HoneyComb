package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func mustCanonical(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return filepath.Clean(resolved)
}

func TestCheckPathContainment(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	mustWriteFile(t, filepath.Join(root, "src", "main.go"), "package main\n")
	mustMkdir(t, filepath.Join(root, "empty"))
	mustWriteFile(t, filepath.Join(outside, "secret.txt"), "secret")
	mustWriteFile(t, filepath.Join(base, "other.txt"), "other")

	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape.txt")); err != nil {
		t.Fatalf("create file symlink: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Fatalf("create dir symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "new.txt"), filepath.Join(root, "dangling.txt")); err != nil {
		t.Fatalf("create dangling symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "src", "main.go"), filepath.Join(root, "alias.go")); err != nil {
		t.Fatalf("create inside symlink: %v", err)
	}

	canonicalRoot := mustCanonical(t, root)
	policy := Policy{Role: RoleWorker, WorktreeRoot: root, ScopePaths: []string{"**"}}

	cases := []struct {
		name       string
		path       string
		write      bool
		wantPath   string
		wantErr    error
		wantAnyErr bool
	}{
		{"relative inside", "src/main.go", false, filepath.Join(canonicalRoot, "src", "main.go"), nil, false},
		{"relative write new", "src/new.go", true, filepath.Join(canonicalRoot, "src", "new.go"), nil, false},
		{"dot segments", "./src/./main.go", false, filepath.Join(canonicalRoot, "src", "main.go"), nil, false},
		{"dotdot inside rejected", "src/../src/main.go", false, "", ErrPathOutsideRoot, false},
		{"parent escape", "../outside/secret.txt", false, "", ErrPathOutsideRoot, false},
		{"parent escape backslash", `..\outside\secret.txt`, false, "", ErrPathOutsideRoot, false},
		{"absolute inside", filepath.Join(root, "src", "main.go"), false, filepath.Join(canonicalRoot, "src", "main.go"), nil, false},
		{"absolute outside", filepath.Join(base, "other.txt"), false, "", ErrPathOutsideRoot, false},
		{"symlink file escape read", "escape.txt", false, "", ErrPathOutsideRoot, false},
		{"symlink file escape write", "escape.txt", true, "", ErrPathOutsideRoot, false},
		{"symlink dir escape", "escape-dir/new.txt", true, "", ErrPathOutsideRoot, false},
		{"symlink dir existing escape", "escape-dir/secret.txt", false, "", ErrPathOutsideRoot, false},
		{"dangling symlink outside write", "dangling.txt", true, "", ErrPathOutsideRoot, false},
		{"symlink inside root", "alias.go", false, filepath.Join(canonicalRoot, "src", "main.go"), nil, false},
		{"empty existing dir", "empty", false, filepath.Join(canonicalRoot, "empty"), nil, false},
		{"root itself", ".", false, canonicalRoot, nil, false},
		{"empty path", "", false, "", nil, true},
		{"nul path", "src/\x00main.go", false, "", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := policy.CheckPath(tc.path, tc.write)
			if tc.wantAnyErr {
				if err == nil {
					t.Fatalf("CheckPath(%q) succeeded with %q, want error", tc.path, got)
				}
				return
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("CheckPath(%q) error = %v, want %v", tc.path, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("CheckPath(%q) unexpected error: %v", tc.path, err)
			}
			if got != tc.wantPath {
				t.Fatalf("CheckPath(%q) = %q, want %q", tc.path, got, tc.wantPath)
			}
		})
	}
}

func TestCheckPathScopesDeniedAndReadOnly(t *testing.T) {
	root := t.TempDir()
	paths := []string{
		"src/app.go",
		"src/deep/new.go",
		"README.md",
		"CHANGELOG.md",
		"docs/readme.md",
		".env",
		"src/.env",
		"nested/sub/data.db",
		"secrets/key.txt",
		"README.md.bak",
	}
	for _, rel := range paths {
		mustWriteFile(t, filepath.Join(root, rel), "content\n")
	}

	policy := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   root,
		ScopePaths:     []string{"src/**", "README.md", "*.md"},
		DeniedPatterns: []string{".env", "**/*.db", "secrets/"},
	}
	cases := []struct {
		name    string
		path    string
		write   bool
		wantErr error
	}{
		{"scope globstar nested", "src/app.go", true, nil},
		{"scope globstar deep new", "src/deep/new.go", true, nil},
		{"scope exact file", "README.md", true, nil},
		{"scope top-level wildcard", "CHANGELOG.md", true, nil},
		{"scope wildcard does not cross slash", "docs/readme.md", true, ErrScopeViolation},
		{"read outside scope allowed", "docs/readme.md", false, nil},
		{"exact scope rejects suffix", "README.md.bak", true, ErrScopeViolation},
		{"denied dotenv read", ".env", false, ErrPathDenied},
		{"denied dotenv write", ".env", true, ErrPathDenied},
		{"denied basename nested", "src/.env", true, ErrPathDenied},
		{"denied globstar db", "nested/sub/data.db", false, ErrPathDenied},
		{"denied directory prefix", "secrets/key.txt", false, ErrPathDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := policy.CheckPath(tc.path, tc.write)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("CheckPath(%q, %v) unexpected error: %v", tc.path, tc.write, err)
				}
				if got == "" {
					t.Fatalf("CheckPath(%q, %v) returned empty path", tc.path, tc.write)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckPath(%q, %v) error = %v, want %v", tc.path, tc.write, err, tc.wantErr)
			}
		})
	}

	t.Run("absolute scope pattern", func(t *testing.T) {
		absolute := Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
			ScopePaths:   []string{filepath.Join(root, "src", "app.go")},
		}
		if _, err := absolute.CheckPath("src/app.go", true); err != nil {
			t.Fatalf("absolute scope should allow exact file: %v", err)
		}
		if _, err := absolute.CheckPath("src/deep/new.go", true); !errors.Is(err, ErrScopeViolation) {
			t.Fatalf("absolute scope should reject other file, got %v", err)
		}
	})

	t.Run("no scope paths denies writes", func(t *testing.T) {
		empty := Policy{Role: RoleWorker, WorktreeRoot: root}
		if _, err := empty.CheckPath("src/app.go", true); !errors.Is(err, ErrScopeViolation) {
			t.Fatalf("empty scope write error = %v, want %v", err, ErrScopeViolation)
		}
		if _, err := empty.CheckPath("src/app.go", false); err != nil {
			t.Fatalf("empty scope read error = %v", err)
		}
	})

	t.Run("reviewer locked read-only", func(t *testing.T) {
		reviewer := Policy{
			Role:         RoleReviewer,
			WorktreeRoot: root,
			ScopePaths:   []string{"**"},
			ReadOnly:     false,
		}
		if !reviewer.IsReadOnly() {
			t.Fatalf("reviewer policy must report IsReadOnly")
		}
		if _, err := reviewer.CheckPath("src/app.go", true); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("reviewer write error = %v, want %v", err, ErrReadOnly)
		}
		if _, err := reviewer.CheckPath("src/app.go", false); err != nil {
			t.Fatalf("reviewer read error = %v", err)
		}
	})

	t.Run("worker read-only flag", func(t *testing.T) {
		locked := Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
			ScopePaths:   []string{"**"},
			ReadOnly:     true,
		}
		if _, err := locked.CheckPath("src/app.go", true); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("read-only write error = %v, want %v", err, ErrReadOnly)
		}
	})
}

func TestCheckCommandAllowedAndDangerous(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	policy := Policy{
		Role:         RoleWorker,
		WorktreeRoot: root,
		ScopePaths:   []string{"**"},
		AllowedPresets: []string{
			"git status", "git diff", "git log", "git push", "git reset",
			"gh pr merge", "gh pr view", "rm", "rm -rf", "sudo",
			"sh -c", "bash -c", "zsh -c", "cmd /c", "powershell -c",
			"cargo *", "go test", "bun test", "rg", "sed", "find",
		},
	}

	allowed := [][]string{
		{"git", "status"},
		{"git", "status", "--short"},
		{"git", "diff", "--stat"},
		{"git", "log", "--oneline", "-5"},
		{"git", "push", "origin", "feature/topic"},
		{"go", "test", "./..."},
		{"cargo", "test", "--quiet"},
		{"cargo", "build"},
		{"bun", "test"},
		{"rg", "pattern", "src"},
		{"gh", "pr", "view", "1"},
		{"rm", "-rf", "build"},
		{"rm", "build/tmp.txt"},
		{"sed", "-n", "1p", "file"},
		{"find", ".", "-name", "*.go"},
	}
	for _, args := range allowed {
		t.Run("allow "+args[0], func(t *testing.T) {
			if err := policy.CheckCommand(args); err != nil {
				t.Fatalf("CheckCommand(%q) unexpected error: %v", args, err)
			}
		})
	}

	denied := []struct {
		name    string
		args    []string
		wantErr error
	}{
		{"empty command", nil, ErrCommandNotAllowed},
		{"blank program", []string{"   "}, ErrCommandNotAllowed},
		{"sh -c", []string{"sh", "-c", "echo hi"}, ErrDangerousCommand},
		{"absolute bash", []string{"/bin/bash", "-c", "id"}, ErrDangerousCommand},
		{"zsh -c", []string{"zsh", "-c", "id"}, ErrDangerousCommand},
		{"cmd /c", []string{"cmd", "/c", "dir"}, ErrDangerousCommand},
		{"windows cmd path", []string{`C:\Windows\System32\cmd.exe`, "/c", "dir"}, ErrDangerousCommand},
		{"powershell -c", []string{"powershell", "-c", "Get-ChildItem"}, ErrDangerousCommand},
		{"pwsh -c", []string{"pwsh", "-c", "id"}, ErrDangerousCommand},
		{"sudo", []string{"sudo", "ls"}, ErrDangerousCommand},
		{"env launcher", []string{"env", "rm", "-rf", "/"}, ErrDangerousCommand},
		{"xargs launcher", []string{"xargs", "rm"}, ErrDangerousCommand},
		{"rm root", []string{"rm", "-rf", "/"}, ErrDangerousCommand},
		{"rm root wildcard", []string{"rm", "-rf", "/*"}, ErrDangerousCommand},
		{"rm home tilde", []string{"rm", "-rf", "~"}, ErrDangerousCommand},
		{"rm home env", []string{"rm", "-rf", "$HOME"}, ErrDangerousCommand},
		{"rm parent relative", []string{"rm", "-rf", "../outside"}, ErrDangerousCommand},
		{"rm absolute outside", []string{"rm", "-rf", outside}, ErrDangerousCommand},
		{"rm no preserve root", []string{"rm", "--no-preserve-root", "-rf", "/"}, ErrDangerousCommand},
		{"git push force", []string{"git", "push", "--force", "origin", "main"}, ErrDangerousCommand},
		{"git push short force", []string{"git", "push", "-f"}, ErrDangerousCommand},
		{"git push lease", []string{"git", "push", "--force-with-lease=main"}, ErrDangerousCommand},
		{"git push force refspec", []string{"git", "push", "origin", "+main"}, ErrDangerousCommand},
		{"git push mirror", []string{"git", "push", "--mirror"}, ErrDangerousCommand},
		{"git push delete refspec", []string{"git", "push", "origin", ":feature"}, ErrDangerousCommand},
		{"git push prune", []string{"git", "push", "--prune", "origin"}, ErrDangerousCommand},
		{"gh global repo bypass", []string{"gh", "-R", "owner/repo", "pr", "merge", "1"}, ErrDangerousCommand},
		{"launcher command", []string{"command", "rm", "-rf", "/"}, ErrDangerousCommand},
		{"launcher nice", []string{"nice", "rm", "-rf", "/"}, ErrDangerousCommand},
		{"git -C escape", []string{"git", "-C", "/tmp", "status"}, ErrDangerousCommand},
		{"git ext diff", []string{"git", "diff", "--ext-diff"}, ErrDangerousCommand},
		{"git reset hard", []string{"git", "reset", "--hard"}, ErrDangerousCommand},
		{"gh pr merge", []string{"gh", "pr", "merge", "1"}, ErrDangerousCommand},
		{"find exec", []string{"find", ".", "-exec", "rm", "{}", ";"}, ErrDangerousCommand},
		{"find delete", []string{"find", ".", "-delete"}, ErrDangerousCommand},
		{"not allowlisted", []string{"python3", "-c", "print(1)"}, ErrCommandNotAllowed},
		{"preset prefix mismatch", []string{"go", "build"}, ErrCommandNotAllowed},
		{"git commit not allowlisted", []string{"git", "commit", "-m", "x"}, ErrCommandNotAllowed},
		{"nul argument", []string{"echo", "a\x00b"}, ErrDangerousCommand},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			err := policy.CheckCommand(tc.args)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckCommand(%q) error = %v, want %v", tc.args, err, tc.wantErr)
			}
		})
	}

	t.Run("shell blocked even when preset explicitly allows it", func(t *testing.T) {
		shellPolicy := Policy{AllowedPresets: []string{"sh -c", "bash *"}}
		if err := shellPolicy.CheckCommand([]string{"sh", "-c", "id"}); !errors.Is(err, ErrDangerousCommand) {
			t.Fatalf("shell invocation error = %v, want %v", err, ErrDangerousCommand)
		}
	})

	t.Run("wildcard preset matches argv", func(t *testing.T) {
		wildcard := Policy{AllowedPresets: []string{"cargo *"}}
		if err := wildcard.CheckCommand([]string{"cargo", "test", "--", "arg"}); err != nil {
			t.Fatalf("wildcard preset rejected cargo test: %v", err)
		}
		if err := wildcard.CheckCommand([]string{"cargo"}); err != nil {
			t.Fatalf("trailing wildcard should match zero args: %v", err)
		}
	})
}

func TestCheckCommandReadOnly(t *testing.T) {
	root := t.TempDir()
	policy := Policy{
		Role:         RoleReviewer,
		WorktreeRoot: root,
		ScopePaths:   []string{"**"},
		AllowedPresets: []string{
			"git *", "go *", "cargo *", "npm *", "pnpm *", "yarn *", "bun *",
			"bunx *", "npx *", "rm *", "touch *", "sed *", "chmod *", "mv *",
			"cp *", "tee *", "mv *", "rg *", "sleep *", "sh *", "gh *",
			"blood *",
		},
	}

	allowed := [][]string{
		{"git", "status"},
		{"git", "diff", "HEAD"},
		{"git", "log", "--oneline"},
		{"git", "show", "HEAD"},
		{"git", "branch", "-a"},
		{"git", "branch", "--show-current"},
		{"git", "branch", "-vv"},
		{"git", "branch", "--list", "feature/*"},
		{"git", "tag"},
		{"git", "tag", "-l", "v*"},
		{"git", "tag", "-n"},
		{"git", "tag", "-n5"},
		{"git", "remote", "-v"},
		{"git", "remote", "show", "origin"},
		{"git", "stash", "list"},
		{"git", "stash", "show"},
		{"git", "config", "user.name"},
		{"git", "config", "--get", "user.name"},
		{"git", "reflog"},
		{"git", "worktree", "list"},
		{"go", "test", "./..."},
		{"go", "vet", "./..."},
		{"go", "list", "./..."},
		{"go", "env", "GOOS"},
		{"go", "version"},
		{"cargo", "test"},
		{"cargo", "clippy", "--all-targets"},
		{"cargo", "fmt", "--check"},
		{"blood", "check"},
		{"blood", "check", "./src/main.blood"},
		{"blood", "test"},
		{"blood", "test", "./tests"},
		{"blood", "test", "-k", "garden", "--release"},
		{"blood", "lint"},
		{"blood", "map", "--sig"},
		{"blood", "show", "Garden"},
		{"blood", "--version"},
		{"npm", "test"},
		{"npm", "run", "lint"},
		{"npm", "run", "test:unit"},
		{"pnpm", "run", "check"},
		{"bun", "test"},
		{"bun", "run", "typecheck"},
		{"bunx", "tsc", "--noEmit"},
		{"npx", "tsc", "--noEmit"},
		{"npx", "eslint", "src"},
		{"npx", "prettier", "--check", "."},
		{"npx", "vitest", "run"},
		{"rg", "pattern"},
		{"sed", "-n", "1p", "file"},
		{"sleep", "1"},
	}
	for _, args := range allowed {
		t.Run("allow "+args[0], func(t *testing.T) {
			if err := policy.CheckCommand(args); err != nil {
				t.Fatalf("CheckCommand(%q) unexpected error: %v", args, err)
			}
		})
	}

	denied := []struct {
		name    string
		args    []string
		wantErr error
	}{
		{"git add", []string{"git", "add", "file"}, ErrReadOnly},
		{"git commit", []string{"git", "commit", "-m", "msg"}, ErrReadOnly},
		{"git push", []string{"git", "push", "origin", "main"}, ErrReadOnly},
		{"git push force dangerous", []string{"git", "push", "--force", "origin", "main"}, ErrDangerousCommand},
		{"git branch create", []string{"git", "branch", "new-feature"}, ErrReadOnly},
		{"git branch delete", []string{"git", "branch", "-D", "feature"}, ErrReadOnly},
		{"git branch track flag", []string{"git", "branch", "-t", "feature"}, ErrReadOnly},
		{"git tag create", []string{"git", "tag", "v1.0"}, ErrReadOnly},
		{"git tag delete", []string{"git", "tag", "-d", "v1.0"}, ErrReadOnly},
		{"git remote add", []string{"git", "remote", "add", "origin", "url"}, ErrReadOnly},
		{"git stash pop", []string{"git", "stash", "pop"}, ErrReadOnly},
		{"git config set", []string{"git", "config", "user.name", "evil"}, ErrReadOnly},
		{"git config unset", []string{"git", "config", "--unset", "user.name"}, ErrReadOnly},
		{"git reset soft", []string{"git", "reset", "--soft", "HEAD~1"}, ErrReadOnly},
		{"git reset hard dangerous", []string{"git", "reset", "--hard"}, ErrDangerousCommand},
		{"git fetch", []string{"git", "fetch"}, ErrReadOnly},
		{"git merge", []string{"git", "merge", "main"}, ErrReadOnly},
		{"git clean", []string{"git", "clean", "-fd"}, ErrReadOnly},
		{"git reflog expire", []string{"git", "reflog", "expire", "--all"}, ErrReadOnly},
		{"git diff output", []string{"git", "diff", "--output=patch.diff"}, ErrReadOnly},
		{"git worktree add", []string{"git", "worktree", "add", "path"}, ErrReadOnly},
		{"go build", []string{"go", "build", "./..."}, ErrReadOnly},
		{"go run", []string{"go", "run", "main.go"}, ErrReadOnly},
		{"go install", []string{"go", "install", "./..."}, ErrReadOnly},
		{"go mod tidy", []string{"go", "mod", "tidy"}, ErrReadOnly},
		{"go test compile", []string{"go", "test", "-c", "./..."}, ErrReadOnly},
		{"go env write", []string{"go", "env", "-w", "GOFLAGS=-mod=mod"}, ErrReadOnly},
		{"cargo build", []string{"cargo", "build"}, ErrReadOnly},
		{"cargo publish", []string{"cargo", "publish"}, ErrReadOnly},
		{"cargo fmt write", []string{"cargo", "fmt"}, ErrReadOnly},
		{"cargo add", []string{"cargo", "add", "serde"}, ErrReadOnly},
		{"cargo run", []string{"cargo", "run"}, ErrReadOnly},
		{"blood install", []string{"blood", "install"}, ErrReadOnly},
		{"blood update", []string{"blood", "update"}, ErrReadOnly},
		{"blood publish", []string{"blood", "publish"}, ErrReadOnly},
		{"blood build", []string{"blood", "build"}, ErrReadOnly},
		{"blood run", []string{"blood", "run", "main.blood"}, ErrReadOnly},
		{"blood lint fix", []string{"blood", "lint", "--fix"}, ErrReadOnly},
		{"blood test snapshots", []string{"blood", "test", "--update"}, ErrReadOnly},
		{"blood trace file", []string{"blood", "check", "--self-profile-trace=out.json"}, ErrReadOnly},
		{"blood leading flag", []string{"blood", "-x"}, ErrReadOnly},
		{"npm install", []string{"npm", "install"}, ErrReadOnly},
		{"npm run build", []string{"npm", "run", "build"}, ErrReadOnly},
		{"bun install", []string{"bun", "install"}, ErrReadOnly},
		{"bun add", []string{"bun", "add", "pkg"}, ErrReadOnly},
		{"bun run build", []string{"bun", "run", "build"}, ErrReadOnly},
		{"bunx tsc emit", []string{"bunx", "tsc"}, ErrReadOnly},
		{"npx tsc emit", []string{"npx", "tsc"}, ErrReadOnly},
		{"npx prettier write", []string{"npx", "prettier", "--write", "."}, ErrReadOnly},
		{"npx eslint fix", []string{"npx", "eslint", "--fix", "."}, ErrReadOnly},
		{"npx vitest update", []string{"npx", "vitest", "-u"}, ErrReadOnly},
		{"npx jest update", []string{"npx", "jest", "--updateSnapshot"}, ErrReadOnly},
		{"bunx unknown", []string{"bunx", "unknown-tool"}, ErrReadOnly},
		{"rm", []string{"rm", "file"}, ErrReadOnly},
		{"touch", []string{"touch", "file"}, ErrReadOnly},
		{"sed in place", []string{"sed", "-i", "s/a/b/", "file"}, ErrReadOnly},
		{"chmod", []string{"chmod", "+x", "file"}, ErrReadOnly},
		{"mv", []string{"mv", "a", "b"}, ErrReadOnly},
		{"cp", []string{"cp", "a", "b"}, ErrReadOnly},
		{"tee", []string{"tee", "file"}, ErrReadOnly},
		{"sh -c dangerous", []string{"sh", "-c", "id"}, ErrDangerousCommand},
		{"gh pr merge dangerous", []string{"gh", "pr", "merge", "1"}, ErrDangerousCommand},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			err := policy.CheckCommand(tc.args)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckCommand(%q) error = %v, want %v", tc.args, err, tc.wantErr)
			}
		})
	}
}

// TestCheckPathBackslashFileNameStaysOutOfScope pins that a backslash only
// separates directories on Windows. Elsewhere "src\secret.txt" is an ordinary
// file in the repository root and must not satisfy a "src/**" scope.
func TestCheckPathBackslashFileNameStaysOutOfScope(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	mustMkdir(t, filepath.Join(root, "src"))

	type pathCase struct {
		name    string
		rel     string
		wantErr error
	}
	cases := []pathCase{
		{"slash path inside scope", filepath.Join("src", "app.go"), nil},
		{"slash path outside scope", filepath.Join("docs", "guide.md"), ErrScopeViolation},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, pathCase{"backslash path inside scope", `src\secret.txt`, nil})
	} else {
		cases = append(cases, pathCase{"backslash file name in root", `src\secret.txt`, ErrScopeViolation})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := Policy{Role: RoleWorker, WorktreeRoot: root, ScopePaths: []string{"src/**"}}
			_, err := policy.CheckPath(filepath.Join(root, tc.rel), true)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("CheckPath(%q) error = %v, want nil", tc.rel, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckPath(%q) error = %v, want %v", tc.rel, err, tc.wantErr)
			}
		})
	}
}

func TestPolicyValidate(t *testing.T) {
	root := t.TempDir()
	valid := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   root,
		ScopePaths:     []string{"src/**"},
		AllowedPresets: []string{"go test"},
		DeniedPatterns: []string{".env"},
		MaxOutputBytes: 1024,
		DefaultTimeout: DefaultTimeout,
	}
	cases := []struct {
		name    string
		mutate  func(*Policy)
		wantErr bool
	}{
		{"valid", func(*Policy) {}, false},
		{"empty role defaults", func(p *Policy) { p.Role = "" }, false},
		{"invalid role", func(p *Policy) { p.Role = "admin" }, true},
		{"missing root", func(p *Policy) { p.WorktreeRoot = " " }, true},
		{"newline root", func(p *Policy) { p.WorktreeRoot = root + "\n" }, true},
		{"negative output", func(p *Policy) { p.MaxOutputBytes = -1 }, true},
		{"negative memory", func(p *Policy) { p.MaxMemoryBytes = -1 }, true},
		{"negative timeout", func(p *Policy) { p.DefaultTimeout = -1 }, true},
		{"blank scope", func(p *Policy) { p.ScopePaths = []string{" "} }, true},
		{"newline scope", func(p *Policy) { p.ScopePaths = []string{"src\n"} }, true},
		{"blank denied", func(p *Policy) { p.DeniedPatterns = []string{""} }, true},
		{"blank preset", func(p *Policy) { p.AllowedPresets = []string{"go\ttest\n"} }, true},
		{"newline spill", func(p *Policy) { p.SpillDir = "spill\n" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := valid
			tc.mutate(&policy)
			err := policy.Validate()
			if tc.wantErr && !errors.Is(err, ErrInvalidPolicy) {
				t.Fatalf("Validate() error = %v, want %v", err, ErrInvalidPolicy)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

// TestCheckCommandBloodPresets checks that allowing Blood's verification
// presets runs them, and runs nothing else Blood does: not installing,
// updating or publishing the compiler, and not a subcommand that builds or
// runs the code in the worktree.
func TestCheckCommandDeniesGoExecFlags(t *testing.T) {
	root := t.TempDir()
	policy := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   root,
		AllowedPresets: []string{"go test", "go build", "go run", "go *"},
	}
	denied := [][]string{
		{"go", "test", "-exec", "/bin/sh"},
		{"go", "test", "-exec=/bin/sh", "./..."},
		{"go", "test", "--exec=/bin/sh"},
		{"go", "build", "-toolexec", "/tmp/wrapper", "./..."},
		{"go", "test", "-toolexec=sh", "./..."},
		{"go", "run", "-toolexec", "sh", "."},
	}
	for _, args := range denied {
		if err := policy.CheckCommand(args); !errors.Is(err, ErrDangerousCommand) {
			t.Errorf("CheckCommand(%q) = %v, want %v", args, err, ErrDangerousCommand)
		}
	}
	allowed := [][]string{
		{"go", "test", "./..."},
		{"go", "test", "-run", "TestFoo", "-count=1", "./..."},
		{"go", "build", "-o", "out", "./..."},
		{"go", "vet", "./..."},
	}
	for _, args := range allowed {
		if err := policy.CheckCommand(args); err != nil {
			t.Errorf("CheckCommand(%q) = %v, want nil", args, err)
		}
	}

	readOnly := policy
	readOnly.ReadOnly = true
	if err := readOnly.CheckCommand([]string{"go", "test", "-exec=/bin/sh", "./..."}); !errors.Is(err, ErrDangerousCommand) {
		t.Errorf("read-only CheckCommand(go test -exec) = %v, want %v", err, ErrDangerousCommand)
	}
}

func TestValidateMemoryLimitPlatformGate(t *testing.T) {
	if err := validateMemoryLimit("darwin", 64<<20); !errors.Is(err, ErrMemoryLimitUnsupported) {
		t.Errorf("validateMemoryLimit(darwin, 64MiB) = %v, want %v", err, ErrMemoryLimitUnsupported)
	}
	if err := validateMemoryLimit("darwin", 0); err != nil {
		t.Errorf("validateMemoryLimit(darwin, 0) = %v, want nil", err)
	}
	for _, goos := range []string{"linux", "windows", "freebsd"} {
		if err := validateMemoryLimit(goos, 64<<20); err != nil {
			t.Errorf("validateMemoryLimit(%q, 64MiB) = %v, want nil", goos, err)
		}
	}
	if runtime.GOOS != "darwin" {
		return
	}
	p := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   t.TempDir(),
		MaxMemoryBytes: 64 << 20,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}
	if err := p.Validate(); !errors.Is(err, ErrMemoryLimitUnsupported) {
		t.Errorf("Policy.Validate on darwin with MaxMemoryBytes = %v, want %v", err, ErrMemoryLimitUnsupported)
	}
}

func TestCheckCommandBloodPresets(t *testing.T) {
	policy := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   t.TempDir(),
		ScopePaths:     []string{"**"},
		AllowedPresets: []string{"blood check", "blood test", "blood lint"},
	}

	allowed := [][]string{
		{"blood", "check"},
		{"blood", "check", "./src"},
		{"blood", "test"},
		{"blood", "test", "./tests"},
		{"blood", "lint"},
	}
	for _, args := range allowed {
		if err := policy.CheckCommand(args); err != nil {
			t.Errorf("CheckCommand(%q) unexpected error: %v", args, err)
		}
	}

	denied := [][]string{
		{"blood", "install"},
		{"blood", "update"},
		{"blood", "publish"},
		{"blood", "build"},
		{"blood", "run", "main.blood"},
		{"blood", "doctor"},
	}
	for _, args := range denied {
		err := policy.CheckCommand(args)
		if !errors.Is(err, ErrCommandNotAllowed) {
			t.Errorf("CheckCommand(%q) error = %v, want %v", args, err, ErrCommandNotAllowed)
		}
	}
}
