package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// connectorDaemon has Codex and npm, and no connector until an installation
// puts one there.
func connectorDaemon(t *testing.T, run func(ctx context.Context, dir string, packages []string) ([]byte, error)) (*testDaemon, func() client.ACPAgentInfo) {
	t.Helper()
	started := startTestDaemon(t, nil)
	d := started.daemon
	d.lookPath = func(command string) (string, error) {
		for _, bin := range connectorBinDirs(started.dir) {
			if _, err := os.Stat(filepath.Join(bin, command)); err == nil {
				return command, nil
			}
		}
		return acpLookPath("codex", "npm")(command)
	}
	d.connectors.run = func(ctx context.Context, npm, dir string, packages []string) ([]byte, error) {
		if npm != "/usr/local/bin/npm" {
			t.Errorf("npm = %q", npm)
		}
		return run(ctx, dir, packages)
	}
	return started, func() client.ACPAgentInfo {
		t.Helper()
		var agents []client.ACPAgentInfo
		call(t, started, client.MethodACPList, nil, &agents)
		codex, _ := acpAgentByID(agents, "codex")
		return codex
	}
}

func waitForConnector(t *testing.T, codex func() client.ACPAgentInfo) client.ACPAgentInfo {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		if info := codex(); !info.Installing {
			return info
		}
		if time.Now().After(deadline) {
			t.Fatal("the installation never ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestInstallingAConnector(t *testing.T) {
	release := make(chan struct{})
	started, codex := connectorDaemon(t, func(_ context.Context, dir string, packages []string) ([]byte, error) {
		<-release
		if !reflect.DeepEqual(packages, []string{"@agentclientprotocol/codex-acp"}) {
			t.Errorf("packages = %q", packages)
		}
		bin := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(bin, "codex-acp"), nil, 0o700)
	})
	if info := codex(); info.Installed || !info.NeedsConnector || !info.AgentFound || info.Installing {
		t.Fatalf("codex = %+v, want the agent without its connector", info)
	}
	if _, err := started.daemon.agentFor("codex"); err == nil || !strings.Contains(err.Error(), "connector is missing") {
		t.Errorf("a turn is refused with %v, want it to name the connector", err)
	}
	for range 2 {
		var info client.ACPAgentInfo
		call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}, &info)
		if !info.Installing || info.Installed {
			t.Errorf("answer = %+v, want an installation at work", info)
		}
	}
	close(release)
	if info := waitForConnector(t, codex); !info.Installed || info.InstallError != "" {
		t.Errorf("codex = %+v, want it installed", info)
	}
	if _, err := started.daemon.agentFor("codex"); err != nil {
		t.Errorf("agentFor(codex) = %v", err)
	}
}

// TestAnInstallationThatEndsWhileTheListIsMade ends the installation right
// after the list looked for the connector and before it asks what is going on.
func TestAnInstallationThatEndsWhileTheListIsMade(t *testing.T) {
	release := make(chan struct{})
	started, codex := connectorDaemon(t, func(_ context.Context, dir string, _ []string) ([]byte, error) {
		<-release
		bin := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(bin, "codex-acp"), nil, 0o700)
	})
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}, nil)
	d := started.daemon
	look := d.lookPath
	var once sync.Once
	d.lookPath = func(command string) (string, error) {
		path, err := look(command)
		if command == "codex-acp" {
			once.Do(func() {
				close(release)
				for running := true; running; time.Sleep(time.Millisecond) {
					running, _ = d.connectors.state("codex")
				}
			})
		}
		return path, err
	}
	if info := codex(); !info.Installed || info.Installing {
		t.Errorf("codex = %+v, want it installed", info)
	}
}

func TestAConnectorThatFailsSaysWhy(t *testing.T) {
	tries := 0
	started, codex := connectorDaemon(t, func(context.Context, string, []string) ([]byte, error) {
		tries++
		if tries > 1 {
			return nil, nil
		}
		return []byte("npm error code ENOTFOUND\nnpm error network request to https://registry.npmjs.org failed\n"), errors.New("exit status 1")
	})
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}, nil)
	if info := waitForConnector(t, codex); info.Installed || info.InstallError != "network request to https://registry.npmjs.org failed" {
		t.Errorf("codex = %+v, want the reason of npm", info)
	}
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}, nil)
	if info := waitForConnector(t, codex); info.InstallError != "" {
		t.Errorf("codex = %+v, want the old reason gone", info)
	}
}

func TestInstallRefusals(t *testing.T) {
	started, _ := connectorDaemon(t, func(context.Context, string, []string) ([]byte, error) {
		t.Error("npm ran")
		return nil, nil
	})
	ctx := testContext(t)
	for id, code := range map[string]int{"nobody": codeNotFound, "opencode": codeInvalidParams} {
		if _, err := started.client.Call(ctx, client.MethodACPInstall, map[string]string{"id": id}); rpcCode(err) != code {
			t.Errorf("acp.install %s = %v, want code %d", id, err, code)
		}
	}
	started.daemon.lookPath = acpLookPath("codex")
	if _, err := started.client.Call(ctx, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}); rpcCode(err) != codeRefused || !strings.Contains(err.Error(), "nodejs.org") {
		t.Errorf("acp.install without npm = %v, want where to get it", err)
	}
	if !remoteMethodMissing(t, started.daemon.RemoteHandler(), started, client.MethodACPInstall) {
		t.Error("a paired device can install programs")
	}
}

// TestClosingEndsAnInstallation proves that the daemon does not wait for npm.
func TestClosingEndsAnInstallation(t *testing.T) {
	started, _ := connectorDaemon(t, func(ctx context.Context, _ string, _ []string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true}, nil)
	if err := started.daemon.Close(testContext(t)); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorsJoinThePath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", strings.Join([]string{"/usr/bin", "/bin"}, string(filepath.ListSeparator)))
	adoptConnectors(dir)
	adoptConnectors(dir)
	want := strings.Join([]string{"/usr/bin", "/bin", connectorBinDir(dir)}, string(filepath.ListSeparator))
	if got := os.Getenv("PATH"); got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
}
