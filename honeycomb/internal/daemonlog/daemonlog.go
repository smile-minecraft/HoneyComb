// Package daemonlog writes the log file a user can attach to a problem report.
//
// It is meant to be passed on, so it says what the daemon did and never what
// anybody wrote: no conversation, no tool input, no file content and no
// credential. Callers log names, ids and errors; an error is cleaned of anything
// that looks like a credential and shortened before it is written.
package daemonlog

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
)

// The size of a log that was not given one.
const (
	DefaultMaxBytes = 5 << 20
	DefaultFiles    = 5
)

// maxErrorRunes bounds one logged error.
const maxErrorRunes = 400

// ErrorKey is the attribute that carries an error. Its value is cleaned.
const ErrorKey = "error"

// Options sizes a log. Zero values select the defaults.
type Options struct {
	// MaxBytes is how large one file may get.
	MaxBytes int64
	// Files is how many files are kept, the current one included.
	Files int
}

// Open appends to the log at path and creates it, with its directory, when it
// is missing. Only the owner can read either. The caller closes the returned
// file after the last record.
func Open(path string, opts Options) (*slog.Logger, io.Closer, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	if opts.Files <= 0 {
		opts.Files = DefaultFiles
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("create the log directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("protect the log directory: %w", err)
	}
	file := &rotatingFile{path: path, opts: opts}
	if err := file.open(0); err != nil {
		return nil, nil, err
	}
	return slog.New(slog.NewTextHandler(file, &slog.HandlerOptions{ReplaceAttr: clean})), file, nil
}

// Discard returns a logger that writes nothing.
func Discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

func clean(_ []string, attr slog.Attr) slog.Attr {
	if attr.Key == ErrorKey {
		return slog.String(ErrorKey, Clean(attr.Value.String()))
	}
	return attr
}

// credentials matches what must not be written down: a cookie, the value behind
// a word that announces a credential, the well-known key prefixes, the user and
// password of a URL, and any long run of letters and digits, which is what a key
// without a prefix looks like.
var credentials = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(set-)?cookie["']?\s*[:=][^\r\n]*`),
	regexp.MustCompile(`//[^\s/?#"'@]+@`),
	regexp.MustCompile(`(?i)\b(bearer|basic)\s+\S+`),
	regexp.MustCompile(`(?i)(key|token|secret|passw(?:or)?d|passphrase|\b(?:pass|pwd|sig|code)|signature|authorization)["']?\s*[:=]\s*("[^"]*"|'[^']*'|["']?[^\s"',&]+)`),
	regexp.MustCompile(`\b(sk|pk|rk|ghp|gho|ghu|ghs|github_pat|xox[a-z]|hf|gsk)[-_][A-Za-z0-9_\-]{6,}`),
	regexp.MustCompile(`\bAIza[A-Za-z0-9_\-]{10,}`),
	regexp.MustCompile(`[A-Za-z0-9_\-+]{32,}={0,2}`),
}

// Clean removes credentials from an error text and shortens it.
func Clean(text string) string {
	for _, pattern := range credentials {
		text = pattern.ReplaceAllString(text, "[removed]")
	}
	if runes := []rune(text); len(runes) > maxErrorRunes {
		text = string(runes[:maxErrorRunes]) + "..."
	}
	return text
}

// rotatingFile is a file that starts over when it is full. The full one is kept
// under a numbered name, and the oldest one makes room for it.
type rotatingFile struct {
	path string
	opts Options

	mu   sync.Mutex
	file *os.File
	size int64
}

// open opens the current file. The caller holds the mutex, or is the only one
// who knows the file.
func (f *rotatingFile) open(extra int) error {
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|extra, 0o600)
	if err != nil {
		return fmt.Errorf("open the log: %w", err)
	}
	info, err := file.Stat()
	if err == nil {
		err = file.Chmod(0o600)
	}
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("open the log: %w", err)
	}
	f.file, f.size = file, info.Size()
	return nil
}

// Write implements io.Writer. One call is one record, which is never split.
func (f *rotatingFile) Write(record []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return 0, os.ErrClosed
	}
	if f.size > 0 && f.size+int64(len(record)) > f.opts.MaxBytes {
		if err := f.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := f.file.Write(record)
	f.size += int64(n)
	return n, err
}

// rotate moves every file one number up and starts an empty one. A file that
// can not be moved is emptied instead: a log that is short beats one that fills
// the disk.
func (f *rotatingFile) rotate() error {
	_ = f.file.Close()
	f.file = nil
	numbered := func(n int) string { return f.path + "." + strconv.Itoa(n) }
	_ = os.Remove(numbered(f.opts.Files - 1))
	for n := f.opts.Files - 2; n >= 1; n-- {
		_ = os.Rename(numbered(n), numbered(n+1))
	}
	if f.opts.Files > 1 {
		_ = os.Rename(f.path, numbered(1))
	}
	return f.open(os.O_TRUNC)
}

// Close implements io.Closer.
func (f *rotatingFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}
