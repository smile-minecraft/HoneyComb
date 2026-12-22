package ccswitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
)

// Test secrets. They are only ever used inside t.TempDir() fixtures and every
// assertion below proves none of them leaves the package unmasked.
const (
	testClaudeAPIKey     = "sk-ant-api03-fixture-claude-aaaa1111bbbb2222cccc3333"
	testClaudeOAuthToken = "sk-ant-oat01-fixture-claude-zzzz9999yyyy8888xxxx7777"
	testCodexAPIKey      = "sk-proj-fixture-codex-111122223333444455556666"
	testOpenCodeKey      = "oc-key-fixture-opencode-777788889999000011112222"
)

// forbiddenEmojiRanges and forbiddenEmojiCodePoints mirror the repository-wide
// zero-emoji guard so a snapshot test fails the same way the host would.
var forbiddenEmojiRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

var forbiddenEmojiCodePoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {},
	0xFE0F: {},
}

// containsSystemEmoji reports whether value carries a code point the zero-emoji
// rule forbids.
func containsSystemEmoji(value string) bool {
	for _, r := range value {
		if _, forbidden := forbiddenEmojiCodePoints[r]; forbidden {
			return true
		}
		for _, span := range forbiddenEmojiRanges {
			if r >= span[0] && r <= span[1] {
				return true
			}
		}
	}
	return false
}

// writeTestFile writes one fixture file, creating its directory.
func writeTestFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("creating %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// mustJSON encodes a fixture.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encoding fixture: %v", err)
	}
	return encoded
}

// mustSettings builds one settings_config from a map.
func mustSettings(t *testing.T, value map[string]any) SettingsConfig {
	t.Helper()
	config, err := SettingsConfigFrom(value)
	if err != nil {
		t.Fatalf("SettingsConfigFrom() error = %v", err)
	}
	return config
}

// mustReader builds a reader or fails.
func mustReader(t *testing.T, opts Options) *Reader {
	t.Helper()
	reader, err := NewReader(opts)
	if err != nil {
		t.Fatalf("NewReader() error = %v", err)
	}
	return reader
}

// claudeSubscriptionFixture is a Claude consumer subscription login: an OAuth
// account plus a token with the Anthropic OAuth prefix.
func claudeSubscriptionFixture() map[string]any {
	return map[string]any{
		"id":         "claude-official",
		"app_type":   "claude",
		"name":       "Claude Official",
		"category":   "official",
		"sort_index": 0,
		"settings_config": map[string]any{
			"oauthAccount": map[string]any{"emailAddress": "operator@example.com"},
			"env":          map[string]any{"ANTHROPIC_AUTH_TOKEN": testClaudeOAuthToken},
		},
		"is_current": true,
	}
}

// claudeGatewayFixture is a third-party Claude gateway that carries an API key.
func claudeGatewayFixture() map[string]any {
	return map[string]any{
		"id":                "claude-gateway",
		"app_type":          "claude",
		"name":              "Anthropic Gateway",
		"category":          "third_party",
		"website_url":       "https://gateway.example.com",
		"sort_index":        2,
		"in_failover_queue": true,
		"settings_config": map[string]any{
			"env": map[string]any{
				"ANTHROPIC_API_KEY":  testClaudeAPIKey,
				"ANTHROPIC_BASE_URL": "https://operator:example-pass@gateway.example.com/api?token=leak#frag",
			},
		},
	}
}

// codexSubscriptionFixture is a Codex subscription login.
func codexSubscriptionFixture() map[string]any {
	return map[string]any{
		"id":         "codex-official",
		"app_type":   "codex",
		"name":       "Codex Official",
		"category":   "official",
		"sort_index": 0,
		"settings_config": map[string]any{
			"auth_mode": "oauth",
			"env":       map[string]any{"OPENAI_BASE_URL": "https://chatgpt.com/backend-api/codex"},
		},
	}
}

// codexAPIKeyFixture is a Codex provider with an explicit API key.
func codexAPIKeyFixture() map[string]any {
	return map[string]any{
		"id":         "codex-api",
		"app_type":   "codex",
		"name":       "Codex API",
		"category":   "third_party",
		"sort_index": 1,
		"settings_config": map[string]any{
			"env": map[string]any{"OPENAI_API_KEY": testCodexAPIKey},
		},
	}
}

// geminiSubscriptionFixture is a Gemini consumer subscription.
func geminiSubscriptionFixture() map[string]any {
	return map[string]any{
		"id":       "gemini-official",
		"app_type": "gemini",
		"name":     "Gemini AI Ultra",
		"category": "official",
		"settings_config": map[string]any{
			"oauthAccount": map[string]any{"emailAddress": "operator@example.com"},
		},
	}
}

// writeConfigDir writes one fake CC Switch data directory into t.TempDir().
func writeConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	settings := map[string]any{
		"schema_version": 2,
		"language":       "en",
		"theme":          "system",
		"current":        map[string]string{"codex": "codex-official"},
		"providers": map[string]any{
			"claude": map[string]any{
				"current":   "claude-official",
				"providers": []any{claudeSubscriptionFixture(), claudeGatewayFixture()},
			},
			"codex": []any{codexSubscriptionFixture(), codexAPIKeyFixture()},
		},
	}
	writeTestFile(t, filepath.Join(dir, SettingsFileName), mustJSON(t, settings))

	liveState := map[string]any{
		"schema_version": 1,
		"updated_at":     "2025-01-02T03:04:05Z",
		"apps": map[string]any{
			"claude": map[string]any{
				"provider_id":   "claude-official",
				"provider_name": "Claude Official",
				"config_path":   filepath.Join(dir, "claude-live.json"),
				"applied_at":    "2025-01-02T03:04:05Z",
				"temp_mode":     false,
			},
		},
	}
	writeTestFile(t, filepath.Join(dir, LiveStateFileName), mustJSON(t, liveState))

	export := map[string]any{
		"gemini": map[string]any{"providers": []any{geminiSubscriptionFixture()}},
		"opencode": []any{map[string]any{
			"id":       "opencode-key",
			"name":     "OpenCode Gateway",
			"category": "third_party",
			"settings_config": map[string]any{
				"provider": map[string]any{
					"opencode": map[string]any{"options": map[string]any{"apiKey": testOpenCodeKey}},
				},
			},
		}},
	}
	writeTestFile(t, filepath.Join(dir, ProvidersFileName), mustJSON(t, export))
	return dir
}

// findRecord returns the record with the given app type and id.
func findRecord(t *testing.T, set *ProviderSet, appType, id string) ProviderRecord {
	t.Helper()
	for _, record := range set.Records {
		if record.AppType == appType && record.ID == id {
			return record
		}
	}
	t.Fatalf("record %s/%s not found in %+v", appType, id, set.Records)
	return ProviderRecord{}
}

// findCandidate returns the candidate with the given app type and provider id.
func findCandidate(t *testing.T, candidates []ImportCandidate, appType, providerID string) ImportCandidate {
	t.Helper()
	for _, candidate := range candidates {
		if candidate.AppType == appType && candidate.ProviderID == providerID {
			return candidate
		}
	}
	t.Fatalf("candidate %s/%s not found", appType, providerID)
	return ImportCandidate{}
}

// TestPluginManifestPassesHostValidation proves the shipped plugin.toml is a
// descriptor the plugin host accepts, and that it declares no emoji and no
// permission beyond the two classes the plugin needs.
func TestPluginManifestPassesHostValidation(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, plugins.ManifestFileName))
	if err != nil {
		t.Fatalf("reading %s: %v", plugins.ManifestFileName, err)
	}
	if containsSystemEmoji(string(raw)) {
		t.Fatal("plugin.toml contains a system emoji")
	}

	manifest, err := plugins.ParseManifest(dir, raw)
	if err != nil {
		t.Fatalf("plugins.ParseManifest() error = %v", err)
	}
	loaded, err := plugins.LoadManifest(dir)
	if err != nil {
		t.Fatalf("plugins.LoadManifest() error = %v", err)
	}

	if manifest.ID != "cc-switch" || loaded.ID != "cc-switch" {
		t.Fatalf("plugin id = %q, want \"cc-switch\"", manifest.ID)
	}
	if string(manifest.Runtime) != "sobek" {
		t.Fatalf("runtime = %q, want \"sobek\"", manifest.Runtime)
	}
	if manifest.Entry != "index.js" {
		t.Fatalf("entry = %q, want \"index.js\"", manifest.Entry)
	}
	if manifest.Version != "0.1.0" {
		t.Fatalf("version = %q, want \"0.1.0\"", manifest.Version)
	}
	if got := manifest.Contributes; len(got.Channels) != 1 || len(got.Surfaces) != 1 ||
		len(got.UsageActions) != 1 || len(got.Commands) != 3 {
		t.Fatalf("contributes were not decoded as expected: %+v", got)
	}
	if len(manifest.Permissions.HiveWork) != 0 {
		t.Fatalf("hiveWork permissions = %v, want none", manifest.Permissions.HiveWork)
	}
	if len(manifest.Permissions.Network) != 0 {
		t.Fatalf("network permissions = %v, want none", manifest.Permissions.Network)
	}
	if len(manifest.Permissions.Workspace) != 1 || manifest.Permissions.Workspace[0] != "workspace.read" {
		t.Fatalf("workspace permissions = %v, want [workspace.read]", manifest.Permissions.Workspace)
	}
	if !hasPermission(manifest.Permissions.UI, "ui.render") {
		t.Fatalf("ui permissions = %v, want ui.render", manifest.Permissions.UI)
	}

	commandIDs := make(map[string]struct{}, len(manifest.Contributes.Commands))
	for _, command := range manifest.Contributes.Commands {
		commandIDs[command.ID] = struct{}{}
		if containsSystemEmoji(command.ID + command.Title + command.Category + command.Keybinding) {
			t.Fatalf("command %q carries a system emoji", command.ID)
		}
	}
	for _, channel := range manifest.Contributes.Channels {
		if containsSystemEmoji(channel.ID + channel.Section + channel.Title) {
			t.Fatalf("channel %q carries a system emoji", channel.ID)
		}
	}
	for _, surface := range manifest.Contributes.Surfaces {
		if containsSystemEmoji(surface.ID + surface.Title + surface.Shortcut) {
			t.Fatalf("surface %q carries a system emoji", surface.ID)
		}
	}
	for _, action := range manifest.Contributes.UsageActions {
		if containsSystemEmoji(action.ID + action.Section + action.Title + action.Command) {
			t.Fatalf("usage action %q carries a system emoji", action.ID)
		}
		if _, ok := commandIDs[action.Command]; !ok {
			t.Fatalf("usage action %q points at command %q which is not contributed", action.ID, action.Command)
		}
	}

	for _, asset := range []string{manifest.Entry, manifest.Contributes.Channels[0].Icon} {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(asset)))
		if err != nil {
			t.Fatalf("asset %q is missing: %v", asset, err)
		}
		if info.IsDir() {
			t.Fatalf("asset %q is a directory", asset)
		}
	}
}

// hasPermission reports whether values contains want.
func hasPermission(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestPluginEntryScriptRunsInSobekSandbox proves the shipped index.js loads in
// the hardened sobek runtime, answers every contributed command, and renders a
// declarative tree the host accepts.
func TestPluginEntryScriptRunsInSobekSandbox(t *testing.T) {
	root := installPluginForHost(t)
	ctx := context.Background()
	host, err := plugins.NewHost(plugins.Options{
		UserRoot: root,
		Sandbox:  plugins.SandboxLimits{Timeout: 3 * time.Second},
	})
	if err != nil {
		t.Fatalf("plugins.NewHost() error = %v", err)
	}
	t.Cleanup(func() { _ = host.Close(ctx) })

	report, err := host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if len(report.Loaded) != 1 || report.Loaded[0] != PluginID {
		t.Fatalf("LoadAll() loaded = %v blocked = %v rejected = %v", report.Loaded, report.Blocked, report.Rejected)
	}
	if err := host.Enable(ctx, PluginID); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}

	for _, commandID := range []string{"cc-switch.inspect", "cc-switch.export", "cc-switch.policy"} {
		payload := mustJSON(t, map[string]any{"snapshot": map[string]any{
			"totalProviders": 6, "importableCount": 3, "acpOnlyCount": 2, "oauthDirectAndAcpCount": 1,
		}, "includeSecrets": false})
		result, err := host.InvokeCommand(ctx, commandID, payload)
		if err != nil {
			t.Fatalf("InvokeCommand(%q) error = %v", commandID, err)
		}
		if !strings.Contains(string(result), commandID) {
			t.Fatalf("InvokeCommand(%q) result = %s", commandID, result)
		}
		if containsSystemEmoji(string(result)) {
			t.Fatalf("InvokeCommand(%q) result carries a system emoji: %s", commandID, result)
		}
	}

	exported, err := host.InvokeCommand(ctx, "cc-switch.export", mustJSON(t, map[string]any{
		"snapshot":       map[string]any{"totalProviders": 1},
		"includeSecrets": true,
	}))
	if err != nil {
		t.Fatalf("InvokeCommand(cc-switch.export) error = %v", err)
	}
	var exportResult struct {
		Action         string `json:"action"`
		IncludeSecrets bool   `json:"includeSecrets"`
	}
	if err := json.Unmarshal(exported, &exportResult); err != nil {
		t.Fatalf("decoding export result: %v", err)
	}
	if exportResult.Action != "export" || !exportResult.IncludeSecrets {
		t.Fatalf("export result = %+v", exportResult)
	}

	unknown, err := host.InvokeCommand(ctx, "cc-switch.policy", nil)
	if err != nil {
		t.Fatalf("InvokeCommand(cc-switch.policy) error = %v", err)
	}
	var policyResult struct {
		Action   string   `json:"action"`
		Policies []string `json:"policies"`
	}
	if err := json.Unmarshal(unknown, &policyResult); err != nil {
		t.Fatalf("decoding policy result: %v", err)
	}
	if policyResult.Action != "policy" || len(policyResult.Policies) != 3 {
		t.Fatalf("policy result = %+v", policyResult)
	}

	snapshotPayload := mustJSON(t, map[string]any{"snapshot": map[string]any{
		"totalProviders":         2,
		"importableCount":        1,
		"acpOnlyCount":           1,
		"oauthDirectAndAcpCount": 0,
		"liveConfigsPresent":     1,
		"warnings":               []string{"settings.json was not found"},
		"candidates": []map[string]any{
			{"appType": "claude", "name": "Claude Official", "policy": "acp_only"},
			{"appType": "codex", "name": "Codex API", "policy": "direct_key", "maskedKey": "sk-p****6666"},
		},
		"liveConfigs": map[string]any{
			"configured": true,
			"configs": []map[string]any{
				{"appType": "claude", "exists": true},
				{"appType": "codex", "exists": false},
			},
		},
	}})
	node, err := host.RenderSurface(ctx, "cc-switch-surface", snapshotPayload)
	if err != nil {
		t.Fatalf("RenderSurface() error = %v", err)
	}
	if node.ID != "cc-switch.snapshot" || node.Type != "stack" || len(node.Children) == 0 {
		t.Fatalf("RenderSurface() node = %+v", node)
	}
	rendered, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("encoding rendered node: %v", err)
	}
	if containsSystemEmoji(string(rendered)) {
		t.Fatalf("rendered surface carries a system emoji: %s", rendered)
	}
}

// installPluginForHost copies the shipped plugin files into a temporary user
// plugin root and returns it.
func installPluginForHost(t *testing.T) string {
	t.Helper()
	source, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	root := t.TempDir()
	target := filepath.Join(root, PluginID)
	for _, relative := range []string{"plugin.toml", "index.js", "assets/icon.svg"} {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("reading %s: %v", relative, err)
		}
		writeTestFile(t, filepath.Join(target, filepath.FromSlash(relative)), data)
	}
	return root
}

// TestReaderLoadsEveryDocument proves settings.json, live-state.json and
// providers.json are parsed, merged and marked current.
func TestReaderLoadsEveryDocument(t *testing.T) {
	dir := writeConfigDir(t)
	reader := mustReader(t, Options{ConfigDir: dir})

	set, err := reader.LoadProviders(context.Background())
	if err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	if got, want := len(set.Records), 6; got != want {
		t.Fatalf("records = %d, want %d (%+v)", got, want, set.Records)
	}
	if got, want := strings.Join(set.Sources, ","), "settings.json,providers.json"; got != want {
		t.Fatalf("sources = %q, want %q", got, want)
	}
	if len(set.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", set.Warnings)
	}
	if set.LiveState == nil || set.LiveState.CurrentProviderID("claude") != "claude-official" {
		t.Fatalf("live state = %+v", set.LiveState)
	}

	official := findRecord(t, set, AppClaude, "claude-official")
	if !official.IsCurrent {
		t.Fatal("claude-official should be current")
	}
	if official.Settings()["oauthAccount"] == nil {
		t.Fatalf("claude-official settings were not decoded: %v", official.Settings())
	}
	gateway := findRecord(t, set, AppClaude, "claude-gateway")
	if gateway.IsCurrent {
		t.Fatal("claude-gateway must not be current")
	}
	if !gateway.InFailoverQueue {
		t.Fatal("claude-gateway should be in the failover queue")
	}
	if got := findRecord(t, set, AppCodex, "codex-official"); !got.IsCurrent {
		t.Fatal("codex-official should be current through the settings current map")
	}

	opencode := findRecord(t, set, AppOpenCode, "opencode-key")
	if opencode.AppType != AppOpenCode {
		t.Fatalf("opencode app type = %q, want %q", opencode.AppType, AppOpenCode)
	}
	if got, want := findRecord(t, set, AppGemini, "gemini-official").Name, "Gemini AI Ultra"; got != want {
		t.Fatalf("gemini name = %q, want %q", got, want)
	}

	// Records must be ordered deterministically: claude, codex, gemini, opencode.
	order := make([]string, 0, len(set.Records))
	for _, record := range set.Records {
		order = append(order, record.AppType+"/"+record.ID)
	}
	want := "claude/claude-official,claude/claude-gateway,codex/codex-official,codex/codex-api,gemini/gemini-official,opencode/opencode-key"
	if got := strings.Join(order, ","); got != want {
		t.Fatalf("record order = %q, want %q", got, want)
	}
}

// TestReaderAcceptsSettingsConfigAsJSONString proves the escaped string shape
// CC Switch older versions write decodes the same way as an inline object.
func TestReaderAcceptsSettingsConfigAsJSONString(t *testing.T) {
	encoded := mustJSON(t, "{\"env\":{\"ANTHROPIC_API_KEY\":\""+testClaudeAPIKey+"\"}}")
	document := mustJSON(t, map[string]any{
		"id":              "escaped",
		"app_type":        "claude",
		"name":            "Escaped Provider",
		"settings_config": json.RawMessage(encoded),
	})
	var record ProviderRecord
	if err := json.Unmarshal(document, &record); err != nil {
		t.Fatalf("decoding escaped settings_config: %v", err)
	}
	raw := record.SettingsConfig.Raw()
	if len(raw) == 0 || raw[0] != '{' {
		t.Fatalf("settings_config raw = %q, want a JSON object", raw)
	}
	env, ok := record.Settings()["env"].(map[string]any)
	if !ok {
		t.Fatalf("settings_config env = %v, want an object", record.Settings()["env"])
	}
	if env["ANTHROPIC_API_KEY"] != testClaudeAPIKey {
		t.Fatalf("settings_config env = %v", env)
	}
	classification := Classify(record)
	if classification.Policy != AuthPolicyDirectKey {
		t.Fatalf("policy = %q, want %q", classification.Policy, AuthPolicyDirectKey)
	}

	var nullRecord ProviderRecord
	if err := json.Unmarshal([]byte("{\"id\":\"x\",\"settings_config\":null}"), &nullRecord); err != nil {
		t.Fatalf("decoding null settings_config: %v", err)
	}
	if !nullRecord.SettingsConfig.IsEmpty() {
		t.Fatal("null settings_config should decode to an empty payload")
	}
	var badRecord ProviderRecord
	if err := json.Unmarshal([]byte("{\"id\":\"x\",\"settings_config\":42}"), &badRecord); err == nil {
		t.Fatal("decoding a numeric settings_config should fail")
	}
}

// TestProviderCollectionAcceptsEveryShape covers the three shapes CC Switch has
// written for one application's providers.
func TestProviderCollectionAcceptsEveryShape(t *testing.T) {
	arrayJSON := "[{\"id\":\"b\",\"name\":\"Bee\",\"sort_index\":2},{\"id\":\"a\",\"name\":\"Ant\",\"sort_index\":1}]"
	envelopeJSON := "{\"current\":\"b\",\"providers\":[{\"id\":\"b\",\"name\":\"Bee\"}]}"
	mapJSON := "{\"c\":{\"name\":\"Cat\"},\"a\":{\"id\":\"a\",\"name\":\"Ant\"}}"

	cases := []struct {
		name     string
		document string
		want     []string
		current  string
	}{
		{name: "array", document: arrayJSON, want: []string{"a", "b"}},
		{name: "envelope", document: envelopeJSON, want: []string{"b"}, current: "b"},
		{name: "id map", document: mapJSON, want: []string{"a", "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			collection := ProviderCollection{}
			if err := json.Unmarshal([]byte(tc.document), &collection); err != nil {
				t.Fatalf("UnmarshalJSON() error = %v", err)
			}
			ids := make([]string, 0, len(collection.Providers))
			for _, record := range collection.Providers {
				ids = append(ids, record.ID)
			}
			if got, want := strings.Join(ids, ","), strings.Join(tc.want, ","); got != want {
				t.Fatalf("ids = %q, want %q", got, want)
			}
			if collection.Current != tc.current {
				t.Fatalf("current = %q, want %q", collection.Current, tc.current)
			}
		})
	}
	if err := json.Unmarshal([]byte("\"nope\""), &ProviderCollection{}); err == nil {
		t.Fatal("a string providers list should be refused")
	}
}

// TestProviderExportShapes covers the three shapes providers.json has taken.
func TestProviderExportShapes(t *testing.T) {
	bare := "[{\"id\":\"x\",\"app_type\":\"claude\",\"name\":\"X\"}]"
	envelope := "{\"app\":\"codex\",\"providers\":[{\"id\":\"y\",\"name\":\"Y\"}]}"
	appKeyed := "{\"claude\":[{\"id\":\"z\",\"name\":\"Z\"}]}"

	records, err := parseProviderExport([]byte(bare))
	if err != nil || len(records) != 1 || records[0].AppType != AppClaude {
		t.Fatalf("bare export = %+v, err = %v", records, err)
	}
	records, err = parseProviderExport([]byte(envelope))
	if err != nil || len(records) != 1 || records[0].AppType != AppCodex {
		t.Fatalf("envelope export = %+v, err = %v", records, err)
	}
	records, err = parseProviderExport([]byte(appKeyed))
	if err != nil || len(records) != 1 || records[0].AppType != AppClaude {
		t.Fatalf("app keyed export = %+v, err = %v", records, err)
	}
	if _, err := parseProviderExport([]byte("not json")); !errors.Is(err, ErrMalformed) {
		t.Fatalf("parseProviderExport() error = %v, want ErrMalformed", err)
	}
}

// TestReaderRejectsUnsafeAndOversizedDocuments proves the reader fails closed
// on symlinks, oversized files and corrupt JSON.
func TestReaderRejectsUnsafeAndOversizedDocuments(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(t.TempDir(), "real.json")
		writeTestFile(t, real, []byte("{}"))
		if err := os.Symlink(real, filepath.Join(dir, SettingsFileName)); err != nil {
			t.Skipf("symlinks are unavailable on this platform: %v", err)
		}
		reader := mustReader(t, Options{ConfigDir: dir})
		if _, err := reader.LoadSettings(); !errors.Is(err, ErrUnsafeFile) {
			t.Fatalf("LoadSettings() error = %v, want ErrUnsafeFile", err)
		}
	})

	t.Run("directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, SettingsFileName), 0o755); err != nil {
			t.Fatalf("creating directory: %v", err)
		}
		reader := mustReader(t, Options{ConfigDir: dir})
		if _, err := reader.LoadSettings(); !errors.Is(err, ErrUnsafeFile) {
			t.Fatalf("LoadSettings() error = %v, want ErrUnsafeFile", err)
		}
	})

	t.Run("oversized", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, SettingsFileName), bytes.Repeat([]byte("a"), 512))
		reader := mustReader(t, Options{ConfigDir: dir, MaxFileBytes: 128})
		if _, err := reader.LoadSettings(); !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("LoadSettings() error = %v, want ErrFileTooLarge", err)
		}
		if reader.MaxFileBytes() != 128 {
			t.Fatalf("MaxFileBytes() = %d, want 128", reader.MaxFileBytes())
		}
	})

	t.Run("malformed", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, SettingsFileName), []byte("this is not json"))
		reader := mustReader(t, Options{ConfigDir: dir})
		if _, err := reader.LoadSettings(); !errors.Is(err, ErrMalformed) {
			t.Fatalf("LoadSettings() error = %v, want ErrMalformed", err)
		}
		if _, err := reader.LoadProviders(context.Background()); !errors.Is(err, ErrMalformed) {
			t.Fatalf("LoadProviders() error = %v, want ErrMalformed", err)
		}
	})

	t.Run("empty document", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, SettingsFileName), []byte("   "))
		reader := mustReader(t, Options{ConfigDir: dir})
		if _, err := reader.LoadSettings(); !errors.Is(err, ErrMalformed) {
			t.Fatalf("LoadSettings() error = %v, want ErrMalformed", err)
		}
	})
}

// TestReaderReportsMissingDocumentsAsWarnings proves a fresh CC Switch
// directory is not an error: it yields warnings and no providers.
func TestReaderReportsMissingDocumentsAsWarnings(t *testing.T) {
	reader := mustReader(t, Options{ConfigDir: t.TempDir()})
	if _, err := reader.LoadSettings(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadSettings() error = %v, want ErrNotFound", err)
	}
	if _, err := reader.LoadLiveState(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadLiveState() error = %v, want ErrNotFound", err)
	}
	set, err := reader.LoadProviders(context.Background())
	if err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	if len(set.Records) != 0 || len(set.Sources) != 0 {
		t.Fatalf("set = %+v, want an empty set", set)
	}
	if len(set.Warnings) != 2 {
		t.Fatalf("warnings = %v, want one per missing document", set.Warnings)
	}
}

// TestNewReaderValidatesInjectedPaths proves every injected path must be
// absolute, so the reader never resolves against an implicit home directory.
func TestNewReaderValidatesInjectedPaths(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{name: "empty config dir", opts: Options{}},
		{name: "relative config dir", opts: Options{ConfigDir: ".cc-switch"}},
		{name: "relative home dir", opts: Options{ConfigDir: t.TempDir(), HomeDir: "home"}},
		{name: "escaping db path", opts: Options{ConfigDir: t.TempDir(), DBPath: "../cc-switch.db"}},
		{name: "nested db path", opts: Options{ConfigDir: t.TempDir(), DBPath: "nested/cc-switch.db"}},
		{name: "relative live config", opts: Options{ConfigDir: t.TempDir(), LiveConfigs: LiveConfigPaths{Claude: ".claude/settings.json"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewReader(tc.opts); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("NewReader() error = %v, want ErrInvalidPath", err)
			}
		})
	}

	dir := t.TempDir()
	reader := mustReader(t, Options{ConfigDir: dir})
	if got, want := reader.ConfigDir(), dir; got != want {
		t.Fatalf("ConfigDir() = %q, want %q", got, want)
	}
	if got, want := reader.DatabasePath(), filepath.Join(dir, DatabaseFileName); got != want {
		t.Fatalf("DatabasePath() = %q, want %q", got, want)
	}
	if reader.MaxFileBytes() != DefaultMaxFileBytes {
		t.Fatalf("MaxFileBytes() = %d, want %d", reader.MaxFileBytes(), DefaultMaxFileBytes)
	}
}

// stubDBReader is a DBReader that records the path it was asked to read.
type stubDBReader struct {
	records []ProviderRecord
	err     error
	paths   []string
	calls   int
}

// ReadProviders implements DBReader.
func (s *stubDBReader) ReadProviders(_ context.Context, dbPath string) ([]ProviderRecord, error) {
	s.calls++
	s.paths = append(s.paths, dbPath)
	if s.err != nil {
		return nil, s.err
	}
	return s.records, nil
}

// TestLoadProvidersWithInjectedDBReader proves the pluggable DBReader interface
// merges cc-switch.db without this package depending on a SQL driver.
func TestLoadProvidersWithInjectedDBReader(t *testing.T) {
	dir := writeConfigDir(t)
	reader := mustReader(t, Options{ConfigDir: dir})
	if _, err := reader.LoadProviders(context.Background()); err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	stub := &stubDBReader{records: []ProviderRecord{
		{
			ID:             "claude-db",
			AppType:        "claude",
			Name:           "Claude DB Only",
			SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"ANTHROPIC_API_KEY": "sk-ant-api03-fixture-dbstub-dddd4444eeee5555ffff6666"}}),
		},
		{ID: "claude-gateway", AppType: "claude", Notes: "managed by cc-switch"},
	}}
	reader = mustReader(t, Options{ConfigDir: dir, DBReader: stub})
	set, err := reader.LoadProviders(context.Background())
	if err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("DBReader calls = %d, want 1", stub.calls)
	}
	if got, want := stub.paths[0], filepath.Join(dir, DatabaseFileName); got != want {
		t.Fatalf("DBReader path = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(set.Sources, ","), DatabaseFileName) {
		t.Fatalf("sources = %v, want %s", set.Sources, DatabaseFileName)
	}
	fromDB := findRecord(t, set, AppClaude, "claude-db")
	if fromDB.Name != "Claude DB Only" {
		t.Fatalf("claude-db record = %+v", fromDB)
	}
	if classification := Classify(fromDB); classification.Policy != AuthPolicyDirectKey {
		t.Fatalf("claude-db policy = %q, want %q", classification.Policy, AuthPolicyDirectKey)
	}
	merged := findRecord(t, set, AppClaude, "claude-gateway")
	if merged.Notes != "managed by cc-switch" {
		t.Fatalf("merged notes = %q, want the value from cc-switch.db", merged.Notes)
	}
	if merged.Name != "Anthropic Gateway" {
		t.Fatalf("merged name = %q, want the value from settings.json", merged.Name)
	}

	t.Run("reader failure surfaces", func(t *testing.T) {
		failing := &stubDBReader{err: errors.New("disk is on fire")}
		reader := mustReader(t, Options{ConfigDir: dir, DBReader: failing})
		_, err := reader.LoadProviders(context.Background())
		if err == nil || !strings.Contains(err.Error(), "cc-switch.db") {
			t.Fatalf("LoadProviders() error = %v, want a cc-switch.db failure", err)
		}
	})

	t.Run("function adapter", func(t *testing.T) {
		adapter := DBReaderFunc(func(_ context.Context, _ string) ([]ProviderRecord, error) {
			return []ProviderRecord{{ID: "codex-db", AppType: "codex", Name: "Codex DB"}}, nil
		})
		reader := mustReader(t, Options{ConfigDir: dir, DBReader: adapter})
		set, err := reader.LoadProviders(context.Background())
		if err != nil {
			t.Fatalf("LoadProviders() error = %v", err)
		}
		if got := findRecord(t, set, AppCodex, "codex-db"); got.Name != "Codex DB" {
			t.Fatalf("codex-db record = %+v", got)
		}
	})

	t.Run("absolute db path", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "custom.db")
		stub := &stubDBReader{}
		reader := mustReader(t, Options{ConfigDir: dir, DBPath: other, DBReader: stub})
		if _, err := reader.LoadProviders(context.Background()); err != nil {
			t.Fatalf("LoadProviders() error = %v", err)
		}
		if stub.paths[0] != other {
			t.Fatalf("DBReader path = %q, want %q", stub.paths[0], other)
		}
	})
}

// TestDetectLiveConfigs proves detection is a read-only stat of injected paths
// and never guesses at a real home directory.
func TestDetectLiveConfigs(t *testing.T) {
	dir := writeConfigDir(t)
	home := t.TempDir()
	writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), []byte("{\"oauthAccount\":{}}"))
	writeTestFile(t, filepath.Join(home, ".opencode", "opencode.json"), []byte("{}"))

	reader := mustReader(t, Options{ConfigDir: dir, HomeDir: home})
	report := reader.DetectLiveConfigs()
	if !report.Configured {
		t.Fatal("live config detection should be configured")
	}
	if got, want := len(report.Configs), 3; got != want {
		t.Fatalf("configs = %d, want %d", got, want)
	}
	if report.Present != 2 {
		t.Fatalf("present = %d, want 2 (%+v)", report.Present, report.Configs)
	}
	byApp := make(map[string]LiveConfigState, len(report.Configs))
	for _, config := range report.Configs {
		byApp[config.AppType] = config
	}
	if !byApp[AppClaude].Exists || byApp[AppClaude].Bytes == 0 || byApp[AppClaude].ModifiedAt == "" {
		t.Fatalf("claude live config = %+v", byApp[AppClaude])
	}
	if !byApp[AppOpenCode].Exists {
		t.Fatalf("opencode live config = %+v", byApp[AppOpenCode])
	}
	if byApp[AppCodex].Exists || byApp[AppCodex].Error != "" {
		t.Fatalf("codex live config = %+v, want a clean absence", byApp[AppCodex])
	}
	if !strings.HasPrefix(byApp[AppClaude].Path, home) {
		t.Fatalf("claude path = %q, want a path under the injected home", byApp[AppClaude].Path)
	}

	t.Run("not configured", func(t *testing.T) {
		reader := mustReader(t, Options{ConfigDir: dir})
		report := reader.DetectLiveConfigs()
		if report.Configured || len(report.Configs) != 0 || report.Present != 0 {
			t.Fatalf("report = %+v, want an unconfigured report", report)
		}
	})

	t.Run("explicit paths", func(t *testing.T) {
		custom := filepath.Join(t.TempDir(), "claude.json")
		writeTestFile(t, custom, []byte("{}"))
		reader := mustReader(t, Options{ConfigDir: dir, LiveConfigs: LiveConfigPaths{
			Claude:   custom,
			Codex:    filepath.Join(t.TempDir(), "config.toml"),
			OpenCode: filepath.Join(t.TempDir(), "opencode.json"),
		}})
		report := reader.DetectLiveConfigs()
		if !report.Configured || report.Present != 1 {
			t.Fatalf("report = %+v, want exactly one present config", report)
		}
		if report.Configs[0].Path != custom {
			t.Fatalf("first config = %+v, want the injected claude path", report.Configs[0])
		}
	})

	t.Run("directory is not a config file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".claude", "settings.json"), 0o755); err != nil {
			t.Fatalf("creating directory: %v", err)
		}
		reader := mustReader(t, Options{ConfigDir: dir, HomeDir: root})
		report := reader.DetectLiveConfigs()
		if report.Present != 0 {
			t.Fatalf("present = %d, want 0", report.Present)
		}
		if report.Configs[0].Exists || report.Configs[0].Error == "" {
			t.Fatalf("claude live config = %+v, want a recorded error", report.Configs[0])
		}
	})

	t.Run("default paths stay under the injected home", func(t *testing.T) {
		root := t.TempDir()
		paths := DefaultLiveConfigPaths(root)
		for _, path := range []string{paths.Claude, paths.Codex, paths.OpenCode} {
			if !strings.HasPrefix(path, root) {
				t.Fatalf("path %q is not under %q", path, root)
			}
		}
		if paths := DefaultLiveConfigPaths(""); !paths.IsZero() {
			t.Fatalf("DefaultLiveConfigPaths(\"\") = %+v, want no paths", paths)
		}
	})
}

// TestClassifySubscriptionPolicies is the policy contract: OAuth and
// subscription logins are never treated as direct API keys, Codex may be used
// directly as well as through ACP, and an explicit API key is importable.
func TestClassifySubscriptionPolicies(t *testing.T) {
	cases := []struct {
		name           string
		record         ProviderRecord
		wantPolicy     AuthPolicy
		wantCredential CredentialKind
	}{
		{
			name:           "claude subscription login",
			record:         ProviderRecord{ID: "claude-official", AppType: AppClaude, Name: "Claude Official", Category: "official", SettingsConfig: mustSettings(t, map[string]any{"oauthAccount": map[string]any{"emailAddress": "operator@example.com"}})},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "claude oauth token in an auth token field",
			record:         ProviderRecord{ID: "claude-oauth", AppType: AppClaude, Name: "Claude OAuth", Category: "third_party", SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"ANTHROPIC_AUTH_TOKEN": testClaudeOAuthToken}})},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "claude oauth marker wins over an api key",
			record:         ProviderRecord{ID: "claude-both", AppType: AppClaude, Name: "Claude Both", SettingsConfig: mustSettings(t, map[string]any{"oauthAccount": map[string]any{"emailAddress": "operator@example.com"}, "env": map[string]any{"ANTHROPIC_API_KEY": testClaudeAPIKey}})},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "claude official category without any credential",
			record:         ProviderRecord{ID: "claude-plan", AppType: AppClaude, Name: "Claude Max Plan", Category: "official"},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialNone,
		},
		{
			name:           "claude api key gateway",
			record:         ProviderRecord{ID: "claude-gateway", AppType: AppClaude, Name: "Anthropic Gateway", Category: "third_party", SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"ANTHROPIC_API_KEY": testClaudeAPIKey}})},
			wantPolicy:     AuthPolicyDirectKey,
			wantCredential: CredentialAPIKey,
		},
		{
			name:           "claude cn_official api key stays importable",
			record:         ProviderRecord{ID: "kimi", AppType: AppClaude, Name: "Kimi", Category: "cn_official", SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"ANTHROPIC_API_KEY": testClaudeAPIKey}})},
			wantPolicy:     AuthPolicyDirectKey,
			wantCredential: CredentialAPIKey,
		},
		{
			name:           "codex subscription login",
			record:         ProviderRecord{ID: "codex-official", AppType: AppCodex, Name: "Codex Official", Category: "official", SettingsConfig: mustSettings(t, map[string]any{"auth_mode": "oauth"})},
			wantPolicy:     AuthPolicyOAuthDirectAndACP,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "codex official category without a credential",
			record:         ProviderRecord{ID: "codex-plan", AppType: AppCodex, Name: "Codex Plan", Category: "official"},
			wantPolicy:     AuthPolicyOAuthDirectAndACP,
			wantCredential: CredentialNone,
		},
		{
			name:           "codex api key",
			record:         ProviderRecord{ID: "codex-api", AppType: AppCodex, Name: "Codex API", Category: "third_party", SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"OPENAI_API_KEY": testCodexAPIKey}})},
			wantPolicy:     AuthPolicyDirectKey,
			wantCredential: CredentialAPIKey,
		},
		{
			name:           "gemini consumer subscription",
			record:         ProviderRecord{ID: "gemini-official", AppType: AppGemini, Name: "Gemini AI Ultra", Category: "official", SettingsConfig: mustSettings(t, map[string]any{"oauthAccount": map[string]any{"emailAddress": "operator@example.com"}})},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "gemini api key",
			record:         ProviderRecord{ID: "gemini-api", AppType: AppGemini, Name: "Gemini API", SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"GEMINI_API_KEY": "gemini-key-fixture-gemini-111122223333444455556666"}})},
			wantPolicy:     AuthPolicyDirectKey,
			wantCredential: CredentialAPIKey,
		},
		{
			name:           "opencode api key",
			record:         ProviderRecord{ID: "opencode-key", AppType: AppOpenCode, Name: "OpenCode Gateway", SettingsConfig: mustSettings(t, map[string]any{"provider": map[string]any{"opencode": map[string]any{"options": map[string]any{"apiKey": testOpenCodeKey}}}})},
			wantPolicy:     AuthPolicyDirectKey,
			wantCredential: CredentialAPIKey,
		},
		{
			name:           "unknown app with a subscription login",
			record:         ProviderRecord{ID: "mystery", AppType: "mystery-cli", Name: "Mystery", SettingsConfig: mustSettings(t, map[string]any{"oauth": map[string]any{"token": "x"}})},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialOAuth,
		},
		{
			name:           "provider without any credential",
			record:         ProviderRecord{ID: "empty", AppType: AppClaude, Name: "Empty", Category: "custom"},
			wantPolicy:     AuthPolicyACPOnly,
			wantCredential: CredentialNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			classification := Classify(tc.record)
			if classification.Policy != tc.wantPolicy {
				t.Fatalf("policy = %q, want %q (%s)", classification.Policy, tc.wantPolicy, classification.Reason)
			}
			if classification.Credential != tc.wantCredential {
				t.Fatalf("credential = %q, want %q", classification.Credential, tc.wantCredential)
			}
			if classification.Importable != tc.wantPolicy.AllowsDirectCredentials() {
				t.Fatalf("importable = %t, want %t", classification.Importable, tc.wantPolicy.AllowsDirectCredentials())
			}
			if strings.TrimSpace(classification.Reason) == "" || strings.TrimSpace(classification.Guidance) == "" {
				t.Fatalf("classification %+v is missing a reason or guidance", classification)
			}
			if containsSystemEmoji(classification.Reason + classification.Guidance) {
				t.Fatalf("classification text carries a system emoji: %+v", classification)
			}
			encoded, err := json.Marshal(classification)
			if err != nil {
				t.Fatalf("encoding classification: %v", err)
			}
			for _, secret := range []string{testClaudeAPIKey, testClaudeOAuthToken, testCodexAPIKey, testOpenCodeKey} {
				if strings.Contains(string(encoded), secret) {
					t.Fatalf("classification JSON leaked a credential: %s", encoded)
				}
			}
		})
	}
}

// TestClaudeSubscriptionGuidanceNamesACP proves the acp_only guidance points the
// operator at the ACP runtime instead of a direct credential.
func TestClaudeSubscriptionGuidanceNamesACP(t *testing.T) {
	classification := Classify(ProviderRecord{
		ID: "claude-official", AppType: AppClaude, Name: "Claude Official", Category: "official",
		SettingsConfig: mustSettings(t, map[string]any{"oauthAccount": map[string]any{"emailAddress": "operator@example.com"}}),
	})
	if classification.Policy != AuthPolicyACPOnly {
		t.Fatalf("policy = %q, want %q", classification.Policy, AuthPolicyACPOnly)
	}
	if !strings.Contains(classification.Guidance, "claude-agent-acp") {
		t.Fatalf("guidance = %q, want it to name claude-agent-acp", classification.Guidance)
	}
	if !strings.Contains(classification.Guidance, "ACP") {
		t.Fatalf("guidance = %q, want it to name ACP", classification.Guidance)
	}
}

// TestConvertCarriesNoSecret proves an import candidate never exposes the
// plaintext credential through JSON or its one-line summary.
func TestConvertCarriesNoSecret(t *testing.T) {
	record := ProviderRecord{
		ID: "claude-gateway", AppType: AppClaude, Name: "Anthropic Gateway", Category: "third_party",
		IsCurrent: true, InFailoverQueue: true, WebsiteURL: "https://gateway.example.com",
		SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{
			"ANTHROPIC_API_KEY":  testClaudeAPIKey,
			"ANTHROPIC_BASE_URL": "https://operator:example-pass@gateway.example.com/api?token=leak#frag",
		}}),
	}
	candidate := Convert(record)
	if candidate.ID != "cc-switch.claude.claude-gateway" {
		t.Fatalf("candidate id = %q", candidate.ID)
	}
	if candidate.Policy != AuthPolicyDirectKey || !candidate.Importable {
		t.Fatalf("candidate = %+v", candidate)
	}
	if candidate.MaskedKey == "" || candidate.MaskedKey == testClaudeAPIKey {
		t.Fatalf("masked key = %q, want a masked value", candidate.MaskedKey)
	}
	if strings.Contains(candidate.MaskedKey, "1111BBBB") {
		t.Fatalf("masked key = %q, want the middle of the key hidden", candidate.MaskedKey)
	}
	if got, want := candidate.BaseURL, "https://gateway.example.com/api"; got != want {
		t.Fatalf("base url = %q, want %q", got, want)
	}
	if candidate.KeySource != "env.ANTHROPIC_API_KEY" {
		t.Fatalf("key source = %q", candidate.KeySource)
	}

	encoded, err := json.Marshal(candidate)
	if err != nil {
		t.Fatalf("encoding candidate: %v", err)
	}
	if strings.Contains(string(encoded), testClaudeAPIKey) || strings.Contains(string(encoded), "operator:example-pass") {
		t.Fatalf("candidate JSON leaked a secret: %s", encoded)
	}
	if strings.Contains(candidate.Summary(), testClaudeAPIKey) {
		t.Fatalf("Summary() leaked a secret: %s", candidate.Summary())
	}
	if containsSystemEmoji(candidate.Summary() + candidate.Guidance + candidate.Reason) {
		t.Fatalf("candidate text carries a system emoji: %+v", candidate)
	}
}

// TestConvertNeverMasksAnOAuthToken proves an OAuth login is not even partially
// rendered: its candidate carries no masked key at all.
func TestConvertNeverMasksAnOAuthToken(t *testing.T) {
	candidate := Convert(ProviderRecord{
		ID: "claude-official", AppType: AppClaude, Name: "Claude Official", Category: "official",
		SettingsConfig: mustSettings(t, map[string]any{"env": map[string]any{"ANTHROPIC_AUTH_TOKEN": testClaudeOAuthToken}}),
	})
	if candidate.MaskedKey != "" {
		t.Fatalf("masked key = %q, want none for an OAuth login", candidate.MaskedKey)
	}
	if candidate.Policy != AuthPolicyACPOnly {
		t.Fatalf("policy = %q, want %q", candidate.Policy, AuthPolicyACPOnly)
	}
	encoded, err := json.Marshal(candidate)
	if err != nil {
		t.Fatalf("encoding candidate: %v", err)
	}
	if strings.Contains(string(encoded), testClaudeOAuthToken) {
		t.Fatalf("candidate JSON leaked the OAuth token: %s", encoded)
	}
	if got, want := candidate.ID, "cc-switch.claude.claude-official"; got != want {
		t.Fatalf("candidate id = %q, want %q", got, want)
	}
}

// TestMaskKey proves masking never returns the input.
func TestMaskKey(t *testing.T) {
	cases := []struct {
		name   string
		secret string
		want   string
	}{
		{name: "empty", secret: "", want: ""},
		{name: "blank", secret: "   ", want: ""},
		{name: "short", secret: "sk-1234", want: maskMarker},
		{name: "eleven characters", secret: "12345678901", want: maskMarker},
		{name: "long", secret: testClaudeAPIKey, want: "sk-a****3333"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MaskKey(tc.secret)
			if got != tc.want {
				t.Fatalf("MaskKey() = %q, want %q", got, tc.want)
			}
			if tc.secret != "" && strings.TrimSpace(tc.secret) != "" && got == tc.secret {
				t.Fatalf("MaskKey() returned the secret unchanged")
			}
		})
	}
}

// TestBuildImportBundleDefaultsToNoSecrets proves the zero value of
// ExportOptions keeps every credential out of the bundle.
func TestBuildImportBundleDefaultsToNoSecrets(t *testing.T) {
	dir := writeConfigDir(t)
	reader := mustReader(t, Options{ConfigDir: dir})
	set, err := reader.LoadProviders(context.Background())
	if err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	candidates := ConvertAll(set.Records)

	bundle, err := BuildImportBundle(candidates, ExportOptions{GeneratedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)})
	if err != nil {
		t.Fatalf("BuildImportBundle() error = %v", err)
	}
	if bundle.IncludeSecrets {
		t.Fatal("IncludeSecrets should default to false")
	}
	if got, want := bundle.Schema, ImportBundleSchema; got != want {
		t.Fatalf("schema = %q, want %q", got, want)
	}
	if got, want := bundle.GeneratedAt, "2025-01-02T03:04:05Z"; got != want {
		t.Fatalf("generatedAt = %q, want %q", got, want)
	}
	if got, want := bundle.Counts.Total, 6; got != want {
		t.Fatalf("total = %d, want %d", got, want)
	}
	if bundle.Counts.DirectKey != 3 || bundle.Counts.OAuthDirectAndACP != 1 || bundle.Counts.ACPOnly != 2 {
		t.Fatalf("counts = %+v", bundle.Counts)
	}
	if len(bundle.Providers) != 4 || len(bundle.Skipped) != 2 {
		t.Fatalf("providers = %d skipped = %d", len(bundle.Providers), len(bundle.Skipped))
	}

	encoded := mustJSON(t, bundle)
	for _, secret := range []string{testClaudeAPIKey, testClaudeOAuthToken, testCodexAPIKey, testOpenCodeKey} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("default bundle leaked a credential: %s", encoded)
		}
	}
	for _, provider := range bundle.Providers {
		if provider.APIKey != "" {
			t.Fatalf("provider %s carries an api key without an explicit opt-in", provider.ID)
		}
	}
	gateway := findBundleProvider(t, bundle, "cc-switch.claude.claude-gateway")
	if !gateway.RequiresSecret {
		t.Fatalf("gateway provider = %+v, want requiresSecret", gateway)
	}
	if gateway.MaskedKey != "sk-a****3333" {
		t.Fatalf("gateway masked key = %q", gateway.MaskedKey)
	}

	for _, skipped := range bundle.Skipped {
		if skipped.Policy != AuthPolicyACPOnly {
			t.Fatalf("skipped %s has policy %q, want %q", skipped.ID, skipped.Policy, AuthPolicyACPOnly)
		}
		if strings.TrimSpace(skipped.Guidance) == "" {
			t.Fatalf("skipped %s has no guidance", skipped.ID)
		}
	}
	if got := findSkipped(t, bundle, "cc-switch.claude.claude-official"); !strings.Contains(got.Guidance, "claude-agent-acp") {
		t.Fatalf("claude subscription guidance = %q", got.Guidance)
	}
	if got, want := findBundleProvider(t, bundle, "cc-switch.codex.codex-official").Policy, AuthPolicyOAuthDirectAndACP; got != want {
		t.Fatalf("codex subscription policy = %q, want %q", got, want)
	}
}

// TestBuildImportBundleWithSecrets proves the opt-in copies only direct_key
// credentials and never an OAuth token.
func TestBuildImportBundleWithSecrets(t *testing.T) {
	dir := writeConfigDir(t)
	reader := mustReader(t, Options{ConfigDir: dir})
	set, err := reader.LoadProviders(context.Background())
	if err != nil {
		t.Fatalf("LoadProviders() error = %v", err)
	}
	bundle, err := BuildImportBundle(ConvertAll(set.Records), ExportOptions{
		IncludeSecrets: true,
		GeneratedAt:    time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("BuildImportBundle() error = %v", err)
	}
	gateway := findBundleProvider(t, bundle, "cc-switch.claude.claude-gateway")
	if gateway.APIKey != testClaudeAPIKey {
		t.Fatalf("gateway api key was not included: %+v", gateway)
	}
	if gateway.RequiresSecret {
		t.Fatal("requiresSecret should be false once the secret is included")
	}
	if got, want := findBundleProvider(t, bundle, "cc-switch.codex.codex-api").APIKey, testCodexAPIKey; got != want {
		t.Fatalf("codex api key = %q, want %q", got, want)
	}
	if got, want := findBundleProvider(t, bundle, "cc-switch.opencode.opencode-key").APIKey, testOpenCodeKey; got != want {
		t.Fatalf("opencode api key = %q, want %q", got, want)
	}

	encoded := string(mustJSON(t, bundle))
	if strings.Contains(encoded, testClaudeOAuthToken) {
		t.Fatalf("bundle leaked the Claude OAuth token: %s", encoded)
	}
	for _, provider := range bundle.Providers {
		if provider.AppType == AppClaude && provider.Policy == AuthPolicyACPOnly {
			t.Fatalf("acp_only provider %s ended up in the provider list", provider.ID)
		}
	}
	codex := findBundleProvider(t, bundle, "cc-switch.codex.codex-official")
	if codex.APIKey != "" {
		t.Fatalf("codex subscription api key = %q, want none", codex.APIKey)
	}

	t.Run("app filter", func(t *testing.T) {
		filtered, err := BuildImportBundle(ConvertAll(set.Records), ExportOptions{Apps: []string{"claude"}})
		if err != nil {
			t.Fatalf("BuildImportBundle() error = %v", err)
		}
		if filtered.Counts.Total != 2 {
			t.Fatalf("filtered counts = %+v, want the two claude providers", filtered.Counts)
		}
		if filtered.Counts.DirectKey != 1 || filtered.Counts.ACPOnly != 1 {
			t.Fatalf("filtered counts = %+v", filtered.Counts)
		}
	})

	t.Run("unknown policy", func(t *testing.T) {
		_, err := BuildImportBundle([]ImportCandidate{{ID: "x", Policy: "bogus"}}, ExportOptions{})
		if err == nil {
			t.Fatal("BuildImportBundle() error = nil, want a policy failure")
		}
	})
}

// findBundleProvider returns the bundle provider with the given id.
func findBundleProvider(t *testing.T, bundle ImportBundle, id string) ImportProvider {
	t.Helper()
	for _, provider := range bundle.Providers {
		if provider.ID == id {
			return provider
		}
	}
	t.Fatalf("provider %s not in bundle %+v", id, bundle.Providers)
	return ImportProvider{}
}

// findSkipped returns the skipped provider with the given id.
func findSkipped(t *testing.T, bundle ImportBundle, id string) SkippedProvider {
	t.Helper()
	for _, skipped := range bundle.Skipped {
		if skipped.ID == id {
			return skipped
		}
	}
	t.Fatalf("provider %s is not listed as skipped", id)
	return SkippedProvider{}
}

// TestSurfaceSnapshotIsSecretFreeAndEmojiFree drives the whole pipeline over a
// temporary CC Switch directory and proves the declarative snapshot carries no
// credential, no emoji and a UI tree the host accepts.
func TestSurfaceSnapshotIsSecretFreeAndEmojiFree(t *testing.T) {
	dir := writeConfigDir(t)
	home := t.TempDir()
	writeTestFile(t, filepath.Join(home, ".claude", "settings.json"), []byte("{\"oauthAccount\":{}}"))
	writeTestFile(t, filepath.Join(home, ".opencode", "opencode.json"), []byte("{}"))

	fixed := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	reader := mustReader(t, Options{ConfigDir: dir, HomeDir: home})
	snapshot, err := reader.Inspect(context.Background(), SnapshotOptions{GeneratedAt: fixed})
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}

	if snapshot.PluginID != PluginID {
		t.Fatalf("plugin id = %q, want %q", snapshot.PluginID, PluginID)
	}
	if snapshot.ConfigDir != dir {
		t.Fatalf("config dir = %q, want %q", snapshot.ConfigDir, dir)
	}
	if snapshot.TotalProviders != 6 {
		t.Fatalf("total providers = %d, want 6", snapshot.TotalProviders)
	}
	if snapshot.ImportableCount != 3 || snapshot.OAuthDirectAndACPCount != 1 || snapshot.ACPOnlyCount != 2 {
		t.Fatalf("policy counts = importable %d oauth %d acp only %d",
			snapshot.ImportableCount, snapshot.OAuthDirectAndACPCount, snapshot.ACPOnlyCount)
	}
	if snapshot.FailoverQueueCount != 1 {
		t.Fatalf("failover queue count = %d, want 1", snapshot.FailoverQueueCount)
	}
	if snapshot.LiveConfigsPresent != 2 || !snapshot.LiveConfigs.Configured {
		t.Fatalf("live configs = %+v", snapshot.LiveConfigs)
	}
	if len(snapshot.CurrentProviders) != 4 {
		t.Fatalf("current providers = %+v", snapshot.CurrentProviders)
	}
	for _, current := range snapshot.CurrentProviders {
		switch current.AppType {
		case AppClaude:
			if !current.HasProvider || current.ProviderID != "claude-official" || current.Policy != AuthPolicyACPOnly {
				t.Fatalf("claude current provider = %+v", current)
			}
		case AppCodex:
			if !current.HasProvider || current.ProviderID != "codex-official" {
				t.Fatalf("codex current provider = %+v", current)
			}
		case AppGemini, AppOpenCode:
			if current.HasProvider {
				t.Fatalf("%s current provider = %+v, want none", current.AppType, current)
			}
		default:
			t.Fatalf("unexpected current provider app %q", current.AppType)
		}
	}

	for _, candidate := range snapshot.Candidates {
		if candidate.secret != "" {
			t.Fatalf("snapshot candidate %s still holds a plaintext credential", candidate.ID)
		}
	}

	sectionIDs := make([]string, 0, len(snapshot.Sections))
	for _, section := range snapshot.Sections {
		sectionIDs = append(sectionIDs, section.ID)
	}
	if got, want := strings.Join(sectionIDs, ","), "summary,current,live-configs,providers"; got != want {
		t.Fatalf("sections = %q, want %q", got, want)
	}

	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("encoding snapshot: %v", err)
	}
	for _, secret := range []string{testClaudeAPIKey, testClaudeOAuthToken, testCodexAPIKey, testOpenCodeKey, "operator:example-pass", "token=leak"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("snapshot JSON leaked %q: %s", secret, encoded)
		}
	}
	if containsSystemEmoji(string(encoded)) {
		t.Fatalf("snapshot JSON carries a system emoji: %s", encoded)
	}

	if len(snapshot.Nodes) != 1 {
		t.Fatalf("nodes = %d, want one root node", len(snapshot.Nodes))
	}
	if err := plugins.ValidateUINode(snapshot.Nodes[0], ""); err != nil {
		t.Fatalf("plugins.ValidateUINode() error = %v", err)
	}
	if err := plugins.ValidateUINode(snapshot.Nodes[0], dir); err != nil {
		t.Fatalf("plugins.ValidateUINode() with the plugin dir error = %v", err)
	}

	// The plugin entry script must render the same snapshot it is handed.
	root := installPluginForHost(t)
	ctx := context.Background()
	host, err := plugins.NewHost(plugins.Options{UserRoot: root, Sandbox: plugins.SandboxLimits{Timeout: 3 * time.Second}})
	if err != nil {
		t.Fatalf("plugins.NewHost() error = %v", err)
	}
	t.Cleanup(func() { _ = host.Close(ctx) })
	if _, err := host.LoadAll(ctx); err != nil {
		t.Fatalf("LoadAll() error = %v", err)
	}
	if err := host.Enable(ctx, PluginID); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
	rendered, err := host.RenderSurface(ctx, "cc-switch-surface", mustJSON(t, map[string]any{"snapshot": snapshot}))
	if err != nil {
		t.Fatalf("RenderSurface() error = %v", err)
	}
	renderedJSON := mustJSON(t, rendered)
	if containsSystemEmoji(string(renderedJSON)) {
		t.Fatalf("rendered surface carries a system emoji: %s", renderedJSON)
	}
	for _, secret := range []string{testClaudeAPIKey, testClaudeOAuthToken, testCodexAPIKey, testOpenCodeKey} {
		if strings.Contains(string(renderedJSON), secret) {
			t.Fatalf("rendered surface leaked %q: %s", secret, renderedJSON)
		}
	}
}

// TestBuildSurfaceSnapshotWithoutConfiguration proves an empty CC Switch
// directory still renders a valid, honest snapshot.
func TestBuildSurfaceSnapshotWithoutConfiguration(t *testing.T) {
	set := &ProviderSet{Warnings: []string{SettingsFileName + " was not found in the CC Switch directory"}}
	snapshot := BuildSurfaceSnapshot(set, LiveConfigReport{}, SnapshotOptions{})

	if snapshot.TotalProviders != 0 || snapshot.ImportableCount != 0 || snapshot.ACPOnlyCount != 0 {
		t.Fatalf("snapshot counts = %+v, want zero", snapshot)
	}
	if snapshot.LiveConfigs.Configured || snapshot.LiveConfigsPresent != 0 {
		t.Fatalf("live configs = %+v, want an unconfigured report", snapshot.LiveConfigs)
	}
	encoded := mustJSON(t, snapshot)
	if containsSystemEmoji(string(encoded)) {
		t.Fatalf("snapshot JSON carries a system emoji: %s", encoded)
	}
	if err := plugins.ValidateUINode(snapshot.Nodes[0], ""); err != nil {
		t.Fatalf("plugins.ValidateUINode() error = %v", err)
	}
	sawNotice := false
	for _, section := range snapshot.Sections {
		if section.ID == "warnings" && len(section.Rows) == 1 {
			sawNotice = true
		}
	}
	if !sawNotice {
		t.Fatalf("sections = %+v, want a warnings section", snapshot.Sections)
	}
	if snapshot.Title != "CC Switch" {
		t.Fatalf("title = %q, want the default title", snapshot.Title)
	}
}

// TestCandidateIDIsSafe proves a hostile provider id cannot smuggle a separator
// or an absolute path into the generated id.
func TestCandidateIDIsSafe(t *testing.T) {
	cases := []struct {
		name       string
		appType    string
		providerID string
		want       string
	}{
		{name: "plain", appType: AppClaude, providerID: "abc-123", want: "cc-switch.claude.abc-123"},
		{name: "path traversal", appType: AppClaude, providerID: "../../etc/passwd", want: "cc-switch.claude.etc-passwd"},
		{name: "spaces and slashes", appType: "Codex CLI", providerID: "My Provider/one", want: "cc-switch.codex.my-provider-one"},
		{name: "empty provider", appType: AppGemini, providerID: "", want: "cc-switch.gemini"},
		{name: "unknown app", appType: "", providerID: "Zero", want: "cc-switch.unknown.zero"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CandidateID(tc.appType, tc.providerID); got != tc.want {
				t.Fatalf("CandidateID() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestNormalizeAppType proves every CC Switch app type and alias folds onto its
// canonical name.
func TestNormalizeAppType(t *testing.T) {
	cases := map[string]string{
		"":             AppUnknown,
		"  Claude  ":   AppClaude,
		"claude-code":  AppClaude,
		"anthropic":    AppClaude,
		"Codex CLI":    AppCodex,
		"openai":       AppCodex,
		"gemini":       AppGemini,
		"opencode":     AppOpenCode,
		"open-claw":    AppOpenClaw,
		"mystery-tool": "mystery_tool",
	}
	for input, want := range cases {
		if got := NormalizeAppType(input); got != want {
			t.Fatalf("NormalizeAppType(%q) = %q, want %q", input, got, want)
		}
	}
	for _, app := range KnownAppTypes() {
		if got := NormalizeAppType(app); got != app {
			t.Fatalf("NormalizeAppType(%q) = %q, want it unchanged", app, got)
		}
	}
}

// TestLiveStateCurrentProviderID proves the live-state lookup normalises the
// app key.
func TestLiveStateCurrentProviderID(t *testing.T) {
	state := &LiveState{Apps: map[string]LiveAppState{"Claude": {ProviderID: "claude-official"}}}
	if got, want := state.CurrentProviderID(AppClaude), "claude-official"; got != want {
		t.Fatalf("CurrentProviderID() = %q, want %q", got, want)
	}
	if got := state.CurrentProviderID(AppCodex); got != "" {
		t.Fatalf("CurrentProviderID(codex) = %q, want an empty value", got)
	}
	var nilState *LiveState
	if got := nilState.CurrentProviderID(AppClaude); got != "" {
		t.Fatalf("CurrentProviderID() on a nil state = %q, want an empty value", got)
	}
}
