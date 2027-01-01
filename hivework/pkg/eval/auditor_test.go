package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// archivedBenchmarkDir is the held-out set the auditor reads in these tests. It
// lives in the workbee module, beside the harness that is audited.
func archivedBenchmarkDir() string {
	return filepath.Join("..", "..", "..", "workbee", "testdata", "harness-bench", "v1")
}

// loadArchivedSet loads the archived set or fails the test.
func loadArchivedSet(t *testing.T) *BenchmarkSet {
	t.Helper()
	set, err := LoadBenchmarkSet(archivedBenchmarkDir())
	if err != nil {
		t.Fatalf("LoadBenchmarkSet() error = %v", err)
	}
	return set
}

// fakeRunner answers every trial from a fixed table, so the audit runs with no
// model and produces the same numbers every time.
type fakeRunner struct {
	// scores maps a condition to the score of every trial of it.
	scores map[string]float64
	// passed maps a condition to whether the trials of it pass.
	passed map[string]bool
	// requests records what the auditor asked for.
	requests []TrialRequest
}

// Run answers one request from the fixed table.
func (r *fakeRunner) Run(_ context.Context, request TrialRequest) (TrialResult, error) {
	r.requests = append(r.requests, request)
	return TrialResult{Passed: r.passed[request.Condition], Score: r.scores[request.Condition]}, nil
}

// newFakeRunner returns a runner whose candidate condition is better than its
// baseline, with a per question adjustment so the questions do not all tie.
func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		scores: map[string]float64{ConditionBaseline: 60, ConditionCandidate: 72},
		passed: map[string]bool{ConditionBaseline: false, ConditionCandidate: true},
	}
}

// collectAuditTrials runs the paired plan of the archived set through the fake
// runner and returns the recorded trials.
func collectAuditTrials(t *testing.T, set *BenchmarkSet, runner HarnessRunner, trials int) []Trial {
	t.Helper()
	plan := PairedPlan(set,
		TrialPlan{ModelID: "model-baseline", HarnessID: "harness-v1"},
		TrialPlan{ModelID: "model-baseline", HarnessID: "harness-v2"},
		trials)
	collected, err := CollectTrials(context.Background(), runner, set, plan)
	if err != nil {
		t.Fatalf("CollectTrials() error = %v", err)
	}
	return collected
}

// TestLoadBenchmarkSetReadsTheArchivedSet pins the loader: the archived set is
// complete, fingerprinted and covers more than one kind and difficulty.
func TestLoadBenchmarkSetReadsTheArchivedSet(t *testing.T) {
	set := loadArchivedSet(t)
	if len(set.Questions) < MinBenchmarkQuestions {
		t.Fatalf("the archived set holds %d questions, want at least %d", len(set.Questions), MinBenchmarkQuestions)
	}
	if set.Set != "v1" {
		t.Errorf("Set = %q, want v1", set.Set)
	}
	if len(set.Fingerprint()) != 64 {
		t.Errorf("Fingerprint() = %q, want a SHA-256 hex digest", set.Fingerprint())
	}
	kinds, difficulties := map[string]bool{}, map[string]bool{}
	for i, question := range set.Questions {
		if err := question.Validate(); err != nil {
			t.Errorf("question %d does not validate: %v", i, err)
		}
		kinds[question.Kind] = true
		difficulties[question.Difficulty] = true
		if i > 0 && set.Questions[i-1].ID >= question.ID {
			t.Errorf("the questions are not ordered by id: %q came before %q", set.Questions[i-1].ID, question.ID)
		}
	}
	if len(kinds) < 4 {
		t.Errorf("the set covers %d kinds, want more than one kind of work: %v", len(kinds), kinds)
	}
	if len(difficulties) != len(benchmarkDifficulties) {
		t.Errorf("the set covers the difficulties %v, want all of %v", difficulties, benchmarkDifficulties)
	}
	if _, ok := set.Question("hb-01"); !ok {
		t.Error("the set does not hold the question hb-01")
	}
	if _, ok := set.Question("hb-missing"); ok {
		t.Error("Question(hb-missing) reported a question")
	}
	// The fingerprint covers the file hashes, so a changed hash changes it.
	files := set.Files()
	if len(files) == 0 {
		t.Fatal("Files() is empty")
	}
	changed := append([]benchmarkFile(nil), files...)
	changed[0].SHA256 = strings.Repeat("0", 64)
	if benchmarkFingerprint(changed) == set.Fingerprint() {
		t.Error("the fingerprint did not change with a file hash")
	}
}

// TestLoadBenchmarkSetRefusesATamperedSet pins the integrity check: one changed
// byte of the set is refused, and so is a set whose manifest was edited to
// match a changed file.
func TestLoadBenchmarkSetRefusesATamperedSet(t *testing.T) {
	dir := copyBenchmarkSet(t, archivedBenchmarkDir())
	questionPath := filepath.Join(dir, benchmarkQuestionFile)
	raw, err := os.ReadFile(questionPath)
	if err != nil {
		t.Fatalf("read the questions: %v", err)
	}
	if err := os.WriteFile(questionPath, append(raw, []byte(" ")...), 0o644); err != nil {
		t.Fatalf("tamper with the questions: %v", err)
	}
	if _, err := LoadBenchmarkSet(dir); err == nil {
		t.Fatal("LoadBenchmarkSet() error = nil, want a refusal for a changed file")
	} else if !errors.Is(err, ErrBenchmark) {
		t.Errorf("LoadBenchmarkSet() error = %v, want ErrBenchmark", err)
	}
	// Editing the recorded hash to match does not help either: the fingerprint
	// covers the hashes.
	manifestPath := filepath.Join(dir, benchmarkManifestFile)
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read the manifest: %v", err)
	}
	var manifest benchmarkManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("decode the manifest: %v", err)
	}
	sum, err := hashBenchmarkFile(questionPath)
	if err != nil {
		t.Fatalf("hash the questions: %v", err)
	}
	manifest.Files[0].SHA256 = sum
	patched, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	if err := os.WriteFile(manifestPath, append(patched, '\n'), 0o644); err != nil {
		t.Fatalf("write the manifest: %v", err)
	}
	_, err = LoadBenchmarkSet(dir)
	if err == nil {
		t.Fatal("LoadBenchmarkSet() error = nil, want a refusal for a changed fingerprint")
	}
	if !strings.Contains(err.Error(), "fingerprint") {
		t.Errorf("LoadBenchmarkSet() error = %v, want it to name the fingerprint", err)
	}
}

// TestLoadBenchmarkSetRefusesASetThatIsTooSmall pins the smallest set an audit
// accepts: fewer than MinBenchmarkQuestions questions is refused even when the
// manifest is consistent.
func TestLoadBenchmarkSetRefusesASetThatIsTooSmall(t *testing.T) {
	dir := t.TempDir()
	questions := []BenchmarkQuestion{
		{ID: "hb-01", Kind: QuestionKindBugFix, Difficulty: DifficultyEasy, Prompt: "fix the bug"},
		{ID: "hb-02", Kind: QuestionKindDocs, Difficulty: DifficultyHard, Prompt: "write the doc"},
	}
	if err := writeBenchmarkSet(t, dir, "small", questions); err != nil {
		t.Fatalf("write the set: %v", err)
	}
	_, err := LoadBenchmarkSet(dir)
	if err == nil {
		t.Fatal("LoadBenchmarkSet() error = nil, want a refusal for a set of two questions")
	}
	if !strings.Contains(err.Error(), "at least") {
		t.Errorf("LoadBenchmarkSet() error = %v, want it to name the minimum", err)
	}
	// The same builder with enough questions loads, which is what makes the
	// refusal above about the size and not about the builder.
	enough := make([]BenchmarkQuestion, 0, MinBenchmarkQuestions)
	for i := 0; i < MinBenchmarkQuestions; i++ {
		enough = append(enough, BenchmarkQuestion{
			ID:         fmt.Sprintf("hb-%02d", i+1),
			Kind:       QuestionKindBugFix,
			Difficulty: DifficultyMedium,
			Prompt:     "do the work",
		})
	}
	dir = t.TempDir()
	if err := writeBenchmarkSet(t, dir, "enough", enough); err != nil {
		t.Fatalf("write the set: %v", err)
	}
	if _, err := LoadBenchmarkSet(dir); err != nil {
		t.Errorf("LoadBenchmarkSet() error = %v, want a set of %d questions accepted", err, MinBenchmarkQuestions)
	}
}

// TestCollectTrialsRunsPairedTrials pins the runner path: every question runs
// both conditions at least three times, every trial names its model, harness
// and number, and two runs of the same plan record the same trials.
func TestCollectTrialsRunsPairedTrials(t *testing.T) {
	set := loadArchivedSet(t)
	runner := newFakeRunner()
	trials := collectAuditTrials(t, set, runner, 0)
	want := len(set.Questions) * 2 * MinPairedTrials
	if len(trials) != want {
		t.Fatalf("CollectTrials() recorded %d trials, want %d", len(trials), want)
	}
	if len(runner.requests) != want {
		t.Errorf("the runner saw %d requests, want %d", len(runner.requests), want)
	}
	numbers := map[string]map[int]bool{}
	for _, trial := range trials {
		if err := trial.Validate(set); err != nil {
			t.Fatalf("trial %+v does not validate: %v", trial, err)
		}
		key := trial.QuestionID + "/" + trial.Condition
		if numbers[key] == nil {
			numbers[key] = map[int]bool{}
		}
		numbers[key][trial.Trial] = true
	}
	for _, question := range set.Questions {
		for _, condition := range []string{ConditionBaseline, ConditionCandidate} {
			key := question.ID + "/" + condition
			if got := len(numbers[key]); got < MinPairedTrials {
				t.Errorf("%s ran %d distinct trials, want at least %d", key, got, MinPairedTrials)
			}
		}
	}
	again := collectAuditTrials(t, set, newFakeRunner(), 0)
	if !reflect.DeepEqual(trials, again) {
		t.Error("two runs of the same plan recorded different trials")
	}
}

// TestCollectTrialsRefusesFewerThanThreeTrials pins the paired minimum: a plan
// that asks for two trials of a condition is refused before anything runs.
func TestCollectTrialsRefusesFewerThanThreeTrials(t *testing.T) {
	set := loadArchivedSet(t)
	plan := PairedPlan(set,
		TrialPlan{ModelID: "model-baseline", HarnessID: "harness-v1"},
		TrialPlan{ModelID: "model-baseline", HarnessID: "harness-v2"},
		MinPairedTrials-1)
	runner := newFakeRunner()
	_, err := CollectTrials(context.Background(), runner, set, plan)
	if err == nil {
		t.Fatal("CollectTrials() error = nil, want a refusal for two trials per condition")
	}
	if !errors.Is(err, ErrTrial) {
		t.Errorf("CollectTrials() error = %v, want ErrTrial", err)
	}
	if len(runner.requests) != 0 {
		t.Errorf("the runner ran %d trials, want none", len(runner.requests))
	}
}

// TestAuditHarnessRefusesFewerThanThreeTrials pins the same threshold on the
// audit itself: recorded trials of two per condition do not compare.
func TestAuditHarnessRefusesFewerThanThreeTrials(t *testing.T) {
	set := loadArchivedSet(t)
	trials := collectAuditTrials(t, set, newFakeRunner(), MinPairedTrials)
	short := make([]Trial, 0, len(trials))
	for _, trial := range trials {
		if trial.Trial <= MinPairedTrials-1 {
			short = append(short, trial)
		}
	}
	_, err := AuditHarness(AuditRequest{Set: set, Trials: short})
	if err == nil {
		t.Fatal("AuditHarness() error = nil, want a refusal for two trials per condition")
	}
	if !errors.Is(err, ErrTrial) {
		t.Errorf("AuditHarness() error = %v, want ErrTrial", err)
	}
	if !strings.Contains(err.Error(), "at least 3") {
		t.Errorf("AuditHarness() error = %v, want it to name the threshold", err)
	}
}

// TestAuditHarnessRefusesATrialWithoutAModel pins the attribution rule: a trial
// that cannot name its model is refused, because its result cannot be
// attributed to a harness.
func TestAuditHarnessRefusesATrialWithoutAModel(t *testing.T) {
	set := loadArchivedSet(t)
	trials := collectAuditTrials(t, set, newFakeRunner(), MinPairedTrials)
	for i, trial := range trials {
		if trial.ModelID != "" {
			continue
		}
		t.Fatalf("trial %d has no model already", i)
	}
	nameless := append([]Trial(nil), trials...)
	nameless[0].ModelID = "   "
	_, err := AuditHarness(AuditRequest{Set: set, Trials: nameless})
	if err == nil {
		t.Fatal("AuditHarness() error = nil, want a refusal for a trial without a model")
	}
	if !errors.Is(err, ErrTrial) {
		t.Errorf("AuditHarness() error = %v, want ErrTrial", err)
	}
	if !strings.Contains(err.Error(), "modelId") {
		t.Errorf("AuditHarness() error = %v, want it to name the model id", err)
	}
	// A trial with no question, no harness or a score out of range is refused
	// the same way.
	for name, mutate := range map[string]func(*Trial){
		"question": func(trial *Trial) { trial.QuestionID = "hb-nope" },
		"harness":  func(trial *Trial) { trial.HarnessID = "" },
		"condition": func(trial *Trial) {
			trial.Condition = "winner"
		},
		"trial number": func(trial *Trial) { trial.Trial = 0 },
		"score":        func(trial *Trial) { trial.Score = 140 },
	} {
		broken := append([]Trial(nil), trials...)
		mutate(&broken[0])
		if _, err := AuditHarness(AuditRequest{Set: set, Trials: broken}); err == nil {
			t.Errorf("AuditHarness() accepted a trial with a broken %s", name)
		}
	}
}

// TestAuditHarnessIsReproducible pins the determinism of the report: the same
// trials in any order produce byte identical JSON, and the report names the
// fingerprint of the set and every model that ran.
func TestAuditHarnessIsReproducible(t *testing.T) {
	set := loadArchivedSet(t)
	trials := collectAuditTrials(t, set, newFakeRunner(), MinPairedTrials)
	first, err := AuditHarness(AuditRequest{Set: set, Trials: trials})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	shuffled := append([]Trial(nil), trials...)
	sort.SliceStable(shuffled, func(i, j int) bool { return shuffled[i].Trial > shuffled[j].Trial })
	second, err := AuditHarness(AuditRequest{Set: set, Trials: shuffled})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	firstRaw, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	secondRaw, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(firstRaw) != string(secondRaw) {
		t.Errorf("the report is not reproducible:\n%s\n%s", firstRaw, secondRaw)
	}
	third, err := AuditHarness(AuditRequest{Set: set, Trials: trials})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	thirdRaw, err := json.Marshal(third)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(firstRaw) != string(thirdRaw) {
		t.Error("two audits of the same trials produced different bytes")
	}
	if first.SetFingerprint != set.Fingerprint() {
		t.Errorf("SetFingerprint = %q, want %q", first.SetFingerprint, set.Fingerprint())
	}
	if want := []string{"model-baseline"}; !reflect.DeepEqual(first.Models, want) {
		t.Errorf("Models = %v, want %v", first.Models, want)
	}
	if want := []string{"harness-v1", "harness-v2"}; !reflect.DeepEqual(first.Harnesses, want) {
		t.Errorf("Harnesses = %v, want %v", first.Harnesses, want)
	}
	if len(first.Questions) != len(set.Questions) {
		t.Errorf("the report compares %d questions, want %d", len(first.Questions), len(set.Questions))
	}
	if first.Summary.Improved != len(set.Questions) {
		t.Errorf("Improved = %d, want %d", first.Summary.Improved, len(set.Questions))
	}
	if first.Summary.MinTrialsPerCondition != MinPairedTrials {
		t.Errorf("MinTrialsPerCondition = %d, want %d", first.Summary.MinTrialsPerCondition, MinPairedTrials)
	}
	if first.Summary.TotalTrials != len(trials) {
		t.Errorf("TotalTrials = %d, want %d", first.Summary.TotalTrials, len(trials))
	}
	if first.Summary.MeanScoreDelta != 12 {
		t.Errorf("MeanScoreDelta = %v, want 12", first.Summary.MeanScoreDelta)
	}
	for _, question := range first.Questions {
		if question.Verdict != VerdictImproved {
			t.Errorf("question %s verdict = %q, want %q", question.QuestionID, question.Verdict, VerdictImproved)
		}
		if question.PairedWins != MinPairedTrials || question.PairedLosses != 0 {
			t.Errorf("question %s paired %d wins and %d losses, want %d and 0",
				question.QuestionID, question.PairedWins, question.PairedLosses, MinPairedTrials)
		}
		if question.Baseline.ScoreMean != 60 || question.Candidate.ScoreMean != 72 {
			t.Errorf("question %s means = %v/%v, want 60/72", question.QuestionID, question.Baseline.ScoreMean, question.Candidate.ScoreMean)
		}
		if question.Baseline.ScoreCI.Level != defaultConfidence || question.Baseline.ScoreCI.Samples != MinPairedTrials {
			t.Errorf("question %s score interval = %+v, want a %v interval over %d samples",
				question.QuestionID, question.Baseline.ScoreCI, defaultConfidence, MinPairedTrials)
		}
		if !question.Candidate.ScoreCI.Contains(question.Candidate.ScoreMean) {
			t.Errorf("question %s score %v is outside its interval %+v",
				question.QuestionID, question.Candidate.ScoreMean, question.Candidate.ScoreCI)
		}
	}
}

// TestAuditHarnessReadsTheEvidence pins the link between the benchmark and the
// structured state: the report summarises the completion evidence of the runs
// and counts a claim that no server issued verification backs.
func TestAuditHarnessReadsTheEvidence(t *testing.T) {
	set := loadArchivedSet(t)
	trials := collectAuditTrials(t, set, newFakeRunner(), MinPairedTrials)
	evidence := []AuditEvidence{
		{
			Phases: []protocol.OrchestrationPhase{
				protocol.OrchestrationPhaseQueued, protocol.OrchestrationPhaseClaimed,
				protocol.OrchestrationPhaseWorking, protocol.OrchestrationPhaseVerifying,
				protocol.OrchestrationPhaseReviewing, protocol.OrchestrationPhaseMerging,
				protocol.OrchestrationPhaseCompleted,
			},
			Checkpoints: []protocol.ProgressCheckpoint{{
				ID:         "dispatch-1#1",
				DispatchID: "dispatch-1",
				Sequence:   1,
				Phase:      protocol.OrchestrationPhaseWorking,
				Percent:    40,
				Activity:   "collecting the harness trials",
				At:         auditEvidenceTime,
			}},
			Report: &protocol.CompletionReport{
				ID:            "report-1",
				DispatchID:    "dispatch-1",
				WorkID:        "work-1",
				ProjectID:     "project-1",
				Tier:          protocol.TierSubagent,
				Role:          protocol.RoleWorker,
				Worker:        "workbee",
				Outcome:       protocol.CompletionOutcomeSucceeded,
				Summary:       "the candidate harness is faster",
				FilesModified: []protocol.ModifiedFile{{Path: "honeycomb/internal/gateway/listen.go", Change: protocol.FileChangeModified, Additions: 1}},
				ScopePaths:    []string{"honeycomb/internal/gateway/**"},
				VerifyRuns: []protocol.VerifyRunReference{{
					EvidenceID:   "evidence-1",
					Runner:       "script",
					Script:       "check",
					Passed:       true,
					ServerIssued: true,
					RecordedAt:   auditEvidenceTime,
				}},
				CreatedAt: auditEvidenceTime,
			},
		},
		{
			// A claim with no server issued evidence, and a file outside the
			// scope it declared.
			Report: &protocol.CompletionReport{
				ID:            "report-2",
				DispatchID:    "dispatch-2",
				WorkID:        "work-2",
				ProjectID:     "project-1",
				Tier:          protocol.TierSubagent,
				Role:          protocol.RoleWorker,
				Worker:        "workbee",
				Outcome:       protocol.CompletionOutcomeSucceeded,
				Summary:       "all green",
				FilesModified: []protocol.ModifiedFile{{Path: "apps/desktop/internal/studio/model.go", Change: protocol.FileChangeModified, Additions: 3}},
				ScopePaths:    []string{"honeycomb/**"},
				CreatedAt:     auditEvidenceTime,
			},
		},
		{
			// A phase sequence that skips verification, which the
			// orchestration table does not allow.
			Phases: []protocol.OrchestrationPhase{
				protocol.OrchestrationPhaseWorking, protocol.OrchestrationPhaseMerging,
			},
		},
	}
	report, err := AuditHarness(AuditRequest{Set: set, Trials: trials, Evidence: evidence})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	got := report.Evidence
	if got.Records != 3 || got.Reports != 2 || got.Succeeded != 2 {
		t.Errorf("evidence = %+v, want 3 records and 2 succeeded reports", got)
	}
	if got.VerifiedGreen != 1 || got.Unverified != 1 {
		t.Errorf("evidence = %+v, want 1 verified and 1 unverified report", got)
	}
	if got.ScopeViolations != 1 {
		t.Errorf("ScopeViolations = %d, want 1", got.ScopeViolations)
	}
	if got.Checkpoints != 1 {
		t.Errorf("Checkpoints = %d, want 1", got.Checkpoints)
	}
	if got.Invalid != 1 {
		t.Errorf("Invalid = %d, want 1", got.Invalid)
	}
}

// TestAuditHarnessIsReadOnly pins the read-only guarantee: a full audit of the
// archived set leaves every byte of the set, and the report says in itself that
// the proposal was not applied.
func TestAuditHarnessIsReadOnly(t *testing.T) {
	dir := archivedBenchmarkDir()
	before := snapshotTree(t, dir)
	set, err := LoadBenchmarkSet(dir)
	if err != nil {
		t.Fatalf("LoadBenchmarkSet() error = %v", err)
	}
	trials := collectAuditTrials(t, set, newFakeRunner(), MinPairedTrials)
	report, err := AuditHarness(AuditRequest{Set: set, Trials: trials})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("the report is empty")
	}
	after := snapshotTree(t, dir)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("the audit changed the benchmark set:\nbefore %v\nafter  %v", before, after)
	}
	if report.SuggestedPR.Applied {
		t.Error("SuggestedPR.Applied = true, want the audit to apply nothing")
	}
	if report.SuggestedPR.Patch == "" {
		t.Error("SuggestedPR.Patch is empty, want the proposed patch text")
	}
	if len(report.SuggestedPR.Files) != 1 || !strings.HasPrefix(report.SuggestedPR.Files[0], "workbee/testdata/harness-bench/") {
		t.Errorf("SuggestedPR.Files = %v, want the routing file of the set", report.SuggestedPR.Files)
	}
	if !strings.Contains(report.SuggestedPR.Title, "harness") {
		t.Errorf("SuggestedPR.Title = %q, want an English harness title", report.SuggestedPR.Title)
	}
	if !strings.Contains(report.SuggestedPR.Body, set.Fingerprint()) {
		t.Error("SuggestedPR.Body does not name the fingerprint of the set")
	}
	if !strings.Contains(report.SuggestedPR.Patch, "workbee/testdata/harness-bench/v1/routing.json") {
		t.Errorf("SuggestedPR.Patch = %q, want the routing file", report.SuggestedPR.Patch)
	}
	// The patch is the only place the routing document exists: the file it
	// names was never written.
	if _, err := os.Stat(filepath.Join(dir, "routing.json")); !os.IsNotExist(err) {
		t.Errorf("the audit wrote the routing file: %v", err)
	}
}

// TestAuditHarnessNamesEveryModel pins that the report names every model that
// ran, whichever condition it ran in: a comparison between two models is as
// auditable as a comparison between two harnesses.
func TestAuditHarnessNamesEveryModel(t *testing.T) {
	set := loadArchivedSet(t)
	plan := PairedPlan(set,
		TrialPlan{ModelID: "model-a", HarnessID: "harness-v1"},
		TrialPlan{ModelID: "model-b", HarnessID: "harness-v1"},
		MinPairedTrials)
	trials, err := CollectTrials(context.Background(), newFakeRunner(), set, plan)
	if err != nil {
		t.Fatalf("CollectTrials() error = %v", err)
	}
	report, err := AuditHarness(AuditRequest{Set: set, Trials: trials})
	if err != nil {
		t.Fatalf("AuditHarness() error = %v", err)
	}
	if want := []string{"model-a", "model-b"}; !reflect.DeepEqual(report.Models, want) {
		t.Errorf("Models = %v, want %v", report.Models, want)
	}
	if want := []string{"harness-v1"}; !reflect.DeepEqual(report.Harnesses, want) {
		t.Errorf("Harnesses = %v, want %v", report.Harnesses, want)
	}
	for _, question := range report.Questions {
		if question.Baseline.ModelID != "model-a" || question.Candidate.ModelID != "model-b" {
			t.Errorf("question %s compares %s against %s, want model-a against model-b",
				question.QuestionID, question.Baseline.ModelID, question.Candidate.ModelID)
		}
	}
	// One condition that mixes two models is refused: a mixture is not a
	// condition.
	mixed := append([]Trial(nil), trials...)
	for i := range mixed {
		if mixed[i].Condition == ConditionCandidate {
			mixed[i].ModelID = "model-c"
			break
		}
	}
	if _, err := AuditHarness(AuditRequest{Set: set, Trials: mixed}); err == nil {
		t.Error("AuditHarness() accepted a condition that mixes two models")
	} else if !strings.Contains(err.Error(), "mixes the models") {
		t.Errorf("AuditHarness() error = %v, want it to name the mixed models", err)
	}
}

// auditEvidenceTime is the fixed instant the evidence of these tests carries.
var auditEvidenceTime = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

// copyBenchmarkSet copies a benchmark set into a temporary directory, so a test
// can tamper with it without touching the archived one.
func copyBenchmarkSet(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dst, entry.Name()), raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", entry.Name(), err)
		}
	}
	return dst
}

// writeBenchmarkSet writes a set of questions with a consistent manifest, so a
// test can build a set of any size.
func writeBenchmarkSet(t *testing.T, dir, name string, questions []BenchmarkQuestion) error {
	t.Helper()
	var lines strings.Builder
	for _, question := range questions {
		raw, err := json.Marshal(question)
		if err != nil {
			return err
		}
		lines.Write(raw)
		lines.WriteByte('\n')
	}
	questionPath := filepath.Join(dir, benchmarkQuestionFile)
	if err := os.WriteFile(questionPath, []byte(lines.String()), 0o644); err != nil {
		return err
	}
	sum, err := hashBenchmarkFile(questionPath)
	if err != nil {
		return err
	}
	files := []benchmarkFile{{Name: benchmarkQuestionFile, SHA256: sum}}
	manifest := benchmarkManifest{
		Set:           name,
		FormatVersion: benchmarkFormatVersion,
		Description:   "a set built by the test",
		QuestionCount: len(questions),
		Questions:     benchmarkQuestionFile,
		Files:         files,
		Fingerprint:   benchmarkFingerprint(files),
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, benchmarkManifestFile), append(raw, '\n'), 0o644)
}

// snapshotTree records the name, size and digest of every file of a directory,
// so a test can prove that nothing under it changed.
func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		sum := sha256.Sum256(raw)
		info, err := entry.Info()
		if err != nil {
			t.Fatalf("stat %s: %v", entry.Name(), err)
		}
		snapshot[entry.Name()] = fmt.Sprintf("%d:%s:%d", len(raw), hex.EncodeToString(sum[:]), info.ModTime().UnixNano())
	}
	return snapshot
}
