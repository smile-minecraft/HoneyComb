package studio

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// botDaemon stands in for honeycombd over the calls a bot direct message makes:
// the bots of this computer, the session each of them runs, the transcript of
// that session, the message sent into it and the one press that resets it.
// Every other method answers method not found, which the link reads as a read
// model the daemon does not serve.
type botDaemon struct {
	mu       sync.Mutex
	bots     []daemonlink.NativeBot
	messages map[string][]daemonlink.SessionMessage
	sends    []botSend
	resets   []string
	calls    []string
}

// botSend is one session.send the stand-in daemon answered.
type botSend struct {
	SessionID string
	Text      string
}

// answer serves one JSON-RPC call of the stand-in daemon.
func (d *botDaemon) answer(method string, params map[string]any) (any, map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, method)
	switch method {
	case daemonlink.MethodHealth:
		return map[string]any{"ok": true, "status": "ok", "version": "test", "protocolVersion": "1"}, nil
	case daemonlink.MethodProjectList:
		return []daemonlink.Project{{ID: "proj", Name: "HoneyComb", RootPath: "/tmp/honeycomb"}}, nil
	case daemonlink.MethodWorkList:
		return []daemonlink.Work{}, nil
	case daemonlink.MethodSessionList:
		return []daemonlink.Session{}, nil
	case daemonlink.MethodBotList:
		return d.bots, nil
	case daemonlink.MethodSessionMessages:
		msgs := d.messages[text(params["sessionId"])]
		if msgs == nil {
			return []daemonlink.SessionMessage{}, nil
		}
		return msgs, nil
	case daemonlink.MethodSessionSend:
		message := daemonlink.SessionMessage{
			ID: "msg-sent", SessionID: text(params["sessionId"]), Role: "user",
			Author: "You", Text: text(params["text"]), CreatedAt: time.Now().UTC(),
		}
		d.sends = append(d.sends, botSend{SessionID: message.SessionID, Text: message.Text})
		d.messages[message.SessionID] = append(d.messages[message.SessionID], message)
		return message, nil
	case daemonlink.MethodBotReset:
		id := text(params["id"])
		d.resets = append(d.resets, id)
		for i := range d.bots {
			if d.bots[i].ID != id {
				continue
			}
			// Match honeycombd's bot.reset contract: keep the bot's durable
			// session ID and workspace files, and clear its conversation
			// transcript so the session restarts clean.
			delete(d.messages, d.bots[i].SessionID)
			return d.bots[i], nil
		}
		return nil, map[string]any{"code": daemonlink.CodeNotFound, "message": "bot not found"}
	default:
		return nil, nil
	}
}

// resetBots lists the bots the window may read.
func (d *botDaemon) listed() []daemonlink.NativeBot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]daemonlink.NativeBot(nil), d.bots...)
}

// called reports whether the window called one method.
func (d *botDaemon) called(method string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, call := range d.calls {
		if call == method {
			return true
		}
	}
	return false
}

// resetCalls lists the bot ids bot.reset was called with.
func (d *botDaemon) resetCalls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.resets...)
}

// sentMessages lists the messages session.send carried.
func (d *botDaemon) sentMessages() []botSend {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]botSend(nil), d.sends...)
}

// botLink dials a stand-in daemon that answers through d.
func botLink(t *testing.T, d *botDaemon) *daemonlink.Link {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		result, refusal := d.answer(request.Method, request.Params)
		switch {
		case refusal != nil:
			reply["error"] = refusal
		case result != nil:
			reply["result"] = result
		default:
			reply["error"] = map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(address.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// botSnapshot is what the stand-in daemon serves: one project, the bots the
// test seeded and the transcripts of the sessions they run.
func botSnapshot(d *botDaemon, now time.Time) daemonlink.Snapshot {
	return daemonlink.Snapshot{
		Health:   daemonlink.Health{OK: true, Status: "ok", Version: "test", ProtocolVersion: "1"},
		Projects: []daemonlink.Project{{ID: "proj", Name: "HoneyComb", RootPath: "/tmp/honeycomb", CreatedAt: now.Add(-time.Hour)}},
		Bots:     d.listed(),
	}
}

// openBotWindow mounts a live window over the stand-in daemon. The window
// follows no event stream, so the reload of a press is the only thing that
// changes what it shows.
func openBotWindow(t *testing.T, d *botDaemon) (*Model, *ui.Tester) {
	t.Helper()
	snapshot := botSnapshot(d, fixedNow())
	model, err := Open(daemontest.Context(t), Options{
		Link: botLink(t, d), Snapshot: &snapshot, Platform: app.PlatformMacOS, Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("Open live: %v", err)
	}
	t.Cleanup(model.Close)
	model.live.started = true
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// TestBotLiveNoBotsEmptyStateOffersTheFirstBot covers a computer that holds no
// bot at all: the conversation says what is missing and the stage header
// carries the press that creates the first bot, which reaches the hook a host
// wires the form to.
func TestBotLiveNoBotsEmptyStateOffersTheFirstBot(t *testing.T) {
	daemon := &botDaemon{}
	model, tt := openBotWindow(t, daemon)
	enterBotMode(t, model, tt)

	if !model.noBotOpen() || !model.noBots() {
		t.Fatalf("noBotOpen = %v, noBots = %v, want the window to hold no bot", model.noBotOpen(), model.noBots())
	}
	if !tt.HasText("No bots yet") {
		t.Fatalf("the empty bot conversation has no title of its own: %q", tt.Texts())
	}
	if !tt.HasText(model.emptyConversationText()) || !strings.Contains(model.emptyConversationText(), "Create your first bot") {
		t.Fatalf("the empty bot conversation does not ask for the first bot: %q", model.emptyConversationText())
	}
	if !tt.HasText("+ Create your first bot") {
		t.Fatalf("the empty bot state offers no press that creates the first bot: %q", tt.Texts())
	}

	opened := 0
	model.SetBotCreate(func() { opened++ })
	click(t, tt, "Create your first bot")
	if opened != 1 {
		t.Fatalf("the press reached the create hook %d times, want 1", opened)
	}

	// A window whose host wired no form says where the action lands instead of
	// doing nothing.
	model.SetBotCreate(nil)
	click(t, tt, "Create your first bot")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.status.Peek() == "Creating a bot opens in the bot editor."
	}, "the press reports the form that is not wired yet")
}

// TestBotLiveSelectedBotReadsItsOwnSession covers the bot a person picked: the
// conversation reads the transcript of the session the bot runs, never another
// one, and what the person types is written into that session instead of a
// session made for the project.
func TestBotLiveSelectedBotReadsItsOwnSession(t *testing.T) {
	daemon := &botDaemon{
		bots: []daemonlink.NativeBot{{ID: "bot-dorothy", Name: "Dorothy", Agent: "claude", SessionID: "sess-bot-dorothy", Status: "idle"}},
		messages: map[string][]daemonlink.SessionMessage{
			"sess-bot-dorothy": {{ID: "msg-1", SessionID: "sess-bot-dorothy", Role: "agent", Author: "Dorothy",
				Text: "The garden is awake", CreatedAt: fixedNow()}},
			"sess-other": {{ID: "msg-2", SessionID: "sess-other", Role: "user", Author: "You",
				Text: "A message of another session", CreatedAt: fixedNow()}},
		},
	}
	model, tt := openBotWindow(t, daemon)
	enterBotMode(t, model, tt)
	click(t, tt, "Dorothy")

	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("The garden is awake")
	}, "the transcript of the session the bot runs")
	if tt.HasText("A message of another session") {
		t.Fatal("a transcript of another session leaked into the bot conversation")
	}
	if got := model.live.session; got != "sess-bot-dorothy" {
		t.Fatalf("conversation session = %q, want the session the bot runs", got)
	}

	// The header names the agent, the read-only badge and what a Reset leaves.
	for _, want := range []string{
		"Agent: claude",
		"Read-only",
		"Restarts the conversation session only; the files in the bot workspace are kept.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the bot header misses %q: %q", want, tt.Texts())
		}
	}

	typeDraft(t, model, tt, "Water the roses")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(daemon.sentMessages()) == 1
	}, "the message reaches the daemon")
	if got := daemon.sentMessages()[0]; got.SessionID != "sess-bot-dorothy" || got.Text != "Water the roses" {
		t.Fatalf("session.send went to %q with %q, want the session the bot runs", got.SessionID, got.Text)
	}
	if daemon.called(daemonlink.MethodSessionCreate) {
		t.Fatal("a bot message opened a session of the project")
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Water the roses")
	}, "the sent message in the bot conversation")
}

// TestBotLiveBotWithoutSessionSaysSo covers a bot the daemon has not opened a
// session for yet: the words wait in the composer and the window says why,
// because a bot runs the session it was given and none is made up for it.
func TestBotLiveBotWithoutSessionSaysSo(t *testing.T) {
	daemon := &botDaemon{
		bots: []daemonlink.NativeBot{{ID: "bot-dorothy", Name: "Dorothy", Agent: "claude", Status: "idle"}},
	}
	model, tt := openBotWindow(t, daemon)
	enterBotMode(t, model, tt)
	click(t, tt, "Dorothy")
	waitUntil(t, tt, 5*time.Second, func() bool {
		bot, ok := model.selectedBot()
		return ok && bot.ID == "bot-dorothy"
	}, "the bot row is selected")

	typeDraft(t, model, tt, "Water the roses")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.status.Peek(), "holds no conversation session yet")
	}, "the window says the bot holds no session")
	if sent := daemon.sentMessages(); len(sent) != 0 {
		t.Fatalf("session.send carried %+v, want nothing sent", sent)
	}
	if daemon.called(daemonlink.MethodSessionCreate) {
		t.Fatal("a bot message opened a session of the project")
	}
	if got := model.composerDraft.Peek(); got != "Water the roses" {
		t.Fatalf("draft = %q, want the words back in the composer", got)
	}
}

// TestBotLiveResetRestartsTheSessionAndKeepsTheWorkspace covers the one press
// of the bot header: it calls bot.reset for the bot of the conversation, the
// transcript starts again, and the window says that the files the bot wrote in
// its workspace stay where they are.
func TestBotLiveResetRestartsTheSessionAndKeepsTheWorkspace(t *testing.T) {
	daemon := &botDaemon{
		bots: []daemonlink.NativeBot{{ID: "bot-dorothy", Name: "Dorothy", Agent: "claude", SessionID: "sess-bot-dorothy", Status: "idle"}},
		messages: map[string][]daemonlink.SessionMessage{
			"sess-bot-dorothy": {{ID: "msg-1", SessionID: "sess-bot-dorothy", Role: "agent", Author: "Dorothy",
				Text: "The garden is awake", CreatedAt: fixedNow()}},
		},
	}
	model, tt := openBotWindow(t, daemon)
	enterBotMode(t, model, tt)
	click(t, tt, "Dorothy")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("The garden is awake")
	}, "the transcript before the reset")

	click(t, tt, "Reset the bot conversation")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(daemon.resetCalls()) == 1
	}, "bot.reset reaches the daemon")
	if got := daemon.resetCalls()[0]; got != "bot-dorothy" {
		t.Fatalf("bot.reset was called with %q, want the bot of the conversation", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.live.session == "sess-bot-dorothy" && !tt.HasText("The garden is awake")
	}, "the conversation clears its old transcript while keeping the bot session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		bot, ok := model.selectedBot()
		return ok && bot.SessionID == "sess-bot-dorothy"
	}, "the bot keeps its durable session after the reset")
	if got := model.status.Peek(); !strings.Contains(got, "The files in the bot workspace are kept.") {
		t.Fatalf("status = %q, want the note that the files of the bot workspace stay", got)
	}
	// The transcript of the session is read again after the reset, and the
	// conversation says what the reset kept only once it has landed: until then
	// the stage shows the transcript on its way.
	waitUntil(t, tt, 5*time.Second, func() bool {
		return !model.transcriptLoading()
	}, "the transcript of the reset conversation has landed")
	if !tt.HasText(model.emptyConversationText()) {
		t.Fatalf("the reset conversation says nothing about what the reset kept: %q", tt.Texts())
	}
	if daemon.called(daemonlink.MethodBotDelete) {
		t.Fatal("a reset deleted the bot instead of restarting its session")
	}
	typeDraft(t, model, tt, "Start fresh")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(daemon.sentMessages()) == 1
	}, "a message sent after reset reaches the same bot session")
	if got := daemon.sentMessages()[0]; got.SessionID != "sess-bot-dorothy" || got.Text != "Start fresh" {
		t.Fatalf("post-reset send = %+v, want sess-bot-dorothy / Start fresh", got)
	}
}

// enterBotMode presses the rail's bot direct message toggle.
func enterBotMode(t *testing.T, model *Model, tt *ui.Tester) {
	t.Helper()
	model.clickRail(rail.KindBotDM, "")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.Shell().Rail().Mode() == rail.ModeBotDM
	}, "the window shows the bot direct messages")
}
