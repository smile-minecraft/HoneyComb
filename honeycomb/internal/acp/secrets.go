package acp

import (
	"bytes"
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

// mark marks every byte of a text that belongs to a piece of the secret. It makes
// the marks when there is something to mark.
func (s secret) mark(text string, marked []bool) []bool {
	for i := 0; i+s.piece <= len(text); {
		if !s.letters[text[i+s.piece-1]] {
			i += s.piece
			continue
		}
		if _, hit := s.pieces[text[i:i+s.piece]]; hit {
			if marked == nil {
				marked = make([]bool, len(text))
			}
			for j := i; j < i+s.piece; j++ {
				marked[j] = true
			}
		}
		i++
	}
	return marked
}

// openEnd is how much of the end of a text could be the beginning of a piece. The
// last letter or two of nearly every text could, so a third of a piece has to fit
// before it counts.
func (s secret) openEnd(text string) int {
	for n := min(s.piece-1, len(text)); n >= (s.piece+2)/3; n-- {
		if strings.Contains(s.value, text[len(text)-n:]) {
			return n
		}
	}
	return 0
}

// markSecrets marks the bytes of a text that belong to a secret of the host. It
// returns nil when there are none.
func (c *Client) markSecrets(text string) (marked []bool) {
	for _, secret := range c.cfg.secrets {
		marked = secret.mark(text, marked)
	}
	return marked
}

// withoutMarked returns text[from:to] with one removedSecret for everything that
// is marked in a row. inside says that the byte before it was taken out as well.
func withoutMarked(text string, marked []bool, from, to int, inside bool) string {
	if marked == nil {
		return text[from:to]
	}
	var kept strings.Builder
	for i := from; i < to; i++ {
		if !marked[i] {
			kept.WriteByte(text[i])
		} else if !inside {
			kept.WriteString(removedSecret)
		}
		inside = marked[i]
	}
	return kept.String()
}

// withoutSecrets takes the secrets of the host out of a text of the agent.
func (c *Client) withoutSecrets(text string) string {
	return withoutMarked(text, c.markSecrets(text), 0, len(text), false)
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
	if params := hide(message.Params); !bytes.Equal(params, message.Params) {
		message.Params, message.written = params, message.Params
	}
	message.Result = hide(message.Result)
	if message.Error != nil {
		message.Error.Message = c.withoutSecrets(message.Error.Message)
		message.Error.Data = hide(message.Error.Data)
	}
}

// An agent sends its words a few letters at a time, so no single message of it
// holds a whole secret. What it says is read across its messages, whatever comes
// in between: a piece is found as soon as its last letter arrives, and everything
// before that letter is less than a piece.

// stream names the words that are read as one text.
type stream struct {
	sessionID string
	kind      protocol.AgentStreamEventKind
}

// spoken is how far a stream has gone on.
type spoken struct {
	// tail is its end as the agent wrote it, one letter short of a piece.
	tail string
	// removed says that its last letter was taken out.
	removed bool
}

// heldText is the end of a stream that looks like the beginning of a secret. It
// waits for the next words, so that a secret that does follow is taken out from
// its first letters on. Without it those letters would be told, which gives
// nothing away but does not read well.
type heldText struct {
	event  RawEvent
	stream stream
}

// withhold takes the secrets out of streamed text. It returns the event that may
// go on now, if any of its text may. The caller holds streamMu.
func (c *Client) withhold(raw RawEvent) (RawEvent, bool) {
	if len(c.cfg.secrets) == 0 {
		return raw, true
	}
	kind, known := c.caps.EventKind(raw.Type)
	if !known {
		// Nobody hears of this one, so it does not interrupt anything either.
		return raw, true
	}
	from := stream{sessionID: strings.TrimSpace(raw.SessionID), kind: kind}
	if c.held != nil && (c.held.stream != from || c.held.event.TurnID != raw.TurnID) {
		c.releaseHeld()
	}
	if kind != protocol.StreamEventText && kind != protocol.StreamEventThinking || raw.Text == "" {
		return raw, true
	}
	if c.held != nil {
		raw.Text = c.held.event.Text + raw.Text
		c.held = nil
	}
	open := 0
	// Outside a turn nothing says when the words are over.
	if raw.TurnID != "" {
		text := c.spoken[from].tail + raw.Text
		for _, secret := range c.cfg.secrets {
			open = max(open, secret.openEnd(text))
		}
	}
	goesOn, end := c.speak(from, raw.Text, open)
	if end != "" {
		c.held = &heldText{event: raw, stream: from}
		c.held.event.Text = end
	}
	raw.Text = goesOn
	return raw, goesOn != ""
}

// speak lets a stream go on by a text, without the secrets in it, but for as much
// of its open end as is not known to be a secret yet.
func (c *Client) speak(from stream, text string, open int) (goesOn, held string) {
	before := c.spoken[from]
	start := len(before.tail)
	text = before.tail + text
	marked := c.markSecrets(text)
	end := max(start, len(text)-open)
	for marked != nil && end < len(text) && marked[end] {
		end++
	}
	goesOn = withoutMarked(text, marked, start, end, before.removed)
	if end > start {
		if c.spoken == nil {
			c.spoken = make(map[stream]spoken)
		}
		c.spoken[from] = spoken{
			tail:    strings.Clone(text[max(0, end-secretPieceBytes+1):end]),
			removed: marked != nil && marked[end-1],
		}
	}
	return goesOn, text[end:]
}

// releaseHeld lets the held end of a stream go on, because something else follows
// it. The caller holds streamMu.
func (c *Client) releaseHeld() {
	if c.held == nil {
		return
	}
	held := *c.held
	c.held = nil
	held.event.Text, _ = c.speak(held.stream, held.event.Text, 0)
	if held.event.Text != "" {
		c.forward(held.event)
	}
}

// closeStreams ends the streams of a session whose turn is over: what is still
// held goes on first, and then nothing is kept of them. The next turn starts new
// ones.
func (c *Client) closeStreams(sessionID string) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	c.releaseHeld()
	for from := range c.spoken {
		if from.sessionID == sessionID {
			delete(c.spoken, from)
		}
	}
}

// forgetSessions drops what is kept about the sessions of an agent that has
// ended, also about one that never said a word.
func (c *Client) forgetSessions() {
	c.streamMu.Lock()
	clear(c.spoken)
	c.streamMu.Unlock()
	c.preludeMu.Lock()
	clear(c.preludes)
	c.preludeMu.Unlock()
}

// finishStream lets go of what is still held, because nothing may follow it.
func (c *Client) finishStream() {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	c.releaseHeld()
}
