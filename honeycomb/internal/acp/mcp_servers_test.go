package acp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestMCPServersOnTheWire pins the bytes an agent gets: every field the
// protocol requires is there even when it is empty, variables and headers are
// arrays, and a stdio server carries no type.
func TestMCPServersOnTheWire(t *testing.T) {
	for name, tc := range map[string]struct {
		specs []protocol.MCPServerSpec
		want  string
	}{
		"none": {nil, `[]`},
		"bare stdio": {
			[]protocol.MCPServerSpec{{Name: "bare", Command: "/bin/server"}},
			`[{"name":"bare","command":"/bin/server","args":[],"env":[]}]`,
		},
		"stdio": {
			[]protocol.MCPServerSpec{{Name: "full", Command: "/bin/server", Args: []string{"-x"}, Env: map[string]string{"Z": "26", "A": "1"}}},
			`[{"name":"full","command":"/bin/server","args":["-x"],"env":[{"name":"A","value":"1"},{"name":"Z","value":"26"}]}]`,
		},
		"http": {
			[]protocol.MCPServerSpec{
				{Name: "bare", URL: "https://mcp.example"},
				{Name: "full", URL: "https://mcp.example", Headers: map[string]string{"X-One": "1"}},
			},
			`[{"type":"http","name":"bare","url":"https://mcp.example","headers":[]},` +
				`{"type":"http","name":"full","url":"https://mcp.example","headers":[{"name":"X-One","value":"1"}]}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(mcpServersOnTheWire(tc.specs))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("on the wire\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

// TestAnHTTPServerNeedsAnAgentThatTakesOne refuses a server the agent never said
// it can reach, instead of sending what it can not read.
func TestAnHTTPServerNeedsAnAgentThatTakesOne(t *testing.T) {
	client := &Client{
		caps:    ProviderCapabilities{ID: "probe", SupportsDynamicMCP: true},
		profile: AgentProfile{MCPServers: []protocol.MCPServerSpec{{Name: "remote", URL: "https://mcp.example"}}},
	}
	if err := client.checkMCPTransports(); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "remote") {
		t.Errorf("an agent without HTTP = %v, want it refused by name", err)
	}
	client.handshake.AgentCapabilities.MCPCapabilities.HTTP = true
	if err := client.checkMCPTransports(); err != nil {
		t.Errorf("an agent with HTTP = %v", err)
	}
	// An agent that takes no servers at all is sent none, so nothing is wrong.
	client = &Client{caps: ProviderCapabilities{ID: "probe"}, profile: client.profile}
	if err := client.checkMCPTransports(); err != nil {
		t.Errorf("an agent without MCP = %v", err)
	}
}

// TestSecretsAreTakenOutOfWhatAnAgentSays covers every part of a message an
// agent could repeat a secret in.
func TestSecretsAreTakenOutOfWhatAnAgentSays(t *testing.T) {
	client := &Client{}
	WithSecrets("", "s3cret")(&client.cfg)
	if len(client.cfg.secrets) != 1 {
		t.Fatalf("%d secrets, want the empty one left out", len(client.cfg.secrets))
	}
	message := rpcMessage{
		Params: json.RawMessage(`{"text":"it is s3cret, s3cret"}`),
		Result: json.RawMessage(`{"value":"s3cret"}`),
		Error:  &RPCError{Message: "bad s3cret", Data: json.RawMessage(`"s3cret"`)},
	}
	client.hideSecrets(&message)
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret") || strings.Count(string(raw), removedSecret) != 5 {
		t.Errorf("message = %s", raw)
	}
	if got := client.withoutSecrets("stderr s3cret"); got != "stderr "+removedSecret {
		t.Errorf("text = %q", got)
	}
}
