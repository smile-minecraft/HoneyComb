package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestGateEnvOverridesL2AndL3(t *testing.T) {
	overrides := protocol.EnvOverrides{
		"LANG":              {Value: "C"},
		"MY_SETTING":        {Value: "on"},
		"ANTHROPIC_API_KEY": {SecretRef: "anthropic"},
	}
	if _, err := GateEnvOverrides(protocol.EnvOverrides{"MY_SETTING": {Value: "on"}}, EnvGate{}); !errors.Is(err, ErrEnvGateL2) {
		t.Fatalf("L2 without confirmation error = %v, want ErrEnvGateL2", err)
	}
	resolved, err := GateEnvOverrides(overrides, EnvGate{AllowSensitive: true, Secrets: func(ref string) (string, error) {
		if ref == "anthropic" {
			return "sk-test", nil
		}
		return "", errors.New("missing")
	}})
	if err != nil {
		t.Fatalf("GateEnvOverrides() error = %v", err)
	}
	if resolved["LANG"] != "C" || resolved["MY_SETTING"] != "on" || resolved["ANTHROPIC_API_KEY"] != "sk-test" {
		t.Fatalf("resolved = %v", resolved)
	}
}

func TestGateEnvOverridesBlocksDangerousNames(t *testing.T) {
	for _, name := range []string{"DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH", "LD_PRELOAD", "PATH", "NODE_OPTIONS"} {
		gate := EnvGate{AllowSensitive: true, Secrets: func(string) (string, error) { return "x", nil }}
		overrides := protocol.EnvOverrides{name: {SecretRef: "ref"}}
		if _, err := GateEnvOverrides(overrides, gate); !errors.Is(err, ErrEnvBlocked) {
			t.Errorf("%s error = %v, want ErrEnvBlocked", name, err)
		}
	}
	if !BlockedEnvName("dyld_insert_libraries") {
		t.Error("dangerous name check must be case insensitive")
	}
}

func TestGateEnvOverridesNeedsSecretForL3(t *testing.T) {
	overrides := protocol.EnvOverrides{"ANTHROPIC_API_KEY": {SecretRef: "missing"}}
	if _, err := GateEnvOverrides(overrides, EnvGate{}); !errors.Is(err, ErrEnvBlocked) {
		t.Fatalf("error = %v, want ErrEnvBlocked without a secret store", err)
	}
}

func TestClientAppliesGatedEnvOverrides(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	overrides := protocol.EnvOverrides{
		"LANG":              {Value: "C"},
		"MY_SETTING":        {Value: "on"},
		"ANTHROPIC_API_KEY": {SecretRef: "anthropic"},
	}
	client := newClientWithAgent(t, ProviderCapabilities{ID: "env-agent", Command: "env-agent"}, agent.serve,
		WithEnvOverrides(overrides, EnvGate{AllowSensitive: true, Secrets: func(string) (string, error) { return "sk-test", nil }}))
	env := strings.Join(client.processEnv(), "\n")
	for _, want := range []string{"LANG=C", "MY_SETTING=on", "ANTHROPIC_API_KEY=sk-test"} {
		if !strings.Contains(env, want) {
			t.Errorf("processEnv() missing %q", want)
		}
	}
}

func TestClientRejectsUnconfirmedL2Override(t *testing.T) {
	caps := ProviderCapabilities{ID: "env-agent", Command: "env-agent"}
	_, err := newClient(caps, AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}, WithEnvOverrides(protocol.EnvOverrides{"MY_SETTING": {Value: "on"}}, EnvGate{}))
	if !errors.Is(err, ErrEnvGateL2) {
		t.Fatalf("newClient() error = %v, want ErrEnvGateL2", err)
	}
}

func TestProtocolNegotiationFallsBackToV1(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	client := newClientWithAgent(t, ProviderCapabilities{ID: "proto-agent", Command: "proto-agent"}, agent.serve,
		WithProtocolSpec(protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 2}))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	if got := client.NegotiatedProtocolVersion(); got != acpProtocolVersion {
		t.Fatalf("NegotiatedProtocolVersion() = %d, want %d", got, acpProtocolVersion)
	}
	candidates := client.protocolCandidates()
	if len(candidates) < 2 || candidates[0] != previewACPProtocolVersion || candidates[1] != acpProtocolVersion {
		t.Fatalf("protocolCandidates() = %v, want [2 1]", candidates)
	}
}

func TestHandshakeOverridesDeclaredCapabilities(t *testing.T) {
	serve := func(in io.Reader, out io.Writer) error {
		enc := json.NewEncoder(out)
		dec := json.NewDecoder(in)
		for {
			var msg rpcMessage
			if err := dec.Decode(&msg); err != nil {
				return nil
			}
			if msg.Method != "initialize" {
				continue
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
				"protocolVersion":   1,
				"agentCapabilities": map[string]any{"loadSession": false},
			}})
		}
	}
	caps := ProviderCapabilities{ID: "cap-agent", Command: "cap-agent", SupportsSessionLoad: true}
	client := newClientWithAgent(t, caps, serve)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	if client.NegotiatedCapabilities().SupportsSessionLoad {
		t.Error("agent report loadSession=false must override the declared true")
	}
}

func TestTerminalAuthHelper(t *testing.T) {
	if os.Getenv("HONEYCOMB_AUTH_HELPER") != "1" {
		return
	}
	os.Exit(0)
}

func TestAuthenticateTerminalFollowsACPTerminalAuth(t *testing.T) {
	var sawMethod string
	serve := func(in io.Reader, out io.Writer) error {
		enc := json.NewEncoder(out)
		dec := json.NewDecoder(in)
		for {
			var msg rpcMessage
			if err := dec.Decode(&msg); err != nil {
				return nil
			}
			switch msg.Method {
			case "initialize":
				auth := []map[string]any{{
					"id":   "terminal-login",
					"name": "Sign in",
					"_meta": map[string]any{"terminal-auth": map[string]any{
						"command": os.Args[0],
						"args":    []string{"-test.run=TestTerminalAuthHelper", "--"},
						"env":     map[string]string{"HONEYCOMB_AUTH_HELPER": "1"},
					}},
				}}
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
					"protocolVersion": 1,
					"authMethods":     auth,
				}})
			case "authenticate":
				var p struct {
					MethodID string `json:"methodId"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				sawMethod = p.MethodID
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			}
		}
	}
	client := newClientWithAgent(t, ProviderCapabilities{ID: "auth-agent", Command: "auth-agent"}, serve)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	methods := client.AuthMethods()
	if len(methods) != 1 || methods[0].TerminalAuth() == nil {
		t.Fatalf("AuthMethods() = %+v, want one terminal auth method", methods)
	}
	if err := client.AuthenticateTerminal(ctx, "terminal-login"); err != nil {
		t.Fatalf("AuthenticateTerminal() error = %v", err)
	}
	if sawMethod != "terminal-login" {
		t.Fatalf("authenticate methodId = %q, want terminal-login", sawMethod)
	}
}
