//go:build darwin

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	sandboxProbeModeEnv = "WORKBEE_SANDBOX_IPC_PROBE"
	sandboxProbePathEnv = "WORKBEE_SANDBOX_IPC_PATH"
	sandboxProbeAddrEnv = "WORKBEE_SANDBOX_IPC_ADDR"
)

// TestSandboxIPCProbe is the child entry point the real sandbox tests run
// through sandbox-exec. It only acts when WORKBEE_SANDBOX_IPC_PROBE is set,
// so a normal go test run treats it as an empty passing test.
func TestSandboxIPCProbe(t *testing.T) {
	mode := os.Getenv(sandboxProbeModeEnv)
	if mode == "" {
		return
	}
	fail := func(err error) {
		fmt.Printf("PROBE_FAIL %s: %v\n", mode, err)
		os.Exit(1)
	}
	switch mode {
	case "tcp-listen":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fail(err)
		}
		_ = listener.Close()
	case "tcp-listen-any":
		listener, err := net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			fail(err)
		}
		_ = listener.Close()
	case "udp-listen":
		conn, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			fail(err)
		}
		_ = conn.Close()
	case "tcp-dial":
		conn, err := net.DialTimeout("tcp", os.Getenv(sandboxProbeAddrEnv), 2*time.Second)
		if err != nil {
			fail(err)
		}
		_ = conn.Close()
	case "tcp-dial-external":
		conn, err := net.DialTimeout("tcp", "198.51.100.1:80", 2*time.Second)
		if err != nil {
			fail(err)
		}
		_ = conn.Close()
		fail(errors.New("unexpected external connection succeeded"))
	case "unix-bind":
		path := os.Getenv(sandboxProbePathEnv)
		listener, err := net.Listen("unix", path)
		if err != nil {
			fail(err)
		}
		_ = listener.Close()
		_ = os.Remove(path)
	case "unix-dial":
		conn, err := net.DialTimeout("unix", os.Getenv(sandboxProbePathEnv), 2*time.Second)
		if err != nil {
			fail(err)
		}
		_ = conn.Close()
	case "pty-open":
		f, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
		if err != nil {
			fail(err)
		}
		_ = f.Close()
	default:
		fail(fmt.Errorf("unknown probe mode"))
	}
	fmt.Printf("PROBE_OK %s\n", mode)
	os.Exit(0)
}

func TestBuildSeatbeltProfileRejectsTamperedToolCache(t *testing.T) {
	root := t.TempDir()
	cacheRoot := t.TempDir()
	outside := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })
	policy := h.runner.Policy()
	gocache := h.runner.cache.leaves["gocache"]
	backup := gocache + ".backup"
	if err := os.Rename(gocache, backup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(gocache)
		_ = os.Rename(backup, gocache)
	})
	if err := os.Symlink(outside, gocache); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildSeatbeltProfile(policy); !errors.Is(err, ErrToolCacheUnsafe) {
		t.Fatalf("BuildSeatbeltProfile error = %v, want ErrToolCacheUnsafe", err)
	}
}

// mustRuleLine returns the first profile line that starts with linePrefix.
func mustRuleLine(t *testing.T, profile, linePrefix string) string {
	t.Helper()
	for _, line := range strings.Split(profile, "\n") {
		if strings.HasPrefix(line, linePrefix) {
			return line
		}
	}
	t.Fatalf("profile has no %q rule:\n%s", linePrefix, profile)
	return ""
}

func TestBuildSeatbeltProfileToolCacheAndLocalIPC(t *testing.T) {
	root := t.TempDir()
	cacheRoot := t.TempDir()
	h := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = h.runner.Close() })
	policy := h.runner.Policy()
	leaves := orderedToolCacheLeaves(h.runner.cache.leaves)
	writeDirs := append([]string{policy.WorktreeRoot, policy.SpillDir}, leaves...)

	t.Run("disabled stays unchanged", func(t *testing.T) {
		if policy.LocalIPC {
			t.Fatal("LocalIPC must be off by default")
		}
		profile, err := BuildSeatbeltProfile(policy)
		if err != nil {
			t.Fatalf("BuildSeatbeltProfile: %v", err)
		}
		if got, want := strings.Count(mustRuleLine(t, profile, "(allow file-write* "), `(subpath "`), len(writeDirs); got != want {
			t.Fatalf("file-write* subpath count = %d, want %d:\n%s", got, want, profile)
		}
		for _, dir := range leaves {
			if !strings.Contains(profile, `(subpath "`+dir+`")`) {
				t.Errorf("profile misses tool cache leaf %q:\n%s", dir, profile)
			}
		}
		for _, forbidden := range []string{
			"localhost", "network-bind", "network-inbound", "network-outbound",
			"/dev/ptmx", "/dev/ttys",
		} {
			if strings.Contains(profile, forbidden) {
				t.Errorf("profile without LocalIPC contains %q:\n%s", forbidden, profile)
			}
		}
	})

	t.Run("enabled allows local ipc", func(t *testing.T) {
		p := policy
		p.LocalIPC = true
		profile, err := BuildSeatbeltProfile(p)
		if err != nil {
			t.Fatalf("BuildSeatbeltProfile: %v", err)
		}
		for _, want := range []string{
			"(deny network*)",
			"(allow network-bind (local ip \"localhost:*\"))",
			"(allow network-inbound (local ip \"localhost:*\"))",
			"(allow network-outbound (remote ip \"localhost:*\"))",
			"(allow file-write-data file-ioctl (literal \"/dev/ptmx\"))",
			"(allow file-write-data file-ioctl (regex \"^/dev/ttys[0-9]+$\"))",
		} {
			if !strings.Contains(profile, want) {
				t.Errorf("profile misses %q:\n%s", want, profile)
			}
		}
		if strings.Index(profile, "(deny network*)") > strings.Index(profile, "(allow network-bind") {
			t.Errorf("network allows must follow the deny:\n%s", profile)
		}
		for _, dir := range writeDirs {
			literal, err := seatbeltLiteral(dir)
			if err != nil {
				t.Fatalf("seatbeltLiteral(%q): %v", dir, err)
			}
			for _, want := range []string{
				fmt.Sprintf("(allow network-bind (subpath %q))", literal),
				fmt.Sprintf("(allow network-outbound (subpath %q))", literal),
			} {
				if !strings.Contains(profile, want) {
					t.Errorf("profile misses %q:\n%s", want, profile)
				}
			}
		}
		if got, want := strings.Count(mustRuleLine(t, profile, "(allow file-write* "), `(subpath "`), len(writeDirs); got != want {
			t.Errorf("file-write* subpath count = %d, want %d:\n%s", got, want, profile)
		}
		for _, rule := range []string{"(allow network-bind (subpath ", "(allow network-outbound (subpath "} {
			if got := strings.Count(profile, rule); got != len(writeDirs) {
				t.Errorf("%q rule count = %d, want %d:\n%s", rule, got, len(writeDirs), profile)
			}
		}
	})
}

func TestBuildSeatbeltProfileReviewerToolCacheWritable(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()
	cacheRoot := t.TempDir()
	worker := newTestHarness(t, func(p *Policy) {
		p.WorktreeRoot = root
		p.ToolCacheRoot = cacheRoot
	})
	t.Cleanup(func() { _ = worker.runner.Close() })
	leaves := orderedToolCacheLeaves(worker.runner.cache.leaves)

	reviewer, err := NewRunner(Config{Policy: Policy{
		Role:          RoleReviewer,
		WorktreeRoot:  root,
		SpillDir:      spill,
		ToolCacheRoot: cacheRoot,
		LocalIPC:      true,
	}})
	if err != nil {
		t.Fatalf("reviewer NewRunner: %v", err)
	}
	t.Cleanup(func() { _ = reviewer.Close() })
	policy := reviewer.Policy()
	profile, err := BuildSeatbeltProfile(policy)
	if err != nil {
		t.Fatalf("BuildSeatbeltProfile: %v", err)
	}
	if !strings.Contains(profile, "(deny file-write*)") {
		t.Errorf("reviewer profile must deny file writes first:\n%s", profile)
	}
	if strings.Contains(profile, fmt.Sprintf("(allow file-write* (subpath %q))", policy.WorktreeRoot)) {
		t.Errorf("reviewer profile must not allow writes below the worktree root %q:\n%s", policy.WorktreeRoot, profile)
	}
	for _, dir := range append([]string{policy.SpillDir}, leaves...) {
		literal, err := seatbeltLiteral(dir)
		if err != nil {
			t.Fatalf("seatbeltLiteral(%q): %v", dir, err)
		}
		for _, want := range []string{
			fmt.Sprintf("(allow file-write* (subpath %q))", literal),
			fmt.Sprintf("(allow network-bind (subpath %q))", literal),
			fmt.Sprintf("(allow network-outbound (subpath %q))", literal),
		} {
			if !strings.Contains(profile, want) {
				t.Errorf("reviewer profile misses %q:\n%s", want, profile)
			}
		}
	}
	if strings.Contains(profile, fmt.Sprintf("(allow file-write* (subpath %q))", policy.WorktreeRoot)) {
		t.Errorf("reviewer can write the worktree root:\n%s", profile)
	}
	if strings.Contains(profile, fmt.Sprintf("(allow network-bind (subpath %q))", policy.WorktreeRoot)) {
		t.Errorf("reviewer can bind unix sockets in the worktree root:\n%s", profile)
	}
}

func TestBuildSeatbeltProfileOverlapDoesNotGrantCacheWrites(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	spill := t.TempDir()
	workerPolicy := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   root,
		SpillDir:       spill,
		ToolCacheRoot:  parent,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}
	profile, err := BuildSeatbeltProfile(workerPolicy)
	if err != nil {
		t.Fatalf("worker BuildSeatbeltProfile with overlapping cache root: %v", err)
	}
	if got := strings.Count(profile, "(allow file-write*"); got != 1 {
		t.Errorf("worker profile has %d file-write* allow rules, want 1:\n%s", got, profile)
	}
	wantWorkerWrite := "(allow file-write* (subpath \"" + mustCanonical(t, root) + "\") (subpath \"" + mustCanonical(t, spill) + "\"))"
	if !strings.Contains(profile, wantWorkerWrite) {
		t.Errorf("worker profile is missing %q, so the overlapping cache root is not the only write target:\n%s", wantWorkerWrite, profile)
	}
	reviewerPolicy := workerPolicy
	reviewerPolicy.Role = RoleReviewer
	reviewerPolicy.ReadOnly = true
	profile, err = BuildSeatbeltProfile(reviewerPolicy)
	if err != nil {
		t.Fatalf("reviewer BuildSeatbeltProfile with overlapping cache root: %v", err)
	}
	if got := strings.Count(profile, "(allow file-write*"); got != 1 {
		t.Errorf("reviewer profile has %d file-write* allow rules, want 1:\n%s", got, profile)
	}
	wantReviewerWrite := "(allow file-write* (subpath \"" + mustCanonical(t, spill) + "\"))"
	if !strings.Contains(profile, wantReviewerWrite) {
		t.Errorf("reviewer profile is missing %q:\n%s", wantReviewerWrite, profile)
	}
}

func TestDarwinIsolationProbeFailureDegrades(t *testing.T) {
	root := t.TempDir()
	spill := t.TempDir()
	policy := Policy{
		Role:           RoleWorker,
		WorktreeRoot:   root,
		SpillDir:       spill,
		MaxOutputBytes: DefaultMaxOutputBytes,
		DefaultTimeout: time.Second,
	}
	boom := errors.New("nested seatbelt denied")
	if _, err := newDarwinIsolationWithProbe(policy, "/bin/true", nil, func() error { return boom }); !errors.Is(err, ErrIsolationUnavailable) {
		t.Fatalf("probe failure without AllowUnisolated = %v, want ErrIsolationUnavailable", err)
	}

	policy.AllowUnisolated = true
	degraded, err := newDarwinIsolationWithProbe(policy, "/bin/true", nil, func() error { return boom })
	if err != nil {
		t.Fatalf("degraded isolation error: %v", err)
	}
	if degraded.enforcesIsolation() {
		t.Error("degraded isolation must not report enforced isolation")
	}
	impl, ok := degraded.(*darwinIsolation)
	if !ok || impl.useSeatbelt {
		t.Fatalf("degraded isolation = %#v, want darwinIsolation without seatbelt", degraded)
	}
	cmd := exec.Command("/bin/true")
	if err := degraded.wrap(cmd); err != nil {
		t.Fatalf("degraded wrap: %v", err)
	}
	if cmd.Path != "/bin/true" {
		t.Errorf("degraded wrap path = %q, want /bin/true", cmd.Path)
	}
	degraded.cleanup()

	enforced, err := newDarwinIsolationWithProbe(policy, "/bin/true", nil, func() error { return nil })
	if err != nil {
		t.Fatalf("enforced isolation error: %v", err)
	}
	if !enforced.enforcesIsolation() {
		t.Error("successful probe must report enforced isolation")
	}
	cmd = exec.Command("/bin/true")
	if err := enforced.wrap(cmd); err != nil {
		t.Fatalf("enforced wrap: %v", err)
	}
	if cmd.Path != sandboxExecPath {
		t.Errorf("enforced wrap path = %q, want %q", cmd.Path, sandboxExecPath)
	}
	enforced.cleanup()
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "workbee-ipc-")
	if err != nil {
		t.Fatalf("create short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func prepareSandboxProbe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := shortTempDir(t)
	link := filepath.Join(dir, "probe")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatalf("symlink probe binary: %v", err)
	}
	return link
}

func probeArgs(probe string) []string {
	return []string{probe, "-test.run=^TestSandboxIPCProbe$"}
}

func serveAndClose(t *testing.T, listener net.Listener) {
	t.Helper()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
}

func TestSeatbeltLocalIPCEnforcement(t *testing.T) {
	if err := Probe(); err != nil {
		t.Skipf("seatbelt probe failed: %v", err)
	}
	probe := prepareSandboxProbe(t)
	root := shortTempDir(t)
	outside := shortTempDir(t)
	canonicalRootPath, err := canonicalRoot(root)
	if err != nil {
		t.Fatalf("canonicalRoot(root): %v", err)
	}
	canonicalOutside, err := canonicalRoot(outside)
	if err != nil {
		t.Fatalf("canonicalRoot(outside): %v", err)
	}

	tcpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	serveAndClose(t, tcpListener)
	insideUnixPath := filepath.Join(canonicalRootPath, "parent.sock")
	insideListener, err := net.Listen("unix", insideUnixPath)
	if err != nil {
		t.Fatalf("listen inside unix socket: %v", err)
	}
	serveAndClose(t, insideListener)
	outsideUnixPath := filepath.Join(canonicalOutside, "parent.sock")
	outsideListener, err := net.Listen("unix", outsideUnixPath)
	if err != nil {
		t.Fatalf("listen outside unix socket: %v", err)
	}
	serveAndClose(t, outsideListener)

	makeHarness := func(t *testing.T, localIPC bool) testHarness {
		t.Helper()
		h := newTestHarness(t, func(p *Policy) {
			p.WorktreeRoot = root
			p.LocalIPC = localIPC
			p.AllowedPresets = append(p.AllowedPresets, probe+" *", "touch")
		})
		t.Cleanup(func() { _ = h.runner.Close() })
		return h
	}
	runProbe := func(t *testing.T, h testHarness, mode string, extra map[string]string) CommandResult {
		t.Helper()
		env := map[string]string{sandboxProbeModeEnv: mode}
		for key, value := range extra {
			env[key] = value
		}
		result, err := h.runner.Execute(context.Background(), probeArgs(probe), env, "")
		if err != nil {
			t.Fatalf("probe %s Execute error: %v", mode, err)
		}
		return result
	}
	requireProbeOK := func(t *testing.T, result CommandResult, mode string) {
		t.Helper()
		output := result.Stdout + "\n" + result.Stderr
		if result.ExitCode != 0 || !strings.Contains(output, "PROBE_OK "+mode) {
			t.Fatalf("probe %s: exit=%d stdout=%q stderr=%q", mode, result.ExitCode, result.Stdout, result.Stderr)
		}
		if result.SandboxBlockedIPC {
			t.Fatalf("probe %s succeeded but was marked as blocked: %q", mode, output)
		}
	}
	requireProbeDenied := func(t *testing.T, result CommandResult, mode string, wantHint bool, wantText string) {
		t.Helper()
		output := result.Stdout + "\n" + result.Stderr
		if result.ExitCode == 0 {
			t.Fatalf("probe %s unexpectedly succeeded: %q", mode, output)
		}
		if !strings.Contains(output, wantText) {
			t.Fatalf("probe %s output %q does not contain %q", mode, output, wantText)
		}
		if result.SandboxBlockedIPC != wantHint {
			t.Fatalf("probe %s SandboxBlockedIPC = %v, want %v (output %q)", mode, result.SandboxBlockedIPC, wantHint, output)
		}
	}

	t.Run("disabled blocks local ipc", func(t *testing.T) {
		h := makeHarness(t, false)
		requireProbeDenied(t, runProbe(t, h, "tcp-listen", nil), "tcp-listen", true, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "udp-listen", nil), "udp-listen", true, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "tcp-dial", map[string]string{sandboxProbeAddrEnv: tcpListener.Addr().String()}), "tcp-dial", true, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "unix-bind", map[string]string{sandboxProbePathEnv: filepath.Join(canonicalRootPath, "child.sock")}), "unix-bind", true, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "unix-dial", map[string]string{sandboxProbePathEnv: insideUnixPath}), "unix-dial", true, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "pty-open", nil), "pty-open", true, "operation not permitted")

		deniedPath := filepath.Join(canonicalOutside, "denied.txt")
		denied, err := h.runner.Execute(context.Background(), []string{"touch", deniedPath}, nil, "")
		if err != nil {
			t.Fatalf("touch outside Execute error: %v", err)
		}
		if denied.ExitCode == 0 {
			t.Fatalf("touch outside worktree succeeded")
		}
		if denied.SandboxBlockedIPC {
			t.Errorf("ordinary file denial must not set SandboxBlockedIPC: stdout=%q stderr=%q", denied.Stdout, denied.Stderr)
		}
		if _, statErr := os.Stat(deniedPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("outside file was created or unexpected stat error: %v", statErr)
		}
		allowed, err := h.runner.Execute(context.Background(), []string{"touch", filepath.Join(canonicalRootPath, "socket.txt")}, nil, "")
		if err != nil || allowed.ExitCode != 0 {
			t.Fatalf("touch inside worktree: exit=%d err=%v stderr=%q", allowed.ExitCode, err, allowed.Stderr)
		}
		if allowed.SandboxBlockedIPC {
			t.Errorf("touch socket.txt inside worktree set SandboxBlockedIPC: %q", allowed.Stderr)
		}
	})

	t.Run("enabled allows local ipc only", func(t *testing.T) {
		h := makeHarness(t, true)
		requireProbeOK(t, runProbe(t, h, "tcp-listen", nil), "tcp-listen")
		requireProbeOK(t, runProbe(t, h, "tcp-listen-any", nil), "tcp-listen-any")
		requireProbeOK(t, runProbe(t, h, "udp-listen", nil), "udp-listen")
		requireProbeOK(t, runProbe(t, h, "tcp-dial", map[string]string{sandboxProbeAddrEnv: tcpListener.Addr().String()}), "tcp-dial")
		requireProbeOK(t, runProbe(t, h, "pty-open", nil), "pty-open")
		requireProbeOK(t, runProbe(t, h, "unix-bind", map[string]string{sandboxProbePathEnv: filepath.Join(canonicalRootPath, "child.sock")}), "unix-bind")
		requireProbeOK(t, runProbe(t, h, "unix-dial", map[string]string{sandboxProbePathEnv: insideUnixPath}), "unix-dial")

		// External hosts stay blocked and do not produce the local IPC hint
		// because the policy already opted into local IPC.
		requireProbeDenied(t, runProbe(t, h, "tcp-dial-external", nil), "tcp-dial-external", false, "operation not permitted")
		// Unix sockets outside the writable directories stay blocked.
		requireProbeDenied(t, runProbe(t, h, "unix-bind", map[string]string{sandboxProbePathEnv: filepath.Join(canonicalOutside, "child.sock")}), "unix-bind", false, "operation not permitted")
		requireProbeDenied(t, runProbe(t, h, "unix-dial", map[string]string{sandboxProbePathEnv: outsideUnixPath}), "unix-dial", false, "operation not permitted")

		deniedPath := filepath.Join(canonicalOutside, "denied.txt")
		denied, err := h.runner.Execute(context.Background(), []string{"touch", deniedPath}, nil, "")
		if err != nil {
			t.Fatalf("touch outside Execute error: %v", err)
		}
		if denied.ExitCode == 0 || denied.SandboxBlockedIPC {
			t.Fatalf("touch outside with LocalIPC: exit=%d blocked=%v stderr=%q", denied.ExitCode, denied.SandboxBlockedIPC, denied.Stderr)
		}
	})
}
