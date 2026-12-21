package acp

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// IsolationTempPrefix is the name prefix of every temporary isolated MCP
// configuration directory a client creates below its temp root.
const IsolationTempPrefix = "honeycomb-acp-mcp-"

// IsolationTempRetention is how long a leftover isolated MCP configuration
// directory may stay in a temp root. A host that owns the temp root sweeps the
// directories that outlived it when it boots, so a provider process that was
// killed never grows that root without bound.
const IsolationTempRetention = 24 * time.Hour

// IsolationTempRootPerm is the mode of the temp root a host creates for the
// isolated MCP configurations. Only the user that runs the host reaches it.
const IsolationTempRootPerm = os.FileMode(0o700)

// PrepareIsolationTempRoot creates root with owner-only permissions when it is
// missing and sweeps the isolated MCP configuration directories below it that
// are older than maxAge.
//
// The sweep is best effort: a directory that cannot be removed only costs disk
// space, so its failure is ignored. Only a failure to create root is reported,
// because a host that cannot create its own temp root would otherwise keep
// writing isolated configurations into os.TempDir().
func PrepareIsolationTempRoot(root string, maxAge time.Duration, now time.Time) error {
	if err := os.MkdirAll(root, IsolationTempRootPerm); err != nil {
		return err
	}
	SweepIsolationTemp(root, maxAge, now)
	return nil
}

// SweepIsolationTemp removes the directories directly below root that a client
// of this package left behind: an entry whose name carries IsolationTempPrefix
// and whose modification time is older than maxAge. It reports how many
// directories it removed.
//
// Only the top level of root is read. An entry that is not a directory is kept,
// and a symlink is neither followed nor removed, so the sweep can never reach
// outside root. Anything else in root belongs to somebody else and is left
// alone, and a failure to read root reports no removal instead of an error.
func SweepIsolationTemp(root string, maxAge time.Duration, now time.Time) int {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	removed := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), IsolationTempPrefix) {
			continue
		}
		// ReadDir reports the link itself and IsDir is false for a symlink, so
		// the sweep never walks into a directory that lives outside root.
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			continue
		}
		removed++
	}
	return removed
}
