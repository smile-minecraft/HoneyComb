package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func TestConnectorInstallRequiresOptIn(t *testing.T) {
	ran := false
	started, _ := connectorDaemon(t, func(context.Context, string, []string) ([]byte, error) {
		ran = true
		return nil, nil
	})
	_, err := started.client.Call(testContext(t), client.MethodACPInstall, map[string]any{"id": "codex"})
	if rpcCode(err) != codeRefused || !strings.Contains(err.Error(), "opt-in") {
		t.Fatalf("acp.install without optIn = %v, want opt-in refusal", err)
	}
	if ran {
		t.Fatal("npm ran without opt-in")
	}
}

func TestConnectorInstallWritesVersionAndPrunesOld(t *testing.T) {
	started, codex := connectorDaemon(t, func(_ context.Context, dir string, _ []string) ([]byte, error) {
		bin := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(bin, "codex-acp"), []byte("bin"), 0o700)
	})
	old := connectorVersionDir(started.dir, "codex", "0.1.0")
	if err := os.MkdirAll(filepath.Join(old, "node_modules", ".bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true, "version": "1.2.3"}, nil)
	if info := waitForConnector(t, codex); !info.Installed || info.InstallError != "" {
		t.Fatalf("codex = %+v, want installed", info)
	}
	installed := connectorVersionDir(started.dir, "codex", "1.2.3")
	if _, err := os.Stat(filepath.Join(installed, "node_modules", ".bin", "codex-acp")); err != nil {
		t.Fatalf("installed binary missing: %v", err)
	}
	record, ok := readConnectorInstall(started.dir, "codex")
	if !ok || record.Version != "1.2.3" {
		t.Fatalf("record = %+v ok=%v, want version 1.2.3", record, ok)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old version folder still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(started.dir, connectorsDirName)); !os.IsNotExist(err) {
		t.Errorf("legacy connectors folder was used: %v", err)
	}
}

func TestConnectorInstallVerifiesSHA256(t *testing.T) {
	payload := []byte("connector-binary")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	started, codex := connectorDaemon(t, func(_ context.Context, dir string, _ []string) ([]byte, error) {
		bin := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(bin, "codex-acp"), payload, 0o700)
	})
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true, "version": "1", "sha256": "deadbeef"}, nil)
	if info := waitForConnector(t, codex); info.InstallError == "" || !strings.Contains(info.InstallError, "sha256") {
		t.Fatalf("codex = %+v, want sha256 mismatch", info)
	}
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true, "version": "2", "sha256": digest}, nil)
	if info := waitForConnector(t, codex); info.InstallError != "" || !info.Installed {
		t.Fatalf("codex = %+v, want installed with the matching digest", info)
	}
}

func TestConnectorInstallArgsUseIgnoreScriptsByDefault(t *testing.T) {
	args := connectorInstallArgs("/tmp/x", []string{"@agentclientprotocol/codex-acp"})
	if !strings.Contains(strings.Join(args, " "), "--ignore-scripts") {
		t.Fatalf("args = %v, want --ignore-scripts", args)
	}
	connectorScriptAllowlist["allowed-pkg"] = true
	defer delete(connectorScriptAllowlist, "allowed-pkg")
	allowed := connectorInstallArgs("/tmp/x", []string{"allowed-pkg"})
	if strings.Contains(strings.Join(allowed, " "), "--ignore-scripts") {
		t.Errorf("allowlisted package args = %v, want scripts allowed", allowed)
	}
}

func TestConnectorExecutableOverride(t *testing.T) {
	started, codex := connectorDaemon(t, func(_ context.Context, dir string, _ []string) ([]byte, error) {
		bin := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(bin, "codex-acp"), []byte("bin"), 0o700)
	})
	override := filepath.Join(t.TempDir(), "my-codex-acp")
	if err := os.WriteFile(override, []byte("bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	call(t, started, client.MethodACPInstall, map[string]any{"id": "codex", "optIn": true, "version": "3", "executable": override}, nil)
	if info := waitForConnector(t, codex); !info.Installed || info.InstallError != "" {
		t.Fatalf("codex = %+v, want installed", info)
	}
	caps, err := started.daemon.agentFor("codex")
	if err != nil {
		t.Fatalf("agentFor(codex) = %v", err)
	}
	if caps.Command != override {
		t.Errorf("Command = %q, want override %q", caps.Command, override)
	}
}
