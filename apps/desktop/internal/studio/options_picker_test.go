package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// optionStub answers the methods a window asks about the options of an agent in
// front of a real honeycombd: the projects, sessions and messages stay the
// daemon's own, while the agents and what they offer are the test's.
type optionStub struct {
	mu sync.Mutex
	// agents are the agents acp.list reports.
	agents []daemonlink.ACPAgent
	// offers answers agent.options; nil offers stubAgentOptions.
	offers func(daemonlink.AgentOptionsParams) []daemonlink.AgentOption
	// refusal is what agent.options answers with instead, when set.
	refusal *daemonlink.RPCError
	// hold delays one answer, giving back the channel that releases it, so a
	// test can make an old answer land after a newer one.
	hold func(daemonlink.AgentOptionsParams) (<-chan struct{}, bool)
	// answerConfigure is what session.configure answers with, nil when it
	// takes the picks as honeycombd would, refusing the ones it is told to.
	answerConfigure func(daemonlink.SessionConfigureParams) *daemonlink.RPCError
	// holdConfigure delays one pick the way hold delays an answer.
	holdConfigure func(daemonlink.SessionConfigureParams) (<-chan struct{}, bool)
	// stored are the picks the daemon of the stub holds for a session, as
	// session.configure sets them, and replaced are the ones a test put there
	// as another window that changed them would.
	stored   map[string]map[string]string
	replaced map[string]map[string]string
	// questions are the questions put to agent.options, in the order asked.
	questions []daemonlink.AgentOptionsParams
	// configured are the session.configure calls, in the order made.
	configured []daemonlink.SessionConfigureParams
	// created are the sessions the window asked for, in the order asked.
	created []optionStubSession
	// answered counts the answers agent.options gave.
	answered int
	// socketPath is the daemon the stub passes everything else on to.
	socketPath string
}

// optionStubSession is a session the window created, as the stub reports it.
type optionStubSession struct {
	ID      string
	Title   string
	Agent   string
	Options map[string]string
}

// setOptions makes the stub report one session with the picks given, as another
// window that changed them, or an agent that rewrote them, would.
func (s *optionStub) setOptions(id string, options map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replaced == nil {
		s.replaced = map[string]map[string]string{}
	}
	s.replaced[id] = options
}

// refuseConfigure makes session.configure answer with an error, or none when
// err is nil, or hands each pick to decide.
func (s *optionStub) refuseConfigure(answer func(daemonlink.SessionConfigureParams) *daemonlink.RPCError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answerConfigure = answer
}

// stubAgentOptions is what the stub's agent offers: three models, two of them
// in a group, and the thought levels each model has.
func stubAgentOptions(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
	models := []daemonlink.AgentOptionChoice{
		{Value: "sonnet", Name: "Claude Sonnet 4.5", Group: "Anthropic"},
		{Value: "opus", Name: "Claude Opus 4.1", Group: "Anthropic"},
		{Value: "haiku", Name: "Claude Haiku 4.5", Group: "Anthropic"},
		{Value: "gpt", Name: "GPT 5", Group: "OpenAI"},
	}
	current := "sonnet"
	for _, model := range models {
		if model.Value == params.Options[daemonlink.AgentOptionModel] {
			current = model.Value
		}
	}
	levels := []daemonlink.AgentOptionChoice{
		{Value: "low", Name: "Low"},
		{Value: "medium", Name: "Medium"},
		{Value: "high", Name: "High"},
		{Value: "maximum", Name: "Maximum"},
	}
	level := "high"
	switch current {
	case "haiku":
		levels = []daemonlink.AgentOptionChoice{{Value: "low", Name: "Low"}}
		level = "low"
	case "gpt":
		level = "medium"
	}
	return []daemonlink.AgentOption{
		{ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: current, Choices: models},
		{ID: "thought_level", Name: "Thought level", Category: daemonlink.AgentOptionThoughtLevel, Current: level, Choices: levels},
	}
}

// asked are the questions put to the agent so far.
func (s *optionStub) asked() []daemonlink.AgentOptionsParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.questions)
}

// configuredWith are the session.configure calls made so far.
func (s *optionStub) configuredWith() []daemonlink.SessionConfigureParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.configured)
}

// createdSessions are the sessions the window created so far.
func (s *optionStub) createdSessions() []optionStubSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.created)
}

// answeredCount is how many answers agent.options gave.
func (s *optionStub) answeredCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answered
}

// offer changes what the agent offers, as an agent that lost a model would.
func (s *optionStub) offer(offers func(daemonlink.AgentOptionsParams) []daemonlink.AgentOption) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offers = offers
}

// refuse makes agent.options answer with an error, or none when err is nil.
func (s *optionStub) refuse(err *daemonlink.RPCError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusal = err
}

// front serves the stub and passes everything else on to the daemon.
func (s *optionStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	s.mu.Lock()
	s.socketPath = socket
	s.mu.Unlock()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	// A request cut off when the window closes is the test's own doing.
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
		case daemonlink.MethodACPList:
			s.mu.Lock()
			agents := slices.Clone(s.agents)
			s.mu.Unlock()
			writeResult(w, agents)
			return
		case daemonlink.MethodAgentOptions:
			var params daemonlink.AgentOptionsParams
			_ = json.Unmarshal(request.Params, &params)
			s.mu.Lock()
			s.questions = append(s.questions, params)
			hold := s.hold
			s.mu.Unlock()
			if hold != nil {
				if release, held := hold(params); held {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			s.mu.Lock()
			offers, refusal := s.offers, s.refusal
			s.mu.Unlock()
			if refusal != nil {
				writeRefusal(w, refusal)
				return
			}
			options := stubAgentOptions(params)
			if offers != nil {
				options = offers(params)
			}
			// A pick the agent no longer offers is refused the way honeycombd
			// refuses it: an error that says so, not a shorter list.
			if refused := refusedPicks(s.agentName(params.Agent), params, options); refused != nil {
				writeRefusal(w, refused)
				return
			}
			s.mu.Lock()
			s.answered++
			s.mu.Unlock()
			writeResult(w, options)
			return
		case daemonlink.MethodSessionConfigure:
			var params daemonlink.SessionConfigureParams
			_ = json.Unmarshal(request.Params, &params)
			s.mu.Lock()
			s.configured = append(s.configured, params)
			answer, holdConfigure := s.answerConfigure, s.holdConfigure
			s.mu.Unlock()
			if holdConfigure != nil {
				if release, held := holdConfigure(params); held {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			if answer != nil {
				if refusal := answer(params); refusal != nil {
					writeRefusal(w, refusal)
					return
				}
			}
			s.mu.Lock()
			if s.stored == nil {
				s.stored = map[string]map[string]string{}
			}
			if s.stored[params.SessionID] == nil {
				s.stored[params.SessionID] = map[string]string{}
			}
			maps.Copy(s.stored[params.SessionID], params.Options)
			s.mu.Unlock()
			writeResult(w, map[string]any{"ok": true})
			return
		case daemonlink.MethodSessionCreate:
			params := map[string]any{}
			_ = json.Unmarshal(request.Params, &params)
			record := optionStubSession{
				Title:   stringField(params, "title"),
				Agent:   stringField(params, "agent"),
				Options: optionsField(params),
			}
			// The daemon runs without agents, so the choice is noted and goes no
			// further than the stub.
			delete(params, "agent")
			delete(params, "options")
			forward, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": request.Method, "params": params})
			recorder := forwardTo(r, proxy, forward)
			record.ID = sessionIDField(recorder.Body.Bytes())
			s.mu.Lock()
			s.created = append(s.created, record)
			s.mu.Unlock()
			copyResponse(w, recorder)
			return
		case daemonlink.MethodSessionList:
			// The daemon keeps no agent of its own, so the sessions are reported
			// with the agent and the picks the window made for them.
			recorder := forwardTo(r, proxy, body)
			s.reportSessions(recorder)
			copyResponse(w, recorder)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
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

// socket is the daemon socket the stub was put in front of.
func (s *optionStub) socket(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.socketPath == "" {
		t.Fatal("the stub was not put in front of a daemon yet")
	}
	return s.socketPath
}

// reportSessions adds the agent and the picks of the sessions the window made,
// as the daemon reports what session.create and session.configure stored.
func (s *optionStub) reportSessions(recorder *httptest.ResponseRecorder) {
	var answer struct {
		Result []map[string]any `json:"result"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil || answer.Result == nil {
		return
	}
	s.mu.Lock()
	created := slices.Clone(s.created)
	stored := map[string]map[string]string{}
	for id, picks := range s.stored {
		stored[id] = maps.Clone(picks)
	}
	replaced := map[string]map[string]string{}
	for id, picks := range s.replaced {
		replaced[id] = maps.Clone(picks)
	}
	s.mu.Unlock()
	for _, session := range answer.Result {
		id := stringField(session, "id")
		for _, record := range created {
			if id == "" || record.ID != id {
				continue
			}
			session["agent"] = record.Agent
			options := maps.Clone(record.Options)
			if options == nil {
				options = map[string]string{}
			}
			maps.Copy(options, stored[id])
			if external, ok := replaced[id]; ok {
				options = external
			}
			if len(options) > 0 {
				session["options"] = options
			} else {
				delete(session, "options")
			}
		}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": answer.Result})
	if err != nil {
		return
	}
	recorder.Body.Reset()
	_, _ = recorder.Body.Write(body)
}

// writeResult answers one call with its result.
func writeResult(w http.ResponseWriter, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
}

// writeRefusal answers one call with an error.
func writeRefusal(w http.ResponseWriter, refusal *daemonlink.RPCError) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"error":   map[string]any{"code": refusal.Code, "message": refusal.Message},
	})
}

// stringField reads one string of a decoded params object.
func stringField(params map[string]any, name string) string {
	value, _ := params[name].(string)
	return value
}

// forwardTo passes one call on to the daemon and keeps its answer, for the stub
// to read before the window does.
func forwardTo(r *http.Request, proxy *httputil.ReverseProxy, body []byte) *httptest.ResponseRecorder {
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	recorder := httptest.NewRecorder()
	proxy.ServeHTTP(recorder, r)
	return recorder
}

// copyResponse gives a kept answer back to the window.
func copyResponse(w http.ResponseWriter, recorder *httptest.ResponseRecorder) {
	// The body may have changed length, so the daemon's length no longer holds.
	recorder.Header().Del("Content-Length")
	for name, values := range recorder.Header() {
		w.Header()[name] = values
	}
	w.WriteHeader(recorder.Code)
	_, _ = w.Write(recorder.Body.Bytes())
}

// sessionIDField reads the session session.create answered with.
func sessionIDField(body []byte) string {
	var answer struct {
		Result struct {
			ID string `json:"id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return ""
	}
	return answer.Result.ID
}

// agentName is how the daemon names an agent in what it says about it.
func (s *optionStub) agentName(id string) string {
	s.mu.Lock()
	agents := slices.Clone(s.agents)
	s.mu.Unlock()
	for _, agent := range agents {
		if agent.ID == id {
			return agent.Title()
		}
	}
	return id
}

// refusedPicks answers the way honeycombd answers a question that names a model
// its agent no longer offers: with an error that says so, not a shorter list.
// Every other option an agent does not offer is left out of the answer.
func refusedPicks(agent string, params daemonlink.AgentOptionsParams, options []daemonlink.AgentOption) *daemonlink.RPCError {
	for _, option := range options {
		if option.Category != daemonlink.AgentOptionModel {
			continue
		}
		picked := params.Options[option.ID]
		if picked == "" || optionOffers(option, picked) {
			continue
		}
		return &daemonlink.RPCError{
			Code:    -32010,
			Message: agent + " does not offer the model " + picked + " any more; pick another one",
		}
	}
	return nil
}

// optionOffers reports whether an option offers a value.
func optionOffers(option daemonlink.AgentOption, value string) bool {
	for _, choice := range option.Choices {
		if choice.Value == value {
			return true
		}
	}
	return false
}

// openOptionWindow mounts a window whose agent offers options the test knows.
func openOptionWindow(t *testing.T, stub *optionStub) (*Model, *ui.Tester, *daemonlink.Link, daemonlink.Project) {
	t.Helper()
	daemon, _, project, _, _ := startSeededDaemon(t, false)
	link := stub.front(t, daemon.Socket)
	model, tt := openLiveWindow(t, Options{Link: link})
	click(t, tt, "New session")
	return model, tt, link, project
}

// sendMessage writes a message and presses its button.
func sendMessage(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("focus the message composer: %v", err)
	}
	tt.Type(text)
	click(t, tt, "Send message")
}

// claudeAgent is the agent the stub reports as installed.
func claudeAgent() []daemonlink.ACPAgent {
	return []daemonlink.ACPAgent{{ID: "claude", DisplayName: "Claude Code", Installed: true}}
}

func TestNewConversationCarriesItsOptions(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _, project := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	questions := stub.asked()
	if len(questions) != 1 {
		t.Fatalf("questions = %+v, want one, for the agent in use alone", questions)
	}
	if questions[0].Agent != "claude" || questions[0].ProjectID != project.ID {
		t.Errorf("question = %+v, want the agent in use in the project", questions[0])
	}
	if len(questions[0].Options) != 0 {
		t.Errorf("options = %v, want none picked yet", questions[0].Options)
	}

	click(t, tt, "Model: Claude Sonnet 4.5")
	if !tt.Checked("Claude Sonnet 4.5, in use") {
		t.Errorf("the model in use is not marked in the menu: %q", tt.Texts())
	}
	click(t, tt, "GPT 5")
	waitUntil(t, tt, 5*time.Second, func() bool {
		asked := stub.asked()
		return len(asked) == 2 && asked[1].Options[daemonlink.AgentOptionModel] == "gpt"
	}, "the menus ask again with the model that was picked")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Medium") }, "the thought level of the model picked shows")

	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	created := stub.createdSessions()[0]
	if created.Agent != "claude" || created.Options[daemonlink.AgentOptionModel] != "gpt" {
		t.Errorf("session = %+v, want it created with the picks of the menus", created)
	}
}

func TestRunningConversationTakesThePickWithItsNextMessage(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the running conversation shows the model of its agent")
	click(t, tt, "Model: Claude Sonnet 4.5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Takes effect with the next message.") }, "the menu says when the pick shows")
	click(t, tt, "GPT 5")

	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.configuredWith()) == 1 }, "the session is told the pick")
	configured := stub.configuredWith()[0]
	if configured.Options[daemonlink.AgentOptionModel] != "gpt" || configured.SessionID == "" {
		t.Errorf("session.configure = %+v, want the model picked for the running conversation", configured)
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("The next message runs with it.") }, "the row says when the pick shows")
	if !tt.HasText("GPT 5") {
		t.Errorf("the menu does not show the model picked: %q", tt.Texts())
	}
	// Nothing was created: the pick went to the conversation that runs.
	if created := stub.createdSessions(); len(created) != 1 {
		t.Errorf("sessions = %+v, want the one of the first message alone", created)
	}
}

func TestMenusFollowTheModelAndDropLateAnswers(t *testing.T) {
	release := make(chan struct{})
	stub := &optionStub{agents: claudeAgent(), hold: func(params daemonlink.AgentOptionsParams) (<-chan struct{}, bool) {
		return release, params.Options[daemonlink.AgentOptionModel] == "opus"
	}}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "Claude Opus 4.1")
	// The question about the model picked is held, so the menus still show what
	// they knew: the model that was picked, and its own thought levels.
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the model picked shows while its answer is out")

	click(t, tt, "Model: Claude Opus 4.1")
	click(t, tt, "Claude Haiku 4.5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Low") }, "the thought levels of the model picked show")

	// The old answer lands now: it must not put the levels of the old model back.
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool { return stub.answeredCount() >= 3 }, "the held answer arrives")
	for range 5 {
		tt.Frame()
	}
	if tt.HasText("Maximum") || tt.HasText("High") {
		t.Errorf("the late answer of the old model shows: %q", tt.Texts())
	}
	if !tt.HasText("Low") || !tt.HasText("Claude Haiku 4.5") {
		t.Errorf("the menus lost the model picked last: %q", tt.Texts())
	}
}

func TestManyChoicesAreSearchedAndMovedByKeys(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		choices := make([]daemonlink.AgentOptionChoice, 0, 480)
		for i := range 480 {
			group := "Group A"
			if i >= 240 {
				group = "Group B"
			}
			choices = append(choices, daemonlink.AgentOptionChoice{
				Value: fmt.Sprintf("model-%03d", i),
				Name:  fmt.Sprintf("Model %03d", i),
				Group: group,
			})
		}
		current := "model-000"
		for _, choice := range choices {
			if choice.Value == params.Options[daemonlink.AgentOptionModel] {
				current = choice.Value
			}
		}
		return []daemonlink.AgentOption{{ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: current, Choices: choices}}
	}}
	model, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Model 000") }, "the models of the agent show")
	// The row the menus sit in is made again when the daemon answers whether
	// the project can keep a working copy. A menu opened before that answer
	// lands is counted with the nodes of the row, not its own.
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.worktree.checkReady && !model.worktree.checking
	}, "the daemon says whether the project can keep a working copy")
	before := tt.Stats().Made
	click(t, tt, "Model: Model 000")
	if made := tt.Stats().Made - before; made > 120 {
		t.Errorf("opening 480 choices made %d nodes, want the rows in view alone", made)
	}
	if tt.HasText("Group B") {
		t.Errorf("the menu built the rows it does not show: %q", tt.Texts())
	}
	if !tt.HasText("Model 001") {
		t.Errorf("the top of the menu does not show: %q", tt.Texts())
	}

	// A search narrows the choices to the one asked for.
	tt.Type("479")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model 479") }, "the search shows the model asked for")
	if tt.HasText("Model 001") {
		t.Errorf("a choice the search leaves still shows: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, tt, 5*time.Second, func() bool {
		asked := stub.asked()
		return len(asked) >= 2 && asked[len(asked)-1].Options[daemonlink.AgentOptionModel] == "model-479"
	}, "the keys pick the model searched for")
}

func TestTheKeysMoveTheHighlightAndEscapeClosesTheMenu(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	click(t, tt, "Model: Claude Sonnet 4.5")
	// The menu opens on the model in use; Down moves to the choice after it and
	// Enter picks it.
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, tt, 5*time.Second, func() bool {
		asked := stub.asked()
		return len(asked) == 2 && asked[1].Options[daemonlink.AgentOptionModel] == "opus"
	}, "the keys pick the choice after the one in use")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the model picked shows")

	click(t, tt, "Model: Claude Opus 4.1")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Haiku 4.5") }, "the choices of the menu show")
	tt.Key(0, ui.KeyEscape)
	waitUntil(t, tt, 5*time.Second, func() bool { return !tt.HasText("Claude Haiku 4.5") }, "Escape closes the menu")
	if !tt.HasText("Model: Claude Opus 4.1") {
		t.Errorf("Escape changed the model: %q", tt.Texts())
	}
	if questions := stub.asked(); len(questions) != 2 {
		t.Errorf("questions = %+v, want Escape to pick nothing", questions)
	}
}

func TestAMenuTheAgentDoesNotOfferIsHidden(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		models := stubAgentOptions(params)[0]
		return []daemonlink.AgentOption{models}
	}}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Sonnet 4.5") }, "the model of the agent shows")
	if tt.HasText("Thought level: High") || tt.HasText("Thought level") {
		t.Errorf("a menu the agent does not offer shows: %q", tt.Texts())
	}
}

func TestTheAgentIsOnlyAskedWhenAComposerShows(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	_, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})

	// The window opens on the map of the project: no composer shows a menu yet.
	for range 10 {
		tt.Frame()
	}
	if asked := stub.asked(); len(asked) != 0 {
		t.Errorf("questions = %+v, want no agent asked before a composer shows", asked)
	}

	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.asked()) == 1 }, "the agent of the conversation is asked once a composer shows")
	if asked := stub.asked(); len(asked) != 1 {
		t.Errorf("questions = %+v, want the agent of the conversation asked once", asked)
	}
}

func TestOptionsSayTheyAreLoading(t *testing.T) {
	release := make(chan struct{})
	stub := &optionStub{agents: claudeAgent(), hold: func(params daemonlink.AgentOptionsParams) (<-chan struct{}, bool) {
		return release, len(params.Options) == 0
	}}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Loading the options...") }, "the menus say they are loading")
	if tt.HasText("Claude Sonnet 4.5") {
		t.Errorf("a model shows before the agent answered: %q", tt.Texts())
	}
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the menus show when the answer lands")
	if tt.HasText("Loading the options...") {
		t.Errorf("the menus still say they are loading: %q", tt.Texts())
	}
}

func TestOptionsFailureCanBeRetried(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), refusal: &daemonlink.RPCError{Code: -32000, Message: "the agent did not start"}}
	model, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Could not read the options: the agent did not start")
	}, "the row says why the menus have nothing")

	// A failure of the menus holds no message back.
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the message goes through")

	// The refusal stands with nothing in flight, and the row offers its retry.
	waitUntil(t, tt, 5*time.Second, func() bool {
		menu := model.options.menu.Peek()
		return !model.options.loading && menu.Err != ""
	}, "the row holds the refusal and the retry of it")

	stub.refuse(nil)
	askedBefore := len(stub.asked())
	click(t, tt, "Retry")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the menus show after the retry")
	asked := stub.asked()[askedBefore:]
	if len(asked) == 0 || !asked[0].Fresh {
		t.Errorf("questions = %+v, want the retry to ask the agent fresh", asked)
	}
}

func TestOptionsAreHiddenWhenTheDaemonHasNone(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), refusal: &daemonlink.RPCError{Code: daemonlink.CodeMethodNotFound, Message: "method not found"}}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.asked()) == 1 }, "the agent is asked once")
	for range 5 {
		tt.Frame()
	}
	if tt.HasText("Could not read the options") || tt.HasText("Loading the options...") {
		t.Errorf("a daemon without options shows something: %q", tt.Texts())
	}
}

func TestTheLastPickStartsTheNextConversation(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _, project := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the first session is created")

	// The next conversation of the agent starts with the model picked before.
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: GPT 5") }, "the next conversation starts with the model picked before")

	// A window opened later starts from the conversation the agent ran last.
	_, secondTT := openLiveWindow(t, Options{Link: stub.front(t, stub.socket(t))})
	click(t, secondTT, "New session")
	waitUntil(t, secondTT, 5*time.Second, func() bool { return secondTT.HasText("Model: GPT 5") }, "the next window starts from the pick of the last conversation")
	asked := stub.asked()
	last := asked[len(asked)-1]
	if last.Options[daemonlink.AgentOptionModel] != "gpt" || last.ProjectID != project.ID {
		t.Errorf("question = %+v, want the model remembered for the agent", last)
	}
}

func TestAModelTheAgentDroppedFallsBackToItsOwn(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	model, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the first session is created")
	// The conversation asks once more for itself when it gets its session. That
	// question is not one of the next window, which is what is counted below.
	waitUntil(t, tt, 5*time.Second, func() bool {
		menu := model.options.menu.Peek()
		return menu.For.Session != "" && !menu.Loading
	}, "the menus of the first session are answered")

	// The agent stops offering the model that was picked for it before.
	stub.offer(func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		options := stubAgentOptions(params)
		options[0].Choices = slices.DeleteFunc(options[0].Choices, func(choice daemonlink.AgentOptionChoice) bool {
			return choice.Value == "gpt"
		})
		options[0].Current = "sonnet"
		return options
	})
	askedBefore := len(stub.asked())
	_, secondTT := openLiveWindow(t, Options{Link: stub.front(t, stub.socket(t))})
	click(t, secondTT, "New session")
	waitUntil(t, secondTT, 5*time.Second, func() bool {
		return secondTT.HasText("Model: Claude Sonnet 4.5")
	}, "a model the agent stopped offering falls back to its own")
	if secondTT.HasText("GPT 5") {
		t.Errorf("the model the agent stopped offering still shows: %q", secondTT.Texts())
	}
	// The daemon refuses the question that names the model, so the menus ask
	// once more without it, and stop there.
	questions := stub.asked()[askedBefore:]
	if len(questions) != 2 {
		t.Fatalf("questions = %+v, want the one with the model remembered and one without it", questions)
	}
	if questions[0].Options[daemonlink.AgentOptionModel] != "gpt" {
		t.Errorf("questions = %+v, want the model remembered for the agent asked with", questions)
	}
	if len(questions[1].Options) != 0 {
		t.Errorf("question = %+v, want the one after the refusal to name no pick", questions[1])
	}
	for range 20 {
		secondTT.Frame()
	}
	if after := stub.asked(); len(after) != askedBefore+2 {
		t.Errorf("questions = %+v, want the menus to stop at those two", after[askedBefore:])
	}
	sendMessage(t, secondTT, "Water the roses")
	waitUntil(t, secondTT, 5*time.Second, func() bool { return len(stub.createdSessions()) == 2 }, "the second session is created")
	if created := stub.createdSessions()[1]; created.Options[daemonlink.AgentOptionModel] != "" {
		t.Errorf("session = %+v, want no model the agent does not offer", created)
	}
}

func TestNarrowWindowCutsTheModelName(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		return []daemonlink.AgentOption{{
			ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: "long",
			Choices: []daemonlink.AgentOptionChoice{{Value: "long", Name: "Claude Sonnet 4.5 Extended Thinking Preview Build"}},
		}}
	}}
	_, tt, _, _ := openOptionWindow(t, stub)

	name := "Model: Claude Sonnet 4.5 Extended Thinking Preview Build"
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText(name) }, "the long model name shows")
	tt.Resize(560, DefaultWindowHeight)
	tt.Frame()
	button, ok := tt.Find(name)
	if !ok {
		t.Fatalf("the menu of the model is gone: %q", tt.Texts())
	}
	if button.W > optionButtonWidth {
		t.Errorf("the model button is %v wide, want it cut at %v", button.W, optionButtonWidth)
	}
	send, ok := tt.Find("Send message")
	if !ok {
		t.Errorf("the send button is gone: %q", tt.Texts())
		return
	}
	if send.X+send.W > 560 {
		t.Errorf("the send button ends at %v, past the window", send.X+send.W)
	}
}

// TestTheComposerKeepsItsMenusReadableBesideTheDeck opens the window at the
// width of a small laptop with the deck open, where the composer is too narrow
// for all its menus on one line: each still names its value, and every control stays inside
// the composer.
func TestTheComposerKeepsItsMenusReadableBesideTheDeck(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		return []daemonlink.AgentOption{
			{
				ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: "sonnet",
				Choices: []daemonlink.AgentOptionChoice{{Value: "sonnet", Name: "Claude Sonnet 4.5"}},
			},
			{
				ID: "effort", Name: "Effort", Category: daemonlink.AgentOptionThoughtLevel, Current: "default",
				Choices: []daemonlink.AgentOptionChoice{{Value: "default", Name: "Default"}},
			},
		}
	}}
	_, tt, _, _ := openOptionWindow(t, stub)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Effort: Default") }, "the menus show")
	tt.Resize(1280, 853)
	tt.Frame()

	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatalf("the composer is gone: %q", tt.Texts())
	}
	edge := composer.X + composer.W - conversationComposerInset
	for _, name := range []string{"Agent: Claude Code", "Model: Claude Sonnet 4.5", "Effort: Default", "Own working copy", "Attach images", "Send message"} {
		control, found := tt.Find(name)
		if !found {
			t.Errorf("%q is gone: %q", name, tt.Texts())
			continue
		}
		if control.X+control.W > edge {
			t.Errorf("%q ends at %v, past the composer at %v", name, control.X+control.W, edge)
		}
	}
	// The lines grow upwards: the buttons stay at the bottom.
	agent, _ := tt.Find("Agent: Claude Code")
	send, _ := tt.Find("Send message")
	if agent.Y > send.Y {
		t.Errorf("the menus start at %v, below the buttons at %v", agent.Y, send.Y)
	}
	for button, value := range map[string]string{"Model: Claude Sonnet 4.5": "Claude Sonnet 4.5", "Effort: Default": "Default"} {
		menu, _ := tt.Find(button)
		title, _ := tt.Find(value)
		if title.W < 30 || menu.W < title.W {
			t.Errorf("%q shows %v of its value in %v, want it readable", button, title.W, menu.W)
		}
	}

	tt.Resize(DefaultWindowWidth, DefaultWindowHeight)
	tt.Frame()
	agent, _ = tt.Find("Agent: Claude Code")
	send, _ = tt.Find("Send message")
	if off := (agent.Y + agent.H/2) - (send.Y + send.H/2); off < -1 || off > 1 {
		t.Errorf("the menus stand %v off the middle of the buttons", off)
	}
}

// runningOptionWindow opens a window whose conversation already runs, so that
// the menus are about a session and not about one still to be made.
func runningOptionWindow(t *testing.T, stub *optionStub) (*Model, *ui.Tester, optionStubSession) {
	t.Helper()
	model, tt, _, _ := openOptionWindow(t, stub)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Claude Sonnet 4.5") }, "the models of the agent show")
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	session := stub.createdSessions()[0]
	waitUntil(t, tt, 5*time.Second, func() bool {
		menu := model.options.menu.Peek()
		return menu.For.Session == session.ID && len(menu.Options) > 0
	}, "the menus of the running conversation show")
	return model, tt, session
}

// reportSessionOptions gives one window the sessions as the daemon reports
// them, with the picks given, as a window that changed them elsewhere would.
func reportSessionOptions(t *testing.T, tt *ui.Tester, stub *optionStub, model *Model, id string, options map[string]string) {
	t.Helper()
	// Every later answer of the daemon says the same, so a load the window does
	// by itself does not take the picks back.
	stub.setOptions(id, options)
	link := model.live.link
	applied := false
	model.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		snap, err := link.Load(ctx)
		return func() {
			if err != nil {
				t.Fatalf("load the sessions: %v", err)
			}
			found := false
			for i, record := range snap.Sessions {
				if record.ID == id {
					snap.Sessions[i].Options = options
					found = true
				}
			}
			if !found {
				t.Fatalf("the session %s is not among the sessions of the daemon", id)
			}
			if err := model.applySnapshot(snap); err != nil {
				t.Fatalf("apply the sessions: %v", err)
			}
			model.refresh()
			applied = true
		}
	})
	// The window has them before the test goes on, so that two reports in a row
	// never land the other way round.
	waitUntil(t, tt, 5*time.Second, func() bool { return applied }, "the window takes the sessions of the daemon")
}

func TestAConversationWhoseModelWasDroppedSaysSoAndTakesAnother(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _ := runningOptionWindow(t, stub)

	// The conversation runs with the model it was told, and its levels are the
	// ones of that model.
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Thought level: Medium") }, "the menus show the model picked and its levels")

	// The agent stops offering that model, as honeycombd says: a question that
	// names it is refused, not answered with a shorter list.
	stub.offer(func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		options := stubAgentOptions(params)
		options[0].Choices = slices.DeleteFunc(options[0].Choices, func(choice daemonlink.AgentOptionChoice) bool {
			return choice.Value == "gpt"
		})
		options[0].Current = "sonnet"
		return options
	})
	askedBefore := len(stub.asked())

	// Picking a level asks the agent again, and the question names the model
	// that has gone: the menus ask once more without it.
	click(t, tt, "Thought level: Medium")
	click(t, tt, "Low")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Claude Code does not offer the model gpt any more; pick another one")
	}, "the menus say the model has gone and another is to be picked")
	if !tt.HasText("Model: Claude Sonnet 4.5") {
		t.Errorf("the menus do not show the model the agent runs with: %q", tt.Texts())
	}
	questions := stub.asked()[askedBefore:]
	if len(questions) != 2 {
		t.Fatalf("questions = %+v, want the one with the model that has gone and one without it", questions)
	}
	if questions[0].Options[daemonlink.AgentOptionModel] != "gpt" || len(questions[1].Options) != 0 {
		t.Errorf("questions = %+v, want the second one asked without the model that has gone", questions)
	}
	for range 20 {
		tt.Frame()
	}
	if after := stub.asked(); len(after) != askedBefore+2 {
		t.Errorf("questions = %+v, want the menus to stop at those two", after[askedBefore:])
	}

	// Another model can still be picked, and the conversation is told about it.
	configuredBefore := len(stub.configuredWith())
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "Claude Opus 4.1")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.configuredWith()) > configuredBefore }, "the conversation is told the model picked")
	if configured := stub.configuredWith()[configuredBefore]; configured.Options[daemonlink.AgentOptionModel] != "opus" {
		t.Errorf("session.configure = %+v, want the model picked", configured)
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the model picked shows")
	if tt.HasText("Claude Code does not offer the model gpt any more; pick another one") {
		t.Errorf("the line about the model that has gone still shows: %q", tt.Texts())
	}
}

func TestAConversationIsAskedAboutOnceWhenItsLevelHasGone(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	model, tt, session := runningOptionWindow(t, stub)

	// The conversation holds a thought level its agent does not offer, as one
	// picked for another model does.
	held := map[string]string{daemonlink.AgentOptionThoughtLevel: "xhigh"}
	reportSessionOptions(t, tt, stub, model, session.ID, held)
	waitUntil(t, tt, 5*time.Second, func() bool {
		asked := stub.asked()
		return len(asked) > 0 && asked[len(asked)-1].Options[daemonlink.AgentOptionThoughtLevel] == "xhigh"
	}, "the menus ask about the conversation with the level it holds")
	asked := len(stub.asked())
	for range 60 {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	if after := len(stub.asked()); after != asked {
		t.Errorf("questions = %d, want the menus to keep to the one asked (%d): %+v", after, asked, stub.asked())
	}
	if !tt.HasText("Model: Claude Sonnet 4.5") {
		t.Errorf("the menus lost the model of the agent: %q", tt.Texts())
	}
}

func TestTheMenusOfAnotherAgentDoNotShowWhileLoading(t *testing.T) {
	release := make(chan struct{})
	stub := &optionStub{
		agents: []daemonlink.ACPAgent{
			{ID: "claude", DisplayName: "Claude Code", Installed: true},
			{ID: "opencode", DisplayName: "OpenCode", Installed: true},
		},
		offers: func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
			if params.Agent != "opencode" {
				return stubAgentOptions(params)
			}
			return []daemonlink.AgentOption{{
				ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: "zen",
				Choices: []daemonlink.AgentOptionChoice{{Value: "zen", Name: "OpenCode Zen"}},
			}}
		},
		hold: func(params daemonlink.AgentOptionsParams) (<-chan struct{}, bool) {
			return release, params.Agent == "opencode"
		},
	}
	_, tt, _, _ := openOptionWindow(t, stub)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Sonnet 4.5") }, "the models of the agent show")

	// Another agent is picked for the same conversation: while its answer is
	// out, the models of the agent before are nothing to show or to pick.
	click(t, tt, "Agent: Claude Code")
	click(t, tt, "OpenCode")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Loading the options...") }, "the menus say they are loading")
	if tt.HasText("Claude Sonnet 4.5") || tt.HasText("GPT 5") {
		t.Errorf("the models of the agent before still show: %q", tt.Texts())
	}
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: OpenCode Zen") }, "the models of the agent picked show")
	if tt.HasText("Loading the options...") {
		t.Errorf("the menus still say they are loading: %q", tt.Texts())
	}
}

func TestAFailedPickIsTakenBackAndNotRemembered(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _ := runningOptionWindow(t, stub)

	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Thought level: Medium") }, "the pick shows")

	// The conversation takes no more picks for a while.
	stub.refuseConfigure(func(params daemonlink.SessionConfigureParams) *daemonlink.RPCError {
		if params.Options[daemonlink.AgentOptionModel] == "haiku" {
			return &daemonlink.RPCError{Code: -32010, Message: "the agent is not taking picks"}
		}
		return nil
	})
	click(t, tt, "Model: GPT 5")
	click(t, tt, "Claude Haiku 4.5")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Could not change the model: the agent is not taking picks")
	}, "the window says the pick did not go through")

	// The menus go back to the model the conversation holds, and the next
	// question about it carries that one.
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Model: GPT 5") && tt.HasText("Thought level: Medium")
	}, "the menus show the model the conversation still holds")
	configuredBefore := len(stub.configuredWith())
	click(t, tt, "Thought level: Medium")
	click(t, tt, "Low")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.configuredWith()) > configuredBefore }, "the level is told to the conversation")
	waitUntil(t, tt, 5*time.Second, func() bool {
		asked := stub.asked()
		return len(asked) > 0 && asked[len(asked)-1].Options[daemonlink.AgentOptionModel] == "gpt"
	}, "the menus keep the model the conversation has")

	// Nothing of the pick that failed is remembered for the next conversation.
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: GPT 5") }, "the next conversation starts from the pick that went through")
	if tt.HasText("Claude Haiku 4.5") {
		t.Errorf("the next conversation starts from the pick that failed: %q", tt.Texts())
	}
}

func TestASlowRefusedPickDoesNotLandOverANewerOne(t *testing.T) {
	release := make(chan struct{})
	stub := &optionStub{
		agents: claudeAgent(),
		holdConfigure: func(params daemonlink.SessionConfigureParams) (<-chan struct{}, bool) {
			return release, params.Options[daemonlink.AgentOptionModel] == "gpt"
		},
		answerConfigure: func(params daemonlink.SessionConfigureParams) *daemonlink.RPCError {
			if params.Options[daemonlink.AgentOptionModel] == "gpt" {
				return &daemonlink.RPCError{Code: -32010, Message: "the agent is not taking picks"}
			}
			return nil
		},
	}
	_, tt, _ := runningOptionWindow(t, stub)

	// Two picks follow each other: the first is slow and will fail, the second
	// goes through.
	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	click(t, tt, "Model: GPT 5")
	click(t, tt, "Claude Opus 4.1")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the model picked last shows")

	// The answer of the pick made first arrives now, and lands on nothing.
	close(release)
	for range 40 {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if tt.HasText("Could not change the model: the agent is not taking picks") {
		t.Errorf("the answer of the older pick landed over the newer one: %q", tt.Texts())
	}
	if !tt.HasText("Model: Claude Opus 4.1") {
		t.Errorf("the model picked last was taken back: %q", tt.Texts())
	}
	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the next conversation starts from the model picked last")
}

func TestAPickStopsCoveringTheDaemonOnceItHasIt(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	model, tt, session := runningOptionWindow(t, stub)

	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: GPT 5") }, "the pick shows")

	// The daemon reports the pick it was told, so this window keeps none of its
	// own any more.
	reportSessionOptions(t, tt, stub, model, session.ID, map[string]string{daemonlink.AgentOptionModel: "gpt"})
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.options.sessionPicks[session.ID]) == 0 }, "the window drops the pick the daemon reports")

	// Another window changes it: the menus follow the daemon, not the pick this
	// window made once.
	reportSessionOptions(t, tt, stub, model, session.ID, map[string]string{daemonlink.AgentOptionModel: "opus"})
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Opus 4.1") }, "the value the daemon reports shows over the pick of this window")
}

func TestTheNextMessageNoteBelongsToItsConversation(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _ := runningOptionWindow(t, stub)

	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "GPT 5")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("The next message runs with it.") }, "the menus say when the pick shows")

	click(t, tt, "New session")
	waitUntil(t, tt, 5*time.Second, func() bool { return !tt.HasText("The next message runs with it.") }, "another conversation has nothing to say about the pick of this one")
}

// optionsField reads the options of a decoded session.create.
func optionsField(params map[string]any) map[string]string {
	raw, ok := params["options"].(map[string]any)
	if !ok {
		return nil
	}
	options := make(map[string]string, len(raw))
	for name, value := range raw {
		if text, ok := value.(string); ok {
			options[name] = text
		}
	}
	return options
}

// TestAModelPickedAgainBringsItsLevelsBack covers a model, another one, and the
// first again: the levels are always those of the model that shows.
func TestAModelPickedAgainBringsItsLevelsBack(t *testing.T) {
	stub := &optionStub{agents: claudeAgent()}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Model: Claude Sonnet 4.5") }, "the models of the agent show")
	for _, step := range []struct{ from, to, level string }{
		{"Model: Claude Sonnet 4.5", "GPT 5", "Thought level: Medium"},
		{"Model: GPT 5", "Claude Haiku 4.5", "Thought level: Low"},
		{"Model: Claude Haiku 4.5", "GPT 5", "Thought level: Medium"},
	} {
		click(t, tt, step.from)
		click(t, tt, step.to)
		waitUntil(t, tt, 5*time.Second, func() bool {
			return tt.HasText("Model: "+step.to) && tt.HasText(step.level)
		}, step.to+" shows with its own levels")
	}
}

// TestAPickOfOneOptionDoesNotHideTheFailureOfAnother covers a model that is
// refused after a level was picked: the model is taken back, the level stays.
func TestAPickOfOneOptionDoesNotHideTheFailureOfAnother(t *testing.T) {
	release := make(chan struct{})
	stub := &optionStub{
		agents: claudeAgent(),
		holdConfigure: func(params daemonlink.SessionConfigureParams) (<-chan struct{}, bool) {
			return release, params.Options[daemonlink.AgentOptionModel] == "opus"
		},
		answerConfigure: func(params daemonlink.SessionConfigureParams) *daemonlink.RPCError {
			if params.Options[daemonlink.AgentOptionModel] == "opus" {
				return &daemonlink.RPCError{Code: -32010, Message: "the agent is not taking picks"}
			}
			return nil
		},
	}
	_, tt, _ := runningOptionWindow(t, stub)

	click(t, tt, "Model: Claude Sonnet 4.5")
	click(t, tt, "Claude Opus 4.1")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Model: Claude Opus 4.1") && tt.HasText("Thought level: High")
	}, "the model picked shows")
	click(t, tt, "Thought level: High")
	click(t, tt, "Maximum")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Thought level: Maximum") }, "the level picked shows")
	close(release)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return tt.HasText("Could not change the model: the agent is not taking picks") &&
			tt.HasText("Model: Claude Sonnet 4.5") && tt.HasText("Thought level: Maximum")
	}, "the refused model is taken back and the level stays")
}

func TestCarefulModeOfTheAgentCanBePicked(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(params daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		current := "off"
		if params.Options["careful_mode"] == "on" || params.Options[daemonlink.AgentOptionCarefulMode] == "on" {
			current = "on"
		}
		return append(stubAgentOptions(params), daemonlink.AgentOption{
			ID: "careful_mode", Name: "Careful mode", Category: daemonlink.AgentOptionCarefulMode, Current: current,
			Choices: []daemonlink.AgentOptionChoice{{Value: "off", Name: "Off"}, {Value: "on", Name: "On"}},
		})
	}}
	_, tt, _, _ := openOptionWindow(t, stub)

	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Careful mode: Off") }, "careful mode shows, turned off")
	click(t, tt, "Careful mode: Off")
	click(t, tt, "On")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("Careful mode: On") }, "careful mode shows as picked")
	sendMessage(t, tt, "Plant three roses")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(stub.createdSessions()) == 1 }, "the session is created")
	if created := stub.createdSessions()[0]; created.Options["careful_mode"] != "on" {
		t.Errorf("session = %+v, want it created in careful mode", created)
	}
}

// TestComposerMenusReadInTheActiveLanguage proves the menus under the composer
// are named in the language the window runs in, and that a zh-TW window does
// not cut a menu name down to a letter to make room for the value beside it.
func TestComposerMenusReadInTheActiveLanguage(t *testing.T) {
	stub := &optionStub{agents: claudeAgent(), offers: func(daemonlink.AgentOptionsParams) []daemonlink.AgentOption {
		return []daemonlink.AgentOption{
			{
				ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: "long",
				Choices: []daemonlink.AgentOptionChoice{{Value: "long", Name: "Claude Sonnet 4.5 Extended Thinking Preview Build"}},
			},
			{
				ID: "thought", Category: daemonlink.AgentOptionThoughtLevel, Current: "max",
				Choices: []daemonlink.AgentOptionChoice{{Value: "max", Name: "Max"}},
			},
		}
	}}
	model, tt, _, _ := openOptionWindow(t, stub)
	model.setLocale(i18n.LocaleZhTW)
	tt.Resize(560, DefaultWindowHeight)
	tt.Frame()

	modelName := i18n.T(i18n.LocaleZhTW, "Model") + ": Claude Sonnet 4.5 Extended Thinking Preview Build"
	levelName := i18n.T(i18n.LocaleZhTW, "Thought level") + ": Max"
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText(modelName) && tt.HasText(levelName) },
		"the menus of the composer show their name in zh-TW")
	if tt.HasText("Model: Claude Sonnet 4.5 Extended Thinking Preview Build") {
		t.Errorf("the model menu is still named in English in a zh-TW window: %q", tt.Texts())
	}

	// The name of the menu is the part that says what the value belongs to, so
	// it never shrinks away; the value beside it gives way instead.
	for _, title := range []string{i18n.T(i18n.LocaleZhTW, "Model"), i18n.T(i18n.LocaleZhTW, "Thought level")} {
		name, ok := tt.Find(title)
		if !ok {
			t.Fatalf("the menu is not named %q: %q", title, tt.Texts())
		}
		if name.W < 18 {
			t.Errorf("the name %q is cut down to %v wide, want the whole name of the menu", title, name.W)
		}
	}
	for _, key := range []string{"Thought level", "Careful mode"} {
		for _, locale := range []i18n.Locale{i18n.LocaleZhTW, i18n.LocaleZhCN, i18n.LocaleJA} {
			if got := i18n.T(locale, key); got == key || strings.TrimSpace(got) == "" {
				t.Errorf("T(%q, %q) = %q, want a translation of the menu name", locale, key, got)
			}
		}
	}
}
