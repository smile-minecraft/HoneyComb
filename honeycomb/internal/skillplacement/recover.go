package skillplacement

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Recovery reports what a crash recovery cleaned up.
type Recovery struct {
	// Journals lists the journal files that were retired.
	Journals []string `json:"journals"`
	// Staging lists the staging directories that were removed.
	Staging []string `json:"staging"`
	// Errors lists problems that did not stop the rest of the recovery.
	Errors []string `json:"errors,omitempty"`
}

// Recover retires the journals left behind by an interrupted run and removes
// the staging directories they name, so the next sync starts from a clean
// state. Receipts are left alone: they are only ever replaced atomically, so
// the receipt on disk is always a state the account really reached.
//
// A journal is a state file in the data directory, so the folder it names is
// only swept when the caller lists it in allowedTargetDirs: the account skills
// directories it manages. A journal that names any other folder, such as one a
// forged state file pointed at, is reported and the folder is left alone.
func Recover(stateDir string, allowedTargetDirs ...string) (Recovery, error) {
	recovery := Recovery{}
	trimmed := strings.TrimSpace(stateDir)
	if trimmed == "" {
		return recovery, errors.New("skillplacement: state directory is required")
	}
	state, err := filepath.Abs(trimmed)
	if err != nil {
		return recovery, fmt.Errorf("skillplacement: resolve state directory: %w", err)
	}
	allowed := make([]string, 0, len(allowedTargetDirs))
	for _, dir := range allowedTargetDirs {
		resolved, resolveErr := absDir(dir, "managed skills directory")
		if resolveErr != nil {
			return recovery, resolveErr
		}
		allowed = append(allowed, resolved)
	}
	journalDir := filepath.Join(state, journalsDirName)
	entries, err := os.ReadDir(journalDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return recovery, nil
		}
		return recovery, fmt.Errorf("skillplacement: read journal directory: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(journalDir, name)
		journal, readErr := readJournal(path)
		if readErr != nil {
			// A journal that cannot be read cannot name its staging
			// directories, but it must not block the others.
			recovery.Errors = append(recovery.Errors, fmt.Sprintf("%s: %v", path, readErr))
			continue
		}
		if journal.TargetDir != "" {
			if !allowedTargetDir(allowed, journal.TargetDir) {
				recovery.Errors = append(recovery.Errors, fmt.Sprintf("%s: the journal names a folder no caller manages, so it was not swept: %s", path, journal.TargetDir))
			} else if removed, sweepErr := sweepStaging(journal.TargetDir); sweepErr != nil {
				recovery.Staging = append(recovery.Staging, removed...)
				recovery.Errors = append(recovery.Errors, sweepErr.Error())
			} else {
				recovery.Staging = append(recovery.Staging, removed...)
			}
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			recovery.Errors = append(recovery.Errors, fmt.Sprintf("%s: %v", path, removeErr))
			continue
		}
		recovery.Journals = append(recovery.Journals, path)
	}
	// A crash during an atomic state write leaves a temporary file behind.
	// It is never read, so retiring it is always safe.
	for _, dir := range []string{journalsDirName, receiptsDirName} {
		stale, sweepErr := sweepStateTemps(filepath.Join(state, dir))
		recovery.Staging = append(recovery.Staging, stale...)
		if sweepErr != nil {
			recovery.Errors = append(recovery.Errors, sweepErr.Error())
		}
	}
	return recovery, nil
}

// allowedTargetDir reports whether a journal names one of the account skills
// directories the caller manages.
func allowedTargetDir(allowed []string, dir string) bool {
	resolved, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return false
	}
	for _, candidate := range allowed {
		if samePath(candidate, resolved) {
			return true
		}
	}
	return false
}

// sweepStateTemps removes temporary state files left by an interrupted atomic
// write and returns the paths it removed.
func sweepStateTemps(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("skillplacement: scan state directory: %w", err)
	}
	removed := make([]string, 0, 2)
	for _, entry := range entries {
		if entry.IsDir() || !strings.Contains(entry.Name(), tempSuffix) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return removed, fmt.Errorf("skillplacement: remove %s: %w", path, removeErr)
		}
		removed = append(removed, path)
	}
	return removed, nil
}
