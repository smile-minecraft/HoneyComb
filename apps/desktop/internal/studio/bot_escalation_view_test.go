package studio

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// botEscalationFake is the bot control plane a test drives: it keeps the
// escalations the computer holds, answers bot.escalation.decide with the
// escalation as the daemon stored it and records every call it was given.
type botEscalationFake struct {
	server *httptest.Server

	// stored is the escalation the daemon holds, in the payload shape of the
	// bot control plane.
	stored map[string]any

	mu        sync.Mutex
	escalates []map[string]any
	decisions []map[string]any
	// escalateErr and decideErr answer those two methods with an RPC error.
	escalateErr string
	decideErr   string
}

// newBotEscalationFake starts the fake control plane with one escalation the
// daemon already holds.
func newBotEscalationFake(t *testing.T, escalation daemonlink.BotEscalation) *botEscalationFake {
	t.Helper()
	fake := &botEscalationFake{stored: botEscalationPayload(t, escalation)}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", fake.handleRPC)
	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

// botEscalationPayload is one escalation in the payload shape of the daemon.
func botEscalationPayload(t *testing.T, escalation daemonlink.BotEscalation) map[string]any {
	t.Helper()
	raw, err := json.Marshal(escalation)
	if err != nil {
		t.Fatalf("marshal escalation: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal escalation: %v", err)
	}
	return payload
}

// raise returns the parameters of the bot.escalate calls that reached the host.
func (f *botEscalationFake) raise() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.escalates...)
}

// decide returns the parameters of the bot.escalation.decide calls that reached
// the host.
func (f *botEscalationFake) decide() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.decisions...)
}

func (f *botEscalationFake) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	switch request.Method {
	case daemonlink.MethodBotEscalate:
		f.escalates = append(f.escalates, request.Params)
		message := f.escalateErr
		f.mu.Unlock()
		if message != "" {
			botEscalationRPCError(w, request.ID, message)
			return
		}
		payload := map[string]any{"id": "esc-raised", "status": daemonlink.BotEscalationPending}
		for _, key := range []string{"botId", "sessionId", "title", "question", "context"} {
			if value, ok := request.Params[key]; ok {
				payload[key] = value
			}
		}
		botEscalationRPCResult(w, request.ID, payload)
	case daemonlink.MethodBotEscalationDecide:
		f.decisions = append(f.decisions, request.Params)
		message := f.decideErr
		stored := map[string]any{}
		for key, value := range f.stored {
			stored[key] = value
		}
		f.mu.Unlock()
		if message != "" {
			botEscalationRPCError(w, request.ID, message)
			return
		}
		decision, _ := request.Params["decision"].(string)
		stored["decision"] = decision
		stored["status"] = daemonlink.BotEscalationApproved
		if decision == daemonlink.BotEscalationReject {
			stored["status"] = daemonlink.BotEscalationRejected
		}
		botEscalationRPCResult(w, request.ID, stored)
	default:
		f.mu.Unlock()
		botEscalationRPCErrorCode(w, request.ID, daemonlink.CodeMethodNotFound, "method not found")
	}
}

func botEscalationRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func botEscalationRPCError(w http.ResponseWriter, id json.RawMessage, message string) {
	botEscalationRPCErrorCode(w, id, -32000, message)
}

func botEscalationRPCErrorCode(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

// botEscalationModel builds a Studio model in live mode over the fake control
// plane. The model posts nothing, so every call runs through to its apply on
// the test goroutine and the test reads the result straight away.
func botEscalationModel(t *testing.T, fake *botEscalationFake) *Model {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	address := strings.TrimPrefix(fake.server.URL, "http://")
	hostName, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("split fake host address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse fake host port %q: %v", portText, err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: hostName, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	model.mode = ModeLive
	model.live = &liveState{link: link}
	return model
}

// botEscalationSnapshot is a computer with the project a plan would work in,
// the bot conversation that asks and the L2 lead conversation the approval
// woke.
func botEscalationSnapshot() daemonlink.Snapshot {
	return daemonlink.Snapshot{
		Health:   daemonlink.Health{Status: "ok", OK: true, Version: "test"},
		Projects: []daemonlink.Project{{ID: "proj-1", Name: "HoneyComb", RootPath: "/tmp/honeycomb"}},
		Sessions: []daemonlink.Session{
			{ID: "sess-bot", ProjectID: "proj-1", Title: "Scout", Tier: string(protocol.TierBot), Kind: daemonlink.SessionKindBot, BotID: "bot-1"},
			{ID: "sess-lead", ProjectID: "proj-1", Title: "HoneyComb plan", Tier: string(protocol.TierLead), Kind: daemonlink.SessionKindProject, ParentID: "sess-bot"},
		},
	}
}

// botEscalationPlanFixture is the request a bot raised: a project plan with two
// acceptance items, waiting for a person.
func botEscalationPlanFixture() app.BotEscalation {
	return app.BotEscalation{
		ID: "esc-1", BotID: "bot-1", SessionID: "sess-bot",
		Title:    "Ship the escalation card",
		Question: "Let the bot start a plan for the escalation card.",
		Context: botEscalationContext(botEscalationPlan{
			ProjectID: "proj-1", ProjectName: "HoneyComb",
			Acceptance: []string{"The card shows every acceptance item.", "Approving it opens the project session."},
		}),
		Status: app.BotEscalationPending,
	}
}

// botEscalationDaemon is the same request in the shape of the daemon.
func botEscalationDaemon() daemonlink.BotEscalation {
	fixture := botEscalationPlanFixture()
	return daemonlink.BotEscalation{
		ID: fixture.ID, BotID: fixture.BotID, SessionID: fixture.SessionID,
		Title: fixture.Title, Question: fixture.Question, Context: fixture.Context,
		Status: fixture.Status,
	}
}

// botEscalationCardWindow mounts the confirm cards the window knows.
func botEscalationCardWindow(t *testing.T, model *Model) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() { model.botEscalationCardsView() }, 520, 460)
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

// botEscalationSeed stores one escalation in the shell the window reads, as the
// daemon event that reported it does.
func botEscalationSeed(t *testing.T, model *Model, escalation app.BotEscalation) {
	t.Helper()
	if err := model.shell.ApplyBotEvent(app.BotEvent{
		Kind: app.BotEventEscalationCreated, BotID: escalation.BotID, Escalation: escalation,
	}); err != nil {
		t.Fatalf("ApplyBotEvent: %v", err)
	}
}

// TestBotEscalationCardShowsThePlanAndItsStatus covers the confirm card of a
// request that waits for a person: the project it would work in, the plan, the
// acceptance items, the status and the two answers, with no system emoji and no
// read outside the bindings.
func TestBotEscalationCardShowsThePlanAndItsStatus(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	botEscalationSeed(t, model, botEscalationPlanFixture())
	tt := botEscalationCardWindow(t, model)
	for _, want := range []string{
		"Ship the escalation card",
		"Let the bot start a plan for the escalation card.",
		"HoneyComb",
		"The card shows every acceptance item.",
		"Approving it opens the project session.",
		"Awaiting approval",
		"Approve",
		"Reject",
	} {
		if !tt.HasText(want) {
			t.Errorf("the card says nothing about %q (texts %q)", want, tt.Texts())
		}
	}
	if tt.HasText("Open project session") {
		t.Error("a plan nobody answered yet already offers the project session")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	for _, text := range tt.Texts() {
		if strings.ContainsFunc(text, assets.IsEmojiRune) {
			t.Errorf("the card draws system emoji in %q", text)
		}
	}
}

// TestBotEscalationApproveDecidesAndOpensTheProjectSession covers the approve
// answer: the card sends bot.escalation.decide, keeps what the daemon answered
// and links into the L2 project conversation the approval woke.
func TestBotEscalationApproveDecidesAndOpensTheProjectSession(t *testing.T) {
	escalation := botEscalationPlanFixture()
	fake := newBotEscalationFake(t, botEscalationDaemon())
	model := botEscalationModel(t, fake)
	if err := model.applySnapshot(botEscalationSnapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	botEscalationSeed(t, model, escalation)
	tt := botEscalationCardWindow(t, model)
	click(t, tt, "Approve")
	tt.Frame()

	decisions := fake.decide()
	if len(decisions) != 1 {
		t.Fatalf("bot.escalation.decide calls = %d, want 1", len(decisions))
	}
	if decisions[0]["escalationId"] != escalation.ID || decisions[0]["decision"] != daemonlink.BotEscalationApprove {
		t.Fatalf("bot.escalation.decide params = %v, want the plan approved", decisions[0])
	}
	if !tt.HasText("Approved") {
		t.Errorf("the card reads %q, want the approved status", tt.Texts())
	}
	if !tt.HasText("Open project session") {
		t.Errorf("the approved card offers no project session (texts %q)", tt.Texts())
	}
	if cached := model.shell.BotEscalations(); len(cached) != 1 || cached[0].Status != app.BotEscalationApproved {
		t.Fatalf("cached escalations = %+v, want the approved one", cached)
	}

	click(t, tt, "Open project session")
	tt.Frame()
	if got := model.shell.Sidebar().SelectedID(); got != "sess-lead" {
		t.Errorf("open project session selects %q, want the L2 lead conversation sess-lead", got)
	}
}

// TestBotEscalationRejectRefusesThePlan covers the refusing answer: the card
// sends the decision, shows the status the daemon answered and offers the plan
// no answer or project session again.
func TestBotEscalationRejectRefusesThePlan(t *testing.T) {
	escalation := botEscalationPlanFixture()
	fake := newBotEscalationFake(t, botEscalationDaemon())
	model := botEscalationModel(t, fake)
	if err := model.applySnapshot(botEscalationSnapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	botEscalationSeed(t, model, escalation)
	tt := botEscalationCardWindow(t, model)
	click(t, tt, "Reject")
	tt.Frame()

	decisions := fake.decide()
	if len(decisions) != 1 || decisions[0]["decision"] != daemonlink.BotEscalationReject {
		t.Fatalf("bot.escalation.decide calls = %v, want one refusal", decisions)
	}
	if !tt.HasText("Rejected") {
		t.Errorf("the card reads %q, want the rejected status", tt.Texts())
	}
	offered := map[string]bool{}
	for _, info := range tt.AccessAll() {
		offered[info.Name] = true
	}
	if offered["Approve"] || offered["Reject"] {
		t.Errorf("a refused plan still offers %v", offered)
	}
	if tt.HasText("Open project session") {
		t.Error("a refused plan offers the project session")
	}
}

// TestBotEscalationFormCreatesThePendingCard covers the manual "Escalate to
// project plan" form: a person picks the project, writes the plan and its
// acceptance, and bot.escalate records a request the card then shows.
func TestBotEscalationFormCreatesThePendingCard(t *testing.T) {
	fake := newBotEscalationFake(t, botEscalationDaemon())
	model := botEscalationModel(t, fake)
	if err := model.applySnapshot(botEscalationSnapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	model.openBotEscalationForm("bot-1", "sess-bot")
	tt := ui.NewTester(func() { model.botEscalationFormView() }, 560, 620)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("Escalate to project plan") {
		t.Fatalf("the escalate form did not open (texts %q)", tt.Texts())
	}
	form := model.botEscalationState().openForm()
	if form == nil {
		t.Fatal("the escalate form is not open")
	}
	if got := form.project.Peek(); got != "proj-1" {
		t.Fatalf("the form opens on project %q, want the project of the bot conversation", got)
	}

	if err := tt.Focus("Plan title input"); err != nil {
		t.Fatalf("Focus(Plan title input): %v", err)
	}
	tt.Type("Ship the escalation card")
	tt.Frame()
	if got := form.title.Peek(); got != "Ship the escalation card" {
		t.Fatalf("the typed plan title = %q, want the words written into the field", got)
	}
	form.goal.Set("Let the bot start a plan for the escalation card.")
	form.acceptance.Set("The card shows every acceptance item.\nApproving it opens the project session.")
	tt.Frame()
	click(t, tt, "Send to the project")
	tt.Frame()

	raised := fake.raise()
	if len(raised) != 1 {
		t.Fatalf("bot.escalate calls = %d, want 1", len(raised))
	}
	if raised[0]["botId"] != "bot-1" || raised[0]["sessionId"] != "sess-bot" {
		t.Fatalf("bot.escalate params = %v, want the bot conversation the form was opened for", raised[0])
	}
	if raised[0]["title"] != "Ship the escalation card" || raised[0]["question"] != "Let the bot start a plan for the escalation card." {
		t.Fatalf("bot.escalate params = %v, want the plan the person wrote", raised[0])
	}
	written, _ := raised[0]["context"].(string)
	plan := botEscalationPlanOf(written)
	if plan.ProjectID != "proj-1" || plan.ProjectName != "HoneyComb" {
		t.Fatalf("the plan names project %q of %q, want proj-1 of HoneyComb", plan.ProjectID, plan.ProjectName)
	}
	if len(plan.Acceptance) != 2 || plan.Acceptance[1] != "Approving it opens the project session." {
		t.Fatalf("the plan carries acceptance %v, want the two items written", plan.Acceptance)
	}
	if model.botEscalationState().openForm() != nil {
		t.Error("the form stayed open after the daemon stored the plan")
	}
	cached := model.shell.BotEscalations()
	if len(cached) != 1 || cached[0].ID != "esc-raised" || !cached[0].Pending() {
		t.Fatalf("cached escalations = %+v, want the raised plan waiting for a person", cached)
	}

	cards := botEscalationCardWindow(t, model)
	for _, want := range []string{"Ship the escalation card", "HoneyComb", "Awaiting approval", "Approve"} {
		if !cards.HasText(want) {
			t.Errorf("the raised card says nothing about %q (texts %q)", want, cards.Texts())
		}
	}
}

// TestBotEscalationFormSendsNothingWithoutAPlan covers the form that names no
// goal or no acceptance item: it says what is missing and sends no request.
func TestBotEscalationFormSendsNothingWithoutAPlan(t *testing.T) {
	fake := newBotEscalationFake(t, botEscalationDaemon())
	model := botEscalationModel(t, fake)
	if err := model.applySnapshot(botEscalationSnapshot()); err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	model.openBotEscalationForm("bot-1", "sess-bot")
	tt := ui.NewTester(func() { model.botEscalationFormView() }, 560, 620)
	t.Cleanup(tt.Close)
	tt.Frame()
	form := model.botEscalationState().openForm()
	if form == nil {
		t.Fatal("the escalate form is not open")
	}
	form.title.Set("Ship the escalation card")
	form.goal.Set("Let the bot start a plan for the escalation card.")
	tt.Frame()
	click(t, tt, "Send to the project")
	tt.Frame()

	if calls := fake.raise(); len(calls) != 0 {
		t.Fatalf("bot.escalate calls = %v, want none without an acceptance item", calls)
	}
	if !tt.HasText("Write at least one acceptance item.") {
		t.Errorf("the form reads %q, want it to name the acceptance item it misses", tt.Texts())
	}
	if model.botEscalationState().openForm() == nil {
		t.Error("the form closed although nothing was sent")
	}
}
