package protocol

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// validSteerRequest is the in-flight request every steering test starts from.
func validSteerRequest() SteerRequest {
	return SteerRequest{
		SessionID: "sess_01",
		RunID:     "run_01",
		Text:      "cover the merge train batch boundary first",
		Mode:      SteerDeliveryInFlight,
	}
}

func TestSteerDeliveryMode(t *testing.T) {
	t.Run("accessors", func(t *testing.T) {
		assertEnumAccessors(t, steerDeliveryModes, SteerDeliveryModeValues,
			SteerDeliveryMode.IsValid, SteerDeliveryMode.Validate)
	})

	t.Run("frozen spellings", func(t *testing.T) {
		want := []SteerDeliveryMode{
			SteerDeliveryInFlight, SteerDeliveryQueued, SteerDeliveryInterruptAndResume,
		}
		if got := SteerDeliveryModeValues(); !reflect.DeepEqual(got, want) {
			t.Fatalf("SteerDeliveryModeValues() = %v, want %v", got, want)
		}
		spellings := []struct {
			mode SteerDeliveryMode
			want string
		}{
			{SteerDeliveryInFlight, "in_flight"},
			{SteerDeliveryQueued, "queued"},
			{SteerDeliveryInterruptAndResume, "interrupt_and_resume"},
		}
		for _, tc := range spellings {
			if string(tc.mode) != tc.want {
				t.Errorf("mode spelling = %q, want %q", string(tc.mode), tc.want)
			}
		}
	})

	t.Run("modes that act on a running run", func(t *testing.T) {
		cases := []struct {
			mode SteerDeliveryMode
			want bool
		}{
			{mode: SteerDeliveryInFlight, want: true},
			{mode: SteerDeliveryQueued, want: false},
			{mode: SteerDeliveryInterruptAndResume, want: true},
		}
		for _, tc := range cases {
			if got := tc.mode.RequiresRunningRun(); got != tc.want {
				t.Errorf("%q.RequiresRunningRun() = %v, want %v", tc.mode, got, tc.want)
			}
		}
	})

	t.Run("default mode", func(t *testing.T) {
		if DefaultSteerDeliveryMode != SteerDeliveryQueued {
			t.Fatalf("DefaultSteerDeliveryMode = %q, want %q",
				DefaultSteerDeliveryMode, SteerDeliveryQueued)
		}
		if !DefaultSteerDeliveryMode.IsValid() {
			t.Fatal("DefaultSteerDeliveryMode must be a defined mode")
		}
	})
}

func TestSteerRequestValidate(t *testing.T) {
	t.Run("valid requests", func(t *testing.T) {
		cases := []struct {
			name    string
			request SteerRequest
		}{
			{name: "in flight", request: validSteerRequest()},
			{name: "queued without a run", request: SteerRequest{
				SessionID: "sess_01",
				Text:      "next, add the snapshot test",
				Mode:      SteerDeliveryQueued,
			}},
			{name: "interrupt and resume", request: SteerRequest{
				SessionID: "sess_01",
				RunID:     "run_02",
				Text:      "stop and rebase onto main instead",
				Mode:      SteerDeliveryInterruptAndResume,
			}},
			{name: "omitted mode resolves to the default", request: SteerRequest{
				SessionID: "sess_01",
				Text:      "take your time",
			}},
			{name: "padded identifiers are trimmed", request: SteerRequest{
				SessionID: " sess_01 ",
				RunID:     "\trun_01\n",
				Text:      "in flight",
				Mode:      SteerDeliveryInFlight,
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				requireValid(t, tc.request.Validate())
			})
		}
	})

	t.Run("text at the size ceiling is accepted", func(t *testing.T) {
		request := SteerRequest{
			SessionID: "sess_01",
			Text:      strings.Repeat("a", MaxSteerTextBytes),
			Mode:      SteerDeliveryQueued,
		}
		requireValid(t, request.Validate())
	})

	t.Run("invalid requests", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*SteerRequest)
			field  string
		}{
			{name: "missing session", mutate: func(r *SteerRequest) { r.SessionID = "" }, field: "sessionId"},
			{name: "whitespace session", mutate: func(r *SteerRequest) { r.SessionID = "  " }, field: "sessionId"},
			{name: "missing text", mutate: func(r *SteerRequest) { r.Text = "" }, field: "text"},
			{name: "whitespace text", mutate: func(r *SteerRequest) { r.Text = " \n\t " }, field: "text"},
			{name: "text that is not utf-8", mutate: func(r *SteerRequest) { r.Text = "steer \xff now" }, field: "text"},
			{name: "oversized text", mutate: func(r *SteerRequest) {
				r.Text = strings.Repeat("a", MaxSteerTextBytes+1)
			}, field: "text"},
			{name: "unknown mode", mutate: func(r *SteerRequest) {
				r.Mode = SteerDeliveryMode("inline")
			}, field: "mode"},
			{name: "mode with the wrong case", mutate: func(r *SteerRequest) {
				r.Mode = SteerDeliveryMode("IN_FLIGHT")
			}, field: "mode"},
			{name: "in flight without a run", mutate: func(r *SteerRequest) { r.RunID = "" }, field: "runId"},
			{name: "in flight with a whitespace run", mutate: func(r *SteerRequest) { r.RunID = "   " }, field: "runId"},
			{name: "interrupt and resume without a run", mutate: func(r *SteerRequest) {
				r.Mode = SteerDeliveryInterruptAndResume
				r.RunID = ""
			}, field: "runId"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				request := validSteerRequest()
				tc.mutate(&request)
				requireFieldViolation(t, request.Validate(), tc.field)
			})
		}
	})
}

func TestSteerRequestNormalize(t *testing.T) {
	t.Run("fills the default mode and trims identifiers", func(t *testing.T) {
		request := SteerRequest{
			SessionID: "  sess_01 ",
			RunID:     "\trun_01\n",
			Text:      "  keep my spacing  ",
		}
		normalized := request.Normalize()
		if normalized.SessionID != "sess_01" || normalized.RunID != "run_01" {
			t.Fatalf("Normalize() identifiers = %q, %q, want %q, %q",
				normalized.SessionID, normalized.RunID, "sess_01", "run_01")
		}
		if normalized.Mode != DefaultSteerDeliveryMode {
			t.Fatalf("Normalize().Mode = %q, want %q", normalized.Mode, DefaultSteerDeliveryMode)
		}
		if normalized.Text != request.Text {
			t.Fatalf("Normalize() must keep the text as written, got %q", normalized.Text)
		}
		if request.Mode != "" || request.SessionID != "  sess_01 " {
			t.Fatal("Normalize() must not mutate the receiver")
		}
	})

	t.Run("keeps an explicit mode", func(t *testing.T) {
		request := validSteerRequest()
		if got := request.Normalize().Mode; got != SteerDeliveryInFlight {
			t.Fatalf("Normalize().Mode = %q, want %q", got, SteerDeliveryInFlight)
		}
	})

	t.Run("keeps an unknown mode for validation", func(t *testing.T) {
		request := validSteerRequest()
		request.Mode = SteerDeliveryMode("inline")
		if got := request.Normalize().Mode; got != SteerDeliveryMode("inline") {
			t.Fatalf("Normalize().Mode = %q, want the unknown mode untouched", got)
		}
		requireFieldViolation(t, request.Validate(), "mode")
	})
}

func TestSteerRequestJSONRoundTrip(t *testing.T) {
	t.Run("round trip keeps every field", func(t *testing.T) {
		request := SteerRequest{
			SessionID: "sess_01",
			RunID:     "run_01",
			Text:      "line one\nline two",
			Mode:      SteerDeliveryInterruptAndResume,
		}
		out := assertJSONRoundTrip(t, request)
		if !reflect.DeepEqual(out, request) {
			t.Fatalf("round trip = %+v, want %+v", out, request)
		}
		requireJSONKeys(t, request, "sessionId", "runId", "text", "mode")
	})

	t.Run("queued request omits the run id", func(t *testing.T) {
		request := SteerRequest{
			SessionID: "sess_01",
			Text:      "next, add the snapshot test",
			Mode:      SteerDeliveryQueued,
		}
		out := assertJSONRoundTrip(t, request)
		if !reflect.DeepEqual(out, request) {
			t.Fatalf("round trip = %+v, want %+v", out, request)
		}
		requireJSONKeys(t, request, "sessionId", "text", "mode")
	})

	t.Run("wire names decode into the contract", func(t *testing.T) {
		var decoded SteerRequest
		data := `{"sessionId":"sess_01","runId":"run_01","text":"steer now","mode":"in_flight"}`
		if err := unmarshalJSON(t, data, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		want := SteerRequest{
			SessionID: "sess_01",
			RunID:     "run_01",
			Text:      "steer now",
			Mode:      SteerDeliveryInFlight,
		}
		if !reflect.DeepEqual(decoded, want) {
			t.Fatalf("decoded = %+v, want %+v", decoded, want)
		}
		requireValid(t, decoded.Validate())
	})
}

func TestSteerResultValidate(t *testing.T) {
	t.Run("valid results", func(t *testing.T) {
		cases := []struct {
			name   string
			result SteerResult
		}{
			{name: "accepted in flight", result: SteerResult{
				SessionID:  "sess_01",
				RunID:      "run_01",
				Mode:       SteerDeliveryInFlight,
				Accepted:   true,
				AcceptedAt: refTime(),
			}},
			{name: "accepted and interrupted", result: SteerResult{
				SessionID:   "sess_01",
				RunID:       "run_01",
				Mode:        SteerDeliveryInterruptAndResume,
				Accepted:    true,
				Interrupted: true,
				Reason:      "resumed with the new instruction",
				AcceptedAt:  refTime(),
			}},
			{name: "accepted queued without a run", result: SteerResult{
				SessionID:  "sess_01",
				Mode:       SteerDeliveryQueued,
				Accepted:   true,
				AcceptedAt: refTime(),
			}},
			{name: "rejected with a reason", result: SteerResult{
				SessionID:  "sess_01",
				Mode:       SteerDeliveryInFlight,
				Accepted:   false,
				Reason:     "the run already finished",
				AcceptedAt: refTime(),
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				requireValid(t, tc.result.Validate())
			})
		}
	})

	t.Run("invalid results", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*SteerResult)
			field  string
		}{
			{name: "missing session", mutate: func(r *SteerResult) { r.SessionID = "" }, field: "sessionId"},
			{name: "missing mode", mutate: func(r *SteerResult) { r.Mode = "" }, field: "mode"},
			{name: "unknown mode", mutate: func(r *SteerResult) {
				r.Mode = SteerDeliveryMode("inline")
			}, field: "mode"},
			{name: "missing decision time", mutate: func(r *SteerResult) { r.AcceptedAt = time.Time{} }, field: "acceptedAt"},
			{name: "interrupted without the interrupt mode", mutate: func(r *SteerResult) {
				r.Mode = SteerDeliveryQueued
				r.Interrupted = true
			}, field: "interrupted"},
			{name: "rejected without a reason", mutate: func(r *SteerResult) {
				r.Accepted = false
				r.Reason = " "
			}, field: "reason"},
			{name: "accepted in flight without a run", mutate: func(r *SteerResult) { r.RunID = "" }, field: "runId"},
			{name: "accepted interrupt without a run", mutate: func(r *SteerResult) {
				r.Mode = SteerDeliveryInterruptAndResume
				r.Interrupted = true
				r.RunID = ""
			}, field: "runId"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				result := SteerResult{
					SessionID:  "sess_01",
					RunID:      "run_01",
					Mode:       SteerDeliveryInFlight,
					Accepted:   true,
					AcceptedAt: refTime(),
				}
				tc.mutate(&result)
				requireFieldViolation(t, result.Validate(), tc.field)
			})
		}
	})
}

func TestSteerResultJSONRoundTrip(t *testing.T) {
	t.Run("round trip keeps every field", func(t *testing.T) {
		result := SteerResult{
			SessionID:   "sess_01",
			RunID:       "run_01",
			Mode:        SteerDeliveryInterruptAndResume,
			Accepted:    true,
			Interrupted: true,
			Reason:      "resumed with the new instruction",
			AcceptedAt:  refTime(),
		}
		out := assertJSONRoundTrip(t, result)
		if !reflect.DeepEqual(out, result) {
			t.Fatalf("round trip = %+v, want %+v", out, result)
		}
		requireJSONKeys(t, result, "sessionId", "runId", "mode", "accepted", "interrupted", "reason", "acceptedAt")
	})

	t.Run("rejected result keeps its reason", func(t *testing.T) {
		result := SteerResult{
			SessionID:  "sess_01",
			Mode:       SteerDeliveryQueued,
			Accepted:   false,
			Reason:     "the session is closed",
			AcceptedAt: refTime(),
		}
		out := assertJSONRoundTrip(t, result)
		if !reflect.DeepEqual(out, result) {
			t.Fatalf("round trip = %+v, want %+v", out, result)
		}
		requireJSONKeys(t, result, "sessionId", "mode", "accepted", "reason", "acceptedAt")
	})
}
