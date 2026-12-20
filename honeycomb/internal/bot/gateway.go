package bot

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// DecisionHandler runs after an authorized button press. It reports the text
// the human sees as the acknowledgement of the press.
type DecisionHandler func(ctx context.Context, ev ActionEvent) (string, error)

// GatewayConfig wires a Gateway.
type GatewayConfig struct {
	// Adapters are the transports the gateway publishes through. Registration
	// order decides which adapter serves a domain that more than one adapter
	// claims.
	Adapters []BotAdapter
	// Authorizer decides who may press an approval button. A nil authorizer
	// denies every press.
	Authorizer *Authorizer
	// Audit receives every authorization decision. Nil keeps the gateway quiet.
	Audit *AuditLog
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
	// OnDecision runs for every authorized press. Nil acknowledges the press
	// without acting on it.
	OnDecision DecisionHandler
	// ActionSink receives every verified GenUI button press. Nil refuses every
	// GenUI press, so a gateway that cannot dispatch them never pretends to.
	ActionSink ActionSink
	// GenUICallbackSecret signs the buttons of every GenUI card the gateway
	// publishes. Publishing a card needs it, and a press of a card published
	// without it cannot be verified. An empty secret leaves GenUI publishing
	// disabled.
	GenUICallbackSecret []byte
	// GenUICallbackTTL is how long a published GenUI button stays pressable.
	// Zero selects the default of the callback signer.
	GenUICallbackTTL time.Duration
	// CompanionBaseURL is the base of the HoneyComb Companion link every GenUI
	// card carries. Empty selects DefaultCompanionBaseURL.
	CompanionBaseURL string
}

// Gateway is the unified bot gateway: it routes the three domains to the
// adapter that carries them, publishes the escalation, pull request and alert
// cards, and authorizes every button press against the allowlist.
type Gateway struct {
	adapters   []BotAdapter
	authorizer *Authorizer
	audit      *AuditLog
	now        func() time.Time
	onDecision DecisionHandler

	// genui signs and routes the buttons of the declarative GenUI cards the
	// gateway publishes. It is nil when the gateway has no callback secret.
	genui            *GenUIRouter
	companionBaseURL string

	mu      sync.RWMutex
	started bool
	closed  bool
}

// NewGateway validates cfg and builds a gateway that is not serving yet.
func NewGateway(cfg GatewayConfig) (*Gateway, error) {
	if len(cfg.Adapters) == 0 {
		return nil, fmt.Errorf("%w: at least one adapter is required", ErrNoAdapter)
	}
	seen := make(map[string]struct{}, len(cfg.Adapters))
	adapters := make([]BotAdapter, 0, len(cfg.Adapters))
	for _, adapter := range cfg.Adapters {
		if adapter == nil {
			return nil, fmt.Errorf("%w: adapter is nil", ErrNoAdapter)
		}
		name := strings.TrimSpace(adapter.Name())
		if name == "" {
			return nil, fmt.Errorf("%w: adapter name is required", ErrNoAdapter)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: adapter %q registered twice", ErrNoAdapter, name)
		}
		seen[name] = struct{}{}
		adapters = append(adapters, adapter)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	gateway := &Gateway{
		adapters:   adapters,
		authorizer: cfg.Authorizer,
		audit:      cfg.Audit,
		now:        now,
		onDecision: cfg.OnDecision,
	}
	if len(bytes.TrimSpace(cfg.GenUICallbackSecret)) > 0 {
		signer, err := NewCallbackSigner(cfg.GenUICallbackSecret, CallbackSignerOptions{
			TTL: cfg.GenUICallbackTTL,
			Now: now,
		})
		if err != nil {
			return nil, err
		}
		router, err := NewGenUIRouter(signer, GenUIRouterOptions{
			Sink:      cfg.ActionSink,
			Authorize: cfg.Authorizer.Allowed,
			Audit:     cfg.Audit,
			Now:       now,
		})
		if err != nil {
			return nil, err
		}
		gateway.genui = router
		gateway.companionBaseURL = cfg.CompanionBaseURL
	} else if cfg.ActionSink != nil {
		return nil, fmt.Errorf("%w: a GenUI action sink needs a callback secret",
			ErrInvalidCallbackSignature)
	}
	return gateway, nil
}

// Audit exposes the audit log the gateway records decisions into. It is nil
// when the gateway was configured without one.
func (g *Gateway) Audit() *AuditLog { return g.audit }

// Authorizer exposes the allowlist of the gateway.
func (g *Gateway) Authorizer() *Authorizer { return g.authorizer }

// Adapters lists the adapters the gateway publishes through.
func (g *Gateway) Adapters() []BotAdapter {
	return append([]BotAdapter(nil), g.adapters...)
}

// Start installs the action handler on every adapter and starts them in
// registration order. A failure stops the adapters that already started, so a
// failed start leaves nothing running.
func (g *Gateway) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	if g.started {
		g.mu.Unlock()
		return ErrAlreadyStarted
	}
	g.started = true
	g.mu.Unlock()

	started := make([]BotAdapter, 0, len(g.adapters))
	for _, adapter := range g.adapters {
		adapter.OnAction(g.actionHandler(adapter.Name()))
		if genuiAdapter, ok := adapter.(GenUIAdapter); ok {
			genuiAdapter.OnGenUIPress(g.genUIPressHandler(adapter.Name()))
		}
		if err := adapter.Start(ctx); err != nil {
			for i := len(started) - 1; i >= 0; i-- {
				_ = started[i].Stop(ctx)
			}
			g.mu.Lock()
			g.started = false
			g.mu.Unlock()
			return fmt.Errorf("bot: start %s adapter: %w", adapter.Name(), err)
		}
		started = append(started, adapter)
	}
	return nil
}

// Stop stops every adapter in reverse registration order and reports the first
// error while still stopping the rest. It is idempotent.
func (g *Gateway) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if !g.started || g.closed {
		g.closed = true
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	g.started = false
	g.mu.Unlock()

	var firstErr error
	for i := len(g.adapters) - 1; i >= 0; i-- {
		if err := g.adapters[i].Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// actionHandler binds one adapter name to the gateway decision path.
func (g *Gateway) actionHandler(adapter string) ActionHandler {
	return func(ctx context.Context, ev ActionEvent) (ActionResult, error) {
		ev.Adapter = adapter
		return g.HandleAction(ctx, ev), nil
	}
}

// HandleAction authorizes and dispatches one button press. An actor that is not
// on the allowlist of the adapter is refused and recorded in the audit log.
func (g *Gateway) HandleAction(ctx context.Context, ev ActionEvent) ActionResult {
	if ctx == nil {
		ctx = context.Background()
	}
	allowed := g.authorizer.Allowed(ev.Adapter, ev.ActorID)
	reason := ""
	switch {
	case !allowed:
		reason = "actor is not on the allowlist"
	case !ev.Kind.Valid():
		allowed = false
		reason = "unknown card kind"
	case !ev.Action.ValidFor(ev.Kind):
		allowed = false
		reason = "action does not belong to the card"
	case strings.TrimSpace(ev.CardID) == "":
		allowed = false
		reason = "card id is missing"
	}
	g.audit.Record(AuditEvent{
		At:         g.now(),
		Adapter:    ev.Adapter,
		ActorID:    ev.ActorID,
		Kind:       ev.Kind,
		CardID:     ev.CardID,
		Action:     ev.Action,
		Authorized: allowed,
		Reason:     reason,
	})
	if !allowed {
		return ActionResult{Accepted: false, Text: "action rejected: " + reason}
	}
	if g.onDecision == nil {
		return ActionResult{Accepted: true, Text: "action received"}
	}
	text, err := g.onDecision(ctx, ev)
	if err != nil {
		return ActionResult{Accepted: false, Text: "action failed"}
	}
	if strings.TrimSpace(text) == "" {
		text = "action received"
	}
	return ActionResult{Accepted: true, Text: text}
}

// adapterFor returns the first adapter that serves the domain.
func (g *Gateway) adapterFor(domain Domain) (BotAdapter, error) {
	for _, adapter := range g.adapters {
		for _, served := range adapter.Domains() {
			if served == domain {
				return adapter, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrNoAdapter, domain)
}

// DomainChannel resolves a domain to the delivery target of the adapter that
// serves it.
func (g *Gateway) DomainChannel(domain Domain) (ChannelRef, error) {
	adapter, err := g.adapterFor(domain)
	if err != nil {
		return ChannelRef{}, err
	}
	return adapter.DomainChannel(domain)
}

// Topic returns the tracking thread or topic of a project task, creating it on
// first use.
func (g *Gateway) Topic(ctx context.Context, spec ThreadSpec) (ChannelRef, error) {
	if err := spec.Validate(); err != nil {
		return ChannelRef{}, err
	}
	adapter, err := g.adapterFor(spec.Domain)
	if err != nil {
		return ChannelRef{}, err
	}
	return adapter.EnsureTopic(ctx, spec)
}

// targetOf routes a publication to the project thread when the payload names a
// project or a work item, and to the domain channel otherwise.
func (g *Gateway) targetOf(ctx context.Context, adapter BotAdapter, domain Domain, projectID, workID, title string) (ChannelRef, error) {
	if strings.TrimSpace(projectID) == "" && strings.TrimSpace(workID) == "" {
		return adapter.DomainChannel(domain)
	}
	spec := ThreadSpec{Domain: domain, ProjectID: projectID, WorkID: workID, Title: title}
	if err := spec.Validate(); err != nil {
		return ChannelRef{}, err
	}
	return adapter.EnsureTopic(ctx, spec)
}

// SendMessage publishes a plain message to the project thread or the domain
// channel of the message domain. An empty domain selects the first adapter in
// registration order and its first domain.
func (g *Gateway) SendMessage(ctx context.Context, domain Domain, projectID, workID, title string, msg Message) (MessageRef, error) {
	if err := msg.Validate(); err != nil {
		return MessageRef{}, err
	}
	if msg.Domain != "" {
		domain = msg.Domain
	}
	if !domain.Valid() {
		if len(g.adapters) == 0 || len(g.adapters[0].Domains()) == 0 {
			return MessageRef{}, fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
		}
		domain = g.adapters[0].Domains()[0]
	}
	adapter, err := g.adapterFor(domain)
	if err != nil {
		return MessageRef{}, err
	}
	ref, err := g.targetOf(ctx, adapter, domain, projectID, workID, title)
	if err != nil {
		return MessageRef{}, err
	}
	msg.Domain = domain
	return adapter.SendMessage(ctx, ref, msg)
}

// PublishEscalation publishes the escalate_to_project approval card in the
// domain of the bot that raised it.
func (g *Gateway) PublishEscalation(ctx context.Context, card orchestrator.EscalationCard) (MessageRef, error) {
	if strings.TrimSpace(card.CardID) == "" {
		return MessageRef{}, fmt.Errorf("%w: escalation card needs a card id", ErrInvalidCard)
	}
	if strings.TrimSpace(card.Title) == "" {
		return MessageRef{}, fmt.Errorf("%w: escalation card needs a title", ErrInvalidCard)
	}
	domain, err := ParseDomain(card.DomainID)
	if err != nil {
		return MessageRef{}, err
	}
	adapter, err := g.adapterFor(domain)
	if err != nil {
		return MessageRef{}, err
	}
	ref, err := g.targetOf(ctx, adapter, domain, card.TargetProjectID, card.PlanID, "")
	if err != nil {
		return MessageRef{}, err
	}
	return adapter.SendEscalationCard(ctx, ref, card)
}

// PublishPRApproval publishes the pull request merge approval card.
func (g *Gateway) PublishPRApproval(ctx context.Context, card PRApprovalCard) (MessageRef, error) {
	if err := card.Validate(); err != nil {
		return MessageRef{}, err
	}
	adapter, err := g.adapterFor(card.Domain)
	if err != nil {
		return MessageRef{}, err
	}
	ref, err := g.targetOf(ctx, adapter, card.Domain, card.ProjectID, card.WorkID, "")
	if err != nil {
		return MessageRef{}, err
	}
	return adapter.SendPRApprovalCard(ctx, ref, card)
}

// PublishAlert publishes the red alert card of a supervision alert. An alert
// that names no domain is published in the work domain.
func (g *Gateway) PublishAlert(ctx context.Context, alert orchestrator.Alert) (MessageRef, error) {
	if strings.TrimSpace(alert.Message) == "" {
		return MessageRef{}, fmt.Errorf("%w: alert needs a message", ErrInvalidCard)
	}
	domain := DomainWork
	if strings.TrimSpace(alert.DomainID) != "" {
		parsed, err := ParseDomain(alert.DomainID)
		if err != nil {
			return MessageRef{}, err
		}
		domain = parsed
	}
	adapter, err := g.adapterFor(domain)
	if err != nil {
		return MessageRef{}, err
	}
	ref, err := g.targetOf(ctx, adapter, domain, alert.ProjectID, alert.WorkID, "")
	if err != nil {
		return MessageRef{}, err
	}
	return adapter.SendAlert(ctx, ref, alert)
}
