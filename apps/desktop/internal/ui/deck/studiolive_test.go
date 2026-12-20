package deck_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// deckFakeHost is the smallest honeycombd stand-in the live deck tests drive:
// it answers the read models a window loads and records the GenUI calls the
// deck sends, so a test can tell a live window from a demo one from the host
// side instead of from the window alone.
type deckFakeHost struct {
	server *httptest.Server

	mu       sync.Mutex
	closed   []string
	actions  []protocol.UIActionEvent
	requests int
}

func newDeckFakeHost(t *testing.T) *deckFakeHost {
	t.Helper()
	host := &deckFakeHost{}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", host.handleRPC)
	host.server = httptest.NewServer(mux)
	t.Cleanup(host.server.Close)
	return host
}

func (h *deckFakeHost) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.requests++
	h.mu.Unlock()
	switch request.Method {
	case daemonlink.MethodHealth:
		deckWriteRPCResult(w, request.ID, map[string]any{
			"status": "ok", "ok": true, "protocolVersion": "1", "version": "test-host",
		})
	case daemonlink.MethodWorkList:
		deckWriteRPCResult(w, request.ID, []any{})
	case daemonlink.MethodListEvents:
		deckWriteRPCResult(w, request.ID, []any{})
	case protocol.GenUIMethodCloseSurface:
		var req protocol.GenUICloseSurfaceRequest
		if err := json.Unmarshal(request.Params, &req); err != nil {
			deckWriteRPCError(w, request.ID, "invalid closeSurface request")
			return
		}
		h.mu.Lock()
		h.closed = append(h.closed, req.ArtifactID)
		h.mu.Unlock()
		deckWriteRPCResult(w, request.ID, map[string]any{"closed": true})
	case protocol.GenUIMethodDispatchAction:
		var event protocol.UIActionEvent
		if err := json.Unmarshal(request.Params, &event); err != nil {
			deckWriteRPCError(w, request.ID, "invalid dispatchAction event")
			return
		}
		h.mu.Lock()
		h.actions = append(h.actions, event)
		h.mu.Unlock()
		deckWriteRPCResult(w, request.ID, map[string]any{
			"requestId": event.RequestID, "status": string(protocol.UIActionAckDelivered),
		})
	default:
		deckWriteRPCError(w, request.ID, "method not found")
	}
}

func deckWriteRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func deckWriteRPCError(w http.ResponseWriter, id json.RawMessage, message string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32601, "message": message},
	})
}

// waitFor polls the host until cond holds, so a test never depends on how the
// window schedules the asynchronous work that talks to the host.
func (h *deckFakeHost) waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		ok := cond()
		h.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the host never saw %s", what)
}

func (h *deckFakeHost) closedArtifact(id string) func() bool {
	return func() bool {
		for _, closed := range h.closed {
			if closed == id {
				return true
			}
		}
		return false
	}
}

func (h *deckFakeHost) actionOn(actionID string) func() bool {
	return func() bool {
		for _, event := range h.actions {
			if event.ActionID == actionID {
				return true
			}
		}
		return false
	}
}

// attachDeckHost switches a demo window to live data over the fake host, the
// way the desktop entry point attaches a window to a daemon that came up.
func attachDeckHost(t *testing.T, model *studio.Model, host *deckFakeHost) {
	t.Helper()
	address := strings.TrimPrefix(host.server.URL, "http://")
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
	if err := model.AttachLink(context.Background(), link); err != nil {
		t.Fatalf("AttachLink: %v", err)
	}
}

// TestStudioCollapsedDeckRetiresDemoArtifactsOnModeSwitch covers the data mode
// switch while the deck is folded to its rail: the demo workspace artifacts
// retire with the mode even though the deck paints nothing, so a deck that is
// opened again in live data never shows the demo surface.
func TestStudioCollapsedDeckRetiresDemoArtifactsOnModeSwitch(t *testing.T) {
	host := newDeckFakeHost(t)
	model, tt := newStudioWindow(t)
	tt.Frame()
	clickStudio(t, tt, "Deck")
	tt.Frame()
	if !model.Shell().Deck().Collapsed() {
		t.Fatal("the deck toggle did not fold the deck to its rail")
	}
	attachDeckHost(t, model, host)
	if got := model.Mode(); got != studio.ModeLive {
		t.Fatalf("mode = %q after the attach, want %q", got, studio.ModeLive)
	}
	waitForStudioFrame(t, tt, func() bool {
		_, hosted := model.Shell().Deck().Artifact(deck.DemoEphemeralArtifactID)
		return !hosted
	}, "the demo ephemeral artifact to retire with the deck folded to its rail")
	if cards := model.Shell().Deck().SideChatCards(); len(cards) != 0 {
		t.Fatalf("side chat cards = %+v, want none in live data", cards)
	}
	if got := len(model.Shell().Deck().Tabs()); got != 3 {
		t.Fatalf("tab count = %d, want the 3 core tabs and no demo surface", got)
	}
	host.waitFor(t, "a request from the live window", func() bool { return host.requests > 0 })
	clickStudio(t, tt, "Deck")
	tt.Frame()
	if tt.HasText("Release gates") || tt.HasText("AGENT SURFACE") {
		t.Errorf("the deck opened in live data still shows the demo surface (texts %q)", tt.Texts())
	}
}

// TestStudioLiveModeSwitchRetiresDemoDeckArtifactsAndTellsTheHost covers the
// data mode switch on the deck surfaces: the demo workspace artifacts of the
// demo window retire when the window goes live, the live window opens, pins and
// closes an ephemeral surface the host is told about, and the compact card of
// the Side Chat surface answers its approval through the host pipeline.
func TestStudioLiveModeSwitchRetiresDemoDeckArtifactsAndTellsTheHost(t *testing.T) {
	host := newDeckFakeHost(t)
	model, tt := newStudioWindow(t)
	tt.Frame()
	if got := model.Mode(); got != studio.ModeDemo {
		t.Fatalf("mode = %q, want the demo window to start in demo data", got)
	}
	if _, ok := model.Shell().Deck().Artifact(deck.DemoEphemeralArtifactID); !ok {
		t.Fatal("the demo window never seeded the demo ephemeral artifact")
	}
	if len(model.Shell().Deck().SideChatCards()) != 1 {
		t.Fatalf("side chat cards = %+v, want the demo card seeded", model.Shell().Deck().SideChatCards())
	}

	// Live data: the demo seeds retire and the deck keeps no agent artifact. The
	// attach posts its apply on the UI loop, so the test drives the deck toggle
	// to make the window render the switched deck the way a user interaction
	// does, and then holds the deck open again.
	attachDeckHost(t, model, host)
	if got := model.Mode(); got != studio.ModeLive {
		t.Fatalf("mode = %q after the attach, want %q", got, studio.ModeLive)
	}
	clickStudio(t, tt, "Deck")
	clickStudio(t, tt, "Deck")
	waitForStudioFrame(t, tt, func() bool {
		_, hosted := model.Shell().Deck().Artifact(deck.DemoEphemeralArtifactID)
		return !hosted
	}, "the demo ephemeral artifact to retire on the switch to live data")
	if _, ok := model.Shell().Deck().Artifact(deck.DemoEphemeralArtifactID); ok {
		t.Fatalf("artifact %q survived the switch to live data", deck.DemoEphemeralArtifactID)
	}
	if cards := model.Shell().Deck().SideChatCards(); len(cards) != 0 {
		t.Fatalf("side chat cards = %+v, want none after the switch to live data", cards)
	}

	// The deck entry opens an artifact the host serves as an ephemeral surface.
	artifact := deck.DemoEphemeralArtifact()
	if err := model.OpenDeckArtifact(artifact); err != nil {
		t.Fatalf("OpenDeckArtifact: %v", err)
	}
	tt.Frame()
	if !tt.HasText("AGENT SURFACE") {
		t.Fatalf("the live window did not paint the opened surface (texts %q)", tt.Texts())
	}

	// Pin, then close explicitly: the pinned tab refuses the automatic close and
	// the explicit close is the one that reaches the host.
	clickStudio(t, tt, "Pin")
	tabID := deck.EphemeralTabID(artifact.ID)
	if !model.Shell().Deck().IsPinned(tabID) {
		t.Fatalf("IsPinned(%q) = false after the Pin pill", tabID)
	}
	if err := model.AutoCloseEphemeralSurface(artifact.ID); err == nil {
		t.Fatal("a pinned surface was auto-closed on the live window")
	}
	tt.Frame()
	clickStudio(t, tt, "Close pinned")
	host.waitFor(t, "the explicit close of "+artifact.ID, host.closedArtifact(artifact.ID))

	// The compact card of the Side Chat surface answers through the host.
	card := deck.DemoSideChatCardArtifact()
	if err := model.ShareSideChatCard(card); err != nil {
		t.Fatalf("ShareSideChatCard: %v", err)
	}
	clickStudio(t, tt, "Open a surface")
	clickStudio(t, tt, "Side chat")
	tt.Frame()
	if !tt.HasText("COMPACT") || !tt.HasText("Release checklist") {
		t.Fatalf("the live window did not paint the compact card (texts %q)", tt.Texts())
	}
	clickStudio(t, tt, "Approve")
	host.waitFor(t, "the approval of "+card.ID, host.actionOn("checklist.approve"))
	host.mu.Lock()
	sent := append([]protocol.UIActionEvent(nil), host.actions...)
	host.mu.Unlock()
	if len(sent) != 1 || sent[0].ArtifactID != card.ID {
		t.Fatalf("actions the host saw = %+v, want one approval on %q", sent, card.ID)
	}
	if sent[0].Actor != "desktop" {
		t.Errorf("actor = %q, want the desktop actor", sent[0].Actor)
	}
	if err := sent[0].Validate(); err != nil {
		t.Fatalf("the dispatched approval is not a valid protocol event: %v", err)
	}
}
