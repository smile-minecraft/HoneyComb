package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// botEditorWindow mounts a live Studio window in bot mode over the stand-in
// daemon that holds the bots the test passes, so the sidebar lists them and the
// dialog writes to them. The window follows no event stream: the reload of a
// press is the only thing that changes what it shows.
func botEditorWindow(t *testing.T, bots ...daemonlink.NativeBot) (*Model, *ui.Tester, *botsStubDaemon) {
	t.Helper()
	stub, link := newBotsStub(t, false, bots...)
	snapshot := daemonlink.Snapshot{
		Health:   daemonlink.Health{OK: true, Status: "ok", Version: "test", ProtocolVersion: "1"},
		Projects: []daemonlink.Project{{ID: "proj", Name: "HoneyComb", RootPath: "/tmp/honeycomb", CreatedAt: fixedNow().Add(-time.Hour)}},
		Bots:     stub.stored(),
	}
	model, err := Open(daemontest.Context(t), Options{
		Link: link, Snapshot: &snapshot, Platform: app.PlatformMacOS, Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("Open live: %v", err)
	}
	t.Cleanup(model.Close)
	model.live.started = true
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	enterBotMode(t, model, tt)
	return model, tt, stub
}

// botSidebarBotRows counts the rows the bot list of the sidebar draws.
func botSidebarBotRows(model *Model) int {
	return len(model.botSidebarRows(model.Shell().Sidebar().Sections()))
}

// typeInBotEditor focuses one field of the dialog and types into it.
func typeInBotEditor(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	tt.Frame()
	if err := tt.Focus(field); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", field, err, tt.Texts())
	}
	tt.Type(text)
	tt.Frame()
}

// TestBotEditorSidebarHoldsNoBuiltInBotAndOffersTheNewBotPress proves the bot
// mode of the sidebar lists only what the daemon reported: a computer that
// holds no bot shows the press that creates the first one and no bot of the
// window's own.
func TestBotEditorSidebarHoldsNoBuiltInBotAndOffersTheNewBotPress(t *testing.T) {
	model, tt, _ := botEditorWindow(t)
	if !model.botMode() {
		t.Fatal("the window is not in bot mode")
	}
	if got := botSidebarBotRows(model); got != 0 {
		t.Fatalf("the bot sidebar lists %d bots nobody created, want none", got)
	}
	if !tt.HasText(botEditorAddText) {
		t.Fatalf("the bot sidebar offers no press that creates a bot: %q", tt.Texts())
	}
	if _, ok := tt.Find(botEditorAddLabel); !ok {
		t.Fatalf("the press that creates a bot is missing: %q", tt.Texts())
	}
	if !tt.HasText(botEditorNoBotsNote) {
		t.Fatalf("the bot sidebar does not say it holds no bot: %q", tt.Texts())
	}
}

// TestBotEditorSidebarListsOneRowPerBotWithAnEditPress proves each bot the
// daemon reported has one row, and that the row carries the press that opens
// the editor of that bot.
func TestBotEditorSidebarListsOneRowPerBotWithAnEditPress(t *testing.T) {
	model, tt, _ := botEditorWindow(t,
		daemonlink.NativeBot{ID: "bot-keeper", Kind: daemonlink.BotKindNative,
			Name: "Keeper", Description: "Watches the garden", Enabled: true},
		daemonlink.NativeBot{ID: "bot-scout", Kind: daemonlink.BotKindNative,
			Name: "Scout", Description: "Reads the logs", Enabled: true},
	)
	if got := botSidebarBotRows(model); got != 2 {
		t.Fatalf("the bot sidebar lists %d bots, want the two the daemon reported", got)
	}
	for _, name := range []string{"Keeper", "Scout"} {
		if !tt.HasText(name) {
			t.Fatalf("the bot sidebar misses the row of %s: %q", name, tt.Texts())
		}
		if _, ok := tt.Find("Edit the " + name + " bot"); !ok {
			t.Fatalf("the row of %s offers no press that edits it: %q", name, tt.Texts())
		}
	}
	if tt.HasText(botEditorNoBotsNote) {
		t.Fatal("the bot sidebar says it holds no bot while the daemon reported two")
	}
}

// TestBotEditorCreateAsksForANameThenCreatesTheBot proves the dialog of a new
// bot refuses to reach the daemon without a name, then carries the name, the
// system prompt, the domain label, the agent and the enabled state to
// bot.create, and that the sidebar lists the bot the daemon answered with.
func TestBotEditorCreateAsksForANameThenCreatesTheBot(t *testing.T) {
	_, tt, stub := botEditorWindow(t)
	press(t, tt, botEditorAddLabel)
	if _, ok := tt.Find(botEditorDialogLabel); !ok {
		t.Fatalf("the press opened no bot editor: %q", tt.Texts())
	}

	press(t, tt, botEditorSaveLabel)
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Fatalf("bot.create was called %d times without a name, want none", got)
	}
	if !tt.HasText("A bot needs a name.") {
		t.Fatalf("the dialog does not say a bot needs a name: %q", tt.Texts())
	}

	typeInBotEditor(t, tt, "Bot name", "Keeper")
	typeInBotEditor(t, tt, "Bot system prompt", "You watch the garden.")
	tt.Key(0, ui.KeyEnter)
	tt.Type("Report changes.")
	tt.Frame()
	typeInBotEditor(t, tt, "Bot domain", "garden")
	typeInBotEditor(t, tt, "Bot agent", "claude")
	press(t, tt, botEditorSaveLabel)

	var create daemonlink.BotCreate
	stub.sent(t, daemonlink.MethodBotCreate, &create)
	if create.Name != "Keeper" {
		t.Fatalf("bot.create name = %q, want Keeper", create.Name)
	}
	if create.SystemPrompt != "You watch the garden.\nReport changes." {
		t.Fatalf("bot.create system prompt = %q, want the prompt the person typed", create.SystemPrompt)
	}
	if create.Domain != "garden" {
		t.Fatalf("bot.create domain = %q, want the domain label the person typed", create.Domain)
	}
	if create.Agent != "claude" {
		t.Fatalf("bot.create agent = %q, want claude", create.Agent)
	}
	if create.Enabled == nil || !*create.Enabled {
		t.Fatalf("bot.create enabled = %v, want a bot that answers", create.Enabled)
	}
	if _, ok := tt.Find(botEditorDialogLabel); ok {
		t.Fatal("the bot editor stayed open after the bot was created")
	}
	if !tt.HasText("Keeper") {
		t.Fatalf("the sidebar does not list the bot that was created: %q", tt.Texts())
	}
}

// TestBotEditorBindsTheAgentAndModelChoicesAndTheEnabledState proves the dialog
// offers the agents and the models the registry reported, so a bot is bound to
// them by a press, and that the enabled state on screen reaches bot.create.
func TestBotEditorBindsTheAgentAndModelChoicesAndTheEnabledState(t *testing.T) {
	model, tt, stub := botEditorWindow(t)
	model.registry.agents.Set([]daemonlink.ACPAgent{
		{ID: "claude", DisplayName: "Claude Code", Installed: true},
		{ID: "amp", DisplayName: "Amp"},
	})
	model.setAccounts(daemonlink.AccountList{Agents: []daemonlink.AccountAgent{
		{ID: "claude", DisplayName: "Claude Code", Accounts: []daemonlink.Account{{ID: "claude-work", Name: "Work"}}},
		{ID: "amp", DisplayName: "Amp", Accounts: []daemonlink.Account{{ID: "amp-personal", Name: "Personal"}}},
	}})
	press(t, tt, botEditorAddLabel)
	typeInBotEditor(t, tt, "Bot name", "Keeper")
	press(t, tt, "Claude Code")
	if agent, ok := tt.AccessNamed("Amp"); !ok || !agent.Disabled {
		t.Fatalf("uninstalled agent must be disabled: %+v, found %v", agent, ok)
	}
	if tt.HasText("Personal") {
		t.Fatal("account suggestions include a different agent")
	}
	press(t, tt, "Work")
	model.registry.models.Set([]daemonlink.SubscriptionModel{
		{ID: "sonnet", DisplayName: "Sonnet"},
	})
	tt.Frame()
	fields, ok := tt.Find(botEditorFieldsLabel)
	if !ok {
		t.Fatal("Bot editor has no scrollable form")
	}
	tt.Scroll(fields.Center(), 0, 340)
	tt.Frame()
	press(t, tt, "Sonnet")
	if got := model.botEditorState().agent.Peek(); got != "claude" {
		t.Fatalf("the agent of the dialog = %q, want the one the choice bound", got)
	}
	if got := model.botEditorState().model.Peek(); got != "sonnet" {
		t.Fatalf("the model of the dialog = %q, want the one the choice bound", got)
	}
	press(t, tt, "Bot enabled")
	press(t, tt, botEditorSaveLabel)

	var create daemonlink.BotCreate
	stub.sent(t, daemonlink.MethodBotCreate, &create)
	if create.Agent != "claude" {
		t.Fatalf("bot.create agent = %q, want claude", create.Agent)
	}
	if create.Account != "claude-work" {
		t.Fatalf("bot.create account = %q, want the chosen account", create.Account)
	}
	if got := create.Options["model"]; got != "sonnet" {
		t.Fatalf("bot.create model = %q, want sonnet", got)
	}
	if create.Enabled == nil || *create.Enabled {
		t.Fatalf("bot.create enabled = %v, want the bot turned off", create.Enabled)
	}
}

// TestBotEditorEditSavesTheChangeAndSaysTheSessionRebuilds proves the dialog
// of a stored bot fills from what the daemon reported, says that saving a
// change to the system prompt rebuilds the conversation session, and carries
// the change to bot.update.
func TestBotEditorEditSavesTheChangeAndSaysTheSessionRebuilds(t *testing.T) {
	model, tt, stub := botEditorWindow(t, daemonlink.NativeBot{
		ID: "bot-keeper", Kind: daemonlink.BotKindNative, Name: "Keeper",
		SystemPrompt: "You watch the garden.", Agent: "claude",
		Options: map[string]string{"model": "sonnet"}, Enabled: true,
	})
	press(t, tt, "Edit the Keeper bot")
	if _, ok := tt.Find(botEditorDialogLabel); !ok {
		t.Fatalf("the edit press opened no bot editor: %q", tt.Texts())
	}
	form := model.botEditorState()
	if got := form.prompt.Peek(); got != "You watch the garden." {
		t.Fatalf("the dialog holds the system prompt %q, want the one the daemon stored", got)
	}
	if got := form.agent.Peek(); got != "claude" {
		t.Fatalf("the dialog holds the agent %q, want claude", got)
	}
	if got := form.model.Peek(); got != "sonnet" {
		t.Fatalf("the dialog holds the model %q, want sonnet", got)
	}
	if !tt.HasText(botEditorRebuildNote) {
		t.Fatalf("the dialog does not say what saving rebuilds: %q", tt.Texts())
	}
	if tt.HasText(botEditorRebuildNow) {
		t.Fatal("the dialog says the session rebuilds before anything changed")
	}

	typeInBotEditor(t, tt, "Bot system prompt", " and the roses.")
	if !tt.HasText(botEditorRebuildNow) {
		t.Fatalf("the dialog does not say the session rebuilds once the prompt changed: %q", tt.Texts())
	}
	want := form.prompt.Peek()
	if !strings.Contains(want, "and the roses.") {
		t.Fatalf("the prompt of the dialog is %q, want the text the person typed", want)
	}

	press(t, tt, botEditorSaveLabel)
	var update daemonlink.BotUpdate
	stub.sent(t, daemonlink.MethodBotUpdate, &update)
	if update.ID != "bot-keeper" {
		t.Fatalf("bot.update id = %q, want bot-keeper", update.ID)
	}
	if update.SystemPrompt == nil || *update.SystemPrompt != want {
		t.Fatalf("bot.update system prompt = %v, want %q", update.SystemPrompt, want)
	}
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Fatalf("bot.create was called %d times while editing a stored bot, want none", got)
	}
	if _, ok := tt.Find(botEditorDialogLabel); ok {
		t.Fatal("the bot editor stayed open after the bot was saved")
	}
}

// TestBotEditorDeleteAsksTwiceBeforeCallingBotDelete proves the delete of a bot
// waits for the second, explicit answer: the confirmation names what a deletion
// takes with it, keeping the bot calls nothing, and only the confirmation
// reaches bot.delete.
func TestBotEditorDeleteAsksTwiceBeforeCallingBotDelete(t *testing.T) {
	model, tt, stub := botEditorWindow(t, daemonlink.NativeBot{
		ID: "bot-keeper", Kind: daemonlink.BotKindNative, Name: "Keeper", Enabled: true,
	})
	press(t, tt, "Edit the Keeper bot")
	press(t, tt, botEditorDeleteTrigger)

	want := botEditorDeleteWarning
	for _, part := range []string{"permanent", "conversation session stops", "isolated workspace directory"} {
		if !strings.Contains(want, part) {
			t.Fatalf("the warning of the confirmation misses %q: %q", part, want)
		}
	}
	if got := stub.asked(daemonlink.MethodBotDelete); got != 0 {
		t.Fatalf("bot.delete was called %d times before the confirmation was answered, want none", got)
	}
	if !tt.HasText(want) {
		t.Fatalf("the confirmation does not say what a deletion takes with it: %q", tt.Texts())
	}

	// The first answer keeps the bot: the confirmation goes, the editor stays
	// and the daemon was never asked to delete anything.
	press(t, tt, botEditorKeepLabel)
	if tt.HasText(want) {
		t.Fatalf("the confirmation stayed open after it was answered: %q", tt.Texts())
	}
	if got := stub.asked(daemonlink.MethodBotDelete); got != 0 {
		t.Fatalf("bot.delete was called %d times after the bot was kept, want none", got)
	}
	if _, ok := tt.Find(botEditorDialogLabel); !ok {
		t.Fatalf("keeping the bot closed the editor of the bot: %q", tt.Texts())
	}
	if got := len(stub.stored()); got != 1 {
		t.Fatalf("the stub holds %d bots after the bot was kept, want 1", got)
	}

	press(t, tt, botEditorDeleteTrigger)
	press(t, tt, botEditorConfirmDelete)
	if got := stub.asked(daemonlink.MethodBotDelete); got != 1 {
		t.Fatalf("bot.delete was called %d times, want the one the confirmation allowed", got)
	}
	if got := len(stub.stored()); got != 0 {
		t.Fatalf("the stub still holds %d bots after the deletion, want none", got)
	}
	if _, ok := tt.Find(botEditorDialogLabel); ok {
		t.Fatal("the bot editor stayed open after the bot was deleted")
	}
	if got := botSidebarBotRows(model); got != 0 {
		t.Fatalf("the bot sidebar still lists %d bots after the deletion, want none", got)
	}
}

// TestBotEditorCancelLeavesTheBotAsItWas proves the dialog of a bot holds the
// daemon's bot as it was: the cancel press closes the dialog and the change
// typed into it never leaves the window.
func TestBotEditorCancelLeavesTheBotAsItWas(t *testing.T) {
	_, tt, stub := botEditorWindow(t, daemonlink.NativeBot{
		ID: "bot-keeper", Kind: daemonlink.BotKindNative, Name: "Keeper", Enabled: true,
	})
	press(t, tt, "Edit the Keeper bot")
	typeInBotEditor(t, tt, "Bot name", " of the roses")
	press(t, tt, botEditorCancelLabel)

	if _, ok := tt.Find(botEditorDialogLabel); ok {
		t.Fatal("the cancel press left the bot editor open")
	}
	if got := stub.asked(daemonlink.MethodBotUpdate); got != 0 {
		t.Fatalf("bot.update was called %d times after the dialog was cancelled, want none", got)
	}
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Fatalf("bot.create was called %d times after the dialog was cancelled, want none", got)
	}
	if stored := stub.stored(); len(stored) != 1 || stored[0].Name != "Keeper" {
		t.Fatalf("the bots of the daemon changed after a cancelled edit: %v", stored)
	}
}

// TestBotEditorEditPreservesNonModelOptionsAndClearsModel proves editing a bot
// leaves unrelated options untouched when model is unchanged, preserves other
// keys when clearing the model, and sends an explicit empty map when clearing
// the last option.
func TestBotEditorEditPreservesNonModelOptionsAndClearsModel(t *testing.T) {
	model, tt, stub := botEditorWindow(t, daemonlink.NativeBot{
		ID:      "bot-opts",
		Kind:    daemonlink.BotKindNative,
		Name:    "Keeper",
		Agent:   "claude",
		Options: map[string]string{"model": "sonnet", "thought_level": "high"},
		Enabled: true,
	})

	// 1. Renaming without touching model leaves Options nil so daemon keeps everything.
	press(t, tt, "Edit the Keeper bot")
	typeInBotEditor(t, tt, "Bot name", " Two")
	press(t, tt, botEditorSaveLabel)
	var untouched daemonlink.BotUpdate
	stub.sent(t, daemonlink.MethodBotUpdate, &untouched)
	if untouched.Options != nil {
		t.Fatalf("bot.update options = %#v when model did not change, want nil", untouched.Options)
	}

	// 2. Clearing model when another option exists keeps thought_level and drops model.
	press(t, tt, "Edit the Keeper Two bot")
	model.botEditorState().model.Set("")
	tt.Frame()
	if !tt.HasText(botEditorRebuildNow) {
		t.Fatalf("clearing model did not trigger rebuild notice: %q", tt.Texts())
	}
	press(t, tt, botEditorSaveLabel)
	var preserved daemonlink.BotUpdate
	stub.sent(t, daemonlink.MethodBotUpdate, &preserved)
	if preserved.Options == nil || preserved.Options["thought_level"] != "high" {
		t.Fatalf("bot.update options = %#v, want thought_level preserved", preserved.Options)
	}
	if _, hasModel := preserved.Options["model"]; hasModel {
		t.Fatalf("bot.update options = %#v, want model removed", preserved.Options)
	}

	// 3. Clearing the sole model option sends a non-nil empty map (wire: "options":{}).
	model2, tt2, stub2 := botEditorWindow(t, daemonlink.NativeBot{
		ID:      "bot-solo-model",
		Kind:    daemonlink.BotKindNative,
		Name:    "Solo",
		Agent:   "claude",
		Options: map[string]string{"model": "sonnet"},
		Enabled: true,
	})
	press(t, tt2, "Edit the Solo bot")
	model2.botEditorState().model.Set("")
	tt2.Frame()
	press(t, tt2, botEditorSaveLabel)
	var cleared daemonlink.BotUpdate
	stub2.sent(t, daemonlink.MethodBotUpdate, &cleared)
	if cleared.Options == nil || len(cleared.Options) != 0 {
		t.Fatalf("bot.update options = %#v, want non-nil empty map to clear stored model", cleared.Options)
	}
}
