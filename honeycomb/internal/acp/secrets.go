package acp

import (
	"encoding/json"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// An agent is given a few values that are for it alone. They are taken out of
// everything it writes before anything else in the host reads it, so no
// transcript, event, error or log holds one.

// removedSecret stands where an agent repeated a secret of its host.
const removedSecret = "[removed]"

// secretPieceBytes is how much of a secret counts as the secret. An agent that is
// cut off, or that quotes a part, must not leave pieces to put together, and
// twelve characters of a random value never turn up by chance.
const secretPieceBytes = 12

// WithSecrets names values the agent is given and must never be heard repeating.
func WithSecrets(values ...string) Option {
	return func(cfg *clientConfig) {
		for _, value := range values {
			if value != "" {
				cfg.secrets = append(cfg.secrets, newSecret(value))
			}
		}
	}
}

// secret is one value with an index of its pieces.
type secret struct {
	value string
	// piece is the length of the pieces: secretPieceBytes, or all of a value
	// that is shorter.
	piece  int
	pieces map[string]struct{}
	// letters marks the bytes the value is made of, which rules out most of a text
	// at a glance.
	letters [256]bool
}

func newSecret(value string) secret {
	s := secret{value: value, piece: min(len(value), secretPieceBytes), pieces: map[string]struct{}{}}
	for i := range len(value) {
		s.letters[value[i]] = true
	}
	for i := 0; i+s.piece <= len(value); i++ {
		s.pieces[value[i:i+s.piece]] = struct{}{}
	}
	return s
}

// clean takes every piece of the secret out of a text. With more to come it holds
// back the end of the text as long as that could be the beginning of a piece, or
// a piece that goes on.
func (s secret) clean(text string, more bool) (out, held string) {
	var kept strings.Builder
	done := 0
	for i := 0; i+s.piece <= len(text); {
		if !s.letters[text[i+s.piece-1]] {
			i += s.piece
			continue
		}
		if _, hit := s.pieces[text[i:i+s.piece]]; !hit {
			i++
			continue
		}
		end := i + s.piece
		for end < len(text) && strings.Contains(s.value, text[i:end+1]) {
			end++
		}
		kept.WriteString(text[done:i])
		if more && end == len(text) {
			return kept.String(), text[i:]
		}
		kept.WriteString(removedSecret)
		i, done = end, end
	}
	rest := text[done:]
	if more {
		for i := max(0, len(rest)-s.piece); i < len(rest); i++ {
			if strings.Contains(s.value, rest[i:]) {
				rest, held = rest[:i], rest[i:]
				break
			}
		}
	}
	if done == 0 {
		return rest, held
	}
	kept.WriteString(rest)
	return kept.String(), held
}

// withoutSecrets takes the secrets of the host out of a text of the agent.
func (c *Client) withoutSecrets(text string) string {
	for _, secret := range c.cfg.secrets {
		text, _ = secret.clean(text, false)
	}
	return text
}

// hideSecrets takes the secrets of the host out of one message of the agent.
func (c *Client) hideSecrets(message *rpcMessage) {
	if len(c.cfg.secrets) == 0 {
		return
	}
	hide := func(raw json.RawMessage) json.RawMessage {
		if len(raw) == 0 {
			return raw
		}
		return json.RawMessage(c.withoutSecrets(string(raw)))
	}
	message.Params, message.Result = hide(message.Params), hide(message.Result)
	if message.Error != nil {
		message.Error.Message = c.withoutSecrets(message.Error.Message)
		message.Error.Data = hide(message.Error.Data)
	}
}

// heldText is the end of a reply that is being streamed and could be the
// beginning of a secret: an agent sends its words a few letters at a time, so no
// single message of it holds the whole value. Only the read loop touches it.
type heldText struct {
	event RawEvent
	kind  protocol.AgentStreamEventKind
}

// withhold takes the secrets out of streamed text, across the messages it comes
// in. It returns the event that may go on now, if any of its text may.
func (c *Client) withhold(raw RawEvent) (RawEvent, bool) {
	if len(c.cfg.secrets) == 0 {
		return raw, true
	}
	kind, known := c.caps.EventKind(raw.Type)
	if !known {
		// Nobody hears of this one, so it does not interrupt anything either.
		return raw, true
	}
	if c.held != nil && (c.held.kind != kind || c.held.event.SessionID != raw.SessionID || c.held.event.TurnID != raw.TurnID) {
		c.releaseHeld()
	}
	if kind != protocol.StreamEventText && kind != protocol.StreamEventThinking || raw.Text == "" {
		return raw, true
	}
	text := raw.Text
	if c.held != nil {
		text = c.held.event.Text + text
		c.held = nil
	}
	held := ""
	for _, secret := range c.cfg.secrets {
		var back string
		text, back = secret.clean(text, true)
		held = back + held
	}
	if held != "" {
		c.held = &heldText{event: raw, kind: kind}
		c.held.event.Text = held
	}
	raw.Text = text
	return raw, text != ""
}

// releaseHeld lets the held end of a reply go on, because something else follows
// it. Half a piece is too much here: a value could be told in turns with other
// events, and nobody misses the few letters.
func (c *Client) releaseHeld() {
	if c.held == nil {
		return
	}
	event := c.held.event
	c.held = nil
	for _, secret := range c.cfg.secrets {
		if text := event.Text; len(text) >= max(1, secret.piece/2) && strings.Contains(secret.value, text) {
			event.Text = removedSecret
		}
	}
	event.Text = c.withoutSecrets(event.Text)
	c.forward(event)
}
