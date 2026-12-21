package codemode

import (
	"os"
	"path/filepath"
	"time"
)

// spillRetention is how long spill logs stay on disk before a later executor
// sweeps them up. SpillPath is handed back to callers so a spill log is never
// removed while it might still be needed.
const spillRetention = 24 * time.Hour

// spillLogPattern matches the names produced by spillFileName(".log"). Spill
// files with other extensions, directories and foreign files are left alone.
const spillLogPattern = "codemode-*.log"

// pruneExpiredSpillLogs removes top level spill logs in dir whose modification
// time is older than spillRetention. It is best effort: every error is ignored
// and the return value reports how many files were removed.
func pruneExpiredSpillLogs(dir string, now time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := now.Add(-spillRetention)
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if matched, err := filepath.Match(spillLogPattern, name); err != nil || !matched {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed
}
