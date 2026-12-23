package acpserver

import (
	"context"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// localIPCSpecCapture wraps a broker and records the RunSpec of every Spawn.
type localIPCSpecCapture struct {
	swarm.Broker
	mu    sync.Mutex
	specs []swarm.RunSpec
}

func (c *localIPCSpecCapture) Spawn(ctx context.Context, spec swarm.RunSpec) (swarm.RunHandle, error) {
	c.mu.Lock()
	c.specs = append(c.specs, spec)
	c.mu.Unlock()
	return c.Broker.Spawn(ctx, spec)
}

func (c *localIPCSpecCapture) lastSpec(t *testing.T) swarm.RunSpec {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.specs) == 0 {
		t.Fatal("broker spawned no run")
	}
	return c.specs[len(c.specs)-1]
}

func TestRunDefaultsLocalIPCFlowsToRunSpec(t *testing.T) {
	inner := newTestBroker(t, &stubClient{answer: "ok"})
	capture := &localIPCSpecCapture{Broker: inner}
	_, client := startServer(t, capture, func(cfg *Config) {
		cfg.Defaults.LocalIPC = true
	})

	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})
	response := client.response(client.promptCall(sessionID, "say ok"))
	if _, ok := response["error"]; ok {
		t.Fatalf("prompt returned error: %v", response)
	}
	if spec := capture.lastSpec(t); !spec.LocalIPC {
		t.Fatal("RunSpec.LocalIPC = false, want Defaults.LocalIPC = true")
	}
}

func TestSessionRequestCannotEnableLocalIPC(t *testing.T) {
	inner := newTestBroker(t, &stubClient{answer: "ok"})
	capture := &localIPCSpecCapture{Broker: inner}
	_, client := startServer(t, capture, nil)

	sessionID := client.mustStartSession(map[string]any{
		"cwd":       t.TempDir(),
		"localIPC":  true,
		"localIpc":  true,
		"local-ipc": true,
	})
	response := client.response(client.promptCall(sessionID, "say ok"))
	if _, ok := response["error"]; ok {
		t.Fatalf("prompt returned error: %v", response)
	}
	if spec := capture.lastSpec(t); spec.LocalIPC {
		t.Fatal("RunSpec.LocalIPC = true, want false: session requests must not enable local IPC")
	}
}
