package bot

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// PublishGenUI degrades a declarative GenUI artifact into the native card of the
// adapter that serves domain, signs every button of it and publishes it. The
// buttons carry signed payloads that expire with the configured callback TTL, so
// a press is verified before it reaches the GenUI action pipeline and a replayed
// press resolves the action once.
func (g *Gateway) PublishGenUI(ctx context.Context, domain Domain, artifact protocol.UIArtifact) (MessageRef, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if g.genui == nil {
		return MessageRef{}, fmt.Errorf("%w: the gateway was configured without a GenUI callback secret",
			ErrInvalidCallbackSignature)
	}
	card, err := TranslateGenUIArtifact(artifact, GenUIOptions{CompanionBaseURL: g.companionBaseURL})
	if err != nil {
		return MessageRef{}, err
	}
	issued, err := g.genui.Issue(card)
	if err != nil {
		return MessageRef{}, err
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
	genuiAdapter, ok := adapter.(GenUIAdapter)
	if !ok {
		return MessageRef{}, fmt.Errorf("%w: %s", ErrGenUIUnsupported, adapter.Name())
	}
	ref, err := g.targetOf(ctx, adapter, domain, artifact.ProjectID, artifact.WorkID, card.Title)
	if err != nil {
		return MessageRef{}, err
	}
	return genuiAdapter.SendGenUICard(ctx, ref, issued)
}

// HandleGenUIPress verifies one GenUI button press and hands it to the GenUI
// action pipeline. The actor identity is the one the adapter authenticated, the
// requestId is the one the button was published with, and a press the bot cannot
// verify, authorize or decide is refused without touching the pipeline.
func (g *Gateway) HandleGenUIPress(ctx context.Context, press GenUIPress) GenUIPressResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if g.genui == nil {
		return genUIRefused("action rejected: this gateway publishes no GenUI cards")
	}
	return g.genui.HandlePress(ctx, press)
}

// genUIPressHandler binds one adapter name to the GenUI press path of the
// gateway.
func (g *Gateway) genUIPressHandler(adapter string) GenUIActionHandler {
	return func(ctx context.Context, press GenUIPress) (GenUIPressResult, error) {
		press.Adapter = adapter
		return g.HandleGenUIPress(ctx, press), nil
	}
}
