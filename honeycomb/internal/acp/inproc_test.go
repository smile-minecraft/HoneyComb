package acp

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// countingStream records that the client closed the stream it was handed.
type countingStream struct {
	io.ReadWriteCloser
	closes atomic.Int32
}

func (s *countingStream) Close() error {
	s.closes.Add(1)
	return s.ReadWriteCloser.Close()
}

// TestStartUsesInProcessStarterWithoutASubprocess drives a whole session over
// the stream of a starter for a provider whose command does not exist: nothing
// is executed, and the stream is closed with the client.
func TestStartUsesInProcessStarterWithoutASubprocess(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                     "inproc",
		DisplayName:            "In Process",
		Command:                "honeycomb-provider-that-does-not-exist",
		SupportsSessionLoad:    true,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: true,
	}
	workingDir := t.TempDir()
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: workingDir}
	var calls int
	var seenCaps ProviderCapabilities
	var seenProfile AgentProfile
	var stream *countingStream
	starter := func(_ context.Context, gotCaps ProviderCapabilities, gotProfile AgentProfile) (io.ReadWriteCloser, error) {
		calls++
		seenCaps, seenProfile = gotCaps, gotProfile
		stream = &countingStream{ReadWriteCloser: startPipeAgent(t, mockConfig{})}
		return stream, nil
	}
	collector := newEventCollector()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client, err := Start(ctx, caps, profile,
		WithInProcessStarter(caps.ID, starter),
		WithTempRoot(t.TempDir()),
		WithEventHandler(collector.handle),
	)
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if calls != 1 {
		t.Fatalf("the starter ran %d times, want once", calls)
	}
	if seenCaps.ID != caps.ID || seenProfile.ProviderID != caps.ID || seenProfile.WorkingDir != workingDir {
		t.Fatalf("the starter saw caps %+v and profile %+v", seenCaps, seenProfile)
	}

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	result, err := client.Prompt(ctx, sessionID, "hello")
	if err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if result.StopReason != "end_turn" {
		t.Fatalf("StopReason = %q, want end_turn", result.StopReason)
	}
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return strings.Contains(event.Text, "done: hello")
	})

	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if stream == nil || stream.closes.Load() == 0 {
		t.Fatal("Close() left the in-process stream open")
	}
}

// TestStartInProcessClosesTheStreamWhenContextEnds pins that a cancelled host
// context ends the provider of an in-process session, as it kills a subprocess.
func TestStartInProcessClosesTheStreamWhenContextEnds(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                 "inproc-ctx",
		DisplayName:        "In Process Context",
		Command:            "honeycomb-provider-that-does-not-exist",
		SupportsDynamicMCP: true,
	}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	var stream *countingStream
	starter := func(_ context.Context, _ ProviderCapabilities, _ AgentProfile) (io.ReadWriteCloser, error) {
		stream = &countingStream{ReadWriteCloser: startPipeAgent(t, mockConfig{})}
		return stream, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	client, err := Start(ctx, caps, profile,
		WithInProcessStarter(caps.ID, starter),
		WithTempRoot(t.TempDir()),
		WithEventHandler(func(protocol.AgentStreamEvent) {}),
	)
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	cancel()
	select {
	case <-client.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not end when its context was cancelled")
	}
	if stream == nil || stream.closes.Load() == 0 {
		t.Fatal("cancelling the context left the in-process stream open")
	}
}

// TestInProcessStarterIsBoundToItsProvider keeps the subprocess path for every
// provider that has no starter of its own.
func TestInProcessStarterIsBoundToItsProvider(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                 "inproc-bound",
		DisplayName:        "In Process Bound",
		Command:            "honeycomb-provider-that-does-not-exist",
		SupportsDynamicMCP: true,
	}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	called := false
	starter := func(_ context.Context, _ ProviderCapabilities, _ AgentProfile) (io.ReadWriteCloser, error) {
		called = true
		return &countingStream{ReadWriteCloser: startPipeAgent(t, mockConfig{})}, nil
	}
	_, err := Start(t.Context(), caps, profile,
		WithInProcessStarter("another-provider", starter),
		WithTempRoot(t.TempDir()),
	)
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("Start() error = %v, want a transport error from the missing command", err)
	}
	if called {
		t.Fatal("Start() used the starter of another provider")
	}
}

// TestInProcessStarterFailureIsATransportError reports a starter that opens no
// stream the way a provider process that fails to start is reported.
func TestInProcessStarterFailureIsATransportError(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                 "inproc-fail",
		DisplayName:        "In Process Fail",
		Command:            "honeycomb-provider-that-does-not-exist",
		SupportsDynamicMCP: true,
	}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	starter := func(_ context.Context, _ ProviderCapabilities, _ AgentProfile) (io.ReadWriteCloser, error) {
		return nil, errors.New("no stream today")
	}
	_, err := Start(t.Context(), caps, profile,
		WithInProcessStarter(caps.ID, starter),
		WithTempRoot(t.TempDir()),
	)
	if !errors.Is(err, ErrTransport) || !strings.Contains(err.Error(), "no stream today") {
		t.Fatalf("Start() error = %v, want a transport error naming the starter failure", err)
	}
}
