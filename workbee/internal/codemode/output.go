package codemode

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// spillSeq keeps spill file names unique inside a process even when several
// runs overflow within the same nanosecond.
var spillSeq atomic.Uint64

// spillFileName builds a collision free file name for spilled output.
func spillFileName(ext string) string {
	return fmt.Sprintf("codemode-%d-%d%s", time.Now().UTC().UnixNano(), spillSeq.Add(1), ext)
}

// writeSpillFile writes data into a new file inside dir and returns its path.
func writeSpillFile(dir, ext string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create spill directory %q: %w", dir, err)
	}
	path := filepath.Join(dir, spillFileName(ext))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("write spill file %q: %w", path, err)
	}
	return path, nil
}

// outputSink bounds the captured console output of one run.
//
// Whole lines stay in memory while their total size fits in limit. Once the
// limit is crossed the complete stream moves into a spill file and the sink
// keeps only a head and a tail summary that fits the same byte budget.
type outputSink struct {
	limit    int
	headSize int
	tailSize int
	spillDir string

	lines     []string
	lineBytes int

	spilled   bool
	file      *os.File
	path      string
	spillSize int

	headLines     []string
	tailLines     []string
	tailLineBytes int

	err error
}

// newOutputSink builds a sink bounded by limit bytes that spills into dir.
func newOutputSink(limit int, dir string) *outputSink {
	if limit < 1 {
		limit = 1
	}
	head := limit / 2
	return &outputSink{
		limit:    limit,
		headSize: head,
		tailSize: limit - head,
		spillDir: dir,
	}
}

// AddLine appends one captured console line.
func (s *outputSink) AddLine(line string) {
	if s.err != nil {
		return
	}
	if !s.spilled {
		s.lines = append(s.lines, line)
		s.lineBytes += len(line) + 1
		if s.lineBytes > s.limit {
			if err := s.spill(); err != nil {
				s.err = err
			}
		}
		return
	}
	if _, err := s.file.WriteString(line + "\n"); err != nil {
		s.err = fmt.Errorf("write spill file %q: %w", s.path, err)
		return
	}
	s.spillSize += len(line) + 1
	s.appendTail(line)
}

// spill moves the buffered stream into a freshly created spill file.
func (s *outputSink) spill() error {
	if err := os.MkdirAll(s.spillDir, 0o700); err != nil {
		return fmt.Errorf("create spill directory %q: %w", s.spillDir, err)
	}
	path := filepath.Join(s.spillDir, spillFileName(".log"))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create spill file %q: %w", path, err)
	}

	var buffered bytes.Buffer
	for _, line := range s.lines {
		buffered.WriteString(line)
		buffered.WriteByte('\n')
	}
	if _, err := file.Write(buffered.Bytes()); err != nil {
		_ = file.Close()
		return fmt.Errorf("write spill file %q: %w", path, err)
	}

	s.spilled = true
	s.file = file
	s.path = path
	s.spillSize = buffered.Len()
	s.headLines = clipHeadLines(s.lines, s.headSize)
	s.tailLines = clipTailLines(s.lines, s.tailSize)
	s.lines = nil
	s.lineBytes = 0
	s.tailLineBytes = 0
	for _, line := range s.tailLines {
		s.tailLineBytes += len(line) + 1
	}
	return nil
}

// appendTail keeps the trailing lines inside the tail budget.
func (s *outputSink) appendTail(line string) {
	s.tailLines = append(s.tailLines, line)
	s.tailLineBytes += len(line) + 1
	for len(s.tailLines) > 1 && s.tailLineBytes > s.tailSize {
		s.tailLineBytes -= len(s.tailLines[0]) + 1
		s.tailLines = s.tailLines[1:]
	}
}

// Summary returns the captured lines, or the head/marker/tail summary once the
// output was spilled.
func (s *outputSink) Summary() []string {
	if !s.spilled {
		if len(s.lines) == 0 {
			return nil
		}
		return slices.Clone(s.lines)
	}
	head := clipHeadLines(s.headLines, s.headSize)
	tail := clipTailLines(s.tailLines, s.tailSize)
	out := make([]string, 0, len(head)+1+len(tail))
	out = append(out, head...)
	out = append(out, fmt.Sprintf("[codemode] output truncated: %d bytes written to %s", s.spillSize, s.path))
	out = append(out, tail...)
	return out
}

// Truncated reports whether the captured output was spilled.
func (s *outputSink) Truncated() bool { return s.spilled }

// SpillPath returns the spill file path, empty when nothing was spilled.
func (s *outputSink) SpillPath() string {
	if !s.spilled {
		return ""
	}
	return s.path
}

// SpillCount returns how many spill files this sink wrote.
func (s *outputSink) SpillCount() int {
	if !s.spilled {
		return 0
	}
	return 1
}

// Close releases the spill file and reports the first capture failure.
func (s *outputSink) Close() error {
	if s.file != nil {
		if err := s.file.Close(); err != nil && s.err == nil {
			s.err = fmt.Errorf("close spill file %q: %w", s.path, err)
		}
		s.file = nil
	}
	return s.err
}

// clipHeadLines keeps the leading lines that fit in budget bytes.
func clipHeadLines(lines []string, budget int) []string {
	if budget <= 0 || len(lines) == 0 {
		return nil
	}
	out := make([]string, 0, len(lines))
	remaining := budget
	for _, line := range lines {
		if remaining <= 0 {
			break
		}
		if len(line)+1 <= remaining {
			out = append(out, line)
			remaining -= len(line) + 1
			continue
		}
		out = append(out, clipBytesFromHead(line, remaining))
		break
	}
	return out
}

// clipTailLines keeps the trailing lines that fit in budget bytes.
func clipTailLines(lines []string, budget int) []string {
	if budget <= 0 || len(lines) == 0 {
		return nil
	}
	out := make([]string, 0, len(lines))
	remaining := budget
	for i := len(lines) - 1; i >= 0; i-- {
		if remaining <= 0 {
			break
		}
		line := lines[i]
		if len(line)+1 <= remaining {
			out = append(out, line)
			remaining -= len(line) + 1
			continue
		}
		out = append(out, clipBytesFromTail(line, remaining))
		break
	}
	slices.Reverse(out)
	return out
}

// clipBytesFromHead returns the leading bytes of s without splitting a rune.
func clipBytesFromHead(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// clipBytesFromTail returns the trailing bytes of s without splitting a rune.
func clipBytesFromTail(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
