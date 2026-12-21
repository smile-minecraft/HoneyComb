package swarm

import (
	"context"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
)

// Provider environment variables read by the default model client factory.
const (
	openAIAPIKeyEnv     = "OPENAI_API_KEY"
	openAIBaseURLEnv    = "OPENAI_BASE_URL"
	anthropicAPIKeyEnv  = "ANTHROPIC_API_KEY"
	anthropicBaseURLEnv = "ANTHROPIC_BASE_URL"
	geminiAPIKeyEnv     = "GEMINI_API_KEY"
	geminiBaseURLEnv    = "GEMINI_BASE_URL"
)

// runnerFactoryFor builds the default sandbox runner factory of a data root.
// Every runner gets the role, the scope paths and the command presets of its
// spec. A configured layout makes the runner spill below <data>/spill/sandbox
// instead of the system temporary directory; an unconfigured one keeps the
// documented sandbox default. A caller that sets Config.RunnerFactory keeps
// full control of the runner it builds.
func runnerFactoryFor(layout dataroot.Layout) RunnerFactory {
	spillDir := layout.SandboxSpillDir()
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
	provider := ProviderFromModel(spec.Model)
	apiKey, baseURL := ProviderEnv(provider)
	return llm.NewClient(llm.Options{Provider: provider, APIKey: apiKey, BaseURL: baseURL})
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
