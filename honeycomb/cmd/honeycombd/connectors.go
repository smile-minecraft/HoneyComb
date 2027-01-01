package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const (
	// connectorsDirName holds the ACP connectors honeycombd installed itself,
	// apart from the npm packages of the user.
	connectorsDirName = "connectors"
	// connectorTimeout bounds one installation. The packages bring their own
	// runtimes, which takes a while on a slow line.
	connectorTimeout = 10 * time.Minute
)

// ACP change actions of a connector installation.
const (
	acpActionInstalling    = "installing"
	acpActionInstalled     = "installed"
	acpActionInstallFailed = "install_failed"
)

// connectorBinDir is where npm puts the commands of the installed connectors.
func connectorBinDir(dataDir string) string {
	return filepath.Join(dataDir, connectorsDirName, "node_modules", ".bin")
}

// adoptConnectors extends PATH with the connectors of a data directory. The
// directory need not exist yet: the first installation creates it.
func adoptConnectors(dataDir string) {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	for _, candidate := range connectorBinDirs(dataDir) {
		dir, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	_ = os.Setenv("PATH", strings.Join(dirs, string(filepath.ListSeparator)))
}

// connectorInstalls runs the installations of ACP connectors, one after the
// other: npm does not share a directory with itself.
type connectorInstalls struct {
	// run installs packages into dir and returns what npm said.
	run func(ctx context.Context, npm, dir string, packages []string) ([]byte, error)

	ctx    context.Context
	cancel context.CancelFunc
	wait   sync.WaitGroup
	one    sync.Mutex

	mu      sync.Mutex
	closed  bool
	running map[string]bool
	failed  map[string]string
}

func newConnectorInstalls() *connectorInstalls {
	ctx, cancel := context.WithCancel(context.Background())
	return &connectorInstalls{
		run: runNPM, ctx: ctx, cancel: cancel,
		running: map[string]bool{}, failed: map[string]string{},
	}
}

// state reports whether a connector is being installed, and why the last try
// failed.
func (c *connectorInstalls) state(id string) (running bool, failure string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running[id], c.failed[id]
}

// start installs the connector of an agent in the background. verify checks
// the installation after npm finished and done reports the outcome once the
// state of the connector says how it ended. A connector that is being
// installed is left alone.
func (c *connectorInstalls) start(id, npm, dir string, packages []string, verify func() error, done func(error)) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.running[id] {
		return false
	}
	c.running[id] = true
	delete(c.failed, id)
	c.wait.Add(1)
	go func() {
		defer c.wait.Done()
		c.one.Lock()
		defer c.one.Unlock()
		ctx, cancel := context.WithTimeout(c.ctx, connectorTimeout)
		defer cancel()
		out, err := c.run(ctx, npm, dir, packages)
		if err != nil {
			err = errors.New(npmFailure(out, err))
		} else if verify != nil {
			err = verify()
		}
		c.mu.Lock()
		delete(c.running, id)
		if err != nil {
			c.failed[id] = err.Error()
		} else {
			delete(c.failed, id)
		}
		c.mu.Unlock()
		done(err)
	}()
	return true
}

// close ends the installations and waits for them.
func (c *connectorInstalls) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.wait.Wait()
}

// runNPM installs packages below dir. Their install scripts do not run: the
// connectors need none, and a package that wants one has no business here.
func runNPM(ctx context.Context, npm, dir string, packages []string) ([]byte, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	args := connectorInstallArgs(dir, packages)
	cmd := exec.CommandContext(ctx, npm, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}

// npmFailure says why an installation failed: the first thing npm complained
// about, or the error of the process.
func npmFailure(out []byte, err error) string {
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "npm error"), "npm ERR!"))
		if line == "" || strings.HasPrefix(line, "code ") || strings.HasPrefix(line, "npm warn") {
			continue
		}
		return daemonlog.Clean(line)
	}
	return daemonlog.Clean(err.Error())
}

// handleACPInstall answers acp.install: it installs the connector that lets
// honeycombd drive an agent the user already has. The answer comes at once, the
// outcome with acp.changed.
func (d *Daemon) handleACPInstall(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID         string `json:"id"`
		OptIn      bool   `json:"optIn"`
		Version    string `json:"version"`
		Executable string `json:"executable"`
		SHA256     string `json:"sha256"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	state, err := d.acpState()
	if err != nil {
		return nil, err
	}
	entry, err := state.registry.Lookup(strings.TrimSpace(p.ID))
	if err != nil {
		return nil, notFound("the agent %q is not known", p.ID)
	}
	if entry.Connector == nil {
		return nil, invalidParams("%s has no connector to install", entry.DisplayName)
	}
	lookPath := d.lookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if _, _, entry.Installed = entry.ResolveCommand(lookPath); entry.Installed {
		return d.acpAgentInfo(state, entry), nil
	}
	npm, err := lookPath("npm")
	if err != nil {
		return nil, &gateway.RPCError{Code: codeRefused, Message: "the connector needs Node.js, and npm was not found; install Node.js from https://nodejs.org and try again"}
	}
	if !p.OptIn {
		return nil, &gateway.RPCError{Code: codeRefused, Message: "installing the connector is opt-in: send optIn true to install it into the data directory"}
	}
	version := safeVersionSegment(p.Version)
	dir := connectorVersionDir(d.cfg.DataDir, entry.ID, version)
	expectedSHA := strings.TrimSpace(p.SHA256)
	if expectedSHA == "" {
		expectedSHA = connectorPinnedDigests[entry.ID]
	}
	if expectedSHA == "" {
		for _, pkg := range entry.Connector.Packages {
			if pinned := connectorPinnedDigests[pkg]; pinned != "" {
				expectedSHA = pinned
				break
			}
		}
	}
	executable := strings.TrimSpace(p.Executable)
	if executable != "" {
		if info, statErr := os.Stat(executable); statErr != nil || info.IsDir() {
			return nil, invalidParams("the executable override %q does not exist", executable)
		}
	}
	started := d.connectors.start(entry.ID, npm, dir, entry.Connector.Packages, func() error {
		if err := verifyConnectorDigest(dir, executable, expectedSHA); err != nil {
			// An installation that did not match its pinned digest is thrown
			// away, so a binary nobody verified never reads as installed.
			_ = os.RemoveAll(dir)
			return err
		}
		record := connectorInstallRecord{AgentID: entry.ID, Version: version, Executable: executable, SHA256: expectedSHA, InstalledAt: d.cfg.Now()}
		if err := writeConnectorInstall(d.cfg.DataDir, entry.ID, record); err != nil {
			return err
		}
		_, _ = pruneConnectorVersions(d.cfg.DataDir, entry.ID, version)
		return nil
	}, func(err error) {
		event := acpChangeEvent{Action: acpActionInstalled, ID: entry.ID}
		if err != nil {
			event.Action = acpActionInstallFailed
			d.logger.Error("connector not installed", "agent", entry.ID, daemonlog.ErrorKey, err)
		} else {
			d.logger.Info("connector installed", "agent", entry.ID)
		}
		// Its own copy: the answer to the request still reads entry.
		installed := entry
		_, _, installed.Installed = installed.ResolveCommand(d.lookPath)
		if !installed.Installed && executable != "" {
			installed.Installed = true
		}
		info := d.acpAgentInfo(state, installed)
		event.Agent = &info
		d.publish(eventACPChanged, event)
	})
	info := d.acpAgentInfo(state, entry)
	if started {
		d.publish(eventACPChanged, acpChangeEvent{Action: acpActionInstalling, ID: entry.ID, Agent: &info})
	}
	return info, nil
}

// connectorInfo adds to the read model of an agent what is known about its
// connector.
func (d *Daemon) connectorInfo(info *client.ACPAgentInfo, entry acp.RegistryEntry) {
	info.NeedsConnector = true
	info.AgentFound = d.commandInstalled(entry.Connector.CLI)
	info.AgentHint = entry.Connector.CLIHint
	if override := connectorExecutable(d.cfg.DataDir, info.ID); override != "" {
		info.Installed = true
	}
	info.Installing, info.InstallError = d.connectors.state(info.ID)
	if !info.Installed && !info.Installing && info.InstallError == "" {
		// The installation may have ended after the caller looked for the
		// connector, which must not read as neither installed nor on its way.
		_, _, info.Installed = entry.ResolveCommand(d.lookPath)
	}
}
