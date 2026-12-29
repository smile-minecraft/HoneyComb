package client

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// botContractConstants pins the wire strings of the native bot contract, so a
// rename fails here instead of on a device or in a bot screen.
func TestBotContractConstants(t *testing.T) {
	constants := []struct {
		name string
		got  string
		want string
	}{
		{"MethodBotList", MethodBotList, "bot.list"},
		{"MethodBotGet", MethodBotGet, "bot.get"},
		{"MethodBotCreate", MethodBotCreate, "bot.create"},
		{"MethodBotUpdate", MethodBotUpdate, "bot.update"},
		{"MethodBotDelete", MethodBotDelete, "bot.delete"},
		{"MethodBotReset", MethodBotReset, "bot.reset"},
		{"MethodBotEscalate", MethodBotEscalate, "bot.escalate"},
		{"MethodBotEscalationList", MethodBotEscalationList, "bot.escalation.list"},
		{"MethodBotEscalationDecide", MethodBotEscalationDecide, "bot.escalation.decide"},
		{"EventBotUpdated", EventBotUpdated, "bot.updated"},
		{"EventBotDeleted", EventBotDeleted, "bot.deleted"},
		{"EventBotEscalationCreated", EventBotEscalationCreated, "bot.escalation.created"},
		{"EventBotEscalationDecided", EventBotEscalationDecided, "bot.escalation.decided"},
	}
	seen := map[string]string{}
	for _, tc := range constants {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
		if other, dup := seen[tc.got]; dup {
			t.Errorf("%s reuses the name %q of %s", tc.name, tc.got, other)
		}
		seen[tc.got] = tc.name
	}
}

// TestBotKindsAndStatusesAreStable pins the strings a bot screen and a paired
// device branch on.
func TestBotKindsAndStatusesAreStable(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"BotKindNative", BotKindNative, "native"},
		{"BotKindAdapter", BotKindAdapter, "adapter"},
		{"BotStatusIdle", BotStatusIdle, "idle"},
		{"BotStatusRunning", BotStatusRunning, "running"},
		{"BotStatusAwaitingDecision", BotStatusAwaitingDecision, "awaiting_decision"},
		{"BotStatusFailed", BotStatusFailed, "failed"},
		{"BotEscalationPending", BotEscalationPending, "pending"},
		{"BotEscalationApproved", BotEscalationApproved, "approved"},
		{"BotEscalationRejected", BotEscalationRejected, "rejected"},
		{"BotEscalationApprove", BotEscalationApprove, "approve"},
		{"BotEscalationReject", BotEscalationReject, "reject"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// TestBotInfoCarriesNoBuiltinField fails if the bot contract ever grows a
// built-in bot field: the daemon ships no bot of its own.
func TestBotInfoCarriesNoBuiltinField(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeOf(BotInfo{}),
		reflect.TypeOf(BotCreateParams{}),
		reflect.TypeOf(BotUpdateParams{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			name := strings.ToLower(field.Name)
			tag := strings.ToLower(field.Tag.Get("json"))
			if strings.Contains(name, "builtin") || strings.Contains(tag, "builtin") {
				t.Errorf("%s.%s = %q, want no built-in bot field", typ.Name(), field.Name, tag)
			}
		}
	}
}

// TestBotInfoJSONRoundTrip proves the wire shape of a native bot: every field
// the contract names survives a round trip under the name the daemon serves.
func TestBotInfoJSONRoundTrip(t *testing.T) {
	want := BotInfo{
		ID:           "bot-gardener",
		Kind:         BotKindNative,
		Name:         "Gardener",
		Description:  "Waters the plants and answers questions about them.",
		Avatar:       "🌱",
		Domain:       "garden",
		SystemPrompt: "You look after the garden.",
		Agent:        "opencode",
		Account:      "acct-1",
		Options:      map[string]string{"model": "gpt-4o"},
		SessionID:    "session-9",
		Enabled:      true,
		Status:       BotStatusIdle,
		CreatedAt:    testTime,
		UpdatedAt:    testTime.Add(time.Hour),
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"id":`, `"kind":"native"`, `"name":"Gardener"`,
		`"description":"Waters the plants and answers questions about them."`,
		`"avatar":"🌱"`, `"domain":"garden"`,
		`"systemPrompt":"You look after the garden."`,
		`"agent":"opencode"`, `"account":"acct-1"`,
		`"options":{"model":"gpt-4o"}`, `"sessionId":"session-9"`,
		`"enabled":true`, `"status":"idle"`,
		`"createdAt":"2025-03-04T09:30:00Z"`, `"updatedAt":"2025-03-04T10:30:00Z"`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}

	var got BotInfo
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

// TestBotInfoDomainAndKindAreOptional proves the zero-default bot rule: a bot
// that names no domain and no kind is an ordinary native bot, and the wire
// carries neither field.
func TestBotInfoDomainAndKindAreOptional(t *testing.T) {
	bare := BotInfo{ID: "bot-1", Name: "Helper"}
	raw, err := json.Marshal(bare)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{`"domain"`, `"kind"`, `"adapters"`, `"online"`} {
		if strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to omit %s", raw, key)
		}
	}
	if got := bare.EffectiveKind(); got != BotKindNative {
		t.Errorf("EffectiveKind() = %q, want %q", got, BotKindNative)
	}
	if !bare.IsNative() || bare.IsAdapter() {
		t.Errorf("IsNative() = %v, IsAdapter() = %v, want a native bot", bare.IsNative(), bare.IsAdapter())
	}

	// Any domain label is accepted: the contract reserves none and requires
	// none.
	for _, domain := range []string{"work", "garden", "a label of my own"} {
		bot := BotInfo{ID: "bot-2", Name: "Helper", Domain: domain}
		encoded, err := json.Marshal(bot)
		if err != nil {
			t.Fatalf("Marshal(%q) error = %v", domain, err)
		}
		var decoded BotInfo
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatalf("Unmarshal(%q) error = %v", domain, err)
		}
		if decoded.Domain != domain {
			t.Errorf("domain round trip = %q, want %q", decoded.Domain, domain)
		}
	}
}

// TestBotInfoReadsAnAdapterBotOfAnEarlierRelease proves the compatibility rule:
// the payload an older daemon serves for an adapter bot still decodes, keeps
// its adapters and its online flag, and is read as an adapter bot.
func TestBotInfoReadsAnAdapterBotOfAnEarlierRelease(t *testing.T) {
	var bot BotInfo
	if err := json.Unmarshal([]byte(`{"id":"bot-work","domain":"work","title":"Work Bot","adapters":["discord"],"online":true}`), &bot); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if bot.ID != "bot-work" || bot.Domain != "work" || bot.Title != "Work Bot" {
		t.Errorf("adapter bot = %+v, want the id, domain and title of the daemon", bot)
	}
	if len(bot.Adapters) != 1 || bot.Adapters[0] != "discord" || !bot.Online {
		t.Errorf("adapter bot = %+v, want the discord adapter online", bot)
	}
	if got := bot.EffectiveKind(); got != BotKindAdapter {
		t.Errorf("EffectiveKind() = %q, want %q", got, BotKindAdapter)
	}
	if !bot.IsAdapter() || bot.IsNative() {
		t.Errorf("IsAdapter() = %v, IsNative() = %v, want an adapter bot", bot.IsAdapter(), bot.IsNative())
	}

	// A bot that names its kind explicitly keeps it.
	var native BotInfo
	if err := json.Unmarshal([]byte(`{"id":"bot-1","kind":"native","name":"Helper"}`), &native); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if native.EffectiveKind() != BotKindNative || !native.IsNative() {
		t.Errorf("kind = %q, want %q", native.EffectiveKind(), BotKindNative)
	}
}

// TestBotContractToleratesUnknownExtensionFields proves the forward
// compatibility rule: a daemon that adds a tool allow-list, a schedule, skills
// or custom metadata still decodes, and nothing the older client knows is
// lost.
func TestBotContractToleratesUnknownExtensionFields(t *testing.T) {
	payload := `{` +
		`"id":"bot-1","kind":"native","name":"Helper","domain":"garden",` +
		`"toolAllowList":["read","write"],` +
		`"schedule":{"cron":"0 9 * * *"},` +
		`"skills":["release-notes"],` +
		`"metadata":{"owner":"me"}` +
		`}`
	var bot BotInfo
	if err := json.Unmarshal([]byte(payload), &bot); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if bot.ID != "bot-1" || bot.Name != "Helper" || bot.Domain != "garden" || bot.Kind != BotKindNative {
		t.Fatalf("bot = %+v, want the fields this client knows", bot)
	}

	// A create or update payload that carries an extension field of a later
	// wave decodes as well, and every field of this wave keeps its value.
	var create BotCreateParams
	if err := json.Unmarshal([]byte(`{"name":"Helper","toolAllowList":["read"],"schedule":{"cron":"0 9 * * *"},"skills":["release-notes"],"metadata":{"owner":"me"}}`), &create); err != nil {
		t.Fatalf("Unmarshal(create) error = %v", err)
	}
	if create.Name != "Helper" {
		t.Errorf("create = %+v, want the name", create)
	}
	var update BotUpdateParams
	if err := json.Unmarshal([]byte(`{"id":"bot-1","name":"Renamed","toolAllowList":["read"]}`), &update); err != nil {
		t.Fatalf("Unmarshal(update) error = %v", err)
	}
	if update.ID != "bot-1" || update.Name == nil || *update.Name != "Renamed" {
		t.Errorf("update = %+v, want the id and the new name", update)
	}

	// An escalation of a later wave carries fields this client does not know
	// either.
	var escalation BotEscalation
	if err := json.Unmarshal([]byte(`{"id":"esc-1","botId":"bot-1","status":"pending","escalationPolicy":"strict"}`), &escalation); err != nil {
		t.Fatalf("Unmarshal(escalation) error = %v", err)
	}
	if escalation.ID != "esc-1" || escalation.BotID != "bot-1" || !escalation.Pending() {
		t.Errorf("escalation = %+v, want the pending escalation", escalation)
	}
}

// TestBotCreateParamsOmitEveryOptionalField proves the wire shape of
// bot.create: only the required name is sent when the user picked nothing
// else, so no field of a later wave is invented here.
func TestBotCreateParamsOmitEveryOptionalField(t *testing.T) {
	raw, err := json.Marshal(BotCreateParams{Name: "Helper"})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != `{"name":"Helper"}` {
		t.Fatalf("Marshal() = %s, want only the name", got)
	}
	for _, key := range []string{"id", "description", "avatar", "domain", "systemPrompt", "agent", "account", "options", "enabled"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("Marshal() = %s, want it to omit the optional field %q", raw, key)
		}
	}

	full := BotCreateParams{
		ID:           "bot-1",
		Name:         "Helper",
		Description:  "Answers questions.",
		Avatar:       "🌱",
		Domain:       "garden",
		SystemPrompt: "You help.",
		Agent:        "opencode",
		Account:      "acct-1",
		Options:      map[string]string{"model": "gpt-4o"},
		Enabled:      botBoolPtr(true),
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("Marshal(full) error = %v", err)
	}
	var decoded BotCreateParams
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("Unmarshal(full) error = %v", err)
	}
	if !reflect.DeepEqual(decoded, full) {
		t.Fatalf("round trip = %+v, want %+v", decoded, full)
	}
}

// TestBotUpdateParamsSeparatesUnsetFromCleared proves the update rule: a nil
// field is not sent at all and leaves what the daemon stored alone, while a
// pointer to the empty value clears it.
func TestBotUpdateParamsSeparatesUnsetFromCleared(t *testing.T) {
	raw, err := json.Marshal(BotUpdateParams{ID: "bot-1", Description: botStringPtr("")})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != `{"id":"bot-1","description":""}` {
		t.Fatalf("Marshal() = %s, want the id and the cleared description alone", got)
	}

	full := BotUpdateParams{
		ID:           "bot-1",
		Name:         botStringPtr("Renamed"),
		Description:  botStringPtr("Answers questions."),
		Avatar:       botStringPtr("🌱"),
		Domain:       botStringPtr("garden"),
		SystemPrompt: botStringPtr("You help."),
		Agent:        botStringPtr("opencode"),
		Account:      botStringPtr("acct-1"),
		Options:      map[string]string{"model": "gpt-4o"},
		Enabled:      botBoolPtr(false),
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("Marshal(full) error = %v", err)
	}
	if !strings.Contains(string(encoded), `"enabled":false`) {
		t.Errorf("Marshal(full) = %s, want it to carry the explicit false", encoded)
	}
	var decoded BotUpdateParams
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("Unmarshal(full) error = %v", err)
	}
	if !reflect.DeepEqual(decoded, full) {
		t.Fatalf("round trip = %+v, want %+v", decoded, full)
	}
}

// TestBotEscalationJSONRoundTrip proves the wire shape of an escalation and of
// the answer to it.
func TestBotEscalationJSONRoundTrip(t *testing.T) {
	decidedAt := testTime.Add(2 * time.Hour)
	want := BotEscalation{
		ID:        "esc-1",
		BotID:     "bot-1",
		SessionID: "session-9",
		Title:     "Send the mail?",
		Question:  "May I send the summary to the team?",
		Context:   "sendmail --to team@example.test",
		Options:   []string{"approve", "reject"},
		Status:    BotEscalationApproved,
		Decision:  BotEscalationApprove,
		Note:      "go ahead",
		CreatedAt: testTime,
		DecidedAt: &decidedAt,
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	for _, key := range []string{
		`"id":"esc-1"`, `"botId":"bot-1"`, `"sessionId":"session-9"`,
		`"title":"Send the mail?"`, `"question":"May I send the summary to the team?"`,
		`"context":"sendmail --to team@example.test"`,
		`"options":["approve","reject"]`, `"status":"approved"`,
		`"decision":"approve"`, `"note":"go ahead"`,
		`"createdAt":"2025-03-04T09:30:00Z"`, `"decidedAt":"2025-03-04T11:30:00Z"`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("Marshal() = %s, want it to carry %s", raw, key)
		}
	}
	var got BotEscalation
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	if got.Pending() {
		t.Error("Pending() = true, want false for an answered escalation")
	}
	if !(BotEscalation{ID: "esc-2", BotID: "bot-1"}).Pending() {
		t.Error("Pending() = false, want true for an escalation nobody answered")
	}

	decide := BotEscalationDecideParams{EscalationID: "esc-1", Decision: BotEscalationReject, Note: "not now"}
	encoded, err := json.Marshal(decide)
	if err != nil {
		t.Fatalf("Marshal(decide) error = %v", err)
	}
	for _, key := range []string{`"escalationId":"esc-1"`, `"decision":"reject"`, `"note":"not now"`} {
		if !strings.Contains(string(encoded), key) {
			t.Errorf("Marshal(decide) = %s, want it to carry %s", encoded, key)
		}
	}
}

// botBoolPtr returns a pointer to a copy of value, for the optional bot flags.
func botBoolPtr(value bool) *bool {
	v := value
	return &v
}

// botStringPtr returns a pointer to a copy of value, for the optional bot
// fields an update sets or clears.
func botStringPtr(value string) *string {
	v := value
	return &v
}

// newBotClient serves the bot methods of a test on a unix socket and returns
// the local client a test drives them through.
func newBotClient(t *testing.T, results map[string]string) (*LocalClient, map[string]json.RawMessage) {
	t.Helper()
	server, seen := stubMethods(t, results)
	path := shortSocketPath(t)
	serveOnSocket(t, server.Handler(), path)
	api, err := NewLocalClient(LocalConfig{SocketPath: path, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	t.Cleanup(func() { _ = api.Close() })
	return api, seen
}

// botStubResults is the answer every bot method of the tests serves.
func botStubResults() map[string]string {
	return map[string]string{
		MethodBotList:             `[{"id":"bot-1","kind":"native","name":"Helper","domain":"garden","enabled":true,"status":"idle"}]`,
		MethodBotGet:              `{"id":"bot-1","kind":"native","name":"Helper","domain":"garden","enabled":true,"status":"idle"}`,
		MethodBotCreate:           `{"id":"bot-1","kind":"native","name":"Helper","domain":"garden","enabled":true}`,
		MethodBotUpdate:           `{"id":"bot-1","kind":"native","name":"Renamed","domain":"garden","enabled":false}`,
		MethodBotDelete:           `{"ok":true,"id":"bot-1"}`,
		MethodBotReset:            `{"id":"bot-1","kind":"native","name":"Helper","domain":"garden","enabled":true,"status":"idle"}`,
		MethodBotEscalate:         `{"id":"esc-1","botId":"bot-1","title":"Send the mail?","status":"pending"}`,
		MethodBotEscalationList:   `[{"id":"esc-1","botId":"bot-1","title":"Send the mail?","status":"pending"}]`,
		MethodBotEscalationDecide: `{"id":"esc-1","botId":"bot-1","title":"Send the mail?","status":"approved","decision":"approve"}`,
	}
}

// TestBotClientMethodsPinTheContract pins the method each typed helper calls,
// the payload it sends and the answer it decodes.
func TestBotClientMethodsPinTheContract(t *testing.T) {
	api, seen := newBotClient(t, botStubResults())
	ctx := context.Background()

	bots, err := api.BotList(ctx, BotListParams{})
	if err != nil {
		t.Fatalf("BotList() error = %v", err)
	}
	if len(bots) != 1 || bots[0].ID != "bot-1" || bots[0].EffectiveKind() != BotKindNative {
		t.Fatalf("BotList() = %+v, want the native bot the daemon serves", bots)
	}
	if got := strings.TrimSpace(string(seen[MethodBotList])); got != `{}` {
		t.Errorf("bot.list params = %s, want an empty filter", got)
	}

	filtered, err := api.BotList(ctx, BotListParams{Domain: "garden", Kind: BotKindNative, Enabled: botBoolPtr(true)})
	if err != nil {
		t.Fatalf("BotList(filtered) error = %v", err)
	}
	if len(filtered) != 1 {
		t.Fatalf("BotList(filtered) = %+v, want the one bot", filtered)
	}
	for _, key := range []string{`"domain":"garden"`, `"kind":"native"`, `"enabled":true`} {
		if !strings.Contains(string(seen[MethodBotList]), key) {
			t.Errorf("bot.list params = %s, want it to carry %s", seen[MethodBotList], key)
		}
	}

	// The unfiltered helper of the earlier release reaches the same method.
	if _, err := api.Bots(ctx); err != nil {
		t.Fatalf("Bots() error = %v", err)
	}

	bot, err := api.BotGet(ctx, "bot-1")
	if err != nil {
		t.Fatalf("BotGet() error = %v", err)
	}
	if bot.ID != "bot-1" || bot.Name != "Helper" {
		t.Fatalf("BotGet() = %+v, want the stored bot", bot)
	}
	if !strings.Contains(string(seen[MethodBotGet]), `"id":"bot-1"`) {
		t.Errorf("bot.get params = %s, want the bot id", seen[MethodBotGet])
	}

	created, err := api.BotCreate(ctx, BotCreateParams{Name: "Helper", Domain: "garden", Enabled: botBoolPtr(true)})
	if err != nil {
		t.Fatalf("BotCreate() error = %v", err)
	}
	if created.ID != "bot-1" || created.Name != "Helper" {
		t.Fatalf("BotCreate() = %+v, want the stored bot", created)
	}
	for _, key := range []string{`"name":"Helper"`, `"domain":"garden"`, `"enabled":true`} {
		if !strings.Contains(string(seen[MethodBotCreate]), key) {
			t.Errorf("bot.create params = %s, want it to carry %s", seen[MethodBotCreate], key)
		}
	}

	updated, err := api.BotUpdate(ctx, BotUpdateParams{ID: "bot-1", Name: botStringPtr("Renamed"), Enabled: botBoolPtr(false)})
	if err != nil {
		t.Fatalf("BotUpdate() error = %v", err)
	}
	if updated.Name != "Renamed" {
		t.Fatalf("BotUpdate() = %+v, want the renamed bot", updated)
	}
	for _, key := range []string{`"id":"bot-1"`, `"name":"Renamed"`, `"enabled":false`} {
		if !strings.Contains(string(seen[MethodBotUpdate]), key) {
			t.Errorf("bot.update params = %s, want it to carry %s", seen[MethodBotUpdate], key)
		}
	}
	if strings.Contains(string(seen[MethodBotUpdate]), `"domain"`) {
		t.Errorf("bot.update params = %s, want no field the caller left unset", seen[MethodBotUpdate])
	}

	if err := api.BotDelete(ctx, "bot-1"); err != nil {
		t.Fatalf("BotDelete() error = %v", err)
	}
	if !strings.Contains(string(seen[MethodBotDelete]), `"id":"bot-1"`) {
		t.Errorf("bot.delete params = %s, want the bot id", seen[MethodBotDelete])
	}

	reset, err := api.BotReset(ctx, "bot-1")
	if err != nil {
		t.Fatalf("BotReset() error = %v", err)
	}
	if reset.ID != "bot-1" {
		t.Fatalf("BotReset() = %+v, want the reset bot", reset)
	}
	if !strings.Contains(string(seen[MethodBotReset]), `"id":"bot-1"`) {
		t.Errorf("bot.reset params = %s, want the bot id", seen[MethodBotReset])
	}

	escalation, err := api.BotEscalate(ctx, BotEscalateParams{
		BotID: "bot-1", SessionID: "session-9", Title: "Send the mail?",
		Question: "May I send the summary?", Context: "sendmail", Options: []string{"approve", "reject"},
	})
	if err != nil {
		t.Fatalf("BotEscalate() error = %v", err)
	}
	if escalation.ID != "esc-1" || escalation.BotID != "bot-1" || !escalation.Pending() {
		t.Fatalf("BotEscalate() = %+v, want the pending escalation", escalation)
	}
	for _, key := range []string{`"botId":"bot-1"`, `"sessionId":"session-9"`, `"title":"Send the mail?"`} {
		if !strings.Contains(string(seen[MethodBotEscalate]), key) {
			t.Errorf("bot.escalate params = %s, want it to carry %s", seen[MethodBotEscalate], key)
		}
	}

	list, err := api.BotEscalationList(ctx, BotEscalationListParams{BotID: "bot-1", Status: BotEscalationPending, Limit: 20})
	if err != nil {
		t.Fatalf("BotEscalationList() error = %v", err)
	}
	if len(list) != 1 || list[0].ID != "esc-1" {
		t.Fatalf("BotEscalationList() = %+v, want the one escalation", list)
	}
	for _, key := range []string{`"botId":"bot-1"`, `"status":"pending"`, `"limit":20`} {
		if !strings.Contains(string(seen[MethodBotEscalationList]), key) {
			t.Errorf("bot.escalation.list params = %s, want it to carry %s", seen[MethodBotEscalationList], key)
		}
	}

	decided, err := api.BotEscalationDecide(ctx, BotEscalationDecideParams{EscalationID: "esc-1", Decision: BotEscalationApprove, Note: "go ahead"})
	if err != nil {
		t.Fatalf("BotEscalationDecide() error = %v", err)
	}
	if decided.Status != BotEscalationApproved || decided.Decision != BotEscalationApprove {
		t.Fatalf("BotEscalationDecide() = %+v, want the approved escalation", decided)
	}
	for _, key := range []string{`"escalationId":"esc-1"`, `"decision":"approve"`, `"note":"go ahead"`} {
		if !strings.Contains(string(seen[MethodBotEscalationDecide]), key) {
			t.Errorf("bot.escalation.decide params = %s, want it to carry %s", seen[MethodBotEscalationDecide], key)
		}
	}
}

// TestBotClientMethodsRefuseAnEmptyPayload proves a call without the field the
// daemon needs never leaves the client.
func TestBotClientMethodsRefuseAnEmptyPayload(t *testing.T) {
	api, seen := newBotClient(t, botStubResults())
	ctx := context.Background()

	calls := []struct {
		name string
		call func() error
	}{
		{"BotGet", func() error { _, err := api.BotGet(ctx, "  "); return err }},
		{"BotCreate", func() error { _, err := api.BotCreate(ctx, BotCreateParams{Domain: "garden"}); return err }},
		{"BotUpdate", func() error { _, err := api.BotUpdate(ctx, BotUpdateParams{Name: botStringPtr("x")}); return err }},
		{"BotDelete", func() error { return api.BotDelete(ctx, "") }},
		{"BotReset", func() error { _, err := api.BotReset(ctx, ""); return err }},
		{"BotEscalate", func() error { _, err := api.BotEscalate(ctx, BotEscalateParams{Title: "no bot"}); return err }},
		{"BotEscalationDecide without an id", func() error {
			_, err := api.BotEscalationDecide(ctx, BotEscalationDecideParams{Decision: BotEscalationApprove})
			return err
		}},
		{"BotEscalationDecide without a decision", func() error {
			_, err := api.BotEscalationDecide(ctx, BotEscalationDecideParams{EscalationID: "esc-1"})
			return err
		}},
	}
	for _, tc := range calls {
		err := tc.call()
		if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s error = %v, want ErrInvalidConfig", tc.name, err)
		}
	}
	for _, method := range []string{
		MethodBotGet, MethodBotCreate, MethodBotUpdate, MethodBotDelete,
		MethodBotReset, MethodBotEscalate, MethodBotEscalationDecide,
	} {
		if len(seen[method]) != 0 {
			t.Errorf("%s was called with %s, want no call without the required field", method, seen[method])
		}
	}
}
