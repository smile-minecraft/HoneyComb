// Package work implements HiveWork's work-item service: the task state machine,
// the dependency graph, lease based exclusive claims, conflict-avoiding ready
// selection, the server side verification chain with diff hygiene guards and
// loop breaking, and the non-author review and completion gates.
//
// Every business write runs inside store.WithTx and appends its event_log rows
// through store.AppendEventTx in the same transaction, so subscribers observe
// committed state only and a rejected gate leaves no partial rows behind.
package work

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Structured error codes returned inside Error. Callers compare them with
// HasCode or by reading CodeOf.
const (
	// CodeVersionConflict reports that expectedVersion did not match the
	// stored optimistic lock.
	CodeVersionConflict = "VERSION_CONFLICT"
	// CodeWorkAlreadyClaimed reports that another worker holds an unexpired
	// lease, or that an expired lease was taken over without authorisation.
	CodeWorkAlreadyClaimed = "WORK_ALREADY_CLAIMED"
	// CodeAcceptanceFrozen reports that acceptance criteria were changed after
	// the work left the open state without an acceptance-change ruling.
	CodeAcceptanceFrozen = "ACCEPTANCE_FROZEN"
	// CodeBaseBehindUpstream reports that base_commit lags the upstream
	// merge-base and the work must refresh its base before review.
	CodeBaseBehindUpstream = "BASE_BEHIND_UPSTREAM"
	// CodeContractVerificationRequired reports that the work needs a passing
	// server issued verification at the current worktree fingerprint.
	CodeContractVerificationRequired = "CONTRACT_VERIFICATION_REQUIRED"
	// CodeReproChainRequired reports that a reproduce-then-fix evidence chain
	// is missing for a work item that requires reproduction.
	CodeReproChainRequired = "REPRO_CHAIN_REQUIRED"
	// CodeDiffHygieneViolation reports added bypass directives such as
	// banned suppression directive, or a skipped test, without a ruling.
	CodeDiffHygieneViolation = "DIFF_HYGIENE_VIOLATION"
	// CodeScopeViolation reports changes outside the declared scope_paths
	// without a scope-override ruling.
	CodeScopeViolation = "SCOPE_VIOLATION"
	// CodeSelfReviewForbidden reports that the reviewer is the work author.
	CodeSelfReviewForbidden = "SELF_REVIEW_FORBIDDEN"
	// CodeReviewRequired reports that a work item has no independent review.
	CodeReviewRequired = "REVIEW_REQUIRED"
	// CodeReviewNotApproved reports that the latest review did not approve.
	CodeReviewNotApproved = "REVIEW_NOT_APPROVED"
	// CodeReviewStale reports that the approval was recorded for a different
	// worktree state than the one being completed.
	CodeReviewStale = "REVIEW_STALE"
	// CodeAcceptanceUnsatisfied reports that acceptance results are missing or
	// not all passing at completion time.
	CodeAcceptanceUnsatisfied = "ACCEPTANCE_UNSATISFIED"
	// CodeInvalidTransition reports a status change the state machine refuses.
	CodeInvalidTransition = "INVALID_TRANSITION"
	// CodeDependencyCycle reports a dependency edge that would create a cycle.
	CodeDependencyCycle = "DEPENDENCY_CYCLE"
	// CodeDependenciesUnsatisfied reports a claim whose dependency edges are
	// not all done yet.
	CodeDependenciesUnsatisfied = "DEPENDENCIES_UNSATISFIED"
	// CodeInvalidArgument reports a malformed request.
	CodeInvalidArgument = "INVALID_ARGUMENT"
	// CodeNotFound reports a work item that does not exist.
	CodeNotFound = "NOT_FOUND"
	// CodeFingerprintUnavailable reports that the worktree fingerprint or diff
	// could not be computed.
	CodeFingerprintUnavailable = "FINGERPRINT_UNAVAILABLE"
	// CodeVerificationUnavailable reports that no verification contract could
	// be selected for the worktree.
	CodeVerificationUnavailable = "VERIFICATION_UNAVAILABLE"
	// CodeVerificationFailed reports that a verification command exited
	// non-zero.
	CodeVerificationFailed = "VERIFICATION_FAILED"
)

// Error is the structured error returned by every rejected service call. Code
// carries a stable machine readable identifier; Message explains the rejection
// for humans and Details carries the values a caller needs to recover, such as
// the current version or the conflicting work item.
type Error struct {
	Code    string
	Message string
	Details map[string]any
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Details) == 0 {
		return e.Code + ": " + e.Message
	}
	return e.Code + ": " + e.Message + " (" + formatDetails(e.Details) + ")"
}

// Is reports whether target carries the same code, so that errors.Is works on
// two Error values without package level sentinels.
func (e *Error) Is(target error) bool {
	var other *Error
	if !errors.As(target, &other) || other == nil || e == nil {
		return false
	}
	return other.Code == e.Code
}

// newError builds an Error with a nil-safe details map.
func newError(code, message string, details map[string]any) *Error {
	return &Error{Code: code, Message: message, Details: details}
}

// CodeOf returns the structured code carried by err, or the empty string when
// err is not an Error.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e.Code
	}
	return ""
}

// HasCode reports whether err is an Error carrying code.
func HasCode(err error, code string) bool {
	return err != nil && CodeOf(err) == code
}

// detailsOf returns the details of err when it is an Error, otherwise nil.
func detailsOf(err error) map[string]any {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e.Details
	}
	return nil
}

// formatDetails renders details deterministically so error strings are stable
// enough for tests and logs.
func formatDetails(details map[string]any) string {
	keys := make([]string, 0, len(details))
	for key := range details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+formatDetailValue(details[key]))
	}
	return strings.Join(parts, " ")
}

// formatDetailValue renders one detail value. Strings are quoted and lists keep
// their item boundaries, so a reader can tell one value from the next: a bare
// %v of a string slice collapses the items into a run of words in
// parentheses.
func formatDetailValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(typed)
	case bool, int, int64, float64:
		return fmt.Sprintf("%v", typed)
	case []string:
		quoted := make([]string, 0, len(typed))
		for _, item := range typed {
			quoted = append(quoted, strconv.Quote(item))
		}
		return "[" + strings.Join(quoted, " ") + "]"
	default:
		if encoded, err := json.Marshal(typed); err == nil {
			return string(encoded)
		}
		return fmt.Sprintf("%v", typed)
	}
}
