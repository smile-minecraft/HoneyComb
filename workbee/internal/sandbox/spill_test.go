package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestCaptureOutputTable(t *testing.T) {
	pattern := "0123456789abcdef"
	long := strings.Repeat(pattern, 625)

	cases := []struct {
		name           string
		data           string
		maxBytes       int
		wantTruncated  bool
		wantHead       string
		wantTail       string
		wantSpillBytes string
	}{
		{
			name:          "under limit",
			data:          "hello world",
			maxBytes:      64,
			wantTruncated: false,
		},
		{
			name:          "exact limit",
			data:          strings.Repeat("a", 64),
			maxBytes:      64,
			wantTruncated: false,
		},
		{
			name:           "over limit",
			data:           "0123456789abcdefXYZ",
			maxBytes:       16,
			wantTruncated:  true,
			wantHead:       "01234567",
			wantTail:       "bcdefXYZ",
			wantSpillBytes: "0123456789abcdefXYZ",
		},
		{
			name:           "large over limit",
			data:           long,
			maxBytes:       129,
			wantTruncated:  true,
			wantHead:       long[:65],
			wantTail:       long[len(long)-64:],
			wantSpillBytes: long,
		},
		{
			name:           "one byte limit",
			data:           "ab",
			maxBytes:       1,
			wantTruncated:  true,
			wantHead:       "a",
			wantTail:       "",
			wantSpillBytes: "ab",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			result, err := CaptureOutput([]byte(tc.data), tc.maxBytes, dir)
			if err != nil {
				t.Fatalf("CaptureOutput error: %v", err)
			}
			if result.Truncated != tc.wantTruncated {
				t.Fatalf("Truncated = %v, want %v", result.Truncated, tc.wantTruncated)
			}
			if result.TotalBytes != len(tc.data) {
				t.Fatalf("TotalBytes = %d, want %d", result.TotalBytes, len(tc.data))
			}
			if !tc.wantTruncated {
				if result.Text != tc.data {
					t.Fatalf("Text = %q, want %q", result.Text, tc.data)
				}
				if result.SpillPath != "" {
					t.Fatalf("SpillPath = %q, want empty", result.SpillPath)
				}
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					t.Fatalf("read spill dir: %v", readErr)
				}
				if len(entries) != 0 {
					t.Fatalf("spill directory contains %d files, want 0", len(entries))
				}
				return
			}
			if result.SpillPath == "" {
				t.Fatalf("SpillPath is empty for truncated result")
			}
			if gotDir := mustCanonical(t, filepath.Dir(result.SpillPath)); gotDir != mustCanonical(t, dir) {
				t.Fatalf("spill file directory = %q, want %q", gotDir, dir)
			}
			content, readErr := os.ReadFile(result.SpillPath)
			if readErr != nil {
				t.Fatalf("read spill file: %v", readErr)
			}
			if string(content) != tc.wantSpillBytes {
				t.Fatalf("spill file length = %d, want %d bytes with identical content", len(content), len(tc.wantSpillBytes))
			}
			info, statErr := os.Stat(result.SpillPath)
			if statErr != nil {
				t.Fatalf("stat spill file: %v", statErr)
			}
			// Windows has no POSIX permission bits; the spill file lives in
			// the per-user spill directory.
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Fatalf("spill file permissions = %o, want 600", info.Mode().Perm())
			}
			if result.Head != tc.wantHead {
				t.Fatalf("Head = %q, want %q", result.Head, tc.wantHead)
			}
			if result.Tail != tc.wantTail {
				t.Fatalf("Tail = %q, want %q", result.Tail, tc.wantTail)
			}
			if !strings.Contains(result.Text, result.Head) {
				t.Fatalf("Text does not contain head %q", result.Head)
			}
			if tc.wantTail != "" && !strings.Contains(result.Text, result.Tail) {
				t.Fatalf("Text does not contain tail %q", result.Tail)
			}
			if !strings.Contains(result.Text, fmt.Sprintf("%d bytes total", len(tc.data))) {
				t.Fatalf("Text does not report total byte count: %q", result.Text)
			}
			if !strings.Contains(result.Text, result.SpillPath) {
				t.Fatalf("Text does not contain spill path %q", result.SpillPath)
			}
		})
	}
}

func TestSpillBufferCrossingAndStreaming(t *testing.T) {
	t.Run("streaming chunks", func(t *testing.T) {
		dir := t.TempDir()
		buf := NewSpillBuffer(dir, 10, "stream-")
		chunks := []string{"hello ", "world", "!", "more data"}
		for _, chunk := range chunks {
			n, err := buf.Write([]byte(chunk))
			if err != nil {
				t.Fatalf("Write(%q) error: %v", chunk, err)
			}
			if n != len(chunk) {
				t.Fatalf("Write(%q) returned %d, want %d", chunk, n, len(chunk))
			}
		}
		result, err := buf.Finish()
		if err != nil {
			t.Fatalf("Finish error: %v", err)
		}
		full := strings.Join(chunks, "")
		if !result.Truncated {
			t.Fatalf("Truncated = false, want true")
		}
		if result.Head != "hello" {
			t.Fatalf("Head = %q, want %q", result.Head, "hello")
		}
		if result.Tail != " data" {
			t.Fatalf("Tail = %q, want %q", result.Tail, " data")
		}
		content, readErr := os.ReadFile(result.SpillPath)
		if readErr != nil {
			t.Fatalf("read spill file: %v", readErr)
		}
		if string(content) != full {
			t.Fatalf("spill content = %q, want %q", content, full)
		}
		if result.TotalBytes != len(full) {
			t.Fatalf("TotalBytes = %d, want %d", result.TotalBytes, len(full))
		}

		second, err := buf.Finish()
		if err != nil {
			t.Fatalf("second Finish error: %v", err)
		}
		if second != result {
			t.Fatalf("second Finish returned different result")
		}
		if _, err := buf.Write([]byte("late")); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Write after Finish error = %v, want %v", err, os.ErrClosed)
		}
	})

	t.Run("crossing write preserves full stream", func(t *testing.T) {
		dir := t.TempDir()
		buf := NewSpillBuffer(dir, 8, "cross-")
		for _, chunk := range []string{"1234", "5678", "9"} {
			if _, err := buf.Write([]byte(chunk)); err != nil {
				t.Fatalf("Write(%q) error: %v", chunk, err)
			}
		}
		result, err := buf.Finish()
		if err != nil {
			t.Fatalf("Finish error: %v", err)
		}
		if !result.Truncated || result.Head != "1234" || result.Tail != "6789" {
			t.Fatalf("unexpected result: truncated=%v head=%q tail=%q", result.Truncated, result.Head, result.Tail)
		}
		content, readErr := os.ReadFile(result.SpillPath)
		if readErr != nil {
			t.Fatalf("read spill file: %v", readErr)
		}
		if string(content) != "123456789" {
			t.Fatalf("spill content = %q, want %q", content, "123456789")
		}
	})

	t.Run("spill create failure is returned on every write", func(t *testing.T) {
		base := t.TempDir()
		blocker := filepath.Join(base, "blocker")
		mustWriteFile(t, blocker, "not a directory")
		buf := NewSpillBuffer(blocker, 4, "fail-")
		if _, err := buf.Write([]byte("1234")); err != nil {
			t.Fatalf("initial Write error: %v", err)
		}
		if _, err := buf.Write([]byte("5")); err == nil {
			t.Fatalf("Write triggering spill unexpectedly succeeded")
		}
		if _, err := buf.Write([]byte("6")); err == nil {
			t.Fatalf("second Write after spill failure unexpectedly succeeded")
		}
		result, err := buf.Finish()
		if err != nil {
			t.Fatalf("Finish error: %v", err)
		}
		if result.TotalBytes != 4 {
			t.Fatalf("TotalBytes = %d, want 4", result.TotalBytes)
		}
	})

	t.Run("empty buffer", func(t *testing.T) {
		dir := t.TempDir()
		buf := NewSpillBuffer(dir, 32, "empty-")
		result, err := buf.Finish()
		if err != nil {
			t.Fatalf("Finish error: %v", err)
		}
		if result.Truncated || result.Text != "" || result.SpillPath != "" || result.TotalBytes != 0 {
			t.Fatalf("unexpected empty result: %+v", result)
		}
	})
}

func TestSpillBufferConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	const (
		writers       = 8
		writesPerFile = 50
		chunkSize     = 100
	)
	buf := NewSpillBuffer(dir, 64, "concurrent-")
	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			chunk := make([]byte, chunkSize)
			for i := range chunk {
				chunk[i] = byte('A' + index)
			}
			for i := 0; i < writesPerFile; i++ {
				if _, err := buf.Write(chunk); err != nil {
					t.Errorf("Write error: %v", err)
					return
				}
			}
		}(writer)
	}
	wg.Wait()
	result, err := buf.Finish()
	if err != nil {
		t.Fatalf("Finish error: %v", err)
	}
	wantTotal := writers * writesPerFile * chunkSize
	if !result.Truncated {
		t.Fatalf("Truncated = false, want true")
	}
	if result.TotalBytes != wantTotal {
		t.Fatalf("TotalBytes = %d, want %d", result.TotalBytes, wantTotal)
	}
	content, readErr := os.ReadFile(result.SpillPath)
	if readErr != nil {
		t.Fatalf("read spill file: %v", readErr)
	}
	if len(content) != wantTotal {
		t.Fatalf("spill file length = %d, want %d", len(content), wantTotal)
	}
	counts := make(map[byte]int)
	for _, b := range content {
		counts[b]++
	}
	for writer := 0; writer < writers; writer++ {
		b := byte('A' + writer)
		if counts[b] != writesPerFile*chunkSize {
			t.Fatalf("byte %q count = %d, want %d", b, counts[b], writesPerFile*chunkSize)
		}
	}
	if len(result.Head) != 32 || len(result.Tail) != 32 {
		t.Fatalf("summary sizes = %d/%d, want 32/32", len(result.Head), len(result.Tail))
	}
}
