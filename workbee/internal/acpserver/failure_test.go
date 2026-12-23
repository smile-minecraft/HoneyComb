package acpserver

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// refusedKey is the error a model provider returns when no key reaches it, the
// shape that made a failed run look like an answer before.
func refusedKey() *llm.APIError {
	return &llm.APIError{
		Provider:   llm.ProviderAnthropic,
		StatusCode: 401,
		Type:       "authentication_error",
		Message:    "x-api-key header is required",
	}
}

func TestAFailedRunIsAnErrorTheHostCanActOn(t *testing.T) {
	broker := newTestBroker(t, &stubClient{streamErr: refusedKey()})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	response := client.response(client.promptCall(sessionID, "say hello"))
	rpcErr := errorOf(t, response)
	if code := errorCode(t, rpcErr); code != codeRunFailed {
		t.Fatalf("session/prompt error code = %d, want %d", code, codeRunFailed)
	}
	// One short line: the wrappers of the broker and the agent loop are gone,
	// the provider's answer stays.
	want := "anthropic: status 401: authentication_error: x-api-key header is required"
	if message, _ := rpcErr["message"].(string); message != want {
		t.Fatalf("session/prompt error message = %q, want %q", message, want)
	}
	data, _ := rpcErr["data"].(map[string]any)
	if reason, _ := data["reason"].(string); reason != ReasonModelNotConfigured {
		t.Fatalf("error data reason = %q, want %q", reason, ReasonModelNotConfigured)
	}
	if runID, _ := data["runId"].(string); runID == "" {
		t.Fatalf("error data = %v, want the run id", data)
	}
	if state, _ := data["state"].(string); state != "failed" {
		t.Fatalf("error data = %v, want state %q", data, "failed")
	}
}

func TestAFailedRunWithoutAModelOrKeyIsNamedAsSuch(t *testing.T) {
	broker := newTestBroker(t, &stubClient{streamErr: errString("llm: openai: no API key configured for provider \"openai\"")})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	rpcErr := errorOf(t, client.response(client.promptCall(sessionID, "say hello")))
	data, _ := rpcErr["data"].(map[string]any)
	if reason, _ := data["reason"].(string); reason != ReasonModelNotConfigured {
		t.Fatalf("error data reason = %q, want %q", reason, ReasonModelNotConfigured)
	}
}

func TestAFailedRunForAnotherReasonKeepsItsShortMessage(t *testing.T) {
	providerErr := &llm.APIError{
		Provider:   llm.ProviderAnthropic,
		StatusCode: 529,
		Type:       "overloaded_error",
		Message:    "Overloaded",
	}
	broker := newTestBroker(t, &stubClient{streamErr: providerErr})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	rpcErr := errorOf(t, client.response(client.promptCall(sessionID, "say hello")))
	want := "anthropic: status 529: overloaded_error: Overloaded"
	if message, _ := rpcErr["message"].(string); message != want {
		t.Fatalf("session/prompt error message = %q, want %q", message, want)
	}
	data, _ := rpcErr["data"].(map[string]any)
	if reason, _ := data["reason"].(string); reason != ReasonRunFailed {
		t.Fatalf("error data reason = %q, want %q", reason, ReasonRunFailed)
	}
}

func TestAFailedRunNeverEchoesACredential(t *testing.T) {
	const secret = "test-credential-value-1234"
	t.Setenv(childenv.AnthropicAPIKey, secret)
	leaked := "llm: anthropic: status 401: authentication_error: invalid x-api-key " + secret + " header"
	broker := newTestBroker(t, &stubClient{streamErr: errString(leaked)})
	_, client := startServer(t, broker, nil)
	sessionID := client.mustStartSession(map[string]any{"cwd": t.TempDir()})

	rpcErr := errorOf(t, client.response(client.promptCall(sessionID, "say hello")))
	message, _ := rpcErr["message"].(string)
	if strings.Contains(message, secret) {
		t.Fatalf("session/prompt error message = %q, want the credential masked", message)
	}
	if !strings.Contains(message, "anthropic: status 401") {
		t.Fatalf("session/prompt error message = %q, want the short reason kept", message)
	}
}

// errString is an error with one fixed message, the way a provider or the
// broker hands a failure on.
type errString string

func (e errString) Error() string { return string(e) }
