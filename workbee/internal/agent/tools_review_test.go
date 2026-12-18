package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestFindingValidateNamesEveryMissingField(t *testing.T) {
	t.Parallel()
	err := Finding{Location: "src/main.go:10"}.Validate()
	if !errors.Is(err, ErrInvalidReview) {
		t.Fatalf("Validate error = %v, want ErrInvalidReview", err)
	}
	for _, field := range []string{"trigger", "impact", "verification", "suggestion"} {
		if !strings.Contains(err.Error(), field) {
			t.Fatalf("error %q does not name the missing %s field", err, field)
		}
	}

	complete := Finding{
		Location:     "src/main.go:10",
		Trigger:      "calling Run with a nil context",
		Impact:       "the run panics instead of failing",
		Verification: "go test ./... with the new nil context case",
		Suggestion:   "return an error when ctx is nil",
	}
	if err := complete.Validate(); err != nil {
		t.Fatalf("complete finding rejected: %v", err)
	}
}

func TestSubmitReviewEnforcesTheStructuredContract(t *testing.T) {
	t.Parallel()
	completeFinding := map[string]any{
		"location":     "src/main.go:10",
		"trigger":      "a nil context",
		"impact":       "the run panics",
		"verification": "run go test ./...",
		"suggestion":   "return an error instead",
	}
	cases := []struct {
		name         string
		args         map[string]any
		wantToolFail bool
	}{
		{
			name: "approve without findings",
			args: map[string]any{"verdict": "approve", "summary": "verified locally"},
		},
		{
			name: "concerns with a complete finding",
			args: map[string]any{"verdict": "concerns", "summary": "needs a test", "findings": []any{completeFinding}},
		},
		{
			name: "reject with a complete finding",
			args: map[string]any{"verdict": "reject", "summary": "breaks the build", "findings": []any{completeFinding}},
		},
		{
			name: "verdict is normalised",
			args: map[string]any{"verdict": " APPROVE ", "summary": "verified locally"},
		},
		{
			name:         "missing verdict",
			args:         map[string]any{"summary": "no verdict"},
			wantToolFail: true,
		},
		{
			name:         "unknown verdict",
			args:         map[string]any{"verdict": "maybe", "summary": "unsure"},
			wantToolFail: true,
		},
		{
			name:         "missing summary",
			args:         map[string]any{"verdict": "approve"},
			wantToolFail: true,
		},
		{
			name:         "concerns without findings",
			args:         map[string]any{"verdict": "concerns", "summary": "something is off"},
			wantToolFail: true,
		},
		{
			name:         "reject without findings",
			args:         map[string]any{"verdict": "reject", "summary": "nope"},
			wantToolFail: true,
		},
		{
			name: "finding with a missing field",
			args: map[string]any{
				"verdict":  "reject",
				"summary":  "incomplete finding",
				"findings": []any{map[string]any{"location": "src/main.go:10", "trigger": "x", "impact": "y"}},
			},
			wantToolFail: true,
		},
	}

	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			session := newSession(t, env.config(t, protocol.RoleReviewer, newScriptedClient()))
			result, err := session.Registry().Call(context.Background(), ToolSubmitReview, toolCallJSON(t, testCase.args))
			if err != nil {
				t.Fatalf("submitReview error = %v, want a tool level verdict", err)
			}
			if result.IsError != testCase.wantToolFail {
				t.Fatalf("IsError = %t, want %t (%s)", result.IsError, testCase.wantToolFail, result.Text)
			}
			if testCase.wantToolFail {
				if !strings.Contains(result.Text, "submitReview rejected") {
					t.Fatalf("rejection text = %q", result.Text)
				}
				if session.Review() != nil {
					t.Fatal("a rejected submission was recorded")
				}
				return
			}
			review := session.Review()
			if review == nil {
				t.Fatal("an accepted submission was not recorded")
			}
			verdict := string(review.Verdict)
			if verdict != strings.ToLower(strings.TrimSpace(verdict)) {
				t.Fatalf("verdict was not normalised: %q", verdict)
			}
		})
	}
}

func TestSubmitReviewKeepsTheFirstVerdict(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleReviewer, newScriptedClient()))

	first, err := session.Registry().Call(context.Background(), ToolSubmitReview,
		toolCallJSON(t, map[string]any{"verdict": "approve", "summary": "verified locally"}))
	if err != nil || first.IsError {
		t.Fatalf("first submission = %+v, error %v", first, err)
	}

	second, err := session.Registry().Call(context.Background(), ToolSubmitReview,
		toolCallJSON(t, map[string]any{"verdict": "reject", "summary": "changed my mind", "findings": []any{map[string]any{
			"location": "src/main.go:1", "trigger": "t", "impact": "i", "verification": "v", "suggestion": "s",
		}}}))
	if err != nil {
		t.Fatalf("second submission error = %v", err)
	}
	if !second.IsError || !strings.Contains(second.Text, "already submitted") {
		t.Fatalf("second submission = %+v, want a rejection", second)
	}
	if review := session.Review(); review == nil || review.Verdict != protocol.VerdictApprove {
		t.Fatalf("recorded review = %+v, want the first verdict to stand", review)
	}
}

func TestSubmitReviewHandlerRefusesANonReviewerSession(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	// Even the handler refuses a worker, so a registry mistake cannot let a
	// worker record a review.
	_, err := session.toolSubmitReview(context.Background(), Call{
		Name: ToolSubmitReview,
		Args: toolCallJSON(t, map[string]any{"verdict": "approve", "summary": "self approved"}),
	})
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("toolSubmitReview error = %v, want ErrPolicyDenied", err)
	}
	if session.Review() != nil {
		t.Fatal("a worker recorded a review")
	}
}
