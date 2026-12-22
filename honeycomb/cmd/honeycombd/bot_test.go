package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
)

// TestBuildBotGatewayStaysOfflineWithoutTokens pins the offline default: a data
// directory without a token serves no bot at all.
func TestBuildBotGatewayStaysOfflineWithoutTokens(t *testing.T) {
	gateway, err := buildBotGateway(botSettings{}, nil, nil)
	if err != nil {
		t.Fatalf("buildBotGateway() error = %v", err)
	}
	if gateway != nil {
		t.Fatal("buildBotGateway() built a gateway without a token, want nil")
	}

	disabled := botSettings{
		Discord:  discordSettings{Token: "token", Channels: map[string]string{"work": "chan-work"}},
		Telegram: telegramSettings{Token: "token", ChatID: 42},
	}
	gateway, err = buildBotGateway(disabled, nil, nil)
	if err != nil {
		t.Fatalf("buildBotGateway() of disabled adapters error = %v", err)
	}
	if gateway != nil {
		t.Fatal("buildBotGateway() built a gateway for disabled adapters, want nil")
	}
}

// TestDiscordNeedsADomainChannel proves a Discord adapter without a channel map
// can never route a card and is therefore refused.
func TestDiscordNeedsADomainChannel(t *testing.T) {
	if _, err := newDiscordAdapter(discordSettings{Token: "token"}); err == nil {
		t.Fatal("newDiscordAdapter() without a channel succeeded, want a refusal")
	}
	unknown := discordSettings{Token: "token", Channels: map[string]string{"chores": "chan-1"}}
	if _, err := newDiscordAdapter(unknown); err == nil {
		t.Fatal("newDiscordAdapter() with an unknown domain succeeded, want a refusal")
	}
}

// TestTelegramRejectsAnUnknownDomain pins the domain check of the Telegram
// adapter.
func TestTelegramRejectsAnUnknownDomain(t *testing.T) {
	settings := telegramSettings{Token: "token", ChatID: 42, Topics: map[string]int{"chores": 7}}
	if _, err := newTelegramAdapter(settings); err == nil {
		t.Fatal("newTelegramAdapter() with an unknown domain succeeded, want a refusal")
	}
	if _, err := newTelegramAdapter(telegramSettings{Token: "token", ChatID: 42}); err != nil {
		t.Fatalf("newTelegramAdapter() without topics error = %v", err)
	}
}

// TestBuildBotGatewayWiresAdaptersAndAllowlist pins the adapters and the
// allowlist of a configured gateway, which is what authorizes a button press.
func TestBuildBotGatewayWiresAdaptersAndAllowlist(t *testing.T) {
	settings := botSettings{
		Discord: discordSettings{
			Enabled:    true,
			Token:      "token",
			GuildID:    "guild-1",
			Channels:   map[string]string{"work": "chan-work", "life": "chan-life", "study": "chan-study"},
			AllowUsers: []string{"user-1"},
		},
		Telegram: telegramSettings{
			Enabled:    true,
			Token:      "token",
			ChatID:     42,
			Topics:     map[string]int{"work": 7, "life": 8, "study": 9},
			AllowUsers: []string{"user-1"},
		},
	}
	gateway, err := buildBotGateway(settings, bot.NewAuditLog(0), nil)
	if err != nil {
		t.Fatalf("buildBotGateway() error = %v", err)
	}
	if gateway == nil {
		t.Fatal("buildBotGateway() = nil, want a gateway")
	}
	adapters := gateway.Adapters()
	if len(adapters) != 2 {
		t.Fatalf("Adapters() = %d, want a discord and a telegram adapter", len(adapters))
	}
	if adapters[0].Name() != bot.AdapterDiscord || adapters[1].Name() != bot.AdapterTelegram {
		t.Fatalf("Adapters() = %q,%q, want discord,telegram", adapters[0].Name(), adapters[1].Name())
	}
	authorizer := gateway.Authorizer()
	if authorizer == nil {
		t.Fatal("Authorizer() = nil, want the configured allowlist")
	}
	if !authorizer.Allowed(bot.AdapterDiscord, "user-1") || !authorizer.Allowed(bot.AdapterTelegram, "user-1") {
		t.Fatal("the allowlisted actor is refused, want it permitted on both adapters")
	}
	if authorizer.Allowed(bot.AdapterDiscord, "intruder") {
		t.Fatal("an unknown actor is permitted, want a refusal")
	}
	if gateway.Audit() == nil {
		t.Fatal("Audit() = nil, want the audit log the gateway records into")
	}
}

// TestDaemonBuildsTheBotGatewayFromSettings proves a data directory that names a
// bot token gets a gateway, and one that does not stays bot-free.
func TestDaemonBuildsTheBotGatewayFromSettings(t *testing.T) {
	offline, err := New(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, offline)
	if offline.bots != nil {
		t.Fatal("New() built a bot gateway without a token, want nil")
	}

	dir := t.TempDir()
	writeTestSettings(t, dir, settingsState{
		Theme: DefaultThemeID,
		Bot: botSettings{
			Discord: discordSettings{
				Enabled:  true,
				Token:    "token",
				Channels: map[string]string{"work": "chan-work"},
			},
		},
	})
	daemon, err := New(Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New() with a bot token error = %v", err)
	}
	cleanupDaemon(t, daemon)
	if daemon.bots == nil {
		t.Fatal("New() = nil bot gateway, want one built from the settings")
	}
	if got := len(daemon.bots.Adapters()); got != 1 {
		t.Fatalf("Adapters() = %d, want the one configured discord adapter", got)
	}
}

// TestDecisionRecorderReportsAGatewayEvent proves an authorized button press is
// published on the daemon event log, which is how a connected shell learns that
// work was approved from a chat client.
func TestDecisionRecorderReportsAGatewayEvent(t *testing.T) {
	ctx := testContext(t)
	daemon, err := New(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, daemon)
	text, err := daemon.decisionRecorder()(ctx, bot.ActionEvent{
		Adapter:   bot.AdapterDiscord,
		Kind:      bot.CardEscalation,
		CardID:    "card-1",
		Action:    bot.ActionApprove,
		ActorID:   "user-1",
		ActorName: "Ada",
	})
	if err != nil {
		t.Fatalf("decisionRecorder() error = %v", err)
	}
	if text == "" {
		t.Fatal("decisionRecorder() returned no acknowledgement text")
	}
	events, err := daemon.Events().ListAfter(ctx, 0)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("ListAfter() = %d events, want the decision event", len(events))
	}
	if events[0].Type != botDecisionEventType {
		t.Fatalf("event type = %q, want %q", events[0].Type, botDecisionEventType)
	}
	for _, want := range []string{`"cardId":"card-1"`, `"action":"approve"`, `"actorId":"user-1"`} {
		if !strings.Contains(string(events[0].Payload), want) {
			t.Fatalf("event payload = %s, want it to hold %s", events[0].Payload, want)
		}
	}
}

// TestStartBotGatewayStopsWithTheDaemon proves a daemon built with an injected
// gateway stops it on Close, so no adapter outlives the process.
func TestStartBotGatewayStopsWithTheDaemon(t *testing.T) {
	ctx := testContext(t)
	adapter := &fakeAdapter{name: bot.AdapterDiscord, domains: []bot.Domain{bot.DomainWork}}
	gateway, err := bot.NewGateway(bot.GatewayConfig{Adapters: []bot.BotAdapter{adapter}})
	if err != nil {
		t.Fatalf("bot.NewGateway() error = %v", err)
	}
	daemon, err := New(Config{
		DataDir:    t.TempDir(),
		SocketPath: filepath.Join(shortSocketDir(t), testSocketName),
		Bot:        gateway,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := daemon.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if !adapter.started {
		t.Fatal("Start() left the adapter stopped, want it started")
	}
	if err := daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if !adapter.stopped {
		t.Fatal("Close() left the adapter running, want it stopped")
	}
}
