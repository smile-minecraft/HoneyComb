package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// toolsDirName holds the connectors a person opted into, one version folder
// per agent: <data-dir>/tools/<agent-id>/<version>/.
const toolsDirName = "tools"

// connectorVersionFile records which version is current for an agent.
const connectorVersionFile = "current.json"

// ErrConnectorOptInRequired reports an installation nobody opted into.
var ErrConnectorOptInRequired = errors.New("honeycombd: installing a connector is opt-in")

// connectorScriptAllowlist names the npm packages whose install scripts may
// run. It is empty on purpose: every connector installs with --ignore-scripts,
// so no package runs code at install time. A package proven to need a script
// is added here together with its pinned SHA-256, never by disabling
// --ignore-scripts for every package.
var connectorScriptAllowlist = map[string]bool{}

// connectorPinnedDigests pins the SHA-256 of a connector executable by agent id
// or package name. A package whose digest is pinned is verified after install.
var connectorPinnedDigests = map[string]string{}

func toolsRootDir(dataDir string) string {
	return filepath.Join(dataDir, toolsDirName)
}

// connectorVersionDir is <data-dir>/tools/<agent-id>/<version>/.
func connectorVersionDir(dataDir, agentID, version string) string {
	return filepath.Join(toolsRootDir(dataDir), agentID, safeVersionSegment(version))
}

// safeVersionSegment keeps a version folder inside the tools directory.
func safeVersionSegment(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return "latest"
	}
	var b strings.Builder
	for _, r := range version {
		switch {
		case r >= 97 && r <= 122, r >= 65 && r <= 90, r >= 48 && r <= 57, r == 46, r == 45, r == 95:
			b.WriteRune(r)
		default:
			return "latest"
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "latest"
	}
	return out
}

// connectorInstallRecord is the current.json of one agent.
type connectorInstallRecord struct {
	AgentID     string    `json:"agentId"`
	Version     string    `json:"version"`
	Executable  string    `json:"executable,omitempty"`
	SHA256      string    `json:"sha256,omitempty"`
	InstalledAt time.Time `json:"installedAt"`
}

func connectorCurrentPath(dataDir, agentID string) string {
	return filepath.Join(toolsRootDir(dataDir), agentID, connectorVersionFile)
}

func readConnectorInstall(dataDir, agentID string) (connectorInstallRecord, bool) {
	data, err := os.ReadFile(connectorCurrentPath(dataDir, agentID))
	if err != nil {
		return connectorInstallRecord{}, false
	}
	var rec connectorInstallRecord
	if json.Unmarshal(data, &rec) != nil {
		return connectorInstallRecord{}, false
	}
	return rec, true
}

func writeConnectorInstall(dataDir, agentID string, rec connectorInstallRecord) error {
	dir := filepath.Join(toolsRootDir(dataDir), agentID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := connectorCurrentPath(dataDir, agentID) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, connectorCurrentPath(dataDir, agentID))
}

// connectorInstallArgs builds the npm arguments. --ignore-scripts stays on
// unless every package is on the allowlist, so scripts are never disabled
// globally nor allowed globally.
func connectorInstallArgs(dir string, packages []string) []string {
	args := []string{"install", "--prefix", dir, "--no-audit", "--no-fund", "--loglevel=error"}
	allowScripts := len(packages) > 0
	for _, pkg := range packages {
		if !connectorScriptAllowlist[pkg] {
			allowScripts = false
			break
		}
	}
	if !allowScripts {
		args = append(args, "--ignore-scripts")
	}
	return append(args, packages...)
}

// verifyConnectorDigest checks the installed executable against a pinned
// SHA-256. An empty expected digest skips the check.
func verifyConnectorDigest(dir, executable, expected string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	var candidates []string
	if strings.TrimSpace(executable) != "" {
		candidates = append(candidates, executable)
	}
	binDir := filepath.Join(dir, "node_modules", ".bin")
	if entries, err := os.ReadDir(binDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				candidates = append(candidates, filepath.Join(binDir, entry.Name()))
			}
		}
	}
	if len(candidates) == 0 {
		return errors.New("connector has no executable to verify")
	}
	for _, path := range candidates {
		digest, err := fileSHA256(path)
		if err == nil && strings.EqualFold(digest, expected) {
			return nil
		}
	}
	return fmt.Errorf("connector executable does not match the pinned sha256 %s", expected)
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// pruneConnectorVersions removes every version folder of an agent except the
// current one, so the storage budget never keeps an old connector around.
func pruneConnectorVersions(dataDir, agentID, keep string) ([]string, error) {
	agentDir := filepath.Join(toolsRootDir(dataDir), agentID)
	entries, err := os.ReadDir(agentDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var removed []string
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == keep {
			continue
		}
		path := filepath.Join(agentDir, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return removed, err
		}
		removed = append(removed, path)
	}
	return removed, nil
}

// connectorBinDirs lists the bin directories of every installed connector
// version plus the legacy connectors folder.
func connectorBinDirs(dataDir string) []string {
	dirs := []string{connectorBinDir(dataDir)}
	root := toolsRootDir(dataDir)
	agents, err := os.ReadDir(root)
	if err != nil {
		return dirs
	}
	for _, agent := range agents {
		if !agent.IsDir() {
			continue
		}
		agentDir := filepath.Join(root, agent.Name())
		versions, err := os.ReadDir(agentDir)
		if err != nil {
			continue
		}
		for _, version := range versions {
			if !version.IsDir() {
				continue
			}
			dirs = append(dirs, filepath.Join(agentDir, version.Name(), "node_modules", ".bin"))
		}
	}
	sort.Strings(dirs)
	return dirs
}

// connectorExecutable returns the executable override a person configured for
// an agent, or the empty string.
func connectorExecutable(dataDir, agentID string) string {
	rec, ok := readConnectorInstall(dataDir, agentID)
	if !ok {
		return ""
	}
	return strings.TrimSpace(rec.Executable)
}
