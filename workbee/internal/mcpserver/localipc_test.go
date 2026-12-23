package mcpserver

import (
	"context"
	"strings"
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

func (c *localIPCSpecCapture) captured() []swarm.RunSpec {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]swarm.RunSpec(nil), c.specs...)
}

func TestBeeSpawnInheritsServerLocalIPC(t *testing.T) {
	inner := newTestBroker(t, &stubClient{answer: "ok"}, nil)
	capture := &localIPCSpecCapture{Broker: inner}
	_, client := startServer(t, capture, func(cfg *Config) {
		cfg.Defaults.LocalIPC = true
	})

	result := client.callTool(ToolBeeSpawn, map[string]any{
		"prompt":       "check local ipc",
		"worktreePath": t.TempDir(),
	})
	if result["isError"] == true {
		t.Fatalf("bee_spawn failed: %v", textOf(t, result))
	}
	specs := capture.captured()
	if len(specs) == 0 {
		t.Fatal("bee_spawn spawned no run")
	}
	if !specs[0].LocalIPC {
		t.Fatal("RunSpec.LocalIPC = false, want server Defaults.LocalIPC = true")
	}
}

func TestBeeSpawnCannotEnableLocalIPCThroughArguments(t *testing.T) {
	inner := newTestBroker(t, &stubClient{answer: "ok"}, nil)
	capture := &localIPCSpecCapture{Broker: inner}
	_, client := startServer(t, capture, nil)

	list := resultOf(t, client.call(MethodToolsList, nil))
	spawn := toolByName(t, list, ToolBeeSpawn)
	schema, ok := spawn["inputSchema"].(map[string]any)
	if !ok {
		t.Fatalf("bee_spawn inputSchema = %v, want an object", spawn["inputSchema"])
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("bee_spawn properties = %v, want an object", schema["properties"])
	}
	for name := range properties {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "localipc") || strings.Contains(lower, "local_ipc") || strings.Contains(lower, "local-ipc") {
			t.Fatalf("bee_spawn schema exposes forbidden local IPC argument %q", name)
		}
	}

	response := client.call(MethodToolsCall, map[string]any{
		"name": ToolBeeSpawn,
		"arguments": map[string]any{
			"prompt":       "must not enable local ipc",
			"worktreePath": t.TempDir(),
			"localIPC":     true,
		},
	})
	rpcErr := errorOf(t, response)
	if code := errorCode(t, rpcErr); code != codeInvalidParams {
		t.Fatalf("bee_spawn unknown localIPC argument error code = %d, want %d (%v)", code, codeInvalidParams, rpcErr)
	}
	if message, _ := rpcErr["message"].(string); !strings.Contains(message, "localIPC") {
		t.Fatalf("bee_spawn unknown argument error message = %q, want it to name localIPC", message)
	}
	if specs := capture.captured(); len(specs) != 0 {
		t.Fatalf("bee_spawn spawned %d runs despite the rejected argument", len(specs))
	}
}
