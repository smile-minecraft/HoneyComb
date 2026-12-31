package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// botRPC is one handler of the control plane with the signature the gateway
// calls, so a test reaches a handler without a socket.
type botRPC func(context.Context, json.RawMessage) (any, error)

// botInvoke calls one handler with params and answers what it returned.
func botInvoke(t *testing.T, call botRPC, params any) any {
	t.Helper()
	out, err := botCall(call, params)
	if err != nil {
		t.Fatalf("handler error = %v, want a result", err)
	}
	return out
}

// botInvokeErr calls one handler and answers the refusal it made.
func botInvokeErr(t *testing.T, call botRPC, params any) error {
	t.Helper()
	out, err := botCall(call, params)
	if err == nil {
		t.Fatalf("handler answered %#v, want a refusal", out)
	}
	return err
}

// botCall runs one handler under a bounded context.
func botCall(call botRPC, params any) (any, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	return call(ctx, raw)
}

// botTestDaemon builds a daemon over a temporary data directory and never
// starts it: the handlers of the control plane are called directly, so no
// socket of the host is needed.
func botTestDaemon(t *testing.T) (*Daemon, string) {
	t.Helper()
	dir := t.TempDir()
	daemon, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cleanupDaemon(t, daemon)
	return daemon, dir
}

// botCreate makes one native bot through bot.create and answers it.
func botCreate(t *testing.T, daemon *Daemon, params client.BotCreateParams) client.BotInfo {
	t.Helper()
	created, ok := botInvoke(t, daemon.handleBotCreate, params).(client.BotInfo)
	if !ok {
		t.Fatalf("bot.create answered %T, want a bot", created)
	}
	return created
}

// botEventTypes is every event the daemon published after a cursor.
func botEventTypes(t *testing.T, daemon *Daemon, after int64) []string {
	t.Helper()
	events, err := daemon.events.ListAfter(context.Background(), after)
	if err != nil {
		t.Fatalf("ListAfter() error = %v", err)
	}
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, event.Type)
	}
	return out
}

// botWantEvent fails when one event type is missing from the published log.
func botWantEvent(t *testing.T, types []string, want string) {
	t.Helper()
	for _, got := range types {
		if got == want {
			return
		}
	}
	t.Errorf("published events = %v, want them to carry %q", types, want)
}

// TestLocalBotLifecycleStartsEmptyAndOwnsItsWorkspace pins the zero-seeded rule
// and what bot.create makes: nothing is there before a person creates a bot, and
// one bot owns exactly one isolated workspace and one durable session of its own.
func TestLocalBotLifecycleStartsEmptyAndOwnsItsWorkspace(t *testing.T) {
	daemon, dir := botTestDaemon(t)

	// The daemon ships no bot, so a data directory nobody asked a bot in holds no
	// bot, no bot folder and no bot session.
	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Fatalf("bot.list of a fresh data directory = %d bots, want none", len(bots))
	}
	if _, err := os.Stat(filepath.Join(dir, botsDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the bot folder of a fresh data directory: %v, want it absent", err)
	}
	if sessions := daemon.sessions.List(""); len(sessions) != 0 {
		t.Fatalf("sessions of a fresh data directory = %d, want none", len(sessions))
	}

	created := botCreate(t, daemon, client.BotCreateParams{
		Name: "Gardener", Domain: "garden", Description: "watches the garden",
		SystemPrompt: "You tend the garden and answer in one paragraph.",
	})
	if created.Kind != client.BotKindNative {
		t.Errorf("Kind = %q, want %q", created.Kind, client.BotKindNative)
	}
	if created.SessionID != botSessionID(created.ID) {
		t.Fatalf("SessionID = %q, want %q", created.SessionID, botSessionID(created.ID))
	}
	if created.Status != client.BotStatusIdle {
		t.Errorf("Status = %q, want %q", created.Status, client.BotStatusIdle)
	}
	workspace := filepath.Join(dir, botsDirName, created.ID, botWorkspaceDirName)
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		t.Fatalf("stat the workspace of the bot: %v, want a folder", err)
	}

	// The session belongs to the bot alone: kind bot, the id of its bot and no
	// project of this computer.
	record, ok := daemon.sessions.Find(created.SessionID)
	if !ok {
		t.Fatalf("the session %q of the bot was not stored", created.SessionID)
	}
	if record.Session.Kind != client.SessionKindBot || record.Session.BotID != created.ID {
		t.Errorf("session kind = %q, bot = %q, want %q and %q",
			record.Session.Kind, record.Session.BotID, client.SessionKindBot, created.ID)
	}
	if !record.Session.IsBot() {
		t.Error("IsBot() = false, want true for the session of a native bot")
	}
	if record.Session.ProjectID != "" {
		t.Errorf("session project = %q, want the bot to work in no project folder", record.Session.ProjectID)
	}

	// bot.get and bot.list answer the same bot, and the shells were told.
	got := botInvoke(t, daemon.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if got.ID != created.ID || got.SessionID != created.SessionID || got.SystemPrompt != created.SystemPrompt {
		t.Errorf("bot.get = %+v, want the bot that was created", got)
	}
	listed := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo)
	if len(listed) != 1 || listed[0].ID != created.ID || listed[0].SessionID != created.SessionID {
		t.Fatalf("bot.list = %+v, want the one bot that was created", listed)
	}
	types := botEventTypes(t, daemon, 0)
	botWantEvent(t, types, client.EventBotUpdated)
	botWantEvent(t, types, eventSessionCreated)
}

// TestLocalBotAndItsSessionSurviveARestart proves the bot and its conversation
// are durable: a daemon that opens the same data directory again finds the bot
// with the same session and the transcript of that session.
func TestLocalBotAndItsSessionSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	created := botCreate(t, first, client.BotCreateParams{Name: "Gardener", SystemPrompt: "You tend the garden."})
	if _, err := first.sessions.Send(client.SessionSend{
		SessionID: created.SessionID, Role: client.SessionRoleUser, Text: "how are the tomatoes?",
	}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if err := first.Close(testContext(t)); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	second, err := New(Config{DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("New() of the same data directory error = %v", err)
	}
	cleanupDaemon(t, second)
	listed := botInvoke(t, second.handleBotList, client.BotListParams{}).([]client.BotInfo)
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("bot.list after a restart = %+v, want the bot that was created", listed)
	}
	if listed[0].SessionID != created.SessionID {
		t.Errorf("SessionID after a restart = %q, want %q", listed[0].SessionID, created.SessionID)
	}
	messages, err := second.sessions.Messages(created.SessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].Text != "how are the tomatoes?" {
		t.Fatalf("transcript after a restart = %+v, want the message of the bot", messages)
	}
}

// TestLocalBotResetClearsTheConversationAndKeepsItsWorkspace pins the boundary
// of bot.reset: the conversation starts over, and every file the bot wrote stays
// exactly where it was.
func TestLocalBotResetClearsTheConversationAndKeepsItsWorkspace(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", SystemPrompt: "You tend the garden."})
	workspace := filepath.Join(dir, botsDirName, created.ID, botWorkspaceDirName)
	kept := filepath.Join(workspace, "notes.md")
	const written = "the tomatoes are watered"
	if err := os.WriteFile(kept, []byte(written), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := daemon.sessions.Send(client.SessionSend{
		SessionID: created.SessionID, Role: client.SessionRoleUser, Text: "how are the tomatoes?",
	}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if err := daemon.sessions.update(created.SessionID, func(record *sessionRecord) {
		record.ResumeID = "resume-old"
	}); err != nil {
		t.Fatalf("update() error = %v", err)
	}

	reset, ok := botInvoke(t, daemon.handleBotReset, map[string]string{"id": created.ID}).(client.BotInfo)
	if !ok {
		t.Fatalf("bot.reset answered %T, want a bot", reset)
	}
	if reset.SessionID != created.SessionID || reset.Status != client.BotStatusIdle {
		t.Errorf("bot.reset = %+v, want the same session, idle", reset)
	}
	messages, err := daemon.sessions.Messages(created.SessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 0 {
		t.Errorf("transcript after a reset = %+v, want it empty", messages)
	}
	record, ok := daemon.sessions.Find(created.SessionID)
	if !ok {
		t.Fatalf("the session %q was removed by a reset, want it kept", created.SessionID)
	}
	if record.ResumeID != "" {
		t.Errorf("ResumeID after a reset = %q, want the old conversation forgotten", record.ResumeID)
	}
	if record.Session.Kind != client.SessionKindBot || record.Session.BotID != created.ID {
		t.Errorf("session after a reset = %+v, want the session of the same bot", record.Session)
	}
	if record.Session.MessageCount != 0 {
		t.Errorf("MessageCount after a reset = %d, want 0", record.Session.MessageCount)
	}
	got, err := os.ReadFile(kept)
	if err != nil {
		t.Fatalf("ReadFile() of the workspace after a reset: %v, want the file kept", err)
	}
	if string(got) != written {
		t.Errorf("the workspace file after a reset = %q, want %q", got, written)
	}
	botWantEvent(t, botEventTypes(t, daemon, 0), client.EventBotUpdated)
}

// TestLocalBotUpdateRebuildsTheSessionAndKeepsTheWorkspace pins the promise that
// new settings take effect with the next message: the stored session carries
// them, the old conversation is cleared and the workspace of the bot stays.
func TestLocalBotUpdateRebuildsTheSessionAndKeepsTheWorkspace(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{
		Name: "Gardener", SystemPrompt: "You tend the garden.",
		Options: map[string]string{"model": "first"},
	})
	workspace := filepath.Join(dir, botsDirName, created.ID, botWorkspaceDirName)
	kept := filepath.Join(workspace, "harvest.md")
	const written = "twelve tomatoes"
	if err := os.WriteFile(kept, []byte(written), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := daemon.sessions.Send(client.SessionSend{
		SessionID: created.SessionID, Role: client.SessionRoleUser, Text: "how are the tomatoes?",
	}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	prompt, model := "You tend the garden in one line.", "second"
	updated, ok := botInvoke(t, daemon.handleBotUpdate, client.BotUpdateParams{
		ID: created.ID, SystemPrompt: &prompt, Options: map[string]string{"model": model},
	}).(client.BotInfo)
	if !ok {
		t.Fatalf("bot.update answered %T, want a bot", updated)
	}
	if updated.SystemPrompt != prompt {
		t.Errorf("SystemPrompt = %q, want %q", updated.SystemPrompt, prompt)
	}
	record, ok := daemon.sessions.Find(created.SessionID)
	if !ok {
		t.Fatalf("the session %q was removed by an update, want it kept", created.SessionID)
	}
	if record.Session.Options["model"] != model {
		t.Errorf("session options = %v, want the model of the update", record.Session.Options)
	}
	if record.ResumeID != "" {
		t.Errorf("ResumeID after an update = %q, want the old conversation forgotten", record.ResumeID)
	}
	messages, err := daemon.sessions.Messages(created.SessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 0 {
		t.Errorf("transcript after an update of the prompt = %+v, want it empty", messages)
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != written {
		t.Fatalf("the workspace file after an update = %q (%v), want %q", got, err, written)
	}

	// A change that leaves the prompt, the agent, the account and the picks
	// alone keeps the conversation the bot already has.
	if _, err := daemon.sessions.Send(client.SessionSend{
		SessionID: created.SessionID, Role: client.SessionRoleUser, Text: "and the basil?",
	}, nil); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	description := "watches the garden"
	botInvoke(t, daemon.handleBotUpdate, client.BotUpdateParams{ID: created.ID, Description: &description})
	messages, err = daemon.sessions.Messages(created.SessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 {
		t.Errorf("transcript after an update of the description = %+v, want the conversation kept", messages)
	}
}

// TestLocalBotDeleteCleansUpItsIsolatedFolder pins what bot.delete takes away:
// the agent, the session and the whole folder of the bot, workspace included.
func TestLocalBotDeleteCleansUpItsIsolatedFolder(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", SystemPrompt: "You tend the garden."})
	workspace := filepath.Join(dir, botsDirName, created.ID, botWorkspaceDirName)
	if err := os.WriteFile(filepath.Join(workspace, "notes.md"), []byte("watered"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	botInvoke(t, daemon.handleBotDelete, map[string]string{"id": created.ID})

	if _, err := os.Stat(filepath.Join(dir, botsDirName, created.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the folder of a deleted bot: %v, want it removed with its workspace", err)
	}
	if _, ok := daemon.sessions.Find(created.SessionID); ok {
		t.Error("the session of a deleted bot is still stored, want it removed")
	}
	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Errorf("bot.list after a delete = %+v, want none", bots)
	}
	botWantEvent(t, botEventTypes(t, daemon, 0), client.EventBotDeleted)
	if err := botInvokeErr(t, daemon.handleBotGet, map[string]string{"id": created.ID}); botRPCCode(t, err) != codeNotFound {
		t.Errorf("bot.get of a deleted bot error = %v, want a not-found", err)
	}
}

// TestLocalBotCreateRefusesMoreOptionsThanTheStoreKeeps pins the bound of the
// options one bot picks: a map that would grow bots.json without limit and an
// option whose text is too long for the store are both invalid-params answers.
func TestLocalBotCreateRefusesMoreOptionsThanTheStoreKeeps(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	tooMany := make(map[string]string, maxBotOptionCount+1)
	for i := 0; i <= maxBotOptionCount; i++ {
		tooMany[fmt.Sprintf("option-%d", i)] = "value"
	}
	for name, options := range map[string]map[string]string{
		"more options than the store keeps": tooMany,
		"an option value too long":          {"model": strings.Repeat("m", maxBotTextBytes+1)},
		"an option key too long":            {strings.Repeat("k", maxBotTextBytes+1): "value"},
	} {
		err := botInvokeErr(t, daemon.handleBotCreate, client.BotCreateParams{Name: "Gardener", Options: options})
		if botRPCCode(t, err) != codeInvalidParams {
			t.Errorf("%s: error = %v, want an invalid-params answer", name, err)
		}
	}
	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Fatalf("bot.list = %+v, want no bot stored", bots)
	}
	// The biggest map the store keeps still goes in, and an update is bounded
	// the same way as a create.
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener"})
	if err := botInvokeErr(t, daemon.handleBotUpdate, client.BotUpdateParams{ID: created.ID, Options: tooMany}); botRPCCode(t, err) != codeInvalidParams {
		t.Fatalf("bot.update with too many options error = %v, want an invalid-params answer", err)
	}
	kept := botInvoke(t, daemon.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if len(kept.Options) != 0 {
		t.Fatalf("options after a refused update = %v, want them untouched", kept.Options)
	}
}

// TestLocalBotUpdateRollsBackWhenItsSessionCannotBeRetuned pins the other half of
// a bot update: when the session of the bot can not carry the new settings, the
// stored settings go back to what they were, so a shell never reads a bot whose
// settings say one thing while its session runs another.
func TestLocalBotUpdateRollsBackWhenItsSessionCannotBeRetuned(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{
		Name: "Gardener", SystemPrompt: "You tend the garden.", Options: map[string]string{"model": "first"},
	})
	// The session store can not be written any more: its file sits behind a
	// regular file where the directory should be.
	blocked := filepath.Join(dir, "blocked-sessions")
	if err := os.WriteFile(blocked, []byte("in the way"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	original := daemon.sessions.path
	daemon.sessions.path = filepath.Join(blocked, "sessions.json")
	t.Cleanup(func() { daemon.sessions.path = original })

	name, model := "Head Gardener", "second"
	err := botInvokeErr(t, daemon.handleBotUpdate, client.BotUpdateParams{
		ID: created.ID, Name: &name, Options: map[string]string{"model": model},
	})
	if botRPCCode(t, err) != codeInternalError {
		t.Fatalf("bot.update error = %v, want an internal error", err)
	}
	kept := botInvoke(t, daemon.handleBotGet, map[string]string{"id": created.ID}).(client.BotInfo)
	if kept.Name != created.Name {
		t.Errorf("Name after the refused update = %q, want %q", kept.Name, created.Name)
	}
	if kept.Options["model"] != "first" {
		t.Errorf("options after the refused update = %v, want the picks of the bot", kept.Options)
	}
	stored, err := daemon.botStore.Get(created.ID)
	if err != nil {
		t.Fatalf("botStore.Get() error = %v", err)
	}
	if stored.Name != created.Name || stored.Options["model"] != "first" {
		t.Fatalf("the store keeps %q with options %v, want %q with the first picks", stored.Name, stored.Options, created.Name)
	}
}

// TestLocalBotDeleteAnnouncesABotWhoseFolderWasLeftBehind pins the failure of a
// delete that took the bot out of the list but could not clean its folder: the
// bot is gone for every read, so the removal is announced and the escalations
// waiting for it are closed instead of keeping a bot that is not there.
func TestLocalBotDeleteAnnouncesABotWhoseFolderWasLeftBehind(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", SystemPrompt: "You tend the garden."})
	raised, ok := botInvoke(t, daemon.handleBotEscalate, client.BotEscalateParams{
		BotID: created.ID, Title: "Water the beds", Question: "May I water the beds?",
	}).(botEscalationAnswer)
	if !ok {
		t.Fatalf("bot.escalate answered %T, want an escalation", raised)
	}
	// A link in the place of the folder of the bot is one this daemon did not
	// make, so the delete can not remove it.
	botFolder := filepath.Join(dir, botsDirName, created.ID)
	elsewhere := t.TempDir()
	if err := os.RemoveAll(botFolder); err != nil {
		t.Fatalf("RemoveAll() error = %v", err)
	}
	if err := os.Symlink(elsewhere, botFolder); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	before := int64(len(botEventTypes(t, daemon, 0)))

	err := botInvokeErr(t, daemon.handleBotDelete, map[string]string{"id": created.ID})
	if botRPCCode(t, err) != codeInternalError {
		t.Fatalf("bot.delete error = %v, want an internal error about the folder", err)
	}
	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Fatalf("bot.list after a delete that left its folder = %+v, want none", bots)
	}
	if _, ok := daemon.sessions.Find(created.SessionID); ok {
		t.Error("the session of the deleted bot is still stored, want it removed")
	}
	if daemon.botEscalations.hasPending(created.ID) {
		t.Error("an escalation of the deleted bot still waits for a person, want it closed")
	}
	decision := botInvoke(t, daemon.handleBotEscalationList, client.BotEscalationListParams{BotID: created.ID}).([]botEscalationAnswer)
	if len(decision) != 1 || decision[0].Status == client.BotEscalationPending {
		t.Fatalf("bot.escalation.list = %+v, want the escalation closed", decision)
	}
	events := botEventTypes(t, daemon, 0)
	botWantEvent(t, events[before:], client.EventBotDeleted)
	botWantEvent(t, events[before:], client.EventBotEscalationDecided)
}

// TestLocalBotCreateRefusesANamelessBotAndAnUnknownAgent pins the two refusals a
// person reads as invalid-params: a bot needs a name, and a bot names an agent
// this daemon knows or none at all.
func TestLocalBotCreateRefusesANamelessBotAndAnUnknownAgent(t *testing.T) {
	daemon, dir := botTestDaemon(t)
	for name, params := range map[string]client.BotCreateParams{
		"nameless":      {SystemPrompt: "You tend the garden."},
		"unknown agent": {Name: "Gardener", Agent: "not-an-agent"},
	} {
		err := botInvokeErr(t, daemon.handleBotCreate, params)
		if botRPCCode(t, err) != codeInvalidParams {
			t.Errorf("bot.create of a %s bot error = %v, want an invalid-params", name, err)
		}
	}
	if bots := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo); len(bots) != 0 {
		t.Errorf("bot.list after refused creations = %+v, want none", bots)
	}
	if _, err := os.Stat(filepath.Join(dir, botsDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat the bot folder after refused creations: %v, want it absent", err)
	}
}

// TestLocalBotListKeepsTheAdapterBotsOfAnEarlierRelease pins the compatibility
// promise of bot.list: the bots an external adapter serves are still reported,
// beside the native ones, and the filter of the list narrows both.
func TestLocalBotListKeepsTheAdapterBotsOfAnEarlierRelease(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	gateway, err := buildBotGateway(botSettings{
		Discord: discordSettings{
			Enabled: true, Token: "token", GuildID: "guild-1",
			Channels: map[string]string{"work": "chan-work", "life": "chan-life"},
		},
	}, bot.NewAuditLog(0), nil)
	if err != nil {
		t.Fatalf("buildBotGateway() error = %v", err)
	}
	daemon.bots = gateway
	created := botCreate(t, daemon, client.BotCreateParams{Name: "Gardener", Domain: "garden"})

	all := botInvoke(t, daemon.handleBotList, client.BotListParams{}).([]client.BotInfo)
	kinds := map[string]int{}
	for _, entry := range all {
		kinds[entry.Kind]++
		if entry.Kind == client.BotKindAdapter && len(entry.Adapters) == 0 {
			t.Errorf("adapter bot %q carries no adapter, want the adapter that serves it", entry.ID)
		}
	}
	if kinds[client.BotKindNative] != 1 || kinds[client.BotKindAdapter] != 2 {
		t.Fatalf("bot.list = %+v, want the native bot beside the two adapter bots", all)
	}
	native := botInvoke(t, daemon.handleBotList, client.BotListParams{Kind: client.BotKindNative}).([]client.BotInfo)
	if len(native) != 1 || native[0].ID != created.ID {
		t.Fatalf("bot.list of the native bots = %+v, want the bot that was created", native)
	}
	work := botInvoke(t, daemon.handleBotList, client.BotListParams{Domain: "work"}).([]client.BotInfo)
	if len(work) != 1 || work[0].Kind != client.BotKindAdapter || work[0].Domain != "work" {
		t.Fatalf("bot.list of the domain %q = %+v, want the adapter bot of that domain", "work", work)
	}
}

// TestLocalBotLaunchIsIsolatedReadOnlyAndReachesTheBrokerAsABot pins the safety
// boundary of a bot session: its agent works in the isolated workspace of the
// bot, reads the system prompt of the bot, changes nothing, never gets the
// dispatch server and reaches the capability broker as protocol.RunRoleBot.
func TestLocalBotLaunchIsIsolatedReadOnlyAndReachesTheBrokerAsABot(t *testing.T) {
	ctx := testContext(t)
	daemon, dir := botTestDaemon(t)
	created := botCreate(t, daemon, client.BotCreateParams{
		Name: "Gardener", Domain: "garden", Agent: "opencode",
		SystemPrompt: "You tend the garden and ask before you act.",
	})
	stored, ok := (agentStore{d: daemon}).Session(created.SessionID)
	if !ok {
		t.Fatalf("the stored session of bot %q was not found", created.ID)
	}
	// The manager binds the agent of a session before it launches one, so the
	// launch sees the agent it resolved.
	stored.Agent = "opencode"

	launch, err := daemon.launchFor(ctx, stored)
	if err != nil {
		t.Fatalf("launchFor() error = %v", err)
	}
	workspace := filepath.Join(dir, botsDirName, created.ID, botWorkspaceDirName)
	if launch.WorkingDir != workspace {
		t.Errorf("WorkingDir = %q, want the isolated workspace %q", launch.WorkingDir, workspace)
	}
	if launch.SystemPrompt != created.SystemPrompt {
		t.Errorf("SystemPrompt = %q, want %q", launch.SystemPrompt, created.SystemPrompt)
	}
	if !launch.ReadOnly {
		t.Error("ReadOnly = false, want true for a bot session")
	}
	servers := map[string]protocol.MCPServerSpec{}
	for _, server := range launch.MCPServers {
		servers[server.Name] = server
	}
	if _, mounted := servers[dispatchServerName]; mounted {
		t.Error("a bot session was given the dispatch server, want it never mounted for a bot")
	}
	bridge, ok := servers[capServerName]
	if !ok {
		t.Fatalf("the capability bridge of a bot session is missing, want %q", capServerName)
	}
	issued, err := daemon.firewall.ValidateToken(bridge.Env[capTokenEnv])
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if issued.Role != protocol.RunRoleBot {
		t.Errorf("role = %q, want %q", issued.Role, protocol.RunRoleBot)
	}
	if issued.DomainID != "garden" {
		t.Errorf("domain = %q, want the domain of the bot %q", issued.DomainID, "garden")
	}
	if issued.Actor != botActor(created.ID) {
		t.Errorf("actor = %q, want %q", issued.Actor, botActor(created.ID))
	}
	if issued.ProjectID != "" {
		t.Errorf("project = %q, want the bot to hold no project binding", issued.ProjectID)
	}

	// A bot that names no domain passes an empty one and still reaches the
	// broker: the zero domain is the whole of this computer, not a refusal.
	plain := botCreate(t, daemon, client.BotCreateParams{Name: "Helper", Agent: "opencode"})
	plainStored, ok := (agentStore{d: daemon}).Session(plain.SessionID)
	if !ok {
		t.Fatalf("the stored session of bot %q was not found", plain.ID)
	}
	plainStored.Agent = "opencode"
	plainLaunch, err := daemon.launchFor(ctx, plainStored)
	if err != nil {
		t.Fatalf("launchFor() of a bot without a domain error = %v", err)
	}
	plainBridge, ok := botServerNamed(plainLaunch.MCPServers, capServerName)
	if !ok {
		t.Fatalf("the capability bridge of a bot without a domain is missing, want %q", capServerName)
	}
	plainIssued, err := daemon.firewall.ValidateToken(plainBridge.Env[capTokenEnv])
	if err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
	if plainIssued.Role != protocol.RunRoleBot || plainIssued.DomainID != "" {
		t.Errorf("issued = %+v, want the bot role and no domain", plainIssued)
	}
}

// botServerNamed finds one MCP server of a launch.
func botServerNamed(servers []protocol.MCPServerSpec, name string) (protocol.MCPServerSpec, bool) {
	for _, server := range servers {
		if server.Name == name {
			return server, true
		}
	}
	return protocol.MCPServerSpec{}, false
}

// TestLocalBotLifecycleStaysOnTheLocalSocket pins where the bot methods live: a
// paired device reads the bots and answers an escalation, and never creates,
// changes, resets, removes or escalates one.
func TestLocalBotLifecycleStaysOnTheLocalSocket(t *testing.T) {
	daemon, _ := botTestDaemon(t)
	for _, method := range []string{
		client.MethodBotCreate, client.MethodBotUpdate, client.MethodBotDelete,
		client.MethodBotReset, client.MethodBotEscalate,
	} {
		if !botMethodRegistered(t, daemon.local, method) {
			t.Errorf("%s is not registered on the local socket, want it there", method)
		}
		if botMethodRegistered(t, daemon.remote, method) {
			t.Errorf("%s is registered on the paired-device listener, want it local only", method)
		}
	}
	for _, method := range []string{
		client.MethodBotList, client.MethodBotGet,
		client.MethodBotEscalationList, client.MethodBotEscalationDecide,
	} {
		if !botMethodRegistered(t, daemon.local, method) {
			t.Errorf("%s is not registered on the local socket, want it there", method)
		}
		if !botMethodRegistered(t, daemon.remote, method) {
			t.Errorf("%s is not registered on the paired-device listener, want it there", method)
		}
	}
}

// botMethodRegistered reports whether one gateway server answers a method: a
// second registration of the same name is the refusal the gateway makes, so a
// probe that is refused proves the method is there. A probe that is accepted
// stays as a no-op handler of a test daemon.
func botMethodRegistered(t *testing.T, server *gateway.Server, method string) bool {
	t.Helper()
	probe := func(context.Context, json.RawMessage) (any, error) { return nil, nil }
	err := server.RegisterMethod(method, probe)
	switch {
	case err == nil:
		return false
	case strings.Contains(err.Error(), "already registered"):
		return true
	}
	t.Fatalf("RegisterMethod(%q) error = %v, want the duplicate error", method, err)
	return false
}

// botRPCCode reads the code of a refusal of the control plane.
func botRPCCode(t *testing.T, err error) int {
	t.Helper()
	var rpcErr *gateway.RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error = %v, want a refusal of the control plane", err)
	}
	return rpcErr.Code
}
