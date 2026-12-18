package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Standalone sink layout and limits.
const (
	// TelemetryFileName is the append only telemetry stream of a data dir.
	TelemetryFileName = "telemetry.jsonl"
	// TranscriptDirName is the directory that holds one transcript per session.
	TranscriptDirName = "transcripts"
	// DefaultMaxSinkFileBytes is the size at which a sink file rotates to a
	// single backup before appending continues.
	DefaultMaxSinkFileBytes = 8 << 20
)

// ErrSinksClosed reports a write to a closed FileSinks.
var ErrSinksClosed = errors.New("swarm: file sinks are closed")

// FileSinks is the standalone observability sink of a broker. It appends run
// telemetry to <dataDir>/telemetry.jsonl and every run event to
// <dataDir>/transcripts/<session>.jsonl, one JSON document per line.
//
// Every write is serialized, appended in one call, and rotates the file to a
// single .1 backup once it grows past the size limit, so an abrupt shutdown can
// never leave a half written record on an existing file.
//
// FileSinks is safe for concurrent use.
type FileSinks struct {
	dataDir       string
	telemetryPath string
	transcriptDir string
	maxFileBytes  int64

	mu     sync.Mutex
	files  map[string]*rotatingFile
	closed bool
}

// NewFileSinks prepares the standalone sink layout under dataDir.
func NewFileSinks(dataDir string) (*FileSinks, error) {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: data directory is required", ErrInvalidSpec)
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("swarm: resolve data directory: %w", err)
	}
	transcriptDir := filepath.Join(absolute, TranscriptDirName)
	if err := os.MkdirAll(transcriptDir, 0o700); err != nil {
		return nil, fmt.Errorf("swarm: create transcript directory: %w", err)
	}
	return &FileSinks{
		dataDir:       absolute,
		telemetryPath: filepath.Join(absolute, TelemetryFileName),
		transcriptDir: transcriptDir,
		maxFileBytes:  DefaultMaxSinkFileBytes,
		files:         make(map[string]*rotatingFile),
	}, nil
}

// DataDir reports the directory the sinks write into.
func (f *FileSinks) DataDir() string { return f.dataDir }

// TelemetryPath reports the telemetry stream path.
func (f *FileSinks) TelemetryPath() string { return f.telemetryPath }

// TranscriptDir reports the directory of the per session transcripts.
func (f *FileSinks) TranscriptDir() string { return f.transcriptDir }

// RecordTelemetry implements protocol.TelemetrySink.
func (f *FileSinks) RecordTelemetry(ctx context.Context, rec protocol.RunTelemetry) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return f.appendJSON(f.telemetryPath, rec)
}

// EmitEvent implements protocol.EventSink. The event is appended to the
// transcript of its session, falling back to a shared transcript when the
// envelope carries no session.
func (f *FileSinks) EmitEvent(ctx context.Context, ev protocol.Event) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return f.AppendTranscript(sessionFileName(ev.SessionID), ev)
}

// AppendTranscript appends one JSON document to the transcript of name.
func (f *FileSinks) AppendTranscript(name string, payload any) error {
	return f.appendJSON(f.transcriptPath(name), payload)
}

// Close releases every open transcript file. It is idempotent.
func (f *FileSinks) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	var firstErr error
	for path, file := range f.files {
		if err := file.closeFile(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(f.files, path)
	}
	return firstErr
}

// transcriptPath resolves and validates a transcript file path.
func (f *FileSinks) transcriptPath(name string) string {
	return filepath.Join(f.transcriptDir, sanitizeName(name)+".jsonl")
}

// appendJSON writes one JSON document as a single line to path.
func (f *FileSinks) appendJSON(path string, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("swarm: encode sink record: %w", err)
	}
	line := append(encoded, '\n')

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return ErrSinksClosed
	}
	file, ok := f.files[path]
	if !ok {
		file = &rotatingFile{path: path, maxBytes: f.maxFileBytes}
		f.files[path] = file
	}
	return file.writeLine(line)
}

// rotatingFile is one append only sink file with a single .1 backup.
type rotatingFile struct {
	path     string
	maxBytes int64
	file     *os.File
	size     int64
}

// writeLine appends line and rotates the file first when the limit is reached.
func (r *rotatingFile) writeLine(line []byte) error {
	if err := r.ensureOpen(); err != nil {
		return err
	}
	if r.maxBytes > 0 && r.size > 0 && r.size+int64(len(line)) > r.maxBytes {
		if err := r.rotate(); err != nil {
			return err
		}
	}
	written, err := r.file.Write(line)
	r.size += int64(written)
	if err != nil {
		return fmt.Errorf("swarm: write sink file: %w", err)
	}
	return nil
}

// ensureOpen opens the file in append mode when it is closed.
func (r *rotatingFile) ensureOpen() error {
	if r.file != nil {
		return nil
	}
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("swarm: open sink file: %w", err)
	}
	size := int64(0)
	if info, err := file.Stat(); err == nil {
		size = info.Size()
	}
	r.file = file
	r.size = size
	return nil
}

// rotate closes the current file, moves it to the .1 backup and reopens.
func (r *rotatingFile) rotate() error {
	if err := r.closeFile(); err != nil {
		return err
	}
	backup := r.path + ".1"
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("swarm: remove sink backup: %w", err)
	}
	if err := os.Rename(r.path, backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("swarm: rotate sink file: %w", err)
	}
	return r.ensureOpen()
}

// closeFile releases the open file handle.
func (r *rotatingFile) closeFile() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	r.size = 0
	if err != nil {
		return fmt.Errorf("swarm: close sink file: %w", err)
	}
	return nil
}

// sessionFileName maps a session id to a transcript name.
func sessionFileName(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return "session"
	}
	return trimmed
}

// sanitizeName reduces name to a safe transcript file stem.
func sanitizeName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	cleaned := strings.Trim(b.String(), "-.")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.Contains(cleaned, "..") {
		return "session"
	}
	return cleaned
}
