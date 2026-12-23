package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func TestShellPathReadsPastStartupNoise(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the user PATH is not read from a shell on Windows")
	}
	shell := filepath.Join(t.TempDir(), "shell")
	script := "#!/bin/sh\necho 'welcome back'\nPATH=/opt/tools:/usr/bin\nshift\neval \"$1\"\necho bye\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := shellPath(shell); got != "/opt/tools:/usr/bin" {
		t.Errorf("shellPath = %q", got)
	}
	for _, broken := range []string{"", "zsh", "/no/such/shell", "/usr/bin/false"} {
		if got := shellPath(broken); got != "" {
			t.Errorf("shellPath(%q) = %q", broken, got)
		}
	}
}

func TestMergePathKeepsTheOrderAndAddsWhatIsMissing(t *testing.T) {
	present, missing := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	separator := string(filepath.ListSeparator)
	got := mergePath(strings.Join([]string{"/usr/bin", "/bin"}, separator), []string{"/bin", present, "relative", missing, present})
	if want := strings.Join([]string{"/usr/bin", "/bin", present}, separator); got != want {
		t.Errorf("mergePath = %q, want %q", got, want)
	}
}

// ownDaemonDir acts as if the daemon ran from a directory of its own. It
// reports that directory, which holds the executable the lookup starts from.
func ownDaemonDir(t *testing.T) string {
	t.Helper()
	// The daemon reports the directory it really runs from.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(dir, programFile("honeycombd"))
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	previous := executablePath
	executablePath = func() (string, error) { return self, nil }
	t.Cleanup(func() { executablePath = previous })
	return dir
}

// installProgram writes an executable program into dir and reports its path.
func installProgram(t *testing.T, dir string, name string) string {
	t.Helper()
	path := filepath.Join(dir, programFile(name))
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBundledWorkbeeWinsOverAnInstalledOne(t *testing.T) {
	own := ownDaemonDir(t)
	bundled := installProgram(t, own, "workbee")
	installedDir := t.TempDir()
	installProgram(t, installedDir, "workbee")
	// The daemon directory decides workbee alone: a command of its own is not
	// something the daemon carries, so PATH keeps deciding where it comes from.
	otherOwn := installProgram(t, own, "claude-agent-acp")
	installedOther := installProgram(t, installedDir, "claude-agent-acp")
	t.Setenv("PATH", installedDir)

	got, err := daemonLookPath("workbee")
	if err != nil || got != bundled {
		t.Fatalf("daemonLookPath(workbee) = %q, %v, want the bundled copy %q", got, err, bundled)
	}
	if got, err := daemonLookPath("claude-agent-acp"); err != nil || got != installedOther {
		t.Fatalf("daemonLookPath(claude-agent-acp) = %q, %v, want the copy on PATH %q (not %q)", got, err, installedOther, otherOwn)
	}
}

func TestWorkbeeOnPATHIsUsedWithoutABundledCopy(t *testing.T) {
	ownDaemonDir(t)
	installedDir := t.TempDir()
	installed := installProgram(t, installedDir, "workbee")
	t.Setenv("PATH", installedDir)

	got, err := daemonLookPath("workbee")
	if err != nil || got != installed {
		t.Fatalf("daemonLookPath(workbee) = %q, %v, want the copy on PATH %q", got, err, installed)
	}
}

func TestABundledWorkbeeMustBeExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit to clear")
	}
	own := ownDaemonDir(t)
	if err := os.WriteFile(filepath.Join(own, "workbee"), []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	installedDir := t.TempDir()
	installed := installProgram(t, installedDir, "workbee")
	t.Setenv("PATH", installedDir)

	got, err := daemonLookPath("workbee")
	if err != nil || got != installed {
		t.Fatalf("daemonLookPath(workbee) = %q, %v, want the copy on PATH %q", got, err, installed)
	}
}

func TestTheBundledWorkbeeIsLaunchedByPath(t *testing.T) {
	own := ownDaemonDir(t)
	bundled := installProgram(t, own, "workbee")

	if got := launchCommand("workbee"); got != bundled {
		t.Errorf("launchCommand(workbee) = %q, want the bundled copy %q", got, bundled)
	}
	if got := launchCommand("claude-agent-acp"); got != "claude-agent-acp" {
		t.Errorf("launchCommand(claude-agent-acp) = %q, want the bare command", got)
	}
}

func TestASessionLaunchesTheBundledWorkbee(t *testing.T) {
	own := ownDaemonDir(t)
	bundled := installProgram(t, own, "workbee")
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = daemonLookPath

	caps, err := started.daemon.agentFor("workbee")
	if err != nil {
		t.Fatalf("agentFor(workbee) = %v", err)
	}
	if caps.Command != bundled {
		t.Fatalf("agentFor(workbee).Command = %q, want the bundled copy %q", caps.Command, bundled)
	}
	if !slices.Equal(caps.Args, []string{"acp"}) {
		t.Fatalf("agentFor(workbee).Args = %v, want [acp]", caps.Args)
	}
	// acp.list reports the agent installed from the same answer the launch
	// reads, so the agent is offered and launched as one thing.
	var agents []client.ACPAgentInfo
	call(t, started, client.MethodACPList, nil, &agents)
	info, ok := acpAgentByID(agents, "workbee")
	if !ok {
		t.Fatalf("acp.list = %+v, want the workbee agent", agents)
	}
	if !info.Installed {
		t.Errorf("acp.list reported workbee as not installed, want it installed from %q", bundled)
	}
}

func TestProgramFileUsesTheWindowsSuffix(t *testing.T) {
	want := "workbee"
	if runtime.GOOS == "windows" {
		want = "workbee.exe"
	}
	if got := programFile("workbee"); got != want {
		t.Errorf("programFile(workbee) = %q, want %q", got, want)
	}
}

func TestOwnDirectoryIsSearchedLast(t *testing.T) {
	first := t.TempDir()
	t.Setenv("PATH", first)
	adoptOwnPath()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		t.Fatal(err)
	}
	if got, want := os.Getenv("PATH"), first+string(filepath.ListSeparator)+filepath.Dir(self); got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
}
