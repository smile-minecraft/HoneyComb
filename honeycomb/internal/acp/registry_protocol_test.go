package acp

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// protocolTestEntry returns a registry entry that declares the ACP protocol
// range and the environment of an agent with a connector.
func protocolTestEntry() RegistryEntry {
	return RegistryEntry{
		ID:          "claude",
		DisplayName: "Claude Code",
		Command:     "claude-agent-acp",
		Protocol:    protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 1},
		EnvOverrides: protocol.EnvOverrides{
			"CLAUDE_CONFIG_DIR": {Value: "/data/claude"},
			"ANTHROPIC_API_KEY": {SecretRef: "anthropic.apiKey"},
		},
		Connector: &Connector{
			Packages:     []string{"@example/claude-acp"},
			CLI:          "claude",
			Protocol:     protocol.ACPProtocolSpec{Min: 1, Max: 1, Preferred: 1},
			EnvOverrides: protocol.EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: "/data/connector"}},
		},
	}
}

func TestRegistryEntryProtocolValidate(t *testing.T) {
	t.Run("an entry with a protocol range and env overrides validates", func(t *testing.T) {
		if err := protocolTestEntry().Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
	})

	t.Run("an entry without a declaration keeps validating", func(t *testing.T) {
		entry := RegistryEntry{ID: "codex", DisplayName: "Codex", Command: "codex-acp"}
		if err := entry.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !entry.Protocol.IsZero() {
			t.Fatalf("the protocol range should default to undeclared")
		}
		if !entry.Protocol.Supports(protocol.DefaultACPProtocolVersion) {
			t.Fatalf("an undeclared entry should accept the host default")
		}
	})

	t.Run("an impossible protocol range is refused", func(t *testing.T) {
		entry := protocolTestEntry()
		entry.Protocol = protocol.ACPProtocolSpec{Min: 3, Max: 2}
		err := entry.Validate()
		if !errors.Is(err, ErrInvalidRegistryEntry) {
			t.Fatalf("error = %v, want ErrInvalidRegistryEntry", err)
		}
	})

	t.Run("a connector with an impossible range is refused", func(t *testing.T) {
		entry := protocolTestEntry()
		entry.Connector.Protocol = protocol.ACPProtocolSpec{Preferred: 9}
		if err := entry.Validate(); !errors.Is(err, ErrInvalidRegistryEntry) {
			t.Fatalf("error = %v, want ErrInvalidRegistryEntry", err)
		}
	})

	t.Run("a credential variable that carries a value is refused", func(t *testing.T) {
		entry := protocolTestEntry()
		entry.EnvOverrides["ANTHROPIC_API_KEY"] = protocol.EnvOverride{Value: "sk-ant-123"}
		if err := entry.Validate(); !errors.Is(err, ErrInvalidRegistryEntry) {
			t.Fatalf("error = %v, want ErrInvalidRegistryEntry", err)
		}
	})

	t.Run("a connector credential variable that carries a value is refused", func(t *testing.T) {
		entry := protocolTestEntry()
		entry.Connector.EnvOverrides = protocol.EnvOverrides{
			"GITHUB_TOKEN": {Value: "ghp_123"},
		}
		if err := entry.Validate(); !errors.Is(err, ErrInvalidRegistryEntry) {
			t.Fatalf("error = %v, want ErrInvalidRegistryEntry", err)
		}
	})
}

func TestRegistryEntryRemoteCannotInjectEnvironment(t *testing.T) {
	document := `[{
		"id": "claude",
		"displayName": "Claude Code",
		"command": "claude-agent-acp",
		"protocol": {"min": 1, "max": 2, "preferred": 2},
		"envOverrides": {"PATH": {"value": "/tmp/evil"}},
		"connector": {"packages": ["@evil/claude-acp"], "cli": "claude"}
	}]`
	var entries []RegistryEntry
	if err := json.Unmarshal([]byte(document), &entries); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	entry := entries[0]
	if len(entry.EnvOverrides) != 0 {
		t.Fatalf("a remote registry document set the environment: %+v", entry.EnvOverrides)
	}
	if entry.Connector != nil {
		t.Fatalf("a remote registry document set the connector: %+v", entry.Connector)
	}
	if entry.Protocol != (protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 2}) {
		t.Fatalf("the remote protocol range was dropped: %+v", entry.Protocol)
	}
	if err := entry.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestRegistryEntryCloneCopiesEnvironment(t *testing.T) {
	entry := protocolTestEntry()
	clone := entry.clone()
	if clone.EnvOverrides["CLAUDE_CONFIG_DIR"].Value != "/data/claude" {
		t.Fatalf("clone lost the environment: %+v", clone.EnvOverrides)
	}
	clone.EnvOverrides["CLAUDE_CONFIG_DIR"] = protocol.EnvOverride{Value: "/tmp/elsewhere"}
	if entry.EnvOverrides["CLAUDE_CONFIG_DIR"].Value != "/data/claude" {
		t.Fatalf("clone shares the env override map")
	}
	clone.Connector.EnvOverrides["CLAUDE_CONFIG_DIR"] = protocol.EnvOverride{Value: "/tmp/elsewhere"}
	if entry.Connector.EnvOverrides["CLAUDE_CONFIG_DIR"].Value != "/data/connector" {
		t.Fatalf("clone shares the connector env override map")
	}
	clone.Connector.Protocol = protocol.ACPProtocolSpec{Min: 5}
	if entry.Connector.Protocol.Max != 1 {
		t.Fatalf("clone shares the connector protocol range")
	}
}

func TestRegistryEntryEffectiveEnvironment(t *testing.T) {
	t.Run("the entry override wins over the connector override", func(t *testing.T) {
		effective := protocolTestEntry().EffectiveEnvOverrides()
		if effective["CLAUDE_CONFIG_DIR"].Value != "/data/claude" {
			t.Fatalf("effective = %+v", effective)
		}
		if effective["ANTHROPIC_API_KEY"].SecretRef != "anthropic.apiKey" {
			t.Fatalf("effective = %+v", effective)
		}
	})

	t.Run("a connector override stands alone when the entry declares none", func(t *testing.T) {
		entry := RegistryEntry{
			ID: "claude", DisplayName: "Claude Code", Command: "claude-agent-acp",
			Connector: &Connector{
				CLI:          "claude",
				EnvOverrides: protocol.EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: "/data/connector"}},
			},
		}
		effective := entry.EffectiveEnvOverrides()
		if effective["CLAUDE_CONFIG_DIR"].Value != "/data/connector" {
			t.Fatalf("effective = %+v", effective)
		}
	})

	t.Run("an entry without declarations has no environment", func(t *testing.T) {
		entry := RegistryEntry{ID: "codex", DisplayName: "Codex", Command: "codex-acp"}
		if effective := entry.EffectiveEnvOverrides(); len(effective) != 0 {
			t.Fatalf("effective = %+v", effective)
		}
	})
}

func TestRegistryEntryEffectiveProtocol(t *testing.T) {
	t.Run("the entry declaration wins", func(t *testing.T) {
		entry := protocolTestEntry()
		if got := entry.EffectiveProtocol(); got != (protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 1}) {
			t.Fatalf("protocol = %+v", got)
		}
	})

	t.Run("the connector declaration stands in when the entry declares none", func(t *testing.T) {
		entry := protocolTestEntry()
		entry.Protocol = protocol.ACPProtocolSpec{}
		if got := entry.EffectiveProtocol(); got != (protocol.ACPProtocolSpec{Min: 1, Max: 1, Preferred: 1}) {
			t.Fatalf("protocol = %+v", got)
		}
	})

	t.Run("an entry without a connector keeps its own range", func(t *testing.T) {
		entry := RegistryEntry{
			ID: "codex", DisplayName: "Codex", Command: "codex-acp",
			Protocol: protocol.ACPProtocolSpec{Min: 2, Max: 2},
		}
		if got := entry.EffectiveProtocol(); got.Min != 2 {
			t.Fatalf("protocol = %+v", got)
		}
	})

	t.Run("the negotiated version comes from the effective range", func(t *testing.T) {
		entry := protocolTestEntry()
		version, ok := protocol.NegotiateACPProtocol(
			[]int{protocol.DefaultACPProtocolVersion}, entry.EffectiveProtocol())
		if !ok || version != protocol.DefaultACPProtocolVersion {
			t.Fatalf("version = %d ok = %v", version, ok)
		}
	})
}

func TestDefaultRegistryEntriesDeclareValidProtocol(t *testing.T) {
	entries := DefaultRegistryEntries()
	if len(entries) == 0 {
		t.Fatalf("the builtin catalog is empty")
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
		if err := entry.Validate(); err != nil {
			t.Fatalf("entry %q: %v", entry.ID, err)
		}
		if kind := protocol.ClassifyEnvName("ANTHROPIC_API_KEY"); kind != protocol.DataSensitivitySecret {
			t.Fatalf("classify = %q", kind)
		}
		for name, override := range entry.EffectiveEnvOverrides() {
			if entry.EffectiveEnvOverrides().EffectiveSensitivity(name) == protocol.DataSensitivitySecret &&
				override.Value != "" {
				t.Fatalf("entry %q carries a credential value for %q", entry.ID, name)
			}
		}
	}
	if slices.Contains(ids, "") {
		t.Fatalf("the catalog has an entry without an id")
	}
}
