package client

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestSessionKindConstants pins the session kinds a sidebar branches on.
func TestSessionKindConstants(t *testing.T) {
	if SessionKindProject != "project" {
		t.Errorf("SessionKindProject = %q, want %q", SessionKindProject, "project")
	}
	if SessionKindBot != "bot" {
		t.Errorf("SessionKindBot = %q, want %q", SessionKindBot, "bot")
	}
}

// TestSessionEffectiveKindDefaultsToProject proves the compatibility rule of
// the new kind field: a session of a daemon that predates bots carries no kind
// and is a session of a project.
func TestSessionEffectiveKindDefaultsToProject(t *testing.T) {
	project := Session{ID: "session-1", ProjectID: "proj-a", Title: "Ship it"}
	if got := project.EffectiveKind(); got != SessionKindProject {
		t.Errorf("EffectiveKind() = %q, want %q", got, SessionKindProject)
	}
	if project.IsBot() {
		t.Error("IsBot() = true, want false for a session of a project")
	}

	bot := Session{ID: "session-2", Kind: SessionKindBot, BotID: "bot-1", Title: "Helper"}
	if got := bot.EffectiveKind(); got != SessionKindBot {
		t.Errorf("EffectiveKind() = %q, want %q", got, SessionKindBot)
	}
	if !bot.IsBot() {
		t.Error("IsBot() = false, want true for the session of a bot")
	}

	named := Session{ID: "session-3", Kind: SessionKindProject}
	if named.IsBot() || named.EffectiveKind() != SessionKindProject {
		t.Errorf("kind = %q, want an explicit project session", named.EffectiveKind())
	}
}

// TestSessionJSONCarriesKindAndBotIDOnlyWhenSet proves the wire shape: a
// session of a project never carries a bot field, and a session of a bot
// carries both under the names the daemon serves.
func TestSessionJSONCarriesKindAndBotIDOnlyWhenSet(t *testing.T) {
	project := Session{ID: "session-1", ProjectID: "proj-a", Title: "Ship it"}
	raw, err := json.Marshal(project)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{`"kind"`, `"botId"`} {
		if strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to omit %s", raw, key)
		}
	}

	createdAt := testTime
	want := Session{
		ID:        "session-2",
		ProjectID: "",
		Title:     "Helper",
		Kind:      SessionKindBot,
		BotID:     "bot-1",
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal(bot) error = %v", err)
	}
	for _, key := range []string{`"kind":"bot"`, `"botId":"bot-1"`} {
		if !strings.Contains(string(encoded), key) {
			t.Errorf("Marshal(bot) = %s, want it to carry %s", encoded, key)
		}
	}
	var got Session
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if got.Kind != SessionKindBot || got.BotID != "bot-1" || !got.IsBot() {
		t.Fatalf("round trip = %+v, want the session of the bot", got)
	}

	// A session an earlier daemon stored carries neither field and still
	// decodes into a session of a project.
	var older Session
	if err := json.Unmarshal([]byte(`{"id":"session-3","projectId":"proj-a","title":"Ship it","tier":"standard","running":false,"messageCount":2}`), &older); err != nil {
		t.Fatalf("Unmarshal(older) error = %v", err)
	}
	if older.EffectiveKind() != SessionKindProject || older.IsBot() || older.BotID != "" {
		t.Errorf("older session = %+v, want a session of a project", older)
	}
}

// newSessionClient serves session.list on a unix socket and returns the local
// client a test drives it through.
func newSessionClient(t *testing.T, result string) (*LocalClient, map[string]json.RawMessage) {
	t.Helper()
	server, seen := stubMethods(t, map[string]string{MethodSessionList: result})
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	return api, seen
}

// TestSessionListKeepsBotSessionsOutUnlessAsked proves the default of the new
// list parameter: a query written before bots existed lists the sessions of
// projects alone, and only IncludeBots asks for the sessions bots run.
func TestSessionListKeepsBotSessionsOutUnlessAsked(t *testing.T) {
	const sessions = `[{"id":"session-1","projectId":"proj-a","title":"Ship it"},` +
		`{"id":"session-2","title":"Helper","kind":"bot","botId":"bot-1"}]`
	api, seen := newSessionClient(t, sessions)
	ctx := context.Background()

	if _, err := api.SessionList(ctx); err != nil {
		t.Fatalf("SessionList() error = %v", err)
	}
	if got := strings.TrimSpace(string(seen[MethodSessionList])); got != `{}` {
		t.Errorf("session.list params = %s, want no includeBots flag", got)
	}

	if _, err := api.Sessions(ctx, "proj-a"); err != nil {
		t.Fatalf("Sessions() error = %v", err)
	}
	if got := strings.TrimSpace(string(seen[MethodSessionList])); got != `{"projectId":"proj-a"}` {
		t.Errorf("session.list params = %s, want the project alone", got)
	}

	if _, err := api.SessionListWith(ctx, SessionListParams{IncludeBots: true}); err != nil {
		t.Fatalf("SessionListWith(IncludeBots) error = %v", err)
	}
	if got := strings.TrimSpace(string(seen[MethodSessionList])); got != `{"includeBots":true}` {
		t.Errorf("session.list params = %s, want the includeBots flag", got)
	}

	// An explicit false is the default and never reaches the daemon.
	if _, err := api.SessionListWith(ctx, SessionListParams{ProjectID: "proj-a", IncludeBots: false}); err != nil {
		t.Fatalf("SessionListWith(false) error = %v", err)
	}
	if got := strings.TrimSpace(string(seen[MethodSessionList])); got != `{"projectId":"proj-a"}` {
		t.Errorf("session.list params = %s, want the project without a false flag", got)
	}

	listed, err := api.SessionListWith(ctx, SessionListParams{IncludeBots: true})
	if err != nil {
		t.Fatalf("SessionListWith() error = %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("SessionListWith() = %+v, want the project session and the bot session", listed)
	}
	if listed[0].IsBot() {
		t.Errorf("listed[0] = %+v, want a session of a project", listed[0])
	}
	if !listed[1].IsBot() || listed[1].BotID != "bot-1" {
		t.Errorf("listed[1] = %+v, want the session of the bot", listed[1])
	}
}

// TestPairedDeviceMethodsBotMatrix pins what a paired device may do with the
// bots of this computer: read them and answer the escalations they raised, and
// never create, change, delete, reset or escalate one.
func TestPairedDeviceMethodsBotMatrix(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}
	for _, method := range []string{
		MethodBotList, MethodBotGet, MethodBotEscalationList, MethodBotEscalationDecide,
	} {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() = missing %q", method)
		}
	}
	for _, method := range []string{
		MethodBotCreate, MethodBotUpdate, MethodBotDelete, MethodBotReset, MethodBotEscalate,
	} {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() = %q, want no bot method that writes", method)
		}
	}
}

// TestPairedDeviceMethodsPromptAndQuotaMatrix pins what a paired device may do
// with the prompt injection policy and the swarm concurrency quota of this
// computer: read the policy, preview the Prelude a session would receive and
// read the quota, and never write any of them.
func TestPairedDeviceMethodsPromptAndQuotaMatrix(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}
	for _, method := range []string{
		MethodPromptSettingsGet, MethodPromptPreview, MethodDispatchQuotaGet,
	} {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() = missing %q", method)
		}
	}
	for _, method := range []string{
		MethodPromptSettingsSet, MethodDispatchQuotaSet,
	} {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() = %q, want no prompt or quota method that writes", method)
		}
	}
}

// TestPairedDeviceMethodsResourceMatrix pins what a paired device may do with
// the resource budget of this computer: it reads the budget that is applied and
// what the daemon observes of the machine, and never raises or lowers the
// budget itself.
func TestPairedDeviceMethodsResourceMatrix(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		if allowed[method] {
			t.Errorf("PairedDeviceMethods() names %q twice", method)
		}
		allowed[method] = true
	}
	for _, method := range []string{
		MethodResourceBudgetGet, MethodResourceStatus,
	} {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() = missing %q", method)
		}
	}
	if allowed[MethodResourceBudgetSet] {
		t.Errorf("PairedDeviceMethods() = %q, want no resource method that writes", MethodResourceBudgetSet)
	}
}

func TestPairedDeviceMethodsIncludesGenUIDispatchAndNotificationsMarkRead(t *testing.T) {
	allowed := map[string]bool{}
	for _, method := range PairedDeviceMethods() {
		allowed[method] = true
	}
	for _, method := range []string{
		MethodGenUIDispatchAction,
		MethodNotificationsMarkRead,
	} {
		if !allowed[method] {
			t.Errorf("PairedDeviceMethods() missing %q", method)
		}
	}
}
