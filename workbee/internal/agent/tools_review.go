package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrInvalidReview reports a review submission that does not satisfy the
// structured review contract.
var ErrInvalidReview = errors.New("agent: invalid review submission")

// Finding is one review finding. Every field is required, so a finding always
// names where the defect lives, what triggers it, what it breaks, how to
// reproduce it and what to change.
type Finding struct {
	// Location names the file, symbol or line the defect lives in.
	Location string `json:"location"`
	// Trigger describes the input or sequence that exposes the defect.
	Trigger string `json:"trigger"`
	// Impact describes what breaks because of the defect.
	Impact string `json:"impact"`
	// Verification describes how the author can reproduce and confirm it.
	Verification string `json:"verification"`
	// Suggestion is the concrete change that fixes the defect.
	Suggestion string `json:"suggestion"`
}

// Validate returns an error naming every field the finding is missing.
func (f Finding) Validate() error {
	var missing []string
	for _, field := range []struct {
		name  string
		value string
	}{
		{"location", f.Location},
		{"trigger", f.Trigger},
		{"impact", f.Impact},
		{"verification", f.Verification},
		{"suggestion", f.Suggestion},
	} {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: finding is missing %s", ErrInvalidReview, strings.Join(missing, ", "))
	}
	return nil
}

// ReviewSubmission is the structured review a reviewer role submits. The
// verdict is mandatory and every finding carries all five required fields.
type ReviewSubmission struct {
	// Verdict is approve, concerns or reject.
	Verdict protocol.ReviewVerdict `json:"verdict"`
	// Summary explains the verdict in a few sentences.
	Summary string `json:"summary"`
	// Findings lists every defect the reviewer found.
	Findings []Finding `json:"findings,omitempty"`
}

// clone returns a deep copy of the submission.
func (r ReviewSubmission) clone() ReviewSubmission {
	copied := r
	copied.Findings = append([]Finding(nil), r.Findings...)
	return copied
}

// Validate enforces the structured review contract: a known verdict, a summary,
// complete findings, and at least one finding when the change is not approved.
func (r ReviewSubmission) Validate() error {
	verdict := protocol.ReviewVerdict(strings.ToLower(strings.TrimSpace(string(r.Verdict))))
	switch verdict {
	case protocol.VerdictApprove, protocol.VerdictConcerns, protocol.VerdictReject:
	default:
		return fmt.Errorf("%w: verdict must be %q, %q or %q (got %q)",
			ErrInvalidReview, protocol.VerdictApprove, protocol.VerdictConcerns, protocol.VerdictReject, r.Verdict)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return fmt.Errorf("%w: summary is required", ErrInvalidReview)
	}
	for index, finding := range r.Findings {
		if err := finding.Validate(); err != nil {
			return fmt.Errorf("%w (finding %d)", err, index+1)
		}
	}
	if verdict != protocol.VerdictApprove && len(r.Findings) == 0 {
		return fmt.Errorf("%w: verdict %q requires at least one finding", ErrInvalidReview, verdict)
	}
	return nil
}

// submitReviewSchema describes the submitReview arguments.
var submitReviewSchema = json.RawMessage(`{"type":"object","properties":{"verdict":{"type":"string","enum":["approve","concerns","reject"],"description":"approve when the change is verified, concerns when it may land with follow-up notes, reject when it must not land."},"summary":{"type":"string","description":"Few sentences explaining the verdict."},"findings":{"type":"array","description":"One entry per defect. Required unless the verdict is approve.","items":{"type":"object","properties":{"location":{"type":"string","description":"File, symbol or line the defect lives in."},"trigger":{"type":"string","description":"Input or sequence that exposes it."},"impact":{"type":"string","description":"What breaks."},"verification":{"type":"string","description":"How to reproduce and confirm it."},"suggestion":{"type":"string","description":"Concrete change that fixes it."}},"required":["location","trigger","impact","verification","suggestion"]}}},"required":["verdict","summary"]}`)

// toolSubmitReview implements the submitReview tool.
func (s *Session) toolSubmitReview(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if s.cfg.Role != protocol.RoleReviewer {
		return Result{}, &PolicyDenyError{Tool: ToolSubmitReview, Reason: "only the reviewer role may submit a review"}
	}
	var submission ReviewSubmission
	if err := decodeArgs(call, &submission); err != nil {
		return Result{}, err
	}
	submission.Verdict = protocol.ReviewVerdict(strings.ToLower(strings.TrimSpace(string(submission.Verdict))))
	if err := submission.Validate(); err != nil {
		// The rejection stays visible to the model so it can correct the shape.
		return Result{Text: "submitReview rejected: " + err.Error(), IsError: true}, nil
	}

	s.mu.Lock()
	duplicate := s.review != nil
	if !duplicate {
		copied := submission.clone()
		s.review = &copied
		s.reviewSubmittedAt = s.cfg.Now()
	}
	s.mu.Unlock()
	if duplicate {
		return Result{Text: "submitReview rejected: a verdict was already submitted and the first one stands", IsError: true}, nil
	}
	return Result{
		Text: fmt.Sprintf("review submitted: verdict=%s findings=%d", submission.Verdict, len(submission.Findings)),
	}, nil
}

// ReviewSubmittedAt returns when the review was recorded.
func (s *Session) ReviewSubmittedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reviewSubmittedAt
}
