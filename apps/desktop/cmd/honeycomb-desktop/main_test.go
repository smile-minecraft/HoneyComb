package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// syncBuffer is a goroutine-safe buffer for capturing CLI output.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitForOutput blocks until the captured output contains want or times out.
func waitForOutput(t *testing.T, buffer *syncBuffer, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(buffer.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in the captured output: %s", want, buffer.String())
}

// decodeDocuments splits the captured output into its JSON documents.
func decodeDocuments(t *testing.T, raw string) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(raw))
	documents := []map[string]any{}
	for decoder.More() {
		var document map[string]any
		if err := decoder.Decode(&document); err != nil {
			t.Fatalf("decode output document %d: %v (%s)", len(documents), err, raw)
		}
		documents = append(documents, document)
	}
	if len(documents) == 0 {
		t.Fatalf("the command printed no JSON document: %q", raw)
	}
	return documents
}

func TestRunVersionPrintsStructuredDocument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &stdout, &stderr, "linux"); code != exitOK {
		t.Fatalf("--version exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	var document versionDocument
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("decode version document: %v", err)
	}
	if document.Name != "honeycomb-desktop" || document.Version != Version {
		t.Fatalf("version document = %+v", document)
	}
	if document.Protocol != protocol.Version {
		t.Fatalf("protocol = %q, want %q", document.Protocol, protocol.Version)
	}
	if !document.Headless {
		t.Fatal("the CLI reports itself as headless capable")
	}
}

func TestRunCheckReportsEverySubsystem(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"--check", "--config", filepath.Join(t.TempDir(), "studio.json"), "--socket", filepath.Join(t.TempDir(), "honeycombd.sock")}
	if code := run(context.Background(), args, &stdout, &stderr, "darwin"); code != exitOK {
		t.Fatalf("--check exit code = %d, want %d (stderr %q, stdout %q)", code, exitOK, stderr.String(), stdout.String())
	}
	var report checkReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode check report: %v", err)
	}
	if !report.OK || len(report.Problems) != 0 {
		t.Fatalf("the check report failed: %+v", report)
	}
	seen := map[string]bool{}
	for _, item := range report.Checks {
		seen[item.Name] = true
		if !item.OK {
			t.Fatalf("check %q failed: %s", item.Name, item.Detail)
		}
	}
	for _, name := range []string{"platform", "layout", "theme", "plugins", "commands", "shortcuts", "menu", "icons", "daemon", "config"} {
		if !seen[name] {
			t.Fatalf("the check report is missing the %q row", name)
		}
	}
}

func TestRunCheckRejectsABadSocketPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"--check", "--config", filepath.Join(t.TempDir(), "studio.json"), "--socket", "/tmp/bad" + string(rune(10)) + "socket"}
	if code := run(context.Background(), args, &stdout, &stderr, "linux"); code != exitFailure {
		t.Fatalf("--check exit code = %d, want %d", code, exitFailure)
	}
	var report checkReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode check report: %v", err)
	}
	if report.OK || len(report.Problems) == 0 {
		t.Fatalf("a bad socket path must fail the check report: %+v", report)
	}
}

func TestRunPrintsStatusDocument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"--config", filepath.Join(t.TempDir(), "studio.json"), "--socket", filepath.Join(t.TempDir(), "honeycombd.sock")}
	if code := run(context.Background(), args, &stdout, &stderr, "windows"); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	documents := decodeDocuments(t, stdout.String())
	if len(documents) != 1 {
		t.Fatalf("a non-headless run must print one document, got %d", len(documents))
	}
	document := documents[0]
	if document["name"] != "honeycomb-desktop" {
		t.Fatalf("document name = %v", document["name"])
	}
	if document["headless"] != false {
		t.Fatalf("headless = %v, want false", document["headless"])
	}
	if !strings.HasPrefix(document["endpoint"].(string), "unix://") {
		t.Fatalf("endpoint = %v, want a unix socket", document["endpoint"])
	}
	status, ok := document["status"].(map[string]any)
	if !ok {
		t.Fatalf("the document carries no status object: %v", document)
	}
	if status["platform"] != "windows" {
		t.Fatalf("status platform = %v, want windows", status["platform"])
	}
}

func TestRunHeadlessStaysAliveUntilTheSignal(t *testing.T) {
	buffer := &syncBuffer{}
	stderr := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	args := []string{"--headless", "--config", filepath.Join(t.TempDir(), "studio.json"), "--socket", filepath.Join(t.TempDir(), "honeycombd.sock")}
	go func() { done <- run(ctx, args, buffer, stderr, "darwin") }()

	waitForOutput(t, buffer, `"headless": true`, 3*time.Second)
	select {
	case code := <-done:
		t.Fatalf("the headless shell exited on its own with code %d", code)
	default:
	}
	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("headless exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the headless shell ignored the termination signal")
	}
	documents := decodeDocuments(t, buffer.String())
	if len(documents) != 2 {
		t.Fatalf("a headless run must print a start and a shutdown document, got %d", len(documents))
	}
	if documents[1]["shutdown"] != true {
		t.Fatalf("the shutdown document = %v", documents[1])
	}
	if documents[0]["shutdown"] != nil {
		t.Fatalf("the start document must not claim a shutdown: %v", documents[0])
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--no-such-flag"}, &stdout, &stderr, "linux"); code != exitUsage {
		t.Fatalf("an unknown flag exit code = %d, want %d", code, exitUsage)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"unexpected-positional"}, &stdout, &stderr, "linux"); code != exitUsage {
		t.Fatalf("a positional argument exit code = %d, want %d", code, exitUsage)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"--help"}, &stdout, &stderr, "linux"); code != exitOK {
		t.Fatalf("--help exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stderr.String(), "usage: honeycomb-desktop") {
		t.Fatalf("--help must print the usage line, got %q", stderr.String())
	}
}
