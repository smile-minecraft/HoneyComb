package serviceinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeRunner records every command the manager would run and answers the ones
// the test cares about. Installing a service in a test never reaches the real
// launchd or systemd of the machine running it.
type fakeRunner struct {
	mu     sync.Mutex
	ran    [][]string
	handle func(args []string) (Output, error)
}

func (f *fakeRunner) Run(_ context.Context, args []string) (Output, error) {
	f.mu.Lock()
	f.ran = append(f.ran, append([]string(nil), args...))
	f.mu.Unlock()
	if f.handle != nil {
		return f.handle(args)
	}
	return Output{}, nil
}

// commands reports the command lines the runner was asked to run.
func (f *fakeRunner) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.ran))
	for _, args := range f.ran {
		out = append(out, strings.Join(args, " "))
	}
	return out
}

// tempHome is the home directory of one user of a test.
func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	return home
}

// The macOS service is a LaunchAgent of the user: its plist lives in the home
// directory, names the daemon and its data directory, and is loaded into the
// launchd domain of that user.
func TestInstallLaunchdWritesAPlistAndLoadsIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	runner := &fakeRunner{}
	status, err := Install(context.Background(), Options{
		Kind:    KindLaunchd,
		HomeDir: home,
		UID:     501,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	path := filepath.Join(home, "Library", "LaunchAgents", DefaultLabel+".plist")
	if !status.Installed || !status.Loaded {
		t.Fatalf("status = %+v, want the service installed and loaded", status)
	}
	if status.UnitPath != path {
		t.Fatalf("unit path = %q, want %q", status.UnitPath, path)
	}
	if status.DataDir != filepath.Join(home, DefaultDataDirName) {
		t.Fatalf("data dir = %q, want the default inside the home directory", status.DataDir)
	}
	unit, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the plist: %v", err)
	}
	text := string(unit)
	for _, want := range []string{
		"<key>Label</key>",
		"<string>" + DefaultLabel + "</string>",
		"<string>/usr/local/bin/honeycombd</string>",
		"<string>-data-dir</string>",
		"<string>" + filepath.Join(home, DefaultDataDirName) + "</string>",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plist = %s, want it to contain %q", text, want)
		}
	}
	commands := runner.commands()
	if len(commands) != 3 {
		t.Fatalf("commands = %v, want bootout, bootstrap and the load query", commands)
	}
	if want := "launchctl bootout gui/501/" + DefaultLabel; commands[0] != want {
		t.Errorf("first command = %q, want %q", commands[0], want)
	}
	if want := "launchctl bootstrap gui/501 " + path; commands[1] != want {
		t.Errorf("second command = %q, want %q", commands[1], want)
	}
	if want := "launchctl print gui/501/" + DefaultLabel; commands[2] != want {
		t.Errorf("third command = %q, want %q", commands[2], want)
	}
}

// An install whose manager command fails leaves nothing behind: the plist this
// call wrote is gone again, so the next boot starts a daemon nobody asked for
// no longer.
func TestInstallRollsBackWhenTheManagerRefuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	refused := errors.New("exit status 1")
	runner := &fakeRunner{handle: func(args []string) (Output, error) {
		if len(args) > 1 && args[1] == "bootstrap" {
			return Output{Stderr: "Bootstrap failed: 5: Input/output error"}, refused
		}
		return Output{}, nil
	}}
	_, err := Install(context.Background(), Options{
		Kind:    KindLaunchd,
		HomeDir: home,
		UID:     501,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	})
	if err == nil {
		t.Fatal("install = nil error, want the refusal of the manager")
	}
	if !strings.Contains(err.Error(), "Bootstrap failed") {
		t.Errorf("install error = %v, want what the manager answered", err)
	}
	path := filepath.Join(home, "Library", "LaunchAgents", DefaultLabel+".plist")
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("the plist is still there after a failed install: %v", statErr)
	}
}

// Uninstalling unloads the service first and removes its plist after. Running
// it again is not an error, because a service that is not there is what the
// caller asked for.
func TestUninstallLaunchdRemovesThePlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	runner := &fakeRunner{}
	opts := Options{
		Kind:    KindLaunchd,
		HomeDir: home,
		UID:     501,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	}
	if _, err := Install(context.Background(), opts); err != nil {
		t.Fatalf("install: %v", err)
	}
	runner.ran = nil
	status, err := Uninstall(context.Background(), opts)
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if status.Installed || status.Loaded {
		t.Fatalf("status after uninstall = %+v, want nothing installed", status)
	}
	commands := runner.commands()
	if len(commands) != 1 || commands[0] != "launchctl bootout gui/501/"+DefaultLabel {
		t.Fatalf("uninstall commands = %v, want the bootout alone", commands)
	}
	if _, err := Uninstall(context.Background(), opts); err != nil {
		t.Fatalf("second uninstall = %v, want nil", err)
	}
}

// A plist that is there but not loaded is reported as exactly that: a person
// asking for the status learns which half of the install is missing.
func TestQueryReportsInstalledButNotLoaded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	runner := &fakeRunner{handle: func(args []string) (Output, error) {
		if len(args) > 1 && args[1] == "print" {
			return Output{Stderr: "Could not find service"}, errors.New("exit status 113")
		}
		return Output{}, nil
	}}
	opts := Options{
		Kind:    KindLaunchd,
		HomeDir: home,
		UID:     501,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	}
	if _, err := Install(context.Background(), opts); err != nil {
		t.Fatalf("install: %v", err)
	}
	status, err := Query(context.Background(), opts)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !status.Installed || status.Loaded {
		t.Fatalf("status = %+v, want installed but not loaded", status)
	}
	if !strings.Contains(status.Detail, "Could not find service") {
		t.Errorf("status detail = %q, want what the manager answered", status.Detail)
	}
}

// A data directory nobody installed the service for is not reported as loaded,
// and the manager is not asked about a service that has no unit file.
func TestQueryWithoutAUnitFileAsksNobody(t *testing.T) {
	home := tempHome(t)
	runner := &fakeRunner{}
	status, err := Query(context.Background(), Options{
		Kind:    KindLaunchd,
		HomeDir: home,
		UID:     501,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if status.Installed || status.Loaded {
		t.Fatalf("status = %+v, want nothing installed", status)
	}
	if commands := runner.commands(); len(commands) != 0 {
		t.Fatalf("commands = %v, want none", commands)
	}
}

// The Linux service is a unit of the systemd user manager: its file carries the
// daemon as ExecStart and a data directory with a space in it travels quoted.
func TestInstallSystemdWritesAUserUnit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	dataDir := filepath.Join(home, "Application Support", "HoneyComb")
	runner := &fakeRunner{handle: func(args []string) (Output, error) {
		if len(args) > 2 && args[2] == "is-active" {
			return Output{Stdout: "active\n"}, nil
		}
		return Output{}, nil
	}}
	status, err := Install(context.Background(), Options{
		Kind:    KindSystemd,
		HomeDir: home,
		Spec: Spec{
			BinaryPath: "/usr/local/bin/honeycombd",
			DataDir:    dataDir,
		},
		Runner: runner,
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	path := filepath.Join(home, ".config", "systemd", "user", DefaultLabel+".service")
	if status.UnitPath != path || !status.Installed || !status.Loaded {
		t.Fatalf("status = %+v, want the unit installed and loaded", status)
	}
	unit, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the unit: %v", err)
	}
	text := string(unit)
	wantExec := "ExecStart=/usr/local/bin/honeycombd -data-dir \"" + dataDir + "\""
	if !strings.Contains(text, wantExec) {
		t.Errorf("unit = %s, want it to contain %q", text, wantExec)
	}
	if !strings.Contains(text, "[Install]") || !strings.Contains(text, "WantedBy=default.target") {
		t.Errorf("unit = %s, want it enabled for the default target of the user", text)
	}
	commands := runner.commands()
	if len(commands) != 3 {
		t.Fatalf("commands = %v, want daemon-reload, enable and the load query", commands)
	}
	if commands[0] != "systemctl --user daemon-reload" {
		t.Errorf("first command = %q", commands[0])
	}
	if commands[1] != "systemctl --user enable --now "+DefaultLabel+".service" {
		t.Errorf("second command = %q", commands[1])
	}
}

// A unit that is there while the manager answers "inactive" is not loaded:
// active is the word a loaded user unit answers with.
func TestQuerySystemdReadsTheManagerAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launchd and systemd user managers only exist on Unix")
	}
	home := tempHome(t)
	state := "active"
	runner := &fakeRunner{handle: func(args []string) (Output, error) {
		if len(args) > 2 && args[2] == "is-active" {
			return Output{Stdout: state + "\n"}, nil
		}
		return Output{}, nil
	}}
	opts := Options{
		Kind:    KindSystemd,
		HomeDir: home,
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  runner,
	}
	if _, err := Install(context.Background(), opts); err != nil {
		t.Fatalf("install: %v", err)
	}
	status, err := Query(context.Background(), opts)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !status.Installed || !status.Loaded {
		t.Fatalf("status = %+v, want the active unit loaded", status)
	}
	state = "inactive"
	status, err = Query(context.Background(), opts)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if status.Loaded {
		t.Fatalf("status = %+v, want an inactive unit reported as not loaded", status)
	}
}

// A platform with no per-user service manager is refused instead of being given
// a file nothing would read.
func TestUnsupportedPlatformIsRefused(t *testing.T) {
	if DetectFor("darwin") != KindLaunchd || DetectFor("linux") != KindSystemd {
		t.Fatal("DetectFor does not know the two platforms this package writes to")
	}
	if got := DetectFor("windows"); got != KindUnsupported {
		t.Fatalf("DetectFor(windows) = %q, want %q", got, KindUnsupported)
	}
	_, err := Install(context.Background(), Options{
		Kind:    KindUnsupported,
		HomeDir: tempHome(t),
		Spec:    Spec{BinaryPath: "/usr/local/bin/honeycombd"},
		Runner:  &fakeRunner{},
	})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("install error = %v, want ErrUnsupported", err)
	}
}

// A spec that names no daemon or a relative one is refused before anything is
// written: a service that cannot start is not worth installing.
func TestSpecIsValidatedBeforeAnythingIsWritten(t *testing.T) {
	home := tempHome(t)
	cases := []struct {
		name string
		spec Spec
	}{
		{"no binary", Spec{DataDir: "/home/person/.honeycomb"}},
		{"relative binary", Spec{BinaryPath: "honeycombd", DataDir: "/home/person/.honeycomb"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{}
			_, err := Install(context.Background(), Options{
				Kind:    KindLaunchd,
				HomeDir: home,
				UID:     501,
				Spec:    tc.spec,
				Runner:  runner,
			})
			if err == nil {
				t.Fatalf("install = nil error, want the invalid spec refused")
			}
			if commands := runner.commands(); len(commands) != 0 {
				t.Fatalf("commands = %v, want none", commands)
			}
		})
	}
}

// A home directory with an ampersand in it still writes a plist launchd can
// read, and a service label is carried to the unit path unchanged.
func TestPlistEscapesTheHomeDirectory(t *testing.T) {
	plan, err := BuildPlan(KindLaunchd, "/Users/a&b", 501, Spec{
		BinaryPath: "/usr/local/bin/honeycombd",
		DataDir:    "/Users/a&b/.honeycomb",
		Label:      "com.honeycomb.daemon",
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if strings.Contains(plan.Unit, "a&b") {
		t.Errorf("plist = %s, want the ampersand escaped", plan.Unit)
	}
	if !strings.Contains(plan.Unit, "a&amp;b") {
		t.Errorf("plist = %s, want the escaped path in it", plan.Unit)
	}
	if !strings.HasSuffix(plan.UnitPath, "com.honeycomb.daemon.plist") {
		t.Errorf("unit path = %q, want the labelled plist", plan.UnitPath)
	}
}
