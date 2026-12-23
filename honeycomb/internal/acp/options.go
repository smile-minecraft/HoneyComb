package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Categories of a configuration option a host tells apart.
const (
	OptionCategoryModel        = "model"
	OptionCategoryThoughtLevel = "thought_level"
	OptionCategoryMode         = "mode"
)

// ConfigChoice is one value a configuration option can take.
type ConfigChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Group names the heading the agent lists the choice below.
	Group string `json:"group,omitempty"`
}

// ConfigOption is one setting of a conversation the agent lets its user pick,
// such as the model or the reasoning effort.
type ConfigOption struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Category string         `json:"category,omitempty"`
	Current  string         `json:"current"`
	Choices  []ConfigChoice `json:"choices"`
}

// Offers reports whether value is one of the choices.
func (o ConfigOption) Offers(value string) bool {
	return slices.ContainsFunc(o.Choices, func(choice ConfigChoice) bool { return choice.Value == value })
}

// decodeConfigOptions reads the configOptions of an agent. Options that are not
// a list to pick from are left out, and so are entries without an id.
func decodeConfigOptions(raw json.RawMessage) ([]ConfigOption, error) {
	type entry struct {
		Value       string  `json:"value"`
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Group       string  `json:"group"`
		Options     []entry `json:"options"`
	}
	var wire []struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      []entry         `json:"options"`
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("%w: decoding configOptions: %w", ErrProtocol, err)
	}
	var out []ConfigOption
	for _, option := range wire {
		if option.ID == "" || (option.Type != "" && option.Type != "select") {
			continue
		}
		var current string
		if err := json.Unmarshal(option.CurrentValue, &current); err != nil && len(option.CurrentValue) > 0 {
			continue
		}
		next := ConfigOption{ID: option.ID, Name: option.Name, Category: option.Category, Current: current}
		add := func(choice entry, group string) {
			if choice.Value == "" {
				return
			}
			name := choice.Name
			if name == "" {
				name = choice.Value
			}
			next.Choices = append(next.Choices, ConfigChoice{
				Value: choice.Value, Name: name, Description: choice.Description, Group: group,
			})
		}
		for _, choice := range option.Options {
			if len(choice.Options) == 0 {
				add(choice, "")
				continue
			}
			// A group carries its choices one level down.
			group := choice.Name
			if group == "" {
				group = choice.Group
			}
			for _, nested := range choice.Options {
				add(nested, group)
			}
		}
		out = append(out, next)
	}
	return out, nil
}

// ConfigOptions returns what the agent lets the user pick in a conversation, as
// the agent described it last. It is empty for an agent without such options.
func (c *Client) ConfigOptions(sessionID string) []ConfigOption {
	c.optionsMu.Lock()
	defer c.optionsMu.Unlock()
	return cloneConfigOptions(c.options[strings.TrimSpace(sessionID)])
}

func cloneConfigOptions(options []ConfigOption) []ConfigOption {
	out := slices.Clone(options)
	for i := range out {
		out[i].Choices = slices.Clone(out[i].Choices)
	}
	return out
}

// SetConfigOption picks a value for one option of a conversation and returns
// all options, since the choices of one can depend on another.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, optionID, value string) ([]ConfigOption, error) {
	if err := c.requireInitialized(); err != nil {
		return nil, err
	}
	params := map[string]string{"sessionId": sessionID, "configId": optionID, "value": value}
	var result struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if err := c.call(ctx, "session/set_config_option", params, &result); err != nil {
		return nil, err
	}
	if err := c.rememberOptions(sessionID, result.ConfigOptions); err != nil {
		return nil, err
	}
	return c.ConfigOptions(sessionID), nil
}

// DeleteSession removes a conversation from the history of the agent, when the
// agent keeps one that a host may edit.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	handshake, ok := c.Handshake()
	if !ok || handshake.AgentCapabilities.SessionCapabilities.Delete == nil {
		return fmt.Errorf("%w: provider %q does not delete sessions", ErrUnsupported, c.caps.ID)
	}
	return c.call(ctx, "session/delete", map[string]string{"sessionId": sessionID}, nil)
}

// rememberOptions replaces the known options of a conversation. An answer
// without options leaves them as they are.
func (c *Client) rememberOptions(sessionID string, raw json.RawMessage) error {
	options, err := decodeConfigOptions(raw)
	if err != nil || options == nil {
		return err
	}
	c.optionsMu.Lock()
	defer c.optionsMu.Unlock()
	if c.options == nil {
		c.options = map[string][]ConfigOption{}
	}
	c.options[strings.TrimSpace(sessionID)] = options
	return nil
}

// observeOptions follows the options an agent changes by itself, for example
// when a command of the user switched the model.
func (c *Client) observeOptions(params json.RawMessage) {
	var payload struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind          string          `json:"sessionUpdate"`
			ConfigOptions json.RawMessage `json:"configOptions"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &payload) != nil || payload.Update.Kind != "config_option_update" {
		return
	}
	// An update that can not be read leaves the last known options in place.
	_ = c.rememberOptions(payload.SessionID, payload.Update.ConfigOptions)
}
