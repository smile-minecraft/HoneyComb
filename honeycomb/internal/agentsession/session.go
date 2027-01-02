package agentsession

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// WorkGroupStore is an optional extension of Store that persists completed,
// failed, or stopped turn work groups across daemon restarts.
type WorkGroupStore interface {
	RecordWorkGroup(sessionID string, group protocol.TurnWorkGroup) error
	WorkGroups(sessionID string, limit int) []protocol.TurnWorkGroup
}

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
	// resets holds the callers that want the conversation to start over; the
	// worker answers each of them once the old one is gone. A waiter is
	// registered under the mutex and before the turn that is going away is
	// stopped, so the worker finds it waiting rather than the next message.
	resets []chan error
	// evicts holds the callers that want the agent process of this session let
	// go while it rests; the worker answers each of them once it let it go or
	// found there was nothing to let go. A waiter is registered under the
	// mutex, like a reset, so the worker sees it waiting.
	evicts []chan bool
	// working is guarded by the mutex of the manager.
	working bool
	// ctx lives as long as the session and is canceled when the session is
	// dropped; done closes when the worker returns.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu sync.Mutex
	// queue holds the accepted messages that have not started. closed is set
	// once nothing reads it any more.
	queue  []queued
	closed bool
	status Status
	err    string
	agent  acp.ProviderCapabilities
	// imagesOK is what the last handshake of the agent of this session said
	// about image prompts. It outlives the agent process, so a message that
	// carries images is refused before it is stored once the agent said no.
	imagesOK bool
	// imagesKnown is set once a handshake of this session answered the question.
	imagesKnown bool
	// turn is the running turn or the last one; active is set only while one
	// runs. A message leaves the queue in the same step that starts its turn, so
	// a stop finds every accepted message in one place or the other.
	turn   *turn
	active bool
	// outcome is how the last turn ended.
	outcome   Moment
	questions map[string]*question
	nextAsk   int
	dirty     bool
	// lastActiveAt is when this session last had work: a message was accepted,
	// a turn started or ended, a question was answered. The session that has
	// been quiet longest is the first whose process goes.
	lastActiveAt time.Time

	// prelude and systemPrompt are what the launch of the live process asks to
	// be said before the first message of its conversation, and preludePending
	// tells that the message has yet to say it. None of it is ever stored.
	prelude        string
	systemPrompt   string
	preludePending bool
	// readOnly is what the launch of the live process says about changing
	// anything: a conversation that may not is never asked a question the user
	// could only answer with no.
	readOnly bool

	// idleTimeout is how long the process of this session survives without
	// work, as the launch of the live process asked for it; zero keeps the
	// timeout of the manager.
	idleTimeout time.Duration
	// processUp tells that link holds a live process. Only the worker writes
	// it, under the mutex, so another goroutine knows a process is there
	// without touching link itself.
	processUp bool

	// carried is the partial reply of the turn a steer cut short, waiting for
	// the message that goes on with the conversation.
	carried string

	// link is the live agent. Only the worker touches it.
	link *link
}

// queued is one accepted message and the stored transcript message it came
// from, so a handoff cuts the conversation by id instead of matching text.
type queued struct {
	msg      orchestrator.SessionMessage
	promptID string
	// dispatched is set for a message of the conversation that handed this one
	// out. Every other message is the user's.
	dispatched bool
	// steered is set for the message a steer put in front of everything that
	// waited behind the turn it cut short.
	steered bool
	// carried is the partial reply of the turn that was cut short for this
	// message. The transcript holds that reply after the message it answers, so
	// an agent that can not resume the conversation is briefed with it directly.
	carried string
}

type promptIDKey struct{}

// WithPromptID tags a delivery context with the stored transcript message id
// the message was written as.
func WithPromptID(ctx context.Context, id string) context.Context {
	if id == "" || ctx == nil {
		return ctx
	}
	return context.WithValue(ctx, promptIDKey{}, id)
}

func promptIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(promptIDKey{}).(string)
	return id
}

type dispatchedKey struct{}

// WithDispatched tags a delivery context: the message was written by the
// conversation that handed this one out, not by the user.
func WithDispatched(ctx context.Context) context.Context {
	return context.WithValue(ctx, dispatchedKey{}, true)
}

func dispatchedFrom(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	dispatched, _ := ctx.Value(dispatchedKey{}).(bool)
	return dispatched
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
	// steered is set once the turn was cut short to hand the conversation a
	// steering message instead.
	steered bool
	// kept is set once the partial reply of this turn was written into the
	// transcript before the process went, so it is not written twice.
	kept bool
	// dispatched is that of the message the turn answers.
	dispatched bool
	// rejected is set once the user turned a question of the agent down.
	rejected bool
}

// question is one open permission request.
type question struct {
	order  int
	view   Permission
	answer chan string
}

func newSession(m *Manager, id string) *session {
	ctx, cancel := context.WithCancel(m.ctx)
	return &session{
		id: id, m: m, status: StatusIdle,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		wake:         make(chan struct{}, 1),
		questions:    map[string]*question{},
		lastActiveAt: m.cfg.Now(),
	}
}

// enqueue accepts one message, or says why it can not.
func (s *session) enqueue(item queued) error {
	s.mu.Lock()
	switch {
	case item.dispatched && s.usersTurn():
		s.mu.Unlock()
		return ErrUsersTurn
	case s.closed:
		s.mu.Unlock()
		return ErrClosed
	case len(s.queue) >= queueCapacity:
		s.mu.Unlock()
		return errQueueFull
	}
	s.queue = append(s.queue, item)
	s.lastActiveAt = s.m.cfg.Now()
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

// usersTurn reports whether the user wrote the message that is being answered,
// or one that waits behind it. The caller holds the mutex.
func (s *session) usersTurn() bool {
	if s.active && !s.turn.dispatched {
		return true
	}
	return slices.ContainsFunc(s.queue, func(item queued) bool { return !item.dispatched })
}

// state copies the live side for a reader.
func (s *session) state() State {
	stored, _ := s.m.cfg.Store.Session(s.id)
	s.mu.Lock()
	out := State{SessionID: s.id, Agent: stored.Agent, Status: s.status, Error: s.err,
		Outcome: s.outcome, UsersTurn: s.usersTurn(), Stopping: s.active && s.turn.stopped}
	if s.agent.ID != "" {
		out.Agent, out.AgentName = s.agent.ID, displayName(s.agent)
	} else if caps, err := s.m.cfg.AgentFor(stored.Agent); err == nil {
		// A session without an agent gets the default one, and is said to
		// start that one before the process is up.
		out.AgentName = displayName(caps)
	}
	if s.turn != nil {
		out.Turn, out.Draft = s.turn.view(s.id), s.turn.text()
	}
	open := make([]*question, 0, len(s.questions))
	for _, asked := range s.questions {
		open = append(open, asked)
	}
	s.mu.Unlock()
	sort.Slice(open, func(i, j int) bool { return open[i].order < open[j].order })
	for _, asked := range open {
		out.Permissions = append(out.Permissions, asked.view)
	}
	if out.Turn == nil {
		if wgs, ok := s.m.cfg.Store.(WorkGroupStore); ok {
			if groups := wgs.WorkGroups(s.id, 1); len(groups) > 0 {
				last := groups[len(groups)-1]
				out.Turn = &last
			}
		}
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

// agentName is what the user knows the agent of the session as.
func (s *session) agentName() string {
	s.mu.Lock()
	agent := s.agent
	s.mu.Unlock()
	if agent.ID != "" {
		return displayName(agent)
	}
	// The process is not up yet, or never came up.
	stored, _ := s.m.cfg.Store.Session(s.id)
	if caps, err := s.m.cfg.AgentFor(stored.Agent); err == nil {
		return displayName(caps)
	}
	if stored.Agent != "" {
		return stored.Agent
	}
	return "The agent"
}

// announce reports a moment of the running turn.
func (s *session) announce(moment Moment) {
	s.m.cfg.Announce(s.id, s.agentName(), moment)
}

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
		if s.ctx.Err() == nil {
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

// work runs the turns of the session one after another, starts the
// conversation over when a caller asks for that, lets the agent process go
// when a caller asks for that, and closes an agent that has had nothing to do
// for a while. The worker is the only goroutine that starts or closes a
// process, so every such request travels the channel it listens on.
func (s *session) work() {
	idle := time.NewTimer(s.idleFor())
	defer idle.Stop()
	defer s.hangUp()
	for {
		select {
		case <-s.ctx.Done():
			s.close()
			return
		case <-idle.C:
			s.hangUp()
		case <-s.wake:
			// A caller that wants the resting process let go is answered
			// before the worker picks up work, so the answer says what the
			// session held when it was asked.
			s.takeEvict()
			for s.ctx.Err() == nil && s.serve() {
			}
			idle.Reset(s.idleFor())
		}
	}
}

// close refuses further messages and settles the ones that wait.
func (s *session) close() {
	s.mu.Lock()
	s.closed = true
	dropped := s.takeQueue()
	waiters := s.resets
	s.resets = nil
	s.mu.Unlock()
	settle(dropped, ErrClosed)
	for _, done := range waiters {
		done <- ErrClosed
	}
}

// takeQueue empties the queue. The caller holds the mutex, and settles what it
// got after letting go of it.
func (s *session) takeQueue() []queued {
	dropped := s.queue
	s.queue = nil
	// What a steer carried goes with the message it belonged to.
	s.carried = ""
	return dropped
}

func settle(messages []queued, reason error) {
	for _, item := range messages {
		item.msg.Settle(reason)
	}
}

// hangUp closes the agent process. Nothing of what was said is lost with it:
// the conversation resumes from its id, or is briefed from the transcript by
// an agent that can not.
func (s *session) hangUp() {
	if s.link == nil {
		return
	}
	s.link.close()
	s.link = nil
	s.setProcessUp(false)
}

// keepProgress keeps what a turn that ended badly already said. The partial
// reply goes into the transcript before the process is torn down, and the id of
// the conversation it was said in stays bound to the session, so the message
// that comes next picks the conversation up through session/load where the
// agent can resume it, and is briefed with the transcript where it can not.
func (s *session) keepProgress(current *turn) error {
	s.mu.Lock()
	draft, kept := strings.TrimSpace(current.text()), current.kept
	s.mu.Unlock()
	var replyErr error
	if draft != "" && !kept {
		if err := s.m.cfg.Store.Reply(s.id, s.agentName(), draft); err != nil {
			replyErr = err
		} else {
			s.mu.Lock()
			current.kept = true
			s.mu.Unlock()
		}
	}
	// The conversation the process held is the one the next message resumes,
	// so its id stays bound even when the store lost it or no text streamed yet.
	if s.link != nil && s.link.sessionID != "" {
		if stored, ok := s.m.cfg.Store.Session(s.id); ok && stored.ResumeID != s.link.sessionID {
			if err := s.m.cfg.Store.Bind(s.id, stored.Agent, s.link.sessionID); err != nil && replyErr == nil {
				return err
			}
		}
	}
	return replyErr
}

// next answers the oldest waiting message and reports whether there was one.
func (s *session) next() bool {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.mu.Lock()
	if len(s.queue) == 0 {
		s.mu.Unlock()
		return false
	}
	item := s.queue[0]
	s.queue = s.queue[1:]
	if s.carried != "" {
		// Only the message a steer put in front goes on with the partial reply
		// of the turn that was cut short; anything else drops it, so a reply of
		// a turn that is gone never reaches a message of its own.
		if item.steered {
			item.carried, s.carried = s.carried, ""
		} else {
			s.carried = ""
		}
	}
	current := &turn{
		id: fmt.Sprintf("%s:%d", s.id, s.m.cfg.Now().UnixNano()), cancel: cancel, moved: make(chan struct{}, 1),
		dispatched: item.dispatched,
	}
	s.turn, s.active = current, true
	s.status, s.err = StatusStarting, ""
	s.lastActiveAt = s.m.cfg.Now()
	s.mu.Unlock()
	if err := s.m.cfg.Store.SetRunning(s.id, true); err != nil {
		s.finish(current, item.msg, err)
		return true
	}
	s.publish(TopicUpdated)
	s.announce(MomentStarted)
	s.finish(current, item.msg, s.answer(ctx, current, item.msg, item.promptID, item.carried))
	return true
}

// answer runs one turn up to the last word of the agent.
func (s *session) answer(ctx context.Context, current *turn, msg orchestrator.SessionMessage, promptID, carried string) error {
	prompt, err := s.prepare(ctx, msg.Text, promptID, carried)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if current.stopped {
		// The stop found the turn before its prompt went out, so the agent was
		// given nothing that would have to be taken back.
		s.mu.Unlock()
		return ErrStopped
	}
	current.client, current.acpSession = s.link.client, s.link.sessionID
	s.mu.Unlock()
	s.setStatus(StatusRunning, "")
	result, err := s.sendPrompt(ctx, prompt, msg.Attachments)
	s.drain(current)
	if err != nil {
		// What the turn already said is kept before the process goes, so the
		// message that comes next picks the conversation up with it instead of
		// starting from nothing.
		s.keepProgress(current)
		// The next message starts a fresh process and resumes the
		// conversation, whatever state this one is in.
		s.hangUp()
		if errors.Is(err, acp.ErrImagesUnsupported) {
			// The agent said in its handshake that it takes no images. The
			// message fails instead of reaching it without them.
			return fmt.Errorf("%s does not accept images in a prompt", displayName(s.agentCaps()))
		}
		return err
	}
	if reason := strings.ToLower(strings.TrimSpace(result.StopReason)); reason == "cancelled" || reason == "canceled" {
		return ErrStopped
	} else if reason == "refusal" {
		return errors.New("the agent refused to continue")
	}
	return nil
}

// sendPrompt answers the prompt of one turn with the files the message
// carries. A message without files stays a text prompt.
func (s *session) sendPrompt(ctx context.Context, prompt string, attachments []orchestrator.SessionAttachment) (acp.PromptResult, error) {
	if len(attachments) == 0 {
		return s.link.client.Prompt(ctx, s.link.sessionID, prompt)
	}
	files, err := s.promptFiles(attachments)
	if err != nil {
		return acp.PromptResult{}, err
	}
	return s.link.client.PromptWithAttachments(ctx, s.link.sessionID, prompt, files)
}

// promptFiles reads the stored bytes of the files of one message. The message
// carries only their ids, so the files of a message that waited in the queue
// or outlived its agent process are read when the turn starts. The name on the
// message wins over the name stored with the bytes, because two messages may
// share one content id and still have been sent under different names.
func (s *session) promptFiles(attachments []orchestrator.SessionAttachment) ([]acp.PromptAttachment, error) {
	files := make([]acp.PromptAttachment, 0, len(attachments))
	for _, attachment := range attachments {
		stored, err := s.m.cfg.Store.Attachment(s.id, attachment.ID)
		if err != nil {
			return nil, fmt.Errorf("read an image of this message: %w", err)
		}
		name := stored.Name
		if attachment.Name != "" {
			name = attachment.Name
		}
		mime := stored.MIMEType
		if mime == "" {
			mime = attachment.MIMEType
		}
		kind := stored.Kind
		if kind == "" {
			kind = acp.KindOfMIME(mime)
		}
		files = append(files, acp.PromptAttachment{
			Name: name, MIMEType: mime, Kind: kind, Data: stored.Data, Path: stored.Path,
		})
	}
	return files, nil
}

// prepare brings the agent up and returns the prompt to send.
func (s *session) prepare(ctx context.Context, text, promptID, carried string) (string, error) {
	stored, ok := s.m.cfg.Store.Session(s.id)
	if !ok {
		return "", ErrUnknownSession
	}
	ctx, cancel := context.WithTimeoutCause(ctx, s.m.cfg.StartTimeout,
		fmt.Errorf("the agent was not ready within %s", s.m.cfg.StartTimeout))
	defer cancel()
	prompt, err := s.bringUp(ctx, stored, text, promptID, carried)
	return prompt, notReady(ctx, err)
}

// notReady says which deadline an agent missed instead of only that it did.
// When the start deadline kills a child process mid-write, the transport can
// return a broken-pipe error that does not wrap context.DeadlineExceeded, so
// check the expired context as well.
func notReady(ctx context.Context, err error) error {
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) && context.Cause(ctx) != nil {
		return context.Cause(ctx)
	}
	return err
}

func (s *session) bringUp(ctx context.Context, stored Session, text, promptID, carried string) (string, error) {
	caps, err := s.m.cfg.AgentFor(stored.Agent)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.agent = caps
	s.mu.Unlock()

	if s.link != nil {
		select {
		case <-s.link.client.Done():
			s.hangUp()
		default:
		}
	}
	handoff := ""
	if s.link == nil {
		handoff, err = s.connect(ctx, caps, stored, promptID, carried)
		if err != nil {
			return "", err
		}
	}
	if err := s.configure(ctx, caps, stored); err != nil {
		return "", err
	}
	return s.turnPrompt(handoff, text), nil
}

// checkFolder reports a project whose folder an agent can not work in.
func checkFolder(root string) error {
	if root == "" {
		return errors.New("the project of this session is not registered any more")
	}
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("the project folder can not be opened: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the project folder can not be opened: %s is not a folder", root)
	}
	return nil
}

// connect starts the agent and opens its conversation: the earlier one when
// the agent can resume it, or a new one that is briefed from the transcript.
func (s *session) connect(ctx context.Context, caps acp.ProviderCapabilities, stored Session, promptID, carried string) (handoff string, err error) {
	launch, err := s.m.cfg.LaunchFor(ctx, stored.runBy(caps))
	if err != nil {
		return "", err
	}
	ended := launch.ended()
	defer func() {
		if err != nil {
			ended()
		}
	}()
	if err := checkFolder(launch.WorkingDir); err != nil {
		return "", err
	}
	// What the launch says about changing anything holds for the process this
	// opens, whether it opens a conversation or picks one up.
	s.rememberReadOnly(launch.ReadOnly)
	// How long the process may rest is what this launch asks for, so a
	// conversation worked in often keeps it and one used once lets it go.
	s.rememberIdleTimeout(launch.IdleTimeout)
	// The process outlives this turn, so it hangs on a context of its own.
	life, end := context.WithCancel(s.ctx)
	options := append([]acp.Option{
		acp.WithClock(s.m.cfg.Now),
		acp.WithEventHandler(s.observe),
		acp.WithPermissionHandler(s.ask),
		acp.WithSecrets(launch.Secrets...),
	}, s.m.cfg.ClientOptions...)
	client, err := acp.Start(life, caps, launch.profile(caps.ID), options...)
	if err != nil {
		end()
		return "", fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	// A process that ends by itself is only noticed with the next message, so
	// what the launch was given is taken back here.
	go func() {
		<-client.Done()
		ended()
	}()
	live := &link{client: client, close: func() {
		_ = client.Close()
		end()
		ended()
	}}
	defer func() {
		if err != nil {
			live.close()
		}
	}()
	handshake, err := client.Initialize(ctx)
	if err != nil {
		return "", fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	s.rememberImages(handshake.AgentCapabilities.PromptCapabilities.Image)
	if stored.ResumeID != "" && stored.Agent == caps.ID && caps.SupportsSessionLoad {
		if resumed, err := client.LoadSession(ctx, stored.ResumeID); err == nil {
			live.sessionID = resumed
		} else if ctx.Err() != nil {
			return "", err
		}
		// An agent that lost the conversation starts a new one below.
	}
	opened := false
	if live.sessionID == "" {
		if live.sessionID, err = client.NewSession(ctx); err != nil {
			return "", fmt.Errorf("open a conversation with %s: %w", displayName(caps), err)
		}
		handoff = s.handoffWith(stored, promptID, carried)
		opened = true
	}
	if err := s.m.cfg.Store.Bind(s.id, caps.ID, live.sessionID); err != nil {
		return "", err
	}
	// A conversation opened here hears the prelude of its launch with the
	// message that opens it; a resumed one heard it when it was opened.
	s.rememberPrelude(launch, opened)
	s.link = live
	s.setProcessUp(true)
	return handoff, nil
}

// configure brings the options of the live conversation in line with what the
// user picked. It runs before every turn, so a pick made between two messages
// reaches the agent without starting it again.
func (s *session) configure(ctx context.Context, caps acp.ProviderCapabilities, stored Session) error {
	options, err := s.link.configure(ctx, caps, stored.Options)
	if err != nil {
		return err
	}
	s.m.cfg.OptionsSeen(stored.runBy(caps), options)
	return nil
}

// configure sets the wanted values, the model first because what else can be
// picked depends on it, and returns the options as they are then.
func (l *link) configure(ctx context.Context, caps acp.ProviderCapabilities, wanted map[string]string) ([]acp.ConfigOption, error) {
	options := l.client.ConfigOptions(l.sessionID)
	find := func(id string) int {
		return slices.IndexFunc(options, func(option acp.ConfigOption) bool { return option.ID == id })
	}
	order := slices.Sorted(maps.Keys(wanted))
	slices.SortStableFunc(order, func(a, b string) int {
		rank := func(id string) int {
			if at := find(id); at >= 0 && options[at].Category == acp.OptionCategoryModel {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	for _, id := range order {
		value, at := wanted[id], find(id)
		// Not every model has every option, and the effort of one model need
		// not exist for the next. Such a pick waits for a model it fits.
		if at < 0 || options[at].Current == value {
			continue
		}
		option := options[at]
		if !option.Offers(value) {
			if option.Category == acp.OptionCategoryModel {
				return nil, fmt.Errorf("%s does not offer the model %s any more; pick another one", displayName(caps), value)
			}
			continue
		}
		changed, err := l.client.SetConfigOption(ctx, l.sessionID, id, value)
		if err != nil {
			return nil, fmt.Errorf("set the %s of %s to %s: %w", strings.ToLower(option.Name), displayName(caps), value, err)
		}
		options = changed
	}
	return options, nil
}

// handoff renders the conversation before the message with the given id for
// an agent that does not know it.
func (s *session) handoff(stored Session, promptID string) string {
	return s.handoffWith(stored, promptID, "")
}

// handoffWith renders the conversation before the message with the given id for
// an agent that does not know it. The id names the message being answered;
// messages that wait behind it are in the transcript already. carried is the
// partial reply of a turn a steer cut short, which the transcript holds after
// that message, so it is said here instead of being lost with the cut.
func (s *session) handoffWith(stored Session, promptID, carried string) string {
	messages := s.m.cfg.Store.Transcript(s.id, handoffMessages+1+queueCapacity)
	if promptID != "" {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].ID == promptID {
				messages = messages[:i]
				break
			}
		}
	}
	if len(messages) == 0 && carried == "" {
		return ""
	}
	messages = messages[max(0, len(messages)-handoffMessages):]
	earlier := make([]acp.HandoffMessage, 0, len(messages)+1)
	for _, message := range messages {
		earlier = append(earlier, acp.HandoffMessage{
			Role: message.Role, Text: message.Text, Images: message.Images,
			Files: append([]string(nil), message.Files...),
		})
	}
	if carried != "" {
		want := strings.TrimSpace(carried)
		alreadyIncluded := false
		for i := len(earlier) - 1; i >= 0; i-- {
			if earlier[i].Role == "system" {
				continue
			}
			if (earlier[i].Role == "agent" || earlier[i].Role == "assistant") && strings.TrimSpace(earlier[i].Text) == want {
				alreadyIncluded = true
			}
			break
		}
		if !alreadyIncluded {
			earlier = append(earlier, acp.HandoffMessage{Role: "agent", Text: carried})
		}
	}
	return acp.BuildHandoffPrompt(acp.SessionSnapshot{Goal: stored.Title, LastMessages: earlier}) + "\n"
}

// rememberImages keeps what the handshake of an agent process said about
// image prompts, so the answer outlives the process it came from.
func (s *session) rememberImages(supported bool) {
	s.mu.Lock()
	s.imagesOK, s.imagesKnown = supported, true
	s.mu.Unlock()
}

// imagesInPrompt reports what the last handshake said about image prompts and
// whether any handshake of this session answered that question.
func (s *session) imagesInPrompt() (supported, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.imagesOK, s.imagesKnown
}

// agentCaps copies the capabilities of the agent of this session.
func (s *session) agentCaps() acp.ProviderCapabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agent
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
	name := s.agentName()
	s.mu.Lock()
	stopped, rejected := current.stopped, current.rejected
	steered, kept := current.steered, current.kept
	reply := strings.TrimSpace(current.text())
	s.mu.Unlock()
	if stopped && err != nil {
		err = ErrStopped
	}
	if s.ctx.Err() != nil {
		err = ErrClosed
	}

	var stored error
	switch {
	case reply != "" && !kept:
		// A partial reply a failed turn kept is in the transcript already.
		stored = s.m.cfg.Store.Reply(s.id, name, reply)
	case reply == "" && err == nil:
		stored = s.m.cfg.Store.Notice(s.id, name+" finished without writing a reply.")
	}
	if errors.Is(err, ErrStopped) {
		// An agent may also give up by itself, which some do on a rejection.
		notice := "You stopped " + name + "."
		switch {
		case steered:
			notice = "You steered " + name + "."
		case !stopped:
			notice = name + " ended its turn."
			if rejected {
				notice = name + " ended its turn after you said no."
			}
		}
		stored = errors.Join(stored, s.m.cfg.Store.Notice(s.id, notice))
	}
	if err == nil {
		err = stored
	}

	endedAt := s.m.cfg.Now().UTC()
	moment := MomentFailed
	switch {
	case stopped, rejected && errors.Is(err, ErrStopped), errors.Is(err, ErrClosed):
		// Also when the agent got its last word in before it heard the stop.
		moment = MomentStopped
	case err == nil:
		moment = MomentDone
	}
	groupStatus := protocol.TurnStatusFailed
	switch moment {
	case MomentDone:
		groupStatus = protocol.TurnStatusCompleted
	case MomentStopped:
		groupStatus = protocol.TurnStatusCancelled
	}

	s.mu.Lock()
	current.finalize(groupStatus, endedAt)
	persistedGroup := current.view(s.id)
	s.mu.Unlock()

	if persistedGroup != nil {
		if wgs, ok := s.m.cfg.Store.(WorkGroupStore); ok {
			if wgErr := wgs.RecordWorkGroup(s.id, *persistedGroup); err == nil {
				err = wgErr
			}
		}
	}
	if runErr := s.m.cfg.Store.SetRunning(s.id, false); err == nil {
		err = runErr
	}

	status, problem := StatusIdle, ""
	if err != nil && !errors.Is(err, ErrStopped) && !errors.Is(err, ErrClosed) {
		status, problem = StatusFailed, sentence(err)
		if signedOut(err) {
			problem = signInError(s.agentName()).Error()
		} else if reason := failedRun(err); reason != "" {
			problem = reason
		}
		if moment == MomentDone {
			moment = MomentFailed
		}
	}

	s.mu.Lock()
	s.outcome = moment
	if stored == nil {
		// The transcript holds the reply now.
		current.draft.Reset()
	}
	if steered && reply != "" {
		// The turn a steer cut short already said this much, and the message it
		// made room for goes on with it.
		s.carried = reply
	}
	if status == StatusIdle && len(s.queue) > 0 {
		status = StatusStarting
	}
	s.status, s.err, s.active = status, problem, false
	s.lastActiveAt = endedAt
	s.mu.Unlock()
	msg.Settle(err)
	s.publish(TopicUpdated)
	s.announce(moment)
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

func signInError(name string) error {
	return fmt.Errorf("%s is not signed in. Open it in a terminal to sign in, then send the message again.", name)
}

// signedOut reports an agent that wants its user to sign in. The protocol has
// one code for that, which some agents also use for everything else.
func signedOut(err error) bool {
	var refused *acp.RPCError
	return errors.As(err, &refused) && refused.Code == -32000 &&
		strings.Contains(strings.ToLower(refused.Message), "authenticat")
}

// stop ends the running turn. The agent is asked first; a process that does
// not listen is closed. With onlyDispatched it leaves a conversation alone in
// which the user has the word.
func (s *session) stop(onlyDispatched bool) error {
	s.mu.Lock()
	if onlyDispatched && s.usersTurn() {
		s.mu.Unlock()
		return ErrUsersTurn
	}
	dropped := s.takeQueue()
	defer settle(dropped, ErrStopped)
	current := s.turn
	if !s.active {
		if len(dropped) == 0 {
			s.mu.Unlock()
			return ErrNoTurn
		}
		s.status, s.outcome = StatusIdle, MomentStopped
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
	s.askToStop(current, client, acpSession)
	return nil
}

// askToStop tells a running turn to end: the agent is asked first, and a
// process that does not listen is closed once its grace is over. A turn that
// is still starting has no agent to tell yet, so its context ends here.
//
// An agent hears of a turn only with the prompt of that turn, so asking it to
// cancel one it was not given is a request it drops: the turn would run until
// the grace of a polite stop is over. The context of a turn whose prompt is not
// on the wire ends here instead, and the prompt that follows carries the cancel
// with it.
func (s *session) askToStop(current *turn, client *acp.Client, acpSession string) {
	if client == nil || client.CurrentTurnID(acpSession) == "" {
		// Still starting: there is no turn to end politely.
		current.cancel()
		return
	}
	if err := client.Cancel(s.ctx, acpSession); err != nil {
		current.cancel()
		return
	}
	time.AfterFunc(s.m.cfg.StopGrace, current.cancel)
}

// ask puts one question of the agent to the user and waits for the answer.
func (s *session) ask(ctx context.Context, request acp.PermissionRequest) acp.PermissionDecision {
	stored, _ := s.m.cfg.Store.Session(s.id)
	title, detail := describe(request, stored.ProjectRoot)
	asked := &question{answer: make(chan string, 1), view: Permission{Title: title, Detail: detail}}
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
	if s.readOnlyLaunch() {
		// A conversation that may not change anything turns its agent down
		// without asking the user a question they could only answer with no.
		return refuseReadOnly(request.Choices)
	}
	s.mu.Lock()
	if !s.active || s.turn.stopped {
		s.mu.Unlock()
		return acp.PermissionDecision{}
	}
	current := s.turn
	s.mu.Unlock()
	// Fold words sent (and any held secret-prefix tail released) ahead of this
	// permission request before publishing the question to listeners.
	if current != nil && current.client != nil {
		s.drain(current)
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
	s.announce(MomentWaiting)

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
				Approve:  !rejects(offered.Kind),
			}
		}
	}
	return acp.PermissionDecision{}
}

func rejects(kind string) bool {
	return kind == acp.PermissionKindRejectOnce || kind == acp.PermissionKindRejectAlways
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
				s.lastActiveAt = s.m.cfg.Now()
				if rejects(offered.Kind) && s.turn != nil {
					s.turn.rejected = true
				}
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

// finalize closes a running work group snapshot with a terminal status when
// the turn finishes. The caller holds the lock of the session.
func (t *turn) finalize(status protocol.TurnWorkGroupStatus, ended time.Time) {
	if t.group == nil {
		return
	}
	group := *t.group
	if len(t.group.Steps) > 0 {
		group.Steps = append([]protocol.TurnWorkStep(nil), t.group.Steps...)
	}
	if len(t.group.SubagentResults) > 0 {
		group.SubagentResults = append([]protocol.SubagentResultCard(nil), t.group.SubagentResults...)
	}
	if group.Status == protocol.TurnStatusRunning || status == protocol.TurnStatusCancelled || status == protocol.TurnStatusFailed {
		group.Status = status
	}
	if ended.Before(group.StartedAt) {
		ended = group.StartedAt
	}
	if group.EndedAt == nil {
		endCopy := ended
		group.EndedAt = &endCopy
	}
	if group.DurationMs <= 0 {
		group.DurationMs = group.EndedAt.Sub(group.StartedAt).Milliseconds()
	}
	group.Collapsed = group.Status != protocol.TurnStatusFailed
	for i := range group.Steps {
		if group.Steps[i].Status == protocol.TurnStatusRunning {
			group.Steps[i].Status = group.Status
		}
	}
	t.group = &group
}

// view is the work of the turn for a shell; the caller holds the lock of the
// session. The reply and the questions are left out, and the ids
// name the Studio session instead of the agent's own.
func (t *turn) view(sessionID string) *protocol.TurnWorkGroup {
	if t.group == nil {
		return nil
	}
	group := *t.group
	group.ID, group.SessionID = t.id, sessionID
	group.Steps = make([]protocol.TurnWorkStep, 0, len(t.group.Steps))
	for _, step := range t.group.Steps {
		switch protocol.AgentStreamEventKind(step.Kind) {
		case protocol.StreamEventText, protocol.StreamEventPermissionRequest:
			// The draft has the text, and a question is on the screen while it
			// is open; the tool it was about is a step of its own.
		default:
			group.Steps = append(group.Steps, step)
		}
	}
	if len(group.Steps) == 0 && len(group.SubagentResults) == 0 {
		return nil
	}
	return &group
}
