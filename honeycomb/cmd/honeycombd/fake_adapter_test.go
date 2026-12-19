package main

import (
	"context"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// fakeAdapter is an offline BotAdapter that records its lifecycle, so the daemon
// tests never reach Discord or Telegram.
type fakeAdapter struct {
	name    string
	domains []bot.Domain
	started bool
	stopped bool
	handler bot.ActionHandler
}

// Name reports the adapter identifier.
func (f *fakeAdapter) Name() string { return f.name }

// Domains lists the domains the adapter claims.
func (f *fakeAdapter) Domains() []bot.Domain { return f.domains }

// Start records that the daemon started the adapter.
func (f *fakeAdapter) Start(context.Context) error {
	f.started = true
	return nil
}

// Stop records that the daemon stopped the adapter.
func (f *fakeAdapter) Stop(context.Context) error {
	f.stopped = true
	return nil
}

// DomainChannel reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) DomainChannel(bot.Domain) (bot.ChannelRef, error) {
	return bot.ChannelRef{}, nil
}

// EnsureTopic reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) EnsureTopic(context.Context, bot.ThreadSpec) (bot.ChannelRef, error) {
	return bot.ChannelRef{}, nil
}

// SendMessage reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) SendMessage(context.Context, bot.ChannelRef, bot.Message) (bot.MessageRef, error) {
	return bot.MessageRef{}, nil
}

// SendEscalationCard reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) SendEscalationCard(context.Context, bot.ChannelRef, orchestrator.EscalationCard) (bot.MessageRef, error) {
	return bot.MessageRef{}, nil
}

// SendPRApprovalCard reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) SendPRApprovalCard(context.Context, bot.ChannelRef, bot.PRApprovalCard) (bot.MessageRef, error) {
	return bot.MessageRef{}, nil
}

// SendAlert reports an empty reference, which no daemon test publishes to.
func (f *fakeAdapter) SendAlert(context.Context, bot.ChannelRef, orchestrator.Alert) (bot.MessageRef, error) {
	return bot.MessageRef{}, nil
}

// OnAction records the handler the gateway installs.
func (f *fakeAdapter) OnAction(handler bot.ActionHandler) { f.handler = handler }
