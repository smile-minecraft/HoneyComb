package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// botFixture is the bot the bot tests read. The daemon ships no bot of its own,
// so this one is a bot a person at this computer created.
func botFixture() client.BotInfo {
	return client.BotInfo{
		ID:           "bot-1",
		Kind:         client.BotKindNative,
		Name:         "Helper",
		Description:  "answers questions about the garden",
		Domain:       "garden",
		SystemPrompt: "answer in short sentences",
		Agent:        "opencode",
		Account:      "acct-1",
		Options:      map[string]string{"effort": "high", "model": "gpt-5"},
		SessionID:    "sess-1",
		Enabled:      true,
		Status:       client.BotStatusIdle,
		CreatedAt:    timeFixture,
		UpdatedAt:    timeFixture,
	}
}

// updatedBotFixture is the bot bot.update answers with.
func updatedBotFixture() client.BotInfo {
	bot := botFixture()
	bot.Name = "Garden Helper"
	bot.Domain = ""
	bot.UpdatedAt = timeFixture.Add(time.Hour)
	return bot
}

// escalationFixture is one pending escalation a bot raised.
func escalationFixture() client.BotEscalation {
	return client.BotEscalation{
		ID:        "esc-1",
		BotID:     "bot-1",
		SessionID: "sess-1",
		Title:     "run the migration",
		Question:  "may I run the migration of the garden database",
		Context:   "psql -f migrate.sql",
		Options:   []string{"approve", "reject"},
		Status:    client.BotEscalationPending,
		CreatedAt: timeFixture,
	}
}

// decidedEscalationFixture is the escalation bot.escalation.decide answers with.
func decidedEscalationFixture() client.BotEscalation {
	escalation := escalationFixture()
	decided := timeFixture.Add(time.Minute)
	escalation.Status = client.BotEscalationApproved
	escalation.Decision = client.BotEscalationApprove
	escalation.Note = "go ahead"
	escalation.DecidedAt = &decided
	return escalation
}

// seedBotDaemon scripts the answers every bot command reads.
func seedBotDaemon(t *testing.T, fake *fakeDaemon) {
	t.Helper()
	fake.seed(t, client.MethodBotList, []client.BotInfo{botFixture()})
	fake.seed(t, client.MethodBotGet, botFixture())
	fake.seed(t, client.MethodBotCreate, botFixture())
	fake.seed(t, client.MethodBotUpdate, updatedBotFixture())
	fake.seed(t, client.MethodBotDelete, map[string]any{"ok": true})
	fake.seed(t, client.MethodBotReset, botFixture())
	fake.seed(t, client.MethodSessionSend, client.SessionMessage{
		ID:        "msg-1",
		SessionID: "sess-1",
		Role:      "user",
		Author:    "me",
		Text:      "hello there",
		CreatedAt: timeFixture,
	})
	fake.seed(t, client.MethodBotEscalate, escalationFixture())
	fake.seed(t, client.MethodBotEscalationList, []client.BotEscalation{escalationFixture()})
	fake.seed(t, client.MethodBotEscalationDecide, decidedEscalationFixture())
}

// TestBotCommands pins the output and the exit code of every hc bot command,
// with the path a command takes when the daemon refuses and the path it takes
// when the caller names nothing to act on.
func TestBotCommands(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
		wantCalls  []string
		noCalls    []string
		seed       func(t *testing.T, fake *fakeDaemon)
	}{
		{
			name:       "bot list prints the bots of this computer",
			args:       []string{"bot", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"ID", "bot-1", "Helper", "native", "idle", "opencode", "acct-1", "garden", "yes", "sess-1"},
			wantCalls:  []string{client.MethodBotList},
		},
		{
			name:       "bot list reports an empty list",
			args:       []string{"bot", "list"},
			wantCode:   exitOK,
			wantStdout: []string{"no bots on this computer", "hc bot create"},
			wantCalls:  []string{client.MethodBotList},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodBotList, []client.BotInfo{})
			},
		},
		{
			name:       "bot list prints one json document",
			args:       []string{"bot", "list", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1", "Helper"},
			wantCalls:  []string{client.MethodBotList},
		},
		{
			name:       "bot list refuses a kind it does not know",
			args:       []string{"bot", "list", "--kind", "imaginary"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown kind", "native or adapter"},
			noCalls:    []string{client.MethodBotList},
		},
		{
			name:       "bot list refuses a contradictory enabled pair",
			args:       []string{"bot", "list", "--enabled", "--disabled"},
			wantCode:   exitUsage,
			wantStderr: []string{"contradict"},
			noCalls:    []string{client.MethodBotList},
		},
		{
			name:       "bot list takes no positional argument",
			args:       []string{"bot", "list", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"no positional argument"},
			noCalls:    []string{client.MethodBotList},
		},
		{
			name:       "bot list reports a daemon that refuses",
			args:       []string{"bot", "list"},
			wantCode:   exitError,
			wantStderr: []string{"list the bots of this computer", "the bot store is not open"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotList, errors.New("the bot store is not open"))
			},
		},
		{
			name:       "bot get prints one bot",
			args:       []string{"bot", "get", "bot-1"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1", "Helper", "native", "garden", "opencode", "acct-1", "sess-1", "answer in short sentences", "effort=high, model=gpt-5"},
			wantCalls:  []string{client.MethodBotGet},
		},
		{
			name:       "bot get prints one json document",
			args:       []string{"bot", "get", "bot-1", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1", "Helper"},
			wantCalls:  []string{client.MethodBotGet},
		},
		{
			name:       "bot get needs exactly one bot id",
			args:       []string{"bot", "get"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot id"},
			noCalls:    []string{client.MethodBotGet},
		},
		{
			name:       "bot get reports a bot the daemon does not know",
			args:       []string{"bot", "get", "bot-9"},
			wantCode:   exitError,
			wantStderr: []string{"read bot bot-9", "no such bot"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotGet, &client.RPCError{Code: -32602, Message: "no such bot: bot-9"})
			},
		},
		{
			name:       "bot create stores a bot",
			args:       []string{"bot", "create", " Helper ", "--description", "answers questions about the garden", "--system-prompt", "answer in short sentences", "--agent", "opencode", "--account", "acct-1", "--domain", "garden", "--option", "model=gpt-5"},
			wantCode:   exitOK,
			wantStdout: []string{"created bot bot-1", "Helper", "native"},
			wantCalls:  []string{client.MethodBotCreate},
		},
		{
			name:       "bot create prints one json document",
			args:       []string{"bot", "create", "Helper", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1"},
			wantCalls:  []string{client.MethodBotCreate},
		},
		{
			name:       "bot create needs exactly one name",
			args:       []string{"bot", "create"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot name"},
			noCalls:    []string{client.MethodBotCreate},
		},
		{
			name:       "bot create refuses a malformed option",
			args:       []string{"bot", "create", "Helper", "--option", "model"},
			wantCode:   exitUsage,
			wantStderr: []string{"--option needs KEY=VALUE"},
			noCalls:    []string{client.MethodBotCreate},
		},
		{
			name:       "bot create reports a refused write",
			args:       []string{"bot", "create", "Helper"},
			wantCode:   exitError,
			wantStderr: []string{"create bot Helper", "a bot name is required"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotCreate, &client.RPCError{Code: -32602, Message: "a bot name is required"})
			},
		},
		{
			name:       "bot update merges the named fields",
			args:       []string{"bot", "update", "bot-1", "--name", "Garden Helper"},
			wantCode:   exitOK,
			wantStdout: []string{"updated bot bot-1", "Garden Helper"},
			wantCalls:  []string{client.MethodBotUpdate},
		},
		{
			name:       "bot update prints one json document",
			args:       []string{"bot", "update", "bot-1", "--disabled", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1"},
			wantCalls:  []string{client.MethodBotUpdate},
		},
		{
			name:       "bot update needs at least one field",
			args:       []string{"bot", "update", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"at least one field to change"},
			noCalls:    []string{client.MethodBotUpdate},
		},
		{
			name:       "bot update refuses a contradictory enabled pair",
			args:       []string{"bot", "update", "bot-1", "--enabled", "--disabled"},
			wantCode:   exitUsage,
			wantStderr: []string{"contradict"},
			noCalls:    []string{client.MethodBotUpdate},
		},
		{
			name:       "bot update needs exactly one bot id",
			args:       []string{"bot", "update"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot id"},
			noCalls:    []string{client.MethodBotUpdate},
		},
		{
			name:       "bot update reports a refused write",
			args:       []string{"bot", "update", "bot-1", "--name", "Garden Helper"},
			wantCode:   exitError,
			wantStderr: []string{"update bot bot-1", "an adapter bot is not managed here"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotUpdate, &client.RPCError{Code: -32602, Message: "an adapter bot is not managed here"})
			},
		},
		{
			name:       "bot delete refuses to run without a confirmation",
			args:       []string{"bot", "delete", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs --yes", "workspace"},
			noCalls:    []string{client.MethodBotDelete},
		},
		{
			name:       "bot delete removes a bot once --yes confirms",
			args:       []string{"bot", "delete", "bot-1", "--yes"},
			wantCode:   exitOK,
			wantStdout: []string{"removed bot bot-1", "workspace the bot kept was removed with it"},
			wantCalls:  []string{client.MethodBotDelete},
		},
		{
			name:       "bot delete prints one json document",
			args:       []string{"bot", "delete", "bot-1", "--yes", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1", "removed"},
			wantCalls:  []string{client.MethodBotDelete},
		},
		{
			name:       "bot delete needs exactly one bot id",
			args:       []string{"bot", "delete", "--yes"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot id"},
			noCalls:    []string{client.MethodBotDelete},
		},
		{
			name:       "bot delete reports a refused write",
			args:       []string{"bot", "delete", "bot-1", "--yes"},
			wantCode:   exitError,
			wantStderr: []string{"delete bot bot-1", "no such bot"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotDelete, &client.RPCError{Code: -32602, Message: "no such bot: bot-1"})
			},
		},
		{
			name:       "bot reset reopens the session and keeps the workspace",
			args:       []string{"bot", "reset", "bot-1"},
			wantCode:   exitOK,
			wantStdout: []string{"reset bot bot-1", "conversation session was reopened", "workspace files of the bot are kept"},
			wantCalls:  []string{client.MethodBotReset},
		},
		{
			name:       "bot reset prints one json document",
			args:       []string{"bot", "reset", "bot-1", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"bot-1"},
			wantCalls:  []string{client.MethodBotReset},
		},
		{
			name:       "bot reset needs exactly one bot id",
			args:       []string{"bot", "reset"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot id"},
			noCalls:    []string{client.MethodBotReset},
		},
		{
			name:       "bot reset reports a refused write",
			args:       []string{"bot", "reset", "bot-1"},
			wantCode:   exitError,
			wantStderr: []string{"reset bot bot-1", "no such bot"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotReset, &client.RPCError{Code: -32602, Message: "no such bot: bot-1"})
			},
		},
		{
			name:       "bot send messages the session of a bot",
			args:       []string{"bot", "send", "bot-1", "hello", "there"},
			wantCode:   exitOK,
			wantStdout: []string{"sent to bot bot-1", "session  sess-1", "message  msg-1"},
			wantCalls:  []string{client.MethodBotGet, client.MethodSessionSend},
		},
		{
			name:       "bot send prints one json document",
			args:       []string{"bot", "send", "bot-1", "hello there", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"msg-1"},
			wantCalls:  []string{client.MethodSessionSend},
		},
		{
			name:       "bot send needs a bot id and a message",
			args:       []string{"bot", "send", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs a bot id and a message"},
			noCalls:    []string{client.MethodSessionSend},
		},
		{
			name:       "bot send refuses a bot that holds no session",
			args:       []string{"bot", "send", "bot-1", "hello"},
			wantCode:   exitError,
			wantStderr: []string{"holds no session yet"},
			noCalls:    []string{client.MethodSessionSend},
			seed: func(t *testing.T, fake *fakeDaemon) {
				bot := botFixture()
				bot.SessionID = ""
				fake.seed(t, client.MethodBotGet, bot)
			},
		},
		{
			name:       "bot send reports a bot the daemon does not know",
			args:       []string{"bot", "send", "bot-9", "hello"},
			wantCode:   exitError,
			wantStderr: []string{"read bot bot-9", "no such bot"},
			noCalls:    []string{client.MethodSessionSend},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotGet, &client.RPCError{Code: -32602, Message: "no such bot: bot-9"})
			},
		},
		{
			name:       "bot send reports a refused message",
			args:       []string{"bot", "send", "bot-1", "hello"},
			wantCode:   exitError,
			wantStderr: []string{"send to bot bot-1", "the session is closed"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodSessionSend, &client.RPCError{Code: -32602, Message: "the session is closed"})
			},
		},
		{
			name:       "bot escalate raises a request a person answers",
			args:       []string{"bot", "escalate", "bot-1", "--title", "run the migration", "--question", "may I run the migration of the garden database", "--option", "approve", "--option", "reject"},
			wantCode:   exitOK,
			wantStdout: []string{"escalation esc-1 raised by bot bot-1", "pending", "run the migration", "approve, reject"},
			wantCalls:  []string{client.MethodBotEscalate},
		},
		{
			name:       "bot escalate prints one json document",
			args:       []string{"bot", "escalate", "bot-1", "--title", "run the migration", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"esc-1"},
			wantCalls:  []string{client.MethodBotEscalate},
		},
		{
			name:       "bot escalate needs a title or a question",
			args:       []string{"bot", "escalate", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs --title or --question"},
			noCalls:    []string{client.MethodBotEscalate},
		},
		{
			name:       "bot escalate needs exactly one bot id",
			args:       []string{"bot", "escalate", "--title", "run the migration"},
			wantCode:   exitUsage,
			wantStderr: []string{"exactly one bot id"},
			noCalls:    []string{client.MethodBotEscalate},
		},
		{
			name:       "bot escalate reports a refused write",
			args:       []string{"bot", "escalate", "bot-1", "--question", "may I run it"},
			wantCode:   exitError,
			wantStderr: []string{"raise an escalation for bot bot-1", "no such bot"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotEscalate, &client.RPCError{Code: -32602, Message: "no such bot: bot-1"})
			},
		},
		{
			name:       "bot escalations lists the escalations of the bots",
			args:       []string{"bot", "escalations"},
			wantCode:   exitOK,
			wantStdout: []string{"ID", "esc-1", "bot-1", "pending", "run the migration"},
			wantCalls:  []string{client.MethodBotEscalationList},
		},
		{
			name:       "bot escalations reports an empty list",
			args:       []string{"bot", "escalations"},
			wantCode:   exitOK,
			wantStdout: []string{"no escalations"},
			wantCalls:  []string{client.MethodBotEscalationList},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.seed(t, client.MethodBotEscalationList, []client.BotEscalation{})
			},
		},
		{
			name:       "bot escalations prints one json document",
			args:       []string{"bot", "escalations", "--status", "pending", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"esc-1"},
			wantCalls:  []string{client.MethodBotEscalationList},
		},
		{
			name:       "bot escalations refuses a status it does not know",
			args:       []string{"bot", "escalations", "--status", "maybe"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown status", "pending, approved or rejected"},
			noCalls:    []string{client.MethodBotEscalationList},
		},
		{
			name:       "bot escalations refuses a negative limit",
			args:       []string{"bot", "escalations", "--limit", "-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"--limit must not be negative"},
			noCalls:    []string{client.MethodBotEscalationList},
		},
		{
			name:       "bot escalations takes no positional argument",
			args:       []string{"bot", "escalations", "esc-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"no positional argument"},
			noCalls:    []string{client.MethodBotEscalationList},
		},
		{
			name:       "bot escalations reports a daemon that refuses",
			args:       []string{"bot", "escalations"},
			wantCode:   exitError,
			wantStderr: []string{"list the escalations of the bots", "the bot store is not open"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotEscalationList, errors.New("the bot store is not open"))
			},
		},
		{
			name:       "bot decide answers one escalation",
			args:       []string{"bot", "decide", "esc-1", "approve", "--note", "go ahead"},
			wantCode:   exitOK,
			wantStdout: []string{"answered escalation esc-1", "decision  approve", "status    approved"},
			wantCalls:  []string{client.MethodBotEscalationDecide},
		},
		{
			name:       "bot decide prints one json document",
			args:       []string{"bot", "decide", "esc-1", "reject", "--json"},
			wantCode:   exitOK,
			wantStdout: []string{"esc-1", "approved"},
			wantCalls:  []string{client.MethodBotEscalationDecide},
		},
		{
			name:       "bot decide needs an escalation id and a decision",
			args:       []string{"bot", "decide", "esc-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"needs an escalation id and a decision"},
			noCalls:    []string{client.MethodBotEscalationDecide},
		},
		{
			name:       "bot decide reports a refused write",
			args:       []string{"bot", "decide", "esc-9", "approve"},
			wantCode:   exitError,
			wantStderr: []string{"answer escalation esc-9", "no such escalation"},
			seed: func(t *testing.T, fake *fakeDaemon) {
				fake.fail(client.MethodBotEscalationDecide, &client.RPCError{Code: -32602, Message: "no such escalation: esc-9"})
			},
		},
		{
			name:       "bot needs a subcommand",
			args:       []string{"bot"},
			wantCode:   exitUsage,
			wantStderr: []string{"bot needs a subcommand"},
		},
		{
			name:       "bot refuses an unknown subcommand",
			args:       []string{"bot", "toggle", "bot-1"},
			wantCode:   exitUsage,
			wantStderr: []string{"unknown bot subcommand"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedBotDaemon(t, fake)
			if tc.seed != nil {
				tc.seed(t, fake)
			}
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d; stdout: %s; stderr: %s", tc.args, code, tc.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), want)
				}
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want it to hold %q", stderr.String(), want)
				}
			}
			for _, want := range tc.wantCalls {
				if !containsCall(fake.calls, want) {
					t.Fatalf("calls = %v, want %s", fake.calls, want)
				}
			}
			for _, unwanted := range tc.noCalls {
				if containsCall(fake.calls, unwanted) {
					t.Fatalf("calls = %v, want no %s", fake.calls, unwanted)
				}
			}
			// A usage error returns before the command dials the daemon, so
			// there is no client to release in that case.
			if tc.wantCode != exitUsage && !fake.closed {
				t.Error("the command left the daemon client open")
			}
		})
	}
}

// TestBotCreateSendsTheDocumentedPayload pins the request a bot is created
// from, which is what the daemon validates and stores.
func TestBotCreateSendsTheDocumentedPayload(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	code := c.run([]string{
		"bot", "create", " Helper ",
		"--description", "answers questions about the garden",
		"--avatar", "H",
		"--domain", " garden ",
		"--system-prompt", "answer in short sentences",
		"--agent", "opencode",
		"--account", "acct-1",
		"--option", "model=gpt-5",
		"--option", "effort=high",
	})
	if code != exitOK {
		t.Fatalf("run(bot create) = %d, want 0: %s", code, stderr.String())
	}
	raw, ok := fake.params[client.MethodBotCreate]
	if !ok {
		t.Fatal("no params were sent for bot.create")
	}
	var sent client.BotCreateParams
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatalf("decode the bot.create params: %v", err)
	}
	if sent.Name != "Helper" || sent.Domain != "garden" || sent.Avatar != "H" {
		t.Fatalf("create params = %+v, want the trimmed bot definition", sent)
	}
	if sent.Description != "answers questions about the garden" || sent.SystemPrompt != "answer in short sentences" {
		t.Fatalf("create params = %+v, want the description and the prompt of the bot", sent)
	}
	if sent.Agent != "opencode" || sent.Account != "acct-1" {
		t.Fatalf("create params = %+v, want the agent and the account of the bot", sent)
	}
	if sent.Options["model"] != "gpt-5" || sent.Options["effort"] != "high" {
		t.Fatalf("options = %v, want the two agent options", sent.Options)
	}
	if sent.Enabled != nil {
		t.Fatalf("enabled = %v, want nil so the daemon applies its own default", *sent.Enabled)
	}
}

// TestBotCommandsSendTheSystemPromptAsGiven pins that the prompt of a bot is
// stored as the person wrote it: the command sends the text byte for byte, with
// the leading and trailing whitespace it carries, on create and on update alike.
func TestBotCommandsSendTheSystemPromptAsGiven(t *testing.T) {
	const prompt = "  answer in short sentences\n\n"
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "create", "Helper", "--system-prompt", prompt}); code != exitOK {
		t.Fatalf("run(bot create) = %d, want 0: %s", code, stderr.String())
	}
	var created client.BotCreateParams
	if err := json.Unmarshal(fake.params[client.MethodBotCreate], &created); err != nil {
		t.Fatalf("decode the bot.create params: %v", err)
	}
	if created.SystemPrompt != prompt {
		t.Fatalf("the created prompt = %q, want %q", created.SystemPrompt, prompt)
	}
	if code := c.run([]string{"bot", "update", "bot-1", "--system-prompt", prompt}); code != exitOK {
		t.Fatalf("run(bot update) = %d, want 0: %s", code, stderr.String())
	}
	var updated client.BotUpdateParams
	if err := json.Unmarshal(fake.params[client.MethodBotUpdate], &updated); err != nil {
		t.Fatalf("decode the bot.update params: %v", err)
	}
	if updated.SystemPrompt == nil || *updated.SystemPrompt != prompt {
		t.Fatalf("the updated prompt = %v, want %q", updated.SystemPrompt, prompt)
	}
}

// TestBotCreateDisabledAsksForABotThatStaysOff pins that --disabled is sent as
// an explicit false, which the daemon tells apart from a bot it decides on.
func TestBotCreateDisabledAsksForABotThatStaysOff(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "create", "Helper", "--disabled"}); code != exitOK {
		t.Fatalf("run(bot create --disabled) = %d, want 0: %s", code, stderr.String())
	}
	var sent map[string]any
	if err := json.Unmarshal(fake.params[client.MethodBotCreate], &sent); err != nil {
		t.Fatalf("decode the bot.create params: %v", err)
	}
	enabled, ok := sent["enabled"]
	if !ok {
		t.Fatalf("create params = %v, want an enabled field", sent)
	}
	if off, isBool := enabled.(bool); !isBool || off {
		t.Fatalf("enabled = %v, want false", enabled)
	}
}

// TestBotUpdateSendsOnlyTheNamedFields pins that a field the caller leaves out
// is absent from the payload, so the daemon keeps what it stored, and that an
// empty domain clears the label instead of leaving it alone.
func TestBotUpdateSendsOnlyTheNamedFields(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "update", "bot-1", "--domain", ""}); code != exitOK {
		t.Fatalf("run(bot update) = %d, want 0: %s", code, stderr.String())
	}
	var sent map[string]any
	if err := json.Unmarshal(fake.params[client.MethodBotUpdate], &sent); err != nil {
		t.Fatalf("decode the bot.update params: %v", err)
	}
	if sent["id"] != "bot-1" {
		t.Fatalf("update params = %v, want bot-1", sent)
	}
	domain, ok := sent["domain"]
	if !ok {
		t.Fatalf("update params = %v, want the domain to clear the label", sent)
	}
	if text, isText := domain.(string); !isText || text != "" {
		t.Fatalf("domain = %v, want an empty label", domain)
	}
	for _, absent := range []string{"name", "description", "avatar", "systemPrompt", "agent", "account", "options", "enabled"} {
		if _, found := sent[absent]; found {
			t.Errorf("update params = %v, want no %s", sent, absent)
		}
	}
}

// TestBotUpdateSendsTheNamedOptionsAndToggle pins the rest of the payload one
// bot.update carries.
func TestBotUpdateSendsTheNamedOptionsAndToggle(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	code := c.run([]string{
		"bot", "update", "bot-1",
		"--name", "Garden Helper",
		"--system-prompt", "answer in short sentences",
		"--agent", "opencode",
		"--account", "acct-1",
		"--option", "model=gpt-5",
		"--enabled",
	})
	if code != exitOK {
		t.Fatalf("run(bot update) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.BotUpdateParams
	if err := json.Unmarshal(fake.params[client.MethodBotUpdate], &sent); err != nil {
		t.Fatalf("decode the bot.update params: %v", err)
	}
	if sent.ID != "bot-1" {
		t.Fatalf("update params = %+v, want bot-1", sent)
	}
	if sent.Name == nil || *sent.Name != "Garden Helper" {
		t.Fatalf("name = %v, want Garden Helper", sent.Name)
	}
	if sent.SystemPrompt == nil || *sent.SystemPrompt != "answer in short sentences" {
		t.Fatalf("systemPrompt = %v, want the prompt of the bot", sent.SystemPrompt)
	}
	if sent.Agent == nil || *sent.Agent != "opencode" || sent.Account == nil || *sent.Account != "acct-1" {
		t.Fatalf("update params = %+v, want the agent and the account of the bot", sent)
	}
	if sent.Options["model"] != "gpt-5" {
		t.Fatalf("options = %v, want the model option", sent.Options)
	}
	if sent.Enabled == nil || !*sent.Enabled {
		t.Fatalf("enabled = %v, want true", sent.Enabled)
	}
	if sent.Domain != nil {
		t.Fatalf("domain = %v, want nil so the stored label stays", *sent.Domain)
	}
}

// TestBotListSendsTheFilter pins the filter hc bot list hands to the daemon.
func TestBotListSendsTheFilter(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "list", "--kind", "native", "--domain", " garden ", "--enabled"}); code != exitOK {
		t.Fatalf("run(bot list) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.BotListParams
	if err := json.Unmarshal(fake.params[client.MethodBotList], &sent); err != nil {
		t.Fatalf("decode the bot.list params: %v", err)
	}
	if sent.Kind != client.BotKindNative || sent.Domain != "garden" {
		t.Fatalf("list params = %+v, want the native bots of the garden domain", sent)
	}
	if sent.Enabled == nil || !*sent.Enabled {
		t.Fatalf("enabled = %v, want true", sent.Enabled)
	}
}

// TestBotSendUsesTheSessionOfTheBot pins that a message goes to the session the
// bot runs, which is the session the daemon reported for it.
func TestBotSendUsesTheSessionOfTheBot(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "send", "bot-1", "hello", "there"}); code != exitOK {
		t.Fatalf("run(bot send) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.SessionSend
	if err := json.Unmarshal(fake.params[client.MethodSessionSend], &sent); err != nil {
		t.Fatalf("decode the session.send params: %v", err)
	}
	if sent.SessionID != "sess-1" {
		t.Fatalf("sessionId = %q, want the session of the bot", sent.SessionID)
	}
	if sent.Text != "hello there" {
		t.Fatalf("text = %q, want the message the caller gave", sent.Text)
	}
}

// TestBotEscalateSendsTheRequest pins the request a bot raises, with the
// answers it offers.
func TestBotEscalateSendsTheRequest(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	code := c.run([]string{
		"bot", "escalate", "bot-1",
		"--session", "sess-1",
		"--project", "proj-1",
		"--title", "run the migration",
		"--question", "may I run the migration of the garden database",
		"--context", "psql -f migrate.sql",
		"--option", "approve",
		"--option", "reject",
	})
	if code != exitOK {
		t.Fatalf("run(bot escalate) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.BotEscalateParams
	if err := json.Unmarshal(fake.params[client.MethodBotEscalate], &sent); err != nil {
		t.Fatalf("decode the bot.escalate params: %v", err)
	}
	if sent.BotID != "bot-1" || sent.SessionID != "sess-1" {
		t.Fatalf("escalate params = %+v, want the bot and its session", sent)
	}
	if sent.Title != "run the migration" || sent.Question != "may I run the migration of the garden database" {
		t.Fatalf("escalate params = %+v, want the title and the question", sent)
	}
	if sent.Context != "psql -f migrate.sql" {
		t.Fatalf("context = %q, want what the person needs to answer", sent.Context)
	}
	if sent.ProjectID != "proj-1" {
		t.Fatalf("project = %q, want the project the plan of an approval goes to", sent.ProjectID)
	}
	if len(sent.Options) != 2 || sent.Options[0] != "approve" || sent.Options[1] != "reject" {
		t.Fatalf("options = %v, want the two answers the bot offers", sent.Options)
	}
}

// TestBotDecidePassesTheDecisionOn pins that the decision reaches the daemon as
// the caller gave it, so a decision a later wave adds is not refused here.
func TestBotDecidePassesTheDecisionOn(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		decision string
		note     string
	}{
		{
			name:     "an approval with a note",
			args:     []string{"bot", "decide", "esc-1", "approve", "--note", "go ahead"},
			decision: client.BotEscalationApprove,
			note:     "go ahead",
		},
		{
			name:     "a decision a later wave adds",
			args:     []string{"bot", "decide", "esc-1", "ask-later"},
			decision: "ask-later",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			seedBotDaemon(t, fake)
			c, _, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != exitOK {
				t.Fatalf("run(%v) = %d, want 0: %s", tc.args, code, stderr.String())
			}
			var sent client.BotEscalationDecideParams
			if err := json.Unmarshal(fake.params[client.MethodBotEscalationDecide], &sent); err != nil {
				t.Fatalf("decode the bot.escalation.decide params: %v", err)
			}
			if sent.EscalationID != "esc-1" {
				t.Fatalf("escalationId = %q, want esc-1", sent.EscalationID)
			}
			if sent.Decision != tc.decision {
				t.Fatalf("decision = %q, want %q", sent.Decision, tc.decision)
			}
			if sent.Note != tc.note {
				t.Fatalf("note = %q, want %q", sent.Note, tc.note)
			}
		})
	}
}

// TestBotEscalationsSendsTheFilter pins the filter hc bot escalations hands to
// the daemon.
func TestBotEscalationsSendsTheFilter(t *testing.T) {
	fake := newFakeDaemon(t)
	seedBotDaemon(t, fake)
	c, _, stderr := newTestCLI(fake)
	if code := c.run([]string{"bot", "escalations", "--bot", "bot-1", "--status", "pending", "--limit", "5"}); code != exitOK {
		t.Fatalf("run(bot escalations) = %d, want 0: %s", code, stderr.String())
	}
	var sent client.BotEscalationListParams
	if err := json.Unmarshal(fake.params[client.MethodBotEscalationList], &sent); err != nil {
		t.Fatalf("decode the bot.escalation.list params: %v", err)
	}
	if sent.BotID != "bot-1" || sent.Status != client.BotEscalationPending || sent.Limit != 5 {
		t.Fatalf("list params = %+v, want the pending escalations of bot-1 capped at 5", sent)
	}
}

// TestHelpAdvertisesTheBotCommands pins that the command overview of hc lists
// the bot group with its subcommands, so a user reads the whole tree from
// --help.
func TestHelpAdvertisesTheBotCommands(t *testing.T) {
	want := []string{
		"bot list [--kind native|adapter] [--domain name] [--enabled|--disabled] [--json]",
		"bot get <bot-id> [--json]",
		"bot create <name>",
		"bot update <bot-id>",
		"bot delete <bot-id> --yes [--json]",
		"bot reset <bot-id> [--json]",
		"bot send <bot-id> <text>... [--json]",
		"bot escalate <bot-id>",
		"bot escalations [--bot id]",
		"bot decide <escalation-id> <decision>",
		"remove one bot and the workspace it kept; --yes confirms",
		"reopen the conversation session of one bot and keep its workspace files",
		"list the bots stored on this computer; the daemon ships none",
	}
	c, stdout, stderr := newTestCLI(newFakeDaemon(t))
	if code := c.run([]string{"help"}); code != exitOK {
		t.Fatalf("run(help) = %d, want %d; stderr: %s", code, exitOK, stderr.String())
	}
	for _, line := range want {
		if !strings.Contains(stdout.String(), line) {
			t.Errorf("help stdout = %q, want it to hold %q", stdout.String(), line)
		}
	}
	if stderr.Len() != 0 {
		t.Errorf("help stderr = %q, want nothing", stderr.String())
	}
}
