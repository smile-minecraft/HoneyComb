package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestNewFileSinksRequiresDataDir(t *testing.T) {
	if _, err := NewFileSinks("  "); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("NewFileSinks error = %v, want ErrInvalidSpec", err)
	}
}

func TestFileSinksAppendsTelemetryAndTranscripts(t *testing.T) {
	dataDir := t.TempDir()
	sinks, err := NewFileSinks(dataDir)
	if err != nil {
		t.Fatalf("NewFileSinks: %v", err)
	}
	t.Cleanup(func() { _ = sinks.Close() })

	now := time.Now().UTC()
	record := protocol.RunTelemetry{
		RunID:      "run-a",
		SessionID:  "run-a",
		ProjectID:  "project-1",
		WorkID:     "item-1",
		Role:       protocol.RunRoleWorker,
		StartedAt:  now,
		IngestedAt: now,
	}
	if err := sinks.RecordTelemetry(context.Background(), record); err != nil {
		t.Fatalf("RecordTelemetry: %v", err)
	}
	event := protocol.Event{
		Seq:       1,
		EventID:   "run-a-1",
		SessionID: "run-a",
		ProjectID: "project-1",
		WorkID:    "item-1",
		Kind:      "workbee.run.started",
		Payload:   json.RawMessage(`{"role":"worker"}`),
		CreatedAt: now,
	}
	if err := sinks.EmitEvent(context.Background(), event); err != nil {
		t.Fatalf("EmitEvent: %v", err)
	}

	telemetryRaw, err := os.ReadFile(sinks.TelemetryPath())
	if err != nil {
		t.Fatalf("read telemetry stream: %v", err)
	}
	var decoded protocol.RunTelemetry
	if err := json.Unmarshal([]byte(nonEmptyLines(string(telemetryRaw))[0]), &decoded); err != nil {
		t.Fatalf("decode telemetry line: %v", err)
	}
	if decoded.RunID != "run-a" || decoded.Role != protocol.RunRoleWorker {
		t.Fatalf("decoded telemetry = %+v, want the recorded run", decoded)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("recorded telemetry is invalid: %v", err)
	}

	transcriptRaw, err := os.ReadFile(filepath.Join(sinks.TranscriptDir(), "run-a.jsonl"))
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	var decodedEvent protocol.Event
	if err := json.Unmarshal([]byte(nonEmptyLines(string(transcriptRaw))[0]), &decodedEvent); err != nil {
		t.Fatalf("decode transcript line: %v", err)
	}
	if decodedEvent.Kind != event.Kind || decodedEvent.WorkID != "item-1" {
		t.Fatalf("decoded event = %+v, want the emitted event", decodedEvent)
	}
}

func TestFileSinksRotateAtTheSizeLimit(t *testing.T) {
	dataDir := t.TempDir()
	sinks, err := NewFileSinks(dataDir)
	if err != nil {
		t.Fatalf("NewFileSinks: %v", err)
	}
	t.Cleanup(func() { _ = sinks.Close() })
	sinks.maxFileBytes = 128

	for i := 0; i < 8; i++ {
		if err := sinks.AppendTranscript("run-rotate", map[string]any{"index": i, "text": strings.Repeat("x", 40)}); err != nil {
			t.Fatalf("AppendTranscript %d: %v", i, err)
		}
	}
	backup, err := os.Stat(sinks.transcriptPath("run-rotate") + ".1")
	if err != nil {
		t.Fatalf("stat rotated backup: %v", err)
	}
	if backup.Size() == 0 {
		t.Fatal("rotated backup is empty")
	}
	current, err := os.ReadFile(sinks.transcriptPath("run-rotate"))
	if err != nil {
		t.Fatalf("read current transcript: %v", err)
	}
	if len(nonEmptyLines(string(current))) == 0 {
		t.Fatal("current transcript is empty after rotation")
	}
}

func TestFileSinksKeepsEveryTranscriptInsideTheDataDir(t *testing.T) {
	dataDir := t.TempDir()
	sinks, err := NewFileSinks(dataDir)
	if err != nil {
		t.Fatalf("NewFileSinks: %v", err)
	}
	t.Cleanup(func() { _ = sinks.Close() })

	names := []string{"../../etc/passwd", "", "..", "session/with/slashes", "a b\u0000c"}
	for _, name := range names {
		if err := sinks.AppendTranscript(name, map[string]any{"name": name}); err != nil {
			t.Fatalf("AppendTranscript %q: %v", name, err)
		}
	}
	entries, err := os.ReadDir(sinks.TranscriptDir())
	if err != nil {
		t.Fatalf("read transcript directory: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("transcript directory contains the nested directory %q", entry.Name())
		}
		if strings.Contains(entry.Name(), "..") || strings.Contains(entry.Name(), "/") {
			t.Fatalf("transcript file %q escapes the transcript directory", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "..", "etc", "passwd")); err == nil {
		t.Fatal("a transcript was written outside the data directory")
	}
}

func TestFileSinksCloseIsIdempotentAndRejectsWrites(t *testing.T) {
	sinks, err := NewFileSinks(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileSinks: %v", err)
	}
	if err := sinks.AppendTranscript("run-close", map[string]any{"ok": true}); err != nil {
		t.Fatalf("AppendTranscript: %v", err)
	}
	if err := sinks.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sinks.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := sinks.AppendTranscript("run-close", map[string]any{"ok": true}); !errors.Is(err, ErrSinksClosed) {
		t.Fatalf("AppendTranscript after Close = %v, want ErrSinksClosed", err)
	}
	if err := sinks.EmitEvent(context.Background(), protocol.Event{SessionID: "run-close"}); !errors.Is(err, ErrSinksClosed) {
		t.Fatalf("EmitEvent after Close = %v, want ErrSinksClosed", err)
	}
}

func TestFileSinksConcurrentWritesStayLineAligned(t *testing.T) {
	sinks, err := NewFileSinks(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileSinks: %v", err)
	}
	t.Cleanup(func() { _ = sinks.Close() })

	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func(index int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 20; j++ {
				if err := sinks.AppendTranscript("run-concurrent", map[string]any{"index": index, "iteration": j}); err != nil {
					t.Errorf("AppendTranscript: %v", err)
					return
				}
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		<-done
	}

	raw, err := os.ReadFile(sinks.transcriptPath("run-concurrent"))
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	lines := nonEmptyLines(string(raw))
	if len(lines) != 160 {
		t.Fatalf("transcript lines = %d, want 160", len(lines))
	}
	for _, line := range lines {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("decode transcript line %q: %v", line, err)
		}
	}
}

func TestDefaultMemoryProbeIsCallable(t *testing.T) {
	probe := DefaultMemoryProbe()
	if probe == nil {
		t.Fatal("DefaultMemoryProbe returned nil")
	}
	_ = probe
	if _, err := probe(); err != nil && !errors.Is(err, ErrMemoryProbeUnsupported) {
		t.Fatalf("DefaultMemoryProbe error = %v, want nil or ErrMemoryProbeUnsupported", err)
	}
}
