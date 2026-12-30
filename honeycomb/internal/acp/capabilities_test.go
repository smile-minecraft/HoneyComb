package acp

import (
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestDefaultMatrixProviders(t *testing.T) {
	matrix := DefaultMatrix()

	cases := []struct {
		id             string
		displayName    string
		command        string
		sessionLoad    bool
		sessionSteer   bool
		dynamicMCP     bool
		modelSelection bool
		thoughtLevel   bool
		rawType        string
		expectedKind   protocol.AgentStreamEventKind
	}{
		{"claude", "Claude Code", "claude-agent-acp", true, false, true, true, true, "tool_use", protocol.StreamEventToolCall},
		{"amp", "Amp", "amp-acp", true, false, true, true, true, "tool_execution", protocol.StreamEventToolCall},
		{"antigravity", "Antigravity", "agy", true, false, false, true, false, "delegate", protocol.StreamEventSubagentReport},
		{"opencode", "OpenCode", "opencode", true, false, true, true, false, "file.patch", protocol.StreamEventFileChange},
		{"omp", "omp", "omp", true, false, true, true, true, "workspace.patch", protocol.StreamEventFileChange},
		{"openclaw", "OpenClaw", "openclaw", true, false, false, true, false, "child_agent_report", protocol.StreamEventSubagentReport},
		{"pi", "Pi", "pi-acp", false, false, false, false, true, "thinking_delta", protocol.StreamEventThinking},
		{"codex", "Codex", "codex-acp", false, false, false, true, true, "apply_patch", protocol.StreamEventFileChange},
		{"workbee", "WorkBee", "workbee", true, true, true, true, true, "subagent.report", protocol.StreamEventSubagentReport},
	}

	if matrix.Len() != len(cases) {
		t.Fatalf("DefaultMatrix() len = %d, want %d", matrix.Len(), len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			caps, err := matrix.Lookup(tc.id)
			if err != nil {
				t.Fatalf("Lookup(%q) error: %v", tc.id, err)
			}
			if caps.DisplayName != tc.displayName {
				t.Errorf("DisplayName = %q, want %q", caps.DisplayName, tc.displayName)
			}
			if caps.Command != tc.command {
				t.Errorf("Command = %q, want %q", caps.Command, tc.command)
			}
			if caps.SupportsSessionLoad != tc.sessionLoad {
				t.Errorf("SupportsSessionLoad = %v, want %v", caps.SupportsSessionLoad, tc.sessionLoad)
			}
			if caps.SupportsSessionSteer != tc.sessionSteer {
				t.Errorf("SupportsSessionSteer = %v, want %v", caps.SupportsSessionSteer, tc.sessionSteer)
			}
			if caps.SupportsDynamicMCP != tc.dynamicMCP {
				t.Errorf("SupportsDynamicMCP = %v, want %v", caps.SupportsDynamicMCP, tc.dynamicMCP)
			}
			if caps.SupportsModelSelection != tc.modelSelection {
				t.Errorf("SupportsModelSelection = %v, want %v", caps.SupportsModelSelection, tc.modelSelection)
			}
			if caps.SupportsThoughtLevel != tc.thoughtLevel {
				t.Errorf("SupportsThoughtLevel = %v, want %v", caps.SupportsThoughtLevel, tc.thoughtLevel)
			}
			kind, ok := caps.EventKind(tc.rawType)
			if !ok || kind != tc.expectedKind {
				t.Errorf("EventKind(%q) = (%q, %v), want (%q, true)", tc.rawType, kind, ok, tc.expectedKind)
			}
		})
	}
}

// TestDefaultMatrixOnlyWorkBeeSteers pins the steer declaration: the built-in
// providers other than workbee do not accept session/steer, so a control plane
// never writes the method to them.
func TestDefaultMatrixOnlyWorkBeeSteers(t *testing.T) {
	matrix := DefaultMatrix()
	steering := make([]string, 0, 1)
	for _, id := range matrix.IDs() {
		caps, err := matrix.Lookup(id)
		if err != nil {
			t.Fatalf("Lookup(%q) error: %v", id, err)
		}
		if caps.SupportsSessionSteer {
			steering = append(steering, id)
		}
	}
	want := []string{"workbee"}
	if !slices.Equal(steering, want) {
		t.Fatalf("providers declaring session/steer = %v, want %v", steering, want)
	}
}

func TestMatrixIDsSorted(t *testing.T) {
	got := DefaultMatrix().IDs()
	want := []string{"amp", "antigravity", "claude", "codex", "omp", "openclaw", "opencode", "pi", "workbee"}
	if !slices.Equal(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
}

func TestMatrixLookupUnknownProvider(t *testing.T) {
	_, err := DefaultMatrix().Lookup("does-not-exist")
	if !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("Lookup error = %v, want ErrUnknownProvider", err)
	}
}

func TestMatrixRegisterCustomProvider(t *testing.T) {
	matrix := DefaultMatrix()
	custom := ProviderCapabilities{
		ID:                     "custom-acp",
		DisplayName:            "Custom ACP",
		Command:                "/opt/acp/custom",
		Args:                   []string{"--acp", "--stdio"},
		SupportsSessionLoad:    false,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: false,
		SupportsThoughtLevel:   false,
		StreamingEventMap: map[string]protocol.AgentStreamEventKind{
			"custom.delta": protocol.StreamEventText,
		},
	}
	if err := matrix.Register(custom); err != nil {
		t.Fatalf("Register() error: %v", err)
	}
	got, err := matrix.Lookup("custom-acp")
	if err != nil {
		t.Fatalf("Lookup() error: %v", err)
	}
	if !reflect.DeepEqual(got, custom) {
		t.Fatalf("Lookup() = %+v, want %+v", got, custom)
	}
	if matrix.Len() != 10 {
		t.Fatalf("Len() = %d, want 10", matrix.Len())
	}

	// Registering the same id replaces the previous declaration.
	override := custom
	override.Command = "/opt/acp/custom-v2"
	if err := matrix.Register(override); err != nil {
		t.Fatalf("Register() override error: %v", err)
	}
	got, err = matrix.Lookup("custom-acp")
	if err != nil {
		t.Fatalf("Lookup() after override error: %v", err)
	}
	if got.Command != override.Command {
		t.Fatalf("Command = %q, want %q", got.Command, override.Command)
	}
	if matrix.Len() != 10 {
		t.Fatalf("Len() after override = %d, want 10", matrix.Len())
	}
}

func TestMatrixRegisterRejectsInvalidCapabilities(t *testing.T) {
	cases := []struct {
		name string
		caps ProviderCapabilities
	}{
		{"missing id", ProviderCapabilities{Command: "agent"}},
		{"missing command", ProviderCapabilities{ID: "agent"}},
		{"blank command", ProviderCapabilities{ID: "agent", Command: "   "}},
		{
			"invalid kind",
			ProviderCapabilities{
				ID:                "agent",
				Command:           "agent",
				StreamingEventMap: map[string]protocol.AgentStreamEventKind{"delta": "nonsense"},
			},
		},
		{
			"empty event name",
			ProviderCapabilities{
				ID:                "agent",
				Command:           "agent",
				StreamingEventMap: map[string]protocol.AgentStreamEventKind{" ": protocol.StreamEventText},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			matrix := NewMatrix()
			err := matrix.Register(tc.caps)
			if !errors.Is(err, ErrInvalidCapabilities) {
				t.Fatalf("Register() error = %v, want ErrInvalidCapabilities", err)
			}
			if matrix.Len() != 0 {
				t.Fatalf("matrix len = %d, want 0 after rejected registration", matrix.Len())
			}
		})
	}
}

func TestMatrixReturnsIndependentCopies(t *testing.T) {
	matrix := NewMatrix()
	original := ProviderCapabilities{
		ID:                "agent",
		Command:           "agent",
		Args:              []string{"--acp"},
		StreamingEventMap: map[string]protocol.AgentStreamEventKind{"delta": protocol.StreamEventText},
	}
	if err := matrix.Register(original); err != nil {
		t.Fatalf("Register() error: %v", err)
	}

	looked, err := matrix.Lookup("agent")
	if err != nil {
		t.Fatalf("Lookup() error: %v", err)
	}
	looked.Args[0] = "--mutated"
	looked.StreamingEventMap["delta"] = protocol.StreamEventError
	looked.StreamingEventMap["injected"] = protocol.StreamEventText

	again, err := matrix.Lookup("agent")
	if err != nil {
		t.Fatalf("Lookup() second error: %v", err)
	}
	if again.Args[0] != "--acp" {
		t.Fatalf("Args[0] = %q, want --acp", again.Args[0])
	}
	if again.StreamingEventMap["delta"] != protocol.StreamEventText {
		t.Fatalf("StreamingEventMap[delta] = %q, want text", again.StreamingEventMap["delta"])
	}
	if _, ok := again.StreamingEventMap["injected"]; ok {
		t.Fatal("mutating a lookup result leaked into the matrix")
	}
}

func TestProviderCapabilitiesEventKind(t *testing.T) {
	caps := ProviderCapabilities{
		ID:      "provider",
		Command: "provider",
		StreamingEventMap: map[string]protocol.AgentStreamEventKind{
			"status":       protocol.StreamEventError,
			"custom.tool":  protocol.StreamEventToolCall,
			"Custom.Think": protocol.StreamEventThinking,
		},
	}
	cases := []struct {
		name      string
		rawType   string
		wantKind  protocol.AgentStreamEventKind
		wantFound bool
	}{
		{"provider override wins over default", "status", protocol.StreamEventError, true},
		{"provider specific type", "custom.tool", protocol.StreamEventToolCall, true},
		{"case insensitive provider lookup", "custom.think", protocol.StreamEventThinking, true},
		{"generic default type", "tool_call", protocol.StreamEventToolCall, true},
		{"case insensitive default lookup", "TOOL_RESULT", protocol.StreamEventToolResult, true},
		{"unknown type", "mystery", "", false},
		{"blank type", "  ", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := caps.EventKind(tc.rawType)
			if ok != tc.wantFound || kind != tc.wantKind {
				t.Fatalf("EventKind(%q) = (%q, %v), want (%q, %v)", tc.rawType, kind, ok, tc.wantKind, tc.wantFound)
			}
		})
	}
}

func TestAgentProfileValidate(t *testing.T) {
	valid := AgentProfile{
		ProviderID: "claude",
		WorkingDir: "/tmp/honeycomb-project",
		MCPServers: []protocol.MCPServerSpec{{Name: "broker", Command: "honeycomb-mcp"}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}

	cases := []struct {
		name    string
		profile AgentProfile
	}{
		{"missing provider", AgentProfile{WorkingDir: "/tmp"}},
		{"missing working dir", AgentProfile{ProviderID: "claude"}},
		{"invalid mcp server", AgentProfile{
			ProviderID: "claude",
			WorkingDir: "/tmp",
			MCPServers: []protocol.MCPServerSpec{{Name: "broker"}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.profile.Validate(); !errors.Is(err, ErrInvalidProfile) {
				t.Fatalf("Validate() error = %v, want ErrInvalidProfile", err)
			}
		})
	}
}

func TestMatrixConcurrentAccess(t *testing.T) {
	matrix := DefaultMatrix()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := matrix.Lookup("workbee"); err != nil {
					t.Errorf("Lookup() error: %v", err)
					return
				}
				caps := ProviderCapabilities{
					ID:      "custom-" + string(rune('a'+worker)),
					Command: "custom",
				}
				if err := matrix.Register(caps); err != nil {
					t.Errorf("Register() error: %v", err)
					return
				}
				_ = matrix.IDs()
				_ = matrix.Len()
			}
		}(worker)
	}
	wg.Wait()
}
