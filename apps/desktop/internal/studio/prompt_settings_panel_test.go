package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// promptStub answers for the prompt injection policy, the live preview and the
// two-pool swarm concurrency quota in front of a seeded daemon, and records
// what the window asked it to store.
type promptStub struct {
	mu sync.Mutex
	// settings and quota are what the stub holds, as honeycombd would.
	settings daemonlink.PromptSettingsView
	quota    daemonlink.DispatchQuotaView
	// older makes the stub a daemon that predates all five methods.
	older bool
	// refuse fails a change with that message.
	refuse string
	// policyCalls and quotaCalls hold every change the window sent, and
	// previews every preview it asked for.
	policyCalls []protocol.PromptInjectionPolicy
	quotaCalls  []protocol.SwarmConcurrencyPolicy
	previews    []daemonlink.PromptPreviewRequest
	// reads and quotaReads count the reads of each surface.
	reads, quotaReads int
}

func newPromptStub() *promptStub {
	return &promptStub{
		settings: daemonlink.DefaultPromptSettingsView(),
		quota:    daemonlink.DefaultDispatchQuotaView(),
	}
}

// thePromptSettings the stub holds now.
func (s *promptStub) thePromptSettings() daemonlink.PromptSettingsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// theQuota the stub holds now.
func (s *promptStub) theQuota() daemonlink.DispatchQuotaView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quota
}

// policies is every prompt.settings.set the window sent.
func (s *promptStub) policies() []protocol.PromptInjectionPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.PromptInjectionPolicy(nil), s.policyCalls...)
}

// quotas is every dispatch.quota.set the window sent.
func (s *promptStub) quotas() []protocol.SwarmConcurrencyPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.SwarmConcurrencyPolicy(nil), s.quotaCalls...)
}

// askedPreviews is every prompt.preview the window asked for.
func (s *promptStub) askedPreviews() []daemonlink.PromptPreviewRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]daemonlink.PromptPreviewRequest(nil), s.previews...)
}

// readCount is how many times the window read the prompt settings.
func (s *promptStub) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// front serves the stub in front of a seeded daemon: the five control-plane
// methods of the prompt settings, the preview and the swarm quota come from the
// stub, everything else from the daemon.
func (s *promptStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			proxy.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &request)
		switch request.Method {
		case daemonlink.MethodPromptSettingsGet:
			s.mu.Lock()
			s.reads++
			older, view := s.older, s.settings
			s.mu.Unlock()
			if older {
				writeRefusal(w, methodNotFound())
				return
			}
			writeResult(w, view)
			return
		case daemonlink.MethodPromptSettingsSet:
			var policy protocol.PromptInjectionPolicy
			_ = json.Unmarshal(request.Params, &policy)
			s.mu.Lock()
			s.policyCalls = append(s.policyCalls, policy)
			older, refuse := s.older, s.refuse
			if !older && refuse == "" {
				s.settings.Policy = policy.Normalize()
			}
			view := s.settings
			s.mu.Unlock()
			if older {
				writeRefusal(w, methodNotFound())
				return
			}
			if refuse != "" {
				writeRefusal(w, &daemonlink.RPCError{Code: -32000, Message: refuse})
				return
			}
			writeResult(w, view)
			return
		case daemonlink.MethodPromptPreview:
			var preview daemonlink.PromptPreviewRequest
			_ = json.Unmarshal(request.Params, &preview)
			s.mu.Lock()
			s.previews = append(s.previews, preview)
			older := s.older
			s.mu.Unlock()
			if older {
				writeRefusal(w, methodNotFound())
				return
			}
			result := daemonlink.PromptPreviewResult{
				Role:             protocol.RunRoleWorker,
				Rendered:         "<honeycomb_context>\nYou are HoneyComb, a worker.\n</honeycomb_context>",
				EstimatedTokens:  128,
				ResponseLanguage: protocol.ResponseLanguageAuto,
			}
			if preview.Role == protocol.RunRoleLead {
				result.Role = protocol.RunRoleLead
				result.Rendered = "<honeycomb_context>\nYou are HoneyComb, the lead.\n</honeycomb_context>"
				result.EstimatedTokens = 96
			}
			writeResult(w, result)
			return
		case daemonlink.MethodDispatchQuotaGet:
			s.mu.Lock()
			s.quotaReads++
			older, view := s.older, s.quota
			s.mu.Unlock()
			if older {
				writeRefusal(w, methodNotFound())
				return
			}
			writeResult(w, view)
			return
		case daemonlink.MethodDispatchQuotaSet:
			var quota protocol.SwarmConcurrencyPolicy
			_ = json.Unmarshal(request.Params, &quota)
			s.mu.Lock()
			s.quotaCalls = append(s.quotaCalls, quota)
			older, refuse := s.older, s.refuse
			if !older && refuse == "" {
				s.quota.Policy = quota.Normalize()
			}
			view := s.quota
			s.mu.Unlock()
			if older {
				writeRefusal(w, methodNotFound())
				return
			}
			if refuse != "" {
				writeRefusal(w, &daemonlink.RPCError{Code: -32000, Message: refuse})
				return
			}
			writeResult(w, view)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		r.ContentLength = int64(len(body))
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("stub listens on %v", server.Listener.Addr())
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: address.IP.String(), Port: address.Port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// methodNotFound is the answer of a daemon that predates a method.
func methodNotFound() *daemonlink.RPCError {
	return &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}
}

// promptWindow is a live window in front of a daemon that keeps the prompt
// settings, the preview and the swarm quota.
type promptWindow struct {
	*Model
	t    *testing.T
	stub *promptStub
	link *daemonlink.Link
	tt   *ui.Tester
}

func openPromptWindow(t *testing.T, change func(*promptStub)) *promptWindow {
	t.Helper()
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := newPromptStub()
	if change != nil {
		change(stub)
	}
	link := stub.front(t, daemon.Socket)
	model, tt := openLiveWindow(t, Options{Link: link})
	tt.Frame()
	return &promptWindow{Model: model, t: t, stub: stub, link: link, tt: tt}
}

// openAgentsPage opens the Agents page of the settings panel, where the agent
// instructions and the swarm concurrency quota live.
func (w *promptWindow) openAgentsPage() {
	w.t.Helper()
	press(w.t, w.tt, "Settings")
	press(w.t, w.tt, "Open the "+settingsPageLabel(w.t, settingsTabAgents)+" settings page")
	press(w.t, w.tt, "Settings section Agent instructions")
	w.tt.Frame()
}

// reveal scrolls the settings page to an element of the Agents page.
func (w *promptWindow) reveal(name string) {
	w.t.Helper()
	reveal(w.t, w.tt, "Settings body", name)
}

// click scrolls to an element of the Agents page and clicks it.
func (w *promptWindow) click(name string) {
	w.t.Helper()
	w.reveal(name)
	press(w.t, w.tt, name)
}

// pressSwitch clicks the switch named name, which the text beside it names too,
// so the switch is the element the click goes to.
func (w *promptWindow) pressSwitch(name string) {
	w.t.Helper()
	w.reveal(name)
	info, ok := w.tt.AccessByRole(ui.RoleSwitch, name)
	if !ok {
		w.t.Fatalf("no switch reads %q", name)
	}
	w.tt.ClickAt(info.Bounds.Center())
	w.tt.Frame()
}

// look reads the daemon again, as a daemon event has the window do.
func (w *promptWindow) look(event string) {
	w.t.Helper()
	snap, err := w.link.Load(daemontest.Context(w.t))
	if err != nil {
		w.t.Fatal(err)
	}
	w.applyEvents([]daemonlink.Event{{Type: event}}, snap)
	w.tt.Frame()
}

// wait waits for a condition the window reaches in answer to the stub.
func (w *promptWindow) wait(msg string, cond func() bool) {
	w.t.Helper()
	waitUntil(w.t, w.tt, 5*time.Second, cond, msg)
}

// TestPromptSettingsSectionShowsTheDefaults checks the Agent instructions
// section shows the policy a daemon that stores none applies: the injection is
// on, subagents inherit it, the language is auto and the rules are empty.
func TestPromptSettingsSectionShowsTheDefaults(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Inject agent instructions")

	for _, want := range []string{
		"Agent instructions",
		"Agent instructions are sent to every new session before your first message. The conversation stays unchanged.",
		"Inject agent instructions",
		"Also inject agent instructions into subagents",
		"Response language",
		"Auto", "English", "Traditional Chinese", "Simplified Chinese", "Japanese", "Custom",
		"Additional rules",
		"Additional rules are limited to 8 KiB.",
		"Live preview",
		"Show preview",
	} {
		if !w.tt.HasText(want) {
			t.Errorf("the Agent instructions section is missing %q: %q", want, w.tt.Texts())
		}
	}
	for _, name := range []string{"Inject agent instructions", "Also inject agent instructions into subagents"} {
		info, ok := w.tt.AccessByRole(ui.RoleSwitch, name)
		if !ok {
			t.Fatalf("no switch reads %q: %q", name, w.tt.Texts())
		}
		if !info.Checked {
			t.Errorf("the %q switch reads %v, want it on", name, info.Checked)
		}
	}
	if got := w.Model.prompt.view.Policy.ResponseLanguage; got != protocol.ResponseLanguageAuto {
		t.Errorf("response language = %q, want %q", got, protocol.ResponseLanguageAuto)
	}
	if got := w.Model.prompt.rules.Peek(); got != "" {
		t.Errorf("the additional rules field holds %q, want it empty", got)
	}
}

// TestPromptSettingsInjectionSwitchesAreStored checks both injection switches
// store what they were turned to, and that the switch moves once the daemon has
// stored the change.
func TestPromptSettingsInjectionSwitchesAreStored(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Inject agent instructions")

	w.pressSwitch("Inject agent instructions")
	w.wait("the injected instructions were not turned off", func() bool {
		calls := w.stub.policies()
		return len(calls) == 1 && calls[0].Enabled != nil && !*calls[0].Enabled
	})
	if info, _ := w.tt.AccessByRole(ui.RoleSwitch, "Inject agent instructions"); info.Checked {
		t.Error("the switch still reads on after the daemon stored it off")
	}

	w.pressSwitch("Also inject agent instructions into subagents")
	w.wait("subagents were not told to go without the instructions", func() bool {
		calls := w.stub.policies()
		return len(calls) == 2 && calls[1].InjectSubagents != nil && !*calls[1].InjectSubagents
	})
	if kept := w.stub.policies()[1].Enabled; kept == nil || *kept {
		t.Errorf("the second change turned the injection back on: enabled = %v", kept)
	}

	w.pressSwitch("Inject agent instructions")
	w.wait("the injected instructions were not turned on again", func() bool {
		calls := w.stub.policies()
		return len(calls) == 3 && calls[2].Enabled != nil && *calls[2].Enabled
	})
	if kept := w.stub.policies()[2].InjectSubagents; kept == nil || *kept {
		t.Errorf("turning the injection back on dropped the subagent setting: %v", kept)
	}
}

// TestPromptSettingsResponseLanguageIsStored checks a preset and a language
// without a preset are both stored, and that the custom field shows what the
// daemon holds.
func TestPromptSettingsResponseLanguageIsStored(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Response language Traditional Chinese")

	w.click("Response language Traditional Chinese")
	w.wait("the response language was not stored", func() bool {
		calls := w.stub.policies()
		return len(calls) == 1 && calls[0].ResponseLanguage == protocol.ResponseLanguageTraditionalChinese
	})
	if _, ok := w.tt.Find("Custom response language"); ok {
		t.Error("the custom language field shows for a language that has a preset")
	}

	w.click("Response language Custom")
	w.reveal("Custom response language")
	w.Model.prompt.customLanguage.Set("Korean")
	w.tt.Frame()
	w.click("Save the response language")
	w.wait("the custom response language was not stored", func() bool {
		calls := w.stub.policies()
		return len(calls) == 2 && calls[1].ResponseLanguage == "Korean"
	})
	w.wait("the custom field does not hold the stored language", func() bool {
		return w.Model.prompt.customLanguage.Peek() == "Korean"
	})

	w.click("Response language English")
	w.wait("the preset after the custom language was not stored", func() bool {
		calls := w.stub.policies()
		return len(calls) == 3 && calls[2].ResponseLanguage == protocol.ResponseLanguageEnglish
	})
	if _, ok := w.tt.Find("Custom response language"); ok {
		t.Error("the custom language field still shows after a preset was picked")
	}
}

// TestPromptSettingsRulesAreCappedAndStored checks additional rules over the cap
// of the daemon never leave the window, and that rules the daemon accepts are
// stored and can be cleared.
func TestPromptSettingsRulesAreCappedAndStored(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Additional rules")

	w.Model.prompt.rules.Set(strings.Repeat("Follow the house style. ", 400))
	w.tt.Frame()
	w.click("Save the additional rules")
	w.reveal("The additional rules are larger than 8 KiB. Shorten them and save again.")
	if calls := w.stub.policies(); len(calls) != 0 {
		t.Fatalf("rules over the cap reached the daemon: %+v", calls)
	}

	const rules = "Run the linter before you commit."
	w.Model.prompt.rules.Set(rules)
	w.tt.Frame()
	w.click("Save the additional rules")
	w.wait("the additional rules were not stored", func() bool {
		calls := w.stub.policies()
		return len(calls) == 1 && calls[0].CustomInstructions == rules
	})
	if got := w.Model.prompt.rules.Peek(); got != rules {
		t.Errorf("the rules field holds %q, want %q", got, rules)
	}

	w.click("Reset the additional rules")
	w.wait("the additional rules were not cleared", func() bool {
		calls := w.stub.policies()
		return len(calls) == 2 && calls[1].CustomInstructions == ""
	})
	if got := w.Model.prompt.rules.Peek(); got != "" {
		t.Errorf("the rules field holds %q after the reset, want it empty", got)
	}
}

// TestPromptSettingsPreviewRendersForBothRoles checks the live preview stays
// shut until it is asked for, then shows the prompt of the worker, of the lead
// and the estimated tokens of both, and renders it again when asked.
func TestPromptSettingsPreviewRendersForBothRoles(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Show preview")

	if asked := w.stub.askedPreviews(); len(asked) != 0 {
		t.Fatalf("the preview was rendered before it was shown: %+v", asked)
	}
	if w.tt.HasText("Estimated 128 tokens") {
		t.Error("the preview counted tokens while it is hidden")
	}

	w.click("Show preview")
	w.wait("the preview was not rendered", func() bool { return len(w.stub.askedPreviews()) == 1 })
	asked := w.stub.askedPreviews()[0]
	if asked.Role != protocol.RunRoleWorker {
		t.Errorf("preview role = %q, want %q", asked.Role, protocol.RunRoleWorker)
	}
	if asked.Policy == nil || !asked.Policy.IsEnabled() {
		t.Errorf("the preview does not render the injected instructions: %+v", asked.Policy)
	}
	w.reveal("Hide preview")
	for _, want := range []string{"You are HoneyComb, a worker.", "Estimated 128 tokens"} {
		if !w.tt.HasText(want) {
			t.Errorf("the preview is missing %q: %q", want, w.tt.Texts())
		}
	}

	w.click("Role Lead")
	w.wait("the lead prompt was not rendered", func() bool { return len(w.stub.askedPreviews()) == 2 })
	if got := w.stub.askedPreviews()[1].Role; got != protocol.RunRoleLead {
		t.Errorf("preview role = %q, want %q", got, protocol.RunRoleLead)
	}
	w.wait("the lead prompt is not on screen", func() bool {
		return w.tt.HasText("You are HoneyComb, the lead.") && w.tt.HasText("Estimated 96 tokens")
	})

	w.click("Refresh the preview")
	w.wait("the preview was not rendered again", func() bool { return len(w.stub.askedPreviews()) == 3 })

	w.click("Hide preview")
	w.tt.Frame()
	if w.tt.HasText("Estimated 96 tokens") {
		t.Error("the preview stayed on screen after it was hidden")
	}
}

// TestPromptSettingsReadsAgainOnDaemonEvents checks a change honeycombd
// publishes reaches the section without reopening the page.
func TestPromptSettingsReadsAgainOnDaemonEvents(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Response language Traditional Chinese")
	reads := w.stub.readCount()

	w.stub.mu.Lock()
	stored := w.stub.settings
	w.stub.mu.Unlock()
	stored.Policy.ResponseLanguage = protocol.ResponseLanguageJapanese
	stored.Policy.CustomInstructions = "Answer in short sentences."
	w.stub.mu.Lock()
	w.stub.settings = stored
	w.stub.mu.Unlock()

	w.look(daemonlink.EventPromptSettingsChanged)
	w.wait("the section did not read the policy again", func() bool { return w.stub.readCount() > reads })
	w.wait("the section shows the policy it read first", func() bool {
		return w.Model.prompt.view.Policy.ResponseLanguage == protocol.ResponseLanguageJapanese &&
			w.Model.prompt.rules.Peek() == "Answer in short sentences."
	})
}

// TestPromptSettingsReadOnComingBackToThePage checks the Agents page reads the
// policy again when it comes back after a change: while it is away the window
// reads nothing, and the page that opens shows what honeycombd holds now.
func TestPromptSettingsReadOnComingBackToThePage(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	w.reveal("Response language Auto")
	reads := w.stub.readCount()

	press(w.t, w.tt, "Close settings")
	w.tt.Frame()
	w.stub.mu.Lock()
	stored := w.stub.settings
	w.stub.mu.Unlock()
	stored.Policy.ResponseLanguage = protocol.ResponseLanguageSimplifiedChinese
	w.stub.mu.Lock()
	w.stub.settings = stored
	w.stub.mu.Unlock()
	w.look(daemonlink.EventPromptSettingsChanged)
	if got := w.stub.readCount(); got != reads {
		t.Errorf("the window read a policy no page shows: %d reads, want %d", got, reads)
	}

	w.openAgentsPage()
	w.wait("the Agents page shows the policy it read before the change", func() bool {
		return w.Model.prompt.view.Policy.ResponseLanguage == protocol.ResponseLanguageSimplifiedChinese
	})
}

// TestPromptSettingsSwarmQuotaIsValidatedStoredAndReset checks the four limits
// of the two pools: what they hold before a change, the numbers they refuse, the
// quota they store and the defaults they go back to.
func TestPromptSettingsSwarmQuotaIsValidatedStoredAndReset(t *testing.T) {
	w := openPromptWindow(t, nil)
	w.openAgentsPage()
	press(t, w.tt, "Settings section Swarm concurrency")
	w.reveal("WorkBee per session")

	for _, want := range []string{"Swarm concurrency", "WorkBee per session", "WorkBee overall", "Peer agent per session", "Peer agent overall"} {
		if !w.tt.HasText(want) {
			t.Errorf("the Swarm concurrency section is missing %q: %q", want, w.tt.Texts())
		}
	}
	fields := w.Model.swarm.fields
	if got := []string{fields.workBeePerSession.Peek(), fields.workBeeOverall.Peek(), fields.peerPerSession.Peek(), fields.peerOverall.Peek()}; !slices.Equal(got, []string{"16", "24", "4", "8"}) {
		t.Errorf("the fields hold %q, want the defaults", got)
	}

	fields.workBeeOverall.Set("20")
	fields.workBeePerSession.Set(strconv.Itoa(protocol.MaxWorkBeeConcurrency + 1))
	w.tt.Frame()
	w.click("Save the swarm limits")
	w.reveal(fmt.Sprintf("Enter a number between 1 and %d.", protocol.MaxWorkBeeConcurrency))
	if calls := w.stub.quotas(); len(calls) != 0 {
		t.Fatalf("a quota over the ceiling reached the daemon: %+v", calls)
	}

	fields.workBeePerSession.Set("24")
	w.tt.Frame()
	w.click("Save the swarm limits")
	w.reveal("WorkBee per session can be at most 20.")

	fields.workBeePerSession.Set("20")
	fields.workBeeOverall.Set("20")
	fields.peerPerSession.Set("16")
	fields.peerOverall.Set("8")
	w.tt.Frame()
	w.click("Save the swarm limits")
	w.reveal("Peer agent per session can be at most 8.")

	fields.peerPerSession.Set("2")
	w.tt.Frame()
	w.click("Save the swarm limits")
	w.wait("the quota was not stored", func() bool { return len(w.stub.quotas()) == 1 })
	if got := w.stub.quotas()[0]; got != (protocol.SwarmConcurrencyPolicy{WorkBeePerSession: 20, WorkBeeOverall: 20, PeerPerSession: 2, PeerOverall: 8}) {
		t.Errorf("stored quota = %+v", got)
	}
	w.reveal("Swarm limits saved.")

	w.click("Reset the swarm limits")
	w.wait("the quota was not reset", func() bool { return len(w.stub.quotas()) == 2 })
	if got := w.stub.quotas()[1]; got != protocol.DefaultSwarmConcurrencyPolicy() {
		t.Errorf("reset quota = %+v, want the defaults", got)
	}
	w.reveal("Swarm limits reset to defaults.")
	w.wait("the fields do not show the defaults", func() bool {
		return fields.workBeePerSession.Peek() == "16" && fields.workBeeOverall.Peek() == "24" &&
			fields.peerPerSession.Peek() == "4" && fields.peerOverall.Peek() == "8"
	})
}

// TestPromptSettingsOlderDaemonDegrades checks a honeycombd without the prompt
// and quota methods says so in both sections instead of failing, and that the
// window stops asking it.
func TestPromptSettingsOlderDaemonDegrades(t *testing.T) {
	w := openPromptWindow(t, func(s *promptStub) { s.older = true })
	w.openAgentsPage()
	w.reveal("In this background service agent instructions cannot be set yet. Update the background service to use it.")
	if _, ok := w.tt.AccessByRole(ui.RoleSwitch, "Inject agent instructions"); ok {
		t.Error("the injection switch shows for a daemon that cannot store it")
	}
	press(t, w.tt, "Settings section Swarm concurrency")
	w.reveal("In this background service the swarm limits cannot be set yet. Update the background service to use it.")
	if _, ok := w.tt.Find("Save the swarm limits"); ok {
		t.Error("the save button shows for a daemon that cannot store the limits")
	}

	reads := w.stub.readCount()
	w.look(daemonlink.EventPromptSettingsChanged)
	if got := w.stub.readCount(); got != reads {
		t.Errorf("the window asked a daemon that has no prompt settings again: %d reads, want %d", got, reads)
	}
}

// TestPromptPreviewStaysOutOfTheConversation checks the injected instructions
// show in the preview alone: the conversation carries what the agent said, and
// none of the Prelude the preview renders.
func TestPromptPreviewStaysOutOfTheConversation(t *testing.T) {
	w := openPromptWindow(t, nil)
	click(w.t, w.tt, "live-session")
	waitUntil(w.t, w.tt, 5*time.Second, func() bool {
		return w.tt.HasText("Initial live transcript message")
	}, "the transcript of the session")

	w.openAgentsPage()
	w.click("Show preview")
	w.wait("the preview was not rendered", func() bool { return len(w.stub.askedPreviews()) == 1 })
	w.wait("the preview does not show the prompt of the worker", func() bool {
		return w.tt.HasText("You are HoneyComb, a worker.")
	})

	press(w.t, w.tt, "Close settings")
	w.tt.Frame()
	if !w.tt.HasText("Initial live transcript message") {
		t.Fatalf("the conversation of the session is gone: %q", w.tt.Texts())
	}
	if texts := strings.Join(w.tt.Texts(), "\n"); strings.Contains(texts, "<honeycomb_context>") {
		t.Errorf("the conversation shows the injected instructions: %q", texts)
	}
}
