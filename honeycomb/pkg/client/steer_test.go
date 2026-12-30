package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// steerTestAnswer is the answer a stand-in daemon gives when a test does not
// seed another one: the message was accepted and waits for the next turn.
func steerTestAnswer() protocol.SteerResult {
	return protocol.SteerResult{
		SessionID:  "sess-1",
		Mode:       protocol.SteerDeliveryQueued,
		Accepted:   true,
		AcceptedAt: testTime,
	}
}

// TestSessionSteerContractConstants pins the wire string of the steering method
// and the group it adds to the remote allow-list, so a rename fails here
// instead of on a phone.
func TestSessionSteerContractConstants(t *testing.T) {
	if MethodSessionSteer != "session.steer" {
		t.Errorf("MethodSessionSteer = %q, want %q", MethodSessionSteer, "session.steer")
	}
	group := SteerPairedDeviceMethods()
	if len(group) != 1 || group[0] != MethodSessionSteer {
		t.Errorf("SteerPairedDeviceMethods() = %v, want [%s]", group, MethodSessionSteer)
	}
}

// TestSteerSessionSendsTheNormalizedRequest proves what the SDK puts on the
// wire: the identifiers are trimmed, an omitted delivery mode resolves to the
// default and the text of the user is carried exactly as written.
func TestSteerSessionSendsTheNormalizedRequest(t *testing.T) {
	ts := newTestServer(t)
	seen := make(chan json.RawMessage, 1)
	if err := ts.server.RegisterMethod(MethodSessionSteer, func(_ context.Context, params json.RawMessage) (any, error) {
		seen <- params
		return steerTestAnswer(), nil
	}); err != nil {
		t.Fatalf("RegisterMethod(session.steer) error = %v", err)
	}
	api := newLoopbackClient(t, ts.server.Handler())

	const text = "  skip the migration and keep the tests green  "
	answer, err := api.SteerSession(context.Background(), protocol.SteerRequest{
		SessionID: "  sess-1  ",
		Text:      text,
	})
	if err != nil {
		t.Fatalf("SteerSession() error = %v", err)
	}
	if answer.SessionID != "sess-1" || !answer.Accepted || answer.Mode != protocol.SteerDeliveryQueued {
		t.Errorf("SteerSession() = %+v, want an accepted queued answer for sess-1", answer)
	}
	if !answer.AcceptedAt.Equal(testTime) {
		t.Errorf("acceptedAt = %v, want %v", answer.AcceptedAt, testTime)
	}

	var sent protocol.SteerRequest
	if err := json.Unmarshal(<-seen, &sent); err != nil {
		t.Fatalf("decode the steering params error = %v", err)
	}
	if sent.SessionID != "sess-1" {
		t.Errorf("sessionId = %q, want the trimmed sess-1", sent.SessionID)
	}
	if sent.Mode != protocol.SteerDeliveryQueued {
		t.Errorf("mode = %q, want the default %q", sent.Mode, protocol.SteerDeliveryQueued)
	}
	if sent.RunID != "" {
		t.Errorf("runId = %q, want none for a queued delivery", sent.RunID)
	}
	if sent.Text != text {
		t.Errorf("text = %q, want the message exactly as written %q", sent.Text, text)
	}
}

// TestSteerSessionCarriesAnInterruptAndResumeRequest proves the mode that acts
// on a running turn reaches the daemon together with the run it addresses, and
// that the daemon answer reports the interruption.
func TestSteerSessionCarriesAnInterruptAndResumeRequest(t *testing.T) {
	ts := newTestServer(t)
	seen := make(chan json.RawMessage, 1)
	if err := ts.server.RegisterMethod(MethodSessionSteer, func(_ context.Context, params json.RawMessage) (any, error) {
		seen <- params
		return protocol.SteerResult{
			SessionID:   "sess-1",
			RunID:       "run-7",
			Mode:        protocol.SteerDeliveryInterruptAndResume,
			Accepted:    true,
			Interrupted: true,
			Reason:      "the running turn was cancelled for the new instruction",
			AcceptedAt:  testTime,
		}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(session.steer) error = %v", err)
	}
	api := newLoopbackClient(t, ts.server.Handler())

	answer, err := api.SteerSession(context.Background(), protocol.SteerRequest{
		SessionID: "sess-1",
		RunID:     " run-7 ",
		Text:      "stop and start over with the smaller change",
		Mode:      protocol.SteerDeliveryInterruptAndResume,
	})
	if err != nil {
		t.Fatalf("SteerSession() error = %v", err)
	}
	if !answer.Interrupted || answer.Mode != protocol.SteerDeliveryInterruptAndResume || answer.RunID != "run-7" {
		t.Errorf("SteerSession() = %+v, want an accepted interrupt of run-7", answer)
	}

	var sent protocol.SteerRequest
	if err := json.Unmarshal(<-seen, &sent); err != nil {
		t.Fatalf("decode the steering params error = %v", err)
	}
	if sent.RunID != "run-7" {
		t.Errorf("runId = %q, want the trimmed run-7", sent.RunID)
	}
	if sent.Mode != protocol.SteerDeliveryInterruptAndResume {
		t.Errorf("mode = %q, want %q", sent.Mode, protocol.SteerDeliveryInterruptAndResume)
	}
}

// TestSteerSessionRefusesAnInvalidRequestBeforeItLeavesTheClient proves the SDK
// validates the steering request itself, so a message the daemon would refuse
// never reaches it.
func TestSteerSessionRefusesAnInvalidRequestBeforeItLeavesTheClient(t *testing.T) {
	ts := newTestServer(t)
	var calls atomic.Int64
	if err := ts.server.RegisterMethod(MethodSessionSteer, func(_ context.Context, _ json.RawMessage) (any, error) {
		calls.Add(1)
		return steerTestAnswer(), nil
	}); err != nil {
		t.Fatalf("RegisterMethod(session.steer) error = %v", err)
	}
	api := newLoopbackClient(t, ts.server.Handler())

	cases := []struct {
		name string
		req  protocol.SteerRequest
	}{
		{"without a session", protocol.SteerRequest{Text: "keep going"}},
		{"without text", protocol.SteerRequest{SessionID: "sess-1"}},
		{"with text over the ceiling", protocol.SteerRequest{
			SessionID: "sess-1",
			Text:      strings.Repeat("a", protocol.MaxSteerTextBytes+1),
		}},
		{"interrupting without a run", protocol.SteerRequest{
			SessionID: "sess-1",
			Text:      "start over",
			Mode:      protocol.SteerDeliveryInterruptAndResume,
		}},
		{"with an unknown mode", protocol.SteerRequest{
			SessionID: "sess-1",
			Text:      "keep going",
			Mode:      protocol.SteerDeliveryMode("whenever"),
		}},
	}
	for _, tc := range cases {
		if _, err := api.SteerSession(context.Background(), tc.req); err == nil {
			t.Errorf("SteerSession(%s) = nil error, want a validation error", tc.name)
		} else if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("SteerSession(%s) error = %v, want ErrInvalidConfig", tc.name, err)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the daemon was called %d times, want none", got)
	}
}

// TestSteerSessionReportsADaemonRefusal proves an answer that refuses the
// message reaches the caller as an answer rather than as an error: the refusal
// explains itself in Reason.
func TestSteerSessionReportsADaemonRefusal(t *testing.T) {
	ts := newTestServer(t)
	if err := ts.server.RegisterMethod(MethodSessionSteer, func(_ context.Context, _ json.RawMessage) (any, error) {
		return protocol.SteerResult{
			SessionID:  "sess-1",
			Mode:       protocol.SteerDeliveryInFlight,
			RunID:      "run-7",
			Accepted:   false,
			Reason:     "the agent of this session does not accept mid-flight steering",
			AcceptedAt: testTime,
		}, nil
	}); err != nil {
		t.Fatalf("RegisterMethod(session.steer) error = %v", err)
	}
	api := newLoopbackClient(t, ts.server.Handler())

	answer, err := api.SteerSession(context.Background(), protocol.SteerRequest{
		SessionID: "sess-1",
		RunID:     "run-7",
		Text:      "keep going",
		Mode:      protocol.SteerDeliveryInFlight,
	})
	if err != nil {
		t.Fatalf("SteerSession() error = %v, want the refusal as an answer", err)
	}
	if answer.Accepted || answer.Reason == "" {
		t.Errorf("SteerSession() = %+v, want a refusal that explains itself", answer)
	}
}
