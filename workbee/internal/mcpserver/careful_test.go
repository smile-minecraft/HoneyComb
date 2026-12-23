package mcpserver

import "testing"

func TestBeeSpawnTakesCarefulMode(t *testing.T) {
	for name, testCase := range map[string]struct {
		argument any
		server   bool
		want     bool
	}{
		"left out":        {nil, false, false},
		"asked for":       {true, false, true},
		"server default":  {nil, true, true},
		"default stays":   {false, true, true},
		"explicitly none": {false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			capture := &localIPCSpecCapture{Broker: newTestBroker(t, &stubClient{answer: "ok"}, nil)}
			_, client := startServer(t, capture, func(cfg *Config) { cfg.Defaults.Careful = testCase.server })
			args := map[string]any{"prompt": "check", "worktreePath": t.TempDir()}
			if testCase.argument != nil {
				args["careful"] = testCase.argument
			}
			if result := client.callTool(ToolBeeSpawn, args); result["isError"] == true {
				t.Fatalf("bee_spawn failed: %v", textOf(t, result))
			}
			if specs := capture.captured(); len(specs) != 1 || specs[0].Careful != testCase.want {
				t.Fatalf("specs = %+v, want careful %v", specs, testCase.want)
			}
		})
	}
}
