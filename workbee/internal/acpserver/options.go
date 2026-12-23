package acpserver

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Careful mode as a configuration option of a session. It is a select with two
// values and not a boolean, because clients that predate boolean options leave
// those out. The category starts with an underscore, as ACP asks of categories
// it does not define.
const (
	OptionCarefulMode         = "careful_mode"
	OptionCategoryCarefulMode = "_careful_mode"
	CarefulModeOff            = "off"
	CarefulModeOn             = "on"
)

type configChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type configOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	Category     string         `json:"category"`
	Type         string         `json:"type"`
	CurrentValue string         `json:"currentValue"`
	Options      []configChoice `json:"options"`
}

type setConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type setConfigOptionResult struct {
	ConfigOptions []configOption `json:"configOptions"`
}

// configOptions describes what a client can pick in a session, with the values
// the next prompt runs with.
func configOptions(snapshot SessionSnapshot) []configOption {
	current := CarefulModeOff
	if snapshot.Careful {
		current = CarefulModeOn
	}
	return []configOption{{
		ID:           OptionCarefulMode,
		Name:         "Careful mode",
		Description:  "For risky work. Takes longer and costs more.",
		Category:     OptionCategoryCarefulMode,
		Type:         "select",
		CurrentValue: current,
		Options: []configChoice{
			{Value: CarefulModeOff, Name: "Off", Description: "Work as usual"},
			{Value: CarefulModeOn, Name: "On", Description: "List risks first, prove the tests, and pass an independent review before publishing"},
		},
	}}
}

// handleSetConfigOption takes over the value a client picked. The next prompt
// of the session runs with it; a prompt in flight is not changed.
func (s *Server) handleSetConfigOption(params json.RawMessage) (any, *rpcError) {
	var request setConfigOptionParams
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return nil, newError(codeInvalidParams, "session/set_config_option: sessionId is required", nil)
	}
	session, ok := s.store.lookup(sessionID)
	if !ok {
		return nil, sessionMissingError(sessionID)
	}
	if request.ConfigID != OptionCarefulMode {
		return nil, newError(codeInvalidParams, fmt.Sprintf("session/set_config_option: unknown option %q", request.ConfigID), nil)
	}
	if request.Value != CarefulModeOn && request.Value != CarefulModeOff {
		return nil, newError(codeInvalidParams, fmt.Sprintf("session/set_config_option: %s takes %s or %s, not %q", OptionCarefulMode, CarefulModeOff, CarefulModeOn, request.Value), nil)
	}
	snapshot := session.setCareful(request.Value == CarefulModeOn, s.now())
	if err := s.store.save(session); err != nil {
		return nil, newError(codeInternalError, err.Error(), nil)
	}
	return setConfigOptionResult{ConfigOptions: configOptions(snapshot)}, nil
}
