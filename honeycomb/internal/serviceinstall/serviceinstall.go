// Package serviceinstall installs, removes and reports the per-user service of
// honeycombd: a launchd LaunchAgent on macOS and a systemd user unit on Linux.
//
// Everything it touches belongs to the user who runs it - a file in that
// user's home directory and commands of that user's service manager. Nothing
// here elevates, writes a system-wide unit or installs a launch daemon, because
// the daemon has to run as the person whose keychain, home directory and
// projects it uses; a service that started as another user would be a daemon
// without a person to serve.
package serviceinstall

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Kind names the per-user service manager of one platform.
type Kind string

// The service managers this package knows.
const (
	// KindLaunchd is one LaunchAgent of the user in ~/Library/LaunchAgents.
	KindLaunchd Kind = "launchd"
	// KindSystemd is one unit of the systemd user manager.
	KindSystemd Kind = "systemd-user"
	// KindUnsupported is a platform with neither, where the daemon runs by hand
	// and the caller is told so instead of being handed a half written file.
	KindUnsupported Kind = "unsupported"
)

// DefaultLabel names the service: the launchd label and, with .service added,
// the systemd unit.
const DefaultLabel = "com.honeycomb.daemon"

// DefaultDataDirName is the data directory a service uses when the caller names
// none, relative to the home directory of the user it runs as.
const DefaultDataDirName = ".honeycomb"

// ErrUnsupported reports that the platform has no per-user service manager this
// package can write to.
var ErrUnsupported = errors.New("serviceinstall: this platform has no per-user service manager")

// Detect reports the service manager of the platform the program runs on.
func Detect() Kind {
	return DetectFor(runtime.GOOS)
}

// DetectFor reports the service manager of one GOOS value.
func DetectFor(goos string) Kind {
	switch goos {
	case "darwin":
		return KindLaunchd
	case "linux":
		return KindSystemd
	default:
		return KindUnsupported
	}
}

// Spec is the service of one daemon: which binary runs, with which arguments.
type Spec struct {
	BinaryPath string
	DataDir    string
	Label      string
	Args       []string
}

// Validate checks the spec is complete enough to write a unit from.
func (s Spec) Validate() error {
	if strings.TrimSpace(s.BinaryPath) == "" {
		return errors.New("serviceinstall: the binary path of the daemon is required")
	}
	if !filepath.IsAbs(s.BinaryPath) {
		return fmt.Errorf("serviceinstall: the binary path %q is not absolute", s.BinaryPath)
	}
	if strings.TrimSpace(s.DataDir) == "" {
		return errors.New("serviceinstall: the data directory the service serves is required")
	}
	return nil
}

// label reports the service name the spec runs under.
func (s Spec) label() string {
	if label := strings.TrimSpace(s.Label); label != "" {
		return label
	}
	return DefaultLabel
}

// arguments reports the command line the service starts: the binary and its
// arguments, with the data directory of the daemon appended when the caller did
// not already name one.
func (s Spec) arguments() []string {
	args := append([]string{s.BinaryPath}, s.Args...)
	hasDataDir := false
	for _, arg := range args {
		if arg == "-data-dir" || strings.HasPrefix(arg, "-data-dir=") {
			hasDataDir = true
		}
	}
	if !hasDataDir {
		args = append(args, "-data-dir", s.DataDir)
	}
	return args
}

// Command is one command of a service manager.
type Command struct {
	// Args is the command line: the program first, then its arguments.
	Args []string
	// IgnoreFailure marks a command whose failure is not an error: unloading a
	// service that was never loaded is what a second uninstall finds, and an
	// uninstall that reported it would look like a failure where nothing is
	// wrong.
	IgnoreFailure bool
}

// Plan is everything installing the service of one platform does: the file that
// defines it and the manager commands that load, unload and query it.
type Plan struct {
	// Kind is the service manager the plan speaks to.
	Kind Kind
	// Label is the name of the service.
	Label string
	// UnitPath is the file the plan writes and removes.
	UnitPath string
	// Unit is the content of that file.
	Unit string
	// Install runs after the file is written.
	Install []Command
	// Uninstall runs before the file is removed.
	Uninstall []Command
	// Loaded reports whether the service is loaded right now: the command
	// succeeds with this text in its output.
	Loaded []Command
	// LoadedText is the whole answer a loaded service gives. An empty value
	// means the command succeeding is enough. The comparison is exact, because a
	// unit that answers "inactive" says it is not loaded.
	LoadedText string
}

// Options is one install, uninstall or query request.
type Options struct {
	// Kind is the service manager to write to. Empty means the one of the
	// platform this program runs on.
	Kind Kind
	// HomeDir is the home directory of the user the service belongs to. Empty
	// means the one of the process.
	HomeDir string
	// UID is the user id the launchd domain is named by. Zero means the user id
	// of the process.
	UID int
	// Spec is the daemon the service runs.
	Spec Spec
	// Runner runs the manager commands. Nil runs them for real.
	Runner Runner
}

// resolved is an Options with every default filled in.
type resolved struct {
	kind   Kind
	home   string
	uid    int
	spec   Spec
	runner Runner
}

// resolve fills in the defaults of one request.
func (o Options) resolve(requireSpec bool) (resolved, error) {
	kind := o.Kind
	if kind == "" {
		kind = Detect()
	}
	if kind != KindLaunchd && kind != KindSystemd {
		return resolved{}, ErrUnsupported
	}
	home := strings.TrimSpace(o.HomeDir)
	if home == "" {
		dir, err := os.UserHomeDir()
		if err != nil {
			return resolved{}, fmt.Errorf("serviceinstall: the home directory of this user: %w", err)
		}
		home = dir
	}
	if !filepath.IsAbs(home) {
		return resolved{}, fmt.Errorf("serviceinstall: the home directory %q is not absolute", home)
	}
	uid := o.UID
	if uid <= 0 {
		uid = os.Getuid()
	}
	spec := o.Spec
	spec.BinaryPath = strings.TrimSpace(spec.BinaryPath)
	spec.DataDir = strings.TrimSpace(spec.DataDir)
	if spec.DataDir == "" {
		spec.DataDir = filepath.Join(home, DefaultDataDirName)
	}
	if requireSpec {
		if err := spec.Validate(); err != nil {
			return resolved{}, err
		}
	}
	runner := o.Runner
	if runner == nil {
		runner = CommandRunner{}
	}
	return resolved{kind: kind, home: home, uid: uid, spec: spec, runner: runner}, nil
}

// BuildPlan returns what installing the service of one platform does. It is a
// pure function of its input, so a test can read the unit file of a platform it
// does not run on.
//
// An uninstall or a query uses the plan for its paths and its manager commands
// alone, so its spec may name no daemon at all; Install validates the spec
// before it writes anything (see Spec.Validate).
func BuildPlan(kind Kind, home string, uid int, spec Spec) (Plan, error) {
	switch kind {
	case KindLaunchd:
		return launchdPlan(home, uid, spec), nil
	case KindSystemd:
		return systemdPlan(home, spec), nil
	default:
		return Plan{}, ErrUnsupported
	}
}

// launchdPlan is the LaunchAgent of one daemon: a plist of the user, loaded
// into that user's launchd domain and started when the user logs in.
func launchdPlan(home string, uid int, spec Spec) Plan {
	label := spec.label()
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	logs := filepath.Join(home, "Library", "Logs")
	domain := fmt.Sprintf("gui/%d", uid)
	return Plan{
		Kind:     KindLaunchd,
		Label:    label,
		UnitPath: path,
		Unit:     launchdPlist(label, spec.arguments(), logs),
		Install: []Command{
			// A service that is already loaded is unloaded first: bootstrap
			// refuses a label that is live, and reinstalling has to work.
			{Args: []string{"launchctl", "bootout", domain + "/" + label}, IgnoreFailure: true},
			{Args: []string{"launchctl", "bootstrap", domain, path}},
		},
		Uninstall: []Command{
			{Args: []string{"launchctl", "bootout", domain + "/" + label}, IgnoreFailure: true},
		},
		Loaded: []Command{
			{Args: []string{"launchctl", "print", domain + "/" + label}},
		},
	}
}

// systemdPlan is the user unit of one daemon: a unit file of the systemd user
// manager, enabled for the default target of that user.
func systemdPlan(home string, spec Spec) Plan {
	label := spec.label()
	name := label + ".service"
	path := filepath.Join(home, ".config", "systemd", "user", name)
	return Plan{
		Kind:     KindSystemd,
		Label:    label,
		UnitPath: path,
		Unit:     systemdUnit(spec.arguments()),
		Install: []Command{
			{Args: []string{"systemctl", "--user", "daemon-reload"}},
			{Args: []string{"systemctl", "--user", "enable", "--now", name}},
		},
		Uninstall: []Command{
			{Args: []string{"systemctl", "--user", "disable", "--now", name}, IgnoreFailure: true},
			{Args: []string{"systemctl", "--user", "daemon-reload"}, IgnoreFailure: true},
		},
		Loaded: []Command{
			{Args: []string{"systemctl", "--user", "is-active", name}},
		},
		LoadedText: "active",
	}
}

// launchdPlist renders the LaunchAgent of one daemon. Every path and argument is
// XML escaped, so a home directory with an ampersand in it still writes a plist
// launchd can read.
func launchdPlist(label string, args []string, logs string) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	fmt.Fprintf(&b, "  <key>Label</key>\n  <string>%s</string>\n", xmlEscape(label))
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	for _, arg := range args {
		fmt.Fprintf(&b, "    <string>%s</string>\n", xmlEscape(arg))
	}
	b.WriteString("  </array>\n")
	// The daemon belongs to the user who is logged in: it starts with the
	// session and comes back if it dies.
	b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n  <true/>\n")
	fmt.Fprintf(&b, "  <key>StandardOutPath</key>\n  <string>%s</string>\n", xmlEscape(filepath.Join(logs, "honeycombd.log")))
	fmt.Fprintf(&b, "  <key>StandardErrorPath</key>\n  <string>%s</string>\n", xmlEscape(filepath.Join(logs, "honeycombd.err.log")))
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// systemdUnit renders the user unit of one daemon.
func systemdUnit(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, systemdQuote(arg))
	}
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=HoneyComb daemon\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(quoted, " "))
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

// systemdQuote quotes one argument for ExecStart when it needs quoting: systemd
// splits the line on spaces, so a path with one has to travel quoted.
func systemdQuote(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"\\'$%") {
		return arg
	}
	replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	return "\"" + replacer.Replace(arg) + "\""
}

// xmlEscape escapes text for a plist.
func xmlEscape(text string) string {
	var b strings.Builder
	if err := xml.EscapeText(&b, []byte(text)); err != nil {
		return text
	}
	return b.String()
}

// Status is what one install, uninstall or query reports about the service.
type Status struct {
	// Kind is the service manager the status speaks about.
	Kind Kind `json:"kind"`
	// Label is the name of the service.
	Label string `json:"label"`
	// UnitPath is the file that defines the service.
	UnitPath string `json:"unitPath,omitempty"`
	// Installed reports that the unit file is there.
	Installed bool `json:"installed"`
	// Loaded reports that the service manager has it loaded right now.
	Loaded bool `json:"loaded"`
	// BinaryPath is the daemon the service runs.
	BinaryPath string `json:"binaryPath,omitempty"`
	// DataDir is the data directory the service serves.
	DataDir string `json:"dataDir,omitempty"`
	// HomeDir is the home directory the service belongs to.
	HomeDir string `json:"homeDir,omitempty"`
	// Detail carries what the service manager answered, so a person asking for
	// the status sees why a service is not loaded.
	Detail string `json:"detail,omitempty"`
}

// Install writes the per-user service of one daemon and loads it. A manager
// command that fails puts the machine back where it was: the unit file this
// call wrote is removed again, so an install that failed leaves nothing behind
// that a later boot would try to start.
func Install(ctx context.Context, opts Options) (Status, error) {
	r, err := opts.resolve(true)
	if err != nil {
		return Status{}, err
	}
	plan, err := BuildPlan(r.kind, r.home, r.uid, r.spec)
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(plan.UnitPath), 0o755); err != nil {
		return Status{}, fmt.Errorf("serviceinstall: create %s: %w", filepath.Dir(plan.UnitPath), err)
	}
	if err := os.WriteFile(plan.UnitPath, []byte(plan.Unit), 0o644); err != nil {
		return Status{}, fmt.Errorf("serviceinstall: write %s: %w", plan.UnitPath, err)
	}
	for _, command := range plan.Install {
		if _, err := r.run(ctx, command); err != nil {
			if rmErr := os.Remove(plan.UnitPath); rmErr != nil && !os.IsNotExist(rmErr) {
				return Status{}, fmt.Errorf("serviceinstall: %v (and removing %s failed: %v)", err, plan.UnitPath, rmErr)
			}
			return Status{}, err
		}
	}
	return r.status(ctx, plan)
}

// Uninstall removes the per-user service of one daemon: it is unloaded first,
// so a running daemon stops being restarted by the manager, and the unit file
// is removed after. Removing a service that was never installed is not an
// error, because the state the caller asked for is the state it gets.
func Uninstall(ctx context.Context, opts Options) (Status, error) {
	r, err := opts.resolve(false)
	if err != nil {
		return Status{}, err
	}
	plan, err := BuildPlan(r.kind, r.home, r.uid, r.spec)
	if err != nil {
		return Status{}, err
	}
	for _, command := range plan.Uninstall {
		if _, err := r.run(ctx, command); err != nil && !command.IgnoreFailure {
			return Status{}, err
		}
	}
	if err := os.Remove(plan.UnitPath); err != nil && !os.IsNotExist(err) {
		return Status{}, fmt.Errorf("serviceinstall: remove %s: %w", plan.UnitPath, err)
	}
	return r.status(ctx, plan)
}

// Query reports the per-user service of one daemon: whether its unit file is
// there and whether the service manager has it loaded right now.
func Query(ctx context.Context, opts Options) (Status, error) {
	r, err := opts.resolve(false)
	if err != nil {
		return Status{}, err
	}
	plan, err := BuildPlan(r.kind, r.home, r.uid, r.spec)
	if err != nil {
		return Status{}, err
	}
	return r.status(ctx, plan)
}

// status reads the state of one service from the filesystem and the manager.
func (r resolved) status(ctx context.Context, plan Plan) (Status, error) {
	status := Status{
		Kind:       plan.Kind,
		Label:      plan.Label,
		UnitPath:   plan.UnitPath,
		BinaryPath: r.spec.BinaryPath,
		DataDir:    r.spec.DataDir,
		HomeDir:    r.home,
	}
	if info, err := os.Stat(plan.UnitPath); err == nil && !info.IsDir() {
		status.Installed = true
	} else if err != nil && !os.IsNotExist(err) {
		return Status{}, fmt.Errorf("serviceinstall: read %s: %w", plan.UnitPath, err)
	}
	if !status.Installed {
		// Without a unit file there is nothing for the manager to have loaded,
		// and asking it would only report the same thing in another way.
		return status, nil
	}
	for _, command := range plan.Loaded {
		out, err := r.run(ctx, command)
		if err != nil {
			status.Detail = strings.TrimSpace(out.Stderr)
			return status, nil
		}
		if plan.LoadedText == "" || strings.TrimSpace(out.Stdout) == plan.LoadedText {
			status.Loaded = true
		}
		status.Detail = strings.TrimSpace(out.Stdout)
	}
	return status, nil
}

// run executes one command of a plan and turns a failure into an error that
// says what the manager answered.
func (r resolved) run(ctx context.Context, command Command) (Output, error) {
	out, err := r.runner.Run(ctx, command.Args)
	if err == nil || command.IgnoreFailure {
		return out, nil
	}
	detail := strings.TrimSpace(out.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(out.Stdout)
	}
	if detail == "" {
		return out, fmt.Errorf("serviceinstall: %s: %w", strings.Join(command.Args, " "), err)
	}
	return out, fmt.Errorf("serviceinstall: %s: %w: %s", strings.Join(command.Args, " "), err, detail)
}
