package studio

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// JSON-RPC error codes of the stub, for the answers the bot control plane never
// gives on its own.
const (
	botsStubInvalidParams = -32602
	botsStubInternalError = -32603
)

// botsStubReads are the reads a window makes while the settings panel opens.
// Each answers empty, so the Bots page is reached the way a window reaches it
// without a project, a session or an agent on this computer.
var botsStubReads = map[string]string{
	"credentials.status":      "{}",
	"subscriptions.list":      "[]",
	"subscriptions.models":    "[]",
	"workbee.model.get":       "{}",
	"acp.list":                "[]",
	"magpie.status":           "{}",
	"magpie.quotas":           "{}",
	"companion.status":        "{}",
	"agents.list":             "[]",
	"mcp.list":                "[]",
	"skill.list":              "[]",
	"capability.bindings.get": "{}",
	"bot.escalation.list":     "[]",
}

// botsStubDaemon is a honeycombd stand-in for the Bots page: it answers the bot
// control plane from the list this test holds in memory and speaks the real
// wire over loopback TCP. It starts no process, reads no home directory and
// writes no file, so a Bots page test stays apart from whoever runs it.
type botsStubDaemon struct {
	mu      sync.Mutex
	bots    []daemonlink.NativeBot
	methods []string
	params  map[string]json.RawMessage
	// refuse answers the bot methods the way a daemon that predates the bot
	// control plane does.
	refuse bool
	nextID int
}

// newBotsStub starts the stub and dials it. A stub that refuses answers every
// bot method with method-not-found, the way an older daemon does.
func newBotsStub(t *testing.T, refuse bool, bots ...daemonlink.NativeBot) (*botsStubDaemon, *daemonlink.Link) {
	t.Helper()
	stub := &botsStubDaemon{
		bots:   append([]daemonlink.NativeBot(nil), bots...),
		params: map[string]json.RawMessage{},
		refuse: refuse,
		nextID: len(bots) + 1,
	}
	server := httptest.NewServer(http.HandlerFunc(stub.serve))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the stub url: %v", err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("stub port: %v", err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: "127.0.0.1", Port: port}, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return stub, link
}

// serve answers one JSON-RPC request of the link.
func (d *botsStubDaemon) serve(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	d.methods = append(d.methods, request.Method)
	d.params[request.Method] = request.Params
	result, rpcErr := d.answer(request.Method, request.Params)
	d.mu.Unlock()
	payload := map[string]any{"jsonrpc": "2.0", "id": request.ID}
	if rpcErr != nil {
		payload["error"] = rpcErr
	} else {
		payload["result"] = json.RawMessage(result)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// answer builds the result of one method. The caller holds the lock.
func (d *botsStubDaemon) answer(method string, params json.RawMessage) (string, *daemonlink.RPCError) {
	missing := &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found: " + method}
	switch method {
	case daemonlink.MethodBotList:
		if d.refuse {
			return "", missing
		}
		return d.encodedBots()
	case daemonlink.MethodBotCreate:
		if d.refuse {
			return "", missing
		}
		var payload daemonlink.BotCreate
		if err := json.Unmarshal(params, &payload); err != nil {
			return "", &daemonlink.RPCError{Code: botsStubInvalidParams, Message: err.Error()}
		}
		bot := daemonlink.NativeBot{
			ID: "bot-" + strconv.Itoa(d.nextID), Kind: daemonlink.BotKindNative,
			Name: payload.Name, Description: payload.Description,
			Agent: payload.Agent, Options: payload.Options,
		}
		d.nextID++
		if payload.Enabled != nil {
			bot.Enabled = *payload.Enabled
		}
		d.bots = append(d.bots, bot)
		encoded, err := json.Marshal(bot)
		if err != nil {
			return "", &daemonlink.RPCError{Code: botsStubInternalError, Message: err.Error()}
		}
		return string(encoded), nil
	case daemonlink.MethodBotUpdate:
		if d.refuse {
			return "", missing
		}
		var payload daemonlink.BotUpdate
		if err := json.Unmarshal(params, &payload); err != nil {
			return "", &daemonlink.RPCError{Code: botsStubInvalidParams, Message: err.Error()}
		}
		for i := range d.bots {
			if d.bots[i].ID != payload.ID {
				continue
			}
			if payload.Name != nil {
				d.bots[i].Name = *payload.Name
			}
			if payload.Description != nil {
				d.bots[i].Description = *payload.Description
			}
			if payload.Agent != nil {
				d.bots[i].Agent = *payload.Agent
			}
			if payload.Enabled != nil {
				d.bots[i].Enabled = *payload.Enabled
			}
			encoded, err := json.Marshal(d.bots[i])
			if err != nil {
				return "", &daemonlink.RPCError{Code: botsStubInternalError, Message: err.Error()}
			}
			return string(encoded), nil
		}
		return "", &daemonlink.RPCError{Code: daemonlink.CodeNotFound, Message: "no bot with id " + payload.ID}
	case daemonlink.MethodBotDelete:
		if d.refuse {
			return "", missing
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &payload); err != nil {
			return "", &daemonlink.RPCError{Code: botsStubInvalidParams, Message: err.Error()}
		}
		kept := make([]daemonlink.NativeBot, 0, len(d.bots))
		removed := false
		for _, bot := range d.bots {
			if bot.ID == payload.ID {
				removed = true
				continue
			}
			kept = append(kept, bot)
		}
		if !removed {
			return "", &daemonlink.RPCError{Code: daemonlink.CodeNotFound, Message: "no bot with id " + payload.ID}
		}
		d.bots = kept
		return "{}", nil
	}
	if answer, ok := botsStubReads[method]; ok {
		return answer, nil
	}
	return "", missing
}

// encodedBots marshals the list the stub holds now. The caller holds the lock.
func (d *botsStubDaemon) encodedBots() (string, *daemonlink.RPCError) {
	// An empty list answers as an array: the link reads a null result as a
	// daemon that said nothing at all.
	bots := d.bots
	if bots == nil {
		bots = []daemonlink.NativeBot{}
	}
	encoded, err := json.Marshal(bots)
	if err != nil {
		return "", &daemonlink.RPCError{Code: botsStubInternalError, Message: err.Error()}
	}
	return string(encoded), nil
}

// asked counts the calls the stub received for one method.
func (d *botsStubDaemon) asked(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := 0
	for _, seen := range d.methods {
		if seen == method {
			count++
		}
	}
	return count
}

// sent decodes the params the stub received for one method.
func (d *botsStubDaemon) sent(t *testing.T, method string, out any) {
	t.Helper()
	d.mu.Lock()
	raw, ok := d.params[method]
	d.mu.Unlock()
	if !ok {
		t.Fatalf("the stub never received %s", method)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode the params of %s: %v", method, err)
	}
}

// stored is the list the stub holds now.
func (d *botsStubDaemon) stored() []daemonlink.NativeBot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]daemonlink.NativeBot(nil), d.bots...)
}

// botsPageModel is a Studio window on the stub with the bot list the stub
// answers. The window holds no bot of its own: everything the page lists came
// from the daemon.
func botsPageModel(t *testing.T, refuse bool, bots ...daemonlink.NativeBot) (*Model, *ui.Tester, *botsStubDaemon) {
	t.Helper()
	stub, link := newBotsStub(t, refuse, bots...)
	model, tt := newTestWindow(t)
	model.mode = ModeLive
	model.live.link = link
	return model, tt, stub
}

// openBotsPage walks the settings navigation to the Bots page, which reads the
// bots of this computer when it opens.
func openBotsPage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the Bots settings page")
}

// pressInBotsPage scrolls one control of the Bots page into view and clicks it.
func pressInBotsPage(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	reveal(t, tt, "Settings body", name)
	press(t, tt, name)
}

// typeInBotsPage scrolls to a field of the Bots page and types into it.
func typeInBotsPage(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	reveal(t, tt, "Settings body", field)
	if err := tt.Focus(field); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", field, err, tt.Texts())
	}
	tt.Type(text)
	tt.Frame()
}

// TestSettingsBotsEmptyStateOffersTheFirstBotAndShowsNoBuiltInOne proves a
// computer that holds no bot lands on the empty state: the page says so, offers
// the button that creates the first bot and lists no bot of its own, since the
// daemon ships none.
func TestSettingsBotsEmptyStateOffersTheFirstBotAndShowsNoBuiltInOne(t *testing.T) {
	model, tt, stub := botsPageModel(t, false)
	openBotsPage(t, tt)
	state := model.botsPanel()
	if !state.loaded {
		t.Fatal("the Bots page never read the bots of this computer")
	}
	if got := state.bots.Peek(); len(got) != 0 {
		t.Fatalf("bots = %+v, want none: the page invents no bot the person did not create", got)
	}
	if got := stub.asked(daemonlink.MethodBotList); got < 1 {
		t.Errorf("bot.list was asked %d times, want the list read when the page opens", got)
	}
	if !tt.HasText(botsEmptyNotice) {
		t.Errorf("the empty state is missing its notice: %q", tt.Texts())
	}
	if _, ok := tt.Find("Bots list"); ok {
		t.Error("the page drew a bot list while this computer holds no bot")
	}
	if _, ok := tt.Find("Create your first bot"); !ok {
		t.Fatalf("the empty state offers no button for the first bot: %q", tt.Texts())
	}
	// The button opens the form for a bot that does not exist yet, with the
	// name the person fills in rather than a name the page invented.
	pressInBotsPage(t, tt, "Create your first bot")
	if !state.editor.open {
		t.Fatal("the create button did not open the bot form")
	}
	if got := state.editor.editing; got != "" {
		t.Errorf("the form edits the bot %q, want a bot that does not exist yet", got)
	}
	if got := state.editor.name.Peek(); got != "" {
		t.Errorf("the form started with the name %q, want an empty name", got)
	}
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Errorf("bot.create ran %d times, want none before the person saves the form", got)
	}
}

// TestSettingsBotsListShowsTheAgentAndModelAndTurnsOneOff proves one row of the
// list names the agent and the model the bot runs, and that the switch turns
// the bot off through bot.update.
func TestSettingsBotsListShowsTheAgentAndModelAndTurnsOneOff(t *testing.T) {
	stored := daemonlink.NativeBot{
		ID: "bot-1", Kind: daemonlink.BotKindNative, Name: "Triage",
		Description: "Sorts the inbox", Agent: "codex",
		Options: map[string]string{"model": "gpt-5-codex"},
		Enabled: true, Status: daemonlink.BotStatusRunning,
	}
	model, tt, stub := botsPageModel(t, false, stored)
	openBotsPage(t, tt)
	for _, want := range []string{"Triage", "Agent codex", "Model gpt-5-codex", "Running", "Sorts the inbox"} {
		if !tt.HasText(want) {
			t.Errorf("the row of the bot is missing %q: %q", want, tt.Texts())
		}
	}
	pressInBotsPage(t, tt, "Turn the Triage bot on or off")
	var update daemonlink.BotUpdate
	stub.sent(t, daemonlink.MethodBotUpdate, &update)
	if update.ID != "bot-1" {
		t.Fatalf("bot.update named the bot %q, want %q", update.ID, "bot-1")
	}
	if update.Enabled == nil || *update.Enabled {
		t.Fatalf("bot.update enabled = %v, want the bot turned off", update.Enabled)
	}
	if got := model.botsPanel().notice.Peek(); got != "Triage is now disabled." {
		t.Errorf("notice = %q, want the bot named as disabled", got)
	}
	if got := stub.stored(); len(got) != 1 || got[0].Enabled {
		t.Fatalf("the daemon holds %+v, want the bot turned off", got)
	}
	if !tt.HasText("Disabled") {
		t.Errorf("the row still does not say the bot is off: %q", tt.Texts())
	}
}

// TestSettingsBotsEditorOpensOnOneBotAndSavesTheChange proves the edit control
// opens the form on that bot and that saving it writes the change through
// bot.update.
func TestSettingsBotsEditorOpensOnOneBotAndSavesTheChange(t *testing.T) {
	stored := daemonlink.NativeBot{
		ID: "bot-1", Kind: daemonlink.BotKindNative, Name: "Triage", Agent: "codex", Enabled: true,
	}
	model, tt, stub := botsPageModel(t, false, stored)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Edit the Triage bot")
	state := model.botsPanel()
	if !state.editor.open {
		t.Fatal("the edit control did not open the bot form")
	}
	if got := state.editor.editing; got != "bot-1" {
		t.Fatalf("the form edits the bot %q, want %q", got, "bot-1")
	}
	if got := state.editor.name.Peek(); got != "Triage" {
		t.Errorf("the name field holds %q, want %q", got, "Triage")
	}
	if got := state.editor.agent.Peek(); got != "codex" {
		t.Errorf("the agent field holds %q, want %q", got, "codex")
	}
	if !tt.HasText("Edit the bot") {
		t.Errorf("the form does not say it edits a bot: %q", tt.Texts())
	}
	typeInBotsPage(t, tt, "Bot description", "Sorts the inbox")
	pressInBotsPage(t, tt, "Save the bot")
	var update daemonlink.BotUpdate
	stub.sent(t, daemonlink.MethodBotUpdate, &update)
	if update.ID != "bot-1" {
		t.Fatalf("bot.update named the bot %q, want %q", update.ID, "bot-1")
	}
	if update.Description == nil || *update.Description != "Sorts the inbox" {
		t.Fatalf("bot.update description = %v, want the sentence typed into the form", update.Description)
	}
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Errorf("bot.create ran %d times, want none while an existing bot is edited", got)
	}
	if state.editor.open {
		t.Error("the form stayed open after the save")
	}
	if got := model.botsPanel().notice.Peek(); got != "Triage is saved." {
		t.Errorf("notice = %q, want the saved bot named", got)
	}
	if got := stub.stored(); len(got) != 1 || got[0].Description != "Sorts the inbox" {
		t.Errorf("the daemon holds %+v, want the description the person saved", got)
	}
}

// TestSettingsBotsCreateAsksForANameAndAddsTheBot proves the heading control
// creates a bot through bot.create, and that an empty name is refused before
// the daemon is asked.
func TestSettingsBotsCreateAsksForANameAndAddsTheBot(t *testing.T) {
	model, tt, stub := botsPageModel(t, false)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Create a bot")
	state := model.botsPanel()
	if !state.editor.open {
		t.Fatal("the create control did not open the bot form")
	}
	if got := state.editor.editing; got != "" {
		t.Fatalf("the form edits the bot %q, want a bot that does not exist yet", got)
	}
	pressInBotsPage(t, tt, "Save the bot")
	if got := stub.asked(daemonlink.MethodBotCreate); got != 0 {
		t.Fatalf("bot.create ran %d times, want none while the name is empty", got)
	}
	if got := state.editor.problem; got != "A bot needs a name." {
		t.Errorf("problem = %q, want the form to ask for a name", got)
	}
	if !state.editor.open {
		t.Error("the refused save closed the form and lost what was typed")
	}
	typeInBotsPage(t, tt, "Bot name", "Inbox triage")
	pressInBotsPage(t, tt, "Save the bot")
	var create daemonlink.BotCreate
	stub.sent(t, daemonlink.MethodBotCreate, &create)
	if create.Name != "Inbox triage" {
		t.Fatalf("bot.create name = %q, want %q", create.Name, "Inbox triage")
	}
	if got := stub.stored(); len(got) != 1 || got[0].Name != "Inbox triage" {
		t.Fatalf("the daemon holds %+v, want the created bot", got)
	}
	if state.editor.open {
		t.Error("the form stayed open after the bot was created")
	}
	if !tt.HasText("Inbox triage") {
		t.Errorf("the created bot is missing from the list: %q", tt.Texts())
	}
	if !tt.HasText("Inbox triage is saved.") {
		t.Errorf("the page did not say the bot was saved: %q", tt.Texts())
	}
}

// TestSettingsBotsDeleteAsksTwiceBeforeCallingBotDelete proves a deletion waits
// for the second, explicit answer: keeping the bot calls nothing, and the
// answer that deletes it says what goes with it and only then calls bot.delete.
func TestSettingsBotsDeleteAsksTwiceBeforeCallingBotDelete(t *testing.T) {
	stored := daemonlink.NativeBot{
		ID: "bot-1", Kind: daemonlink.BotKindNative, Name: "Triage", Agent: "codex", Enabled: true,
	}
	model, tt, stub := botsPageModel(t, false, stored)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Delete the Triage bot")
	if got := stub.asked(daemonlink.MethodBotDelete); got != 0 {
		t.Fatalf("bot.delete ran %d times before the second answer", got)
	}
	if _, ok := tt.Find("Delete bot confirmation"); !ok {
		t.Fatalf("no confirmation was asked before the deletion: %q", tt.Texts())
	}
	for _, want := range []string{"Delete Triage?", botsDeleteWarning} {
		if !tt.HasText(want) {
			t.Errorf("the confirmation is missing %q: %q", want, tt.Texts())
		}
	}
	// Keeping the bot drops the question and leaves the bot as it was.
	press(t, tt, "Keep the bot")
	if _, ok := tt.Find("Delete bot confirmation"); ok {
		t.Error("keeping the bot left the confirmation open")
	}
	if got := stub.asked(daemonlink.MethodBotDelete); got != 0 {
		t.Errorf("bot.delete ran %d times, want none after keeping the bot", got)
	}
	if got := stub.stored(); len(got) != 1 {
		t.Fatalf("the daemon holds %+v, want the bot kept", got)
	}
	if got := model.botsPanel().notice.Peek(); got != "" {
		t.Errorf("notice = %q, want no notice for a deletion that was called off", got)
	}
	// Asking again and answering the question removes the bot.
	pressInBotsPage(t, tt, "Delete the Triage bot")
	if _, ok := tt.Find("Delete bot confirmation"); !ok {
		t.Fatalf("the second deletion asked no confirmation: %q", tt.Texts())
	}
	press(t, tt, "Delete the bot permanently")
	if got := stub.asked(daemonlink.MethodBotDelete); got != 1 {
		t.Fatalf("bot.delete ran %d times, want once after the second answer", got)
	}
	var params struct {
		ID string `json:"id"`
	}
	stub.sent(t, daemonlink.MethodBotDelete, &params)
	if params.ID != "bot-1" {
		t.Errorf("bot.delete named the bot %q, want %q", params.ID, "bot-1")
	}
	if got := stub.stored(); len(got) != 0 {
		t.Fatalf("the daemon holds %+v, want the bot removed", got)
	}
	if _, ok := tt.Find("Delete bot confirmation"); ok {
		t.Error("the confirmation stayed open after the deletion")
	}
	if !tt.HasText(botsEmptyNotice) {
		t.Errorf("the page did not fall back to its empty state: %q", tt.Texts())
	}
	if got := model.botsPanel().notice.Peek(); got != "The bot is deleted." {
		t.Errorf("notice = %q, want the deletion reported", got)
	}
}

// TestSettingsBotsPageSaysWhenNoBackgroundServiceIsConnected proves the page
// stays usable without a daemon: it says why it cannot read the bots and offers
// no bot of its own.
func TestSettingsBotsPageSaysWhenNoBackgroundServiceIsConnected(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Bots settings page")
	if got := model.botsPanel().notice.Peek(); got != botsNoDaemonNotice {
		t.Fatalf("notice = %q, want %q", got, botsNoDaemonNotice)
	}
	if !tt.HasText(botsNoDaemonNotice) {
		t.Errorf("the page does not say the background service is missing: %q", tt.Texts())
	}
	if got := model.botsPanel().bots.Peek(); len(got) != 0 {
		t.Errorf("bots = %+v, want none without a daemon", got)
	}
	if _, ok := tt.Find("Create your first bot"); ok {
		t.Error("the page offered a bot to create while it cannot reach the daemon")
	}
}

// TestSettingsBotsPageSaysWhenTheDaemonHasNoBotControlPlane proves an older
// daemon leaves the page explaining itself instead of failing the window.
func TestSettingsBotsPageSaysWhenTheDaemonHasNoBotControlPlane(t *testing.T) {
	model, tt, _ := botsPageModel(t, true)
	openBotsPage(t, tt)
	state := model.botsPanel()
	if !state.unsupported {
		t.Fatal("the page did not report a daemon without the bot control plane")
	}
	if !tt.HasText(botsUnsupportedNotice) {
		t.Errorf("the page is missing the unsupported notice: %q", tt.Texts())
	}
	if _, ok := tt.Find("Create your first bot"); ok {
		t.Error("the page offered a bot to create while the daemon cannot store one")
	}
}
