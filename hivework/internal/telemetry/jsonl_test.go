package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// encodeRecord renders a run as the single JSONL line a collector would emit.
func encodeRecord(t *testing.T, rec protocol.RunTelemetry) string {
	t.Helper()
	body, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal run %q: %v", rec.RunID, err)
	}
	return string(body)
}

// writeJSONLAt writes lines to a file inside dir and returns its path.
func writeJSONLAt(t *testing.T, dir, name string, lines ...string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestIngestJSONLTolerantOfBadLines(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	valid := encodeRecord(t, testTelemetry("run-1"))
	repeat := encodeRecord(t, testTelemetry("run-1"))
	second := testTelemetry("run-2")
	unlimited := encodeRecord(t, second)
	unknownRole := encodeRecord(t, func() protocol.RunTelemetry {
		rec := testTelemetry("run-3")
		rec.Role = "supervisor"
		return rec
	}())

	body := strings.Join([]string{
		valid,
		"",
		`{"runId": "run-truncated"`,
		unknownRole,
		unlimited,
		repeat,
	}, "\n") + "\n"

	report, err := ingester.IngestJSONL(ctx, strings.NewReader(body), "collector.jsonl")
	if err != nil {
		t.Fatalf("IngestJSONL() = %v", err)
	}

	if report.Files != 1 {
		t.Fatalf("Files = %d, want 1", report.Files)
	}
	if report.Lines != 5 {
		t.Fatalf("Lines = %d, want 5", report.Lines)
	}
	if report.Created != 2 {
		t.Fatalf("Created = %d, want 2", report.Created)
	}
	if report.Unchanged != 1 {
		t.Fatalf("Unchanged = %d, want 1", report.Unchanged)
	}
	if report.Updated != 0 {
		t.Fatalf("Updated = %d, want 0", report.Updated)
	}
	if report.Failed != 2 {
		t.Fatalf("Failed = %d, want 2", report.Failed)
	}
	if report.Ingested() != 2 {
		t.Fatalf("Ingested() = %d, want 2", report.Ingested())
	}
	if len(report.Errors) != 2 {
		t.Fatalf("Errors = %+v, want 2 entries", report.Errors)
	}
	// The reported line numbers point at the physical lines of the source, so
	// the blank second line still counts.
	if report.Errors[0].Line != 3 || report.Errors[1].Line != 4 {
		t.Fatalf("reported lines = [%d %d], want [3 4]", report.Errors[0].Line, report.Errors[1].Line)
	}
	for _, reportErr := range report.Errors {
		if reportErr.File != "collector.jsonl" {
			t.Fatalf("error file = %q, want collector.jsonl", reportErr.File)
		}
		if reportErr.Err == "" {
			t.Fatal("reported an empty failure reason")
		}
	}

	// The two healthy runs were stored even though the batch contained
	// corrupted lines.
	created := scalarInt(t, s, "SELECT count(*) FROM run_telemetry")
	if created != 2 {
		t.Fatalf("stored runs = %d, want 2", created)
	}
	unlimitedStored, err := ingester.ListTelemetry(ctx, TelemetryFilter{RunID: "run-2"})
	if err != nil {
		t.Fatalf("ListTelemetry() = %v", err)
	}
	if len(unlimitedStored) != 1 || unlimitedStored[0].MaxSteps != 0 {
		t.Fatalf("run-2 = %+v, want one stored run with maxSteps 0", unlimitedStored)
	}
}

func TestIngestJSONLReportsLineErrorsUpToACap(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	lines := make([]string, 0, 80)
	for i := 0; i < 80; i++ {
		lines = append(lines, "{not json")
	}
	report, err := ingester.IngestJSONL(ctx, strings.NewReader(strings.Join(lines, "\n")+"\n"), "broken.jsonl")
	if err != nil {
		t.Fatalf("IngestJSONL() = %v", err)
	}
	if report.Failed != 80 {
		t.Fatalf("Failed = %d, want 80", report.Failed)
	}
	if len(report.Errors) != maxReportedLineErrors {
		t.Fatalf("Errors = %d, want the %d entry cap", len(report.Errors), maxReportedLineErrors)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 0 {
		t.Fatalf("stored runs = %d, want 0", got)
	}
}

func TestIngestJSONLAcceptsUnknownFields(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	// A newer collector may send fields this build does not know yet; the
	// importer must ignore them instead of rejecting the record.
	line := strings.TrimSuffix(encodeRecord(t, testTelemetry("run-1")), "}") + `,"futureField":42}`
	body := strings.TrimSpace(line) + "\n"
	report, err := ingester.IngestJSONL(ctx, strings.NewReader(body), "newer.jsonl")
	if err != nil {
		t.Fatalf("IngestJSONL() = %v", err)
	}
	if report.Created != 1 || report.Failed != 0 {
		t.Fatalf("report = %+v, want one created run and no failures", report)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry WHERE run_id = ?", "run-1"); got != 1 {
		t.Fatalf("stored runs = %d, want 1", got)
	}
}

func TestIngestJSONLFileReadsFromDisk(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	dir := t.TempDir()
	path := writeJSONLAt(t, dir, "collector.jsonl",
		encodeRecord(t, testTelemetry("run-1")),
		encodeRecord(t, testTelemetry("run-2")),
	)

	report, err := ingester.IngestJSONLFile(ctx, path)
	if err != nil {
		t.Fatalf("IngestJSONLFile() = %v", err)
	}
	if report.Created != 2 || report.Failed != 0 {
		t.Fatalf("report = %+v, want two created runs", report)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 2 {
		t.Fatalf("stored runs = %d, want 2", got)
	}

	// Importing the same file again is a no-op.
	again, err := ingester.IngestJSONLFile(ctx, path)
	if err != nil {
		t.Fatalf("IngestJSONLFile() on a repeat = %v", err)
	}
	if again.Unchanged != 2 || again.Ingested() != 0 {
		t.Fatalf("repeat report = %+v, want two unchanged runs", again)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 2 {
		t.Fatalf("stored runs after the repeat = %d, want 2", got)
	}
}

func TestIngestJSONLRejectsBadInput(t *testing.T) {
	ingester, _ := testIngester(t)
	ctx := testContext(t)

	if _, err := ingester.IngestJSONL(ctx, nil, "nil.jsonl"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("IngestJSONL(nil) = %v, want it to wrap ErrInvalidArgument", err)
	}
	if _, err := ingester.IngestJSONLFile(ctx, "  "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("IngestJSONLFile(blank) = %v, want it to wrap ErrInvalidArgument", err)
	}
	missing := filepath.Join(t.TempDir(), "absent.jsonl")
	if _, err := ingester.IngestJSONLFile(ctx, missing); err == nil {
		t.Fatal("IngestJSONLFile(missing) = nil, want an error")
	}
}

func TestIngestJSONLStopsOnContextCancellation(t *testing.T) {
	ingester, s := testIngester(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	body := encodeRecord(t, testTelemetry("run-1")) + "\n"
	_, err := ingester.IngestJSONL(ctx, strings.NewReader(body), "cancelled.jsonl")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("IngestJSONL() = %v, want context.Canceled", err)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != 0 {
		t.Fatalf("stored runs = %d, want 0", got)
	}
}

func TestIngestRotatedReadsGenerationsOldestFirst(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	dir := t.TempDir()
	newest := writeJSONLAt(t, dir, "collector.jsonl", encodeRecord(t, testTelemetry("run-newest")))
	older := writeJSONLAt(t, dir, "collector.jsonl.1", encodeRecord(t, testTelemetry("run-middle")))
	oldest := writeJSONLAt(t, dir, "collector.jsonl.2", encodeRecord(t, testTelemetry("run-oldest")))
	if newest == older || older == oldest {
		t.Fatal("rotation fixtures collided")
	}

	report, err := ingester.IngestRotated(ctx, newest, 5)
	if err != nil {
		t.Fatalf("IngestRotated() = %v", err)
	}
	if report.Files != 3 {
		t.Fatalf("Files = %d, want 3", report.Files)
	}
	if report.Created != 3 || report.Failed != 0 {
		t.Fatalf("report = %+v, want three created runs", report)
	}

	// The oldest generation was imported first, so the event stream holds the
	// runs in the order they happened.
	events, err := s.ListEventsAfter(ctx, 0, 20)
	if err != nil {
		t.Fatalf("ListEventsAfter() = %v", err)
	}
	order := make([]string, 0, len(events))
	for _, ev := range events {
		if ev.Kind != EventTelemetryIngested {
			continue
		}
		var payload struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal([]byte(ev.Payload), &payload); err != nil {
			t.Fatalf("decode event payload %q: %v", ev.Payload, err)
		}
		order = append(order, payload.RunID)
	}
	want := []string{"run-oldest", "run-middle", "run-newest"}
	if len(order) != len(want) {
		t.Fatalf("event order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("event order = %v, want %v", order, want)
		}
	}
}

func TestIngestRotatedStopsAtFirstMissingGeneration(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	dir := t.TempDir()
	newest := writeJSONLAt(t, dir, "collector.jsonl", encodeRecord(t, testTelemetry("run-newest")))
	writeJSONLAt(t, dir, "collector.jsonl.1", encodeRecord(t, testTelemetry("run-middle")))
	// There is a hole at generation 2, so generation 3 must not be read.
	writeJSONLAt(t, dir, "collector.jsonl.3", encodeRecord(t, testTelemetry("run-orphan")))

	report, err := ingester.IngestRotated(ctx, newest, 4)
	if err != nil {
		t.Fatalf("IngestRotated() = %v", err)
	}
	if report.Files != 2 {
		t.Fatalf("Files = %d, want 2", report.Files)
	}
	if report.Created != 2 {
		t.Fatalf("Created = %d, want 2", report.Created)
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry WHERE run_id = ?", "run-orphan"); got != 0 {
		t.Fatalf("the run beyond the gap was read: %d rows", got)
	}
}

func TestIngestRotatedHonoursGenerationCount(t *testing.T) {
	dir := t.TempDir()
	newest := writeJSONLAt(t, dir, "collector.jsonl", encodeRecord(t, testTelemetry("run-newest")))
	writeJSONLAt(t, dir, "collector.jsonl.1", encodeRecord(t, testTelemetry("run-middle")))

	tests := []struct {
		name        string
		generations int
		wantFiles   int
	}{
		{name: "zero generations reads only the live log", generations: 0, wantFiles: 1},
		{name: "one generation adds a single archive", generations: 1, wantFiles: 2},
		{name: "asking for more generations than exist is fine", generations: 9, wantFiles: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester, s := testIngester(t)
			ctx := testContext(t)

			report, err := ingester.IngestRotated(ctx, newest, tt.generations)
			if err != nil {
				t.Fatalf("IngestRotated() = %v", err)
			}
			if report.Files != tt.wantFiles {
				t.Fatalf("Files = %d, want %d", report.Files, tt.wantFiles)
			}
			if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got < 1 {
				t.Fatalf("stored runs = %d, want at least 1", got)
			}
		})
	}

}

func TestIngestRotatedRejectsBadArguments(t *testing.T) {
	ingester, _ := testIngester(t)
	ctx := testContext(t)

	if _, err := ingester.IngestRotated(ctx, "   ", 1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("IngestRotated(blank) = %v, want it to wrap ErrInvalidArgument", err)
	}
	dir := t.TempDir()
	live := writeJSONLAt(t, dir, "collector.jsonl", encodeRecord(t, testTelemetry("run-1")))
	if _, err := ingester.IngestRotated(ctx, live, -1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("IngestRotated(-1) = %v, want it to wrap ErrInvalidArgument", err)
	}
	missing := filepath.Join(dir, "absent.jsonl")
	if _, err := ingester.IngestRotated(ctx, missing, 2); err == nil {
		t.Fatal("IngestRotated(missing) = nil, want an error")
	}
}
