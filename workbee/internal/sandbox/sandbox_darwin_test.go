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
				`(allow file-write-data (literal "/dev/null"))`,
				"(allow file-write* (subpath \"" + canonicalSpill + "\"))",
				"(allow process-exec)",
				"(allow file-read-metadata)",
				"(allow file-read* (subpath \"" + canonicalRoot + "\")",
				"(allow sysctl-read)",
			} {
				if !strings.Contains(profile, want) {
					t.Fatalf("profile missing %q:\n%s", want, profile)
				}
			}
			if strings.Contains(profile, "(allow file-read*)\n") {
				t.Fatalf("profile must not allow reading every host file:\n%s", profile)
			}
			if strings.Contains(profile, "(allow file-write* (subpath \""+canonicalRoot+"\")") {
				t.Fatalf("read-only profile must not allow writes to worktree root:\n%s", profile)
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
		if got := strings.Count(profile, "(allow file-write*"); got != 1 {
			t.Fatalf("profile has %d file-write* allow rules, want 1:\n%s", got, profile)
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
		want := "(allow file-write* (subpath \"" + canonicalRoot + "\"))"
		if !strings.Contains(profile, want) {
			t.Fatalf("profile missing %q:\n%s", want, profile)
		}
		if got := strings.Count(profile, "(allow file-write*"); got != 1 {
			t.Fatalf("profile has %d file-write* allow rules, want 1:\n%s", got, profile)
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
		want := "(allow file-write* (subpath \"" + canonicalRoot + "\"))"
		if !strings.Contains(profile, want) {
			t.Fatalf("profile missing %q:\n%s", want, profile)
		}
		if got := strings.Count(profile, "(allow file-write*"); got != 1 {
			t.Fatalf("profile has %d file-write* allow rules, want 1:\n%s", got, profile)
		}
	})
}

func TestBuildSeatbeltProfileReadScope(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		t.Skipf("home directory unavailable: %v", err)
	}
	cacheRoot := t.TempDir()
	h := newTestHarness(t, func(p *Policy) { p.ToolCacheRoot = cacheRoot })
	t.Cleanup(func() { _ = h.runner.Close() })

	profile, err := BuildSeatbeltProfile(h.runner.policy)
	if err != nil {
		t.Fatalf("BuildSeatbeltProfile error: %v", err)
	}
	canonicalRoot := mustCanonical(t, h.root)
	readRule := "(allow file-read*"
	if strings.Contains(profile, readRule+")") {
		t.Fatalf("profile still allows every host read:\n%s", profile)
	}
	if !strings.Contains(profile, "(allow file-read-metadata)") {
		t.Fatalf("profile must keep path metadata readable:\n%s", profile)
	}
	readLine := mustReadRule(t, profile)
	wants := []string{
		"(subpath \"" + canonicalRoot + "\")",
		"(subpath \"" + mustCanonical(t, h.spill) + "\")",
	}
	for _, leaf := range []string{"gocache", "gotmp"} {
		dir, leafErr := profilePath(h.runner.cache.leaves[leaf])
		if leafErr != nil {
			t.Fatalf("resolve %s leaf: %v", leaf, leafErr)
		}
		wants = append(wants, "(subpath \""+dir+"\")")
	}
	usr, err := profilePath("/usr")
	if err != nil {
		t.Fatalf("resolve /usr: %v", err)
	}
	wants = append(wants, "(subpath \""+usr+"\")")
	for _, want := range wants {
		if !strings.Contains(readLine, want) {
			t.Fatalf("file-read* rule is missing %q in %q", want, readLine)
		}
	}
	if want := readRule + " (subpath \"" + canonicalRoot + "\")"; !strings.HasPrefix(mustReadRule(t, profile), want) {
		t.Fatalf("worktree root is not the first readable subpath, want prefix %q:\n%s", want, profile)
	}

	// The root directory stays readable: dyld reads it while loading a process,
	// and denying it aborts every sandboxed command with SIGABRT.
	rootLiteral := "(literal \"/\")"
	if !strings.Contains(readLine, rootLiteral) {
		t.Fatalf("file-read* rule is missing the root directory literal %q in %q", rootLiteral, readLine)
	}

	// Every sensitive home path is denied, and the deny rules come after the
	// read allows, because seatbelt applies the last matching rule.
	lastAllow := strings.LastIndex(profile, readRule)
	rootLiteralIndex := strings.Index(profile, rootLiteral)
	if rootLiteralIndex < lastAllow {
		t.Fatalf("root directory literal %q is outside the read allow rule:\n%s", rootLiteral, profile)
	}
	for _, rel := range seatbeltSensitiveHomePaths {
		resolved, resolveErr := profilePath(filepath.Join(home, rel))
		if resolveErr != nil {
			t.Fatalf("resolve %s: %v", rel, resolveErr)
		}
		deny := "(deny file-read* (subpath \"" + resolved + "\"))"
		index := strings.Index(profile, deny)
		if index < 0 {
			t.Fatalf("profile missing sensitive deny %q:\n%s", deny, profile)
		}
		if index < lastAllow {
			t.Fatalf("sensitive deny %q is overridden by a later read allow:\n%s", deny, profile)
		}
		if rootLiteralIndex > index {
			t.Fatalf("root directory literal %q comes after sensitive deny %q:\n%s", rootLiteral, deny, profile)
		}
	}
}

// mustReadRule returns the single file-read* allow rule of the profile.
func mustReadRule(t *testing.T, profile string) string {
	t.Helper()
	for _, candidate := range strings.Split(profile, "\n") {
		if strings.HasPrefix(candidate, "(allow file-read* ") {
			return candidate
		}
	}
	t.Fatalf("profile has no file-read* allow rule:\n%s", profile)
	return ""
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
