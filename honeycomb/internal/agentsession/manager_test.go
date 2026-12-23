package agentsession

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestMain(m *testing.M) {
	agenttest.RunIfAgent()
	os.Exit(m.Run())
}

const testTimeout = 20 * time.Second

// memoryStore keeps the sessions of one test.
type memoryStore struct {
	mu       sync.Mutex
	nextID   int
	sessions map[string]Session
	messages map[string][]Message
	running  map[string]bool
	// attachments holds the images the stored messages name, by session and id.
	attachments map[string]map[string]Attachment
	// onRunning runs before a turn is marked as running.
	onRunning func()
}

func (s *memoryStore) Session(id string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.sessions[id]
	return stored, ok
}

func (s *memoryStore) Bind(id, agent, resumeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := s.sessions[id]
	stored.Agent, stored.ResumeID = agent, resumeID
	s.sessions[id] = stored
	return nil
}

func (s *memoryStore) Transcript(id string, limit int) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	messages := s.messages[id]
	if len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	return append([]Message(nil), messages...)
}

func (s *memoryStore) add(id, role, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	messageID := fmt.Sprintf("m%d", s.nextID)
	s.messages[id] = append(s.messages[id], Message{ID: messageID, Role: role, Text: text})
	return messageID
}

// storeAttachment keeps one image a message of a session carries.
func (s *memoryStore) storeAttachment(id, attachmentID, mimeType string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attachments == nil {
		s.attachments = map[string]map[string]Attachment{}
	}
	if s.attachments[id] == nil {
		s.attachments[id] = map[string]Attachment{}
	}
	s.attachments[id][attachmentID] = Attachment{ID: attachmentID, MIMEType: mimeType, Data: data}
}

func (s *memoryStore) Attachment(id, attachmentID string) (Attachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	attachment, ok := s.attachments[id][attachmentID]
	if !ok {
		return Attachment{}, fmt.Errorf("session %s holds no image %s", id, attachmentID)
	}
	return attachment, nil
}

func (s *memoryStore) Reply(id, _, text string) error { s.add(id, "agent", text); return nil }
func (s *memoryStore) Notice(id, text string) error   { s.add(id, "system", text); return nil }
func (s *memoryStore) SetRunning(id string, running bool) error {
	if s.onRunning != nil && running {
		s.onRunning()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running[id] = running
	return nil
}

func (s *memoryStore) replies(id string) []string {
	var out []string
	for _, message := range s.Transcript(id, 1000) {
		if message.Role != "user" {
			out = append(out, message.Text)
		}
	}
	return out
}

// bench is a manager over a real folder and a real agent process.
type bench struct {
	t       *testing.T
	m       *Manager
	store   *memoryStore
	project string
	log     string
	data    string
	settled chan error

	mu     sync.Mutex
	topics map[Topic]int
	// moments lists what was announced, as "name moment".
	moments []string
}

func newBench(t *testing.T, adjust func(*Config)) *bench {
	t.Helper()
	b := &bench{t: t, topics: map[Topic]int{}, settled: make(chan error, 64), data: t.TempDir()}
	b.log = filepath.Join(b.data, "prompts.log")
	for name, value := range agenttest.Env(b.log) {
		t.Setenv(name, value)
	}
	b.project = filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(b.project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.project, "roses.txt"), []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.store = &memoryStore{
		sessions: map[string]Session{}, messages: map[string][]Message{}, running: map[string]bool{},
	}
	for _, id := range []string{"s1", "s2"} {
		b.store.sessions[id] = Session{ID: id, Title: "Plant roses", ProjectRoot: b.project}
	}
	b.start(adjust)
	return b
}

// start builds a manager over the data of the bench, as a new daemon would.
func (b *bench) start(adjust func(*Config)) {
	b.t.Helper()
	cfg := Config{
		Store:    b.store,
		AgentFor: func(string) (acp.ProviderCapabilities, error) { return agenttest.Capabilities("tester") },
		Publish: func(topic Topic, _ string) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.topics[topic]++
		},
		Announce: func(_, agentName string, moment Moment) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.moments = append(b.moments, agentName+" "+string(moment))
		},
		ClientOptions: []acp.Option{acp.WithTempRoot(b.data)},
	}
	if adjust != nil {
		adjust(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		b.t.Fatal(err)
	}
	b.m = m
	b.t.Cleanup(func() { b.stop(m) })
}

func (b *bench) stop(m *Manager) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := m.Close(ctx); err != nil {
		b.t.Errorf("Close: %v", err)
	}
}

// send stores and delivers one user message the way the daemon does.
func (b *bench) send(id, text string) orchestrator.AgentDelivery {
	b.t.Helper()
	promptID := b.store.add(id, "user", text)
	delivery, err := b.m.Deliver(WithPromptID(b.t.Context(), promptID), orchestrator.SessionMessage{SessionID: id, Text: text})
	if err != nil {
		b.t.Fatalf("Deliver(%q): %v", text, err)
	}
	return delivery
}

func (b *bench) state(id string) State {
	b.t.Helper()
	state, err := b.m.State(id)
	if err != nil {
		b.t.Fatal(err)
	}
	return state
}

func (b *bench) wait(id, what string, ok func(State) bool) State {
	b.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		state := b.state(id)
		if ok(state) {
			return state
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting until %s: %+v, transcript %+v", what, state, b.store.Transcript(id, 100))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *bench) rest(id string) State {
	b.t.Helper()
	return b.wait(id, "the agent rests", func(s State) bool { return !s.Status.Busy() })
}

// ask sends one message and waits for the end of its turn.
func (b *bench) ask(id, text string) State {
	b.t.Helper()
	if delivery := b.send(id, text); delivery.State != orchestrator.DeliveryQueued {
		b.t.Fatalf("delivery = %+v", delivery)
	}
	return b.rest(id)
}

func (b *bench) prompts() []string {
	b.t.Helper()
	raw, err := os.ReadFile(b.log)
	if err != nil && !os.IsNotExist(err) {
		b.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func (b *bench) read(path string) string {
	b.t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.project, path))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(raw)
}

func TestAnAgentEditsTheProject(t *testing.T) {
	b := newBench(t, nil)
	state := b.ask("s1", "write roses.txt white")
	if state.Status != StatusIdle || state.AgentName != "Test Agent" || state.Draft != "" {
		t.Errorf("state = %+v", state)
	}
	if got := b.store.replies("s1"); len(got) != 1 || got[0] != "Editing roses.txt.\n\nDone." {
		t.Errorf("replies = %q", got)
	}
	if state.Turn == nil || len(state.Turn.Steps) != 1 || state.Turn.Status != protocol.TurnStatusCompleted {
		t.Fatalf("turn = %+v, want the one tool call, completed", state.Turn)
	}
	if err := state.Turn.Validate(); err != nil {
		t.Errorf("turn: %v", err)
	}
	if got := b.read("roses.txt"); got != "white\n" {
		t.Errorf("project file = %q", got)
	}
	if b.store.running["s1"] {
		t.Error("the session is still marked as running")
	}
}

func TestAReplyStreamsWhileTheAgentWorks(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "hang")
	state := b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	if state.Status != StatusRunning || state.Draft != "Thinking" {
		t.Errorf("state = %+v", state)
	}
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	state = b.rest("s1")
	if state.Status != StatusIdle || state.Error != "" {
		t.Errorf("a stopped session is %+v, want idle without an error", state)
	}
	if got := b.store.replies("s1"); fmt.Sprint(got) != "[Thinking You stopped Test Agent.]" {
		t.Errorf("transcript = %q", got)
	}
	if err := b.m.Cancel("s1"); !errors.Is(err, ErrNoTurn) {
		t.Errorf("Cancel of a resting session = %v, want ErrNoTurn", err)
	}
	// The same process goes on.
	b.ask("s1", "say still here")
	if got := b.store.replies("s1"); got[len(got)-1] != "still here" {
		t.Errorf("transcript = %q", got)
	}
}

func TestAnAgentThatIgnoresTheStopIsClosed(t *testing.T) {
	b := newBench(t, func(cfg *Config) { cfg.StopGrace = 100 * time.Millisecond })
	b.send("s1", "deaf")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Errorf("state = %+v", state)
	}
	b.ask("s1", "say back again")
	if got := b.store.replies("s1"); got[len(got)-1] != "back again" {
		t.Errorf("transcript = %q", got)
	}
}

func TestStopBeforeTheAgentIsUp(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "say never")
	b.send("s1", "say never either")
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	if state := b.rest("s1"); state.Status != StatusIdle || state.Error != "" {
		t.Errorf("state = %+v", state)
	}
	time.Sleep(50 * time.Millisecond)
	for _, reply := range b.store.replies("s1") {
		if strings.Contains(reply, "never") {
			t.Errorf("a stopped message was answered: %q", reply)
		}
	}
	b.ask("s1", "say now")
	if got := b.store.replies("s1"); got[len(got)-1] != "now" {
		t.Errorf("transcript = %q", got)
	}
}

// A stop finds a message whether it still waits or its turn has just begun: a
// worker never holds one that is neither.
func TestStopFindsEveryAcceptedMessage(t *testing.T) {
	b := newBench(t, nil)
	live, err := b.m.session("s1", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"say never", "say never either"} {
		if err := live.enqueue(queued{msg: orchestrator.SessionMessage{SessionID: "s1", Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	// The worker takes the first message and stands still on its way.
	entered, release := make(chan struct{}), make(chan struct{})
	b.store.onRunning = func() {
		b.store.onRunning = nil
		close(entered)
		<-release
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for live.next() {
		}
	}()
	<-entered
	if err := live.stop(false); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if state := live.state(); state.Status != StatusIdle || state.Error != "" {
		t.Errorf("state = %+v", state)
	}
	if got := fmt.Sprint(b.store.replies("s1")); strings.Contains(got, "never") {
		t.Errorf("a stopped message was answered: %s", got)
	}
	if err := live.stop(false); !errors.Is(err, ErrNoTurn) {
		t.Errorf("a second stop = %v, want ErrNoTurn", err)
	}
}

func TestTheUserAnswersTheAgent(t *testing.T) {
	b := newBench(t, nil)
	for _, choice := range []string{"once", "never"} {
		b.send("s1", "ask")
		state := b.wait("s1", "the question", func(s State) bool { return len(s.Permissions) == 1 })
		asked := state.Permissions[0]
		if state.Status != StatusAwaitingPermission || asked.Title != "Run a command" || asked.Detail != "make deploy" || len(asked.Choices) != 2 {
			t.Fatalf("state = %+v", state)
		}
		if err := b.m.Respond("s1", asked.ID, "made up"); !errors.Is(err, ErrUnknownPermission) {
			t.Errorf("an answer that was not offered = %v", err)
		}
		if err := b.m.Respond("s1", asked.ID, choice); err != nil {
			t.Fatal(err)
		}
		if err := b.m.Respond("s1", asked.ID, choice); !errors.Is(err, ErrUnknownPermission) {
			t.Errorf("a second answer = %v", err)
		}
		b.rest("s1")
		replies := b.store.replies("s1")
		if got := replies[len(replies)-1]; got != "answer: "+choice {
			t.Errorf("the agent heard %q, want %q", got, choice)
		}
	}
}

func TestStoppingClosesAnOpenQuestion(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "ask")
	b.wait("s1", "the question", func(s State) bool { return len(s.Permissions) == 1 })
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	if state := b.rest("s1"); len(state.Permissions) != 0 || state.Status != StatusIdle {
		t.Errorf("state = %+v", state)
	}
}

func TestAFailureIsExplainedAndTheNextMessageRetries(t *testing.T) {
	b := newBench(t, nil)
	state := b.ask("s1", "crash")
	if state.Status != StatusFailed || !strings.Contains(state.Error, "the model provider refused the key") {
		t.Fatalf("state = %+v, want the words of the agent", state)
	}
	if b.store.running["s1"] {
		t.Error("a failed session is still marked as running")
	}
	state = b.ask("s1", "say better")
	if state.Status != StatusIdle || state.Error != "" {
		t.Errorf("state = %+v", state)
	}
	if got := b.store.replies("s1"); fmt.Sprint(got) != "[better]" {
		t.Errorf("transcript = %q", got)
	}
}

func TestASignedOutAgentIsSentToSignIn(t *testing.T) {
	b := newBench(t, nil)
	t.Setenv(agenttest.EnvSignedOut, "1")
	want := "Test Agent is not signed in. Open it in a terminal to sign in, then send the message again."
	if state := b.ask("s1", "say hi"); state.Status != StatusFailed || state.Error != want {
		t.Errorf("state = %+v, want %q", state, want)
	}
}

func TestAFailedRunSaysWhatToDoAboutTheModel(t *testing.T) {
	b := newBench(t, nil)
	want := "WorkBee has no model or API key it can use. Pick a model in Settings, under Subscriptions or API Keys."
	state := b.ask("s1", "refuse model_not_configured anthropic: status 401: authentication_error: x-api-key header is required")
	if state.Status != StatusFailed || state.Error != want {
		t.Fatalf("state = %+v, want %q", state, want)
	}
	if got := b.store.replies("s1"); len(got) != 0 {
		t.Errorf("transcript = %q, want nothing said for a run that failed", got)
	}
	// The next message starts a fresh agent and the conversation goes on.
	state = b.ask("s1", "say better")
	if state.Status != StatusIdle || state.Error != "" {
		t.Errorf("state = %+v, want the next message to work", state)
	}
	if got := b.store.replies("s1"); fmt.Sprint(got) != "[better]" {
		t.Errorf("transcript = %q", got)
	}
}

func TestAFailedRunForAnotherReasonShowsTheShortReason(t *testing.T) {
	b := newBench(t, nil)
	want := "Anthropic: status 529: overloaded_error: Overloaded."
	state := b.ask("s1", "refuse run_failed anthropic: status 529: overloaded_error: Overloaded")
	if state.Status != StatusFailed || state.Error != want {
		t.Fatalf("state = %+v, want %q", state, want)
	}
}

func TestAnAgentsOwnErrorKeepsItsWording(t *testing.T) {
	b := newBench(t, nil)
	state := b.ask("s1", "refuse  something else entirely")
	if state.Status != StatusFailed {
		t.Fatalf("state = %+v, want a failed session", state)
	}
	if !strings.Contains(state.Error, "something else entirely") {
		t.Errorf("state error = %q, want the words of the agent", state.Error)
	}
}

func TestProblemsBeforeTheAgentStarts(t *testing.T) {
	b := newBench(t, func(cfg *Config) {
		cfg.AgentFor = func(string) (acp.ProviderCapabilities, error) {
			return acp.ProviderCapabilities{}, errors.New("no coding agent is installed")
		}
	})
	if state := b.ask("s1", "say hi"); state.Status != StatusFailed || state.Error != "No coding agent is installed." {
		t.Errorf("state = %+v", state)
	}
	b = newBench(t, nil)
	for root, want := range map[string]string{
		"":                                    "not registered any more",
		filepath.Join(b.project, "gone"):      "can not be opened",
		filepath.Join(b.project, "roses.txt"): "is not a folder",
	} {
		b.store.sessions["s1"] = Session{ID: "s1", ProjectRoot: root}
		if state := b.ask("s1", "say hi"); state.Status != StatusFailed || !strings.Contains(state.Error, want) {
			t.Errorf("project folder %q: state = %+v, want %q", root, state, want)
		}
	}
	if _, err := b.m.Deliver(t.Context(), orchestrator.SessionMessage{SessionID: "nobody", Text: "x"}); !errors.Is(err, orchestrator.ErrSessionInactive) {
		t.Errorf("message for an unknown session = %v", err)
	}
	if _, err := b.m.State("nobody"); !errors.Is(err, ErrUnknownSession) {
		t.Errorf("state of an unknown session = %v", err)
	}
}

func TestMessagesWaitTheirTurn(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "hang")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	// Another session is not held up.
	b.ask("s2", "say hello from two")
	accepted := 0
	for range queueCapacity + 3 {
		if b.send("s1", "say more").State == orchestrator.DeliveryQueued {
			accepted++
		}
	}
	if accepted != queueCapacity {
		t.Errorf("%d messages were accepted, want %d", accepted, queueCapacity)
	}
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	b.send("s1", "say one")
	b.send("s1", "say two")
	b.wait("s1", "both answers", func(s State) bool {
		replies := b.store.replies("s1")
		return !s.Status.Busy() && strings.HasSuffix(fmt.Sprint(replies), "one two]")
	})
}

func TestAConversationSurvivesARestart(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "write roses.txt white")
	conversation := b.store.sessions["s1"].ResumeID
	b.stop(b.m)
	b.start(nil)
	state := b.ask("s1", "say hello again")
	if got := b.store.replies("s1"); got[len(got)-1] != "hello again" {
		t.Errorf("transcript = %q, the replay must stay out of it", got)
	}
	if state.Turn != nil {
		t.Errorf("the turn holds the replay: %+v", state.Turn)
	}
	prompts := b.prompts()
	if len(prompts) != 2 || !strings.Contains(prompts[1], conversation) || !strings.HasSuffix(prompts[1], `"say hello again"`) {
		t.Errorf("prompts = %q, want the same conversation without a briefing", prompts)
	}
}

func TestALostConversationIsBriefedFromTheTranscript(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "say the roses are white")
	b.stop(b.m)
	stored := b.store.sessions["s1"]
	stored.ResumeID = "lost-1"
	b.store.sessions["s1"] = stored
	b.start(nil)
	b.ask("s1", "echo")
	replies := b.store.replies("s1")
	last := replies[len(replies)-1]
	if !strings.Contains(last, "Plant roses") || !strings.Contains(last, "agent: the roses are white") || !strings.HasSuffix(last, "\necho") {
		t.Errorf("prompt = %q", last)
	}
	if strings.Count(last, "echo") != 1 {
		t.Errorf("the new message is part of the briefing: %q", last)
	}
}

// The messages that wait behind the one being answered are no part of its past.
func TestABriefingEndsBeforeItsMessage(t *testing.T) {
	b := newBench(t, nil)
	plant := b.store.add("s1", "user", "plant them")
	b.store.add("s1", "agent", "planted")
	water := b.store.add("s1", "user", "water them")
	b.store.add("s1", "user", "cut them")
	live, err := b.m.session("s1", false)
	if err != nil {
		t.Fatal(err)
	}
	got := live.handoff(Session{Title: "Plant roses"}, water)
	if !strings.Contains(got, "planted") || strings.Contains(got, "water them") || strings.Contains(got, "cut them") {
		t.Errorf("briefing = %q", got)
	}
	if got := live.handoff(Session{Title: "Plant roses"}, plant); got != "" {
		t.Errorf("briefing of the first message = %q, want none", got)
	}
}

// The same words sent twice are two messages: the briefing cuts at the id of
// the message being answered, not at an earlier message that reads the same.
func TestABriefingCutsByIdNotByText(t *testing.T) {
	b := newBench(t, nil)
	first := b.store.add("s1", "user", "echo")
	b.store.add("s1", "agent", "echoed")
	second := b.store.add("s1", "user", "echo")
	live, err := b.m.session("s1", false)
	if err != nil {
		t.Fatal(err)
	}
	got := live.handoff(Session{Title: "Plant roses"}, second)
	if !strings.Contains(got, "echoed") || strings.Count(got, "user: echo") != 1 {
		t.Errorf("briefing = %q, want the first echo and its reply only", got)
	}
	if got := live.handoff(Session{Title: "Plant roses"}, first); got != "" {
		t.Errorf("briefing of the first message = %q, want none", got)
	}
}

func TestAnIdleAgentIsClosedAndComesBack(t *testing.T) {
	b := newBench(t, func(cfg *Config) { cfg.IdleTimeout = 50 * time.Millisecond })
	b.ask("s1", "say one")
	time.Sleep(400 * time.Millisecond)
	b.ask("s1", "say two")
	prompts := b.prompts()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %q", prompts)
	}
	first, second := strings.Fields(prompts[0]), strings.Fields(prompts[1])
	if first[0] == second[0] {
		t.Error("the idle process is still running")
	}
	if first[1] != second[1] {
		t.Errorf("the conversation changed from %s to %s", first[1], second[1])
	}
}

func TestALongReplyIsCutAndSaysSo(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "say "+strings.Repeat("蜂巢 ", 20_000))
	replies := b.store.replies("s1")
	if len(replies) != 1 || len(replies[0]) > 64<<10 || !strings.HasSuffix(replies[0], strings.TrimSpace(replyCut)) {
		t.Errorf("reply of %d bytes", len(replies[0]))
	}
}

func TestAQuietAgentStillAnswers(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "quiet")
	if got := b.store.replies("s1"); fmt.Sprint(got) != "[Test Agent finished without writing a reply.]" {
		t.Errorf("transcript = %q", got)
	}
}

func TestCloseEndsRunningTurnsAndRefusesMore(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "deaf")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	b.send("s1", "say never")
	b.stop(b.m)
	if b.store.running["s1"] {
		t.Error("the session is still marked as running")
	}
	delivery, err := b.m.Deliver(t.Context(), orchestrator.SessionMessage{SessionID: "s1", Text: "x"})
	if err != nil || delivery.State != orchestrator.DeliveryDenied {
		t.Errorf("delivery after Close = %+v, %v", delivery, err)
	}
}

// Closing one conversation stops its agent and leaves other sessions and the
// project alone.
func TestClosingOneSessionStopsItsRunningAgent(t *testing.T) {
	b := newBench(t, nil)
	roses := filepath.Join(b.project, "roses.txt")
	before, err := os.ReadFile(roses)
	if err != nil {
		t.Fatal(err)
	}
	b.send("s1", "deaf")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	b.send("s1", "say never")
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := b.m.CloseSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.State("s1"); !errors.Is(err, ErrUnknownSession) {
		t.Errorf("State after CloseSession = %v, want ErrUnknownSession", err)
	}
	if _, err := b.m.Deliver(WithPromptID(ctx, "later"), orchestrator.SessionMessage{SessionID: "s1", Text: "x"}); !errors.Is(err, orchestrator.ErrSessionInactive) {
		t.Errorf("Deliver after CloseSession = %v, want ErrSessionInactive", err)
	}
	after, err := os.ReadFile(roses)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("project file = %q, want unchanged %q", after, before)
	}
	b.ask("s2", "say still here")
	if got := b.store.replies("s2"); got[len(got)-1] != "still here" {
		t.Errorf("other session transcript = %q", got)
	}
}

// A sender that found the session before Close still gets an answer after it.
func TestAMessageThatOvertakesCloseIsRefused(t *testing.T) {
	b := newBench(t, nil)
	live, err := b.m.session("s1", true)
	if err != nil {
		t.Fatal(err)
	}
	b.stop(b.m)
	if err := live.enqueue(queued{msg: orchestrator.SessionMessage{SessionID: "s1", Text: "x"}}); !errors.Is(err, ErrClosed) {
		t.Errorf("enqueue after Close = %v, want ErrClosed", err)
	}
}

func TestStreamingUpdatesAreSpaced(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "say "+strings.Repeat("word ", 2000))
	time.Sleep(2 * stateInterval)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.topics[TopicState] == 0 || b.topics[TopicState] > 40 {
		t.Errorf("%d state updates for 2000 words", b.topics[TopicState])
	}
	if b.topics[TopicUpdated] == 0 {
		t.Errorf("topics = %v", b.topics)
	}
}

func TestAnAgentThatGivesUpIsNotSaidToBeStoppedByTheUser(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "ask strict")
	state := b.wait("s1", "the question", func(s State) bool { return len(s.Permissions) == 1 })
	if err := b.m.Respond("s1", state.Permissions[0].ID, "never"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	b.send("s1", "quit")
	b.rest("s1")
	if got := fmt.Sprint(b.store.replies("s1")); got != "[Test Agent ended its turn after you said no. Test Agent ended its turn.]" {
		t.Errorf("transcript = %s", got)
	}
}

// announced waits until the last moment is want: it is told after the session
// rests.
func (b *bench) announced(want string) {
	b.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		b.mu.Lock()
		moments := append([]string(nil), b.moments...)
		b.mu.Unlock()
		if len(moments) > 0 && moments[len(moments)-1] == want {
			return
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("announced %q, want %q last", moments, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAStoppedTurnThatStillFinishesIsStopped(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "late")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	b.announced("Test Agent " + string(MomentStopped))
}

func TestAnAgentThatNeverStartedHasAName(t *testing.T) {
	b := newBench(t, func(cfg *Config) {
		cfg.AgentFor = func(string) (acp.ProviderCapabilities, error) {
			return acp.ProviderCapabilities{}, errors.New("no coding agent is installed")
		}
	})
	b.ask("s1", "say hi")
	b.announced("The agent " + string(MomentFailed))
	b.store.sessions["s2"] = Session{ID: "s2", Agent: "gone", ProjectRoot: b.project}
	b.ask("s2", "say hi")
	b.announced("gone " + string(MomentFailed))
}

// TestAStopThatRanOutOfTimeIsStillWaitedFor covers a caller that gave up on an
// agent that would not stop: nobody starts another agent next to it, a second
// caller waits for the same end, and the session works again after it.
func TestAStopThatRanOutOfTimeIsStillWaitedFor(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "deaf")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	gone, giveUp := context.WithCancel(context.Background())
	giveUp()
	if err := b.m.CloseSession(gone, "s1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("CloseSession of a caller that gave up = %v", err)
	}
	b.m.ForgetSession("s1")
	if _, err := b.m.Deliver(t.Context(), orchestrator.SessionMessage{SessionID: "s1", Text: "x"}); !errors.Is(err, orchestrator.ErrSessionInactive) {
		t.Errorf("Deliver while the old agent still runs = %v, want ErrSessionInactive", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := b.m.CloseSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if b.store.running["s1"] {
		t.Error("the second caller did not wait for the agent")
	}
	b.m.ForgetSession("s1")
	b.ask("s1", "say back again")
	if got := b.store.replies("s1"); got[len(got)-1] != "back again" {
		t.Errorf("the transcript after the stop = %q", got)
	}
}
