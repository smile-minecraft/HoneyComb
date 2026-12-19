package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
)

// botDecisionEventType is the event kind the daemon appends to its event log
// when a human presses an approval button that passed the allowlist.
const botDecisionEventType = "bot.decision"

// decisionRecorder reports every authorized button press on the daemon event
// log, so a connected shell or phone sees that work was approved, merged or
// rejected even though the press happened inside Discord or Telegram.
func (d *Daemon) decisionRecorder() bot.DecisionHandler {
	return func(_ context.Context, ev bot.ActionEvent) (string, error) {
		payload, err := json.Marshal(ev)
		if err == nil {
			d.events.Append(gateway.GatewayEvent{
				Type:      botDecisionEventType,
				Payload:   payload,
				Timestamp: d.now().UTC(),
			})
		}
		return fmt.Sprintf("recorded %s on %s", ev.Action, ev.CardID), nil
	}
}

// buildBotGateway turns the persisted bot settings into a gateway. A data
// directory without a token, and without both adapters disabled, yields nil: the
// daemon then serves with no bot at all, which is the offline default. The
// returned gateway is built but not started, so nothing reaches the network
// until the daemon starts it.
func buildBotGateway(settings botSettings, audit *bot.AuditLog, onDecision bot.DecisionHandler) (*bot.Gateway, error) {
	authorizer := bot.NewAuthorizer()
	adapters := make([]bot.BotAdapter, 0, 2)

	if discord := settings.Discord; discord.Enabled && strings.TrimSpace(discord.Token) != "" {
		adapter, err := newDiscordAdapter(discord)
		if err != nil {
			return nil, err
		}
		if err := authorizer.Allow(adapter.Name(), discord.AllowUsers...); err != nil {
			return nil, fmt.Errorf("honeycombd: discord allowlist: %w", err)
		}
		adapters = append(adapters, adapter)
	}
	if telegram := settings.Telegram; telegram.Enabled && strings.TrimSpace(telegram.Token) != "" {
		adapter, err := newTelegramAdapter(telegram)
		if err != nil {
			return nil, err
		}
		if err := authorizer.Allow(adapter.Name(), telegram.AllowUsers...); err != nil {
			return nil, fmt.Errorf("honeycombd: telegram allowlist: %w", err)
		}
		adapters = append(adapters, adapter)
	}
	if len(adapters) == 0 {
		return nil, nil
	}
	gatewayBot, err := bot.NewGateway(bot.GatewayConfig{
		Adapters:   adapters,
		Authorizer: authorizer,
		Audit:      audit,
		OnDecision: onDecision,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build the bot gateway: %w", err)
	}
	return gatewayBot, nil
}

// newDiscordAdapter builds the Discord adapter from settings. The domain
// channels are what route a card, so a Discord bot without one is refused
// instead of silently serving no domain.
func newDiscordAdapter(settings discordSettings) (*bot.DiscordAdapter, error) {
	channels := make(map[bot.Domain]string, len(settings.Channels))
	for name, id := range settings.Channels {
		domain := bot.Domain(strings.TrimSpace(name))
		if !domain.Valid() {
			return nil, fmt.Errorf("honeycombd: discord channel %q names an unknown domain %q", id, name)
		}
		channels[domain] = strings.TrimSpace(id)
	}
	if len(channels) == 0 {
		return nil, errors.New("honeycombd: the discord bot needs at least one domain channel")
	}
	adapter, err := bot.NewDiscordAdapter(bot.DiscordConfig{
		Token:    settings.Token,
		GuildID:  settings.GuildID,
		Channels: channels,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build the discord adapter: %w", err)
	}
	return adapter, nil
}

// newTelegramAdapter builds the Telegram adapter from settings.
func newTelegramAdapter(settings telegramSettings) (*bot.TelegramAdapter, error) {
	topics := make(map[bot.Domain]int, len(settings.Topics))
	for name, thread := range settings.Topics {
		domain := bot.Domain(strings.TrimSpace(name))
		if !domain.Valid() {
			return nil, fmt.Errorf("honeycombd: telegram topic %d names an unknown domain %q", thread, name)
		}
		topics[domain] = thread
	}
	adapter, err := bot.NewTelegramAdapter(bot.TelegramConfig{
		Token:  settings.Token,
		ChatID: settings.ChatID,
		Topics: topics,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build the telegram adapter: %w", err)
	}
	return adapter, nil
}
