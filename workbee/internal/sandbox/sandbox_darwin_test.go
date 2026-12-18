//go:build darwin

package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildSeatbeltProfileReadOnly(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()
	canonicalRoot := mustCanonical(t, root)
	canonicalSpill := mustCanonical(t, spill)

	cases := []struct {
		name   string
		policy Policy
	}{
		{
			name: "reviewer role",
			policy: Policy{
				Role:         RoleReviewer,
				WorktreeRoot: root,
				SpillDir:     spill,
			},
		},
		{
			name: "worker read only",
			policy: Policy{
				Role:         RoleWorker,
				WorktreeRoot: root,
				SpillDir:     spill,
				ReadOnly:     true,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profile, err := BuildSeatbeltProfile(tc.policy)
			if err != nil {
				t.Fatalf("BuildSeatbeltProfile error: %v", err)
			}
			for _, want := range []string{
				"(version 1)",
				"(deny default)",
				"(deny network*)",
				"(deny file-write*)",
				"(allow process-exec)",
				"(allow file-read*)",
				"(allow sysctl-read)",
			} {
				if !strings.Contains(profile, want) {
					t.Fatalf("profile missing %q:\n%s", want, profile)
				}
			}
			if strings.Contains(profile, "(allow file-write") {
				t.Fatalf("read-only profile must not allow file writes:\n%s", profile)
			}
			if strings.Contains(profile, `(subpath "`) {
				t.Fatalf("read-only profile must not contain write subpaths:\n%s", profile)
			}
			if strings.Contains(profile, canonicalRoot) || strings.Contains(profile, canonicalSpill) {
				t.Fatalf("read-only profile must not reference worktree or spill paths:\n%s", profile)
			}
		})
	}
}

func TestBuildSeatbeltProfileWritable(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()
	canonicalRoot := mustCanonical(t, root)
	canonicalSpill := mustCanonical(t, spill)

	t.Run("root and spill", func(t *testing.T) {
		profile, err := BuildSeatbeltProfile(Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
			SpillDir:     spill,
		})
		if err != nil {
			t.Fatalf("BuildSeatbeltProfile error: %v", err)
		}
		wantWrite := "(allow file-write* (subpath \"" + canonicalRoot + "\") (subpath \"" + canonicalSpill + "\"))"
		if !strings.Contains(profile, wantWrite) {
			t.Fatalf("profile missing %q:\n%s", wantWrite, profile)
		}
		if strings.Contains(profile, "(deny file-write*)") {
			t.Fatalf("writable profile must not deny all writes:\n%s", profile)
		}
		if !strings.Contains(profile, `(allow file-write-data (literal "/dev/null"))`) {
			t.Fatalf("writable profile missing /dev/null allow:\n%s", profile)
		}
		if !strings.Contains(profile, "(deny network*)") {
			t.Fatalf("writable profile must deny network:\n%s", profile)
		}
		if strings.Count(profile, `(subpath "`) != 2 {
			t.Fatalf("profile subpath count = %d, want 2:\n%s", strings.Count(profile, `(subpath "`), profile)
		}
	})

	t.Run("spill defaults to worktree root when unset", func(t *testing.T) {
		profile, err := BuildSeatbeltProfile(Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
		})
		if err != nil {
			t.Fatalf("BuildSeatbeltProfile error: %v", err)
		}
		if strings.Count(profile, `(subpath "`) != 1 {
			t.Fatalf("profile subpath count = %d, want 1:\n%s", strings.Count(profile, `(subpath "`), profile)
		}
	})

	t.Run("spill equal to root deduplicated", func(t *testing.T) {
		profile, err := BuildSeatbeltProfile(Policy{
			Role:         RoleWorker,
			WorktreeRoot: root,
			SpillDir:     root,
		})
		if err != nil {
			t.Fatalf("BuildSeatbeltProfile error: %v", err)
		}
		if strings.Count(profile, `(subpath "`) != 1 {
			t.Fatalf("profile subpath count = %d, want 1:\n%s", strings.Count(profile, `(subpath "`), profile)
		}
	})
}

func TestBuildSeatbeltProfileRejectsUnsafeInput(t *testing.T) {
	root := t.TempDir()
	quotedRoot := filepath.Join(t.TempDir(), `quoted"root`)
	mustMkdir(t, quotedRoot)

	cases := []struct {
		name    string
		policy  Policy
		wantErr error
	}{
		{
			name:    "invalid role",
			policy:  Policy{Role: "admin", WorktreeRoot: root},
			wantErr: ErrInvalidPolicy,
		},
		{
			name:    "missing root",
			policy:  Policy{Role: RoleWorker},
			wantErr: ErrInvalidPolicy,
		},
		{
			name:    "missing root directory",
			policy:  Policy{Role: RoleWorker, WorktreeRoot: filepath.Join(root, "missing")},
			wantErr: nil,
		},
		{
			name: "quote in spill path",
			policy: Policy{
				Role:         RoleWorker,
				WorktreeRoot: root,
				SpillDir:     filepath.Join(root, `bad"spill`),
			},
			wantErr: nil,
		},
		{
			name: "quote in worktree root",
			policy: Policy{
				Role:         RoleWorker,
				WorktreeRoot: quotedRoot,
			},
			wantErr: nil,
		},
		{
			name: "newline in spill path",
			policy: Policy{
				Role:         RoleWorker,
				WorktreeRoot: root,
				SpillDir:     "spill\npath",
			},
			wantErr: ErrInvalidPolicy,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profile, err := BuildSeatbeltProfile(tc.policy)
			if err == nil {
				t.Fatalf("BuildSeatbeltProfile unexpectedly succeeded:\n%s", profile)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSeatbeltProfileLiteral(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		want    string
		wantErr bool
	}{
		{"absolute path", "/tmp/work tree", "/tmp/work tree", false},
		{"backslash escaped", `/tmp/a\b`, `/tmp/a\\b`, false},
		{"relative rejected", "relative/path", "", true},
		{"empty rejected", "", "", true},
		{"quote rejected", `/tmp/a"b`, "", true},
		{"newline rejected", "/tmp/a\nb", "", true},
		{"nul rejected", "/tmp/a\x00b", "", true},
		{"delete byte rejected", "/tmp/a\x7fb", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := seatbeltLiteral(tc.path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("seatbeltLiteral(%q) succeeded with %q, want error", tc.path, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("seatbeltLiteral(%q) error: %v", tc.path, err)
			}
			if got != tc.want {
				t.Fatalf("seatbeltLiteral(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestSeatbeltEnforcement(t *testing.T) {
	if err := Probe(); err != nil {
		t.Logf("seatbelt probe unavailable, enforcement assertions skipped: %v", err)
		return
	}

	root := t.TempDir()
	spill := t.TempDir()
	outside := t.TempDir()
	canonicalRoot := mustCanonical(t, root)
	mustWriteFile(t, filepath.Join(root, "input.txt"), "inside-data\n")

	runProfile := func(t *testing.T, profile string, args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, sandboxExecPath, append([]string{"-p", profile}, args...)...)
		command.Dir = canonicalRoot
		out, err := command.CombinedOutput()
		return string(out), err
	}

	readonlyProfile, err := BuildSeatbeltProfile(Policy{
		Role:         RoleReviewer,
		WorktreeRoot: root,
		SpillDir:     spill,
	})
	if err != nil {
		t.Fatalf("build read-only profile: %v", err)
	}

	t.Run("read allowed", func(t *testing.T) {
		out, runErr := runProfile(t, readonlyProfile, "/bin/cat", filepath.Join(canonicalRoot, "input.txt"))
		if runErr != nil {
			t.Fatalf("cat failed under seatbelt: %v: %s", runErr, out)
		}
		if out != "inside-data\n" {
			t.Fatalf("cat output = %q, want %q", out, "inside-data\n")
		}
	})

	t.Run("read-only denies writes", func(t *testing.T) {
		target := filepath.Join(canonicalRoot, "blocked.txt")
		out, runErr := runProfile(t, readonlyProfile, "/usr/bin/touch", target)
		if runErr == nil {
			t.Fatalf("touch unexpectedly succeeded under read-only seatbelt: %s", out)
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("blocked file stat error = %v, want not exist", statErr)
		}
	})

	writableProfile, err := BuildSeatbeltProfile(Policy{
		Role:         RoleWorker,
		WorktreeRoot: root,
		SpillDir:     spill,
	})
	if err != nil {
		t.Fatalf("build writable profile: %v", err)
	}

	t.Run("writable allows worktree write", func(t *testing.T) {
		target := filepath.Join(canonicalRoot, "allowed.txt")
		out, runErr := runProfile(t, writableProfile, "/usr/bin/touch", target)
		if runErr != nil {
			t.Fatalf("touch in worktree failed: %v: %s", runErr, out)
		}
		if _, statErr := os.Stat(target); statErr != nil {
			t.Fatalf("stat allowed file: %v", statErr)
		}
	})

	t.Run("writable allows spill write", func(t *testing.T) {
		target := filepath.Join(mustCanonical(t, spill), "allowed.txt")
		out, runErr := runProfile(t, writableProfile, "/usr/bin/touch", target)
		if runErr != nil {
			t.Fatalf("touch in spill dir failed: %v: %s", runErr, out)
		}
		if _, statErr := os.Stat(target); statErr != nil {
			t.Fatalf("stat spill file: %v", statErr)
		}
	})

	t.Run("writable denies outside write", func(t *testing.T) {
		target := filepath.Join(mustCanonical(t, outside), "denied.txt")
		out, runErr := runProfile(t, writableProfile, "/usr/bin/touch", target)
		if runErr == nil {
			t.Fatalf("touch outside worktree unexpectedly succeeded: %s", out)
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("outside file stat error = %v, want not exist", statErr)
		}
	})
}
