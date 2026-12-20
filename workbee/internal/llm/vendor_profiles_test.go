package llm

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// fakeEnv builds a getenv function backed by values, so no test depends on the
// process environment.
func fakeEnv(values map[string]string) func(string) string {
	return func(name string) string {
		return values[name]
	}
}

func TestMaskSecretBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		secret string
		want   string
	}{
		{name: "empty", secret: "", want: ""},
		{name: "whitespace only", secret: "   ", want: ""},
		{name: "single rune", secret: "a", want: "*"},
		{name: "three runes", secret: "abc", want: "***"},
		{name: "short limit", secret: "abcdefgh", want: "********"},
		{name: "just above short limit", secret: "123456789", want: "****6789"},
		{name: "fifteen runes", secret: "abcdefghijklmno", want: "****lmno"},
		{name: "long limit", secret: "abcdefghijklmnop", want: "abcd****mnop"},
		{name: "api key", secret: "tok-live-abcdefghijklmnopqrstuvwxyz", want: "tok-****wxyz"},
		{name: "padded secret", secret: "  tok-" + "live-" + strings.Repeat("z", 17) + "-3333  ", want: "tok-****3333"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := MaskSecret(testCase.secret)
			if got != testCase.want {
				t.Fatalf("MaskSecret(%q) = %q, want %q", testCase.secret, got, testCase.want)
			}
			if trimmed := strings.TrimSpace(testCase.secret); trimmed != "" && got == trimmed {
				t.Fatalf("MaskSecret(%q) leaked the secret unchanged", testCase.secret)
			}
		})
	}
}

func TestCommandCodeDetectAPIKeyPriority(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "primary wins",
			env:  map[string]string{envCommandCodeAPIKey: "cmd-primary", envCommandCodeAPIKeyAlternate: "cmd-alternate"},
			want: "cmd-primary",
		},
		{
			name: "alternate used when primary is missing",
			env:  map[string]string{envCommandCodeAPIKeyAlternate: "cmd-alternate"},
			want: "cmd-alternate",
		},
		{
			name: "blank primary falls through",
			env:  map[string]string{envCommandCodeAPIKey: "   ", envCommandCodeAPIKeyAlternate: "cmd-alternate"},
			want: "cmd-alternate",
		},
		{
			name: "trimmed credential",
			env:  map[string]string{envCommandCodeAPIKey: "  cmd-padded  "},
			want: "cmd-padded",
		},
		{
			name: "nothing configured",
			env:  map[string]string{},
			want: "",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := DetectCommandCodeAPIKey(fakeEnv(testCase.env)); got != testCase.want {
				t.Fatalf("DetectCommandCodeAPIKey = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestCommandCodeDetectAPIKeyNilGetenv(t *testing.T) {
	t.Setenv(envCommandCodeAPIKey, "cmd-from-process")
	t.Setenv(envCommandCodeAPIKeyAlternate, "")
	if got := DetectCommandCodeAPIKey(nil); got != "cmd-from-process" {
		t.Fatalf("DetectCommandCodeAPIKey(nil) = %q, want %q", got, "cmd-from-process")
	}
}

func TestCommandCodeDetectZDRValues(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{value: "1", want: true},
		{value: "true", want: true},
		{value: "TRUE", want: true},
		{value: "True", want: true},
		{value: "yes", want: true},
		{value: "YES", want: true},
		{value: "on", want: true},
		{value: "  on  ", want: true},
		{value: "y", want: true},
		{value: "", want: false},
		{value: "   ", want: false},
		{value: "0", want: false},
		{value: "false", want: false},
		{value: "no", want: false},
		{value: "off", want: false},
		{value: "maybe", want: false},
		{value: "2", want: false},
	}
	for _, testCase := range cases {
		t.Run("value_"+testCase.value, func(t *testing.T) {
			env := fakeEnv(map[string]string{envCommandCodeZDR: testCase.value})
			if got := DetectCommandCodeZDR(env); got != testCase.want {
				t.Fatalf("DetectCommandCodeZDR(%q) = %t, want %t", testCase.value, got, testCase.want)
			}
		})
	}
}

func TestCommandCodeDetectZDRNilGetenv(t *testing.T) {
	t.Setenv(envCommandCodeZDR, "on")
	if !DetectCommandCodeZDR(nil) {
		t.Fatal("DetectCommandCodeZDR(nil) = false, want true")
	}
	t.Setenv(envCommandCodeZDR, "off")
	if DetectCommandCodeZDR(nil) {
		t.Fatal("DetectCommandCodeZDR(nil) = true, want false")
	}
}

func TestCommandCodeHeaders(t *testing.T) {
	const key = "vendor-test-abcdefghijklmnopqrstuv"

	t.Run("key and zdr", func(t *testing.T) {
		headers := CommandCodeHeaders(CommandCodeOptions{APIKey: key, ZDR: true})
		if got := headers.Get("Authorization"); got != "Bearer "+key {
			t.Fatalf("Authorization = %q, want bearer credential", got)
		}
		if got := headers.Get(CommandCodeZDRHeader); got != commandCodeZDRValue {
			t.Fatalf("%s = %q, want %q", CommandCodeZDRHeader, got, commandCodeZDRValue)
		}
	})

	t.Run("no zdr leaves header absent", func(t *testing.T) {
		headers := CommandCodeHeaders(CommandCodeOptions{APIKey: key})
		if got := headers.Get(CommandCodeZDRHeader); got != "" {
			t.Fatalf("%s = %q, want absent", CommandCodeZDRHeader, got)
		}
		if got := headers.Get("Authorization"); got != "Bearer "+key {
			t.Fatalf("Authorization = %q, want bearer credential", got)
		}
	})

	t.Run("missing key leaves authorization absent", func(t *testing.T) {
		headers := CommandCodeHeaders(CommandCodeOptions{ZDR: true})
		if got := headers.Get("Authorization"); got != "" {
			t.Fatalf("Authorization = %q, want absent", got)
		}
		if got := headers.Get(CommandCodeZDRHeader); got != commandCodeZDRValue {
			t.Fatalf("%s = %q, want %q", CommandCodeZDRHeader, got, commandCodeZDRValue)
		}
	})

	t.Run("extra headers are copied but canonical headers win", func(t *testing.T) {
		extra := http.Header{
			"X-Trace":       {"trace-1"},
			"Authorization": {"Bearer from-plan"},
			"  ":            {"ignored"},
		}
		headers := CommandCodeHeaders(CommandCodeOptions{APIKey: key, ZDR: true, ExtraHeaders: extra})
		if got := headers.Get("X-Trace"); got != "trace-1" {
			t.Fatalf("X-Trace = %q, want %q", got, "trace-1")
		}
		if got := headers.Get("Authorization"); got != "Bearer "+key {
			t.Fatalf("Authorization = %q, want the explicit API key to win", got)
		}
		if _, ok := headers[""]; ok {
			t.Fatal("blank header names must be dropped")
		}
		if got := extra.Get("Authorization"); got != "Bearer from-plan" {
			t.Fatalf("ExtraHeaders must not be mutated, got %q", got)
		}
	})

	t.Run("header injection is stripped", func(t *testing.T) {
		headers := CommandCodeHeaders(CommandCodeOptions{
			APIKey:       "cmd-live\r\nX-Injected: yes",
			ExtraHeaders: http.Header{"X-Trace": {"trace\r\nX-Injected: yes"}},
		})
		if got := headers.Get("X-Injected"); got != "" {
			t.Fatalf("X-Injected = %q, want absent", got)
		}
		for name, values := range headers {
			if strings.ContainsAny(name, "\r\n") {
				t.Fatalf("header name %q carries a line break", name)
			}
			for _, value := range values {
				if strings.ContainsAny(value, "\r\n") {
					t.Fatalf("header %s value %q carries a line break", name, value)
				}
			}
		}
	})

	t.Run("options string never leaks the key", func(t *testing.T) {
		opts := CommandCodeOptions{APIKey: key, ZDR: true, ExtraHeaders: http.Header{"X-Trace": {"trace-1"}}}
		if rendered := opts.String(); strings.Contains(rendered, key) {
			t.Fatalf("String() leaked the API key: %q", rendered)
		}
		if rendered := opts.String(); !strings.Contains(rendered, MaskSecret(key)) {
			t.Fatalf("String() = %q, want the masked credential", rendered)
		}
	})
}

func TestCommandCodeProfileDefaults(t *testing.T) {
	profile := CommandCodeProfile()
	if profile.Kind != SubscriptionCommandCode {
		t.Fatalf("Kind = %q, want %q", profile.Kind, SubscriptionCommandCode)
	}
	if profile.AuthType != AuthTypeSubscription {
		t.Fatalf("AuthType = %q, want %q", profile.AuthType, AuthTypeSubscription)
	}
	if profile.BaseURL != "https://api.commandcode.ai/provider/v1" {
		t.Fatalf("BaseURL = %q, want the Command Code provider endpoint", profile.BaseURL)
	}
	wantEnv := []string{envCommandCodeAPIKey, envCommandCodeAPIKeyAlternate}
	if !reflect.DeepEqual(profile.APIKeyEnvVars, wantEnv) {
		t.Fatalf("APIKeyEnvVars = %v, want %v", profile.APIKeyEnvVars, wantEnv)
	}
	if profile.WireProtocol != ProviderOpenAI {
		t.Fatalf("WireProtocol = %q, want %q", profile.WireProtocol, ProviderOpenAI)
	}
	if !profile.SupportsProtocol(string(ProviderOpenAI)) {
		t.Fatal("SupportsProtocol(openai) = false, want true")
	}
	if profile.SupportsProtocol(string(ProviderAnthropic)) {
		t.Fatal("SupportsProtocol(anthropic) = true, want false")
	}
	if profile.SupportsProtocol(string(OpenKodoProtocolResponses)) {
		t.Fatal("SupportsProtocol(openai-responses) = true, want false")
	}
	if profile.ModelDiscoveryURL != "https://api.commandcode.ai/provider/v1/models" {
		t.Fatalf("ModelDiscoveryURL = %q, want the models endpoint", profile.ModelDiscoveryURL)
	}
	if profile.ZDREnvVar != envCommandCodeZDR {
		t.Fatalf("ZDREnvVar = %q, want %q", profile.ZDREnvVar, envCommandCodeZDR)
	}
	if profile.MetadataSource != metadataSourceHeuristic {
		t.Fatalf("MetadataSource = %q, want %q", profile.MetadataSource, metadataSourceHeuristic)
	}
	if len(profile.Notes) == 0 {
		t.Fatal("Notes is empty, want at least one note")
	}

	plan := SubscriptionPlan{
		ID:           "command-code",
		Kind:         profile.Kind,
		AuthType:     profile.AuthType,
		WireProtocol: profile.WireProtocol,
		BaseURL:      profile.BaseURL,
		APIKey:       "cmd-key-for-validation",
		Enabled:      true,
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("plan built from the profile must validate: %v", err)
	}
}

func TestCommandCodeEnrichModel(t *testing.T) {
	cases := []struct {
		name             string
		desc             ModelDescriptor
		wantID           string
		wantDisplay      string
		wantThinking     bool
		wantKeepThinking bool
	}{
		{
			name:         "claude id gains display name and reasoning",
			desc:         ModelDescriptor{ID: "claude-sonnet-4-5"},
			wantID:       "claude-sonnet-4-5",
			wantDisplay:  "Claude Sonnet 4.5",
			wantThinking: true,
		},
		{
			name:         "gpt id stays a chat model",
			desc:         ModelDescriptor{ID: "gpt-4o-mini"},
			wantID:       "gpt-4o-mini",
			wantDisplay:  "GPT 4o Mini",
			wantThinking: false,
		},
		{
			name:         "thinking token is recognised",
			desc:         ModelDescriptor{ID: "kimi-k2-thinking"},
			wantID:       "kimi-k2-thinking",
			wantDisplay:  "Kimi K2 Thinking",
			wantThinking: true,
		},
		{
			name:         "provider prefix is dropped from the display name",
			desc:         ModelDescriptor{ID: "  vendor/o3-mini  "},
			wantID:       "vendor/o3-mini",
			wantDisplay:  "O3 Mini",
			wantThinking: true,
		},
		{
			name:         "explicit display name is kept",
			desc:         ModelDescriptor{ID: "deepseek-v4", DisplayName: "DeepSeek V4 Turbo"},
			wantID:       "deepseek-v4",
			wantDisplay:  "DeepSeek V4 Turbo",
			wantThinking: false,
		},
		{
			name:             "explicit thinking support is kept",
			desc:             ModelDescriptor{ID: "gpt-4o", SupportsThinking: true},
			wantID:           "gpt-4o",
			wantDisplay:      "GPT 4o",
			wantThinking:     true,
			wantKeepThinking: true,
		},
		{
			name:         "display name equal to the id is replaced",
			desc:         ModelDescriptor{ID: "gpt-5-mini", DisplayName: "gpt-5-mini"},
			wantID:       "gpt-5-mini",
			wantDisplay:  "GPT 5 Mini",
			wantThinking: true,
		},
		{
			name:         "empty id stays empty",
			desc:         ModelDescriptor{},
			wantID:       "",
			wantDisplay:  "",
			wantThinking: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := EnrichCommandCodeModel(testCase.desc)
			if got.ID != testCase.wantID {
				t.Fatalf("ID = %q, want %q", got.ID, testCase.wantID)
			}
			if got.DisplayName != testCase.wantDisplay {
				t.Fatalf("DisplayName = %q, want %q", got.DisplayName, testCase.wantDisplay)
			}
			if got.SupportsThinking != testCase.wantThinking {
				t.Fatalf("SupportsThinking = %t, want %t", got.SupportsThinking, testCase.wantThinking)
			}
			if got.Kind != SubscriptionCommandCode {
				t.Fatalf("Kind = %q, want %q", got.Kind, SubscriptionCommandCode)
			}
			if got.WireProtocol != ProviderOpenAI {
				t.Fatalf("WireProtocol = %q, want %q", got.WireProtocol, ProviderOpenAI)
			}
			if got.AuthType != AuthTypeSubscription {
				t.Fatalf("AuthType = %q, want %q", got.AuthType, AuthTypeSubscription)
			}
		})
	}
}

func TestCommandCodeEnrichModelKeepsExplicitVendor(t *testing.T) {
	desc := ModelDescriptor{ID: "custom-model", Kind: SubscriptionCustom, WireProtocol: ProviderAnthropic, AuthType: AuthTypeAPIKey}
	got := EnrichCommandCodeModel(desc)
	if got.Kind != SubscriptionCustom {
		t.Fatalf("Kind = %q, want %q", got.Kind, SubscriptionCustom)
	}
	if got.WireProtocol != ProviderAnthropic {
		t.Fatalf("WireProtocol = %q, want %q", got.WireProtocol, ProviderAnthropic)
	}
	if got.AuthType != AuthTypeAPIKey {
		t.Fatalf("AuthType = %q, want %q", got.AuthType, AuthTypeAPIKey)
	}
}

// foreignKey is a fake credential that does not use the ok_live_ prefix.
const foreignKey = "vendor-test-abcdefghijklmnopqrstghij"

func TestOpenKodoValidateKey(t *testing.T) {
	valid := "ok_live_abcdefghijklmnopqrstuvwx"
	cases := []struct {
		name          string
		key           string
		wantPresent   bool
		wantPrefix    bool
		wantValid     bool
		wantLength    int
		wantMasked    string
		wantIssues    int
		wantIssueText string
	}{
		{
			name:          "missing",
			key:           "",
			wantPresent:   false,
			wantMasked:    "",
			wantIssues:    1,
			wantIssueText: "missing",
		},
		{
			name:        "valid live key",
			key:         valid,
			wantPresent: true,
			wantPrefix:  true,
			wantValid:   true,
			wantLength:  len(valid),
			wantMasked:  "ok_live_****uvwx",
		},
		{
			name:          "padded live key",
			key:           "  " + valid + "  ",
			wantPresent:   true,
			wantPrefix:    true,
			wantValid:     false,
			wantLength:    len(valid),
			wantMasked:    "ok_live_****uvwx",
			wantIssues:    1,
			wantIssueText: "surrounding whitespace",
		},
		{
			name:          "live key with inner whitespace",
			key:           "ok_live_abcde fghijklmnopqrstuvw",
			wantPresent:   true,
			wantPrefix:    true,
			wantValid:     false,
			wantLength:    len("ok_live_abcde fghijklmnopqrstuvw"),
			wantMasked:    "ok_live_****tuvw",
			wantIssues:    1,
			wantIssueText: "contains whitespace",
		},
		{
			name:          "short live key",
			key:           "ok_live_short",
			wantPresent:   true,
			wantPrefix:    true,
			wantValid:     false,
			wantLength:    len("ok_live_short"),
			wantMasked:    "ok_live_****hort",
			wantIssues:    1,
			wantIssueText: "length",
		},
		{
			name:          "live prefix only",
			key:           "ok_live_ab",
			wantPresent:   true,
			wantPrefix:    true,
			wantValid:     false,
			wantLength:    len("ok_live_ab"),
			wantMasked:    "ok_live_****",
			wantIssues:    1,
			wantIssueText: "length",
		},
		{
			name:          "foreign key shape",
			key:           foreignKey,
			wantPresent:   true,
			wantPrefix:    false,
			wantValid:     false,
			wantLength:    len(foreignKey),
			wantMasked:    "vend****ghij",
			wantIssues:    1,
			wantIssueText: "ok_live_",
		},
		{
			name:          "oversized live key",
			key:           "ok_live_" + strings.Repeat("a", 150),
			wantPresent:   true,
			wantPrefix:    true,
			wantValid:     false,
			wantLength:    len("ok_live_") + 150,
			wantMasked:    "ok_live_****aaaa",
			wantIssues:    1,
			wantIssueText: "length",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := ValidateOpenKodoKey(testCase.key)
			if got.Present != testCase.wantPresent {
				t.Fatalf("Present = %t, want %t", got.Present, testCase.wantPresent)
			}
			if got.HasLivePrefix != testCase.wantPrefix {
				t.Fatalf("HasLivePrefix = %t, want %t", got.HasLivePrefix, testCase.wantPrefix)
			}
			if got.LooksValid != testCase.wantValid {
				t.Fatalf("LooksValid = %t, want %t", got.LooksValid, testCase.wantValid)
			}
			if got.Length != testCase.wantLength {
				t.Fatalf("Length = %d, want %d", got.Length, testCase.wantLength)
			}
			if got.Masked != testCase.wantMasked {
				t.Fatalf("Masked = %q, want %q", got.Masked, testCase.wantMasked)
			}
			if len(got.Issues) != testCase.wantIssues {
				t.Fatalf("Issues = %v, want %d issue(s)", got.Issues, testCase.wantIssues)
			}
			if testCase.wantIssueText != "" && !strings.Contains(strings.Join(got.Issues, "; "), testCase.wantIssueText) {
				t.Fatalf("Issues = %v, want one mentioning %q", got.Issues, testCase.wantIssueText)
			}
		})
	}
}

func TestOpenKodoValidateKeyNeverLeaksSecret(t *testing.T) {
	secrets := []string{
		"ok_live_abcdefghijklmnopqrstuvwx",
		"ok_live_short",
		foreignKey,
		"  ok_live_abcdefghijklmnopqrstuvwx  ",
	}
	for _, secret := range secrets {
		diagnostic := ValidateOpenKodoKey(secret)
		raw := strings.TrimSpace(secret)
		if diagnostic.Masked == raw {
			t.Fatalf("Masked leaked the key for %q", secret)
		}
		if strings.Contains(diagnostic.Masked, raw) {
			t.Fatalf("Masked %q contains the raw key", diagnostic.Masked)
		}
		joined := strings.Join(diagnostic.Issues, "; ")
		if strings.Contains(joined, raw) || strings.Contains(joined, secret) {
			t.Fatalf("Issues leaked the key: %q", joined)
		}
		// The masked hint must not expose the middle of a long secret.
		if len(raw) > 16 && strings.Contains(diagnostic.Masked, raw[8:16]) {
			t.Fatalf("Masked %q exposes the middle of the key", diagnostic.Masked)
		}
	}
}

func TestOpenKodoDetectAPIKey(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "configured", env: map[string]string{envOpenKodoAPIKey: "ok_live_abcdefghijklmnopqrstuvwx"}, want: "ok_live_abcdefghijklmnopqrstuvwx"},
		{name: "padded", env: map[string]string{envOpenKodoAPIKey: "  ok_live_padded  "}, want: "ok_live_padded"},
		{name: "blank", env: map[string]string{envOpenKodoAPIKey: "   "}, want: ""},
		{name: "unset", env: map[string]string{}, want: ""},
		{name: "ignores other vendors", env: map[string]string{envCommandCodeAPIKey: "cmd-key"}, want: ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := DetectOpenKodoAPIKey(fakeEnv(testCase.env)); got != testCase.want {
				t.Fatalf("DetectOpenKodoAPIKey = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestOpenKodoDetectAPIKeyNilGetenv(t *testing.T) {
	t.Setenv(envOpenKodoAPIKey, "ok_live_from_process")
	if got := DetectOpenKodoAPIKey(nil); got != "ok_live_from_process" {
		t.Fatalf("DetectOpenKodoAPIKey(nil) = %q, want %q", got, "ok_live_from_process")
	}
}

func TestOpenKodoEndpointForProtocol(t *testing.T) {
	cases := []struct {
		name     string
		baseURL  string
		protocol string
		want     string
	}{
		{name: "responses on primary", baseURL: "https://api.openkodo.dev/v1", protocol: "openai-responses", want: "https://api.openkodo.dev/v1/responses"},
		{name: "responses alias", baseURL: "https://api.openkodo.dev/v1/", protocol: "responses", want: "https://api.openkodo.dev/v1/responses"},
		{name: "chat completions on backup", baseURL: "https://api.openkodo.ai/v1", protocol: "openai", want: "https://api.openkodo.ai/v1/chat/completions"},
		{name: "chat completions alias", baseURL: "https://api.openkodo.dev/v1/", protocol: "chat-completions", want: "https://api.openkodo.dev/v1/chat/completions"},
		{name: "messages on primary", baseURL: "https://api.openkodo.dev/v1", protocol: "anthropic", want: "https://api.openkodo.dev/v1/messages"},
		{name: "messages alias", baseURL: "https://api.openkodo.dev/v1", protocol: "messages", want: "https://api.openkodo.dev/v1/messages"},
		{name: "duplicated v1 segment is collapsed", baseURL: "https://api.openkodo.ai/v1/v1", protocol: "openai", want: "https://api.openkodo.ai/v1/chat/completions"},
		{name: "base without v1 gains one", baseURL: "https://api.openkodo.dev", protocol: "anthropic", want: "https://api.openkodo.dev/v1/messages"},
		{name: "unknown protocol defaults to responses", baseURL: "https://api.openkodo.dev/v1", protocol: "bogus", want: "https://api.openkodo.dev/v1/responses"},
		{name: "empty protocol defaults to responses", baseURL: "https://api.openkodo.dev/v1", protocol: "", want: "https://api.openkodo.dev/v1/responses"},
		{name: "empty base falls back to primary", baseURL: "", protocol: "anthropic", want: "https://api.openkodo.dev/v1/messages"},
		{name: "invalid base falls back to primary", baseURL: "not-a-url", protocol: "openai", want: "https://api.openkodo.dev/v1/chat/completions"},
		{name: "padded base is trimmed", baseURL: "  https://api.openkodo.ai/v1  ", protocol: "openai-responses", want: "https://api.openkodo.ai/v1/responses"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := OpenKodoEndpointForProtocol(testCase.baseURL, testCase.protocol); got != testCase.want {
				t.Fatalf("OpenKodoEndpointForProtocol(%q, %q) = %q, want %q", testCase.baseURL, testCase.protocol, got, testCase.want)
			}
		})
	}
}

func TestOpenKodoProtocolMetadata(t *testing.T) {
	cases := []struct {
		raw      string
		want     OpenKodoProtocol
		wantOK   bool
		provider Provider
		path     string
	}{
		{raw: "openai-responses", want: OpenKodoProtocolResponses, wantOK: true, provider: ProviderOpenAIResponses, path: "/responses"},
		{raw: "Responses", want: OpenKodoProtocolResponses, wantOK: true, provider: ProviderOpenAIResponses, path: "/responses"},
		{raw: "openai", want: OpenKodoProtocolChat, wantOK: true, provider: ProviderOpenAI, path: "/chat/completions"},
		{raw: "chat-completions", want: OpenKodoProtocolChat, wantOK: true, provider: ProviderOpenAI, path: "/chat/completions"},
		{raw: "anthropic", want: OpenKodoProtocolAnthropic, wantOK: true, provider: ProviderAnthropic, path: "/messages"},
		{raw: "messages", want: OpenKodoProtocolAnthropic, wantOK: true, provider: ProviderAnthropic, path: "/messages"},
		{raw: "gemini", want: OpenKodoProtocolResponses, wantOK: false, provider: ProviderOpenAIResponses, path: "/responses"},
		{raw: "  ", want: OpenKodoProtocolResponses, wantOK: false, provider: ProviderOpenAIResponses, path: "/responses"},
	}
	for _, testCase := range cases {
		t.Run("protocol_"+testCase.raw, func(t *testing.T) {
			got, ok := ParseOpenKodoProtocol(testCase.raw)
			if got != testCase.want || ok != testCase.wantOK {
				t.Fatalf("ParseOpenKodoProtocol(%q) = (%q, %t), want (%q, %t)", testCase.raw, got, ok, testCase.want, testCase.wantOK)
			}
			if provider := got.Provider(); provider != testCase.provider {
				t.Fatalf("%q.Provider() = %q, want %q", got, provider, testCase.provider)
			}
			if path := got.Path(); path != testCase.path {
				t.Fatalf("%q.Path() = %q, want %q", got, path, testCase.path)
			}
		})
	}
}

func TestOpenKodoCandidateBaseURLs(t *testing.T) {
	cases := []struct {
		name      string
		preferred string
		want      []string
	}{
		{
			name:      "no preference lists primary then backup",
			preferred: "",
			want:      []string{"https://api.openkodo.dev/v1", "https://api.openkodo.ai/v1"},
		},
		{
			name:      "primary preference is deduplicated",
			preferred: "https://api.openkodo.dev/v1/",
			want:      []string{"https://api.openkodo.dev/v1", "https://api.openkodo.ai/v1"},
		},
		{
			name:      "backup preference comes first",
			preferred: "https://api.openkodo.ai/v1",
			want:      []string{"https://api.openkodo.ai/v1", "https://api.openkodo.dev/v1"},
		},
		{
			name:      "custom gateway comes first",
			preferred: "https://gw.example.com/openkodo/v1",
			want:      []string{"https://gw.example.com/openkodo/v1", "https://api.openkodo.dev/v1", "https://api.openkodo.ai/v1"},
		},
		{
			name:      "invalid preference is ignored",
			preferred: "not-a-url",
			want:      []string{"https://api.openkodo.dev/v1", "https://api.openkodo.ai/v1"},
		},
		{
			name:      "whitespace preference is ignored",
			preferred: "   ",
			want:      []string{"https://api.openkodo.dev/v1", "https://api.openkodo.ai/v1"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := OpenKodoCandidateBaseURLs(testCase.preferred)
			if !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("OpenKodoCandidateBaseURLs(%q) = %v, want %v", testCase.preferred, got, testCase.want)
			}
			seen := make(map[string]struct{}, len(got))
			for _, base := range got {
				if _, duplicate := seen[base]; duplicate {
					t.Fatalf("duplicate candidate %q in %v", base, got)
				}
				seen[base] = struct{}{}
			}
		})
	}
}

func TestOpenKodoProfileDefaults(t *testing.T) {
	profile := OpenKodoProfile()
	if profile.Kind != SubscriptionOpenKodo {
		t.Fatalf("Kind = %q, want %q", profile.Kind, SubscriptionOpenKodo)
	}
	if profile.AuthType != AuthTypeSubscription {
		t.Fatalf("AuthType = %q, want %q", profile.AuthType, AuthTypeSubscription)
	}
	if profile.BaseURL != "https://api.openkodo.dev/v1" {
		t.Fatalf("BaseURL = %q, want the primary OpenKodo endpoint", profile.BaseURL)
	}
	if !reflect.DeepEqual(profile.FallbackBaseURLs, []string{openKodoBackupBaseURL}) {
		t.Fatalf("FallbackBaseURLs = %v, want the backup endpoint", profile.FallbackBaseURLs)
	}
	if !reflect.DeepEqual(profile.APIKeyEnvVars, []string{envOpenKodoAPIKey}) {
		t.Fatalf("APIKeyEnvVars = %v, want [%s]", profile.APIKeyEnvVars, envOpenKodoAPIKey)
	}
	if profile.WireProtocol != ProviderOpenAIResponses {
		t.Fatalf("WireProtocol = %q, want %q", profile.WireProtocol, ProviderOpenAIResponses)
	}
	if profile.DefaultProtocol != string(OpenKodoProtocolResponses) {
		t.Fatalf("DefaultProtocol = %q, want %q", profile.DefaultProtocol, OpenKodoProtocolResponses)
	}
	for _, protocol := range []string{"openai-responses", "openai", "anthropic", "responses", "chat-completions", "messages"} {
		if !profile.SupportsProtocol(protocol) {
			t.Fatalf("SupportsProtocol(%q) = false, want true", protocol)
		}
	}
	if profile.SupportsProtocol("gemini") {
		t.Fatal("SupportsProtocol(gemini) = true, want false")
	}
	if profile.ModelDiscoveryURL != "https://api.openkodo.dev/v1/models" {
		t.Fatalf("ModelDiscoveryURL = %q, want the models endpoint", profile.ModelDiscoveryURL)
	}
	if profile.MetadataSource != metadataSourceFallback {
		t.Fatalf("MetadataSource = %q, want %q", profile.MetadataSource, metadataSourceFallback)
	}
	if len(profile.Models) == 0 {
		t.Fatal("Models is empty, want the fallback model metadata")
	}
	foundDefault := false
	for _, model := range profile.Models {
		if model.ID == profile.DefaultModel {
			foundDefault = true
		}
		if model.Kind != SubscriptionOpenKodo {
			t.Fatalf("model %q Kind = %q, want %q", model.ID, model.Kind, SubscriptionOpenKodo)
		}
		if model.DisplayName == "" {
			t.Fatalf("model %q has no display name", model.ID)
		}
		if model.AuthType != AuthTypeSubscription {
			t.Fatalf("model %q AuthType = %q, want %q", model.ID, model.AuthType, AuthTypeSubscription)
		}
		if model.ContextWindow <= 0 {
			t.Fatalf("model %q has no context window", model.ID)
		}
	}
	if !foundDefault {
		t.Fatalf("DefaultModel %q is missing from the fallback models", profile.DefaultModel)
	}
	if len(profile.Notes) == 0 {
		t.Fatal("Notes is empty, want at least one note")
	}

	plan := SubscriptionPlan{
		ID:           "openkodo",
		Kind:         profile.Kind,
		AuthType:     profile.AuthType,
		WireProtocol: profile.WireProtocol,
		BaseURL:      profile.BaseURL,
		APIKey:       "ok_live_key_for_validation",
		Enabled:      true,
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("plan built from the profile must validate: %v", err)
	}
}

func TestOpenKodoEnrichModel(t *testing.T) {
	cases := []struct {
		name         string
		desc         ModelDescriptor
		wantDisplay  string
		wantContext  int
		wantThinking bool
	}{
		{
			name:         "exact fallback entry",
			desc:         ModelDescriptor{ID: "deepseek-v4"},
			wantDisplay:  "DeepSeek V4",
			wantContext:  262144,
			wantThinking: true,
		},
		{
			name:         "exact chat entry keeps the chat variant metadata",
			desc:         ModelDescriptor{ID: "deepseek-v4-chat"},
			wantDisplay:  "DeepSeek V4 Chat",
			wantContext:  131072,
			wantThinking: false,
		},
		{
			name:         "prefix match inherits the base entry",
			desc:         ModelDescriptor{ID: "hunyuan-4-preview"},
			wantDisplay:  "Hunyuan 4",
			wantContext:  196608,
			wantThinking: true,
		},
		{
			name:         "longest prefix wins",
			desc:         ModelDescriptor{ID: "hunyuan-4-turbo-2026"},
			wantDisplay:  "Hunyuan 4 Turbo",
			wantContext:  131072,
			wantThinking: true,
		},
		{
			name:         "explicit metadata is kept",
			desc:         ModelDescriptor{ID: "muse-ember", DisplayName: "Muse Ember Preview", ContextWindow: 32000},
			wantDisplay:  "Muse Ember Preview",
			wantContext:  32000,
			wantThinking: true,
		},
		{
			name:         "chat variant keeps the non reasoning fallback metadata",
			desc:         ModelDescriptor{ID: "muse-ember-instruct"},
			wantDisplay:  "Muse Ember Instruct",
			wantContext:  131072,
			wantThinking: false,
		},
		{
			name:         "unknown model falls back to the id",
			desc:         ModelDescriptor{ID: "openkodo/unknown-model-x"},
			wantDisplay:  "Unknown Model X",
			wantContext:  0,
			wantThinking: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := EnrichOpenKodoModel(testCase.desc)
			if got.DisplayName != testCase.wantDisplay {
				t.Fatalf("DisplayName = %q, want %q", got.DisplayName, testCase.wantDisplay)
			}
			if got.ContextWindow != testCase.wantContext {
				t.Fatalf("ContextWindow = %d, want %d", got.ContextWindow, testCase.wantContext)
			}
			if got.SupportsThinking != testCase.wantThinking {
				t.Fatalf("SupportsThinking = %t, want %t", got.SupportsThinking, testCase.wantThinking)
			}
			if got.Kind != SubscriptionOpenKodo {
				t.Fatalf("Kind = %q, want %q", got.Kind, SubscriptionOpenKodo)
			}
			if got.WireProtocol != ProviderOpenAI {
				t.Fatalf("WireProtocol = %q, want %q", got.WireProtocol, ProviderOpenAI)
			}
		})
	}
}

func TestMagpieNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "bare host", raw: "https://gw.example.com", want: "https://gw.example.com"},
		{name: "trailing slash", raw: "https://gw.example.com/", want: "https://gw.example.com"},
		{name: "trailing v1", raw: "https://gw.example.com/v1", want: "https://gw.example.com"},
		{name: "trailing v1 and slash", raw: "https://gw.example.com/v1/", want: "https://gw.example.com"},
		{name: "duplicated v1", raw: "https://gw.example.com/v1/v1/", want: "https://gw.example.com"},
		{name: "nested path", raw: "https://gw.example.com/gateway/v1", want: "https://gw.example.com/gateway"},
		{name: "padded url", raw: "  https://gw.example.com/v1  ", want: "https://gw.example.com"},
		{name: "http with port", raw: "http://localhost:8080/v1", want: "http://localhost:8080"},
		{name: "query string is dropped", raw: "https://gw.example.com/v1?api_key=leaked", want: "https://gw.example.com"},
		{name: "fragment is dropped", raw: "https://gw.example.com/v1#section", want: "https://gw.example.com"},
		{name: "credentials are dropped", raw: "https://user:secret@gw.example.com/v1", want: "https://gw.example.com"},
		{name: "scheme is lower cased", raw: "HTTPS://gw.example.com/v1", want: "https://gw.example.com"},
		{name: "path containing v1 is kept", raw: "https://gw.example.com/v1/tenant", want: "https://gw.example.com/v1/tenant"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := NormalizeMagpieBaseURL(testCase.raw)
			if err != nil {
				t.Fatalf("NormalizeMagpieBaseURL(%q) returned %v", testCase.raw, err)
			}
			if got != testCase.want {
				t.Fatalf("NormalizeMagpieBaseURL(%q) = %q, want %q", testCase.raw, got, testCase.want)
			}
		})
	}
}

func TestMagpieNormalizeBaseURLRejects(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "whitespace", raw: "   "},
		{name: "relative path", raw: "/v1"},
		{name: "host without scheme", raw: "gw.example.com/v1"},
		{name: "unsupported scheme", raw: "ftp://gw.example.com/v1"},
		{name: "missing host", raw: "https://"},
		{name: "broken url", raw: "://gw"},
		{name: "secret shaped garbage", raw: "magpie-secret-token"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := NormalizeMagpieBaseURL(testCase.raw)
			if err == nil {
				t.Fatalf("NormalizeMagpieBaseURL(%q) = %q, want an error", testCase.raw, got)
			}
			if !errors.Is(err, ErrInvalidMagpieBaseURL) {
				t.Fatalf("error %v does not wrap ErrInvalidMagpieBaseURL", err)
			}
			if strings.Contains(err.Error(), testCase.raw) && testCase.raw != "" {
				t.Fatalf("error %q echoes the rejected value", err.Error())
			}
			if got != "" {
				t.Fatalf("NormalizeMagpieBaseURL(%q) returned %q with an error", testCase.raw, got)
			}
		})
	}
}

func TestMagpieURLJoinsEndpoints(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		path    string
		want    string
	}{
		{name: "hello", baseURL: "https://gw.example.com/v1", path: magpieHelloPath, want: "https://gw.example.com/api/hello"},
		{name: "models", baseURL: "https://gw.example.com/v1/", path: magpieModelsPath, want: "https://gw.example.com/v1/models"},
		{name: "quotas", baseURL: "https://gw.example.com", path: magpieQuotasPath, want: "https://gw.example.com/v1/magpie/quotas"},
		{name: "route", baseURL: "https://gw.example.com/gateway/v1", path: magpieRoutePath, want: "https://gw.example.com/gateway/v1/magpie/route"},
		{name: "missing leading slash", baseURL: "https://gw.example.com", path: "v1/models", want: "https://gw.example.com/v1/models"},
		{name: "no path", baseURL: "https://gw.example.com/v1", path: "", want: "https://gw.example.com"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := MagpieURL(testCase.baseURL, testCase.path)
			if err != nil {
				t.Fatalf("MagpieURL(%q, %q) returned %v", testCase.baseURL, testCase.path, err)
			}
			if got != testCase.want {
				t.Fatalf("MagpieURL(%q, %q) = %q, want %q", testCase.baseURL, testCase.path, got, testCase.want)
			}
		})
	}

	if _, err := MagpieURL("ftp://gw.example.com", magpieModelsPath); !errors.Is(err, ErrInvalidMagpieBaseURL) {
		t.Fatalf("MagpieURL with an invalid base returned %v, want ErrInvalidMagpieBaseURL", err)
	}

	paths := MagpieEndpointPaths()
	wantPaths := []string{"/api/hello", "/v1/models", "/v1/magpie/quotas", "/v1/magpie/route"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("MagpieEndpointPaths() = %v, want %v", paths, wantPaths)
	}
}

func TestMagpieClassifyModel(t *testing.T) {
	cases := []struct {
		modelID string
		want    MagpieModelClass
	}{
		{modelID: "group/fast", want: MagpieModelClassGroup},
		{modelID: "group/claude-and-gpt", want: MagpieModelClassGroup},
		{modelID: "GROUP/fast", want: MagpieModelClassGroup},
		{modelID: "  group/fast  ", want: MagpieModelClassGroup},
		{modelID: "auto/balanced", want: MagpieModelClassAuto},
		{modelID: "auto/cheapest", want: MagpieModelClassAuto},
		{modelID: "AUTO/balanced", want: MagpieModelClassAuto},
		{modelID: "deepseek/v4", want: MagpieModelClassDirect},
		{modelID: "anthropic/claude-sonnet-4-5", want: MagpieModelClassDirect},
		{modelID: "openai/gpt-5", want: MagpieModelClassDirect},
		{modelID: "", want: MagpieModelClassUnknown},
		{modelID: "   ", want: MagpieModelClassUnknown},
		{modelID: "group/", want: MagpieModelClassUnknown},
		{modelID: "group", want: MagpieModelClassUnknown},
		{modelID: "auto/", want: MagpieModelClassUnknown},
		{modelID: "auto", want: MagpieModelClassUnknown},
		{modelID: "gpt-4o", want: MagpieModelClassUnknown},
		{modelID: "/model", want: MagpieModelClassUnknown},
		{modelID: "provider/", want: MagpieModelClassUnknown},
		{modelID: "provider//model", want: MagpieModelClassUnknown},
	}
	for _, testCase := range cases {
		t.Run("classify_"+testCase.modelID, func(t *testing.T) {
			if got := ClassifyMagpieModel(testCase.modelID); got != testCase.want {
				t.Fatalf("ClassifyMagpieModel(%q) = %q, want %q", testCase.modelID, got, testCase.want)
			}
		})
	}
}

func TestMagpieSessionHeader(t *testing.T) {
	cases := []struct {
		name      string
		sessionID string
		want      string
	}{
		{name: "plain id", sessionID: "sess-123", want: "sess-123"},
		{name: "surrounding whitespace", sessionID: "  sess-123  ", want: "sess-123"},
		{name: "inner whitespace", sessionID: "sess 123", want: "sess123"},
		{name: "tabs and newlines", sessionID: "\tsess\n123\r", want: "sess123"},
		{name: "empty", sessionID: "", want: ""},
		{name: "whitespace only", sessionID: "   \t\n ", want: ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			headers := MagpieSessionHeader(testCase.sessionID)
			got := headers.Get(MagpieSessionHeaderName)
			if got != testCase.want {
				t.Fatalf("MagpieSessionHeader(%q) = %q, want %q", testCase.sessionID, got, testCase.want)
			}
			if testCase.want == "" {
				if len(headers) != 0 {
					t.Fatalf("MagpieSessionHeader(%q) = %v, want no header", testCase.sessionID, headers)
				}
				return
			}
			if len(headers) != 1 {
				t.Fatalf("MagpieSessionHeader(%q) = %v, want exactly one header", testCase.sessionID, headers)
			}
			if headers.Get("Content-Type") != "" {
				t.Fatal("unexpected extra header")
			}
		})
	}
}

func TestMagpieSessionHeaderRejectsInjection(t *testing.T) {
	sessionID := "sess-123\r\nX-Injected: yes"
	headers := MagpieSessionHeader(sessionID)
	if got := headers.Get("X-Injected"); got != "" {
		t.Fatalf("X-Injected = %q, want absent", got)
	}
	if len(headers) != 1 {
		t.Fatalf("headers = %v, want exactly the session header", headers)
	}
	for name, values := range headers {
		if name != MagpieSessionHeaderName {
			t.Fatalf("unexpected header %q", name)
		}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				t.Fatalf("session header value %q carries a line break", value)
			}
			if strings.ContainsAny(value, " \t") {
				t.Fatalf("session header value %q carries whitespace", value)
			}
		}
	}
}

func TestMagpieSessionHeaderLengthCap(t *testing.T) {
	headers := MagpieSessionHeader(strings.Repeat("s", maxMagpieSessionLen+40))
	got := headers.Get(MagpieSessionHeaderName)
	if runes := []rune(got); len(runes) != maxMagpieSessionLen {
		t.Fatalf("session header length = %d, want %d", len(runes), maxMagpieSessionLen)
	}
}
