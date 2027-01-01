package daemonlink_test

import (
	"encoding/json"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// TestInstallConnectorOptsIn pins that Set up in the wizard is an explicit
// opt-in. honeycombd refuses acp.install unless the request carries optIn true,
// so the desktop client has to send it next to the id.
func TestInstallConnectorOptsIn(t *testing.T) {
	var seen []fakeRPC
	link := fakeDaemon(t, func(rpc fakeRPC) any {
		seen = append(seen, rpc)
		return map[string]any{"installing": true}
	})
	ctx := daemontestContext(t)

	if err := link.InstallConnector(ctx, "codex"); err != nil {
		t.Fatalf("InstallConnector: %v", err)
	}
	if len(seen) != 1 || seen[0].Method != daemonlink.MethodACPInstall {
		t.Fatalf("calls = %+v, want one acp.install", seen)
	}
	var params map[string]any
	if err := json.Unmarshal(seen[0].Params, &params); err != nil {
		t.Fatalf("acp.install params %s: %v", seen[0].Params, err)
	}
	if params["id"] != "codex" {
		t.Errorf("acp.install id = %v, want codex", params["id"])
	}
	optIn, ok := params["optIn"].(bool)
	if !ok || !optIn {
		t.Errorf("acp.install params = %s, want optIn true", seen[0].Params)
	}
}
