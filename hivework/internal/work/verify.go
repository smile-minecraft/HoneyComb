package work

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Verification limits.
const (
	// verifyContractsFile is the repository relative path of the verification
	// contract declaration.
	verifyContractsFile = ".hivework/verify-contracts.json"
	// defaultContractTimeout bounds one contract command when neither the
	// contract nor the request names a timeout.
	defaultContractTimeout = 600 * time.Second
	// maxEvidenceOutput caps the captured output stored on an evidence row.
	maxEvidenceOutput = 128 * 1024
	// loopBreakerStreak is the number of consecutive identical failures that
	// blocks a work item automatically.
	loopBreakerStreak = 3
)

// verifySelectionReason values recorded on a verification evidence row, so a
// reader can tell why the contracts that ran were the ones that ran.
const (
	// verifySelectionExplicit means the caller named the contracts.
	verifySelectionExplicit = "explicit"
	// verifySelectionChangedPaths means the changed paths selected contracts.
	verifySelectionChangedPaths = "changed-paths"
	// verifySelectionNoChanges means the diff against upstream was empty, so
	// every declared contract ran.
	verifySelectionNoChanges = "no-changed-paths"
	// verifySelectionUnknownDiff means the changed set could not be computed, so
	// every declared contract ran.
	verifySelectionUnknownDiff = "unknown-diff"
)

// VerifyContract is one entry of .hivework/verify-contracts.json. A contract
// declares which paths it governs and which command proves them.
type VerifyContract struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Paths          []string `json:"paths"`
	Command        []string `json:"command"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	// Dir is the worktree relative directory the command runs in. It is
	// optional: an empty value runs the command at the worktree root, which
	// is what every contract written before the field existed expects.
	Dir string `json:"dir,omitempty"`
}

// VerifyContractDocument is the shape of .hivework/verify-contracts.json. The
// suggestion command prints this document, so its output can be saved as that
// file directly.
type VerifyContractDocument struct {
	Version   int              `json:"version"`
	Contracts []VerifyContract `json:"contracts"`
}

// verifyContractDocumentVersion is the document version the suggestion
// command writes.
const verifyContractDocumentVersion = 1

// loadVerifyContracts reads the contract declaration from a worktree. A
// missing file means the repository declares no contracts, which is not an
// error: risk level alone still decides whether verification is required. The
// returned declared flag separates that state from a declaration that exists
// but cannot be used, so a caller can say which of the two it hit.
func loadVerifyContracts(worktreePath string) ([]VerifyContract, bool, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return nil, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(worktreePath, filepath.FromSlash(verifyContractsFile)))
	if err != nil {
		if errMissingFile(err) {
			return nil, false, nil
		}
		return nil, false, newError(CodeVerificationUnavailable, "cannot read verification contracts", map[string]any{
			"path":  verifyContractsFile,
			"error": err.Error(),
		})
	}
	var document VerifyContractDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, true, newError(CodeVerificationUnavailable, "verification contracts file is not valid JSON", map[string]any{
			"path":  verifyContractsFile,
			"error": err.Error(),
		})
	}
	seen := map[string]bool{}
	contracts := make([]VerifyContract, 0, len(document.Contracts))
	for index, contract := range document.Contracts {
		contract.ID = strings.TrimSpace(contract.ID)
		if contract.ID == "" {
			return nil, true, newError(CodeVerificationUnavailable, "verification contract is missing an id", map[string]any{
				"index": index,
			})
		}
		if seen[contract.ID] {
			return nil, true, newError(CodeVerificationUnavailable, "verification contract id is duplicated", map[string]any{
				"id": contract.ID,
			})
		}
		seen[contract.ID] = true
		if len(contract.Command) == 0 || strings.TrimSpace(contract.Command[0]) == "" {
			return nil, true, newError(CodeVerificationUnavailable, "verification contract has no command", map[string]any{
				"id": contract.ID,
			})
		}
		dir, dirErr := normalizeContractDir(contract.Dir)
		if dirErr != nil {
			return nil, true, newError(CodeVerificationUnavailable, "verification contract dir must be a relative path inside the worktree", map[string]any{
				"id":    contract.ID,
				"dir":   contract.Dir,
				"error": dirErr.Error(),
			})
		}
		contract.Dir = dir
		if len(contract.Paths) == 0 {
			contract.Paths = []string{wildcardSegment}
		}
		contracts = append(contracts, contract)
	}
	return contracts, true, nil
}

// normalizeContractDir validates the optional working directory of a contract.
// It must be a relative path that stays inside the worktree: an absolute path,
// a drive qualifier or anything that climbs out with ".." is refused.
func normalizeContractDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") || (len(slashed) > 1 && slashed[1] == ':') {
		return "", fmt.Errorf("directory %q is absolute", raw)
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("directory %q leaves the worktree", raw)
	}
	if hasGlobMeta(cleaned) {
		return "", fmt.Errorf("directory %q is a pattern", raw)
	}
	return cleaned, nil
}

// selectVerifyContracts picks the contracts to execute. Explicitly requested
// ids win and are validated; otherwise every contract whose paths cover a
// changed file is selected. When the changed set is unknown, for instance
// because the work item has no base commit, every contract is selected, so an
// unknown diff can never silently skip verification.
//
// A known but empty changed set selects every contract for the same reason: a
// work item whose change already landed has nothing left to match on, and
// selecting nothing would refuse the verification record the completion gate
// requires. Running more than needed costs time; running nothing blocks the
// work item forever.
func selectVerifyContracts(contracts []VerifyContract, changedPaths []string, changedKnown bool, requested []string) ([]VerifyContract, error) {
	if len(contracts) == 0 {
		if len(requested) > 0 {
			return nil, newError(CodeVerificationUnavailable, "no verification contracts are declared", map[string]any{
				"path": verifyContractsFile,
			})
		}
		return nil, nil
	}
	if len(requested) > 0 {
		byID := make(map[string]VerifyContract, len(contracts))
		for _, contract := range contracts {
			byID[contract.ID] = contract
		}
		selected := make([]VerifyContract, 0, len(requested))
		for _, id := range requested {
			contract, ok := byID[strings.TrimSpace(id)]
			if !ok {
				return nil, newError(CodeInvalidArgument, "unknown verification contract", map[string]any{"contract_id": id})
			}
			selected = append(selected, contract)
		}
		return selected, nil
	}

	if !changedKnown || len(changedPaths) == 0 {
		return contracts, nil
	}
	selected := make([]VerifyContract, 0, len(contracts))
	for _, contract := range contracts {
		if contractCoversAny(contract, changedPaths) {
			selected = append(selected, contract)
		}
	}
	return selected, nil
}

// contractCoversAny reports whether a contract governs at least one changed
// path.
func contractCoversAny(contract VerifyContract, changedPaths []string) bool {
	if len(contract.Paths) == 0 {
		return true
	}
	for _, pattern := range contract.Paths {
		if normalizeScopePath(pattern) == "" {
			return true
		}
		for _, changed := range changedPaths {
			if ScopeMatchesPath(pattern, changed) {
				return true
			}
		}
	}
	return false
}

// verifySelectionReason names how a verification run chose its contracts, so
// the evidence row explains why a clean worktree ran every declared contract.
func verifySelectionReason(explicit, changedKnown bool, changedCount int) string {
	switch {
	case explicit:
		return verifySelectionExplicit
	case !changedKnown:
		return verifySelectionUnknownDiff
	case changedCount == 0:
		return verifySelectionNoChanges
	default:
		return verifySelectionChangedPaths
	}
}

// contractIDs lists the ids of the selected contracts.
func contractIDs(contracts []VerifyContract) []string {
	ids := make([]string, 0, len(contracts))
	for _, contract := range contracts {
		ids = append(ids, contract.ID)
	}
	return ids
}

// ContractOutcome records the result of one contract command.
type ContractOutcome struct {
	ID       string        `json:"id"`
	Command  string        `json:"command"`
	ExitCode int           `json:"exit_code"`
	Duration time.Duration `json:"duration"`
	TimedOut bool          `json:"timed_out"`
}

// verifyExecution is the aggregate result of running the selected contracts.
type verifyExecution struct {
	ExitCode int
	Command  string
	Output   string
	Duration time.Duration
	Outcomes []ContractOutcome
}

// runVerifyContracts executes every selected contract in the worktree and
// aggregates the outcomes into one exit code, one command string and one output
// blob.
func (s *Service) runVerifyContracts(ctx context.Context, worktreePath string, contracts []VerifyContract, timeout time.Duration) (verifyExecution, error) {
	execution := verifyExecution{Outcomes: make([]ContractOutcome, 0, len(contracts))}
	commands := make([]string, 0, len(contracts))
	var output strings.Builder

	for _, contract := range contracts {
		commandLine := strings.Join(contract.Command, " ")
		commands = append(commands, commandLine)

		contractCtx := ctx
		cancel := func() {}
		contractTimeout := timeout
		if contract.TimeoutSeconds > 0 {
			contractTimeout = time.Duration(contract.TimeoutSeconds) * time.Second
		}
		if contractTimeout > 0 {
			contractCtx, cancel = context.WithTimeout(ctx, contractTimeout)
		}

		// A contract may name a subdirectory, for repositories that hold
		// several projects; the path was validated when the file was loaded.
		workDir := worktreePath
		if contract.Dir != "" {
			workDir = filepath.Join(worktreePath, filepath.FromSlash(contract.Dir))
		}
		result, err := s.runner.Run(contractCtx, contract.Command[0], contract.Command[1:], workDir)
		// The context error is read before cancel, so a contract that ran out of
		// time stays recognisable: the runner kills the process tree, and the
		// killed process also reports an exit status that must not hide the
		// timeout from the evidence.
		contractErr := contractCtx.Err()
		cancel()

		outcome := ContractOutcome{
			ID:       contract.ID,
			Command:  commandLine,
			ExitCode: result.ExitCode,
			Duration: result.Duration,
		}
		switch {
		case contractErr != nil:
			// The contract was cancelled or exceeded its timeout, so the status
			// the runner observed is not a verdict of the contract itself.
			outcome.ExitCode = 124
			outcome.TimedOut = true
		case err == nil && result.ExitCode == 0:
		case err != nil && errors.Is(err, context.DeadlineExceeded):
			outcome.ExitCode = 124
			outcome.TimedOut = true
		case err != nil:
			if outcome.ExitCode == 0 {
				outcome.ExitCode = -1
			}
			if strings.TrimSpace(result.Stderr) == "" {
				result.Stderr = err.Error()
			}
		default:
			// non-zero exit reported through the result, nothing else to do
		}

		execution.Duration += result.Duration
		execution.Outcomes = append(execution.Outcomes, outcome)
		if outcome.ExitCode != 0 && execution.ExitCode == 0 {
			execution.ExitCode = outcome.ExitCode
		}

		output.WriteString("$ " + commandLine + "\n")
		combined := strings.TrimRight(result.Combined(), "\n")
		if combined != "" {
			output.WriteString(combined + "\n")
		}
		if outcome.TimedOut {
			output.WriteString("timed out after " + contractTimeout.String() + "\n")
		}
		if outcome.ExitCode != 0 {
			output.WriteString("exit status " + itoaSimple(outcome.ExitCode) + "\n")
		}
	}

	execution.Command = strings.Join(commands, " && ")
	execution.Output = truncateOutput(output.String())
	return execution, nil
}

// truncateOutput caps evidence output so a noisy suite cannot bloat the
// database.
func truncateOutput(output string) string {
	if len(output) <= maxEvidenceOutput {
		return output
	}
	return output[:maxEvidenceOutput] + "\n[output truncated]\n"
}

// itoaSimple renders an integer for output annotations.
func itoaSimple(value int) string {
	return fmt.Sprintf("%d", value)
}

// withContractSuggestions attaches the contracts the worktree suggests to an
// error that reports a missing or unusable contract declaration, so a caller
// sees what to declare in the same reply that refused the run.
func withContractSuggestions(err error, worktreePath string) error {
	var structured *Error
	if !errors.As(err, &structured) || structured == nil {
		return err
	}
	if structured.Code != CodeVerificationUnavailable {
		return err
	}
	suggestions := DetectVerifyContracts(worktreePath)
	if len(suggestions) == 0 {
		return err
	}
	if structured.Details == nil {
		structured.Details = map[string]any{}
	}
	structured.Details["suggested_contracts"] = suggestions
	return structured
}

// VerifyInput requests a server side verification run.
type VerifyInput struct {
	WorkID          string
	ExpectedVersion int
	Actor           string
	Kind            string
	Summary         string
	Contracts       []string
	Timeout         time.Duration
	WorktreePath    string
}

// VerifyResult reports what the run recorded.
type VerifyResult struct {
	Work               Work              `json:"work"`
	Evidence           Evidence          `json:"evidence"`
	ContractIDs        []string          `json:"contract_ids"`
	WorktreeHash       string            `json:"worktree_hash"`
	Passed             bool              `json:"passed"`
	ExitCode           int               `json:"exit_code"`
	LoopBreakerTripped bool              `json:"loop_breaker_tripped"`
	Outcomes           []ContractOutcome `json:"outcomes"`
}

// VerifyRun executes the verification contracts in the worktree and records a
// server issued evidence row stamped with the worktree fingerprint.
//
// The commands run outside the write transaction so a long suite never holds
// the store write lock; the evidence row, the attempt counters and the
// loopBreaker verdict are then committed together with the optimistic lock.
func (s *Service) VerifyRun(ctx context.Context, in VerifyInput) (VerifyResult, error) {
	if strings.TrimSpace(in.WorkID) == "" {
		return VerifyResult{}, newError(CodeInvalidArgument, "work id is required", nil)
	}
	if in.ExpectedVersion <= 0 {
		return VerifyResult{}, newError(CodeInvalidArgument, "expected_version must be at least 1", map[string]any{"expected_version": in.ExpectedVersion})
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return VerifyResult{}, newError(CodeInvalidArgument, "actor is required", nil)
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = EvidenceVerify
	}
	if kind != EvidenceVerify && kind != EvidenceRepro {
		return VerifyResult{}, newError(CodeInvalidArgument, "unknown verification kind "+quote(kind), map[string]any{"kind": kind})
	}

	work, err := loadWork(ctx, s.store.ReadDB(), in.WorkID)
	if err != nil {
		return VerifyResult{}, err
	}
	if work.Version != in.ExpectedVersion {
		return VerifyResult{}, newError(CodeVersionConflict, "expected version does not match the stored version", map[string]any{
			"work_id":          work.WorkID,
			"expected_version": in.ExpectedVersion,
			"current_version":  work.Version,
		})
	}
	switch work.Status {
	case StatusDone, StatusCancelled:
		return VerifyResult{}, newError(CodeInvalidTransition, "a closed work item cannot be verified", map[string]any{
			"work_id": work.WorkID,
			"status":  string(work.Status),
		})
	}

	worktreePath := strings.TrimSpace(in.WorktreePath)
	if worktreePath == "" {
		worktreePath = strings.TrimSpace(work.WorktreePath)
	}
	if worktreePath == "" {
		return VerifyResult{}, newError(CodeInvalidArgument, "worktree_path is required to verify", map[string]any{"work_id": work.WorkID})
	}

	fingerprint, err := s.git.Fingerprint(ctx, worktreePath)
	if err != nil {
		return VerifyResult{}, err
	}

	contracts, declared, err := loadVerifyContracts(worktreePath)
	if err != nil {
		return VerifyResult{}, withContractSuggestions(err, worktreePath)
	}
	upstreamBase, err := s.git.UpstreamBase(ctx, worktreePath)
	if err != nil {
		return VerifyResult{}, err
	}
	diff, diffErr := s.git.Diff(ctx, worktreePath, upstreamBase)
	if diffErr != nil {
		return VerifyResult{}, diffErr
	}
	changedPaths := ChangedPaths(diff)
	changedKnown := true

	selected, err := selectVerifyContracts(contracts, changedPaths, changedKnown, in.Contracts)
	if err != nil {
		return VerifyResult{}, withContractSuggestions(err, worktreePath)
	}
	selection := verifySelectionReason(len(in.Contracts) > 0, changedKnown, len(changedPaths))
	if len(selected) == 0 {
		// Nothing can run, so the reply carries what the worktree looks like
		// instead: the caller learns which contracts to declare without a
		// second round trip. A missing declaration and a declaration that
		// covers none of the changed paths need different answers, because the
		// caller has to do something different in each case.
		details := map[string]any{
			"path":          verifyContractsFile,
			"declared":      declared,
			"changed_paths": len(changedPaths),
		}
		message := "no declared verification contract covers the changed paths"
		if !declared {
			message = "no verification contract declaration found in this worktree"
			details["hint"] = "run `hivework verify-contracts --json` and commit the output as " + verifyContractsFile
		}
		if suggestions := DetectVerifyContracts(worktreePath); len(suggestions) > 0 {
			details["suggested_contracts"] = suggestions
		}
		return VerifyResult{}, newError(CodeVerificationUnavailable, message, details)
	}

	timeout := in.Timeout
	if timeout <= 0 {
		timeout = defaultContractTimeout
	}
	execution, err := s.runVerifyContracts(ctx, worktreePath, selected, timeout)
	if err != nil {
		return VerifyResult{}, err
	}

	passed := execution.ExitCode == 0
	durationMS := int(execution.Duration / time.Millisecond)
	exitCode := execution.ExitCode
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		if passed {
			summary = "verification passed"
		} else {
			summary = "verification failed"
		}
	}

	result := VerifyResult{
		ContractIDs:  contractIDs(selected),
		WorktreeHash: fingerprint,
		Passed:       passed,
		ExitCode:     exitCode,
		Outcomes:     execution.Outcomes,
	}

	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		current, err := loadWork(ctx, tx, in.WorkID)
		if err != nil {
			return err
		}
		if current.Version != in.ExpectedVersion {
			return newError(CodeVersionConflict, "expected version does not match the stored version", map[string]any{
				"work_id":          current.WorkID,
				"expected_version": in.ExpectedVersion,
				"current_version":  current.Version,
			})
		}

		evidence := Evidence{
			ProjectID:    current.ProjectID,
			WorkID:       current.WorkID,
			Kind:         kind,
			Actor:        actor,
			Summary:      summary,
			Command:      execution.Command,
			Output:       execution.Output,
			ExitCode:     &exitCode,
			DurationMS:   &durationMS,
			WorktreeHash: fingerprint,
			ServerIssued: true,
			Details: map[string]any{
				"passed":        passed,
				"contract_ids":  result.ContractIDs,
				"repro":         kind == EvidenceRepro,
				"selection":     selection,
				"worktree_path": worktreePath,
			},
			CreatedAt: now,
		}
		if err := s.insertEvidenceRow(ctx, tx, &evidence); err != nil {
			return err
		}

		current.VerifyAttempts++
		if passed {
			current.LastErrorSig = ""
			current.SameErrorStreak = 0
		} else {
			signature := s.errorSig(execution.Output)
			if signature != "" && signature == current.LastErrorSig {
				current.SameErrorStreak++
			} else {
				current.SameErrorStreak = 1
			}
			current.LastErrorSig = signature
		}

		tripped := false
		reasons := []string{}
		if !passed {
			if current.SameErrorStreak >= loopBreakerStreak {
				reasons = append(reasons, "same-error-streak")
			}
			if current.MaxVerifyAttempts != nil && current.VerifyAttempts >= *current.MaxVerifyAttempts {
				reasons = append(reasons, "max-verify-attempts")
			}
			if len(reasons) > 0 && current.Status != StatusBlocked {
				current.Status = StatusBlocked
				tripped = true
			}
		}

		current.Version++
		current.UpdatedAt = now
		current.UpdatedBy = actor

		if err := s.appendEvent(ctx, tx, current, EventWorkVerifyCompleted, actor, current.WorkerSessionID, map[string]any{
			"passed":            passed,
			"exit_code":         exitCode,
			"worktree_hash":     fingerprint,
			"kind":              kind,
			"contract_ids":      result.ContractIDs,
			"error_sig":         current.LastErrorSig,
			"same_error_streak": current.SameErrorStreak,
			"verify_attempts":   current.VerifyAttempts,
			"evidence_id":       evidence.EvidenceID,
		}, now); err != nil {
			return err
		}
		if tripped {
			if err := s.appendEvent(ctx, tx, current, EventWorkLoopBreakerTripped, actor, current.WorkerSessionID, map[string]any{
				"reasons":             reasons,
				"error_sig":           current.LastErrorSig,
				"same_error_streak":   current.SameErrorStreak,
				"verify_attempts":     current.VerifyAttempts,
				"max_verify_attempts": current.MaxVerifyAttempts,
				"worktree_hash":       fingerprint,
			}, now); err != nil {
				return err
			}
		}

		if err := updateWork(ctx, tx, current, in.ExpectedVersion); err != nil {
			return err
		}
		result.Work = *current
		result.Evidence = evidence
		result.LoopBreakerTripped = tripped
		return nil
	})
	if err != nil {
		return VerifyResult{}, err
	}
	return result, nil
}

// riskRequiresVerification reports whether a risk classification demands a
// passing server issued verification before review.
func riskRequiresVerification(risk string) bool {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case RiskMedium, RiskHigh, RiskCritical:
		return true
	default:
		return false
	}
}

// isVerificationEvidence reports whether an evidence row came from a
// verification run.
func isVerificationEvidence(item Evidence) bool {
	return item.Kind == EvidenceVerify || item.Kind == EvidenceRepro
}

// hasPassingVerification reports whether evidence holds passing server issued
// verification recorded for the given worktree fingerprint covering every
// required contract ID. When requiredContracts is empty, any passing server
// issued verification at fingerprint qualifies.
func hasPassingVerification(evidence []Evidence, fingerprint string, requiredContracts []string) bool {
	covered := make(map[string]bool, len(requiredContracts))
	anyPassed := false
	for _, item := range evidence {
		if !item.ServerIssued || !isVerificationEvidence(item) {
			continue
		}
		if item.ExitCode == nil || *item.ExitCode != 0 {
			continue
		}
		if item.WorktreeHash != fingerprint {
			continue
		}
		anyPassed = true
		for _, id := range evidenceContractIDs(item) {
			covered[id] = true
		}
	}
	if !anyPassed {
		return false
	}
	for _, req := range requiredContracts {
		if !covered[req] {
			return false
		}
	}
	return true
}

func evidenceContractIDs(item Evidence) []string {
	raw, ok := item.Details["contract_ids"]
	if !ok || raw == nil {
		return nil
	}
	switch ids := raw.(type) {
	case []string:
		return ids
	case []any:
		out := make([]string, 0, len(ids))
		for _, v := range ids {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// hasReproChain reports whether evidence holds a reproduce-then-fix chain: a
// failing server issued run on an earlier worktree state, followed by a passing
// run on the current fingerprint. The two runs must be on different worktrees,
// because a passing run on an unchanged tree proves no fix.
func hasReproChain(evidence []Evidence, fingerprint string) bool {
	passIndex := -1
	for i := len(evidence) - 1; i >= 0; i-- {
		item := evidence[i]
		if !item.ServerIssued || !isVerificationEvidence(item) {
			continue
		}
		if item.ExitCode == nil || *item.ExitCode != 0 {
			continue
		}
		if item.WorktreeHash != fingerprint {
			continue
		}
		passIndex = i
		break
	}
	if passIndex < 0 {
		return false
	}
	passHash := evidence[passIndex].WorktreeHash
	for i := 0; i < passIndex; i++ {
		item := evidence[i]
		if !item.ServerIssued || !isVerificationEvidence(item) {
			continue
		}
		if item.ExitCode == nil || *item.ExitCode == 0 {
			continue
		}
		if item.WorktreeHash == "" || item.WorktreeHash == passHash {
			continue
		}
		return true
	}
	return false
}

// reviewGate runs the gates guarding the transition into review:
//
//  1. base_commit must not lag the upstream merge-base;
//  2. the diff against base_commit must be free of added bypass directives and
//     of changes outside scope_paths, unless a ruling waives them;
//  3. medium and high risk work, and any work whose diff hits a verification
//     contract, needs a passing server issued verification at the current
//     worktree fingerprint, unless a contract-override ruling waives it. An
//     empty diff hits every declared contract, because a change that already
//     landed leaves nothing for the path patterns to match;
//  4. work with require_repro needs a failing reproduction followed by a
//     passing run on the fixed tree, unless a repro-override ruling waives it.
func (s *Service) reviewGate(ctx context.Context, w *Work, actor string, now time.Time, evidence []Evidence) error {
	worktreePath := strings.TrimSpace(w.WorktreePath)
	if worktreePath == "" {
		return newError(CodeInvalidArgument, "worktree_path is required before review", map[string]any{
			"work_id": w.WorkID,
		})
	}

	upstreamBase, err := s.git.UpstreamBase(ctx, worktreePath)
	if err != nil {
		return err
	}
	baseCommit := strings.TrimSpace(w.BaseCommit)
	if baseCommit != upstreamBase {
		behind := true
		if baseCommit != "" {
			ancestor, ancestorErr := s.git.IsAncestor(ctx, worktreePath, baseCommit, upstreamBase)
			if ancestorErr != nil {
				return ancestorErr
			}
			behind = ancestor
		}
		if behind {
			return newError(CodeBaseBehindUpstream, "base_commit lags the upstream merge-base; refresh the base before review", map[string]any{
				"work_id":       w.WorkID,
				"base_commit":   baseCommit,
				"upstream_base": upstreamBase,
			})
		}
	}

	// Always diff against the server-computed upstream merge-base so a caller-
	// supplied ahead or divergent base_commit cannot conceal unreviewed edits.
	diff, err := s.git.Diff(ctx, worktreePath, upstreamBase)
	if err != nil {
		return err
	}
	report := ScanDiff(diff, w.ScopePaths)
	if len(report.Banned) > 0 && !hasRuling(evidence, TopicDiffHygiene) {
		return newError(CodeDiffHygieneViolation, "the diff adds bypass directives; attach a ruling with topic diff-hygiene", map[string]any{
			"work_id":    w.WorkID,
			"violations": report.Banned,
		})
	}
	if len(report.OutOfScope) > 0 && !hasRuling(evidence, TopicScopeOverride) {
		return newError(CodeScopeViolation, "the diff changes paths outside scope_paths; attach a ruling with topic scope-override", map[string]any{
			"work_id":      w.WorkID,
			"out_of_scope": report.OutOfScope,
			"scope_paths":  w.ScopePaths,
		})
	}

	fingerprint, err := s.git.Fingerprint(ctx, worktreePath)
	if err != nil {
		return err
	}
	contracts, _, err := loadVerifyContracts(worktreePath)
	if err != nil {
		return err
	}
	selected, err := selectVerifyContracts(contracts, report.ChangedFiles, true, nil)
	if err != nil {
		return err
	}
	hitsContract := len(selected) > 0
	required := contractIDs(selected)
	if riskRequiresVerification(w.Risk) || hitsContract {
		if !hasPassingVerification(evidence, fingerprint, required) && !hasRuling(evidence, TopicContractOverride) {
			return newError(CodeContractVerificationRequired, "a passing server issued verification is required at the current worktree fingerprint", map[string]any{
				"work_id":       w.WorkID,
				"risk":          w.Risk,
				"worktree_hash": fingerprint,
				"contract_ids":  required,
			})
		}
	}

	if w.RequireRepro && !hasReproChain(evidence, fingerprint) && !hasRuling(evidence, TopicReproOverride) {
		return newError(CodeReproChainRequired, "require_repro needs a failing reproduction followed by a passing run on the fixed tree", map[string]any{
			"work_id":       w.WorkID,
			"worktree_hash": fingerprint,
		})
	}
	return nil
}

// durationPattern matches timing tokens that vary between otherwise identical
// runs, and hexPattern matches addresses and hashes, so that the error
// signature of a repeated failure stays stable.
var (
	durationPattern = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h)\b`)
	hexPattern      = regexp.MustCompile(`\b0x[0-9a-f]+\b`)
	spacePattern    = regexp.MustCompile(`\s+`)
)

// errorMarkers are the substrings that identify an error carrying line.
var errorMarkers = []string{"fail", "error", "panic", "fatal", "timeout", "not ok", "assertion", "cannot", "undefined"}

// defaultErrorSignature derives a stable short signature from verification
// output: the first error carrying line, normalised for volatile details and
// hashed. A fallback over the whole output is used when no line looks like an
// error, so two different failures still get different signatures.
func defaultErrorSignature(output string) string {
	lines := strings.Split(output, "\n")
	normalized := make([]string, 0, len(lines))
	candidate := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "$ ") {
			continue
		}
		flat := normalizeErrorLine(trimmed)
		if flat == "" {
			continue
		}
		normalized = append(normalized, flat)
		if candidate == "" && containsAny(flat, errorMarkers) {
			candidate = flat
		}
	}
	if candidate == "" {
		candidate = strings.Join(normalized, " | ")
	}
	digest := sha256.Sum256([]byte(candidate))
	return hex.EncodeToString(digest[:8])
}

// normalizeErrorLine lowercases a line and strips volatile tokens.
func normalizeErrorLine(line string) string {
	normalized := strings.ToLower(line)
	normalized = durationPattern.ReplaceAllString(normalized, "<duration>")
	normalized = hexPattern.ReplaceAllString(normalized, "<hex>")
	normalized = spacePattern.ReplaceAllString(normalized, " ")
	return strings.TrimSpace(normalized)
}

// containsAny reports whether value contains one of the markers.
func containsAny(value string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}
