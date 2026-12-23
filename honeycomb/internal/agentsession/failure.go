package agentsession

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// Reasons WorkBee reports with a failed run. They name the one failure a person
// can act on and the rest, which come with a short line of their own.
const (
	// reasonModelNotConfigured is a run with no usable model or credentials:
	// nothing is picked yet, no key is set for the provider of the model, or the
	// provider refused the key it was given.
	reasonModelNotConfigured = "model_not_configured"
	// reasonRunFailed is any other failed run.
	reasonRunFailed = "run_failed"
)

// failedRunData is the data an agent attaches to the error of a failed prompt.
type failedRunData struct {
	Reason string `json:"reason"`
	RunID  string `json:"runId"`
}

// failedRun turns the error of a failed run into the words the session shows,
// and reports "" when the error needs no wording of its own.
//
// A run that has no model or key is the failure a person can fix without
// guessing: the model is not picked yet, the key is missing, or the provider
// refused it, and both answers are in Settings. Any other failed run reports one
// short line, which is shown as it is instead of with the transport around it.
func failedRun(err error) string {
	var refused *acp.RPCError
	if !errors.As(err, &refused) {
		return ""
	}
	var data failedRunData
	if json.Unmarshal(refused.Data, &data) != nil {
		return ""
	}
	switch data.Reason {
	case reasonModelNotConfigured:
		return "WorkBee has no model or API key it can use. Pick a model in Settings, under Subscriptions or API Keys."
	case reasonRunFailed:
		if message := strings.TrimSpace(refused.Message); message != "" {
			return sentence(errors.New(message))
		}
	}
	return ""
}
