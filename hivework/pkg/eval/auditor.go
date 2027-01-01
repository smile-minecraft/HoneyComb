package eval

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The two conditions every paired trial of the harness benchmark runs under.
const (
	// ConditionBaseline is the harness the repository ships today.
	ConditionBaseline = "baseline"
	// ConditionCandidate is the harness the audit proposes.
	ConditionCandidate = "candidate"
)

// Benchmark limits.
const (
	// MinPairedTrials is the fewest trials each condition of one question must
	// carry. A paired comparison of two trials per side says nothing, so an
	// audit with fewer is refused instead of reported.
	MinPairedTrials = 3
	// MinBenchmarkQuestions is the smallest archived set an audit accepts: a
	// set of one or two questions cannot cover more than one kind of work.
	MinBenchmarkQuestions = 6
	// benchmarkFormatVersion is the only manifest version this package reads.
	benchmarkFormatVersion = 1
)

// Errors the auditor reports. Callers compare them with errors.Is.
var (
	// ErrBenchmark is returned when an archived benchmark set is missing,
	// unreadable, tampered with or too small to audit.
	ErrBenchmark = errors.New("eval: benchmark set is not usable")
	// ErrTrial is returned when a recorded trial or a plan for trials is not
	// usable, for example because it names no model.
	ErrTrial = errors.New("eval: trial is not usable")
	// ErrEvidence is returned when the structured state or the completion
	// evidence of an audited run does not validate.
	ErrEvidence = errors.New("eval: audit evidence is not usable")
)

// Benchmark question kinds and difficulties, as the archived set spells them.
const (
	QuestionKindBugFix    = "bug_fix"
	QuestionKindFeature   = "feature"
	QuestionKindRefactor  = "refactor"
	QuestionKindAudit     = "audit"
	QuestionKindDocs      = "docs"
	QuestionKindPerf      = "perf"
	QuestionKindSecurity  = "security"
	DifficultyEasy        = "easy"
	DifficultyMedium      = "medium"
	DifficultyHard        = "hard"
	benchmarkQuestionFile = "questions.jsonl"
	benchmarkManifestFile = "manifest.json"
)

// benchmarkKinds is the closed list of question kinds the set may use.
var benchmarkKinds = []string{
	QuestionKindBugFix, QuestionKindFeature, QuestionKindRefactor, QuestionKindAudit,
	QuestionKindDocs, QuestionKindPerf, QuestionKindSecurity,
}

// benchmarkDifficulties is the closed list of difficulties.
var benchmarkDifficulties = []string{DifficultyEasy, DifficultyMedium, DifficultyHard}

// BenchmarkQuestion is one archived question of the held-out set. The set is
// frozen on disk: the auditor reads it and never writes it back.
type BenchmarkQuestion struct {
	// ID identifies the question inside its set.
	ID string `json:"id"`
	// Kind is one of the QuestionKind constants.
	Kind string `json:"kind"`
	// Difficulty is one of the Difficulty constants.
	Difficulty string `json:"difficulty"`
	// Prompt is the task the run is asked to do.
	Prompt string `json:"prompt"`
	// Checks lists what the answer has to satisfy.
	Checks []string `json:"checks,omitempty"`
}

// Validate reports every field of the question outside the schema.
func (q BenchmarkQuestion) Validate() error {
	var problems []string
	if strings.TrimSpace(q.ID) == "" {
		problems = append(problems, "id is required")
	}
	if !containsBenchmarkValue(benchmarkKinds, q.Kind) {
		problems = append(problems, fmt.Sprintf("kind %q is not one of %s", q.Kind, strings.Join(benchmarkKinds, ", ")))
	}
	if !containsBenchmarkValue(benchmarkDifficulties, q.Difficulty) {
		problems = append(problems, fmt.Sprintf("difficulty %q is not one of %s", q.Difficulty, strings.Join(benchmarkDifficulties, ", ")))
	}
	if strings.TrimSpace(q.Prompt) == "" {
		problems = append(problems, "prompt is required")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: question %q: %s", ErrBenchmark, q.ID, strings.Join(problems, "; "))
	}
	return nil
}

// benchmarkFile is one file of the set with the hash the manifest recorded.
type benchmarkFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// benchmarkManifest is the manifest.json of one archived set. Every file the
// set holds is hashed in Files, and Fingerprint covers those hashes, so a
// single changed byte of the set is detected when it is loaded.
type benchmarkManifest struct {
	Set           string          `json:"set"`
	FormatVersion int             `json:"formatVersion"`
	Description   string          `json:"description"`
	QuestionCount int             `json:"questionCount"`
	Questions     string          `json:"questions"`
	Files         []benchmarkFile `json:"files"`
	Fingerprint   string          `json:"fingerprint"`
}

// BenchmarkSet is one archived held-out set read from disk.
type BenchmarkSet struct {
	// Dir is the directory the set was read from.
	Dir string
	// Set is the name of the set, for example v1.
	Set string
	// Description is what the set is for.
	Description string
	// Questions are the questions of the set, ordered by their identifier.
	Questions []BenchmarkQuestion

	files       []benchmarkFile
	fingerprint string
}

// Fingerprint reports the SHA-256 fingerprint of the whole set. It covers the
// hash of every file, so it identifies the exact bytes that were audited.
func (s *BenchmarkSet) Fingerprint() string {
	if s == nil {
		return ""
	}
	return s.fingerprint
}

// Files reports the hashed files of the set, sorted by name.
func (s *BenchmarkSet) Files() []benchmarkFile {
	if s == nil {
		return nil
	}
	return append([]benchmarkFile(nil), s.files...)
}

// Question returns the question with the given identifier.
func (s *BenchmarkSet) Question(id string) (BenchmarkQuestion, bool) {
	if s == nil {
		return BenchmarkQuestion{}, false
	}
	for _, question := range s.Questions {
		if question.ID == id {
			return question, true
		}
	}
	return BenchmarkQuestion{}, false
}

// LoadBenchmarkSet reads an archived held-out set and verifies it.
//
// The set is read-only for the auditor: this function opens the files for
// reading, hashes them, and refuses the set when a hash, the fingerprint or a
// question does not match what the manifest recorded. A tampered or incomplete
// set is an error, never a silently smaller benchmark.
func LoadBenchmarkSet(dir string) (*BenchmarkSet, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: benchmark directory is required", ErrBenchmark)
	}
	manifestPath := filepath.Join(dir, benchmarkManifestFile)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrBenchmark, manifestPath, err)
	}
	var manifest benchmarkManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %v", ErrBenchmark, manifestPath, err)
	}
	if manifest.FormatVersion != benchmarkFormatVersion {
		return nil, fmt.Errorf("%w: %s names format version %d, want %d",
			ErrBenchmark, manifestPath, manifest.FormatVersion, benchmarkFormatVersion)
	}
	if strings.TrimSpace(manifest.Set) == "" {
		return nil, fmt.Errorf("%w: %s names no set", ErrBenchmark, manifestPath)
	}
	if len(manifest.Files) == 0 {
		return nil, fmt.Errorf("%w: %s hashes no file", ErrBenchmark, manifestPath)
	}
	questionsName := strings.TrimSpace(manifest.Questions)
	if questionsName == "" {
		questionsName = benchmarkQuestionFile
	}
	// Every hashed file is read back and hashed again. The comparison is what
	// makes the fingerprint an identity of the bytes and not just of the names.
	hashed := make([]benchmarkFile, 0, len(manifest.Files))
	seen := map[string]bool{}
	for _, file := range manifest.Files {
		name := strings.TrimSpace(file.Name)
		if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
			return nil, fmt.Errorf("%w: %s names the file %q, which is not a file of the set", ErrBenchmark, manifestPath, file.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: %s lists %q twice", ErrBenchmark, manifestPath, name)
		}
		seen[name] = true
		sum, err := hashBenchmarkFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBenchmark, err)
		}
		if !strings.EqualFold(sum, strings.TrimSpace(file.SHA256)) {
			return nil, fmt.Errorf("%w: %s holds sha256 %s, but %s records %s",
				ErrBenchmark, name, sum, benchmarkManifestFile, file.SHA256)
		}
		hashed = append(hashed, benchmarkFile{Name: name, SHA256: strings.ToLower(sum)})
	}
	if !seen[questionsName] {
		return nil, fmt.Errorf("%w: %s is not hashed by %s", ErrBenchmark, questionsName, benchmarkManifestFile)
	}
	fingerprint := benchmarkFingerprint(hashed)
	if !strings.EqualFold(fingerprint, strings.TrimSpace(manifest.Fingerprint)) {
		return nil, fmt.Errorf("%w: the set fingerprint is %s, but %s records %s",
			ErrBenchmark, fingerprint, benchmarkManifestFile, manifest.Fingerprint)
	}
	questions, err := loadBenchmarkQuestions(filepath.Join(dir, questionsName))
	if err != nil {
		return nil, err
	}
	if manifest.QuestionCount > 0 && manifest.QuestionCount != len(questions) {
		return nil, fmt.Errorf("%w: %s records %d questions, but %s holds %d",
			ErrBenchmark, benchmarkManifestFile, manifest.QuestionCount, questionsName, len(questions))
	}
	if len(questions) < MinBenchmarkQuestions {
		return nil, fmt.Errorf("%w: the set holds %d questions, and an audit needs at least %d",
			ErrBenchmark, len(questions), MinBenchmarkQuestions)
	}
	sort.Slice(questions, func(i, j int) bool { return questions[i].ID < questions[j].ID })
	return &BenchmarkSet{
		Dir:         dir,
		Set:         manifest.Set,
		Description: manifest.Description,
		Questions:   questions,
		files:       hashed,
		fingerprint: fingerprint,
	}, nil
}

// hashBenchmarkFile returns the hex SHA-256 of one file of the set.
func hashBenchmarkFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// benchmarkFingerprint covers the hashes of every file of the set, ordered by
// name, so the fingerprint identifies the whole set and not one file of it.
//
// The digest is the SHA-256 of one line per file of the form
// "<name>:<sha256>\n", in ascending name order.
func benchmarkFingerprint(files []benchmarkFile) string {
	ordered := append([]benchmarkFile(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })
	digest := sha256.New()
	for _, file := range ordered {
		fmt.Fprintf(digest, "%s:%s\n", file.Name, strings.ToLower(file.SHA256))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// loadBenchmarkQuestions reads the JSONL question file of a set.
func loadBenchmarkQuestions(path string) ([]BenchmarkQuestion, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrBenchmark, path, err)
	}
	defer func() { _ = file.Close() }()
	questions := make([]BenchmarkQuestion, 0, 16)
	ids := map[string]bool{}
	reader := bufio.NewReaderSize(file, 64*1024)
	line := 0
	for {
		text, readErr := reader.ReadString('\n')
		if trimmed := bytes.TrimSpace([]byte(text)); len(trimmed) > 0 {
			line++
			var question BenchmarkQuestion
			if err := json.Unmarshal(trimmed, &question); err != nil {
				return nil, fmt.Errorf("%w: %s line %d: %v", ErrBenchmark, path, line, err)
			}
			if err := question.Validate(); err != nil {
				return nil, err
			}
			if ids[question.ID] {
				return nil, fmt.Errorf("%w: %s names the question %q twice", ErrBenchmark, path, question.ID)
			}
			ids[question.ID] = true
			questions = append(questions, question)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("%w: read %s: %v", ErrBenchmark, path, readErr)
		}
	}
	return questions, nil
}

// Trial is one recorded attempt at one question, run by one model under one
// harness in one condition. The model identifier is required: an audit that
// cannot name the model of a trial cannot attribute a difference to a harness.
type Trial struct {
	// QuestionID is the question the trial answered.
	QuestionID string `json:"questionId"`
	// Condition is ConditionBaseline or ConditionCandidate.
	Condition string `json:"condition"`
	// ModelID is the model that ran the trial.
	ModelID string `json:"modelId"`
	// HarnessID is the harness the trial ran under.
	HarnessID string `json:"harnessId"`
	// Trial is the one-based number of the trial within its condition.
	Trial int `json:"trial"`
	// Passed reports whether the trial satisfied every check of the question.
	Passed bool `json:"passed"`
	// Score is the graded result in the 0-100 range.
	Score float64 `json:"score"`
}

// Validate reports every field of the trial that makes it unusable against
// set, including a missing model identifier.
func (t Trial) Validate(set *BenchmarkSet) error {
	var problems []string
	if _, ok := set.Question(t.QuestionID); !ok {
		problems = append(problems, fmt.Sprintf("question %q is not in the set", t.QuestionID))
	}
	if t.Condition != ConditionBaseline && t.Condition != ConditionCandidate {
		problems = append(problems, fmt.Sprintf("condition %q is neither %s nor %s", t.Condition, ConditionBaseline, ConditionCandidate))
	}
	if strings.TrimSpace(t.ModelID) == "" {
		problems = append(problems, "modelId is required")
	}
	if strings.TrimSpace(t.HarnessID) == "" {
		problems = append(problems, "harnessId is required")
	}
	if t.Trial < 1 {
		problems = append(problems, fmt.Sprintf("trial number %d must be one or more", t.Trial))
	}
	if math.IsNaN(t.Score) || t.Score < 0 || t.Score > 100 {
		problems = append(problems, fmt.Sprintf("score %v is outside the 0-100 range", t.Score))
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: question %q trial %d: %s", ErrTrial, t.QuestionID, t.Trial, strings.Join(problems, "; "))
	}
	return nil
}

// TrialRequest is what the auditor asks a runner to do: run one question under
// one condition, with one model and one harness, for the given trial number.
//
// The request carries values only. There is no path, no file handle and no
// callback that could change the repository, which is what keeps the auditor
// read-only by construction.
type TrialRequest struct {
	Question  BenchmarkQuestion
	Condition string
	ModelID   string
	HarnessID string
	Trial     int
}

// TrialResult is what a runner reports back for one request.
type TrialResult struct {
	// Passed reports whether every check of the question was satisfied.
	Passed bool
	// Score is the graded result in the 0-100 range.
	Score float64
}

// HarnessRunner runs one trial. A real implementation drives an agent; a test
// injects a deterministic fake, so the audit itself needs no model.
type HarnessRunner interface {
	Run(ctx context.Context, request TrialRequest) (TrialResult, error)
}

// TrialPlan is one condition of one question to run: which model, which
// harness, and how many trials.
type TrialPlan struct {
	// QuestionID is the question to run.
	QuestionID string
	// Condition is ConditionBaseline or ConditionCandidate.
	Condition string
	// ModelID is the model to run with.
	ModelID string
	// HarnessID is the harness to run under.
	HarnessID string
	// Trials is how many trials to run; zero selects MinPairedTrials.
	Trials int
}

// PairedPlan builds the plan of a paired audit: every question of the set runs
// the baseline harness and the candidate harness, the same number of times
// each, so the two conditions compare trial by trial.
func PairedPlan(set *BenchmarkSet, baseline, candidate TrialPlan, trials int) []TrialPlan {
	if set == nil {
		return nil
	}
	if trials <= 0 {
		trials = MinPairedTrials
	}
	plan := make([]TrialPlan, 0, 2*len(set.Questions))
	for _, question := range set.Questions {
		plan = append(plan,
			TrialPlan{
				QuestionID: question.ID,
				Condition:  ConditionBaseline,
				ModelID:    baseline.ModelID,
				HarnessID:  baseline.HarnessID,
				Trials:     trials,
			},
			TrialPlan{
				QuestionID: question.ID,
				Condition:  ConditionCandidate,
				ModelID:    candidate.ModelID,
				HarnessID:  candidate.HarnessID,
				Trials:     trials,
			},
		)
	}
	return plan
}

// CollectTrials runs every entry of plan through runner and returns the
// recorded trials, ordered by question, condition and trial number.
//
// A plan that asks for fewer than MinPairedTrials trials of a condition is
// refused before anything runs, because a comparison of fewer trials is not a
// paired comparison.
func CollectTrials(ctx context.Context, runner HarnessRunner, set *BenchmarkSet, plan []TrialPlan) ([]Trial, error) {
	if runner == nil {
		return nil, fmt.Errorf("%w: a runner is required", ErrTrial)
	}
	if set == nil {
		return nil, fmt.Errorf("%w: a benchmark set is required", ErrBenchmark)
	}
	if len(plan) == 0 {
		return nil, fmt.Errorf("%w: the plan is empty", ErrTrial)
	}
	trials := make([]Trial, 0, len(plan)*MinPairedTrials)
	for _, entry := range plan {
		question, ok := set.Question(entry.QuestionID)
		if !ok {
			return nil, fmt.Errorf("%w: plan names the question %q, which is not in the set", ErrTrial, entry.QuestionID)
		}
		count := entry.Trials
		if count == 0 {
			count = MinPairedTrials
		}
		if count < MinPairedTrials {
			return nil, fmt.Errorf("%w: question %q condition %q asks for %d trials, and a paired audit needs at least %d",
				ErrTrial, entry.QuestionID, entry.Condition, count, MinPairedTrials)
		}
		for number := 1; number <= count; number++ {
			request := TrialRequest{
				Question:  question,
				Condition: entry.Condition,
				ModelID:   entry.ModelID,
				HarnessID: entry.HarnessID,
				Trial:     number,
			}
			result, err := runner.Run(ctx, request)
			if err != nil {
				return nil, fmt.Errorf("eval: run question %s condition %s trial %d: %w",
					entry.QuestionID, entry.Condition, number, err)
			}
			trial := Trial{
				QuestionID: entry.QuestionID,
				Condition:  entry.Condition,
				ModelID:    entry.ModelID,
				HarnessID:  entry.HarnessID,
				Trial:      number,
				Passed:     result.Passed,
				Score:      result.Score,
			}
			if err := trial.Validate(set); err != nil {
				return nil, err
			}
			trials = append(trials, trial)
		}
	}
	sortTrials(trials)
	return trials, nil
}

// containsBenchmarkValue reports whether list holds value.
func containsBenchmarkValue(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// sortTrials orders trials by question, condition, model, harness and trial
// number, so nothing downstream depends on the order they arrived in.
func sortTrials(trials []Trial) {
	sort.SliceStable(trials, func(i, j int) bool {
		a, b := trials[i], trials[j]
		switch {
		case a.QuestionID != b.QuestionID:
			return a.QuestionID < b.QuestionID
		case a.Condition != b.Condition:
			return a.Condition < b.Condition
		case a.ModelID != b.ModelID:
			return a.ModelID < b.ModelID
		case a.HarnessID != b.HarnessID:
			return a.HarnessID < b.HarnessID
		default:
			return a.Trial < b.Trial
		}
	})
}
