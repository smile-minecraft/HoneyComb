// Package daemonlog writes the log file a user can attach to a problem report.
//
// It is meant to be passed on, so it says what the daemon did and never what
// anybody wrote: no conversation, no tool input, no file content and no
// credential. Callers log names, ids and errors; an error is cleaned of anything
// that looks like a credential and shortened before it is written.
package daemonlog

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	// Fallback takes the records the log file can not, which happens once a
	// rotation could not start a new file. Zero selects os.Stderr, so the
	// daemon goes on saying what it did even when its log is broken.
	Fallback io.Writer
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
	file := &rotatingFile{path: path, opts: opts, openFile: os.OpenFile}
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

// Health reports whether a log still reaches its file. Open returns a Closer
// that also implements Health.
type Health interface {
	// Healthy reports whether records are written to the log file. It turns
	// false once a rotation could not start a new file: from then on the
	// records go to the fallback writer and the file is left behind.
	Healthy() bool
}

// rotatingFile is a file that starts over when it is full. The full one is kept
// under a numbered name, and the oldest one makes room for it.
//
// A rotation that can not start a new file does not end the log. The records
// that follow go to the fallback writer, and Healthy says the file was lost.
type rotatingFile struct {
	path string
	opts Options
	// openFile opens the log. It is os.OpenFile and is replaced in tests to
	// make a rotation fail.
	openFile func(path string, flag int, perm os.FileMode) (*os.File, error)

	mu      sync.Mutex
	file    *os.File
	size    int64
	problem error
	closed  bool
}

// open opens the current file. The caller holds the mutex, or is the only one
// who knows the file.
func (f *rotatingFile) open(extra int) error {
	file, err := f.openFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|extra, 0o600)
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
	if f.closed {
		return 0, os.ErrClosed
	}
	if f.file == nil {
		// The log file was lost to a failed rotation. The record still has to
		// say what the daemon did, so it goes to the fallback writer.
		return f.writeFallback(record)
	}
	if f.size > 0 && f.size+int64(len(record)) > f.opts.MaxBytes {
		if err := f.rotate(); err != nil {
			// A logger that failed every record after this one would stop
			// recording without a word. Fall back and report it through
			// Healthy instead.
			return f.writeFallback(record)
		}
	}
	n, err := f.file.Write(record)
	f.size += int64(n)
	return n, err
}

// writeFallback writes a record the log file can not take. The caller holds the
// mutex.
func (f *rotatingFile) writeFallback(record []byte) (int, error) {
	return f.fallbackWriter().Write(record)
}

// fallbackWriter is where the records of a lost log file go.
func (f *rotatingFile) fallbackWriter() io.Writer {
	if f.opts.Fallback != nil {
		return f.opts.Fallback
	}
	return os.Stderr
}

// rotate moves every file one number up and starts an empty one. A file that
// can not be moved is emptied instead: a log that is short beats one that fills
// the disk. A move that fails for any other reason than the file not being
// there is remembered as the problem of the log, because the history it should
// have kept is gone; the log itself keeps taking records. A new file that can
// not be started leaves the log on the fallback writer and is remembered as the
// problem.
func (f *rotatingFile) rotate() error {
	_ = f.file.Close()
	f.file = nil
	numbered := func(n int) string { return f.path + "." + strconv.Itoa(n) }
	var failed error
	note := func(err error) {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return
		}
		if failed == nil {
			failed = err
		}
	}
	note(os.Remove(numbered(f.opts.Files - 1)))
	for n := f.opts.Files - 2; n >= 1; n-- {
		note(os.Rename(numbered(n), numbered(n+1)))
	}
	if f.opts.Files > 1 {
		note(os.Rename(f.path, numbered(1)))
	}
	if err := f.open(os.O_TRUNC); err != nil {
		f.problem = err
		return err
	}
	// A rotation that could not move an old file still left a working log
	// behind, so the failure is reported through the log health instead of
	// taking the log away.
	f.problem = failed
	return nil
}

// Healthy implements Health.
func (f *rotatingFile) Healthy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file != nil && f.problem == nil
}

// Problem reports why the log file is no longer written, or nil while it is.
func (f *rotatingFile) Problem() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.problem
}

// Close implements io.Closer.
func (f *rotatingFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}
