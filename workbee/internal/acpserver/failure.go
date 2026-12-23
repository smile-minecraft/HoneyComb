package acpserver

import (
	"os"
	"strings"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Reasons a failed session/prompt reports in the data of its error. They tell a
// host whether a person can fix the run in its settings or not at all.
const (
	// ReasonModelNotConfigured reports a run with no usable model or
	// credentials: no model is selected, no API key is set for the provider of
	// the model, or the provider refused the key it was given.
	ReasonModelNotConfigured = "model_not_configured"
	// ReasonRunFailed reports any other failed run.
	ReasonRunFailed = "run_failed"
)

// failureMessageRunes bounds the one line a failed prompt reports, so the body
// of a provider response cannot become the message of a turn.
const failureMessageRunes = 200

// minSecretRunes is the shortest credential worth masking: masking a shorter
// value would eat ordinary words of the message.
const minSecretRunes = 8

// failureWrappers are the breadcrumbs the broker and the agent loop put in front
// of the error a provider returned. A client shows what is behind them.
var failureWrappers = []string{
	"swarm: bee run failed: ",
	"swarm: start bee session: ",
	"swarm: build model client: ",
	"agent: stream model request: ",
	"llm: ",
}

// modelFailureHints are the phrases a provider, or the run that reaches it, uses
// when the request had no usable model or credentials.
var modelFailureHints = []string{
	"no api key",
	"no model",
	"model is required",
	"api key not valid",
	"api_key_invalid",
	"invalid api key",
	"invalid x-api-key",
	"incorrect api key",
	"x-api-key header is required",
	"authentication_error",
	"unauthenticated",
	"unauthorized",
	"status 401",
	"status 403",
}

// runFailedError turns a bee run that failed into the error its prompt returns.
// A cancelled run is not a failure a client can act on: the user stopped it, so
// it stays a result with the cancelled stop reason.
func runFailedError(status swarm.RunStatus, runID string) *rpcError {
	message := failureLine(status.Error)
	if message == "" {
		message = "the run failed without saying why"
	}
	return newError(codeRunFailed, message, map[string]any{
		"runId":  runID,
		"state":  string(status.State),
		"reason": failureReason(status.Error),
	})
}

// failureLine renders the error of a failed run as one short masked line.
func failureLine(text string) string {
	message := strings.Join(strings.Fields(text), " ")
	for {
		trimmed := message
		for _, wrapper := range failureWrappers {
			trimmed = strings.TrimPrefix(trimmed, wrapper)
		}
		if trimmed == message {
			break
		}
		message = trimmed
	}
	message = maskSecrets(message)
	if utf8.RuneCountInString(message) > failureMessageRunes {
		message = string([]rune(message)[:failureMessageRunes-3]) + "..."
	}
	return message
}

// failureReason classifies the error of a failed run for the host that reads it.
func failureReason(text string) string {
	lowered := strings.ToLower(text)
	for _, hint := range modelFailureHints {
		if strings.Contains(lowered, hint) {
			return ReasonModelNotConfigured
		}
	}
	return ReasonRunFailed
}

// maskSecrets removes every credential this process holds from text. An error
// message travels to the client, so a provider that echoes the key it was given
// must not carry it there.
func maskSecrets(text string) string {
	for _, name := range childenv.SecretNames {
		secret := os.Getenv(name)
		if utf8.RuneCountInString(secret) < minSecretRunes {
			continue
		}
		text = strings.ReplaceAll(text, secret, "****")
	}
	return text
}
