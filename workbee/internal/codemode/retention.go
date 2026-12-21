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

// spillLogPatterns match the names produced by spillFileName(".log"), the
// complete captured output, and spillFileName(".json"), the structured spill of
// a tool result. Spill files with other extensions, directories and foreign
// files are left alone.
var spillLogPatterns = []string{"codemode-*.log", "codemode-*.json"}

// spillLogName reports whether name is one of the spill file names this package
// writes.
func spillLogName(name string) bool {
	for _, pattern := range spillLogPatterns {
		matched, err := filepath.Match(pattern, name)
		if err == nil && matched {
			return true
		}
	}
	return false
}

// pruneExpiredSpillLogs removes top level spill files in dir whose modification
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
		if !spillLogName(name) {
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
