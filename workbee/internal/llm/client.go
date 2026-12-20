package llm

import (
	"fmt"
	"net/http"
	"strings"
)

// Default provider endpoints used when Options.BaseURL is empty.
const (
	defaultOpenAIBaseURL    = "https://api.openai.com/v1"
	defaultAnthropicBaseURL = "https://api.anthropic.com/v1"
	defaultGeminiBaseURL    = "https://generativelanguage.googleapis.com/v1beta"
)

// anthropicVersion is the Anthropic API version sent with every request.
const anthropicVersion = "2023-06-01"

// Options configures a provider client.
type Options struct {
	// Provider selects the wire protocol adapter.
	Provider Provider
	// BaseURL overrides the provider endpoint, for example an httptest server
	// or a self hosted OpenAI-compatible gateway.
	BaseURL string
	// APIKey authenticates the request. Self hosted endpoints may accept an
	// empty key.
	APIKey string
	// HTTPClient overrides the HTTP client; nil uses a default client.
	HTTPClient *http.Client
	// Retry configures transient failure backoff. The zero value uses
	// DefaultRetryPolicy.
	Retry RetryPolicy
	// Headers are added to every request.
	Headers http.Header
	// ReasoningField names the delta field that carries model reasoning when a
	// gateway advertises a compatibility name such as "reasoning_content" or
	// "reasoning". The zero value keeps the built in reasoning_content then
	// reasoning lookup.
	ReasoningField string
	// TokenSource supplies a bearer credential that is fetched before every
	// request, which is how an OAuth subscription such as Codex stays usable
	// across a refresh: the source refreshes the access token once and every
	// request picks the fresh value up. It is honoured by the OpenAI and
	// OpenAI Responses providers; a token it returns replaces the Authorization
	// header APIKey would have set, while an empty APIKey behaviour is
	// unchanged. A nil TokenSource keeps the APIKey path exactly as it was.
	TokenSource CodexTokenProvider
}

// NewClient builds a streaming client for the requested provider.
func NewClient(opts Options) (Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")

	headers := opts.Headers.Clone()
	if headers == nil {
		headers = http.Header{}
	}

	switch opts.Provider {
	case ProviderOpenAI, ProviderOpenAIResponses:
		if baseURL == "" {
			baseURL = defaultOpenAIBaseURL
		}
		if opts.APIKey != "" {
			headers.Set("Authorization", "Bearer "+opts.APIKey)
		}
	case ProviderAnthropic:
		if baseURL == "" {
			baseURL = defaultAnthropicBaseURL
		}
		headers.Set("anthropic-version", anthropicVersion)
		if opts.APIKey != "" {
			headers.Set("x-api-key", opts.APIKey)
		}
	case ProviderGemini:
		if baseURL == "" {
			baseURL = defaultGeminiBaseURL
		}
		if opts.APIKey != "" {
			headers.Set("x-goog-api-key", opts.APIKey)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrInvalidRequest, opts.Provider)
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	retry := opts.Retry
	if retry.isZero() {
		retry = DefaultRetryPolicy()
	}

	shared := &transport{
		provider: opts.Provider,
		baseURL:  baseURL,
		client:   httpClient,
		retry:    retry,
		headers:  headers,
	}
	switch opts.Provider {
	case ProviderOpenAI, ProviderOpenAIResponses:
		// Only the OpenAI wire protocols authenticate with a bearer token, so
		// every other provider keeps its credential header untouched.
		shared.tokenSource = opts.TokenSource
	}

	switch opts.Provider {
	case ProviderOpenAI:
		return &openAIClient{transport: shared, reasoningField: opts.ReasoningField}, nil
	case ProviderOpenAIResponses:
		return &responsesClient{transport: shared}, nil
	case ProviderAnthropic:
		return &anthropicClient{transport: shared}, nil
	default:
		return &geminiClient{transport: shared}, nil
	}
}
