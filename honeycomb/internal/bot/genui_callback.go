package bot

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The GenUI callback envelope. A signed payload is
// "hcg:<token>.<expiry>.<mac>": the token is an opaque nonce that indexes the
// binding the signer keeps, the expiry is the unix second the button stops
// being accepted in base 36, and the mac is the HMAC-SHA256 of both under the
// signer secret. The whole payload stays well below the 64 byte callback limit
// Telegram enforces.
const (
	genUICallbackPrefix    = "hcg"
	genUICallbackSeparator = "."
	genUICallbackParts     = 3

	// genUICallbackTokenBytes is the entropy of one callback token.
	genUICallbackTokenBytes = 12
	// genUICallbackMACBytes is the length of the truncated HMAC tag.
	genUICallbackMACBytes = 12
	// genUICallbackMinSecretBytes is the shortest secret the signer accepts.
	genUICallbackMinSecretBytes = 16
	// defaultGenUICallbackTTL is how long a published button stays pressable.
	defaultGenUICallbackTTL = 24 * time.Hour
	// maxGenUICallbackTTL is the longest validity window a signer accepts. A
	// replayed callback is deduplicated by the requestId the button carries,
	// and the GenUI action pipeline only remembers processed requests for
	// genui.DefaultProcessedRequestTTL (24h). A button that outlives that
	// memory could be resolved twice, so the window never goes past it.
	maxGenUICallbackTTL = 24 * time.Hour
	// defaultGenUICallbackLimit is how many published buttons one signer keeps.
	defaultGenUICallbackLimit = 1024
)

// GenUICallback is the binding one signed GenUI button carries: which artifact
// revision, node and action a press addresses, what the press decides and the
// idempotency key the GenUI action pipeline deduplicates the press by.
type GenUICallback struct {
	// Token is the opaque nonce of the published button.
	Token string
	// ArtifactID, ArtifactVersion, NodeID and ActionID name what the press
	// addresses.
	ArtifactID      string
	ArtifactVersion int
	NodeID          string
	ActionID        string
	// Target is the resolved target of the action.
	Target protocol.UIActionTarget
	// Decision is the approval status the press records, empty for actions that
	// are not an approval decision.
	Decision protocol.ApprovalStatus
	// RequestID is the idempotency key of the press. Every delivery of the same
	// button carries it, so a retried callback resolves the action once.
	RequestID string
	// IssuedAt is when the button was published and ExpiresAt when it stops
	// being accepted.
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// CallbackSignerOptions configures a CallbackSigner.
type CallbackSignerOptions struct {
	// TTL is how long a signed button stays pressable. Zero selects
	// defaultGenUICallbackTTL.
	TTL time.Duration
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
	// Rand is the entropy source of the tokens. Nil selects crypto/rand.
	Rand io.Reader
	// Limit is how many published buttons the signer keeps. Zero selects
	// defaultGenUICallbackLimit.
	Limit int
}

// CallbackSigner mints and verifies the signed callback payloads GenUI buttons
// carry. It is fail-closed: data it did not sign, data whose signature does not
// verify, data whose validity window passed and data it never issued are all
// refused.
//
// The signature proves the gateway minted the button and that it is still
// inside its validity window; it does not make a press single use. Replay
// protection rests on the requestId every delivery of a button carries: the
// ActionSink deduplicates a repeated requestId, so the signer TTL is capped at
// maxGenUICallbackTTL and must never outlive that deduplication memory.
type CallbackSigner struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
	rand   io.Reader
	limit  int

	mu       sync.Mutex
	bindings map[string]GenUICallback
	order    []string
}

// NewCallbackSigner builds a signer from the shared secret of the gateway. A
// secret shorter than genUICallbackMinSecretBytes is refused, because a guessable
// secret would sign nothing worth verifying.
func NewCallbackSigner(secret []byte, opts CallbackSignerOptions) (*CallbackSigner, error) {
	if len(bytes.TrimSpace(secret)) < genUICallbackMinSecretBytes {
		return nil, fmt.Errorf("%w: the callback secret needs at least %d bytes",
			ErrInvalidCallbackSignature, genUICallbackMinSecretBytes)
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultGenUICallbackTTL
	}
	if ttl > maxGenUICallbackTTL {
		return nil, fmt.Errorf("%w: a callback TTL of %s is longer than the %s the GenUI action pipeline remembers processed requests for",
			ErrInvalidCallbackSignature, ttl, maxGenUICallbackTTL)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	source := opts.Rand
	if source == nil {
		source = rand.Reader
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultGenUICallbackLimit
	}
	return &CallbackSigner{
		secret:   append([]byte(nil), secret...),
		ttl:      ttl,
		now:      now,
		rand:     source,
		limit:    limit,
		bindings: make(map[string]GenUICallback),
	}, nil
}

// IsGenUICallbackData reports whether a button payload carries the signed GenUI
// callback envelope rather than the plain card action envelope.
func IsGenUICallbackData(data string) bool {
	return strings.HasPrefix(strings.TrimSpace(data), genUICallbackPrefix+":")
}

// Sign mints the signed payload of one GenUI button and remembers the binding
// the token indexes. The returned payload is what the button carries.
func (s *CallbackSigner) Sign(binding GenUICallback) (string, error) {
	if s == nil {
		return "", fmt.Errorf("%w: the signer is nil", ErrInvalidCallbackSignature)
	}
	if strings.TrimSpace(binding.ArtifactID) == "" {
		return "", fmt.Errorf("%w: callback needs an artifact id", ErrInvalidCallbackSignature)
	}
	if binding.ArtifactVersion <= 0 {
		return "", fmt.Errorf("%w: callback needs a positive artifact version", ErrInvalidCallbackSignature)
	}
	if strings.TrimSpace(binding.NodeID) == "" {
		return "", fmt.Errorf("%w: callback needs a node id", ErrInvalidCallbackSignature)
	}
	if strings.TrimSpace(binding.ActionID) == "" {
		return "", fmt.Errorf("%w: callback needs an action id", ErrInvalidCallbackSignature)
	}
	if !binding.Target.IsValid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidCallbackSignature, binding.Target)
	}
	token, err := s.newToken()
	if err != nil {
		return "", err
	}
	binding.Token = token
	if strings.TrimSpace(binding.RequestID) == "" {
		binding.RequestID = genUICallbackRequestID(token)
	}
	issued := s.now().UTC()
	binding.IssuedAt = issued
	binding.ExpiresAt = issued.Add(s.ttl)

	expiry := strconv.FormatInt(binding.ExpiresAt.Unix(), 36)
	payload := genUICallbackPrefix + ":" + token + genUICallbackSeparator + expiry +
		genUICallbackSeparator + s.mac(token, expiry)
	s.remember(binding, issued)
	return payload, nil
}

// Verify parses signed GenUI callback data and returns the binding it was
// minted for. A payload whose envelope, signature, expiry or token does not
// check out is refused.
func (s *CallbackSigner) Verify(data string) (GenUICallback, error) {
	if s == nil {
		return GenUICallback{}, fmt.Errorf("%w: the signer is nil", ErrInvalidCallbackSignature)
	}
	trimmed := strings.TrimSpace(data)
	if !IsGenUICallbackData(trimmed) {
		return GenUICallback{}, fmt.Errorf("%w: %q does not carry the GenUI envelope",
			ErrInvalidCallbackSignature, trimmed)
	}
	rest := strings.TrimPrefix(trimmed, genUICallbackPrefix+":")
	parts := strings.Split(rest, genUICallbackSeparator)
	if len(parts) != genUICallbackParts {
		return GenUICallback{}, fmt.Errorf("%w: %q needs three segments",
			ErrInvalidCallbackSignature, trimmed)
	}
	token, expiry, mac := parts[0], parts[1], parts[2]
	if token == "" || expiry == "" || mac == "" {
		return GenUICallback{}, fmt.Errorf("%w: %q carries an empty segment",
			ErrInvalidCallbackSignature, trimmed)
	}
	if !hmac.Equal([]byte(mac), []byte(s.mac(token, expiry))) {
		return GenUICallback{}, fmt.Errorf("%w: the signature of %q does not verify",
			ErrInvalidCallbackSignature, trimmed)
	}
	expiresUnix, err := strconv.ParseInt(expiry, 36, 64)
	if err != nil {
		return GenUICallback{}, fmt.Errorf("%w: %q carries no expiry",
			ErrInvalidCallbackSignature, trimmed)
	}
	now := s.now().UTC()
	if now.Unix() > expiresUnix {
		return GenUICallback{}, fmt.Errorf("%w: the callback expired at %s",
			ErrCallbackExpired, time.Unix(expiresUnix, 0).UTC().Format(time.RFC3339))
	}
	s.mu.Lock()
	binding, ok := s.bindings[token]
	s.mu.Unlock()
	if !ok {
		return GenUICallback{}, fmt.Errorf("%w: %q", ErrCallbackUnknown, token)
	}
	if now.After(binding.ExpiresAt) {
		return GenUICallback{}, fmt.Errorf("%w: the callback expired at %s",
			ErrCallbackExpired, binding.ExpiresAt.Format(time.RFC3339))
	}
	return binding, nil
}

// newToken draws one callback token.
func (s *CallbackSigner) newToken() (string, error) {
	buf := make([]byte, genUICallbackTokenBytes)
	if _, err := io.ReadFull(s.rand, buf); err != nil {
		return "", fmt.Errorf("bot: draw callback token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// mac computes the truncated keyed hash of one token and its expiry.
func (s *CallbackSigner) mac(token, expiry string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(genUICallbackPrefix + ":" + token + genUICallbackSeparator + expiry))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:genUICallbackMACBytes])
}

// remember stores one binding, dropping the bindings of expired buttons and the
// oldest bindings once the signer holds its limit.
func (s *CallbackSigner) remember(binding GenUICallback, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings[binding.Token] = binding
	s.order = append(s.order, binding.Token)
	if len(s.order) > s.limit {
		s.pruneLocked(now)
	}
}

// pruneLocked forgets expired bindings and then the oldest ones until the
// signer is back inside its limit. The order is oldest first, so the newest
// bindings are the ones a prune keeps: a button that was published a moment ago
// stays pressable, a button that fell out of the window is refused.
func (s *CallbackSigner) pruneLocked(now time.Time) {
	live := make([]string, 0, len(s.order))
	for _, token := range s.order {
		binding, ok := s.bindings[token]
		if !ok {
			continue
		}
		if now.After(binding.ExpiresAt) {
			delete(s.bindings, token)
			continue
		}
		live = append(live, token)
	}
	if len(live) > s.limit {
		drop := live[:len(live)-s.limit]
		for _, token := range drop {
			delete(s.bindings, token)
		}
		live = live[len(live)-s.limit:]
	}
	s.order = append(make([]string, 0, len(live)), live...)
}

// Len reports how many button bindings the signer holds.
func (s *CallbackSigner) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bindings)
}

// genUICallbackRequestID derives the idempotency key of one published button
// from its token. Every delivery of the button carries the same key, so a
// retried callback resolves the action once.
func genUICallbackRequestID(token string) string {
	return "req_" + token
}
