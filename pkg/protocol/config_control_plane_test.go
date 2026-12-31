package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// testMCPServer is the value type of the map-keyed collection of the test
// settings struct.
type testMCPServer struct {
	Command        string `json:"command" hc:"desc=Executable that starts the server; required"`
	Enabled        bool   `json:"enabled" hc:"default=true"`
	TimeoutSeconds int    `json:"timeoutSeconds" hc:"min=1; max=600; default=60"`
}

// testConfigSettings mirrors the settings shape honeycombd reflects into
// config.schema: bounded numbers, an enum, a secret, a read only value, a nested
// object and a map-keyed collection.
type testConfigSettings struct {
	ListenAddress     string                   `json:"listenAddress" hc:"desc=Address the control plane listens on; pattern=^[0-9.:]+$; maxlen=64; scopes=local-cli|local-studio"`
	MaxDispatches     int                      `json:"maxDispatches" hc:"desc=How many L3 runs may work at once; min=1; max=8; default=2; scopes=local-cli|local-studio"`
	GCIntervalSeconds float64                  `json:"gcIntervalSeconds" hc:"min=30; max=3600; default=300"`
	Telemetry         bool                     `json:"telemetry" hc:"desc=Send anonymous counters; default=false"`
	LogLevel          string                   `json:"logLevel" hc:"enum=debug|info|warn|error; default=info"`
	BuildID           string                   `json:"buildId" hc:"readonly"`
	TelemetryToken    string                   `json:"telemetryToken" hc:"secret"`
	Storage           testStorageSettings      `json:"storage"`
	MCPServers        map[string]testMCPServer `json:"mcpServers" hc:"desc=MCP servers keyed by identifier"`
	Env               map[string]string        `json:"env"`
	Ignored           string                   `json:"-"`
	unexported        string
}

// testStorageSettings is the nested object of the test settings struct.
type testStorageSettings struct {
	Root     string `json:"root" hc:"required"`
	KeepDays int    `json:"keepDays" hc:"min=1; max=365; default=14"`
}

// testListSettings has a collection the schema cannot describe.
type testListSettings struct {
	Roots []string `json:"roots"`
}

// testPointerSettings has a pointer the schema cannot describe.
type testPointerSettings struct {
	Storage *testStorageSettings `json:"storage"`
}

// testChannelSettings has a field the schema cannot describe.
type testChannelSettings struct {
	Notify chan struct{} `json:"notify"`
}

// reflectTestConfigSchema reflects the test settings struct.
func reflectTestConfigSchema(t *testing.T) ConfigSchema {
	t.Helper()
	schema, err := ReflectConfigSchema("honeycomb.config", testConfigSettings{})
	if err != nil {
		t.Fatalf("ReflectConfigSchema: %v", err)
	}
	return schema
}

func TestReflectConfigSchemaFields(t *testing.T) {
	schema := reflectTestConfigSchema(t)

	t.Run("the schema carries the type name and validates", func(t *testing.T) {
		if schema.Name != "honeycomb.config" {
			t.Fatalf("name = %q", schema.Name)
		}
		requireValid(t, schema.Validate())
	})

	t.Run("fields keep declaration order and skip hidden ones", func(t *testing.T) {
		var paths []string
		for _, field := range schema.Fields {
			paths = append(paths, field.Path)
		}
		want := []string{
			"listenAddress", "maxDispatches", "gcIntervalSeconds", "telemetry",
			"logLevel", "buildId", "telemetryToken", "storage", "mcpServers", "env",
		}
		if strings.Join(paths, ",") != strings.Join(want, ",") {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
	})

	t.Run("a bounded integer carries its bounds and default", func(t *testing.T) {
		field, ok := schema.Field("maxDispatches")
		if !ok {
			t.Fatalf("maxDispatches is missing")
		}
		if field.Type != ConfigFieldInt {
			t.Fatalf("type = %q", field.Type)
		}
		if field.Minimum == nil || *field.Minimum != 1 {
			t.Fatalf("minimum = %v", field.Minimum)
		}
		if field.Maximum == nil || *field.Maximum != 8 {
			t.Fatalf("maximum = %v", field.Maximum)
		}
		if string(field.Default) != "2" {
			t.Fatalf("default = %s", field.Default)
		}
		if field.Description != "How many L3 runs may work at once" {
			t.Fatalf("description = %q", field.Description)
		}
		if len(field.WriteScopes) != 2 || field.WriteScopes[0] != CallerScopeLocalCLI {
			t.Fatalf("write scopes = %+v", field.WriteScopes)
		}
	})

	t.Run("a bounded number carries its bounds", func(t *testing.T) {
		field, _ := schema.Field("gcIntervalSeconds")
		if field.Type != ConfigFieldFloat {
			t.Fatalf("type = %q", field.Type)
		}
		if field.Minimum == nil || *field.Minimum != 30 || field.Maximum == nil || *field.Maximum != 3600 {
			t.Fatalf("bounds = %v..%v", field.Minimum, field.Maximum)
		}
	})

	t.Run("a boolean carries its default", func(t *testing.T) {
		field, _ := schema.Field("telemetry")
		if field.Type != ConfigFieldBool {
			t.Fatalf("type = %q", field.Type)
		}
		if string(field.Default) != "false" {
			t.Fatalf("default = %s", field.Default)
		}
	})

	t.Run("a string with a pattern carries it as a string default", func(t *testing.T) {
		field, _ := schema.Field("listenAddress")
		if field.Type != ConfigFieldString || field.Pattern != "^[0-9.:]+$" || field.MaxLength != 64 {
			t.Fatalf("unexpected field %+v", field)
		}
	})

	t.Run("an enum lists its values and quotes a bare default", func(t *testing.T) {
		field, _ := schema.Field("logLevel")
		if field.Type != ConfigFieldEnum {
			t.Fatalf("type = %q", field.Type)
		}
		if strings.Join(field.Enum, ",") != "debug,info,warn,error" {
			t.Fatalf("enum = %v", field.Enum)
		}
		if string(field.Default) != "\"info\"" {
			t.Fatalf("default = %s", field.Default)
		}
	})

	t.Run("a read only field is marked", func(t *testing.T) {
		field, _ := schema.Field("buildId")
		if !field.ReadOnly {
			t.Fatalf("readOnly = false")
		}
	})

	t.Run("a secret field is L3", func(t *testing.T) {
		field, _ := schema.Field("telemetryToken")
		if !field.Secret || field.Sensitivity != DataSensitivitySecret {
			t.Fatalf("unexpected field %+v", field)
		}
	})

	t.Run("a nested object lists its fields under its path", func(t *testing.T) {
		field, _ := schema.Field("storage")
		if field.Type != ConfigFieldObject || len(field.Fields) != 2 {
			t.Fatalf("unexpected field %+v", field)
		}
		root, ok := schema.Field("storage.root")
		if !ok || !root.Required {
			t.Fatalf("storage.root = %+v ok=%v", root, ok)
		}
		keepDays, ok := schema.Field("storage.keepDays")
		if !ok || keepDays.Minimum == nil || *keepDays.Minimum != 1 || *keepDays.Maximum != 365 {
			t.Fatalf("storage.keepDays = %+v", keepDays)
		}
	})

	t.Run("a collection is map keyed and describes its values", func(t *testing.T) {
		field, _ := schema.Field("mcpServers")
		if field.Type != ConfigFieldCollection || !field.Keyed {
			t.Fatalf("unexpected field %+v", field)
		}
		if field.ValueType != ConfigFieldObject {
			t.Fatalf("value type = %q", field.ValueType)
		}
		if len(field.Fields) != 3 {
			t.Fatalf("value fields = %+v", field.Fields)
		}
		command, ok := schema.Field("mcpServers.command")
		if !ok || !command.Required {
			t.Fatalf("mcpServers.command = %+v ok=%v", command, ok)
		}
	})

	t.Run("a scalar collection describes its value type", func(t *testing.T) {
		field, _ := schema.Field("env")
		if field.Type != ConfigFieldCollection || field.ValueType != ConfigFieldString || len(field.Fields) != 0 {
			t.Fatalf("unexpected field %+v", field)
		}
	})

	t.Run("the schema survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, schema)
		requireValid(t, out.Validate())
		field, ok := out.Field("mcpServers.timeoutSeconds")
		if !ok || field.Maximum == nil || *field.Maximum != 600 {
			t.Fatalf("round trip lost the bounds: %+v", field)
		}
	})
}

func TestReflectConfigSchemaRejectsUndescribableFields(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{name: "a list", value: testListSettings{}, want: "map-keyed"},
		{name: "a pointer", value: testPointerSettings{}, want: "cannot be described"},
		{name: "a channel", value: testChannelSettings{}, want: "cannot be described"},
		{name: "a non struct", value: "settings", want: "is not a struct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReflectConfigSchema("honeycomb.config", tc.value)
			if err == nil {
				t.Fatalf("expected an error")
			}
			if !errors.Is(err, ErrUnsupportedConfigField) {
				t.Fatalf("error = %v, want ErrUnsupportedConfigField", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}

	t.Run("a schema needs a name", func(t *testing.T) {
		if _, err := ReflectConfigSchema("  ", testConfigSettings{}); err == nil {
			t.Fatalf("expected an error for an empty schema name")
		}
	})

	t.Run("a nil value is refused", func(t *testing.T) {
		if _, err := ReflectConfigSchema("honeycomb.config", nil); err == nil {
			t.Fatalf("expected an error for a nil settings value")
		}
	})

	t.Run("a pointer to a settings struct is accepted", func(t *testing.T) {
		schema, err := ReflectConfigSchema("honeycomb.config", &testConfigSettings{})
		requireValid(t, err)
		if _, ok := schema.Field("maxDispatches"); !ok {
			t.Fatalf("the pointer schema lost its fields")
		}
	})

	t.Run("an unknown tag key is refused", func(t *testing.T) {
		type badTag struct {
			Value int `json:"value" hc:"mystery=1"`
		}
		_, err := ReflectConfigSchema("honeycomb.config", badTag{})
		if err == nil || !strings.Contains(err.Error(), "unknown tag key") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("a bound on a string is refused", func(t *testing.T) {
		type badBound struct {
			Value string `json:"value" hc:"min=1"`
		}
		_, err := ReflectConfigSchema("honeycomb.config", badBound{})
		if err == nil || !strings.Contains(err.Error(), "numeric field") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("a non numeric bound is refused", func(t *testing.T) {
		type badNumber struct {
			Value int `json:"value" hc:"min=lots"`
		}
		_, err := ReflectConfigSchema("honeycomb.config", badNumber{})
		if err == nil || !strings.Contains(err.Error(), "not a finite number") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("an invalid caller scope is refused", func(t *testing.T) {
		type badScope struct {
			Value int `json:"value" hc:"scopes=everywhere"`
		}
		_, err := ReflectConfigSchema("honeycomb.config", badScope{})
		if err == nil || !strings.Contains(err.Error(), "caller scope") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("a collection whose value is a list is refused", func(t *testing.T) {
		type listValue struct {
			Value map[string][]string `json:"value"`
		}
		_, err := ReflectConfigSchema("honeycomb.config", listValue{})
		if err == nil || !errors.Is(err, ErrUnsupportedConfigField) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestConfigSchemaValidateValue(t *testing.T) {
	schema := reflectTestConfigSchema(t)
	cases := []struct {
		name  string
		path  string
		value string
		field string
	}{
		{name: "a string within its pattern", path: "listenAddress", value: "\"127.0.0.1:8787\""},
		{name: "a string outside its pattern", path: "listenAddress", value: "\"http://localhost\"", field: "listenAddress"},
		{name: "a string over its length", path: "listenAddress", value: "\"" + strings.Repeat("1", 65) + "\"", field: "listenAddress"},
		{name: "a number within its bounds", path: "maxDispatches", value: "4"},
		{name: "a number below its minimum", path: "maxDispatches", value: "0", field: "maxDispatches"},
		{name: "a number above its maximum", path: "maxDispatches", value: "9", field: "maxDispatches"},
		{name: "a fraction where a whole number is expected", path: "maxDispatches", value: "1.5", field: "maxDispatches"},
		{name: "a decimal within its bounds", path: "gcIntervalSeconds", value: "600.5"},
		{name: "a decimal above its maximum", path: "gcIntervalSeconds", value: "7200", field: "gcIntervalSeconds"},
		{name: "a boolean", path: "telemetry", value: "true"},
		{name: "a string where a boolean is expected", path: "telemetry", value: "\"yes\"", field: "telemetry"},
		{name: "an accepted enum value", path: "logLevel", value: "\"warn\""},
		{name: "an enum value outside the set", path: "logLevel", value: "\"trace\"", field: "logLevel"},
		{name: "a nested field", path: "storage.keepDays", value: "30"},
		{name: "a nested field out of bounds", path: "storage.keepDays", value: "900", field: "storage.keepDays"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := schema.ValidateValue(tc.path, json.RawMessage(tc.value))
			if tc.field == "" {
				requireValid(t, err)
				return
			}
			requireFieldViolation(t, err, tc.field)
		})
	}

	t.Run("a collection entry is validated field by field", func(t *testing.T) {
		value := json.RawMessage(`{"files":{"command":"npx","enabled":true,"timeoutSeconds":30}}`)
		requireValid(t, schema.ValidateValue("mcpServers", value))

		tooSlow := json.RawMessage(`{"files":{"command":"npx","timeoutSeconds":3600}}`)
		requireFieldViolation(t, schema.ValidateValue("mcpServers", tooSlow), "mcpServers.timeoutSeconds")

		unknownField := json.RawMessage(`{"files":{"command":"npx","args":[]}}`)
		requireFieldViolation(t, schema.ValidateValue("mcpServers", unknownField), "mcpServers.files.args")
	})

	t.Run("a collection has to be keyed by identifier", func(t *testing.T) {
		requireFieldViolation(t, schema.ValidateValue("mcpServers", json.RawMessage(`[{"command":"npx"}]`)), "mcpServers")
	})

	t.Run("an unknown field is refused", func(t *testing.T) {
		err := schema.ValidateValue("telemetryLevel", json.RawMessage(`3`))
		if err == nil || !strings.Contains(err.Error(), "not in the schema") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("a read only field is refused before the value is read", func(t *testing.T) {
		err := schema.ValidateValue("buildId", json.RawMessage(`"v1"`))
		if err == nil || !strings.Contains(err.Error(), "read only") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("an empty value is refused", func(t *testing.T) {
		requireFieldViolation(t, schema.ValidateValue("telemetry", json.RawMessage(` `)), "telemetry")
	})
}

func TestConfigFieldWritableBy(t *testing.T) {
	schema := reflectTestConfigSchema(t)

	t.Run("a field with write scopes allows only those", func(t *testing.T) {
		field, _ := schema.Field("maxDispatches")
		if !field.WritableBy(CallerScopeLocalCLI) || !field.WritableBy(CallerScopeLocalStudio) {
			t.Fatalf("a local scope should be allowed")
		}
		if field.WritableBy(CallerScopeLocalLeadAgent) {
			t.Fatalf("a lead agent is not in the declared scopes")
		}
	})

	t.Run("a field without write scopes allows every local scope", func(t *testing.T) {
		field, _ := schema.Field("gcIntervalSeconds")
		for _, scope := range []CallerScope{CallerScopeLocalStudio, CallerScopeLocalCLI, CallerScopeLocalLeadAgent} {
			if !field.WritableBy(scope) {
				t.Fatalf("scope %q should be allowed", scope)
			}
		}
	})

	t.Run("a paired device never writes", func(t *testing.T) {
		field, _ := schema.Field("gcIntervalSeconds")
		if field.WritableBy(CallerScopePairedMobile) {
			t.Fatalf("a paired device must never write the config")
		}
	})
}

func TestCallerScope(t *testing.T) {
	assertEnumAccessors(t, callerScopes, CallerScopeValues, CallerScope.IsValid, CallerScope.Validate)

	t.Run("the local scopes are local", func(t *testing.T) {
		for _, scope := range []CallerScope{CallerScopeLocalStudio, CallerScopeLocalCLI, CallerScopeLocalLeadAgent} {
			if !scope.Local() {
				t.Fatalf("scope %q should be local", scope)
			}
		}
		if CallerScopePairedMobile.Local() {
			t.Fatalf("a paired device is not local")
		}
	})
}

// testOrigin returns the origin of a config change that validates as it stands.
func testOrigin() ConfigOrigin {
	return ConfigOrigin{
		Kind:      CallerScopeLocalStudio,
		ClientID:  "studio-window-1",
		SessionID: "sess_1",
	}
}

func TestConfigOriginValidate(t *testing.T) {
	t.Run("an origin validates", func(t *testing.T) {
		requireValid(t, testOrigin().Validate())
	})

	t.Run("the kind, client and session are required", func(t *testing.T) {
		origin := testOrigin()
		origin.Kind = ""
		requireFieldViolation(t, origin.Validate(), "kind")
		origin = testOrigin()
		origin.ClientID = ""
		requireFieldViolation(t, origin.Validate(), "clientId")
		origin = testOrigin()
		origin.SessionID = ""
		requireFieldViolation(t, origin.Validate(), "sessionId")
	})

	t.Run("an unknown kind is refused", func(t *testing.T) {
		origin := testOrigin()
		origin.Kind = "remote-web"
		requireFieldViolation(t, origin.Validate(), "kind")
	})

	t.Run("identifiers carry no whitespace", func(t *testing.T) {
		origin := testOrigin()
		origin.ClientID = "studio window"
		requireFieldViolation(t, origin.Validate(), "clientId")
		origin = testOrigin()
		origin.SessionID = "sess 1"
		requireFieldViolation(t, origin.Validate(), "sessionId")
	})
}

// testConfigPatch returns a patch that validates against the test schema.
func testConfigPatch() ConfigPatch {
	return ConfigPatch{
		ExpectedRevision: 7,
		Origin:           testOrigin(),
		Mutations: []ConfigMutation{
			{Path: "maxDispatches", Op: ConfigMutationSet, Value: json.RawMessage(`4`)},
			{Path: "mcpServers", Key: "files", Op: ConfigMutationSet,
				Value: json.RawMessage(`{"command":"npx","enabled":true,"timeoutSeconds":30}`)},
		},
		Reason: "raise the dispatch ceiling and register a server",
	}
}

func TestConfigPatchValidate(t *testing.T) {
	schema := reflectTestConfigSchema(t)

	t.Run("a patch validates against the schema", func(t *testing.T) {
		requireValid(t, testConfigPatch().Validate())
		requireValid(t, testConfigPatch().ValidateAgainstSchema(schema))
	})

	t.Run("the expected revision is mandatory", func(t *testing.T) {
		patch := testConfigPatch()
		patch.ExpectedRevision = 0
		requireFieldViolation(t, patch.Validate(), "expectedRevision")
		patch.ExpectedRevision = -3
		requireFieldViolation(t, patch.Validate(), "expectedRevision")
	})

	t.Run("an origin is mandatory", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Origin = ConfigOrigin{}
		requireFieldViolation(t, patch.Validate(), "origin")
	})

	t.Run("a patch carries at least one mutation", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = nil
		requireFieldViolation(t, patch.Validate(), "mutations")
	})

	t.Run("a set mutation carries a json value", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "maxDispatches", Op: ConfigMutationSet}}
		requireFieldViolation(t, patch.Validate(), "mutations[0].value")
		patch.Mutations = []ConfigMutation{{Path: "maxDispatches", Op: ConfigMutationSet, Value: json.RawMessage(`{`)}}
		requireFieldViolation(t, patch.Validate(), "mutations[0].value")
	})

	t.Run("a remove mutation names its entry and carries no value", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "mcpServers", Key: "files", Op: ConfigMutationRemove}}
		requireValid(t, patch.Validate())
		requireValid(t, patch.ValidateAgainstSchema(schema))

		patch.Mutations = []ConfigMutation{{Path: "mcpServers", Op: ConfigMutationRemove}}
		requireFieldViolation(t, patch.Validate(), "mutations[0].key")

		patch.Mutations = []ConfigMutation{{Path: "mcpServers", Key: "files", Op: ConfigMutationRemove, Value: json.RawMessage(`1`)}}
		requireFieldViolation(t, patch.Validate(), "mutations[0].value")
	})

	t.Run("the same target touched twice is refused", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = append(patch.Mutations, ConfigMutation{
			Path: "maxDispatches", Op: ConfigMutationSet, Value: json.RawMessage(`5`),
		})
		requireFieldViolation(t, patch.Validate(), "mutations[2]")
	})

	t.Run("an unknown path is refused against the schema", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "telemetryLevel", Op: ConfigMutationSet, Value: json.RawMessage(`1`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].path")
	})

	t.Run("a read only path is refused against the schema", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "buildId", Op: ConfigMutationSet, Value: json.RawMessage(`"v2"`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].path")
	})

	t.Run("a scope outside the write scopes is refused", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Origin.Kind = CallerScopeLocalLeadAgent
		patch.Mutations = []ConfigMutation{{Path: "maxDispatches", Op: ConfigMutationSet, Value: json.RawMessage(`4`)}}
		ve := requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].path")
		if !strings.Contains(ve.Fields[0].Message, "may not write") {
			t.Fatalf("message = %q", ve.Fields[0].Message)
		}
	})

	t.Run("a paired device is refused whatever the field declares", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Origin.Kind = CallerScopePairedMobile
		patch.Mutations = []ConfigMutation{{Path: "gcIntervalSeconds", Op: ConfigMutationSet, Value: json.RawMessage(`600`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].path")
	})

	t.Run("a collection mutation names the entry", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "mcpServers", Op: ConfigMutationSet,
			Value: json.RawMessage(`{"command":"npx"}`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].key")
	})

	t.Run("a key is only for a collection", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "maxDispatches", Key: "primary", Op: ConfigMutationSet, Value: json.RawMessage(`4`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0].key")
	})

	t.Run("a scalar field cannot be removed", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "gcIntervalSeconds", Op: ConfigMutationSet, Value: json.RawMessage(`600`)}}
		requireValid(t, patch.ValidateAgainstSchema(schema))
		patch.Mutations = []ConfigMutation{{Path: "storage", Key: "x", Op: ConfigMutationRemove}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mutations[0]")
	})

	t.Run("a collection entry is validated against its value fields", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "mcpServers", Key: "files", Op: ConfigMutationSet,
			Value: json.RawMessage(`{"command":"npx","timeoutSeconds":9999}`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "mcpServers.timeoutSeconds")
	})

	t.Run("a scalar value out of bounds is refused", func(t *testing.T) {
		patch := testConfigPatch()
		patch.Mutations = []ConfigMutation{{Path: "maxDispatches", Op: ConfigMutationSet, Value: json.RawMessage(`99`)}}
		requireFieldViolation(t, patch.ValidateAgainstSchema(schema), "maxDispatches")
	})

	t.Run("a dry run patch validates the same way", func(t *testing.T) {
		patch := testConfigPatch()
		patch.DryRun = true
		requireValid(t, patch.ValidateAgainstSchema(schema))
	})

	t.Run("a patch survives a json round trip", func(t *testing.T) {
		patch := testConfigPatch()
		out := assertJSONRoundTrip(t, patch)
		requireValid(t, out.ValidateAgainstSchema(schema))
		if out.ExpectedRevision != patch.ExpectedRevision {
			t.Fatalf("round trip lost the revision: %+v", out)
		}
	})
}

func TestConfigPatchResultAndEvent(t *testing.T) {
	result := ConfigPatchResult{
		Revision:         8,
		PreviousRevision: 7,
		Origin:           testOrigin(),
		Applied:          []string{"maxDispatches", "mcpServers.files"},
		ChangedAt:        refTime(),
	}

	t.Run("a patch result validates", func(t *testing.T) {
		requireValid(t, result.Validate())
	})

	t.Run("a result names its revision and origin", func(t *testing.T) {
		broken := result
		broken.Revision = 0
		requireFieldViolation(t, broken.Validate(), "revision")
		broken = result
		broken.Origin = ConfigOrigin{}
		requireFieldViolation(t, broken.Validate(), "origin")
		broken = result
		broken.ChangedAt = zeroRefTime()
		requireFieldViolation(t, broken.Validate(), "changedAt")
	})

	t.Run("a result survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, result)
		requireValid(t, out.Validate())
	})

	event := ConfigChangedEvent{
		Revision:         8,
		PreviousRevision: 7,
		Origin:           testOrigin(),
		Paths:            []string{"maxDispatches"},
		ChangedAt:        refTime(),
	}

	t.Run("a change event carries origin and revision", func(t *testing.T) {
		requireValid(t, event.Validate())

		broken := event
		broken.Origin = ConfigOrigin{}
		requireFieldViolation(t, broken.Validate(), "origin")
		broken = event
		broken.Origin.SessionID = ""
		requireFieldViolation(t, broken.Validate(), "origin")
		broken = event
		broken.Revision = 0
		requireFieldViolation(t, broken.Validate(), "revision")
		broken = event
		broken.Paths = []string{"  "}
		requireFieldViolation(t, broken.Validate(), "paths[0]")
	})

	t.Run("a change event survives a json round trip", func(t *testing.T) {
		out := assertJSONRoundTrip(t, event)
		requireValid(t, out.Validate())
		if out.Origin.Kind != CallerScopeLocalStudio || out.Origin.ClientID != "studio-window-1" {
			t.Fatalf("round trip lost the origin: %+v", out.Origin)
		}
	})
}

func TestConfigRollback(t *testing.T) {
	rollback := ConfigRollback{
		ExpectedRevision: 9,
		TargetRevision:   7,
		Origin:           testOrigin(),
		Reason:           "the new bounds broke the dispatch loop",
	}

	t.Run("a rollback validates", func(t *testing.T) {
		requireValid(t, rollback.Validate())
	})

	t.Run("both revisions are required", func(t *testing.T) {
		broken := rollback
		broken.ExpectedRevision = 0
		requireFieldViolation(t, broken.Validate(), "expectedRevision")
		broken = rollback
		broken.TargetRevision = 0
		requireFieldViolation(t, broken.Validate(), "targetRevision")
	})

	t.Run("a rollback never targets a newer revision", func(t *testing.T) {
		broken := rollback
		broken.TargetRevision = 12
		requireFieldViolation(t, broken.Validate(), "targetRevision")
	})

	t.Run("a rollback keeps the history append only", func(t *testing.T) {
		result := ConfigRollbackResult{
			Revision:       10,
			TargetRevision: 7,
			Origin:         testOrigin(),
			RestoredAt:     refTime(),
		}
		requireValid(t, result.Validate())
		if result.Revision <= result.TargetRevision {
			t.Fatalf("a rollback writes a new revision")
		}
		broken := result
		broken.Revision = 0
		requireFieldViolation(t, broken.Validate(), "revision")
		broken = result
		broken.TargetRevision = 0
		requireFieldViolation(t, broken.Validate(), "targetRevision")
		broken = result
		broken.RestoredAt = zeroRefTime()
		requireFieldViolation(t, broken.Validate(), "restoredAt")

		out := assertJSONRoundTrip(t, result)
		requireValid(t, out.Validate())
	})
}

func TestConfigMutationOps(t *testing.T) {
	assertEnumAccessors(t, configMutationOps, ConfigMutationOpValues,
		ConfigMutationOp.IsValid, ConfigMutationOp.Validate)
}

func TestConfigFieldTypes(t *testing.T) {
	assertEnumAccessors(t, configFieldTypes, ConfigFieldTypeValues,
		ConfigFieldType.IsValid, ConfigFieldType.Validate)
}

func TestConfigFieldValidateRules(t *testing.T) {
	t.Run("a string field may carry length, pattern and a default", func(t *testing.T) {
		field := ConfigField{
			Path: "root", Name: "root", Type: ConfigFieldString,
			MaxLength: 32, Pattern: "^/", Default: json.RawMessage(`"/data"`),
		}
		requireValid(t, field.Validate())
	})

	t.Run("a secret field is L3", func(t *testing.T) {
		field := ConfigField{Path: "token", Name: "token", Type: ConfigFieldString, Secret: true, Sensitivity: DataSensitivitySensitive}
		requireFieldViolation(t, field.Validate(), "sensitivity")
		field.Sensitivity = DataSensitivitySecret
		requireValid(t, field.Validate())
	})

	t.Run("a collection has to be keyed", func(t *testing.T) {
		field := ConfigField{Path: "servers", Name: "servers", Type: ConfigFieldCollection, ValueType: ConfigFieldString}
		requireFieldViolation(t, field.Validate(), "keyed")
	})

	t.Run("bounds of a numeric field are ordered", func(t *testing.T) {
		low, high := 5.0, 1.0
		field := ConfigField{Path: "limit", Name: "limit", Type: ConfigFieldInt, Minimum: &low, Maximum: &high}
		requireFieldViolation(t, field.Validate(), "minimum")
	})

	t.Run("an enum needs unique values", func(t *testing.T) {
		field := ConfigField{Path: "level", Name: "level", Type: ConfigFieldEnum, Enum: []string{"info", "info"}}
		requireFieldViolation(t, field.Validate(), "enum[1]")
		field = ConfigField{Path: "level", Name: "level", Type: ConfigFieldEnum, Enum: []string{"info", " "}}
		requireFieldViolation(t, field.Validate(), "enum[1]")
	})

	t.Run("a nested field lives under its parent path", func(t *testing.T) {
		field := ConfigField{
			Path: "storage", Name: "storage", Type: ConfigFieldObject,
			Fields: []ConfigField{{Path: "other.root", Name: "root", Type: ConfigFieldString}},
		}
		requireFieldViolation(t, field.Validate(), "fields[0].path")
	})

	t.Run("an invalid pattern is refused", func(t *testing.T) {
		field := ConfigField{Path: "address", Name: "address", Type: ConfigFieldString, Pattern: "([a-z"}
		requireFieldViolation(t, field.Validate(), "pattern")
	})

	t.Run("a schema needs a name and clean paths", func(t *testing.T) {
		requireFieldViolation(t, ConfigSchema{}.Validate(), "name")
		schema := ConfigSchema{
			Name:   "honeycomb.config",
			Fields: []ConfigField{{Path: "storage..root", Name: "root", Type: ConfigFieldString}},
		}
		requireFieldViolation(t, schema.Validate(), "fields[0].path")
	})
}
