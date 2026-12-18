package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestIngestTelemetryIsIdempotent(t *testing.T) {
	h := newHarness(t)
	record := runTelemetry("run-1", "model-a", protocol.RunRoleWorker, baseTime)

	first, err := h.engine.IngestTelemetry(h.ctx, record)
	if err != nil {
		t.Fatalf("IngestTelemetry() = %v", err)
	}
	if !first.Created {
		t.Fatalf("first ingest = %+v, want created", first)
	}

	again, err := h.engine.IngestTelemetry(h.ctx, record)
	if err != nil {
		t.Fatalf("IngestTelemetry(again) = %v", err)
	}
	if !again.Unchanged {
		t.Fatalf("second ingest = %+v, want unchanged", again)
	}
	if again.Created || again.Updated {
		t.Fatalf("second ingest = %+v, want no writes", again)
	}

	changed := record
	changed.OutputTokens = 1500
	updated, err := h.engine.IngestTelemetry(h.ctx, changed)
	if err != nil {
		t.Fatalf("IngestTelemetry(changed) = %v", err)
	}
	if !updated.Updated {
		t.Fatalf("changed ingest = %+v, want updated", updated)
	}
}

func TestIngestJSONLFileReportsBadLines(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.jsonl")

	first, err := json.Marshal(runTelemetry("run-a", "model-a", protocol.RunRoleWorker, baseTime))
	if err != nil {
		t.Fatalf("marshal first run: %v", err)
	}
	second, err := json.Marshal(runTelemetry("run-b", "model-b", protocol.RunRoleWorker, baseTime.Add(time.Hour)))
	if err != nil {
		t.Fatalf("marshal second run: %v", err)
	}
	body := string(first) + "\n{not json\n" + string(second) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	report, err := h.engine.IngestJSONLFile(h.ctx, path)
	if err != nil {
		t.Fatalf("IngestJSONLFile() = %v", err)
	}
	if report.Files != 1 {
		t.Fatalf("IngestJSONLFile().Files = %d, want 1", report.Files)
	}
	if report.Lines != 3 {
		t.Fatalf("IngestJSONLFile().Lines = %d, want 3", report.Lines)
	}
	if report.Created != 2 {
		t.Fatalf("IngestJSONLFile().Created = %d, want 2", report.Created)
	}
	if report.Failed != 1 {
		t.Fatalf("IngestJSONLFile().Failed = %d, want 1", report.Failed)
	}
	if report.Ingested() != 2 {
		t.Fatalf("IngestJSONLFile().Ingested() = %d, want 2", report.Ingested())
	}

	repeat, err := h.engine.IngestJSONLFile(h.ctx, path)
	if err != nil {
		t.Fatalf("IngestJSONLFile(repeat) = %v", err)
	}
	if repeat.Ingested() != 0 || repeat.Unchanged != 2 {
		t.Fatalf("IngestJSONLFile(repeat) = %+v, want two unchanged runs", repeat)
	}
}

func TestIngestRotatedReadsOlderGenerations(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.jsonl")

	oldest, err := json.Marshal(runTelemetry("run-old", "model-a", protocol.RunRoleWorker, baseTime))
	if err != nil {
		t.Fatalf("marshal oldest: %v", err)
	}
	newest, err := json.Marshal(runTelemetry("run-new", "model-a", protocol.RunRoleWorker, baseTime.Add(time.Hour)))
	if err != nil {
		t.Fatalf("marshal newest: %v", err)
	}
	if err := os.WriteFile(path+".1", []byte(string(oldest)+"\n"), 0o600); err != nil {
		t.Fatalf("write generation: %v", err)
	}
	if err := os.WriteFile(path, []byte(string(newest)+"\n"), 0o600); err != nil {
		t.Fatalf("write current: %v", err)
	}

	report, err := h.engine.IngestRotated(h.ctx, path, 2)
	if err != nil {
		t.Fatalf("IngestRotated() = %v", err)
	}
	if report.Files != 2 {
		t.Fatalf("IngestRotated().Files = %d, want 2", report.Files)
	}
	if report.Created != 2 {
		t.Fatalf("IngestRotated().Created = %d, want 2", report.Created)
	}
}

func TestAppendAndSearchTranscripts(t *testing.T) {
	h := newHarness(t)
	chunk := protocol.TranscriptChunk{
		TranscriptID: "tx-1",
		SessionID:    "session-alpha",
		ProjectID:    h.project.ID,
		Source:       "hivework",
		Role:         "assistant",
		Content:      "The verification contract runs the unit suite before review.",
		CreatedAt:    baseTime,
	}
	if err := h.engine.AppendTranscript(h.ctx, chunk); err != nil {
		t.Fatalf("AppendTranscript() = %v", err)
	}

	hits, err := h.engine.SearchTranscripts(h.ctx, TranscriptSearchInput{
		Query:     "verification contract",
		ProjectID: h.project.ID,
	})
	if err != nil {
		t.Fatalf("SearchTranscripts() = %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("SearchTranscripts() returned no hits")
	}
	if hits[0].TranscriptID != chunk.TranscriptID {
		t.Fatalf("SearchTranscripts() top hit = %+v, want %s", hits[0], chunk.TranscriptID)
	}

	records, err := h.engine.ListTranscripts(h.ctx, TranscriptListInput{ProjectID: h.project.ID})
	if err != nil {
		t.Fatalf("ListTranscripts() = %v", err)
	}
	if len(records) != 1 || records[0].TranscriptID != chunk.TranscriptID {
		t.Fatalf("ListTranscripts() = %+v, want the appended chunk", records)
	}
	if records[0].Content != chunk.Content {
		t.Fatalf("ListTranscripts()[0].Content = %q, want %q", records[0].Content, chunk.Content)
	}
}

func TestScorecardAndRecommendationReadStoredRuns(t *testing.T) {
	h := newHarness(t)
	meta := map[string]RunMeta{}
	for index := 0; index < 4; index++ {
		runID := "run-worker-" + string(rune('a'+index))
		record := runTelemetry(runID, "model-alpha", protocol.RunRoleWorker, baseTime.Add(time.Duration(index)*time.Hour))
		if _, err := h.engine.IngestTelemetry(h.ctx, record); err != nil {
			t.Fatalf("IngestTelemetry(%s) = %v", runID, err)
		}
		meta[runID] = RunMeta{Tags: []string{"go", "sqlite"}, Risk: "normal", Outcome: outcome(1)}
	}

	card, err := h.engine.Scorecard(h.ctx, ScorecardInput{
		Role:  protocol.RunRoleWorker,
		Model: "model-alpha",
		Tags:  []string{"go"},
		Meta:  meta,
	})
	if err != nil {
		t.Fatalf("Scorecard() = %v", err)
	}
	if card.Role != protocol.RunRoleWorker {
		t.Fatalf("Scorecard().Role = %q, want %q", card.Role, protocol.RunRoleWorker)
	}
	if card.Samples != 4 {
		t.Fatalf("Scorecard().Samples = %d, want 4", card.Samples)
	}
	if card.Score <= 0 {
		t.Fatalf("Scorecard().Score = %v, want a positive score", card.Score)
	}

	candidates, err := h.engine.RecommendModel(h.ctx, RecommendInput{
		Role: protocol.RunRoleWorker,
		Tags: []string{"go"},
		Meta: meta,
	})
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("RecommendModel() = %+v, want one candidate", candidates)
	}
	if candidates[0].Model != "model-alpha" || candidates[0].Rank != 1 {
		t.Fatalf("RecommendModel()[0] = %+v, want model-alpha ranked first", candidates[0])
	}
}
