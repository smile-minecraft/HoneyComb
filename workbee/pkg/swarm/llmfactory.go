package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

// Provider environment variables read by the default model client factory.
const (
	openAIAPIKeyEnv     = childenv.OpenAIAPIKey
	openAIBaseURLEnv    = "OPENAI_BASE_URL"
	anthropicAPIKeyEnv  = childenv.AnthropicAPIKey
	anthropicBaseURLEnv = "ANTHROPIC_BASE_URL"
	geminiAPIKeyEnv     = childenv.GeminiAPIKey
	geminiBaseURLEnv    = "GEMINI_BASE_URL"
)

// Environment variables that select the model provider of a hosted WorkBee
// run. They take precedence over the provider variables above when present.
const (
	WorkBeeModelEnv        = "WORKBEE_MODEL"
	WorkBeeProviderEnv     = "WORKBEE_PROVIDER"
	WorkBeeBaseURLEnv      = "WORKBEE_BASE_URL"
	WorkBeeAPIKeyEnv       = childenv.WorkBeeAPIKey
	WorkBeeExtraHeadersEnv = childenv.WorkBeeExtraHeaders
)

// ProviderConfig is a provider selection resolved by the embedding host. The
// string fields keep the host independent of the internal model package.
type ProviderConfig struct {
	Provider     string
	BaseURL      string
	APIKey       string
	ExtraHeaders map[string]string
}

// ProviderSettings is the resolved access configuration of one model. The
// WORKBEE_* overrides are applied when those variables are present, otherwise
// the provider defaults selected by the model prefix are used.
type ProviderSettings struct {
	Provider llm.Provider
	APIKey   string
	BaseURL  string
	Headers  http.Header
	FromEnv  bool
}

// runnerFactoryFor builds the default sandbox runner factory of a data root.
// Every runner gets the role, the scope paths and the command presets of its
// spec. A configured layout makes the runner spill below <data>/spill/sandbox
// instead of the system temporary directory; an unconfigured one keeps the
// documented sandbox default. A caller that sets Config.RunnerFactory keeps
// full control of the runner it builds.
func runnerFactoryFor(layout dataroot.Layout) RunnerFactory {
	spillDir := layout.SandboxSpillDir()
	toolCacheRoot := layout.ToolchainCacheDir()
	return func(ctx context.Context, spec RunSpec) (*sandbox.Runner, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		role := sandbox.RoleWorker
		if spec.Role == protocol.RoleReviewer {
			role = sandbox.RoleReviewer
		}
		return sandbox.NewRunner(sandbox.Config{Policy: sandbox.Policy{
			Role:           role,
			WorktreeRoot:   spec.WorktreePath,
			ScopePaths:     append([]string(nil), spec.ScopePaths...),
			AllowedPresets: append([]string(nil), spec.AllowedPresets...),
			SpillDir:       spillDir,
			ToolCacheRoot:  toolCacheRoot,
			LocalIPC:       spec.LocalIPC,
		}})
	}
}

// defaultMCPFactory connects and initializes one MCP server of a bee.
func defaultMCPFactory(ctx context.Context, spec protocol.MCPServerSpec) (*mcpclient.Client, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	client, err := mcpclient.New(mcpclient.Options{Spec: spec})
	if err != nil {
		return nil, err
	}
	if _, err := client.Initialize(ctx); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

// defaultLLMFactory builds the model client of one bee from the provider the
// model identifier implies and the matching environment variables.
func defaultLLMFactory(ctx context.Context, spec RunSpec) (llm.Client, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return NewLLMClient(spec.Model)
}

// NewLLMClient builds the model client selected by the environment for model.
func NewLLMClient(model string) (llm.Client, error) {
	settings, err := ResolveProviderSettings(model)
	if err != nil {
		return nil, err
	}
	return llm.NewClient(llm.Options{
		Provider: settings.Provider,
		APIKey:   settings.APIKey,
		BaseURL:  settings.BaseURL,
		Headers:  settings.Headers,
	})
}

// ResolveProviderSettings resolves the provider, endpoint, key and headers for
// model. Present WORKBEE_* variables override the matching provider defaults;
// variables that are absent keep their existing provider specific behaviour.
func ResolveProviderSettings(model string) (ProviderSettings, error) {
	provider := ProviderFromModel(model)
	if raw, ok := os.LookupEnv(WorkBeeProviderEnv); ok && strings.TrimSpace(raw) != "" {
		parsed, err := ParseProvider(raw)
		if err != nil {
			return ProviderSettings{}, err
		}
		provider = parsed
	}
	apiKey, baseURL := ProviderEnv(provider)
	settings := ProviderSettings{Provider: provider, APIKey: apiKey, BaseURL: baseURL}
	if raw, ok := os.LookupEnv(WorkBeeAPIKeyEnv); ok {
		settings.APIKey = raw
		settings.FromEnv = true
	}
	if raw, ok := os.LookupEnv(WorkBeeBaseURLEnv); ok {
		settings.BaseURL = strings.TrimSpace(raw)
		settings.FromEnv = true
	}
	if _, ok := os.LookupEnv(WorkBeeProviderEnv); ok {
		settings.FromEnv = true
	}
	if raw, ok := os.LookupEnv(WorkBeeExtraHeadersEnv); ok {
		settings.FromEnv = true
		headers, err := parseExtraHeaders(raw)
		if err != nil {
			return ProviderSettings{}, err
		}
		settings.Headers = headers
	}
	return settings, nil
}

// ParseProvider converts a wire protocol name into its provider adapter.
func ParseProvider(name string) (llm.Provider, error) {
	switch llm.Provider(strings.ToLower(strings.TrimSpace(name))) {
	case llm.ProviderOpenAI:
		return llm.ProviderOpenAI, nil
	case llm.ProviderOpenAIResponses:
		return llm.ProviderOpenAIResponses, nil
	case llm.ProviderAnthropic:
		return llm.ProviderAnthropic, nil
	case llm.ProviderGemini:
		return llm.ProviderGemini, nil
	default:
		return "", fmt.Errorf("unsupported provider %q", name)
	}
}

// parseExtraHeaders decodes the JSON object carried by WORKBEE_EXTRA_HEADERS.
func parseExtraHeaders(raw string) (http.Header, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("parse %s: %w", WorkBeeExtraHeadersEnv, err)
	}
	if len(values) == 0 {
		return nil, nil
	}
	headers := http.Header{}
	for name, value := range values {
		headers.Set(name, value)
	}
	return headers, nil
}

// LLMFactoryFrom builds an LLMFactory that resolves each run through resolve.
// A nil resolver or ok=false falls back to the environment driven defaults.
func LLMFactoryFrom(resolve func(RunSpec) (ProviderConfig, bool, error)) LLMFactory {
	return func(ctx context.Context, spec RunSpec) (llm.Client, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if resolve != nil {
			config, ok, err := resolve(spec)
			if err != nil {
				return nil, err
			}
			if ok {
				return newLLMClientFromConfig(config)
			}
		}
		return NewLLMClient(spec.Model)
	}
}

// newLLMClientFromConfig builds a client from a host supplied provider config.
func newLLMClientFromConfig(config ProviderConfig) (llm.Client, error) {
	provider, err := ParseProvider(config.Provider)
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	for name, value := range config.ExtraHeaders {
		headers.Set(name, value)
	}
	return llm.NewClient(llm.Options{
		Provider: provider,
		APIKey:   config.APIKey,
		BaseURL:  config.BaseURL,
		Headers:  headers,
	})
}

// ProviderFromModel maps a model identifier to the provider adapter that speaks
// its wire protocol. Unknown names default to the OpenAI compatible protocol.
func ProviderFromModel(model string) llm.Provider {
	name := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(name, "claude"):
		return llm.ProviderAnthropic
	case strings.HasPrefix(name, "gemini"):
		return llm.ProviderGemini
	default:
		return llm.ProviderOpenAI
	}
}

// ProviderEnv reports the API key and the optional base URL configured for a
// provider. An unset key is reported as an empty string.
func ProviderEnv(provider llm.Provider) (apiKey string, baseURL string) {
	switch provider {
	case llm.ProviderAnthropic:
		return os.Getenv(anthropicAPIKeyEnv), os.Getenv(anthropicBaseURLEnv)
	case llm.ProviderGemini:
		return os.Getenv(geminiAPIKeyEnv), os.Getenv(geminiBaseURLEnv)
	default:
		return os.Getenv(openAIAPIKeyEnv), os.Getenv(openAIBaseURLEnv)
	}
}
