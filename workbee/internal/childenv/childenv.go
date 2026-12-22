// Package childenv singles out the environment variables that carry model
// provider or WorkBee override credentials. Child processes spawned by WorkBee
// must not inherit them from the daemon environment.
package childenv

import "strings"

// Environment variables that carry model provider or WorkBee credentials.
const (
	WorkBeeAPIKey              = "WORKBEE_API_KEY"
	WorkBeeExtraHeaders        = "WORKBEE_EXTRA_HEADERS"
	OpenAIAPIKey               = "OPENAI_API_KEY"
	AnthropicAPIKey            = "ANTHROPIC_API_KEY"
	GeminiAPIKey               = "GEMINI_API_KEY"
	GoogleGenerativeAIAPIKey   = "GOOGLE_GENERATIVE_AI_API_KEY"
	DeepSeekAPIKey             = "DEEPSEEK_API_KEY"
	OpenRouterAPIKey           = "OPENROUTER_API_KEY"
	CommandCodeAPIKey          = "CMD_API_KEY"
	CommandCodeAPIKeyAlternate = "COMMAND_CODE_API_KEY"
	OpenKodoAPIKey             = "OPENKODO_API_KEY"
)

// SecretNames is the single list of credential environment variables.
var SecretNames = []string{
	WorkBeeAPIKey,
	WorkBeeExtraHeaders,
	OpenAIAPIKey,
	AnthropicAPIKey,
	GeminiAPIKey,
	GoogleGenerativeAIAPIKey,
	DeepSeekAPIKey,
	OpenRouterAPIKey,
	CommandCodeAPIKey,
	CommandCodeAPIKeyAlternate,
	OpenKodoAPIKey,
}

// IsSecret reports whether name is a provider credential variable. The
// comparison ignores case so Windows-style names are covered as well.
func IsSecret(name string) bool {
	for _, secret := range SecretNames {
		if strings.EqualFold(name, secret) {
			return true
		}
	}
	return false
}

// Name returns the portion of a KEY=VALUE environment entry before '='.
func Name(entry string) string {
	if index := strings.IndexByte(entry, '='); index >= 0 {
		return entry[:index]
	}
	return entry
}

// IsSecretEntry reports whether a KEY=VALUE environment entry holds a
// provider credential.
func IsSecretEntry(entry string) bool {
	return IsSecret(Name(entry))
}

// Strip returns a copy of env without provider credential entries.
func Strip(env []string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if IsSecretEntry(entry) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// StripMap returns a copy of overrides without provider credential entries.
func StripMap(overrides map[string]string) map[string]string {
	if len(overrides) == 0 {
		return nil
	}
	out := make(map[string]string, len(overrides))
	for key, value := range overrides {
		if IsSecret(key) {
			continue
		}
		out[key] = value
	}
	return out
}
