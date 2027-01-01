package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Audit verdicts of one question.
const (
	// VerdictImproved means the candidate harness won more paired trials than
	// it lost.
	VerdictImproved = "improved"
	// VerdictRegressed means the candidate harness lost more paired trials
	// than it won.
	VerdictRegressed = "regressed"
	// VerdictUnchanged means the two conditions won and lost the same number
	// of paired trials.
	VerdictUnchanged = "unchanged"
)

// AuditEvidence is the structured state and completion evidence of one audited
// run: the orchestration phases it went through, the progress checkpoints it
// posted and the completion report it closed with. All three are the protocol
// records the daemon stores, so the auditor reads exactly what the plan view
// reads.
type AuditEvidence struct {
	// Phases is the orchestration phase sequence of the run, in order.
	Phases []protocol.OrchestrationPhase `json:"phases,omitempty"`
	// Checkpoints are the progress checkpoints the run posted.
	Checkpoints []protocol.ProgressCheckpoint `json:"checkpoints,omitempty"`
	// Report is the structured completion report of the run, when it posted one.
	Report *protocol.CompletionReport `json:"report,omitempty"`
}

// Validate reports every phase, checkpoint and report that does not validate,
// including a phase sequence that skips a step the orchestration table does not
// allow.
func (e AuditEvidence) Validate() error {
	for i, phase := range e.Phases {
		if err := phase.Validate(); err != nil {
			return fmt.Errorf("%w: phase %d: %v", ErrEvidence, i, err)
		}
		if i > 0 && !protocol.CanAdvanceOrchestration(e.Phases[i-1], phase) {
			return fmt.Errorf("%w: phase %d moves from %s to %s, which the orchestration table does not allow",
				ErrEvidence, i, e.Phases[i-1], phase)
		}
	}
	for i, checkpoint := range e.Checkpoints {
		if err := checkpoint.Validate(); err != nil {
			return fmt.Errorf("%w: checkpoint %d: %v", ErrEvidence, i, err)
		}
	}
	if e.Report != nil {
		if err := e.Report.Validate(); err != nil {
			return fmt.Errorf("%w: completion report: %v", ErrEvidence, err)
		}
	}
	return nil
}

// EvidenceSummary is the aggregated evidence of the audited runs. It holds
// counts only, so the audit report stays comparable and carries no wall clock
// time of its own.
type EvidenceSummary struct {
	// Records is how many evidence records were audited.
	Records int `json:"records"`
	// Reports is how many of them carried a completion report.
	Reports int `json:"reports"`
	// Succeeded is how many completion reports ended with a succeeded outcome.
	Succeeded int `json:"succeeded"`
	// VerifiedGreen is how many completion reports backed their claim with a
	// server issued verification run that passed.
	VerifiedGreen int `json:"verifiedGreen"`
	// Unverified is how many completion reports claimed success without that
	// evidence.
	Unverified int `json:"unverified"`
	// ScopeViolations is how many files the reports changed outside the scope
	// they declared.
	ScopeViolations int `json:"scopeViolations"`
	// Checkpoints is how many progress checkpoints the runs posted.
	Checkpoints int `json:"checkpoints"`
	// Invalid is how many evidence records failed validation and were left out
	// of the counts above.
	Invalid int `json:"invalid"`
}

// ConditionAudit is the measured result of one condition of one question.
type ConditionAudit struct {
	// Condition is ConditionBaseline or ConditionCandidate.
	Condition string `json:"condition"`
	// ModelID is the model that ran the condition.
	ModelID string `json:"modelId"`
	// HarnessID is the harness the condition ran under.
	HarnessID string `json:"harnessId"`
	// Trials is how many trials the condition ran.
	Trials int `json:"trials"`
	// Passes is how many of them passed.
	Passes int `json:"passes"`
	// PassRate is Passes per trial, in the 0-1 range.
	PassRate float64 `json:"passRate"`
	// ScoreMean is the mean score, in the 0-100 range.
	ScoreMean float64 `json:"scoreMean"`
	// PassCI is the Wilson interval of PassRate, scaled to 0-100.
	PassCI ConfidenceInterval `json:"passCi"`
	// ScoreCI is the Wilson interval of ScoreMean, scaled to 0-100.
	ScoreCI ConfidenceInterval `json:"scoreCi"`
}

// QuestionAudit is the paired comparison of one question.
type QuestionAudit struct {
	// QuestionID is the identifier of the question.
	QuestionID string `json:"questionId"`
	// Kind and Difficulty are the classification the set records.
	Kind       string `json:"kind"`
	Difficulty string `json:"difficulty"`
	// Baseline and Candidate are the two conditions of the question.
	Baseline  ConditionAudit `json:"baseline"`
	Candidate ConditionAudit `json:"candidate"`
	// ScoreDelta is the candidate mean score minus the baseline mean score.
	ScoreDelta float64 `json:"scoreDelta"`
	// PassRateDelta is the candidate pass rate minus the baseline pass rate.
	PassRateDelta float64 `json:"passRateDelta"`
	// PairedWins, PairedLosses and PairedTies count the trials of the candidate
	// against the baseline trial of the same number.
	PairedWins   int `json:"pairedWins"`
	PairedLosses int `json:"pairedLosses"`
	PairedTies   int `json:"pairedTies"`
	// Verdict is VerdictImproved, VerdictRegressed or VerdictUnchanged.
	Verdict string `json:"verdict"`
}

// AuditSummary is the aggregate of every audited question.
type AuditSummary struct {
	// Questions is how many questions the audit compared.
	Questions int `json:"questions"`
	// Improved, Regressed and Unchanged count the verdicts.
	Improved  int `json:"improved"`
	Regressed int `json:"regressed"`
	Unchanged int `json:"unchanged"`
	// MeanScoreDelta is the mean of the per-question score deltas.
	MeanScoreDelta float64 `json:"meanScoreDelta"`
	// TotalTrials is how many trials the audit read.
	TotalTrials int `json:"totalTrials"`
	// MinTrialsPerCondition is the threshold every condition had to reach.
	MinTrialsPerCondition int `json:"minTrialsPerCondition"`
}

// SuggestedPR is the change the audit proposes. It is data only: the auditor
// never writes a file, never opens a pull request and never merges one, so the
// proposal waits for a person or a lead to review and apply it.
type SuggestedPR struct {
	// Title is the pull request title the proposal suggests.
	Title string `json:"title"`
	// BranchName is the branch the proposal would live on.
	BranchName string `json:"branchName"`
	// Body is the English description of the proposal with its numbers.
	Body string `json:"body"`
	// Files lists the paths the patch touches.
	Files []string `json:"files"`
	// Patch is the unified diff text of the proposal.
	Patch string `json:"patch"`
	// Applied is always false. It records in the report itself that the audit
	// proposed a change and applied none.
	Applied bool `json:"applied"`
}

// HarnessAuditReport is the reproducible result of one harness audit. Every
// field is a number, a sorted list or fixed text derived from the input, so two
// audits of the same set and the same trials serialise to the same bytes.
type HarnessAuditReport struct {
	// Set is the name of the audited benchmark set.
	Set string `json:"set"`
	// SetFingerprint is the SHA-256 fingerprint of the audited bytes.
	SetFingerprint string `json:"setFingerprint"`
	// Models lists every model identifier that ran a trial, sorted.
	Models []string `json:"models"`
	// Harnesses lists every harness identifier that ran a trial, sorted.
	Harnesses []string `json:"harnesses"`
	// Questions are the per-question comparisons, ordered by question id.
	Questions []QuestionAudit `json:"questions"`
	// Summary is the aggregate of the questions.
	Summary AuditSummary `json:"summary"`
	// Evidence is the aggregate of the audited structured state and completion
	// evidence.
	Evidence EvidenceSummary `json:"evidence"`
	// SuggestedPR is the change the audit proposes and never applies.
	SuggestedPR SuggestedPR `json:"suggestedPr"`
}

// AuditRequest is the input of one audit. Everything is a value the caller
// already holds: the auditor opens no file of its own and writes none.
type AuditRequest struct {
	// Set is the archived benchmark set the trials answered.
	Set *BenchmarkSet
	// Trials are the recorded paired trials.
	Trials []Trial
	// Evidence is the structured state and completion evidence of the runs
	// that produced the trials.
	Evidence []AuditEvidence
	// MinTrials is the fewest trials each condition of a question must carry.
	// Zero selects MinPairedTrials, and a smaller value is refused.
	MinTrials int
}

// AuditHarness compares the paired trials of every question of the set and
// returns the reproducible report.
//
// The audit is read-only by construction: it takes the set, the trials and the
// evidence as values, returns a report, and calls nothing that writes. A
// question whose conditions carry fewer than MinPairedTrials trials is an
// error, and so is a trial that names no model, because a difference that
// cannot be attributed to a harness and a model is not evidence.
func AuditHarness(request AuditRequest) (HarnessAuditReport, error) {
	set := request.Set
	if set == nil {
		return HarnessAuditReport{}, fmt.Errorf("%w: a benchmark set is required", ErrBenchmark)
	}
	if len(set.Questions) < MinBenchmarkQuestions {
		return HarnessAuditReport{}, fmt.Errorf("%w: the set holds %d questions, and an audit needs at least %d",
			ErrBenchmark, len(set.Questions), MinBenchmarkQuestions)
	}
	minTrials := request.MinTrials
	if minTrials == 0 {
		minTrials = MinPairedTrials
	}
	if minTrials < MinPairedTrials {
		return HarnessAuditReport{}, fmt.Errorf("%w: minTrials %d is below the paired minimum of %d",
			ErrTrial, minTrials, MinPairedTrials)
	}

	byQuestion := map[string][]Trial{}
	for _, trial := range request.Trials {
		if err := trial.Validate(set); err != nil {
			return HarnessAuditReport{}, err
		}
		byQuestion[trial.QuestionID] = append(byQuestion[trial.QuestionID], trial)
	}

	evidence := EvidenceSummary{Records: len(request.Evidence)}
	for _, record := range request.Evidence {
		if err := record.Validate(); err != nil {
			// A record that does not validate is counted and left out: the
			// audit reports what the evidence says, it does not repair it.
			evidence.Invalid++
			continue
		}
		evidence.Checkpoints += len(record.Checkpoints)
		if record.Report == nil {
			continue
		}
		evidence.Reports++
		if record.Report.Outcome == protocol.CompletionOutcomeSucceeded {
			evidence.Succeeded++
			if hasServerIssuedPass(record.Report) {
				evidence.VerifiedGreen++
			} else {
				evidence.Unverified++
			}
		}
		evidence.ScopeViolations += len(record.Report.ScopeViolations())
	}

	report := HarnessAuditReport{
		Set:            set.Set,
		SetFingerprint: set.Fingerprint(),
		Models:         []string{},
		Harnesses:      []string{},
		Questions:      make([]QuestionAudit, 0, len(set.Questions)),
		Evidence:       evidence,
	}
	models, harnesses := map[string]bool{}, map[string]bool{}
	var scoreDeltaTotal float64
	for _, question := range set.Questions {
		baseline, err := conditionAudit(question, ConditionBaseline, byQuestion[question.ID], minTrials)
		if err != nil {
			return HarnessAuditReport{}, err
		}
		candidate, err := conditionAudit(question, ConditionCandidate, byQuestion[question.ID], minTrials)
		if err != nil {
			return HarnessAuditReport{}, err
		}
		models[baseline.ModelID] = true
		models[candidate.ModelID] = true
		harnesses[baseline.HarnessID] = true
		harnesses[candidate.HarnessID] = true

		audit := QuestionAudit{
			QuestionID:    question.ID,
			Kind:          question.Kind,
			Difficulty:    question.Difficulty,
			Baseline:      baseline,
			Candidate:     candidate,
			ScoreDelta:    roundScore(candidate.ScoreMean - baseline.ScoreMean),
			PassRateDelta: roundRate(candidate.PassRate - baseline.PassRate),
		}
		audit.PairedWins, audit.PairedLosses, audit.PairedTies = pairedOutcome(byQuestion[question.ID])
		switch {
		case audit.PairedWins > audit.PairedLosses:
			audit.Verdict = VerdictImproved
			report.Summary.Improved++
		case audit.PairedLosses > audit.PairedWins:
			audit.Verdict = VerdictRegressed
			report.Summary.Regressed++
		default:
			audit.Verdict = VerdictUnchanged
			report.Summary.Unchanged++
		}
		scoreDeltaTotal += audit.ScoreDelta
		report.Summary.TotalTrials += baseline.Trials + candidate.Trials
		report.Questions = append(report.Questions, audit)
	}
	report.Models = sortedKeys(models)
	report.Harnesses = sortedKeys(harnesses)
	report.Summary.Questions = len(report.Questions)
	report.Summary.MinTrialsPerCondition = minTrials
	if len(report.Questions) > 0 {
		report.Summary.MeanScoreDelta = roundScore(scoreDeltaTotal / float64(len(report.Questions)))
	}
	report.SuggestedPR = suggestPR(report)
	return report, nil
}

// conditionAudit measures one condition of one question. A condition must be a
// single model under a single harness and must carry at least minTrials trials
// with distinct numbers, so the comparison is between two things and not
// between two mixtures.
func conditionAudit(question BenchmarkQuestion, condition string, trials []Trial, minTrials int) (ConditionAudit, error) {
	group := make([]Trial, 0, len(trials))
	for _, trial := range trials {
		if trial.Condition == condition {
			group = append(group, trial)
		}
	}
	if len(group) == 0 {
		return ConditionAudit{}, fmt.Errorf("%w: question %q has no %s trial", ErrTrial, question.ID, condition)
	}
	models := map[string]bool{}
	harnesses := map[string]bool{}
	numbers := map[int]bool{}
	passes := 0
	var scoreTotal float64
	for _, trial := range group {
		models[trial.ModelID] = true
		harnesses[trial.HarnessID] = true
		if numbers[trial.Trial] {
			return ConditionAudit{}, fmt.Errorf("%w: question %q condition %s has two trials numbered %d",
				ErrTrial, question.ID, condition, trial.Trial)
		}
		numbers[trial.Trial] = true
		if trial.Passed {
			passes++
		}
		scoreTotal += trial.Score
	}
	if len(models) != 1 {
		return ConditionAudit{}, fmt.Errorf("%w: question %q condition %s mixes the models %s",
			ErrTrial, question.ID, condition, strings.Join(sortedKeys(models), ", "))
	}
	if len(harnesses) != 1 {
		return ConditionAudit{}, fmt.Errorf("%w: question %q condition %s mixes the harnesses %s",
			ErrTrial, question.ID, condition, strings.Join(sortedKeys(harnesses), ", "))
	}
	if len(group) < minTrials {
		return ConditionAudit{}, fmt.Errorf("%w: question %q condition %s ran %d trials, and a paired audit needs at least %d",
			ErrTrial, question.ID, condition, len(group), minTrials)
	}
	passRate := float64(passes) / float64(len(group))
	scoreMean := scoreTotal / float64(len(group))
	return ConditionAudit{
		Condition: condition,
		ModelID:   sortedKeys(models)[0],
		HarnessID: sortedKeys(harnesses)[0],
		Trials:    len(group),
		Passes:    passes,
		PassRate:  roundRate(passRate),
		ScoreMean: roundScore(scoreMean),
		PassCI:    wilsonInterval(passRate, len(group), defaultConfidence),
		ScoreCI:   wilsonInterval(scoreMean/100, len(group), defaultConfidence),
	}, nil
}

// pairedOutcome pairs the candidate trial with the baseline trial of the same
// number and counts the wins, the losses and the ties.
func pairedOutcome(trials []Trial) (wins, losses, ties int) {
	baseline := map[int]Trial{}
	for _, trial := range trials {
		if trial.Condition == ConditionBaseline {
			baseline[trial.Trial] = trial
		}
	}
	for _, trial := range trials {
		if trial.Condition != ConditionCandidate {
			continue
		}
		paired, ok := baseline[trial.Trial]
		if !ok {
			continue
		}
		switch {
		case trial.Passed && !paired.Passed:
			wins++
		case !trial.Passed && paired.Passed:
			losses++
		default:
			ties++
		}
	}
	return wins, losses, ties
}

// hasServerIssuedPass reports whether a completion report backs its claim with
// a verification run the server signed and that passed.
func hasServerIssuedPass(report *protocol.CompletionReport) bool {
	for _, run := range report.VerifyRuns {
		if run.ServerIssued && run.Passed {
			return true
		}
	}
	return false
}

// routingEntry is one line of the routing file the proposal would add.
type routingEntry struct {
	Kind           string  `json:"kind"`
	Harness        string  `json:"harness"`
	MeanScoreDelta float64 `json:"meanScoreDelta"`
	Questions      int     `json:"questions"`
}

// routingFile is the document the suggested patch adds.
type routingFile struct {
	Set         string         `json:"set"`
	Fingerprint string         `json:"fingerprint"`
	Routing     []routingEntry `json:"routing"`
}

// suggestPR builds the pull request the audit proposes, without touching
// anything: the report carries the suggestion as data and Applied stays false.
func suggestPR(report HarnessAuditReport) SuggestedPR {
	type kindAggregate struct {
		delta     float64
		questions int
		candidate string
		baseline  string
	}
	byKind := map[string]*kindAggregate{}
	for _, question := range report.Questions {
		aggregate, ok := byKind[question.Kind]
		if !ok {
			aggregate = &kindAggregate{}
			byKind[question.Kind] = aggregate
		}
		aggregate.delta += question.ScoreDelta
		aggregate.questions++
		aggregate.candidate = question.Candidate.HarnessID
		aggregate.baseline = question.Baseline.HarnessID
	}
	routing := make([]routingEntry, 0, len(byKind))
	adopted := []string{}
	for _, kind := range sortedKeys(byKind) {
		aggregate := byKind[kind]
		mean := roundScore(aggregate.delta / float64(aggregate.questions))
		harness := aggregate.baseline
		if mean > 0 {
			harness = aggregate.candidate
			adopted = append(adopted, kind)
		}
		routing = append(routing, routingEntry{
			Kind:           kind,
			Harness:        harness,
			MeanScoreDelta: mean,
			Questions:      aggregate.questions,
		})
	}
	path := fmt.Sprintf("workbee/testdata/harness-bench/%s/routing.json", report.Set)
	document := routingFile{Set: report.Set, Fingerprint: report.SetFingerprint, Routing: routing}
	content, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		// The document holds only strings, numbers and structs, so this is
		// unreachable; an empty patch is still a valid suggestion.
		content = []byte("{}")
	}
	content = append(content, '\n')

	title := "chore(harness): keep the audited harness routing unchanged"
	if len(adopted) > 0 {
		title = fmt.Sprintf("feat(harness): route %s to the candidate harness", strings.Join(adopted, ", "))
	}
	return SuggestedPR{
		Title:      title,
		BranchName: "harness-audit/" + report.Set,
		Body:       suggestedBody(report, routing),
		Files:      []string{path},
		Patch:      unifiedNewFilePatch(path, string(content)),
		Applied:    false,
	}
}

// suggestedBody renders the English description of the proposal: what was
// measured, on which bytes and with which models.
func suggestedBody(report HarnessAuditReport, routing []routingEntry) string {
	var body strings.Builder
	fmt.Fprintf(&body, "## Harness audit of benchmark set %s\n\n", report.Set)
	fmt.Fprintf(&body, "Benchmark fingerprint: `%s`\n\n", report.SetFingerprint)
	fmt.Fprintf(&body, "Models: %s\n\n", strings.Join(report.Models, ", "))
	fmt.Fprintf(&body, "Harnesses: %s\n\n", strings.Join(report.Harnesses, ", "))
	fmt.Fprintf(&body, "| question | kind | difficulty | baseline | candidate | score delta | verdict |\n")
	fmt.Fprintf(&body, "| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, question := range report.Questions {
		fmt.Fprintf(&body, "| %s | %s | %s | %s %d/%d | %s %d/%d | %+.2f | %s |\n",
			question.QuestionID, question.Kind, question.Difficulty,
			question.Baseline.HarnessID, question.Baseline.Passes, question.Baseline.Trials,
			question.Candidate.HarnessID, question.Candidate.Passes, question.Candidate.Trials,
			question.ScoreDelta, question.Verdict)
	}
	fmt.Fprintf(&body, "\nEvery condition ran at least %d paired trials. The audit improved %d questions, regressed %d and left %d unchanged, with a mean score delta of %+.2f.\n",
		report.Summary.MinTrialsPerCondition, report.Summary.Improved, report.Summary.Regressed,
		report.Summary.Unchanged, report.Summary.MeanScoreDelta)
	fmt.Fprintf(&body, "\nSuggested routing:\n\n")
	for _, entry := range routing {
		fmt.Fprintf(&body, "- %s: %s (mean score delta %+.2f over %d questions)\n", entry.Kind, entry.Harness, entry.MeanScoreDelta, entry.Questions)
	}
	fmt.Fprintf(&body, "\nEvidence: %d records, %d completion reports, %d succeeded, %d backed by server issued green verification, %d unverified, %d files outside their declared scope.\n",
		report.Evidence.Records, report.Evidence.Reports, report.Evidence.Succeeded,
		report.Evidence.VerifiedGreen, report.Evidence.Unverified, report.Evidence.ScopeViolations)
	fmt.Fprintf(&body, "\nThis proposal is a suggestion of the read-only harness auditor. Nothing was written, committed or merged by the audit.\n")
	return body.String()
}

// unifiedNewFilePatch renders content as the unified diff that would add path,
// so a person can read the proposal as a patch and apply it deliberately.
func unifiedNewFilePatch(path, content string) string {
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	var patch strings.Builder
	fmt.Fprintf(&patch, "--- /dev/null\n")
	fmt.Fprintf(&patch, "+++ b/%s\n", path)
	fmt.Fprintf(&patch, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		fmt.Fprintf(&patch, "+%s\n", line)
	}
	return patch.String()
}

// sortedKeys returns the keys of a string keyed map in ascending order.
func sortedKeys[V any](set map[string]V) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// roundScore rounds a score or a score delta to four decimals, so a report
// never carries floating point noise.
func roundScore(value float64) float64 { return math.Round(value*10000) / 10000 }

// roundRate rounds a rate to four decimals.
func roundRate(value float64) float64 { return math.Round(value*10000) / 10000 }
