package telemetry

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// baseStarted is the fixed start time of every test run, so that a test never
// depends on the clock.
var baseStarted = time.Date(2026, 5, 6, 7, 8, 9, 123456000, time.UTC)

// testStore opens and migrates a store in a fresh temporary directory.
func testStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "hivework.db"))
	if err != nil {
		t.Fatalf("store.Open(): %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("store.Close(): %v", err)
		}
	})
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	return s
}

// testIngester returns an Ingester on a fresh migrated store.
func testIngester(t *testing.T) (*Ingester, *store.Store) {
	t.Helper()
	s := testStore(t)
	ingester, err := New(s)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	return ingester, s
}

// testTelemetry returns a fully populated run record. MaxSteps stays 0, which
// the protocol defines as a run without a step limit, so that the default
// record also covers that case.
func testTelemetry(runID string) protocol.RunTelemetry {
	started := baseStarted
	ended := started.Add(90 * time.Second)
	return protocol.RunTelemetry{
		RunID:                 runID,
		SessionID:             "session-alpha",
		ProjectID:             "project-alpha",
		WorkID:                "work-alpha",
		WorktreePath:          "/tmp/worktree-alpha",
		BranchName:            "feat/telemetry-ingest",
		Harness:               "workbee",
		HarnessVersion:        "0.6.0",
		Model:                 "model-a",
		Role:                  protocol.RunRoleWorker,
		PromptPrefixHash:      "blake3:alpha",
		StartedAt:             started,
		EndedAt:               &ended,
		DurationMs:            90_000,
		StopReason:            "completed",
		BaseCommit:            "1111111111111111111111111111111111111111",
		CompletedCommit:       "2222222222222222222222222222222222222222",
		Steps:                 12,
		MaxSteps:              0,
		InputTokens:           1_200,
		CacheReadTokens:       8_800,
		CacheWriteTokens:      640,
		OutputTokens:          900,
		EstimatedCostUSD:      0.42,
		PrefixDriftCount:      1,
		BrokerCacheHits:       5,
		BrokerCacheMisses:     2,
		BrokerCacheRejections: 1,
		CodemodeSearchCalls:   3,
		CodemodeExecCalls:     4,
		CodemodeHostCalls:     1,
		PreflightRejects:      0,
		SandboxOOMKills:       0,
		SandboxTimeouts:       1,
		OutputSpillCount:      2,
		PolicyDenies:          1,
		LoopBreakerTrips:      0,
		CompactionCount:       2,
		ExecQueueWaitMs:       15,
		RAMThrottleMs:         3,
		RawJSON:               json.RawMessage(`{"note":"run"}`),
		IngestedAt:            started.Add(2*time.Minute + 500*time.Microsecond),
	}
}

// shiftedTelemetry moves a record forward in time, keeping its end time after
// its start time so that the record stays valid.
func shiftedTelemetry(rec protocol.RunTelemetry, by time.Duration) protocol.RunTelemetry {
	rec.StartedAt = rec.StartedAt.Add(by)
	rec.IngestedAt = rec.IngestedAt.Add(by)
	if rec.EndedAt != nil {
		ended := rec.EndedAt.Add(by)
		rec.EndedAt = &ended
	}
	return rec
}

// testTranscript returns a transcript chunk for tests.
func testTranscript(transcriptID, content string) protocol.TranscriptChunk {
	return protocol.TranscriptChunk{
		TranscriptID: transcriptID,
		SessionID:    "session-alpha",
		ProjectID:    "project-alpha",
		WorkID:       "work-alpha",
		Source:       "workbee",
		Role:         protocol.RunRoleWorker,
		Content:      content,
		CreatedAt:    baseStarted,
	}
}

// countEvents returns how many event log rows of the given kind exist.
func countEvents(t *testing.T, s *store.Store, kind string) int {
	t.Helper()
	var count int
	err := s.ReadDB().QueryRowContext(context.Background(),
		"SELECT count(*) FROM event_log WHERE kind = ?", kind).Scan(&count)
	if err != nil {
		t.Fatalf("count events of kind %q: %v", kind, err)
	}
	return count
}

// scalarInt returns one integer column from a query.
func scalarInt(t *testing.T, s *store.Store, query string, args ...any) int {
	t.Helper()
	var value int
	if err := s.ReadDB().QueryRowContext(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

// scalarString returns one text column from a query.
func scalarString(t *testing.T, s *store.Store, query string, args ...any) string {
	t.Helper()
	var value string
	if err := s.ReadDB().QueryRowContext(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

// testContext returns a context that expires with the test.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}
