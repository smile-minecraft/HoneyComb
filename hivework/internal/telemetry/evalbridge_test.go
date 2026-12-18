package telemetry

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestEvalRecordsJoinScorecardMetadata(t *testing.T) {
	ingester, _ := testIngester(t)
	ctx := testContext(t)

	first := testTelemetry("run-1")
	second := shiftedTelemetry(testTelemetry("run-2"), 3600*1e9)
	second.Model = "model-b"
	if _, err := ingester.IngestTelemetry(ctx, first); err != nil {
		t.Fatalf("IngestTelemetry(run-1) = %v", err)
	}
	if _, err := ingester.IngestTelemetry(ctx, second); err != nil {
		t.Fatalf("IngestTelemetry(run-2) = %v", err)
	}

	meta := map[string]EvalMeta{
		"run-1": {
			Tags: []string{"go", "sqlite"},
			Risk: "low",
			Outcome: eval.Outcome{
				Attempts:      1,
				Verdict:       eval.VerdictApprove,
				VerifiedGreen: true,
			},
		},
	}

	records, err := ingester.EvalRecords(ctx, TelemetryFilter{}, meta)
	if err != nil {
		t.Fatalf("EvalRecords() = %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("EvalRecords() returned %d records, want 2", len(records))
	}
	if records[0].RunID != "run-1" || records[1].RunID != "run-2" {
		t.Fatalf("record order = [%s %s], want the oldest run first", records[0].RunID, records[1].RunID)
	}

	if records[0].Tags[0] != "go" || records[0].Tags[1] != "sqlite" {
		t.Fatalf("records[0].Tags = %v, want [go sqlite]", records[0].Tags)
	}
	if records[0].Risk != "low" {
		t.Fatalf("records[0].Risk = %q, want low", records[0].Risk)
	}
	if !records[0].Outcome.FirstPass() {
		t.Fatalf("records[0].Outcome = %+v, want a first-pass outcome", records[0].Outcome)
	}
	if records[0].Telemetry.RunID != "run-1" {
		t.Fatalf("records[0] telemetry = %+v, want the stored run", records[0].Telemetry)
	}

	// A run without metadata keeps its telemetry and reports no outcome, which
	// leaves it out of the first-pass dimension.
	if len(records[1].Tags) != 0 || records[1].Risk != "" {
		t.Fatalf("records[1] metadata = %+v, want it empty", records[1])
	}
	if records[1].Outcome != (eval.Outcome{}) {
		t.Fatalf("records[1].Outcome = %+v, want the zero outcome", records[1].Outcome)
	}
	if records[1].Telemetry.RunID != "run-2" {
		t.Fatalf("records[1] telemetry = %+v, want the stored run", records[1].Telemetry)
	}
}

func TestEvalRecordsHonoursTheTelemetryFilter(t *testing.T) {
	ingester, _ := testIngester(t)
	ctx := testContext(t)

	worker := testTelemetry("run-worker")
	reviewer := shiftedTelemetry(testTelemetry("run-reviewer"), 3600*1e9)
	reviewer.Role = protocol.RunRoleReviewer
	for _, rec := range []protocol.RunTelemetry{worker, reviewer} {
		if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
			t.Fatalf("IngestTelemetry(%s) = %v", rec.RunID, err)
		}
	}

	records, err := ingester.EvalRecords(ctx, TelemetryFilter{Role: protocol.RunRoleReviewer}, nil)
	if err != nil {
		t.Fatalf("EvalRecords() = %v", err)
	}
	if len(records) != 1 || records[0].RunID != "run-reviewer" {
		t.Fatalf("EvalRecords() = %+v, want only the reviewer run", records)
	}
}

func TestRecommendModelFromStoredTelemetry(t *testing.T) {
	ingester, s := testIngester(t)
	ctx := testContext(t)

	healthy := func(runID, model string) protocol.RunTelemetry {
		rec := testTelemetry(runID)
		rec.Model = model
		rec.Role = protocol.RunRoleWorker
		return rec
	}
	// A second pair of runs for the weaker model, one of which stalled and was
	// rejected after several attempts.
	weak := func(runID, model string, offset int64) protocol.RunTelemetry {
		rec := testTelemetry(runID)
		rec.Model = model
		rec.Role = protocol.RunRoleWorker
		rec.PolicyDenies = 8
		rec.SandboxTimeouts = 2
		rec.CacheReadTokens = 0
		rec.CodemodeSearchCalls = 0
		rec.CodemodeExecCalls = 0
		return shiftedTelemetry(rec, time.Duration(offset)*time.Second)
	}

	runs := []protocol.RunTelemetry{
		healthy("run-a1", "model-a"),
		healthy("run-a2", "model-a"),
		weak("run-b1", "model-b", 60),
		weak("run-b2", "model-b", 120),
	}
	for _, rec := range runs {
		if _, err := ingester.IngestTelemetry(ctx, rec); err != nil {
			t.Fatalf("IngestTelemetry(%s) = %v", rec.RunID, err)
		}
	}
	if got := scalarInt(t, s, "SELECT count(*) FROM run_telemetry"); got != len(runs) {
		t.Fatalf("stored runs = %d, want %d", got, len(runs))
	}

	meta := map[string]EvalMeta{
		"run-a1": {Tags: []string{"go"}, Risk: "normal", Outcome: eval.Outcome{Attempts: 1, Verdict: eval.VerdictApprove, VerifiedGreen: true}},
		"run-a2": {Tags: []string{"go"}, Risk: "normal", Outcome: eval.Outcome{Attempts: 1, Verdict: eval.VerdictApprove, VerifiedGreen: true}},
		"run-b1": {Tags: []string{"go"}, Risk: "normal", Outcome: eval.Outcome{Attempts: 3, Verdict: eval.VerdictReject, Stalled: true}},
		"run-b2": {Tags: []string{"go"}, Risk: "normal", Outcome: eval.Outcome{Attempts: 2, Verdict: eval.VerdictReject}},
	}

	candidates, err := ingester.RecommendModel(ctx, TelemetryFilter{}, meta, eval.DefaultRecommender(), protocol.RunRoleWorker, []string{"go"})
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("RecommendModel() returned %d candidates, want 2", len(candidates))
	}
	if candidates[0].Model != "model-a" || candidates[1].Model != "model-b" {
		t.Fatalf("ranking = [%s %s], want [model-a model-b]", candidates[0].Model, candidates[1].Model)
	}
	if candidates[0].Samples != 2 || candidates[1].Samples != 2 {
		t.Fatalf("samples = [%d %d], want [2 2]", candidates[0].Samples, candidates[1].Samples)
	}
	if candidates[0].Role != protocol.RunRoleWorker {
		t.Fatalf("candidate role = %q, want %q", candidates[0].Role, protocol.RunRoleWorker)
	}
	if candidates[0].Score <= candidates[1].Score {
		t.Fatalf("model-a scored %g, want more than the %g of model-b", candidates[0].Score, candidates[1].Score)
	}
	// The weaker model loses points on hygiene, stability and efficiency,
	// which is the whole reason it ranks second.
	strongScores := dimensionScores(t, candidates[0].Dimensions)
	weakScores := dimensionScores(t, candidates[1].Dimensions)
	for _, key := range []string{eval.DimHygiene, eval.DimStability, eval.DimEfficiency} {
		if strongScores[key] <= weakScores[key] {
			t.Fatalf("model-a %s = %g, want more than the %g of model-b", key, strongScores[key], weakScores[key])
		}
	}

	// A recommender that needs more runs than any model has ranks nothing.
	strict, err := ingester.RecommendModel(ctx, TelemetryFilter{}, meta, eval.Recommender{MinSamples: 3}, protocol.RunRoleWorker, nil)
	if err != nil {
		t.Fatalf("RecommendModel() = %v", err)
	}
	if len(strict) != 0 {
		t.Fatalf("RecommendModel() with MinSamples 3 returned %d candidates, want 0", len(strict))
	}
}

// dimensionScores indexes a scorecard's dimensions by key and fails the test
// when a dimension is missing.
func dimensionScores(t *testing.T, dims []eval.Dimension) map[string]float64 {
	t.Helper()
	scores := make(map[string]float64, len(dims))
	for _, dim := range dims {
		scores[dim.Key] = dim.Score
	}
	for _, key := range []string{eval.DimFirstPass, eval.DimHygiene, eval.DimStability, eval.DimEfficiency, eval.DimCostLatency} {
		if _, ok := scores[key]; !ok {
			t.Fatalf("dimensions = %v, want the %s dimension", scores, key)
		}
	}
	return scores
}
