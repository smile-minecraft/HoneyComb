package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// testProgressCheckpoint returns a checkpoint that validates as it stands.
func testProgressCheckpoint() ProgressCheckpoint {
	return ProgressCheckpoint{
		ID:         "disp_1#3",
		DispatchID: "disp_1",
		WorkID:     "work_1",
		Sequence:   3,
		Phase:      OrchestrationPhaseVerifying,
		Percent:    45,
		Activity:   "go test ./pkg/protocol/...",
		At:         refTime(),
	}
}

func TestProgressCheckpointValidate(t *testing.T) {
	t.Run("a checkpoint validates", func(t *testing.T) {
		requireValid(t, testProgressCheckpoint().Validate())
	})

	t.Run("the identity, dispatch and activity are required", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.ID = ""
		requireFieldViolation(t, checkpoint.Validate(), "id")

		checkpoint = testProgressCheckpoint()
		checkpoint.DispatchID = ""
		requireFieldViolation(t, checkpoint.Validate(), "dispatchId")

		checkpoint = testProgressCheckpoint()
		checkpoint.Activity = "  "
		requireFieldViolation(t, checkpoint.Validate(), "activity")
	})

	t.Run("the sequence starts at one", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Sequence = 0
		requireFieldViolation(t, checkpoint.Validate(), "sequence")
	})

	t.Run("the percentage stays between zero and a hundred", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Percent = 101
		requireFieldViolation(t, checkpoint.Validate(), "percent")
		checkpoint.Percent = -1
		requireFieldViolation(t, checkpoint.Validate(), "percent")
	})

	t.Run("the activity is one line", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Activity = "wrote the parser\nnow writing tests"
		ve := requireFieldViolation(t, checkpoint.Validate(), "activity")
		if !strings.Contains(ve.Fields[0].Message, "single line") {
			t.Fatalf("message = %q", ve.Fields[0].Message)
		}
		checkpoint.Activity = "ran a command with a \x07 bell"
		requireFieldViolation(t, checkpoint.Validate(), "activity")
	})

	t.Run("the activity is bounded", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Activity = strings.Repeat("a", MaxProgressActivityChars+1)
		requireFieldViolation(t, checkpoint.Validate(), "activity")
		// A bounded activity measured in runes, not bytes, so a Japanese line is
		// not rejected for being three times longer in bytes.
		checkpoint.Activity = strings.Repeat("検", MaxProgressActivityChars)
		requireValid(t, checkpoint.Validate())
	})

	t.Run("the phase has to be a real phase", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Phase = "planning"
		requireFieldViolation(t, checkpoint.Validate(), "phase")
	})

	t.Run("the time is required", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.At = zeroRefTime()
		requireFieldViolation(t, checkpoint.Validate(), "at")
	})
}

func TestProgressCheckpointLine(t *testing.T) {
	t.Run("the line names the dispatch, sequence, percentage, phase and activity", func(t *testing.T) {
		line := testProgressCheckpoint().Line()
		want := "disp_1 #3 45% verifying: go test ./pkg/protocol/..."
		if line != want {
			t.Fatalf("Line() = %q, want %q", line, want)
		}
	})

	t.Run("an activity with repeated spaces renders as one line", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Activity = "  go   test   ./...  "
		if got := checkpoint.Line(); got != "disp_1 #3 45% verifying: go test ./..." {
			t.Fatalf("Line() = %q", got)
		}
	})

	t.Run("a checkpoint without a phase renders two parts", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Phase = ""
		if got := checkpoint.Line(); got != "disp_1 #3 45%: go test ./pkg/protocol/..." {
			t.Fatalf("Line() = %q", got)
		}
	})

	t.Run("a checkpoint without an activity renders three parts", func(t *testing.T) {
		checkpoint := testProgressCheckpoint()
		checkpoint.Activity = ""
		if got := checkpoint.Line(); got != "disp_1 #3 45% verifying" {
			t.Fatalf("Line() = %q", got)
		}
	})
}

func TestNextProgressCheckpoint(t *testing.T) {
	at := refTime().Add(time.Minute)

	t.Run("the first checkpoint starts at one", func(t *testing.T) {
		next := NextProgressCheckpoint(nil, " disp_1 ", " work_1 ", at)
		if next.Sequence != 1 || next.ID != "disp_1#1" || next.DispatchID != "disp_1" || next.WorkID != "work_1" {
			t.Fatalf("unexpected checkpoint %+v", next)
		}
	})

	t.Run("the next checkpoint continues the sequence", func(t *testing.T) {
		first := testProgressCheckpoint()
		next := NextProgressCheckpoint(&first, "disp_1", "", at)
		if next.Sequence != first.Sequence+1 || next.ID != "disp_1#4" {
			t.Fatalf("unexpected checkpoint %+v", next)
		}
		if next.WorkID != first.WorkID {
			t.Fatalf("the work item should carry over, got %q", next.WorkID)
		}
	})

	t.Run("the caller still fills the content and validates", func(t *testing.T) {
		first := testProgressCheckpoint()
		next := NextProgressCheckpoint(&first, "disp_1", "work_1", at)
		requireFieldViolation(t, next.Validate(), "phase")
		next.Phase = OrchestrationPhaseReviewing
		next.Percent = 70
		next.Activity = "reviewing the diff"
		requireValid(t, next.Validate())
	})

	t.Run("the first checkpoint validates once its content is set", func(t *testing.T) {
		next := NextProgressCheckpoint(nil, "disp_1", "work_1", at)
		next.Phase = OrchestrationPhaseWorking
		next.Percent = 5
		next.Activity = "reading the failing test"
		requireValid(t, next.Validate())
	})
}

func TestProgressCheckpointJSONIsOneLine(t *testing.T) {
	checkpoint := testProgressCheckpoint()
	out := assertJSONRoundTrip(t, checkpoint)
	requireValid(t, out.Validate())
	if out.Line() != checkpoint.Line() {
		t.Fatalf("round trip changed the line: %q", out.Line())
	}

	raw, err := json.Marshal(checkpoint)
	requireValid(t, err)
	if strings.Contains(string(raw), "\n") {
		t.Fatalf("a checkpoint must serialize to one line: %s", raw)
	}
}
