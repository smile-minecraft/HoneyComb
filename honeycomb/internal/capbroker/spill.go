package capbroker

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Layout of the broker-side tool output spill. A result that exceeds the byte
// budget keeps a UTF-8 safe head and tail, and the complete text is written to
// a private file so the caller can still read it back with a file tool.
const (
	// spillDirMode is the permission the spill directory is created with.
	spillDirMode os.FileMode = 0o700
	// spillFileMode is the permission every spill file is created with.
	spillFileMode os.FileMode = 0o600
	// spillRetention is how long a spill file stays on disk before it is pruned.
	spillRetention = 24 * time.Hour
	// spillHeadPercent and spillTailPercent split the byte budget between the
	// leading and trailing context. The remaining budget carries the notice.
	spillHeadPercent = 60
	spillTailPercent = 30
	// spillFilePrefix names finished spill files and spillTempPrefix names the
	// temporary file a spill is written to before it is renamed into place. Only
	// files carrying one of these prefixes are ever pruned.
	spillFilePrefix  = "honeycomb-tool-output-"
	spillTempPrefix  = ".honeycomb-tool-output-"
	spillTempPattern = spillTempPrefix + "*.tmp"
	// spillNameBytes is the amount of randomness in a spill file name.
	spillNameBytes = 8
)

// WithMaxToolResultBytes bounds the byte size of every tool result the firewall
// returns. A non-positive maxBytes disables the bound, which is the default and
// leaves every existing call path untouched. When spillDir is set, the complete
// output of a truncated result is written to a 0600 file in that directory and
// the truncation notice names the file; an empty spillDir keeps only the head
// and tail and reports how many bytes were skipped.
func WithMaxToolResultBytes(maxBytes int, spillDir string) FirewallOption {
	return func(f *Firewall) {
		f.SetMaxToolResultBytes(maxBytes, spillDir)
	}
}

// SetMaxToolResultBytes reconfigures the tool result bound at runtime. A
// non-positive maxBytes disables truncation and spills.
func (f *Firewall) SetMaxToolResultBytes(maxBytes int, spillDir string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if maxBytes <= 0 {
		f.limit = nil
		return
	}
	f.limit = &toolResultLimit{maxBytes: maxBytes, spillDir: strings.TrimSpace(spillDir)}
}

// toolResultLimit is the bound a firewall applies to the results it returns.
// It is immutable once installed, so it can be shared across concurrent calls.
type toolResultLimit struct {
	maxBytes int
	spillDir string
}

// toolResultLimit returns the bound currently installed on the firewall.
func (f *Firewall) toolResultLimit() *toolResultLimit {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.limit
}

// limitToolResult bounds a tool result the firewall is about to return. The
// skill loader is exempt: handing back a complete skill body is its whole point.
func (f *Firewall) limitToolResult(exposedName, toolName string, result ToolResult) ToolResult {
	if exposedName == SkillToolName || toolName == SkillToolName {
		return result
	}
	limit := f.toolResultLimit()
	if limit == nil {
		return result
	}
	return limit.apply(result, f.spillTime())
}

// spillTime is the clock the spill retention window is measured against. It
// shares the firewall clock so tests can age spill files without touching disk
// timestamps.
func (f *Firewall) spillTime() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}

// apply returns result unchanged while its text fits in maxBytes. A larger
// result is rewritten as a UTF-8 safe head, a truncation notice, and a UTF-8
// safe tail; the complete text is spilled to disk first when a spill directory
// is configured.
func (l *toolResultLimit) apply(result ToolResult, now time.Time) ToolResult {
	if l == nil || l.maxBytes <= 0 {
		return result
	}
	total := 0
	for _, block := range result.Content {
		if isTextBlock(block) {
			total += len(block.Text)
		}
	}
	if total <= l.maxBytes {
		return result
	}

	var full strings.Builder
	full.Grow(total)
	for _, block := range result.Content {
		if isTextBlock(block) {
			full.WriteString(block.Text)
		}
	}
	text := full.String()

	headBudget := l.maxBytes * spillHeadPercent / 100
	tailBudget := l.maxBytes * spillTailPercent / 100
	head := trimPartialRuneTail(text[:clampBytes(headBudget, len(text))])
	tail := trimPartialRuneHead(text[clampBytes(len(text)-tailBudget, len(text)):])
	omitted := len(text) - len(head) - len(tail)

	out := ToolResult{IsError: result.IsError}
	content := make([]ToolContent, 0, len(result.Content))
	replaced := false
	for _, block := range result.Content {
		if !isTextBlock(block) {
			content = append(content, block)
			continue
		}
		if replaced {
			// Every text block was folded into the bounded block below.
			continue
		}
		content = append(content, ToolContent{
			Type: "text",
			Text: head + l.notice(len(text), omitted, text, now) + tail,
		})
		replaced = true
	}
	out.Content = content
	return out
}

// notice renders the marker that separates the head from the tail and reports
// the byte count plus, when a spill file exists, the path of the full output.
func (l *toolResultLimit) notice(total, omitted int, text string, now time.Time) string {
	if l.spillDir == "" {
		return fmt.Sprintf("\n... [tool output truncated: %d bytes total, %d bytes omitted, no spill directory configured] ...\n",
			total, omitted)
	}
	path, err := spillToolOutput(l.spillDir, text, now)
	if err != nil {
		return fmt.Sprintf("\n... [tool output truncated: %d bytes total, %d bytes omitted, spill to %s failed: %v] ...\n",
			total, omitted, l.spillDir, err)
	}
	return fmt.Sprintf("\n... [tool output truncated: %d bytes total, %d bytes omitted, full output saved to %s] ...\n",
		total, omitted, path)
}

// spillToolOutput writes content to a private file inside dir and prunes the
// spill files that outlived the retention window.
func spillToolOutput(dir, content string, now time.Time) (string, error) {
	clean := filepath.Clean(dir)
	if err := ensureSpillDir(clean); err != nil {
		return "", err
	}
	path, err := writeSpillFile(clean, content)
	if err != nil {
		return "", err
	}
	pruneSpillFiles(clean, now)
	return path, nil
}

// ensureSpillDir creates dir with 0700 and refuses to spill through a symlink
// or into anything that is not a directory.
func ensureSpillDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("capbroker: spill directory %s is a symlink", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("capbroker: spill path %s is not a directory", dir)
		}
		return nil
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, spillDirMode); err != nil {
			return fmt.Errorf("capbroker: create spill directory: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("capbroker: inspect spill directory: %w", err)
	}
}

// writeSpillFile writes content to an exclusive 0600 temporary file and renames
// it into place, so a reader never observes a partially written spill file.
func writeSpillFile(dir, content string) (string, error) {
	temp, err := os.CreateTemp(dir, spillTempPattern)
	if err != nil {
		return "", fmt.Errorf("capbroker: create spill file: %w", err)
	}
	tempPath := temp.Name()
	renamed := false
	defer func() {
		_ = temp.Close()
		if !renamed {
			_ = os.Remove(tempPath)
		}
	}()

	if err := temp.Chmod(spillFileMode); err != nil {
		return "", fmt.Errorf("capbroker: set spill file mode: %w", err)
	}
	if _, err := temp.WriteString(content); err != nil {
		return "", fmt.Errorf("capbroker: write spill file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		return "", fmt.Errorf("capbroker: sync spill file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("capbroker: close spill file: %w", err)
	}

	suffix, err := spillNameSuffix()
	if err != nil {
		return "", err
	}
	final := filepath.Join(dir, spillFilePrefix+suffix+".log")
	// os.Rename replaces the destination without following a symlink at that
	// path, so a pre-planted link can never redirect the spill.
	if err := os.Rename(tempPath, final); err != nil {
		return "", fmt.Errorf("capbroker: publish spill file: %w", err)
	}
	renamed = true
	return final, nil
}

// spillNameSuffix builds the unique part of a spill file name.
func spillNameSuffix() (string, error) {
	var buf [spillNameBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("capbroker: spill file name: %w", err)
	}
	return time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(buf[:]), nil
}

// pruneSpillFiles removes the spill files and leftover temporary files in dir
// that are older than spillRetention. Only regular files carrying the broker's
// own prefix are touched, so symlinks and foreign files are never followed or
// deleted. Pruning is best effort and never fails a tool call.
func pruneSpillFiles(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-spillRetention)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, spillFilePrefix) && !strings.HasPrefix(name, spillTempPrefix) {
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// isTextBlock reports whether a content block carries text the broker bounds.
func isTextBlock(block ToolContent) bool {
	return block.Type == "" || block.Type == "text"
}

// clampBytes bounds an offset into [0, limit].
func clampBytes(offset, limit int) int {
	switch {
	case offset < 0:
		return 0
	case offset > limit:
		return limit
	default:
		return offset
	}
}

// trimPartialRuneTail drops the bytes of a rune that a head cut left incomplete.
func trimPartialRuneTail(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			return s
		}
		s = s[:len(s)-size]
	}
	return s
}

// trimPartialRuneHead drops the continuation bytes that a tail cut left behind,
// so the tail always starts on a rune boundary.
func trimPartialRuneHead(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			return s
		}
		s = s[size:]
	}
	return s
}
