package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// controlPlaneTestSettings is a small settings struct the config schema of the
// control plane test is reflected from.
type controlPlaneTestSettings struct {
	MaxDispatches int    `json:"maxDispatches" hc:"min=1; max=8; scopes=local-cli|local-studio"`
	BuildID       string `json:"buildId" hc:"readonly"`
	LogLevel      string `json:"logLevel" hc:"enum=debug|info"`
}

// controlPlaneTestSchema reflects the settings struct into a config schema.
func controlPlaneTestSchema(t *testing.T) protocol.ConfigSchema {
	t.Helper()
	schema, err := protocol.ReflectConfigSchema("honeycomb.config", controlPlaneTestSettings{})
	if err != nil {
		t.Fatalf("ReflectConfigSchema: %v", err)
	}
	return schema
}

func TestControlPlaneMethodGroups(t *testing.T) {
	t.Run("the config group names the schema, patch and rollback methods", func(t *testing.T) {
		if MethodConfigSchema != "config.schema" || MethodConfigPatch != "config.patch" ||
			MethodConfigRollback != "config.rollback" || EventConfigChanged != "config.changed" {
			t.Fatalf("unexpected method names")
		}
	})

	t.Run("a paired device may read the config but never write it", func(t *testing.T) {
		readOnly := ConfigReadOnlyMethods()
		privileged := ConfigPrivilegedMethods()
		if len(readOnly) == 0 || len(privileged) == 0 {
			t.Fatalf("both groups have to be described")
		}
		for _, method := range privileged {
			for _, allowed := range readOnly {
				if method == allowed {
					t.Fatalf("method %q is both readable and privileged", method)
				}
			}
		}
		for _, want := range []string{MethodConfigPatch, MethodConfigRollback} {
			if !containsMethod(privileged, want) {
				t.Fatalf("method %q should be privileged", want)
			}
		}
		if !containsMethod(readOnly, MethodConfigSchema) {
			t.Fatalf("config.schema should be readable from a paired device")
		}
	})

	t.Run("the storage group keeps the collection on the trusted transport", func(t *testing.T) {
		if MethodStorageStatus != "storage.status" || MethodStorageGC != "storage.gc" {
			t.Fatalf("unexpected method names")
		}
		if !containsMethod(StorageReadOnlyMethods(), MethodStorageStatus) {
			t.Fatalf("storage.status should be readable")
		}
		privileged := StoragePrivilegedMethods()
		if !containsMethod(privileged, MethodStorageGC) {
			t.Fatalf("storage.gc should be privileged")
		}
		if containsMethod(StorageReadOnlyMethods(), MethodStorageGC) {
			t.Fatalf("a paired device must not be able to free space on this computer")
		}
	})

	t.Run("the dispatch report methods stay local", func(t *testing.T) {
		if MethodDispatchProgress != "dispatch.progress" || MethodDispatchComplete != "dispatch.complete" {
			t.Fatalf("unexpected method names")
		}
		privileged := DispatchReportPrivilegedMethods()
		for _, want := range []string{MethodDispatchProgress, MethodDispatchComplete} {
			if !containsMethod(privileged, want) {
				t.Fatalf("method %q should be privileged", want)
			}
		}
		if EventDispatchCheckpoint != "dispatch.checkpoint" || EventDispatchCompleted != "dispatch.completed" {
			t.Fatalf("unexpected event names")
		}
	})

	t.Run("the new methods do not collide with the paired device methods", func(t *testing.T) {
		existing := PairedDeviceMethods()
		for _, method := range append(append(ConfigPrivilegedMethods(), StoragePrivilegedMethods()...), DispatchReportPrivilegedMethods()...) {
			if containsMethod(existing, method) {
				t.Fatalf("method %q is already reachable from a paired device", method)
			}
		}
	})
}

// containsMethod reports whether methods holds name.
func containsMethod(methods []string, name string) bool {
	for _, method := range methods {
		if method == name {
			return true
		}
	}
	return false
}

func TestConfigSchemaView(t *testing.T) {
	schema := controlPlaneTestSchema(t)
	view := ConfigSchemaView{Schema: schema, Revision: 7, CallerScope: protocol.CallerScopeLocalStudio}

	t.Run("the view looks a field up", func(t *testing.T) {
		field, ok := view.Field("maxDispatches")
		if !ok || field.Maximum == nil || *field.Maximum != 8 {
			t.Fatalf("field = %+v ok=%v", field, ok)
		}
		if _, ok := view.Field("telemetry"); ok {
			t.Fatalf("an unknown field should not be found")
		}
	})

	t.Run("the view answers which fields the caller may write", func(t *testing.T) {
		if !view.WritableByCaller("maxDispatches") {
			t.Fatalf("the studio may write maxDispatches")
		}
		if view.WritableByCaller("buildId") {
			t.Fatalf("a read only field is never writable")
		}
		if view.WritableByCaller("logLevel") != true {
			t.Fatalf("a field without write scopes is writable by a local scope")
		}
		if view.WritableByCaller("missing") {
			t.Fatalf("an unknown field is not writable")
		}
	})

	t.Run("a lead agent may not write a field scoped to the studio and the cli", func(t *testing.T) {
		lead := view
		lead.CallerScope = protocol.CallerScopeLocalLeadAgent
		if lead.WritableByCaller("maxDispatches") {
			t.Fatalf("the lead agent is outside the declared write scopes")
		}
	})

	t.Run("a paired device may write nothing", func(t *testing.T) {
		phone := view
		phone.CallerScope = protocol.CallerScopePairedMobile
		for _, path := range []string{"maxDispatches", "logLevel"} {
			if phone.WritableByCaller(path) {
				t.Fatalf("a paired device must not write %q", path)
			}
		}
	})

	t.Run("the view survives a json round trip", func(t *testing.T) {
		encoded, err := json.Marshal(view)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var decoded ConfigSchemaView
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if decoded.Revision != view.Revision || decoded.CallerScope != view.CallerScope {
			t.Fatalf("round trip lost fields: %+v", decoded)
		}
		if _, ok := decoded.Field("maxDispatches"); !ok {
			t.Fatalf("round trip lost the schema")
		}
	})
}

func TestProgressCheckpointRequest(t *testing.T) {
	at := testTime
	request := ProgressCheckpointRequest{
		DispatchID: " disp_1 ",
		WorkID:     " work_1 ",
		Sequence:   4,
		Phase:      protocol.OrchestrationPhaseVerifying,
		Percent:    45,
		Activity:   " go test ./pkg/protocol/... ",
	}

	t.Run("the request renders the checkpoint the daemon stores", func(t *testing.T) {
		checkpoint := request.Checkpoint("disp_1#4", at)
		if checkpoint.ID != "disp_1#4" || checkpoint.DispatchID != "disp_1" {
			t.Fatalf("unexpected checkpoint %+v", checkpoint)
		}
		if checkpoint.Activity != "go test ./pkg/protocol/..." {
			t.Fatalf("activity = %q", checkpoint.Activity)
		}
		if err := checkpoint.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if got, want := checkpoint.Line(), "disp_1 #4 45% verifying: go test ./pkg/protocol/..."; got != want {
			t.Fatalf("Line() = %q, want %q", got, want)
		}
	})

	t.Run("the checkpoint serializes to one line", func(t *testing.T) {
		encoded, err := json.Marshal(request.Checkpoint("disp_1#4", at))
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if strings.Contains(string(encoded), "\n") {
			t.Fatalf("a checkpoint must be one line: %s", encoded)
		}
	})

	t.Run("the request serializes without an identity", func(t *testing.T) {
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if strings.Contains(string(encoded), "\"id\"") || strings.Contains(string(encoded), "\"at\"") {
			t.Fatalf("the request must not carry an identity: %s", encoded)
		}
	})
}

func TestACPAgentInfoProtocolAndEnvironment(t *testing.T) {
	info := ACPAgentInfo{
		ID:                     "claude",
		DisplayName:            "Claude Code",
		Command:                "claude-agent-acp",
		Installed:              true,
		Protocol:               protocol.ACPProtocolSpec{Min: 1, Max: 2, Preferred: 1},
		EnvOverrides:           protocol.EnvOverrides{"CLAUDE_CONFIG_DIR": {Value: "/data/claude"}, "ANTHROPIC_API_KEY": {SecretRef: "anthropic.apiKey"}},
		SupportsSessionLoad:    true,
		SupportsDynamicMCP:     true,
		SupportsModelSelection: true,
		SupportsThoughtLevel:   true,
	}

	t.Run("the read model publishes the protocol range", func(t *testing.T) {
		encoded, err := json.Marshal(info)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var decoded ACPAgentInfo
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if decoded.Protocol != info.Protocol {
			t.Fatalf("protocol = %+v", decoded.Protocol)
		}
	})

	t.Run("the read model never shows a sensitive value", func(t *testing.T) {
		redacted := info
		redacted.EnvOverrides = info.EnvOverrides.Redacted()
		encoded, err := json.Marshal(redacted)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if strings.Contains(string(encoded), "/data/claude") {
			t.Fatalf("a sensitive value reached the wire: %s", encoded)
		}
		if !strings.Contains(string(encoded), protocol.MaskedEnvValue) {
			t.Fatalf("the masked value is missing: %s", encoded)
		}
		if !strings.Contains(string(encoded), "anthropic.apiKey") {
			t.Fatalf("the secret reference is missing: %s", encoded)
		}
	})

	t.Run("an agent without a declaration omits both fields", func(t *testing.T) {
		plain := ACPAgentInfo{ID: "codex", DisplayName: "Codex", Command: "codex-acp", Installed: true}
		encoded, err := json.Marshal(plain)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if strings.Contains(string(encoded), "\"protocol\"") {
			t.Fatalf("an undeclared protocol range should be omitted: %s", encoded)
		}
		if strings.Contains(string(encoded), "envOverrides") {
			t.Fatalf("an empty environment should be omitted: %s", encoded)
		}
	})
}
