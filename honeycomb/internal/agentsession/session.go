package agentsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// errQueueFull reports a message that found no room behind the running turn.
var errQueueFull = fmt.Errorf("%d messages already wait for this agent", queueCapacity)

const (
	// maxReplyBytes bounds one reply below what the transcript stores.
	maxReplyBytes = 60 << 10
	// maxDetailBytes bounds the detail of a permission question.
	maxDetailBytes = 4 << 10
	// handoffMessages is how many messages brief an agent that starts over.
	handoffMessages = 20
	// drainTimeout bounds the wait for the last events of a finished turn.
	drainTimeout = 2 * time.Second

	replyCut = "\n\n(The reply was too long and is cut here.)"
)

// session is the live side of one stored session.
type session struct {
	id string
	m  *Manager

	// wake tells the worker that a message waits.
	wake chan struct{}
	// working is guarded by the mutex of the manager.
	working bool

	mu sync.Mutex
	// queue holds the accepted messages that have not started. closed is set
	// once nothing reads it any more.
	queue  []orchestrator.SessionMessage
	closed bool
	status Status
	err    string
	agent  acp.ProviderCapabilities
	// turn is the running turn or the last one; active is set only while one
	// runs. A message leaves the queue in the same step that starts its turn, so
	// a stop finds every accepted message in one place or the other.
	turn      *turn
	active    bool
	notes     []string
	questions map[string]*question
	nextAsk   int
	dirty     bool

	// link is the live agent. Only the worker touches it.
	link *link
}

// link is one agent process with its open conversation.
type link struct {
	client    *acp.Client
	sessionID string
	// close ends the process.
	close func()
}

// turn is one answer of the agent as it unfolds.
type turn struct {
	id     string
	client *acp.Client
	// acpSession and acpTurn name the turn on the side of the agent.
	acpSession string
	acpTurn    string
	seen       int64
	moved      chan struct{}

	draft strings.Builder
	cut   bool
	// apart is set after the agent did something else than writing, so the next
	// text starts a paragraph of its own.
	apart bool
	group *protocol.TurnWorkGroup

	cancel  context.CancelFunc
	stopped bool
}

// question is one open permission request.
type question struct {
	order  int
	view   Permission
	answer chan string
}

func newSession(m *Manager, id string) *session {
	return &session{
		id: id, m: m, status: StatusIdle,
		wake:      make(chan struct{}, 1),
		questions: map[string]*question{},
	}
}

// enqueue accepts one message, or says why it can not.
func (s *session) enqueue(msg orchestrator.SessionMessage) error {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return ErrClosed
	case len(s.queue) >= queueCapacity:
		s.mu.Unlock()
		return errQueueFull
	}
	s.queue = append(s.queue, msg)
	if !s.status.Busy() {
		// Accepting is what the user waits for, so the session is busy from
		// here on and not only once the worker picked the message up.
		s.status, s.err = StatusStarting, ""
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	s.publish(TopicUpdated)
	return nil
}

// brief adds a line the next prompt starts with.
func (s *session) brief(note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, known := range s.notes {
		if known == note {
			return
		}
	}
	s.notes = append(s.notes, note)
}

func (s *session) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Busy()
}

// state copies the live side for a reader.
func (s *session) state() State {
	stored, _ := s.m.cfg.Store.Session(s.id)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := State{SessionID: s.id, Agent: stored.Agent, Status: s.status, Error: s.err}
	if s.agent.ID != "" {
		out.Agent, out.AgentName = s.agent.ID, displayName(s.agent)
	} else if stored.Agent != "" {
		if caps, err := s.m.cfg.AgentFor(stored.Agent); err == nil {
			out.AgentName = displayName(caps)
		}
	}
	if s.turn != nil {
		out.Turn, out.Draft = s.turn.view(s.id), s.turn.text()
	}
	open := make([]*question, 0, len(s.questions))
	for _, asked := range s.questions {
		open = append(open, asked)
	}
	sort.Slice(open, func(i, j int) bool { return open[i].order < open[j].order })
	for _, asked := range open {
		out.Permissions = append(out.Permissions, asked.view)
	}
	return out
}

func displayName(caps acp.ProviderCapabilities) string {
	if name := strings.TrimSpace(caps.DisplayName); name != "" {
		return name
	}
	return caps.ID
}

func (s *session) publish(topic Topic) { s.m.cfg.Publish(topic, s.id) }

// touch reports a change of the running turn, at most once per interval.
func (s *session) touch() {
	s.mu.Lock()
	if s.dirty {
		s.mu.Unlock()
		return
	}
	s.dirty = true
	s.mu.Unlock()
	time.AfterFunc(stateInterval, func() {
		s.mu.Lock()
		s.dirty = false
		s.mu.Unlock()
		if s.m.ctx.Err() == nil {
			s.publish(TopicState)
		}
	})
}

// setStatus moves the session on and tells every list about it.
func (s *session) setStatus(status Status, problem string) {
	s.mu.Lock()
	s.status, s.err = status, problem
	s.mu.Unlock()
	s.publish(TopicUpdated)
}

// work runs the turns of the session one after another and closes an agent
// that has had nothing to do for a while.
func (s *session) work() {
	idle := time.NewTimer(s.m.cfg.IdleTimeout)
	defer idle.Stop()
	defer s.hangUp()
	for {
		select {
		case <-s.m.ctx.Done():
			s.close()
			return
		case <-idle.C:
			s.hangUp()
		case <-s.wake:
			for s.m.ctx.Err() == nil && s.next() {
			}
			idle.Reset(s.m.cfg.IdleTimeout)
		}
	}
}

// close refuses further messages and settles the ones that wait.
func (s *session) close() {
	s.mu.Lock()
	s.closed = true
	dropped := s.takeQueue()
	s.mu.Unlock()
	settle(dropped, ErrClosed)
}

// takeQueue empties the queue. The caller holds the mutex, and settles what it
// got after letting go of it.
func (s *session) takeQueue() []orchestrator.SessionMessage {
	dropped := s.queue
	s.queue = nil
	return dropped
}

func settle(messages []orchestrator.SessionMessage, reason error) {
	for _, msg := range messages {
		msg.Settle(reason)
	}
}

// hangUp closes the agent process. The conversation resumes from its id.
func (s *session) hangUp() {
	if s.link == nil {
		return
	}
	s.link.close()
	s.link = nil
}

// next answers the oldest waiting message and reports whether there was one.
func (s *session) next() bool {
	ctx, cancel := context.WithCancel(s.m.ctx)
	defer cancel()
	s.mu.Lock()
	if len(s.queue) == 0 {
		s.mu.Unlock()
		return false
	}
	msg := s.queue[0]
	s.queue = s.queue[1:]
	current := &turn{
		id: fmt.Sprintf("%s:%d", s.id, s.m.cfg.Now().UnixNano()), cancel: cancel, moved: make(chan struct{}, 1),
	}
	s.turn, s.active = current, true
	s.status, s.err = StatusStarting, ""
	s.mu.Unlock()
	if err := s.m.cfg.Store.SetRunning(s.id, true); err != nil {
		s.finish(current, msg, err)
		return true
	}
	s.publish(TopicUpdated)
	s.finish(current, msg, s.answer(ctx, current, msg.Text))
	return true
}

// answer runs one turn up to the last word of the agent.
func (s *session) answer(ctx context.Context, current *turn, text string) error {
	prompt, err := s.prepare(ctx, text)
	if err != nil {
		return err
	}
	s.mu.Lock()
	current.client, current.acpSession = s.link.client, s.link.sessionID
	s.mu.Unlock()
	s.setStatus(StatusRunning, "")
	result, err := s.link.client.Prompt(ctx, s.link.sessionID, prompt)
	s.drain(current)
	if err != nil {
		// The next message starts a fresh process and resumes the
		// conversation, whatever state this one is in.
		s.hangUp()
		return err
	}
	if reason := strings.ToLower(strings.TrimSpace(result.StopReason)); reason == "cancelled" || reason == "canceled" {
		return ErrStopped
	} else if reason == "refusal" {
		return errors.New("the agent refused to continue")
	}
	return nil
}

// prepare brings the copy and the agent up and returns the prompt to send.
func (s *session) prepare(ctx context.Context, text string) (string, error) {
	stored, ok := s.m.cfg.Store.Session(s.id)
	if !ok {
		return "", ErrUnknownSession
	}
	ctx, cancel := context.WithTimeoutCause(ctx, s.m.cfg.StartTimeout,
		fmt.Errorf("the agent was not ready within %s", s.m.cfg.StartTimeout))
	defer cancel()
	prompt, err := s.bringUp(ctx, stored, text)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && context.Cause(ctx) != nil {
		return "", context.Cause(ctx)
	}
	return prompt, err
}

func (s *session) bringUp(ctx context.Context, stored Session, text string) (string, error) {
	caps, err := s.m.cfg.AgentFor(stored.Agent)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.agent = caps
	s.mu.Unlock()

	workspace, err := s.m.cfg.Workspaces.Open(ctx, s.id, stored.ProjectRoot)
	if err != nil {
		return "", err
	}
	refreshed, err := s.m.cfg.Workspaces.Refresh(ctx, s.id)
	if err != nil {
		return "", err
	}
	if refreshed {
		s.brief("The user changed files in the project since your last turn. Read a file again before you rely on it.")
	}

	if s.link != nil {
		select {
		case <-s.link.client.Done():
			s.hangUp()
		default:
		}
	}
	handoff := ""
	if s.link == nil {
		handoff, err = s.connect(ctx, caps, stored, workspace.Path, text)
		if err != nil {
			return "", err
		}
	}

	s.mu.Lock()
	notes := s.notes
	s.notes = nil
	s.mu.Unlock()
	var prompt strings.Builder
	prompt.WriteString(handoff)
	for _, note := range notes {
		prompt.WriteString("[HoneyComb] " + note + "\n")
	}
	if prompt.Len() > 0 {
		prompt.WriteString("\n")
	}
	prompt.WriteString(text)
	return prompt.String(), nil
}

// connect starts the agent and opens its conversation: the earlier one when
// the agent can resume it, or a new one that is briefed from the transcript.
func (s *session) connect(ctx context.Context, caps acp.ProviderCapabilities, stored Session, dir, text string) (handoff string, err error) {
	// The process outlives this turn, so it hangs on a context of its own.
	life, end := context.WithCancel(s.m.ctx)
	options := append([]acp.Option{
		acp.WithClock(s.m.cfg.Now),
		acp.WithEventHandler(s.observe),
		acp.WithPermissionHandler(s.ask),
	}, s.m.cfg.ClientOptions...)
	client, err := acp.Start(life, caps, acp.AgentProfile{ProviderID: caps.ID, WorkingDir: dir}, options...)
	if err != nil {
		end()
		return "", fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	live := &link{client: client, close: func() {
		_ = client.Close()
		end()
	}}
	defer func() {
		if err != nil {
			live.close()
		}
	}()
	if _, err := client.Initialize(ctx); err != nil {
		return "", fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	if stored.ResumeID != "" && stored.Agent == caps.ID && caps.SupportsSessionLoad {
		if resumed, err := client.LoadSession(ctx, stored.ResumeID); err == nil {
			live.sessionID = resumed
		} else if ctx.Err() != nil {
			return "", err
		}
		// An agent that lost the conversation starts a new one below.
	}
	if live.sessionID == "" {
		if live.sessionID, err = client.NewSession(ctx); err != nil {
			return "", fmt.Errorf("open a conversation with %s: %w", displayName(caps), err)
		}
		handoff = s.handoff(stored, text)
	}
	if err := s.m.cfg.Store.Bind(s.id, caps.ID, live.sessionID); err != nil {
		return "", err
	}
	s.link = live
	return handoff, nil
}

// handoff renders the conversation before the message with text for an agent
// that does not know it.
func (s *session) handoff(stored Session, text string) string {
	// Messages that wait behind this one are in the transcript already.
	messages := s.m.cfg.Store.Transcript(s.id, handoffMessages+1+queueCapacity)
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == client.SessionRoleUser && messages[i].Text == text {
			messages = messages[:i]
			break
		}
	}
	if len(messages) == 0 {
		return ""
	}
	messages = messages[max(0, len(messages)-handoffMessages):]
	earlier := make([]acp.HandoffMessage, 0, len(messages))
	for _, message := range messages {
		earlier = append(earlier, acp.HandoffMessage{Role: message.Role, Text: message.Text})
	}
	return acp.BuildHandoffPrompt(acp.SessionSnapshot{Goal: stored.Title, LastMessages: earlier}) + "\n"
}

// observe folds one event of the agent into the running turn. The client calls
// it in order from one goroutine.
func (s *session) observe(event protocol.AgentStreamEvent) {
	s.mu.Lock()
	current := s.turn
	// Events outside a turn are the replay of a resumed conversation, which the
	// transcript holds already.
	if !s.active || current.client == nil || event.TurnID == "" || event.SessionID != current.acpSession ||
		(current.acpTurn != "" && event.TurnID != current.acpTurn) {
		s.mu.Unlock()
		return
	}
	current.acpTurn = event.TurnID
	current.seen = event.Seq
	if event.Kind == protocol.StreamEventText {
		current.write(event.Text)
	} else {
		current.apart = true
	}
	if group, ok := current.client.Aggregator().Snapshot(event.SessionID, event.TurnID); ok {
		current.group = &group
	}
	s.mu.Unlock()
	select {
	case current.moved <- struct{}{}:
	default:
	}
	s.touch()
}

// drain waits until every event the agent sent during the turn was folded in:
// the answer to the prompt can overtake the last words of the reply.
func (s *session) drain(current *turn) {
	last := current.client.Normalizer().Seq(current.acpSession)
	deadline := time.NewTimer(drainTimeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		done := current.seen >= last
		s.mu.Unlock()
		if done {
			break
		}
		select {
		case <-current.moved:
		case <-deadline.C:
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current.acpTurn == "" {
		return
	}
	if group, ok := current.client.Aggregator().Snapshot(current.acpSession, current.acpTurn); ok {
		current.group = &group
	}
}

// finish stores the outcome of a turn and settles its message.
func (s *session) finish(current *turn, msg orchestrator.SessionMessage, err error) {
	s.mu.Lock()
	stopped := current.stopped
	reply, name := strings.TrimSpace(current.text()), displayName(s.agent)
	s.mu.Unlock()
	if stopped && err != nil {
		err = ErrStopped
	}
	if s.m.ctx.Err() != nil {
		err = ErrClosed
	}

	var stored error
	if reply != "" {
		stored = s.m.cfg.Store.Reply(s.id, name, reply)
	} else if err == nil {
		stored = s.m.cfg.Store.Notice(s.id, name+" finished without writing a reply.")
	}
	if errors.Is(err, ErrStopped) {
		stored = errors.Join(stored, s.m.cfg.Store.Notice(s.id, "You stopped "+name+"."))
	}
	if err == nil {
		err = stored
	}
	if runErr := s.m.cfg.Store.SetRunning(s.id, false); err == nil {
		err = runErr
	}

	status, problem := StatusIdle, ""
	if err != nil && !errors.Is(err, ErrStopped) && !errors.Is(err, ErrClosed) {
		status, problem = StatusFailed, sentence(err)
	}
	s.mu.Lock()
	if stored == nil {
		// The transcript holds the reply now.
		current.draft.Reset()
	}
	if status == StatusIdle && len(s.queue) > 0 {
		status = StatusStarting
	}
	s.status, s.err, s.active = status, problem, false
	s.mu.Unlock()
	msg.Settle(err)
	s.publish(TopicUpdated)
	s.publish(TopicChanges)
}

// sentence renders an error the way a person reads it.
func sentence(err error) string {
	text := strings.TrimSpace(err.Error())
	if text == "" {
		return "The agent failed without saying why."
	}
	first, size := utf8.DecodeRuneInString(text)
	text = strings.ToUpper(string(first)) + text[size:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}

// stop ends the running turn. The agent is asked first; a process that does
// not listen is closed.
func (s *session) stop() error {
	s.mu.Lock()
	dropped := s.takeQueue()
	defer settle(dropped, ErrStopped)
	current := s.turn
	if !s.active {
		if len(dropped) == 0 {
			s.mu.Unlock()
			return ErrNoTurn
		}
		s.status = StatusIdle
		s.mu.Unlock()
		s.publish(TopicUpdated)
		return nil
	}
	first := !current.stopped
	current.stopped = true
	client, acpSession := current.client, current.acpSession
	s.mu.Unlock()
	if !first {
		return nil
	}
	if client == nil {
		// Still starting: there is no turn to end politely.
		current.cancel()
		return nil
	}
	if err := client.Cancel(s.m.ctx, acpSession); err != nil {
		current.cancel()
		return nil
	}
	time.AfterFunc(s.m.cfg.StopGrace, current.cancel)
	return nil
}

// ask puts one question of the agent to the user and waits for the answer.
func (s *session) ask(ctx context.Context, request acp.PermissionRequest) acp.PermissionDecision {
	asked := &question{answer: make(chan string, 1), view: Permission{Title: questionTitle(request), Detail: questionDetail(request)}}
	for _, choice := range request.Choices {
		name := choice.Name
		if strings.TrimSpace(name) == "" {
			name = choice.ID
		}
		asked.view.Choices = append(asked.view.Choices, Choice{ID: choice.ID, Name: name, Kind: choice.Kind})
	}
	if len(asked.view.Choices) == 0 {
		// Nothing can be answered, so nothing is allowed.
		return acp.PermissionDecision{}
	}
	s.mu.Lock()
	if !s.active || s.turn.stopped {
		s.mu.Unlock()
		return acp.PermissionDecision{}
	}
	s.nextAsk++
	asked.order = s.nextAsk
	asked.view.ID = fmt.Sprintf("ask-%d", s.nextAsk)
	s.questions[asked.view.ID] = asked
	s.status = StatusAwaitingPermission
	s.mu.Unlock()
	s.publish(TopicUpdated)

	choice := ""
	select {
	case choice = <-asked.answer:
	case <-ctx.Done():
	}
	s.mu.Lock()
	delete(s.questions, asked.view.ID)
	if len(s.questions) == 0 && s.status == StatusAwaitingPermission {
		s.status = StatusRunning
	}
	s.mu.Unlock()
	s.publish(TopicUpdated)
	for _, offered := range asked.view.Choices {
		if offered.ID == choice {
			return acp.PermissionDecision{
				OptionID: choice,
				Approve:  offered.Kind != acp.PermissionKindRejectOnce && offered.Kind != acp.PermissionKindRejectAlways,
			}
		}
	}
	return acp.PermissionDecision{}
}

// respond hands the user's choice to the waiting question.
func (s *session) respond(permissionID, choiceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked, ok := s.questions[permissionID]
	if !ok {
		return ErrUnknownPermission
	}
	for _, offered := range asked.view.Choices {
		if offered.ID == choiceID {
			select {
			case asked.answer <- choiceID:
				// The question leaves the screen with its answer, not when the
				// agent got around to reading it.
				delete(s.questions, permissionID)
				if len(s.questions) == 0 && s.status == StatusAwaitingPermission {
					s.status = StatusRunning
				}
				return nil
			default:
				return ErrUnknownPermission
			}
		}
	}
	return ErrUnknownPermission
}

func questionTitle(request acp.PermissionRequest) string {
	for _, title := range []string{request.Title, request.ToolName} {
		if title = oneLine(title); title != "" {
			return title
		}
	}
	return "The agent asks for permission"
}

// questionDetail shows what the agent wants to do: the input of the tool as
// the agent reported it. Everything in it is shown, so an answer never covers
// something the user could not see.
func questionDetail(request acp.PermissionRequest) string {
	var toolCall struct {
		RawInput map[string]any `json:"rawInput"`
	}
	if json.Unmarshal(request.Payload, &toolCall) != nil || len(toolCall.RawInput) == 0 {
		return ""
	}
	input := toolCall.RawInput
	detail := ""
	if command, ok := input["command"].(string); ok && command != "" {
		// A command reads best as it would be typed.
		detail = command
		delete(input, "command")
	}
	if len(input) > 0 {
		raw, err := json.MarshalIndent(input, "", "  ")
		if err != nil {
			return detail
		}
		detail = strings.TrimSpace(detail + "\n" + string(raw))
	}
	if len(detail) > maxDetailBytes {
		detail = strings.ToValidUTF8(detail[:maxDetailBytes], "") + "\n(cut: the request is longer than what is shown)"
	}
	return detail
}

// write adds text to the reply; the caller holds the lock of the session.
func (t *turn) write(text string) {
	if text == "" || t.cut {
		return
	}
	if t.apart && t.draft.Len() > 0 {
		t.draft.WriteString("\n\n")
	}
	t.apart = false
	if room := maxReplyBytes - t.draft.Len(); len(text) > room {
		if room > 0 {
			t.draft.WriteString(strings.ToValidUTF8(text[:room], ""))
		}
		t.cut = true
		return
	}
	t.draft.WriteString(text)
}

// text is the reply so far; the caller holds the lock of the session.
func (t *turn) text() string {
	if t.cut && t.draft.Len() > 0 {
		return t.draft.String() + replyCut
	}
	return t.draft.String()
}

// view is the work of the turn for a shell; the caller holds the lock of the
// session. The reply is left out, because the draft carries it, and the ids
// name the Studio session instead of the agent's own.
func (t *turn) view(sessionID string) *protocol.TurnWorkGroup {
	if t.group == nil {
		return nil
	}
	group := *t.group
	group.ID, group.SessionID = t.id, sessionID
	group.Steps = make([]protocol.TurnWorkStep, 0, len(t.group.Steps))
	for _, step := range t.group.Steps {
		if step.Kind != string(protocol.StreamEventText) {
			group.Steps = append(group.Steps, step)
		}
	}
	if len(group.Steps) == 0 && len(group.SubagentResults) == 0 {
		return nil
	}
	return &group
}
