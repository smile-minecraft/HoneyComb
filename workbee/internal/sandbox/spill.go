package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// CaptureResult describes the captured output of a single stream or byte slice.
type CaptureResult struct {
	Text       string
	Head       string
	Tail       string
	Truncated  bool
	SpillPath  string
	TotalBytes int
}

// SpillBuffer collects command output and spills the complete stream to a file once
// the configured byte limit is exceeded. It is safe for concurrent writes.
type SpillBuffer struct {
	mu       sync.Mutex
	maxBytes int
	headSize int
	tailSize int
	dir      string
	prefix   string

	pending   []byte
	head      []byte
	tail      []byte
	total     int
	truncated bool
	file      *os.File
	spillPath string
	closed    bool
	writeErr  error
	result    CaptureResult
	hasResult bool
}

// NewSpillBuffer creates a streaming capture buffer that spills to dir when output
// exceeds maxBytes. A non-positive maxBytes uses DefaultMaxOutputBytes.
func NewSpillBuffer(dir string, maxBytes int, prefix string) *SpillBuffer {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	if strings.TrimSpace(dir) == "" {
		dir = os.TempDir()
	}
	if prefix == "" {
		prefix = "workbee-output-"
	}
	prefix = sanitizePrefix(prefix)
	return &SpillBuffer{
		maxBytes: maxBytes,
		headSize: (maxBytes + 1) / 2,
		tailSize: maxBytes / 2,
		dir:      dir,
		prefix:   prefix,
	}
}

func sanitizePrefix(prefix string) string {
	out := make([]byte, 0, len(prefix))
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			out = append(out, c)
		default:
			out = append(out, '-')
		}
	}
	if len(out) == 0 {
		return "workbee-output-"
	}
	return string(out)
}

// Write appends p to the capture. Once the total exceeds the limit, all bytes seen so
// far and all subsequent bytes are written to the spill file.
func (b *SpillBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, os.ErrClosed
	}
	if b.writeErr != nil {
		return 0, b.writeErr
	}
	if len(p) == 0 {
		return 0, nil
	}

	if !b.truncated {
		if b.total+len(p) <= b.maxBytes {
			b.total += len(p)
			b.pending = append(b.pending, p...)
			b.appendHeadLocked(p)
			b.appendTailLocked(p)
			return len(p), nil
		}
		if err := b.openSpillLocked(); err != nil {
			b.truncated = true
			b.writeErr = err
			return 0, err
		}
		b.total += len(p)
		b.truncated = true
		b.appendHeadLocked(p)
		b.appendTailLocked(p)
		if len(b.pending) > 0 {
			if _, err := b.file.Write(b.pending); err != nil {
				b.writeErr = err
				return 0, err
			}
			b.pending = nil
		}
		if _, err := b.file.Write(p); err != nil {
			b.writeErr = err
			return 0, err
		}
		return len(p), nil
	}
	b.total += len(p)
	b.appendHeadLocked(p)
	b.appendTailLocked(p)
	if _, err := b.file.Write(p); err != nil {
		b.writeErr = err
		return 0, err
	}
	return len(p), nil
}

func (b *SpillBuffer) appendHeadLocked(p []byte) {
	if len(b.head) >= b.headSize {
		return
	}
	remaining := b.headSize - len(b.head)
	if remaining > len(p) {
		remaining = len(p)
	}
	b.head = append(b.head, p[:remaining]...)
}

func (b *SpillBuffer) appendTailLocked(p []byte) {
	if b.tailSize == 0 {
		return
	}
	if len(p) >= b.tailSize {
		b.tail = append(b.tail[:0], p[len(p)-b.tailSize:]...)
		return
	}
	if len(b.tail)+len(p) > b.tailSize {
		drop := len(b.tail) + len(p) - b.tailSize
		b.tail = append(b.tail[:0], b.tail[drop:]...)
	}
	b.tail = append(b.tail, p...)
}

func (b *SpillBuffer) openSpillLocked() error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("sandbox: create spill directory: %w", err)
	}
	file, err := os.CreateTemp(b.dir, b.prefix+"*.log")
	if err != nil {
		return fmt.Errorf("sandbox: create spill file: %w", err)
	}
	b.file = file
	b.spillPath = filepath.Clean(file.Name())
	return nil
}

// Finish closes any spill file and returns the bounded summary. Finish is idempotent.
func (b *SpillBuffer) Finish() (CaptureResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		if b.hasResult {
			return b.result, nil
		}
		return CaptureResult{}, os.ErrClosed
	}
	b.closed = true
	var closeErr error
	if b.file != nil {
		if err := b.file.Close(); err != nil {
			closeErr = fmt.Errorf("sandbox: close spill file: %w", err)
		}
		b.file = nil
	}

	tail := b.tail
	if len(tail) > b.tailSize {
		tail = tail[len(tail)-b.tailSize:]
	}
	head := b.head
	if len(head) > b.headSize {
		head = head[:b.headSize]
	}

	result := CaptureResult{
		Truncated:  b.truncated,
		SpillPath:  b.spillPath,
		TotalBytes: b.total,
		Head:       string(head),
		Tail:       string(tail),
	}
	if b.truncated {
		result.Text = fmt.Sprintf("%s\n... [output truncated: %d bytes total, full output saved to %s] ...\n%s",
			result.Head, result.TotalBytes, result.SpillPath, result.Tail)
	} else {
		result.Text = string(b.pending)
	}
	b.result = result
	b.hasResult = true
	return result, closeErr
}

// CaptureOutput captures data as a single stream, spilling to dir when it exceeds maxBytes.
func CaptureOutput(data []byte, maxBytes int, dir string) (CaptureResult, error) {
	buf := NewSpillBuffer(dir, maxBytes, "workbee-capture-")
	if _, err := buf.Write(data); err != nil {
		return CaptureResult{}, err
	}
	return buf.Finish()
}
