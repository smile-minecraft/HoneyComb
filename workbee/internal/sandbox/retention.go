package sandbox

import (
	"os"
	"path/filepath"
	"time"
)

// spillRetention is how long spill logs stay on disk before a later runner
// sweeps them up. SpillPath is handed back to callers so a spill log is never
// removed while it might still be needed.
const spillRetention = 24 * time.Hour

// spillLogPatterns lists the file name shapes created by NewSpillBuffer with
// the stdout and stderr prefixes. The spill directory doubles as the child
// TMPDIR during Execute, so only files matching these shapes may ever be
// removed.
var spillLogPatterns = []string{"workbee-stdout-*.log", "workbee-stderr-*.log"}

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
		if !matchesSpillLog(name) {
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

// matchesSpillLog reports whether name matches one of spillLogPatterns.
func matchesSpillLog(name string) bool {
	for _, pattern := range spillLogPatterns {
		if matched, err := filepath.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}
