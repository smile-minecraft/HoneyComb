package bot

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The default number of published cards the router remembers, so a press can be
// turned back into the card state the adapter shows.
const defaultGenUICardLimit = 256

// ActionSink is the GenUI action pipeline the bot gateway hands verified GenUI
// button presses to. honeycomb/internal/genui satisfies it: the runtime
// deduplicates a repeated requestId and a repeated approval decision, so a
// callback the platform delivers twice resolves the action once.
//
// Replay protection lives entirely on that deduplication: the callback
// signature proves the gateway minted the button and that it is still inside
// its validity window, not that it was pressed once. A sink must therefore
// remember the requestIds it processed for at least as long as a button stays
// pressable, which is why GenUICallbackTTL is capped at maxGenUICallbackTTL
// (24h) and matches the processed request TTL of the GenUI runtime.
type ActionSink interface {
	HandleAction(ctx context.Context, actor string, event protocol.UIActionEvent) (protocol.UIActionAck, error)
}

// GenUIPress is one GenUI button press exactly as an adapter received it.
// ActorID and ActorName are the platform identity the adapter authenticated;
// nothing inside the callback payload can name an actor.
type GenUIPress struct {
	// Adapter is the adapter that authenticated the press.
	Adapter string
	// ActorID is the platform user id the adapter verified.
	ActorID string
	// ActorName is the display name the adapter read for the actor, empty when
	// the platform has none.
	ActorName string
	// ChannelID and MessageID name the message the button sits on.
	ChannelID string
	MessageID string
	// Data is the signed callback payload the button carried.
	Data string
}

// GenUIPressResult is the outcome of one GenUI button press.
type GenUIPressResult struct {
	// Accepted reports whether the press reached the GenUI action pipeline and
	// was not refused.
	Accepted bool
	// Text is the acknowledgement the adapter shows to the human.
	Text string
	// Updated is the card the adapter renders back into the message, so the
	// buttons show the decision that was taken. It is nil while the press does
	// not change the card.
	Updated *GenUICard
}

// GenUIActionHandler handles one GenUI button press. An adapter reports every
// GenUI press it receives here, answers the platform with Result.Text and, when
// Result.Updated is set, re-renders the message with the updated card.
type GenUIActionHandler func(ctx context.Context, press GenUIPress) (GenUIPressResult, error)

// GenUIAdapter is the optional capability of a BotAdapter that renders
// declarative GenUI cards and reports the GenUI button presses it receives.
type GenUIAdapter interface {
	// SendGenUICard renders one translated card into the native components of
	// the platform and publishes it at ref.
	SendGenUICard(ctx context.Context, ref ChannelRef, card GenUICard) (MessageRef, error)
	// OnGenUIPress installs the handler the adapter reports GenUI presses to.
	OnGenUIPress(handler GenUIActionHandler)
}

// GenUIActor is the actor identity a verified GenUI press carries into the GenUI
// action pipeline: the adapter that authenticated the press and the platform
// user id it verified. It is never read from the callback payload.
func GenUIActor(adapter, actorID string) string {
	adapter = strings.TrimSpace(adapter)
	actorID = strings.TrimSpace(actorID)
	switch {
	case actorID == "":
		return ""
	case adapter == "":
		return actorID
	default:
		return adapter + ":" + actorID
	}
}

// genUICardState is one published card with the decision it was resolved to.
type genUICardState struct {
	key      string
	card     GenUICard
	decision protocol.ApprovalStatus
	decided  time.Time
}

// GenUIRouterOptions configures a GenUIRouter.
type GenUIRouterOptions struct {
	// Sink is the GenUI action pipeline a verified press is handed to. A nil
	// sink refuses every press.
	Sink ActionSink
	// Authorize reports whether an actor of an adapter may decide a GenUI
	// action. A nil allowlist refuses every press.
	Authorize func(adapter, actorID string) bool
	// Audit records every decision, when the gateway has one.
	Audit *AuditLog
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
	// Limit is how many published cards the router remembers. Zero selects
	// defaultGenUICardLimit.
	Limit int
}

// GenUIRouter is the bot side of the GenUI action pipeline. It signs the buttons
// of every card the gateway publishes, verifies a press, checks the allowlist,
// builds the UIActionEvent from the authenticated platform identity and hands it
// to the ActionSink. It also remembers the published cards, so the adapter can
// show the decided buttons on the very message the human pressed.
type GenUIRouter struct {
	signer    *CallbackSigner
	sink      ActionSink
	authorize func(adapter, actorID string) bool
	audit     *AuditLog
	now       func() time.Time
	limit     int

	mu     sync.Mutex
	cards  map[string]*genUICardState
	tokens map[string]string
	order  []string
}

// NewGenUIRouter builds the router over one signer.
func NewGenUIRouter(signer *CallbackSigner, opts GenUIRouterOptions) (*GenUIRouter, error) {
	if signer == nil {
		return nil, fmt.Errorf("%w: the GenUI callback signer is required", ErrInvalidCallbackSignature)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultGenUICardLimit
	}
	return &GenUIRouter{
		signer:    signer,
		sink:      opts.Sink,
		authorize: opts.Authorize,
		audit:     opts.Audit,
		now:       now,
		limit:     limit,
		cards:     make(map[string]*genUICardState),
		tokens:    make(map[string]string),
	}, nil
}

// Issue signs every callback button of card and remembers the card, so a later
// press can be turned back into the state the adapter shows. Link buttons carry
// no signature and are kept as they are.
func (r *GenUIRouter) Issue(card GenUICard) (GenUICard, error) {
	if r == nil {
		return GenUICard{}, fmt.Errorf("%w: the GenUI router is nil", ErrInvalidCallbackSignature)
	}
	if strings.TrimSpace(card.ArtifactID) == "" {
		return GenUICard{}, fmt.Errorf("%w: the card names no artifact", ErrInvalidGenUIArtifact)
	}
	issued := card
	issued.Actions = make([]GenUIAction, 0, len(card.Actions))
	tokens := make([]string, 0, len(card.Actions))
	for _, action := range card.Actions {
		if action.URL != "" || strings.TrimSpace(action.ActionID) == "" {
			issued.Actions = append(issued.Actions, action)
			continue
		}
		payload, err := r.sign(card, action)
		if err != nil {
			return GenUICard{}, err
		}
		action.CallbackData = payload
		issued.Actions = append(issued.Actions, action)
		if binding, err := r.signer.Verify(payload); err == nil {
			tokens = append(tokens, binding.Token)
		}
	}
	r.remember(issued, tokens)
	return issued, nil
}

// sign mints the signed payload of one button of a card.
func (r *GenUIRouter) sign(card GenUICard, action GenUIAction) (string, error) {
	if !action.Target.IsValid() {
		return "", fmt.Errorf("%w: the button %q carries no valid target", ErrInvalidGenUIArtifact, action.ActionID)
	}
	return r.signer.Sign(GenUICallback{
		ArtifactID:      card.ArtifactID,
		ArtifactVersion: card.Revision,
		NodeID:          action.NodeID,
		ActionID:        action.ActionID,
		Target:          action.Target,
		Decision:        action.Decision,
	})
}

// remember stores one published card and indexes its tokens.
func (r *GenUIRouter) remember(card GenUICard, tokens []string) {
	key := genUICardKey(card)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.cards[key]; !taken {
		r.order = append(r.order, key)
	}
	r.cards[key] = &genUICardState{key: key, card: card}
	for _, token := range tokens {
		r.tokens[token] = key
	}
	for len(r.order) > r.limit {
		oldest := r.order[0]
		r.order = r.order[1:]
		if _, ok := r.cards[oldest]; !ok {
			continue
		}
		delete(r.cards, oldest)
		for token, cardKey := range r.tokens {
			if cardKey == oldest {
				delete(r.tokens, token)
			}
		}
	}
}

// HandlePress verifies one GenUI button press and hands it to the GenUI action
// pipeline. The actor comes from the authenticated platform identity, the
// requestId from the button itself, so a callback the platform delivers twice
// carries the same requestId and resolves the action once.
func (r *GenUIRouter) HandlePress(ctx context.Context, press GenUIPress) GenUIPressResult {
	if r == nil {
		return genUIRefused("action rejected: the GenUI router is not configured")
	}
	binding, err := r.signer.Verify(press.Data)
	if err != nil {
		r.record(press, "", "", false, "callback rejected")
		return genUIRefused("action rejected: this button is not valid for this deployment")
	}
	actor := GenUIActor(press.Adapter, press.ActorID)
	if actor == "" {
		r.record(press, binding.ArtifactID, binding.ActionID, false, "missing actor")
		return genUIRefused("action rejected: this button needs a signed in user")
	}
	if r.authorize == nil || !r.authorize(press.Adapter, press.ActorID) {
		r.record(press, binding.ArtifactID, binding.ActionID, false, "actor not on the allowlist")
		return genUIRefused("action rejected: you are not allowed to decide this")
	}
	decision, published, known := r.cardState(binding.Token)
	if known && decision != "" && decision != binding.Decision {
		r.record(press, binding.ArtifactID, binding.ActionID, false, "card already decided")
		return genUIPressResult("action rejected: this card was already decided", &published, decision, false)
	}
	event := protocol.UIActionEvent{
		RequestID:       binding.RequestID,
		ArtifactID:      binding.ArtifactID,
		ArtifactVersion: binding.ArtifactVersion,
		NodeID:          binding.NodeID,
		ActionID:        binding.ActionID,
		Target:          binding.Target,
		Actor:           actor,
		Timestamp:       r.now().UTC(),
	}
	if err := event.Validate(); err != nil {
		r.record(press, binding.ArtifactID, binding.ActionID, false, "invalid action event")
		return genUIRefused("action rejected: this button carries an invalid action")
	}
	if r.sink == nil {
		r.record(press, binding.ArtifactID, binding.ActionID, false, "no action sink")
		return genUIRefused("action rejected: no GenUI action pipeline is connected")
	}
	ack, err := r.sink.HandleAction(ctx, actor, event)
	if err != nil {
		r.record(press, binding.ArtifactID, binding.ActionID, true, "action failed")
		return genUIRefused("action failed: the GenUI pipeline is unavailable")
	}
	switch ack.Status {
	case protocol.UIActionAckDelivered, protocol.UIActionAckQueued:
		r.record(press, binding.ArtifactID, binding.ActionID, true, string(ack.Status))
		text := genUIAckText(ack, "action received")
		if !known || binding.Decision == "" {
			return GenUIPressResult{Accepted: true, Text: text}
		}
		updated, ok := r.decide(genUICardKeyOf(binding.ArtifactID, binding.ArtifactVersion), binding.Decision)
		if !ok {
			return GenUIPressResult{Accepted: true, Text: text}
		}
		return genUIPressResult(text, &updated, binding.Decision, true)
	case protocol.UIActionAckAlreadyResolved:
		r.record(press, binding.ArtifactID, binding.ActionID, true, string(ack.Status))
		text := genUIAckText(ack, "this action was already resolved")
		if !known || decision == "" {
			return GenUIPressResult{Accepted: true, Text: text}
		}
		return genUIPressResult(text, &published, decision, true)
	default:
		r.record(press, binding.ArtifactID, binding.ActionID, false, string(ack.Status))
		return genUIRefused(genUIAckText(ack, "action rejected"))
	}
}

// cardState returns the decision one published card carries and a copy of the
// card as it was published, so a caller reads the state outside the lock.
func (r *GenUIRouter) cardState(token string) (protocol.ApprovalStatus, GenUICard, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key, ok := r.tokens[token]
	if !ok {
		return "", GenUICard{}, false
	}
	state, ok := r.cards[key]
	if !ok {
		return "", GenUICard{}, false
	}
	return state.decision, state.card, true
}

// decide records the decision one card was resolved to and returns the card the
// adapters render back into the message. It reports false when the published
// card is no longer remembered, so a caller never renders an empty card.
func (r *GenUIRouter) decide(key string, decision protocol.ApprovalStatus) (GenUICard, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, ok := r.cards[key]
	if !ok {
		return GenUICard{}, false
	}
	if state.decision == "" {
		state.decision = decision
		state.decided = r.now().UTC()
	}
	state.card = state.card.Resolved(state.decision)
	return state.card, true
}

// record appends one GenUI decision to the audit log of the gateway.
func (r *GenUIRouter) record(press GenUIPress, artifactID, actionID string, authorized bool, reason string) {
	if r.audit == nil {
		return
	}
	r.audit.Record(AuditEvent{
		At:         r.now().UTC(),
		Adapter:    press.Adapter,
		ActorID:    press.ActorID,
		Authorized: authorized,
		Reason:     reason,
		Source:     AuditSourceGenUI,
		ArtifactID: artifactID,
		ActionID:   actionID,
	})
}

// genUICardKey names one published card: the artifact revision it shows.
func genUICardKey(card GenUICard) string {
	return genUICardKeyOf(card.ArtifactID, card.Revision)
}

// genUICardKeyOf names the published card of one artifact revision.
func genUICardKeyOf(artifactID string, revision int) string {
	return fmt.Sprintf("%s@%d", artifactID, revision)
}

// genUIRefused is the result of a press the bot refuses.
func genUIRefused(text string) GenUIPressResult {
	return GenUIPressResult{Accepted: false, Text: text}
}

// genUIPressResult builds an accepted result that carries the card the adapter
// re-renders, resolved to the decision it was given.
func genUIPressResult(text string, card *GenUICard, decision protocol.ApprovalStatus, accepted bool) GenUIPressResult {
	res := GenUIPressResult{Accepted: accepted, Text: text}
	if card == nil {
		return res
	}
	updated := card.Resolved(decision)
	res.Updated = &updated
	return res
}

// genUIAckText prefers the message of the acknowledgement and falls back to one
// the bot writes itself.
func genUIAckText(ack protocol.UIActionAck, fallback string) string {
	if text := strings.TrimSpace(ack.Message); text != "" {
		return clipText(text, 200)
	}
	return fallback
}
