package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// startSurfaceGateway serves the dispatch report handlers on a loopback
// gateway, so the CLI drives the real SDK client without a daemon process.
func startSurfaceGateway(t *testing.T, handlers map[string]gateway.RPCHandlerFunc) string {
	t.Helper()
	server, err := gateway.NewServer(gateway.ServerConfig{
		Events:     gateway.NewMemoryEventSource(),
		Pairing:    gateway.NewPairingManager(),
		ReadModels: gateway.NewReadModelStore(),
	})
	if err != nil {
		t.Fatalf("gateway.NewServer() error = %v", err)
	}
	for name, handler := range handlers {
		if err := server.RegisterMethod(name, handler); err != nil {
			t.Fatalf("RegisterMethod(%s) error = %v", name, err)
		}
	}
	listener, err := gateway.ListenLocal(gateway.ListenConfig{Addr: gateway.DefaultListenAddr})
	if err != nil {
		t.Fatalf("gateway.ListenLocal() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String()
}

func TestCheckpointCommandPostsOneLineAndPrintsIt(t *testing.T) {
	var posted client.ProgressCheckpointRequest
	address := startSurfaceGateway(t, map[string]gateway.RPCHandlerFunc{
		client.MethodDispatchProgress: func(_ context.Context, params json.RawMessage) (any, error) {
			if err := json.Unmarshal(params, &posted); err != nil {
				return nil, err
			}
			checkpoint := protocol.ProgressCheckpoint{
				ID:         posted.DispatchID + "#1",
				DispatchID: posted.DispatchID,
				WorkID:     posted.WorkID,
				Sequence:   1,
				Phase:      posted.Phase,
				Percent:    posted.Percent,
				Activity:   posted.Activity,
				At:         timeFixture,
			}
			if err := checkpoint.Validate(); err != nil {
				return nil, err
			}
			return checkpoint, nil
		},
	})
	c, stdout, stderr := newResourceCLI(t, address)
	code := c.runCheckpointCommand([]string{
		"--dispatch", "dispatch-1",
		"--work", "work-1",
		"--phase", "verifying",
		"--percent", "40",
		"--socket", "checkpoint-test.sock",
		"running the checks",
	})
	if code != exitOK {
		t.Fatalf("checkpoint = %d, want 0: %s", code, stderr.String())
	}
	if posted.DispatchID != "dispatch-1" || posted.WorkID != "work-1" {
		t.Fatalf("posted request = %+v", posted)
	}
	if posted.Activity != "running the checks" || posted.Percent != 40 || posted.Phase != protocol.OrchestrationPhaseVerifying {
		t.Fatalf("posted request = %+v, want the one line of progress", posted)
	}
	line := stdout.String()
	if !strings.Contains(line, "dispatch-1") || !strings.Contains(line, "#1") || !strings.Contains(line, "40%") ||
		!strings.Contains(line, "verifying") || !strings.Contains(line, "running the checks") {
		t.Fatalf("checkpoint output = %q, want the stored line", line)
	}
	if strings.ContainsAny(strings.TrimSpace(line), "\n") {
		t.Fatalf("checkpoint output = %q, want one line", line)
	}
}

func TestCheckpointCommandNeedsDispatchAndActivity(t *testing.T) {
	c, _, _ := newResourceCLI(t, "unused")
	if code := c.runCheckpointCommand([]string{"--dispatch", "dispatch-1"}); code == exitOK {
		t.Fatal("checkpoint without activity must fail")
	}
	c, _, _ = newResourceCLI(t, "unused")
	if code := c.runCheckpointCommand([]string{"running the checks"}); code == exitOK {
		t.Fatal("checkpoint without a dispatch must fail")
	}
}

func TestPRWatchCommandOptsInAndReportsTheWatch(t *testing.T) {
	board := orchestrator.NewPRWatchBoard(nil, nil)
	address := startSurfaceGateway(t, map[string]gateway.RPCHandlerFunc{
		client.MethodPRWatchStart: func(_ context.Context, params json.RawMessage) (any, error) {
			var in client.PRWatchStartParams
			if err := json.Unmarshal(params, &in); err != nil {
				return nil, err
			}
			watch, err := board.OptIn(orchestrator.WatchRequest{
				SessionID: in.SessionID, Repo: in.Repo, Number: in.Number,
				HeadSHA: in.HeadSHA, PRURL: in.PRURL, OptIn: in.OptIn,
				Limits: orchestrator.WatchLimits{MaxPolls: in.MaxPolls, MaxTokens: in.MaxTokens},
			})
			if err != nil {
				return nil, err
			}
			return client.PRWatchView{
				ID: watch.ID, SessionID: watch.SessionID, Repo: watch.Repo, Number: watch.Number,
				State: watch.State, StopReason: watch.StopReason,
				MaxPolls: watch.Limits.MaxPolls, MaxTokens: watch.Limits.MaxTokens,
			}, nil
		},
		client.MethodPRWatchStatus: func(_ context.Context, _ json.RawMessage) (any, error) {
			return client.PRWatchList{Watches: []client.PRWatchView{{ID: "watch-1", Repo: "honeycomb/honeycomb", Number: 12, State: "watching"}}}, nil
		},
	})

	c, stdout, stderr := newResourceCLI(t, address)
	code := c.cmdPRWatch([]string{"12", "--session", "session-1", "--repo", "honeycomb/honeycomb", "--opt-in", "--socket", "watch-test.sock"})
	if code != exitOK {
		t.Fatalf("pr watch = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "honeycomb/honeycomb#12") || !strings.Contains(stdout.String(), "watching") {
		t.Fatalf("pr watch output = %q, want the watching pull request", stdout.String())
	}

	c, _, _ = newResourceCLI(t, address)
	if code := c.cmdPRWatch([]string{"12", "--session", "session-1", "--repo", "honeycomb/honeycomb"}); code == exitOK {
		t.Fatal("pr watch without --opt-in must fail")
	}

	c, stdout, stderr = newResourceCLI(t, address)
	if code := c.cmdPRWatch([]string{"status", "--socket", "watch-test.sock"}); code != exitOK {
		t.Fatalf("pr watch status = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "watch-1") {
		t.Fatalf("pr watch status output = %q, want the watch listed", stdout.String())
	}
}
