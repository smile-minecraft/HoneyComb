package acpserver

import (
	"encoding/json"
	"testing"
)

func TestNewSessionMCPWire(t *testing.T) {
	for _, raw := range []string{
		`{"mcpServers":[{"command":"tool","env":[{"name":"MODE","value":"local"}],"args":[],"name":"one"},{"name":"two","type":"http","url":"http://localhost","headers":[{"name":"X-Mode","value":"local"}]}]}`,
		`{"mcpServers":[{"command":"tool","env":{"MODE":"local"},"name":"one"},{"name":"two","url":"http://localhost","headers":{"X-Mode":"local"}}]}`,
	} {
		var req newSessionParams
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatal(err)
		}
		if len(req.MCPServers) != 2 || req.MCPServers[0].Env["MODE"] != "local" || req.MCPServers[1].Headers["X-Mode"] != "local" || req.MCPServers[0].Command != "tool" {
			t.Fatal("lost MCP configuration")
		}
	}
}

func TestRejectMalformedSessionFields(t *testing.T) {
	for _, raw := range []string{
		`[{"name":"A"}]`,
		`[{"name":"","value":"test"}]`,
		`[{"name":"A","value":"one"},{"name":"A","value":"two"}]`,
		`[{"name":"A","value":5}]`,
	} {
		var fields wireFields
		if err := json.Unmarshal([]byte(raw), &fields); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
