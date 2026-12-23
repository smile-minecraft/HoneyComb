package acp

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClientCallFailureQuotesProviderStderr(t *testing.T) {
	tempRoot := t.TempDir()
	caps := ProviderCapabilities{
		ID:          "mock-fail-start",
		DisplayName: "Mock failing start",
		Command:     os.Args[0],
	}
	profile := AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		Env: map[string]string{
			mockServerEnv: "1",
			mockFailEnv:   "1",
		},
	}
	client, err := Start(t.Context(), caps, profile, WithTempRoot(tempRoot))
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	_, err = client.Initialize(ctx)
	if err == nil {
		t.Fatal("Initialize() succeeded against an agent that never started")
	}
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("Initialize() error = %v, want ErrTransport", err)
	}
	message := err.Error()
	if !strings.Contains(message, "missing credentials for provider") {
		t.Fatalf("error does not quote the provider stderr: %q", message)
	}
	if strings.ContainsAny(message, "\n\r\t") {
		t.Fatalf("error is not a single line: %q", message)
	}
	if !strings.Contains(message, "set MOCK_API_KEY") {
		t.Fatalf("error does not quote the stderr tail: %q", message)
	}
}

// TestACallAfterTheProviderDiedQuotesItsStderr covers the write that finds the
// provider gone, which is a race when the provider dies while it starts.
func TestACallAfterTheProviderDiedQuotesItsStderr(t *testing.T) {
	caps := ProviderCapabilities{ID: "mock-dead", DisplayName: "Mock dead", Command: os.Args[0]}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir(), Env: map[string]string{mockServerEnv: "1", mockFailEnv: "1"}}
	client, err := Start(t.Context(), caps, profile, WithTempRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	select {
	case <-client.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the provider did not end")
	}
	if _, err := client.Initialize(t.Context()); !errors.Is(err, ErrTransport) || !strings.Contains(err.Error(), "set MOCK_API_KEY") {
		t.Errorf("Initialize() error = %v, want ErrTransport with the provider stderr", err)
	}
}
