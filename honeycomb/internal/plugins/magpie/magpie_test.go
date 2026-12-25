package magpie

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const testToken = "mp_live_test_secret_token_9f3c7a"

// mustTimestamp builds a reported timestamp for a fixture.
func mustTimestamp(t *testing.T, value string) Timestamp {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("parsing timestamp %q: %v", value, err)
	}
	return Timestamp{Time: parsed, set: true}
}

// ptr returns a pointer to value so fixtures can express "reported zero".
func ptr(value float64) *float64 {
	return &value
}

// recordedRequest is one request the fake gateway received.
type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
}

// recorder collects the requests a fake gateway receives.
type recorder struct {
	mu       sync.Mutex
	requests []recordedRequest
}

// add stores one request.
func (r *recorder) add(request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, recordedRequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Query:  request.URL.Query(),
		Header: request.Header.Clone(),
	})
}

// last returns the newest recorded request.
func (r *recorder) last(t *testing.T) recordedRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		t.Fatal("the gateway received no request")
	}
	return r.requests[len(r.requests)-1]
}

// newGateway starts a fake Magpie gateway and records every request.
func newGateway(t *testing.T, handler http.HandlerFunc) (*recorder, *httptest.Server) {
	t.Helper()
	rec := &recorder{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		rec.add(request)
		handler(writer, request)
	}))
	t.Cleanup(server.Close)
	return rec, server
}

// newTestClient builds a client for the fake gateway that sends testToken.
func newTestClient(t *testing.T, server *httptest.Server, opts ...Option) *Client {
	t.Helper()
	client, err := NewClient(server.URL, testToken, opts...)
	if err != nil {
		t.Fatalf("NewClient(%q) error = %v", server.URL, err)
	}
	return client
}

// forbiddenEmojiRanges mirrors the repository zero-emoji guard.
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

// forbiddenEmojiCodePoints mirrors the isolated code points of the guard.
var forbiddenEmojiCodePoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {},
	0xFE0F: {},
}

// hasForbiddenEmoji reports whether value carries a system emoji.
func hasForbiddenEmoji(value string) bool {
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

// TestPluginDescriptorIsValid parses the shipped plugin.toml with the real host
// decoder and checks the declared contributions and least privilege grants.
func TestPluginDescriptorIsValid(t *testing.T) {
	data, err := os.ReadFile("plugin.toml")
	if err != nil {
		t.Fatalf("reading plugin.toml: %v", err)
	}
	manifest, err := plugins.ParseManifest(".", data)
	if err != nil {
		t.Fatalf("ParseManifest(plugin.toml) error = %v", err)
	}
	if manifest.ID != "magpie" {
		t.Errorf("id = %q, want %q", manifest.ID, "magpie")
	}
	if manifest.Runtime != "sobek" {
		t.Errorf("runtime = %q, want %q", manifest.Runtime, "sobek")
	}
	if manifest.Entry != "index.js" {
		t.Errorf("entry = %q, want %q", manifest.Entry, "index.js")
	}
	if manifest.Version != "0.1.0" {
		t.Errorf("version = %q, want %q", manifest.Version, "0.1.0")
	}
	if strings.TrimSpace(manifest.Name) == "" || strings.TrimSpace(manifest.Description) == "" {
		t.Errorf("name %q and description %q must be set", manifest.Name, manifest.Description)
	}

	uiTokens := make(map[string]bool, len(manifest.Permissions.UI))
	for _, token := range manifest.Permissions.UI {
		uiTokens[token] = true
	}
	required := []string{
		plugins.CapabilityChannelRegister,
		plugins.CapabilitySurfaceRegister,
		plugins.CapabilityUsageActionRegister,
		plugins.CapabilityCommandRegister,
		plugins.CapabilityEventHookSubscribe,
		plugins.CapabilityUIRender,
	}
	for _, token := range required {
		if !uiTokens[token] {
			t.Errorf("permissions.ui is missing %q", token)
		}
	}
	if len(uiTokens) != len(required) {
		t.Errorf("permissions.ui has %d entries, want exactly the %d declared capabilities", len(uiTokens), len(required))
	}
	if got := manifest.Permissions.Network; len(got) != 1 || got[0] != "127.0.0.1:3425" {
		t.Errorf("permissions.network = %v, want [127.0.0.1:3425]", got)
	}
	if len(manifest.Permissions.HiveWork) != 0 || len(manifest.Permissions.Workspace) != 0 {
		t.Errorf("least privilege violated: hiveWork=%v workspace=%v", manifest.Permissions.HiveWork, manifest.Permissions.Workspace)
	}

	contributes := manifest.Contributes
	if len(contributes.Channels) != 1 {
		t.Fatalf("channels = %d, want 1", len(contributes.Channels))
	}
	if channel := contributes.Channels[0]; channel.ID != "magpie-channel" || channel.Section != "plugins" || channel.Title != "Magpie" {
		t.Errorf("channel = %+v, want magpie-channel in the plugins section", channel)
	}
	if len(contributes.Surfaces) != 1 {
		t.Fatalf("surfaces = %d, want 1", len(contributes.Surfaces))
	}
	surface := contributes.Surfaces[0]
	if surface.ID != "magpie-surface" || surface.Title != "Magpie Gateway" || surface.Shortcut != "cmd+shift+m" {
		t.Errorf("surface = %+v, want magpie-surface with shortcut cmd+shift+m", surface)
	}
	if len(contributes.UsageActions) != 1 {
		t.Fatalf("usageActions = %d, want 1", len(contributes.UsageActions))
	}
	usageAction := contributes.UsageActions[0]
	if usageAction.ID != "magpie-usage-refresh" || usageAction.Section != "usage" || usageAction.Command != "magpie.quotas.refresh" {
		t.Errorf("usageAction = %+v, want a usage action invoking magpie.quotas.refresh", usageAction)
	}
	if len(contributes.Commands) != 2 {
		t.Fatalf("commands = %d, want 2", len(contributes.Commands))
	}
	commandIDs := map[string]bool{}
	for _, command := range contributes.Commands {
		if strings.TrimSpace(command.ID) == "" || strings.TrimSpace(command.Title) == "" {
			t.Errorf("command %+v must carry an id and a title", command)
		}
		commandIDs[command.ID] = true
		if command.Keybinding != "" && command.Keybinding == surface.Shortcut {
			t.Errorf("command %q reuses the surface shortcut %q", command.ID, surface.Shortcut)
		}
	}
	for _, id := range []string{"magpie.status", "magpie.quotas.refresh"} {
		if !commandIDs[id] {
			t.Errorf("commands are missing %q", id)
		}
	}
	if !commandIDs[usageAction.Command] {
		t.Errorf("usage action references unknown command %q", usageAction.Command)
	}
	if len(contributes.EventHooks) != 1 {
		t.Fatalf("eventHooks = %d, want 1", len(contributes.EventHooks))
	}
	hook := contributes.EventHooks[0]
	if hook.ID != "magpie-quota-hook" || hook.Handler != "onQuotaUpdated" || len(hook.Events) != 1 || hook.Events[0] != "quota.updated" {
		t.Errorf("eventHook = %+v, want magpie-quota-hook on quota.updated handled by onQuotaUpdated", hook)
	}
	if len(contributes.Themes) != 0 || len(contributes.Providers) != 0 {
		t.Errorf("unexpected theme or provider contributions: %d/%d", len(contributes.Themes), len(contributes.Providers))
	}

	entryPath, err := plugins.ResolveAsset(".", manifest.Entry)
	if err != nil {
		t.Fatalf("ResolveAsset(%q) error = %v", manifest.Entry, err)
	}
	script, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("reading %s: %v", entryPath, err)
	}
	for _, want := range []string{"register({", "onCommand:", "onRender:", "onQuotaUpdated:"} {
		if !strings.Contains(string(script), want) {
			t.Errorf("index.js must contain %q", want)
		}
	}
	for _, forbidden := range []string{"require(", "process.", "fetch(", "console."} {
		if strings.Contains(string(script), forbidden) {
			t.Errorf("index.js must not use the Node.js or browser global %q", forbidden)
		}
	}

	firewall := plugins.NewFirewall(nil)
	firewall.Grant(manifest.ID, manifest.Permissions)
	ctx := context.Background()
	if err := firewall.AllowNetwork(ctx, manifest.ID, "127.0.0.1:3425"); err != nil {
		t.Errorf("AllowNetwork(127.0.0.1:3425) error = %v, want nil", err)
	}
	if err := firewall.AllowNetwork(ctx, manifest.ID, "api.openai.com"); !errors.Is(err, plugins.ErrPermissionDenied) {
		t.Errorf("AllowNetwork(api.openai.com) error = %v, want ErrPermissionDenied", err)
	}
	if err := firewall.AllowUI(ctx, manifest.ID, plugins.CapabilitySurfaceRegister); err != nil {
		t.Errorf("AllowUI(surface.register) error = %v, want nil", err)
	}
	if err := firewall.AllowWorkspace(ctx, manifest.ID, plugins.CapabilityWorkspaceRead); !errors.Is(err, plugins.ErrPermissionDenied) {
		t.Errorf("AllowWorkspace error = %v, want ErrPermissionDenied", err)
	}
}

// TestPluginSourcesAvoidForbiddenEmoji scans every shipped source of the plugin
// for system emoji characters.
func TestPluginSourcesAvoidForbiddenEmoji(t *testing.T) {
	files := []string{"plugin.toml", "index.js", "client.go", "plugin.go", "types.go", "magpie_test.go"}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		text := string(data)
		if hasForbiddenEmoji(text) {
			for lineNumber, line := range strings.Split(text, "\n") {
				if hasForbiddenEmoji(line) {
					t.Errorf("%s:%d contains a system emoji", name, lineNumber+1)
				}
			}
		}
		if name == "plugin.toml" {
			for _, line := range strings.Split(text, "\n") {
				if hasForbiddenEmoji(strings.ToLower(line)) {
					t.Errorf("plugin.toml contains a system emoji: %q", line)
				}
			}
		}
	}
}

// TestNormalizeBaseURL checks base URL normalization and refusal.
func TestNormalizeBaseURL(t *testing.T) {
	valid := []struct {
		name  string
		input string
		want  string
	}{
		{"empty uses the loopback default", "", DefaultBaseURL},
		{"blank uses the loopback default", "   ", DefaultBaseURL},
		{"trailing slash", "http://127.0.0.1:3425/", "http://127.0.0.1:3425"},
		{"trailing v1 and slash", "http://127.0.0.1:3425/v1/", "http://127.0.0.1:3425"},
		{"https gateway with v1", " https://magpie.example/v1 ", "https://magpie.example"},
		{"uppercase scheme", "HTTP://127.0.0.1:3425/v1", "http://127.0.0.1:3425"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient(tc.input, "")
			if err != nil {
				t.Fatalf("NewClient(%q) error = %v", tc.input, err)
			}
			if got := client.BaseURL(); got != tc.want {
				t.Errorf("BaseURL() = %q, want %q", got, tc.want)
			}
		})
	}
	invalid := []struct {
		name  string
		input string
		leak  string
	}{
		{"ftp scheme", "ftp://127.0.0.1:3425", ""},
		{"missing scheme", "127.0.0.1:3425/v1", ""},
		{"embedded credentials", "http://user:fixture-pass@127.0.0.1:3425", "fixture-pass"},
		{"query string", "http://127.0.0.1:3425/?key=query-secret-token", "query-secret-token"},
		{"fragment", "http://127.0.0.1:3425/#frag-secret", "frag-secret"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewClient(tc.input, testToken)
			if !errors.Is(err, ErrInvalidBaseURL) {
				t.Fatalf("NewClient(%q) error = %v, want ErrInvalidBaseURL (client %v)", tc.input, err, client)
			}
			if tc.leak != "" && strings.Contains(err.Error(), tc.leak) {
				t.Errorf("error %q repeats the rejected URL secret %q", err.Error(), tc.leak)
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("error %q leaks the API key", err.Error())
			}
		})
	}
}

// TestClientOptionBounds checks that the response cap can never be lifted.
func TestClientOptionBounds(t *testing.T) {
	client, err := NewClient(DefaultBaseURL, "")
	if err != nil {
		t.Fatalf("NewClient error = %v", err)
	}
	if client.maxBytes != DefaultMaxResponseBytes {
		t.Errorf("default maxBytes = %d, want %d", client.maxBytes, DefaultMaxResponseBytes)
	}
	for _, limit := range []int64{0, -1, maxResponseBytesCap + 1} {
		bounded, err := NewClient(DefaultBaseURL, "", WithMaxResponseBytes(limit))
		if err != nil {
			t.Fatalf("NewClient error = %v", err)
		}
		if bounded.maxBytes != DefaultMaxResponseBytes {
			t.Errorf("WithMaxResponseBytes(%d) maxBytes = %d, want the default %d", limit, bounded.maxBytes, DefaultMaxResponseBytes)
		}
	}
	custom, err := NewClient(DefaultBaseURL, "", WithMaxResponseBytes(1024), WithUserAgent("  test-agent  "))
	if err != nil {
		t.Fatalf("NewClient error = %v", err)
	}
	if custom.maxBytes != 1024 {
		t.Errorf("custom maxBytes = %d, want 1024", custom.maxBytes)
	}
	if custom.userAgent != "test-agent" {
		t.Errorf("custom userAgent = %q, want test-agent", custom.userAgent)
	}
}

// TestClientHello checks GET /api/hello, the bearer header and the request shape.
func TestClientHello(t *testing.T) {
	rec, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"name":"magpie","version":"0.9.1","status":"ok","keyHeld":false,"features":["quotas","route"]}`)
	})
	client := newTestClient(t, server)
	hello, err := client.Hello(context.Background())
	if err != nil {
		t.Fatalf("Hello error = %v", err)
	}
	if hello.Name != "magpie" || hello.Version != "0.9.1" || hello.Status != "ok" || hello.KeyHeld {
		t.Errorf("Hello = %+v, want magpie 0.9.1 ok", hello)
	}
	if len(hello.Features) != 2 || hello.Features[0] != "quotas" {
		t.Errorf("Hello.Features = %v, want [quotas route]", hello.Features)
	}
	request := rec.last(t)
	if request.Method != http.MethodGet {
		t.Errorf("method = %q, want GET", request.Method)
	}
	if request.Path != "/api/hello" {
		t.Errorf("path = %q, want /api/hello", request.Path)
	}
	if got := request.Header.Get("Authorization"); got != "Bearer "+testToken {
		t.Errorf("Authorization = %q, want the bearer token", got)
	}
	if got := request.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q, want application/json", got)
	}
}

// TestClientModels checks GET /v1/models parsing and the group/auto markers.
func TestClientModels(t *testing.T) {
	const payload = `{"object":"list","data":[` +
		`{"id":"group/coding","owned_by":"magpie","display_name":"Coding Group"},` +
		`{"id":"auto/fast","owned_by":"magpie","display_name":"Auto Fast"},` +
		`{"id":"claude-sonnet-4","owned_by":"anthropic","display_name":"Claude Sonnet 4","reasoning":true,` +
		`"reasoning_levels":["low","high"],"context_window":200000,"max_output_tokens":64000}]}`
	rec, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, payload)
	})
	client := newTestClient(t, server)
	list, err := client.Models(context.Background(), "  chat  ")
	if err != nil {
		t.Fatalf("Models error = %v", err)
	}
	request := rec.last(t)
	if request.Path != "/v1/models" {
		t.Errorf("path = %q, want /v1/models", request.Path)
	}
	if got := request.Query.Get("kind"); got != "chat" {
		t.Errorf("kind = %q, want chat", got)
	}
	if len(list.Data) != 3 {
		t.Fatalf("models = %d, want 3", len(list.Data))
	}
	if !list.Data[0].IsGroup || list.Data[0].IsAuto {
		t.Errorf("group/coding flags = group:%v auto:%v, want group only", list.Data[0].IsGroup, list.Data[0].IsAuto)
	}
	if list.Data[1].IsGroup || !list.Data[1].IsAuto {
		t.Errorf("auto/fast flags = group:%v auto:%v, want auto only", list.Data[1].IsGroup, list.Data[1].IsAuto)
	}
	sonnet := list.Data[2]
	if sonnet.IsGroup || sonnet.IsAuto {
		t.Errorf("claude-sonnet-4 must not be marked as a group or alias: %+v", sonnet)
	}
	if !sonnet.Reasoning || len(sonnet.ReasoningLevels) != 2 || sonnet.ContextWindow != 200000 || sonnet.MaxOutputTokens != 64000 {
		t.Errorf("claude-sonnet-4 = %+v, want reasoning levels, 200000 context and 64000 output", sonnet)
	}
	if sonnet.OwnedBy != "anthropic" || sonnet.DisplayName != "Claude Sonnet 4" {
		t.Errorf("claude-sonnet-4 owner/display = %q/%q", sonnet.OwnedBy, sonnet.DisplayName)
	}
	if got := list.GroupCount(); got != 1 {
		t.Errorf("GroupCount() = %d, want 1", got)
	}

	if _, err := client.Models(context.Background(), "   "); err != nil {
		t.Fatalf("Models(blank) error = %v", err)
	}
	if _, present := rec.last(t).Query["kind"]; present {
		t.Errorf("a blank kind must not send a kind parameter, got query %v", rec.last(t).Query)
	}
	if !IsGroupModelID("group/coding") || IsGroupModelID("coding") {
		t.Error("IsGroupModelID must only match the group/ prefix")
	}
	if !IsAutoModelID(" auto/smart ") || IsAutoModelID("smart") {
		t.Error("IsAutoModelID must only match the auto/ prefix")
	}
}

// TestClientQuotas checks GET /v1/magpie/quotas, kept=1 and QuotasCached.
func TestClientQuotas(t *testing.T) {
	const payload = `{"asOf":"2026-03-01T12:00:00Z","kept":false,"quotas":[` +
		`{"provider":"openai","name":"ChatGPT Pro","plan":"pro","asOf":"2026-03-01T11:59:00Z",` +
		`"windows":[{"window":"5h","remaining":250,"limit":1000,"resetsAt":"2026-03-01T15:00:00Z"}],` +
		`"balance":{"amount":12.5,"unit":"USD"}},` +
		`{"provider":"anthropic","name":"Claude Max","error":"upstream 502","windows":` +
		`[{"window":"weekly","remaining":0,"limit":500}]}]}`
	rec, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, payload)
	})
	client := newTestClient(t, server)

	report, err := client.Quotas(context.Background(), false)
	if err != nil {
		t.Fatalf("Quotas error = %v", err)
	}
	request := rec.last(t)
	if request.Path != "/v1/magpie/quotas" {
		t.Errorf("path = %q, want /v1/magpie/quotas", request.Path)
	}
	if request.Query.Has("kept") {
		t.Errorf("Quotas(false) must not send kept, got query %v", request.Query)
	}
	if report.Kept {
		t.Error("report.Kept = true, want false for a non kept read")
	}
	asOf := report.AsOf.Pointer()
	if asOf == nil || !asOf.Equal(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("report.AsOf = %v, want 2026-03-01T12:00:00Z", asOf)
	}
	if len(report.Quotas) != 2 {
		t.Fatalf("quotas = %d, want 2", len(report.Quotas))
	}
	openai := report.Quotas[0]
	if openai.Provider != "openai" || openai.Name != "ChatGPT Pro" || openai.Plan != "pro" || openai.Error != "" {
		t.Errorf("openai entry = %+v", openai)
	}
	if len(openai.Windows) != 1 || openai.Windows[0].Window != "5h" {
		t.Fatalf("openai windows = %+v, want one 5h window", openai.Windows)
	}
	if openai.Windows[0].Remaining == nil || *openai.Windows[0].Remaining != 250 || openai.Windows[0].Limit == nil || *openai.Windows[0].Limit != 1000 {
		t.Errorf("openai 5h window numbers = %+v", openai.Windows[0])
	}
	if openai.Balance == nil || openai.Balance.Amount == nil || *openai.Balance.Amount != 12.5 || openai.Balance.Unit != "USD" {
		t.Errorf("openai balance = %+v, want 12.5 USD", openai.Balance)
	}
	resetAt := openai.Windows[0].ResetsAt.Pointer()
	if resetAt == nil || !resetAt.Equal(time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("openai 5h resetsAt = %v", resetAt)
	}
	anthropic := report.Quotas[1]
	if anthropic.Error != "upstream 502" {
		t.Errorf("anthropic error = %q, want upstream 502", anthropic.Error)
	}
	if len(anthropic.Windows) != 1 || anthropic.Windows[0].Remaining == nil || *anthropic.Windows[0].Remaining != 0 {
		t.Errorf("anthropic remaining = %+v, want an explicit zero", anthropic.Windows)
	}

	kept, err := client.Quotas(context.Background(), true)
	if err != nil {
		t.Fatalf("Quotas(true) error = %v", err)
	}
	if got := rec.last(t).Query.Get("kept"); got != "1" {
		t.Errorf("Quotas(true) kept = %q, want 1", got)
	}
	if !kept.Kept {
		t.Error("Quotas(true).Kept = false, want true")
	}

	cached, err := client.QuotasCached(context.Background())
	if err != nil {
		t.Fatalf("QuotasCached error = %v", err)
	}
	request = rec.last(t)
	if got := request.Query.Get("kept"); got != "1" {
		t.Errorf("QuotasCached kept = %q, want 1", got)
	}
	if !cached.Kept {
		t.Error("QuotasCached.Kept = false, want true")
	}
	if request.Path != "/v1/magpie/quotas" {
		t.Errorf("QuotasCached path = %q, want /v1/magpie/quotas", request.Path)
	}
}

// TestClientRoute checks the bounded long poll, the session header and parsing.
func TestClientRoute(t *testing.T) {
	const payload = `{"model":"group/coding","group":"group/coding","provider":"openai",` +
		`"upstream":"gpt-5","fallback":true,"reasons":["rate_limited"],"retryAfter":30,` +
		`"sequence":7,"session":"sess-1","decidedAt":"2026-03-01T12:00:00Z"}`
	rec, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, payload)
	})
	client := newTestClient(t, server)
	decision, err := client.Route(context.Background(), "sess-1", 42, 900)
	if err != nil {
		t.Fatalf("Route error = %v", err)
	}
	request := rec.last(t)
	if request.Path != "/v1/magpie/route" {
		t.Errorf("path = %q, want /v1/magpie/route", request.Path)
	}
	if got := request.Query.Get("session"); got != "sess-1" {
		t.Errorf("session query = %q, want sess-1", got)
	}
	if got := request.Query.Get("after"); got != "42" {
		t.Errorf("after query = %q, want 42", got)
	}
	if got := request.Query.Get("wait"); got != "60" {
		t.Errorf("wait query = %q, want the clamped 60", got)
	}
	if got := request.Header.Get("X-Magpie-Session"); got != "sess-1" {
		t.Errorf("X-Magpie-Session = %q, want sess-1", got)
	}
	if decision.Model != "group/coding" || decision.Group != "group/coding" || decision.Provider != "openai" || decision.Upstream != "gpt-5" {
		t.Errorf("decision = %+v", decision)
	}
	if !decision.Fallback || len(decision.Reasons) != 1 || decision.Reasons[0] != "rate_limited" {
		t.Errorf("decision fallback/reasons = %v/%v, want fallback rate_limited", decision.Fallback, decision.Reasons)
	}
	if decision.RetryAfter != 30 || decision.Sequence != 7 || decision.Session != "sess-1" {
		t.Errorf("decision retry/sequence/session = %d/%d/%q", decision.RetryAfter, decision.Sequence, decision.Session)
	}
	decidedAt := decision.DecidedAt.Pointer()
	if decidedAt == nil || !decidedAt.Equal(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("decidedAt = %v", decidedAt)
	}

	if _, err := client.Route(context.Background(), "   ", 0, -5); err != nil {
		t.Fatalf("Route blank error = %v", err)
	}
	request = rec.last(t)
	for _, key := range []string{"session", "after", "wait"} {
		if request.Query.Has(key) {
			t.Errorf("blank session, zero after and negative wait must omit %q, got query %v", key, request.Query)
		}
	}
	if got := request.Header.Get("X-Magpie-Session"); got != "" {
		t.Errorf("X-Magpie-Session = %q, want no header for a blank session", got)
	}

	if _, err := client.Route(context.Background(), "sess-2", 0, 0); err != nil {
		t.Fatalf("Route zero wait error = %v", err)
	}
	request = rec.last(t)
	if request.Query.Has("wait") {
		t.Errorf("a zero wait must not send wait, got query %v", request.Query)
	}
	if got := request.Query.Get("session"); got != "sess-2" {
		t.Errorf("session query = %q, want sess-2", got)
	}
}

// TestClientLimit checks GET /v1/magpie/limit.
func TestClientLimit(t *testing.T) {
	const payload = `{"limit":60,"remaining":59,"window":"1m","resetAt":"2026-03-01T12:01:00Z","allowed":true}`
	rec, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, payload)
	})
	client := newTestClient(t, server)
	limit, err := client.Limit(context.Background())
	if err != nil {
		t.Fatalf("Limit error = %v", err)
	}
	if request := rec.last(t); request.Path != "/v1/magpie/limit" {
		t.Errorf("path = %q, want /v1/magpie/limit", request.Path)
	}
	if limit.Limit != 60 || limit.Remaining != 59 || limit.Window != "1m" || !limit.Allowed {
		t.Errorf("limit = %+v, want 60/59 1m allowed", limit)
	}
	resetAt := limit.ResetAt.Pointer()
	if resetAt == nil || !resetAt.Equal(time.Date(2026, 3, 1, 12, 1, 0, 0, time.UTC)) {
		t.Errorf("limit.ResetAt = %v", resetAt)
	}
}

// TestClientGatewayKeyHeld checks the named 403 gateway_key_held error and that
// it never leaks the API key even when the gateway echoes it.
func TestClientGatewayKeyHeld(t *testing.T) {
	body := `{"error":{"code":"gateway_key_held","message":"gateway key held for Authorization: Bearer ` + testToken + `"}}`
	_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(writer, body)
	})
	client := newTestClient(t, server)
	_, err := client.QuotasCached(context.Background())
	if !errors.Is(err, ErrGatewayKeyHeld) {
		t.Fatalf("QuotasCached error = %v, want ErrGatewayKeyHeld", err)
	}
	if errors.Is(err, ErrUnexpectedStatus) {
		t.Errorf("a gateway_key_held error must unwrap to ErrGatewayKeyHeld only, got %v", err)
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error %v is not a *StatusError", err)
	}
	if statusErr.StatusCode != http.StatusForbidden || statusErr.Code != "gateway_key_held" || statusErr.Endpoint != "/v1/magpie/quotas" {
		t.Errorf("StatusError = %+v, want 403 gateway_key_held on /v1/magpie/quotas", statusErr)
	}
	message := err.Error()
	if strings.Contains(message, testToken) {
		t.Errorf("error %q leaks the API key", message)
	}
	if !strings.Contains(message, "[redacted]") {
		t.Errorf("error %q must mark the redacted bearer value", message)
	}
}

// TestClientUnexpectedStatus checks other non 2xx responses and plain error
// envelopes.
func TestClientUnexpectedStatus(t *testing.T) {
	_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(writer, `{"error":"upstream unavailable for key `+testToken+`"}`)
	})
	client := newTestClient(t, server)
	_, err := client.Hello(context.Background())
	if !errors.Is(err, ErrUnexpectedStatus) {
		t.Fatalf("Hello error = %v, want ErrUnexpectedStatus", err)
	}
	if errors.Is(err, ErrGatewayKeyHeld) {
		t.Errorf("a 502 must not unwrap to ErrGatewayKeyHeld: %v", err)
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error %v is not a *StatusError", err)
	}
	if statusErr.StatusCode != http.StatusBadGateway || statusErr.Code != "" {
		t.Errorf("StatusError = %+v, want 502 without a code", statusErr)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error %q leaks the API key", err.Error())
	}
	if !strings.Contains(err.Error(), "upstream unavailable") {
		t.Errorf("error %q must keep the sanitized gateway message", err.Error())
	}
}

// TestClientForbiddenWithOtherCode checks that a 403 with a different code is
// not reported as a held key.
func TestClientForbiddenWithOtherCode(t *testing.T) {
	_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(writer, `{"error":{"code":"quota_scope_denied","message":"scope denied"}}`)
	})
	client := newTestClient(t, server)
	_, err := client.Quotas(context.Background(), false)
	if !errors.Is(err, ErrUnexpectedStatus) {
		t.Fatalf("Quotas error = %v, want ErrUnexpectedStatus", err)
	}
	if errors.Is(err, ErrGatewayKeyHeld) {
		t.Errorf("quota_scope_denied must not unwrap to ErrGatewayKeyHeld: %v", err)
	}
	if !strings.Contains(err.Error(), "quota_scope_denied") {
		t.Errorf("error %q must name the gateway code", err.Error())
	}
}

// TestClientRejectsOversizedResponse checks the response cap for both a known
// content length and a chunked body.
func TestClientRejectsOversizedResponse(t *testing.T) {
	t.Run("content length", func(t *testing.T) {
		_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"name":"`+strings.Repeat("a", 4096)+`"}`)
		})
		client := newTestClient(t, server, WithMaxResponseBytes(512))
		if _, err := client.Hello(context.Background()); !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("Hello error = %v, want ErrResponseTooLarge", err)
		}
	})
	t.Run("chunked body", func(t *testing.T) {
		_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			flusher, ok := writer.(http.Flusher)
			if !ok {
				t.Error("the fake gateway cannot flush a chunked response")
				return
			}
			_, _ = io.WriteString(writer, `{"name":"`)
			flusher.Flush()
			_, _ = io.WriteString(writer, strings.Repeat("b", 2048))
			flusher.Flush()
			_, _ = io.WriteString(writer, `"}`)
		})
		client := newTestClient(t, server, WithMaxResponseBytes(512))
		if _, err := client.Hello(context.Background()); !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("Hello error = %v, want ErrResponseTooLarge", err)
		}
	})
	// A response exactly at the limit stays accepted.
	_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		payload := `{"name":"` + strings.Repeat("c", 64) + `"}`
		_, _ = io.WriteString(writer, payload)
	})
	client := newTestClient(t, server, WithMaxResponseBytes(int64(256)))
	hello, err := client.Hello(context.Background())
	if err != nil {
		t.Fatalf("Hello at the limit error = %v, want nil", err)
	}
	if len(hello.Name) != 64 {
		t.Errorf("Hello.Name length = %d, want 64", len(hello.Name))
	}
}

// TestClientRejectsMalformedResponse checks that body text is never echoed.
func TestClientRejectsMalformedResponse(t *testing.T) {
	_, server := newGateway(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(writer, "<html>token "+testToken+"</html>")
	})
	client := newTestClient(t, server)
	_, err := client.Limit(context.Background())
	if !errors.Is(err, ErrMalformedResponse) {
		t.Fatalf("Limit error = %v, want ErrMalformedResponse", err)
	}
	if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "html") {
		t.Errorf("malformed response error %q must not echo the body", err.Error())
	}
}

// TestClientTransportErrorDoesNotLeakToken checks the transport error path.
func TestClientTransportErrorDoesNotLeakToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {}))
	closedURL := server.URL
	server.Close()
	client, err := NewClient(closedURL, testToken)
	if err != nil {
		t.Fatalf("NewClient error = %v", err)
	}
	_, err = client.Hello(context.Background())
	if err == nil {
		t.Fatal("Hello against a closed gateway returned no error")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("transport error %q leaks the API key", err.Error())
	}
	if strings.Contains(err.Error(), "Bearer") {
		t.Errorf("transport error %q must not carry an Authorization header", err.Error())
	}
}

// TestTimestampDecoding checks RFC 3339 strings, unix seconds, empty and null.
func TestTimestampDecoding(t *testing.T) {
	cases := []struct {
		name  string
		input string
		set   bool
		want  time.Time
	}{
		{"rfc3339", `"2026-03-01T12:00:00Z"`, true, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
		{"offset", `"2026-03-01T14:00:00+02:00"`, true, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
		{"unix seconds", `1772366400`, true, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
		{"empty string", `""`, false, time.Time{}},
		{"null", `null`, false, time.Time{}},
		{"zero seconds", `0`, false, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var decoded Timestamp
			if err := json.Unmarshal([]byte(tc.input), &decoded); err != nil {
				t.Fatalf("unmarshalling %s: %v", tc.input, err)
			}
			if decoded.IsSet() != tc.set {
				t.Fatalf("IsSet() = %v, want %v", decoded.IsSet(), tc.set)
			}
			if !tc.set {
				if decoded.Pointer() != nil {
					t.Errorf("Pointer() = %v, want nil", decoded.Pointer())
				}
				return
			}
			if got := decoded.Time; !got.Equal(tc.want) {
				t.Errorf("decoded time = %v, want %v", got, tc.want)
			}
		})
	}
	var decoded Timestamp
	if err := json.Unmarshal([]byte(`"not a time"`), &decoded); err == nil {
		t.Error("an invalid timestamp string must fail to decode")
	}
}

// TestConvertQuotasToBuckets checks the quota conversion end to end.
func TestConvertQuotasToBuckets(t *testing.T) {
	entries := []QuotaEntry{
		{
			Provider: "openai",
			Name:     "ChatGPT Pro",
			Plan:     "pro",
			AsOf:     mustTimestamp(t, "2026-03-01T12:00:00Z"),
			Windows: []QuotaWindow{
				{
					Window:    "5h",
					Remaining: ptr(250),
					Limit:     ptr(1000),
					ResetsAt:  mustTimestamp(t, "2026-03-01T15:00:00Z"),
				},
				{
					Window:    "weekly",
					Remaining: ptr(0),
					Limit:     ptr(500),
				},
			},
		},
		{
			Provider: "anthropic",
			Name:     "Claude Max",
			Error:    "upstream 502 Bad Gateway",
			Windows: []QuotaWindow{
				{Window: "5h", Remaining: ptr(0), Limit: ptr(200)},
			},
		},
		{
			Provider: "google",
			Name:     "Gemini Ultra",
			Windows: []QuotaWindow{
				{Window: "daily", Unlimited: true, ResetsAt: mustTimestamp(t, "2026-03-02T00:00:00Z")},
			},
		},
		{
			Provider: "openrouter",
			Name:     "OpenRouter Credit",
			Balance: &QuotaBalance{
				Amount:   ptr(12.5),
				Unit:     "USD",
				ResetsAt: mustTimestamp(t, "2026-04-01T00:00:00Z"),
			},
		},
		{
			Provider: "deepseek",
			Name:     "DeepSeek",
			Windows: []QuotaWindow{
				{Window: "monthly", Used: ptr(10), Limit: ptr(100)},
				{Window: "weekly", Used: ptr(30), Remaining: ptr(70)},
				{Window: "daily"},
			},
		},
		{
			Provider: "mistral",
			Windows: []QuotaWindow{
				{Window: "daily", Amount: ptr(3), Unit: "EUR"},
			},
		},
	}
	buckets := ConvertQuotasToBuckets(entries)
	if len(buckets) != 7 {
		t.Fatalf("buckets = %d, want 7: %+v", len(buckets), buckets)
	}
	for index, bucket := range buckets {
		if err := bucket.Validate(); err != nil {
			t.Errorf("bucket[%d] %+v failed validation: %v", index, bucket, err)
		}
		if strings.TrimSpace(bucket.Provider) == "" || strings.TrimSpace(bucket.Label) == "" {
			t.Errorf("bucket[%d] %+v must carry a provider and a label", index, bucket)
		}
	}

	// openai 5h: remaining 250 of 1000 means 750 used and 75 percent.
	timeBucket := buckets[0]
	if timeBucket.Provider != "openai" || timeBucket.Window != protocol.QuotaWindowFiveHour {
		t.Errorf("bucket[0] = %+v, want openai 5h", timeBucket)
	}
	if timeBucket.Label != "ChatGPT Pro (pro) 5h" {
		t.Errorf("bucket[0].Label = %q, want ChatGPT Pro (pro) 5h", timeBucket.Label)
	}
	if timeBucket.Used != 750 || timeBucket.Limit != 1000 || timeBucket.Percent != 75 {
		t.Errorf("bucket[0] numbers = used %v limit %v percent %v, want 750/1000/75", timeBucket.Used, timeBucket.Limit, timeBucket.Percent)
	}
	if timeBucket.ResetAt == nil || !timeBucket.ResetAt.Equal(time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("bucket[0].ResetAt = %v, want 2026-03-01T15:00:00Z", timeBucket.ResetAt)
	}

	// openai weekly: remaining 0 with used 0 and limit 500 is exhausted.
	exhausted := buckets[1]
	if exhausted.Window != protocol.QuotaWindowWeekly || exhausted.Used != 500 || exhausted.Limit != 500 || exhausted.Percent != 100 {
		t.Errorf("bucket[1] = %+v, want an exhausted weekly bucket at 100 percent", exhausted)
	}
	if exhausted.ResetAt != nil {
		t.Errorf("bucket[1].ResetAt = %v, want nil when the gateway reported none", exhausted.ResetAt)
	}

	// anthropic errored: no bucket at all, so it is unknown rather than empty.
	for _, bucket := range buckets {
		if bucket.Provider == "anthropic" {
			t.Errorf("an errored entry must not produce a bucket, got %+v", bucket)
		}
	}

	// google unlimited keeps zero usage with an unlimited label.
	unlimited := buckets[2]
	if unlimited.Provider != "google" || unlimited.Window != protocol.QuotaWindowDaily {
		t.Errorf("bucket[2] = %+v, want google daily", unlimited)
	}
	if unlimited.Label != "Gemini Ultra daily (unlimited)" || unlimited.Used != 0 || unlimited.Limit != 0 || unlimited.Percent != 0 {
		t.Errorf("bucket[2] = %+v, want an unlimited zero usage bucket", unlimited)
	}
	if unlimited.ResetAt == nil || !unlimited.ResetAt.Equal(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("bucket[2].ResetAt = %v, want 2026-03-02T00:00:00Z", unlimited.ResetAt)
	}

	// openrouter wallet balance becomes a task window bucket with its unit.
	wallet := buckets[3]
	if wallet.Provider != "openrouter" || wallet.Window != protocol.QuotaWindowTask {
		t.Errorf("bucket[3] = %+v, want the openrouter wallet on the task window", wallet)
	}
	if wallet.Label != "OpenRouter Credit balance 12.5 USD" {
		t.Errorf("bucket[3].Label = %q, want OpenRouter Credit balance 12.5 USD", wallet.Label)
	}
	if wallet.Used != 0 || wallet.Limit != 12.5 || wallet.Percent != 0 {
		t.Errorf("bucket[3] numbers = used %v limit %v percent %v, want 0/12.5/0", wallet.Used, wallet.Limit, wallet.Percent)
	}
	if wallet.ResetAt == nil || !wallet.ResetAt.Equal(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("bucket[3].ResetAt = %v, want 2026-04-01T00:00:00Z", wallet.ResetAt)
	}

	// deepseek monthly: monthly window maps directly to QuotaWindowMonthly.
	monthly := buckets[4]
	if monthly.Provider != "deepseek" || monthly.Window != protocol.QuotaWindowMonthly || monthly.Label != "DeepSeek monthly" {
		t.Errorf("bucket[4] = %+v, want DeepSeek monthly", monthly)
	}
	if monthly.Used != 10 || monthly.Limit != 100 || monthly.Percent != 10 {
		t.Errorf("bucket[4] numbers = used %v limit %v percent %v, want 10/100/10", monthly.Used, monthly.Limit, monthly.Percent)
	}

	// deepseek weekly: used 30 plus remaining 70 derives a 100 limit.
	derived := buckets[5]
	if derived.Provider != "deepseek" || derived.Window != protocol.QuotaWindowWeekly || derived.Label != "DeepSeek weekly" {
		t.Errorf("bucket[5] = %+v, want DeepSeek weekly", derived)
	}
	if derived.Used != 30 || derived.Limit != 100 || derived.Percent != 30 {
		t.Errorf("bucket[5] numbers = used %v limit %v percent %v, want 30/100/30", derived.Used, derived.Limit, derived.Percent)
	}
	for _, bucket := range buckets {
		if bucket.Provider == "deepseek" && bucket.Window == protocol.QuotaWindowDaily {
			t.Errorf("the empty deepseek daily window must not become a bucket: %+v", bucket)
		}
	}

	// mistral: a window amount becomes a wallet bucket on its own window.
	amountWallet := buckets[6]
	if amountWallet.Provider != "mistral" || amountWallet.Window != protocol.QuotaWindowDaily {
		t.Errorf("bucket[6] = %+v, want the mistral amount on the daily window", amountWallet)
	}
	if amountWallet.Label != "mistral balance 3 EUR" || amountWallet.Limit != 3 || amountWallet.Used != 0 {
		t.Errorf("bucket[6] = %+v, want mistral balance 3 EUR with a 3 limit", amountWallet)
	}
}

// TestConvertQuotasToBucketsSeparatesUnknownFromEmpty checks the unknown versus
// empty rule on hand built entries.
func TestConvertQuotasToBucketsSeparatesUnknownFromEmpty(t *testing.T) {
	entries := []QuotaEntry{
		{
			Provider: "empty",
			Windows:  []QuotaWindow{{Window: "5h", Remaining: ptr(0), Limit: ptr(100)}},
		},
		{
			Provider: "unknown",
			Windows:  []QuotaWindow{{Window: "5h", Used: ptr(5)}},
		},
		{
			Provider: "errored",
			Error:    "gateway timeout",
			Windows:  []QuotaWindow{{Window: "5h", Remaining: ptr(0), Limit: ptr(100)}},
		},
		{
			Provider: "bogus",
			Windows:  []QuotaWindow{{Window: "fortnight", Used: ptr(5), Limit: ptr(10)}},
		},
	}
	buckets := ConvertQuotasToBuckets(entries)
	if len(buckets) != 1 {
		t.Fatalf("buckets = %d, want only the empty bucket: %+v", len(buckets), buckets)
	}
	bucket := buckets[0]
	if bucket.Provider != "empty" || bucket.Used != 100 || bucket.Limit != 100 || bucket.Percent != 100 {
		t.Errorf("bucket = %+v, want the exhausted empty provider at 100 percent", bucket)
	}
	if err := bucket.Validate(); err != nil {
		t.Errorf("bucket %+v failed validation: %v", bucket, err)
	}
	if got := ConvertQuotasToBuckets(nil); len(got) != 0 {
		t.Errorf("ConvertQuotasToBuckets(nil) = %+v, want no buckets", got)
	}
	if got := ConvertQuotasToBuckets([]QuotaEntry{}); len(got) != 0 {
		t.Errorf("ConvertQuotasToBuckets(empty) = %+v, want no buckets", got)
	}
}

// collectText flattens the visible text of a declarative node tree.
func collectText(node protocol.DeclarativeUINode) []string {
	texts := make([]string, 0, 8)
	if node.Text != "" {
		texts = append(texts, node.Text)
	}
	for _, child := range node.Children {
		texts = append(texts, collectText(child)...)
	}
	return texts
}

// findNode locates one node by id inside a tree.
func findNode(t *testing.T, node protocol.DeclarativeUINode, id string) protocol.DeclarativeUINode {
	t.Helper()
	if node.ID == id {
		return node
	}
	for _, child := range node.Children {
		if found := findNodeOrNil(child, id); found != nil {
			return *found
		}
	}
	t.Fatalf("node %q is missing from the surface tree", id)
	return protocol.DeclarativeUINode{}
}

// findNodeOrNil searches a subtree by id.
func findNodeOrNil(node protocol.DeclarativeUINode, id string) *protocol.DeclarativeUINode {
	if node.ID == id {
		copy := node
		return &copy
	}
	for _, child := range node.Children {
		if found := findNodeOrNil(child, id); found != nil {
			return found
		}
	}
	return nil
}

// snapshotFixture builds a representative surface input.
func snapshotFixture(t *testing.T) SurfaceInput {
	t.Helper()
	return SurfaceInput{
		State:      GatewayOnline,
		GatewayURL: "https://user:fixture-pass@magpie.example/v1?api_key=" + testToken + "#fragment",
		Hello:      &HelloInfo{Name: "magpie", Version: "0.9.1"},
		Models: []Model{
			{ID: "group/coding", IsGroup: true},
			{ID: "group/research"},
			{ID: "auto/fast", IsAuto: true},
			{ID: "claude-sonnet-4"},
		},
		Quotas: []QuotaEntry{
			{
				Provider: "openai",
				Name:     "ChatGPT Pro",
				Plan:     "pro",
				AsOf:     mustTimestamp(t, "2026-03-01T12:30:00Z"),
				Windows: []QuotaWindow{
					{
						Window:    "5h",
						Remaining: ptr(250),
						Limit:     ptr(1000),
						ResetsAt:  mustTimestamp(t, "2026-03-01T15:00:00Z"),
					},
					{Window: "weekly", Remaining: ptr(0), Limit: ptr(500)},
				},
			},
			{
				Provider: "anthropic",
				Name:     "Claude Max",
				Error:    "upstream 502 with token " + testToken,
				Windows:  []QuotaWindow{{Window: "5h", Remaining: ptr(0), Limit: ptr(200)}},
			},
		},
		Routes: []RouteDecision{
			{Model: "group/coding", Sequence: 3},
			{Model: "group/coding", Upstream: "gpt-5", Provider: "openai", Fallback: true, Reasons: []string{"rate_limited"}, Sequence: 4},
			{Model: "group/coding", Upstream: "claude-sonnet-4", Fallback: true, Reasons: []string{"quota_exhausted"}, Sequence: 5},
		},
		UpdatedAt: time.Date(2026, 3, 1, 12, 34, 56, 0, time.UTC),
		Secrets:   []string{testToken},
	}
}

// TestBuildSurfaceSnapshotRendersState checks the declarative snapshot content,
// its validation under the host UI guard, and that it leaks nothing.
func TestBuildSurfaceSnapshotRendersState(t *testing.T) {
	node := BuildSurfaceSnapshot(snapshotFixture(t))
	if err := plugins.ValidateUINode(node, "."); err != nil {
		t.Fatalf("ValidateUINode error = %v", err)
	}
	if node.ID != surfaceRootID || node.Type != protocol.UINodeStack {
		t.Errorf("root = %q/%q, want %s/%s", node.ID, node.Type, surfaceRootID, protocol.UINodeStack)
	}
	if len(node.Children) != 7 {
		t.Fatalf("root children = %d, want 7", len(node.Children))
	}
	joined := strings.Join(collectText(node), "\n")
	for _, want := range []string{
		"Gateway: online",
		"Endpoint: https://magpie.example/v1",
		"Gateway version: 0.9.1",
		"Models: 4 total, 2 route groups, 1 auto aliases",
		"Quotas as of: 2026-03-01T12:30:00Z",
		"openai - ChatGPT Pro (pro) 5h: 75% used, resets 2026-03-01T15:00:00Z",
		"openai - ChatGPT Pro (pro) weekly: 100% used",
		"Quota unavailable for anthropic",
		"Fallback: group/coding -> gpt-5 via openai (rate_limited) #4",
		"Fallback: group/coding -> claude-sonnet-4 (quota_exhausted) #5",
		"Updated: 2026-03-01T12:34:56Z",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("snapshot text is missing %q\n---\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{testToken, "pass", "api_key", "#fragment", "upstream 502"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("snapshot text leaks %q\n---\n%s", forbidden, joined)
		}
	}
	if hasForbiddenEmoji(joined) {
		t.Errorf("snapshot text carries a system emoji:\n%s", joined)
	}

	quotaList := findNode(t, node, "magpie-quota-list")
	if quotaList.Type != protocol.UINodeList {
		t.Errorf("quota list type = %q, want %q", quotaList.Type, protocol.UINodeList)
	}
	if len(quotaList.Children) != 4 {
		t.Errorf("quota rows = %d, want asOf row, two buckets and one error row: %+v", len(quotaList.Children), quotaList.Children)
	}
	if quotaList.Children[1].ID != "magpie-quota-0" || quotaList.Children[3].ID != "magpie-quota-error-1" {
		t.Errorf("quota row ids = %q/%q", quotaList.Children[1].ID, quotaList.Children[3].ID)
	}
	if !strings.Contains(string(quotaList.Children[1].Props), `"tone"`) {
		t.Errorf("quota row props = %s, want a tone", quotaList.Children[1].Props)
	}

	fallbacks := findNode(t, node, "magpie-fallback-list")
	if len(fallbacks.Children) != 2 {
		t.Fatalf("fallback rows = %d, want 2", len(fallbacks.Children))
	}
	if !strings.Contains(fallbacks.Children[0].Text, "gpt-5") || !strings.Contains(fallbacks.Children[1].Text, "claude-sonnet-4") {
		t.Errorf("fallback rows must be oldest first without the non fallback route: %+v", fallbacks.Children)
	}
}

// TestBuildSurfaceSnapshotStates checks the rendered gateway states.
func TestBuildSurfaceSnapshotStates(t *testing.T) {
	cases := []struct {
		name  string
		state GatewayState
		want  string
		tone  string
	}{
		{"online", GatewayOnline, "Gateway: online", "ok"},
		{"key held", GatewayKeyHeld, "Gateway: key held", "danger"},
		{"offline", GatewayOffline, "Gateway: offline", "warn"},
		{"unknown", GatewayUnknown, "Gateway: unknown", "muted"},
		{"zero value", GatewayState("something else"), "Gateway: unknown", "muted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := BuildSurfaceSnapshot(SurfaceInput{State: tc.state, UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)})
			if err := plugins.ValidateUINode(node, "."); err != nil {
				t.Fatalf("ValidateUINode error = %v", err)
			}
			status := findNode(t, node, "magpie-gateway-status")
			if status.Text != tc.want {
				t.Errorf("status text = %q, want %q", status.Text, tc.want)
			}
			if !strings.Contains(string(status.Props), `"tone":"`+tc.tone+`"`) {
				t.Errorf("status props = %s, want tone %q", status.Props, tc.tone)
			}
		})
	}
}

// TestBuildSurfaceSnapshotEmptyInput checks the empty snapshot defaults.
func TestBuildSurfaceSnapshotEmptyInput(t *testing.T) {
	node := BuildSurfaceSnapshot(SurfaceInput{})
	if err := plugins.ValidateUINode(node, "."); err != nil {
		t.Fatalf("ValidateUINode error = %v", err)
	}
	joined := strings.Join(collectText(node), "\n")
	for _, want := range []string{
		"Endpoint: not configured",
		"Gateway version: not reported",
		"Models: 0 total, 0 route groups, 0 auto aliases",
		"No quota data reported",
		"No fallback routes recorded",
		"Updated: not reported",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("empty snapshot is missing %q\n---\n%s", want, joined)
		}
	}
	if hasForbiddenEmoji(joined) {
		t.Errorf("empty snapshot carries a system emoji:\n%s", joined)
	}
}

// TestBuildSurfaceSnapshotScrubsEmojiAndSecrets checks that hostile gateway
// strings never reach the UI.
func TestBuildSurfaceSnapshotScrubsEmojiAndSecrets(t *testing.T) {
	grin := string(rune(0x1F600))
	sparkle := string(rune(0x2728))
	input := SurfaceInput{
		State:      GatewayKeyHeld,
		GatewayURL: "http://user" + grin + "@127.0.0.1:3425/v1?key=" + testToken,
		Hello:      &HelloInfo{Version: "0.9 " + sparkle + " " + testToken},
		Models:     []Model{{ID: "group/" + grin}},
		Quotas: []QuotaEntry{
			{
				Provider: "open" + grin + "ai",
				Name:     "Pro " + sparkle,
				Windows: []QuotaWindow{
					{Window: "5h", Limit: ptr(10), Remaining: ptr(10), Display: "left " + grin + " " + testToken},
				},
			},
		},
		Routes: []RouteDecision{
			{Model: "group/" + grin, Fallback: true, Reasons: []string{"bad " + sparkle + " " + testToken}, Sequence: 1},
		},
		UpdatedAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
		Secrets:   []string{testToken},
	}
	node := BuildSurfaceSnapshot(input)
	if err := plugins.ValidateUINode(node, "."); err != nil {
		t.Fatalf("ValidateUINode error = %v", err)
	}
	joined := strings.Join(collectText(node), "\n")
	if hasForbiddenEmoji(joined) {
		t.Errorf("snapshot text carries a system emoji:\n%s", joined)
	}
	if strings.Contains(joined, testToken) {
		t.Errorf("snapshot text leaks the API key:\n%s", joined)
	}
	if strings.Contains(joined, grin) || strings.Contains(joined, sparkle) {
		t.Errorf("snapshot text keeps a system emoji:\n%s", joined)
	}
	if !strings.Contains(joined, "Gateway: key held") {
		t.Errorf("snapshot text is missing the key held status:\n%s", joined)
	}
	if !strings.Contains(joined, "[redacted]") {
		t.Errorf("snapshot text must mark redacted values:\n%s", joined)
	}
}

// TestSobekEntryRunsInHost loads the shipped plugin directory into a real host
// and exercises the sobek entry through the public host API.
func TestSobekEntryRunsInHost(t *testing.T) {
	userRoot := filepath.Join(t.TempDir(), "plugins")
	pluginDir := filepath.Join(userRoot, "magpie")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatalf("creating the plugin directory: %v", err)
	}
	for _, name := range []string{"plugin.toml", "index.js", filepath.Join("assets", "magpie.svg")} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		target := filepath.Join(pluginDir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("creating the asset directory: %v", err)
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	ctx := context.Background()
	host, err := plugins.NewHost(plugins.Options{UserRoot: userRoot})
	if err != nil {
		t.Fatalf("NewHost error = %v", err)
	}
	t.Cleanup(func() {
		if err := host.Close(ctx); err != nil {
			t.Errorf("closing the host: %v", err)
		}
	})
	report, err := host.LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll error = %v", err)
	}
	if len(report.Rejected) != 0 || len(report.Blocked) != 0 {
		t.Fatalf("discovery rejected %v and blocked %v", report.Rejected, report.Blocked)
	}
	if len(report.Loaded) != 1 || report.Loaded[0] != "magpie" {
		t.Fatalf("loaded = %v, want [magpie]", report.Loaded)
	}
	if err := host.Enable(ctx, "magpie"); err != nil {
		t.Fatalf("Enable error = %v", err)
	}
	status := host.Plugins()
	if len(status) != 1 || status[0].State != plugins.StateEnabled {
		t.Fatalf("plugin status = %+v, want one enabled magpie", status)
	}
	if status[0].Contributions != 6 {
		t.Errorf("contributions = %d, want 6", status[0].Contributions)
	}

	if err := host.Firewall().AllowNetwork(ctx, "magpie", "127.0.0.1:3425"); err != nil {
		t.Errorf("AllowNetwork(127.0.0.1:3425) error = %v, want nil", err)
	}
	if err := host.Firewall().AllowNetwork(ctx, "magpie", "api.anthropic.com"); !errors.Is(err, plugins.ErrPermissionDenied) {
		t.Errorf("AllowNetwork(api.anthropic.com) error = %v, want ErrPermissionDenied", err)
	}

	payload := json.RawMessage(`{"status":"online","models":6,"groups":2,"quotas":3,"fallbacks":1,"updatedAt":"2026-03-01T12:00:00Z"}`)
	output, err := host.InvokeCommand(ctx, "magpie.status", payload)
	if err != nil {
		t.Fatalf("InvokeCommand(magpie.status) error = %v", err)
	}
	var commandResult map[string]any
	if err := json.Unmarshal(output, &commandResult); err != nil {
		t.Fatalf("decoding the status result %s: %v", output, err)
	}
	if commandResult["command"] != "magpie.status" || commandResult["status"] != "online" || commandResult["statusText"] != "online" {
		t.Errorf("status result = %v", commandResult)
	}
	if commandResult["models"] != float64(6) || commandResult["groups"] != float64(2) || commandResult["quotas"] != float64(3) || commandResult["fallbacks"] != float64(1) {
		t.Errorf("status counts = %v", commandResult)
	}
	if commandResult["updatedAt"] != "2026-03-01T12:00:00Z" {
		t.Errorf("status updatedAt = %v", commandResult["updatedAt"])
	}

	refreshOutput, err := host.InvokeCommand(ctx, "magpie.quotas.refresh", payload)
	if err != nil {
		t.Fatalf("InvokeCommand(magpie.quotas.refresh) error = %v", err)
	}
	var refreshResult map[string]any
	if err := json.Unmarshal(refreshOutput, &refreshResult); err != nil {
		t.Fatalf("decoding the refresh result %s: %v", refreshOutput, err)
	}
	if refreshResult["command"] != "magpie.quotas.refresh" || refreshResult["refresh"] != true || refreshResult["keptOnly"] != true {
		t.Errorf("refresh result = %v", refreshResult)
	}

	node, err := host.RenderSurface(ctx, "magpie-surface", payload)
	if err != nil {
		t.Fatalf("RenderSurface error = %v", err)
	}
	if node.ID != surfaceRootID || len(node.Children) != 6 {
		t.Fatalf("surface node = %q with %d children, want 6", node.ID, len(node.Children))
	}
	joined := strings.Join(collectText(node), "\n")
	for _, want := range []string{
		"Magpie Gateway",
		"Gateway: online",
		"Models: 6, route groups: 2",
		"Quota entries: 3",
		"Fallback routes: 1",
		"Updated: 2026-03-01T12:00:00Z",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("rendered surface is missing %q\n---\n%s", want, joined)
		}
	}
	if hasForbiddenEmoji(joined) {
		t.Errorf("rendered surface carries a system emoji:\n%s", joined)
	}

	events, err := host.DispatchEvent(ctx, "quota.updated", payload)
	if err != nil {
		t.Fatalf("DispatchEvent error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("event results = %d, want 1", len(events))
	}
	if events[0].PluginID != "magpie" || events[0].HookID != "magpie-quota-hook" || events[0].Handler != "onQuotaUpdated" || events[0].Error != "" {
		t.Errorf("event result = %+v", events[0])
	}
	var eventResult map[string]any
	if err := json.Unmarshal(events[0].Result, &eventResult); err != nil {
		t.Fatalf("decoding the event result %s: %v", events[0].Result, err)
	}
	if eventResult["handled"] != "quota.updated" || eventResult["quotas"] != float64(3) {
		t.Errorf("event result = %v", eventResult)
	}

	if err := host.Disable(ctx, "magpie"); err != nil {
		t.Fatalf("Disable error = %v", err)
	}
}

func TestLiveMagpieAPISchema(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/magpie/quotas":
			if r.URL.Query().Get("kept") != "1" {
				t.Errorf("expected kept=1 query, got %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{
				"object": "list",
				"data": [
					{
						"provider": "openai",
						"name": "OpenAI",
						"plan": "Plus",
						"kind": "subscription",
						"windows": [
							{"name": "5 hours", "used": 25, "remaining": 75, "resetsAt": "2026-12-20T12:00:00Z"},
							{"name": "Weekly", "remaining": 0, "resetsAt": "2026-12-25T00:00:00Z"},
							{"name": "Gift", "text": true, "display": "claim credit", "used": 0},
							{"name": "Wallet", "balance": true, "used": 0}
						]
					},
					{
						"provider": "openrouter",
						"name": "OpenRouter",
						"kind": "balance",
						"balance": "$12.40"
					}
				]
			}`))
		case "/v1/magpie/route":
			_, _ = w.Write([]byte(`{
				"session": "sess-1",
				"seq": 7,
				"route": {
					"asked": "group/workbee",
					"group": "group/workbee",
					"model": "deepseek/deepseek-v4",
					"served": "deepseek/deepseek-v4",
					"done": true,
					"status": 200,
					"tries": [
						{"model": "openai/gpt-5", "status": 429, "fail": "rate_limited", "done": true},
						{"model": "deepseek/deepseek-v4", "status": 200, "done": true}
					]
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "test-token")
	if err != nil {
		t.Fatalf("NewClient error = %v", err)
	}
	report, err := client.QuotasCached(context.Background())
	if err != nil {
		t.Fatalf("QuotasCached error = %v", err)
	}
	if len(report.Quotas) != 2 {
		t.Fatalf("len(report.Quotas) = %d, want 2", len(report.Quotas))
	}
	buckets := ConvertQuotasToBuckets(report.Quotas)
	if len(buckets) != 3 {
		t.Fatalf("len(buckets) = %d, want 3 (5h, weekly exhausted, string wallet): %+v", len(buckets), buckets)
	}
	if buckets[0].Window != protocol.QuotaWindowFiveHour || buckets[0].Percent != 25 {
		t.Errorf("bucket[0] = %+v, want five_hour 25%%", buckets[0])
	}
	if buckets[1].Window != protocol.QuotaWindowWeekly || buckets[1].Percent != 100 {
		t.Errorf("bucket[1] = %+v, want weekly 100%% exhausted", buckets[1])
	}
	if buckets[2].Provider != "openrouter" || !strings.Contains(buckets[2].Label, "$12.40") {
		t.Errorf("bucket[2] = %+v, want openrouter string balance $12.40", buckets[2])
	}

	route, err := client.Route(context.Background(), "sess-1", 0, 0)
	if err != nil {
		t.Fatalf("Route error = %v", err)
	}
	if route.Sequence != 7 || route.Group != "group/workbee" || route.Upstream != "deepseek/deepseek-v4" || !route.Fallback {
		t.Errorf("unexpected route decision: %+v", route)
	}
	if len(route.Reasons) != 1 || route.Reasons[0] != "rate_limited" {
		t.Errorf("unexpected route reasons: %+v", route.Reasons)
	}
}
