// Package session wires a paired phone to one honeycombd broker. It owns the
// event subscription, refills every read model the phone shows, and turns the
// agent's own questions into the answers honeycombd expects.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// pairTimeout bounds the pairing exchange at startup.
	pairTimeout = 15 * time.Second
	// rpcTimeout bounds one read or write when the caller gave no deadline.
	rpcTimeout = 15 * time.Second
	// Event types honeycombd publishes for the read models the phone holds.
	eventSessionUpdated      = "session.updated"
	eventSessionState        = "session.state"
	eventSessionMessage      = "session.message"
	eventNotificationCreated = "notification.created"
	eventNotificationsRead   = "notifications.read"
	eventWorkChanged         = "work.changed"
	// eventUsageReported is the event honeycombd publishes when an agent
	// reported the usage of a session. The payload names the session and the
	// daemon holds the snapshot, so the phone reads usage.get for it.
	eventUsageReported = "usage.reported"
	// eventProjectRegistered names a project that joined the computer, and
	// eventACPChanged a coding agent that joined or left it: the phone reads the
	// catalogs of the new session sheet again.
	eventProjectRegistered = "project.registered"
	eventACPChanged        = "acp.changed"
	// eventThemeChanged reports the theme the operator picked on the computer,
	// which is what the phone paints with from then on.
	eventThemeChanged = "theme.changed"
	// eventRefresh names the refetch of every read model in a report: a failure
	// there belongs to no single daemon event.
	eventRefresh = "session.refresh"
	// botEscalationLimit caps how many escalations the phone reads. The phone
	// shows the requests a bot waits on; older ones stay on the computer.
	botEscalationLimit = 50
)

// refreshEvent is the event a whole-refetch failure is reported under.
var refreshEvent = client.Event{Type: eventRefresh}

// ErrNeedsPairing reports that honeycombd refused the stored device
// credential. The credential has been cleared and the operator has to pair
// the phone again.
var ErrNeedsPairing = errors.New("session: pairing credential refused; pair this phone again")

// Config is everything a Session needs to reach one paired broker.
type Config struct {
	// Endpoint is the broker origin, for example https://hive.example.ts.net.
	Endpoint string
	// Policy decides which plaintext endpoint the phone may dial.
	Policy remote.Policy
	// Code is an optional one-time pairing code. When set, the device pairs
	// first and saves the issued credential; otherwise it loads the stored one.
	Code string
	// DeviceName is the name the broker shows for this phone while pairing.
	DeviceName string
	// Tokens stores the device credential across launches. Nil keeps the
	// credential in memory only.
	Tokens remote.TokenStorage
	// HTTPClient overrides the TLS client both pairing and RPC use.
	HTTPClient *http.Client
	// Reconnect controls how the event stream and this session retry a drop.
	Reconnect client.ReconnectPolicy
}

// Hooks receive the session's observable effects without exposing a
// transport. All are optional.
type Hooks struct {
	// OnApplied runs after a read model, transcript or notification badge
	// changed, so a renderer can repaint.
	OnApplied func()
	// OnApplyError reports one event that could not be applied. The
	// subscription stays up; later events or a reconnect refill the reads. A
	// failure of a whole refetch belongs to no single event and is reported
	// under the synthetic session.refresh event.
	OnApplyError func(event client.Event, err error)
	// OnSnapshot receives every GenUI snapshot the session applied.
	OnSnapshot func(snapshot protocol.GenUISnapshot)
	// OnSnapshotError reports a snapshot that could not be applied.
	OnSnapshotError func(err error)
	// OnUnauthorized reports a refused device credential after the session
	// cleared the stored token.
	OnUnauthorized func(err error)
	// OnConnected runs once per Run after the first full refresh succeeded.
	OnConnected func()
	// OnReconnecting runs when a live event stream drops and the client is
	// retrying it. OnConnected or OnReconnected follows once the link is back.
	OnReconnecting func()
	// OnReconnected runs when the event stream is back after a drop and the
	// read models have been refreshed again.
	OnReconnected func()
	// OnDisconnected runs when a connected Run ends, including on error.
	OnDisconnected func(err error)
	// OnProtocolMismatch reports a broker that speaks another protocol version
	// than this build of the companion. The version the broker answered is
	// passed as it reported it, so the screen can name both.
	OnProtocolMismatch func(daemon string)
}

// Session is one paired phone's view of one honeycombd broker.
//
// Every exported method is safe for concurrent use: the read models behind the
// Controller serialize their own state, so an event Run applies can never race
// with the answer an operator sends, and a transcript is always stored per
// session, so switching the selection while a read is in flight never lets the
// previous conversation overwrite the new one. Hooks run on whichever goroutine
// caused the effect, so they have to be safe for concurrent use themselves.
type Session struct {
	ctl    *app.Controller
	rc     *client.RemoteClient
	tokens remote.TokenStorage
	hooks  Hooks
	reconn client.ReconnectPolicy

	// cursor is the last event the session applied. It is reset to zero
	// when honeycombd restarts with a new boot id.
	cursor atomic.Int64
	// resets wakes Run to refill every read model after a daemon restart.
	resets chan struct{}
	// retries wakes Run and the client out of their reconnect backoff when the
	// phone comes back to the foreground.
	retries chan struct{}
	// authOnce keeps one refused credential from calling OnUnauthorized on
	// every later RPC.
	authOnce sync.Once

	// linkMu guards the state reported through OnReconnecting and
	// OnReconnected: everConnected is set once the first full refresh of a Run
	// succeeded, and reconnecting is set while a dropped stream is retried.
	linkMu        sync.Mutex
	everConnected bool
	reconnecting  bool
	runCtx        atomic.Pointer[context.Context]

	workspaceCtx    context.Context
	cancelWorkspace context.CancelFunc
	filesMu         sync.Mutex
	terminalMu      sync.Mutex
	terminal        *client.PTYStream
	terminalID      string
	closeOnce       sync.Once
	closeErr        error
}

// New validates the endpoint, pairs with Code when one was given (otherwise
// loads the stored credential) and builds the client. It does not contact the
// broker when a credential is already stored and performs no event reads; Run
// does that.
func New(ctl *app.Controller, cfg Config, hooks Hooks) (*Session, error) {
	if ctl == nil {
		return nil, errors.New("session: controller is required")
	}
	endpoint, err := remote.ValidateEndpoint(cfg.Endpoint, cfg.Policy)
	if err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	tokens := cfg.Tokens
	if tokens == nil {
		tokens = remote.NewMemoryTokenStorage()
	}
	var token remote.AuthToken
	if strings.TrimSpace(cfg.Code) != "" {
		pairCtx, cancel := context.WithTimeout(context.Background(), pairTimeout)
		defer cancel()
		token, _, err = remote.Pair(pairCtx, remote.PairOptions{
			Endpoint:   endpoint,
			Code:       cfg.Code,
			DeviceName: strings.TrimSpace(cfg.DeviceName),
			HTTPClient: cfg.HTTPClient,
			Timeout:    pairTimeout,
		})
		if err != nil {
			return nil, fmt.Errorf("session: pair this phone: %w", err)
		}
		if err := tokens.Save(token); err != nil {
			return nil, fmt.Errorf("session: keep the paired credential: %w", err)
		}
	} else {
		token, err = tokens.Load()
		if err != nil {
			return nil, fmt.Errorf("session: load the paired credential: %w", err)
		}
	}
	rc, err := remote.NewClient(remote.DialOptions{
		Endpoint:   endpoint,
		Token:      token,
		HTTPClient: cfg.HTTPClient,
		Reconnect:  cfg.Reconnect,
	})
	if err != nil {
		return nil, fmt.Errorf("session: build the gateway client: %w", err)
	}
	workspaceCtx, cancelWorkspace := context.WithCancel(context.Background())
	return &Session{
		ctl:             ctl,
		rc:              rc,
		tokens:          tokens,
		hooks:           hooks,
		reconn:          cfg.Reconnect,
		resets:          make(chan struct{}, 1),
		retries:         make(chan struct{}, 1),
		workspaceCtx:    workspaceCtx,
		cancelWorkspace: cancelWorkspace,
	}, nil
}

// Run subscribes to the broker's event stream and keeps the read models
// filled until ctx is cancelled. The client re-dials a dropped stream itself;
// this loop covers the subscription the broker refused outright and the stream
// that ended, retrying with exponential backoff that starts over from the
// shortest delay once a connection was accepted. Rebuilding the subscription,
// a daemon restart (cursor reset) and an events.truncated notice all refetch
// every read model, because events alone cannot prove what changed while the
// phone was away.
func (s *Session) Run(ctx context.Context) (result error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.runCtx.Store(&ctx)
	defer s.runCtx.Store(nil)
	s.rc.SetCursorResetHandler(s.adoptNewBoot)
	defer s.rc.SetCursorResetHandler(nil)
	s.rc.SetConnectionHandler(s.observeConnection)
	defer func() {
		s.rc.SetConnectionHandler(nil)
		if err := s.Close(); err != nil {
			result = errors.Join(result, err)
		}
	}()

	minDelay, maxDelay := reconnectBounds(s.reconn)
	delay := minDelay
	connected := false
	var runErr error
	defer func() {
		// A refused credential already put the screen in its Needs pairing
		// state; the end of the stream must not overwrite that with Offline.
		if connected && !errors.Is(runErr, ErrNeedsPairing) && s.hooks.OnDisconnected != nil {
			s.hooks.OnDisconnected(runErr)
		}
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		live, err := s.stream(ctx, &connected)
		switch {
		case ctx.Err() != nil:
			// The caller stopped the session; whatever ended the stream is a
			// consequence of that.
			return nil
		case errors.Is(err, client.ErrClosed):
			return nil
		case errors.Is(err, ErrNeedsPairing):
			runErr = err
			return err
		case err != nil:
			s.reportApplyError(refreshEvent, err)
		}
		if live {
			// The connection worked, so a later drop is a new problem and starts
			// the backoff again from the shortest delay, however long the previous
			// outage grew it.
			delay = minDelay
		}
		if !waitRetry(ctx, delay, s.retries) {
			return nil
		}
		delay = nextDelay(delay, maxDelay)
	}
}

// stream keeps one subscription open and applies its events until it ends, ctx
// is cancelled or the credential is refused. It reports whether the connection
// was good, which takes an accepted subscription and one full refetch, so a
// broker that keeps refusing a read is asked less and less often, and the error
// that ended it.
func (s *Session) stream(ctx context.Context, connected *bool) (bool, error) {
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := s.rc.Subscribe(subCtx, s.cursor.Load())
	if err != nil {
		return false, s.fail(err)
	}
	if err := s.Refresh(ctx); err != nil {
		return false, err
	}
	if !*connected {
		*connected = true
		s.markEverConnected()
		// The first connection of a Run checks the protocol version the broker
		// speaks, so a companion that can not talk to it says so on screen
		// instead of failing one read at a time.
		s.checkProtocol(ctx)
		if s.hooks.OnConnected != nil {
			s.hooks.OnConnected()
		}
	}
	s.finishReconnect()
	s.notifyApplied()
	minDelay, maxDelay := reconnectBounds(s.reconn)
	delay := minDelay
	// again asks for the refetch once more after it failed. Without it, a
	// stream that came back would keep the screen reconnecting for good.
	var again <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return true, nil
		case <-again:
			again = nil
			select {
			case s.resets <- struct{}{}:
			default:
			}
		case <-s.resets:
			// The daemon restarted under the cursor or the stream came back
			// after a drop. Every read model is read again instead of trusting
			// what the events of the new boot say.
			if err := s.Refresh(ctx); err != nil {
				if errors.Is(err, ErrNeedsPairing) {
					return true, err
				}
				s.reportApplyError(refreshEvent, err)
				again = time.After(delay)
				delay = nextDelay(delay, maxDelay)
				continue
			}
			again, delay = nil, minDelay
			s.finishReconnect()
			s.notifyApplied()
		case event, ok := <-events:
			if !ok {
				return true, nil
			}
			s.advanceCursor(event)
			if err := s.applyEvent(ctx, event); err != nil {
				if errors.Is(err, ErrNeedsPairing) {
					return true, err
				}
				s.reportApplyError(event, err)
				continue
			}
			s.notifyApplied()
		}
	}
}

// observeConnection follows the connection state of the client's event stream.
// The first connection of a Run is reported by OnConnected after the first
// full refresh; a drop after that is reported at once so the screen can show
// that the phone is reconnecting, and the reconnected stream refetches every
// read model before OnReconnected reports it back.
func (s *Session) observeConnection(connected bool) {
	if ctx := s.runCtx.Load(); ctx == nil || (*ctx).Err() != nil {
		// The session is stopping: the stream ending is not a drop the screen
		// should report as reconnecting.
		return
	}
	if connected {
		s.linkMu.Lock()
		reconnected := s.everConnected && s.reconnecting
		s.linkMu.Unlock()
		if reconnected {
			select {
			case s.resets <- struct{}{}:
			default:
			}
		}
		return
	}
	s.linkMu.Lock()
	notify := s.everConnected && !s.reconnecting
	if notify {
		s.reconnecting = true
	}
	s.linkMu.Unlock()
	if notify && s.hooks.OnReconnecting != nil {
		s.hooks.OnReconnecting()
	}
}

// markEverConnected records that the first full refresh of a Run succeeded.
func (s *Session) markEverConnected() {
	s.linkMu.Lock()
	s.everConnected = true
	s.linkMu.Unlock()
}

// finishReconnect reports a reconnected stream once its full refresh succeeded.
func (s *Session) finishReconnect() {
	s.linkMu.Lock()
	notify := s.reconnecting
	if notify {
		s.reconnecting = false
	}
	s.linkMu.Unlock()
	if notify && s.hooks.OnReconnected != nil {
		s.hooks.OnReconnected()
	}
}

// RetryNow wakes the event stream and the Run loop out of their reconnect
// backoff, so a phone returning to the foreground dials at once instead of
// waiting out a long delay.
func (s *Session) RetryNow() {
	s.rc.RetryNow()
	select {
	case s.retries <- struct{}{}:
	default:
	}
}

// adoptNewBoot takes over a daemon boot that replaced the one the event cursor
// belonged to. It runs on the stream goroutine, which is why it only drops what
// belongs to the boot that is gone and wakes the read loop: the refetch itself
// happens there, one read model at a time.
func (s *Session) adoptNewBoot(reset client.CursorReset) {
	s.cursor.Store(0)
	s.ctl.ResetGenUIBoot(reset.BootID)
	select {
	case s.resets <- struct{}{}:
	default:
	}
}

// advanceCursor records the highest event the session applied, which is where
// a reconnected stream resumes. The truncation notice carries the cursor it
// answers rather than a new one, so it never moves the resume point.
func (s *Session) advanceCursor(event client.Event) {
	if event.Type == protocol.EventLogTruncatedType || event.Seq <= 0 {
		return
	}
	for {
		current := s.cursor.Load()
		if event.Seq <= current {
			return
		}
		if s.cursor.CompareAndSwap(current, event.Seq) {
			return
		}
	}
}

// applyEvent applies one daemon event to the controller. Events that the
// session must refetch rather than trust are handled here; the remaining
// controller events pass through Controller.ApplyEvent.
func (s *Session) applyEvent(ctx context.Context, event client.Event) error {
	switch event.Type {
	case protocol.EventLogTruncatedType:
		return s.Refresh(ctx)
	case app.KindPlanHexMapUpdated:
		if err := s.ctl.ApplyEvent(event); err != nil {
			return fmt.Errorf("session: apply %s: %w", event.Type, err)
		}
		return nil
	case eventWorkChanged:
		// The daemon normally follows work.changed with plan.hexmap.updated.
		// A payload that already carries a valid snapshot is applied directly;
		// otherwise one quiet pull keeps the map fresh when that follow-up is
		// missing.
		if s.applyHexMapSnapshot(event.Payload) {
			return nil
		}
		return s.refreshHexMapSoft(ctx)
	case eventSessionUpdated:
		if err := s.refreshSessions(ctx); err != nil {
			return err
		}
		return s.syncHexMapForSelection(ctx)
	case eventSessionState:
		var notice struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(event.Payload, &notice); err != nil {
			return fmt.Errorf("session: decode %s payload: %w", event.Type, err)
		}
		if notice.SessionID == "" {
			return fmt.Errorf("session: %s event names no session", event.Type)
		}
		if err := s.refreshState(ctx, notice.SessionID); err != nil {
			return err
		}
		// The state event names only the session; reading the list again keeps
		// the selected session's project current before checking its hex map.
		if err := s.refreshSessions(ctx); err != nil {
			return err
		}
		return s.syncHexMapForSelection(ctx)
	case eventSessionMessage:
		var message client.SessionMessage
		if err := json.Unmarshal(event.Payload, &message); err != nil {
			return fmt.Errorf("session: decode %s payload: %w", event.Type, err)
		}
		// A bot session is not one of the sessions of a project, so the Bots
		// tab holds its conversation and every bot it lists is kept current:
		// the reply of a bot reaches the phone while the operator reads it.
		if s.ctl.Bots().OwnsSession(message.SessionID) {
			s.ctl.Bots().ApplyMessage(message)
			return nil
		}
		if message.SessionID != s.ctl.Agent().SelectedSessionID() {
			// The transcript of a session the operator is not looking at is
			// fetched when they select it; applying it here would mix two
			// sessions' messages.
			return nil
		}
		if err := s.ctl.ApplyEvent(event); err != nil {
			return fmt.Errorf("session: apply %s: %w", event.Type, err)
		}
		return nil
	case client.EventBotUpdated, client.EventBotDeleted:
		// The payload of a bot that changed or left does not say what the rest
		// of the list looks like, so the list is read again.
		return s.refreshBots(ctx)
	case client.EventBotEscalationCreated, client.EventBotEscalationDecided:
		return s.applyEscalationEvent(ctx, event)
	case eventUsageReported:
		// The payload of honeycombd names the session whose agent reported and
		// leaves the snapshot with the daemon, so the phone reads usage.get. A
		// broker that publishes the snapshot on the event itself is applied as
		// it is.
		if s.applyUsageSnapshot(event.Payload) {
			return nil
		}
		var notice struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(event.Payload, &notice); err != nil {
			return fmt.Errorf("session: decode %s payload: %w", event.Type, err)
		}
		return s.refreshUsageFor(ctx, notice.SessionID)
	case eventProjectRegistered:
		// A project that joined the computer is offered by the new session
		// sheet, so the list of projects is read again.
		return s.refreshProjects(ctx)
	case eventACPChanged:
		// A coding agent that joined or left the computer changes what the new
		// session sheet can drive.
		return s.refreshAgents(ctx)
	case eventThemeChanged:
		// The operator picked another theme on the computer; the phone paints
		// with the one the daemon reports from now on.
		return s.refreshTheme(ctx)
	case eventNotificationCreated:
		return s.refreshBadge(ctx)
	case eventNotificationsRead:
		var badge protocol.NotificationBadgeState
		if err := json.Unmarshal(event.Payload, &badge); err != nil || badge.Validate() != nil {
			return s.refreshBadge(ctx)
		}
		if err := s.ctl.Bots().ApplyBadge(badge); err != nil {
			return fmt.Errorf("session: apply %s: %w", event.Type, err)
		}
		return nil
	}
	if err := s.ctl.ApplyEvent(event); err != nil {
		if genui.IsResync(err) {
			return s.Snapshot(ctx)
		}
		return fmt.Errorf("session: apply %s: %w", event.Type, err)
	}
	return nil
}

// applyEscalationEvent files one escalation the daemon announced: the payload
// names the escalation itself, which is what the card of the operator shows. A
// payload that names none is answered by reading the list again.
func (s *Session) applyEscalationEvent(ctx context.Context, event client.Event) error {
	var escalation client.BotEscalation
	if err := json.Unmarshal(event.Payload, &escalation); err != nil || strings.TrimSpace(escalation.ID) == "" {
		return s.refreshEscalations(ctx)
	}
	s.ctl.Bots().ApplyEscalation(escalation)
	return nil
}

// Select chooses the session whose transcript and state the phone shows and
// loads both from the broker. The session a bot runs is opened by the Bots tab
// instead, which keeps the conversation of every bot the computer lists: the
// phone selects the bot and reads what its agent said.
func (s *Session) Select(ctx context.Context, sessionID string) error {
	if err := s.ctl.Agent().SelectSession(sessionID); err != nil {
		if !errors.Is(err, app.ErrUnknownSession) {
			return err
		}
		bot, botErr := s.ctl.Bots().SelectSession(sessionID)
		if botErr != nil {
			return err
		}
		if bot.HasSession() {
			if err := s.refreshBotTranscript(ctx, bot.SessionID); err != nil {
				return err
			}
		}
		// A bot conversation names no project: the badge the Bots tab shows is
		// what the operator just opened and read.
		if err := s.acknowledgeOpened(ctx, ""); err != nil {
			return err
		}
		s.notifyApplied()
		return nil
	}
	if sessionID == "" {
		s.notifyApplied()
		return nil
	}
	if err := s.loadSelected(ctx, sessionID); err != nil {
		return err
	}
	if err := s.syncHexMapForSelection(ctx); err != nil {
		return err
	}
	// Opening a conversation is the operator reading it: the notifications of
	// its project are acknowledged, so the unread badge of the broker clears.
	projectID := ""
	if selected, ok := s.ctl.Agent().SelectedSession(); ok {
		projectID = selected.ProjectID
	}
	if err := s.acknowledgeOpened(ctx, projectID); err != nil {
		return err
	}
	s.notifyApplied()
	return nil
}

// acknowledgeOpened tells the broker that the notifications the operator has
// just read are read. A badge that shows nothing unread needs no call. A refusal
// is reported as a refetch rather than as a failure of the conversation that is
// already open, and only a refused credential reaches the caller.
func (s *Session) acknowledgeOpened(ctx context.Context, projectID string) error {
	if s.ctl.Bots().TotalUnread() <= 0 {
		return nil
	}
	err := s.MarkNotificationsRead(ctx, client.ReadAck{ProjectID: strings.TrimSpace(projectID)})
	if err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	return nil
}

// Refresh refetches every read model the phone holds: the session list, the
// bot list, the selected transcript and live state, the GenUI snapshot and the
// unread badge.
func (s *Session) Refresh(ctx context.Context) error {
	if err := s.refreshSessions(ctx); err != nil {
		return err
	}
	if err := s.refreshBots(ctx); err != nil {
		return err
	}
	// The projects and the agents are the catalogs of the new session sheet,
	// not what the screen shows as the broker connection: a broker that refuses
	// one of them still leaves the operator their conversations, so the refusal
	// is reported as a refetch that could not be applied.
	if err := s.refreshProjects(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	if err := s.refreshAgents(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	if err := s.refreshHexMapSoft(ctx); err != nil {
		return err
	}
	// The theme the operator picked on the computer is a read model of the
	// phone too: a broker that refuses it leaves the companion on the theme it
	// already paints with.
	if err := s.refreshThemeSoft(ctx); err != nil {
		return err
	}
	selected := s.ctl.Agent().SelectedSessionID()
	if selected != "" {
		if err := s.loadSelected(ctx, selected); err != nil {
			return err
		}
	}
	if err := s.snapshot(ctx); err != nil {
		return err
	}
	if err := s.refreshBadge(ctx); err != nil {
		return err
	}
	return nil
}

// Snapshot fetches and applies a fresh GenUI snapshot.
func (s *Session) Snapshot(ctx context.Context) error {
	if err := s.snapshot(ctx); err != nil {
		return err
	}
	s.notifyApplied()
	return nil
}

// Answer sends the option the operator chose for one of the agent's own
// permission questions and refreshes that session's state. The answer is
// checked against the question the phone holds, so an option the agent never
// offered never reaches the broker. Once the broker accepted the answer it
// stands: a state that cannot be read again leaves a stale screen, which the
// next session.state event or a reconnect refills, so it is reported as a failed
// refetch rather than as a failed answer.
func (s *Session) Answer(ctx context.Context, request app.AnswerRequest) error {
	// An escalation a bot raised is answered through the same hook as a
	// question of an agent: the ids the operator tapped name the request, and
	// the decision they took is one of the two the phone offers. An escalation
	// the phone does not hold falls through to the questions of a session.
	if _, held := s.ctl.Bots().Escalation(request.PermissionID); held {
		decision, err := s.ctl.Bots().Decide(request.PermissionID, request.ChoiceID)
		if err != nil {
			return err
		}
		return s.decideEscalation(ctx, decision)
	}
	valid, err := s.ctl.Agent().Answer(request.SessionID, request.PermissionID, request.ChoiceID)
	if err != nil {
		// The question of a bot session is held by the Bots tab, which is
		// where the phone keeps what the agent of a bot asked.
		botValid, botErr := s.ctl.Bots().Answer(request.SessionID, request.PermissionID, request.ChoiceID)
		if botErr != nil {
			return err
		}
		valid = botValid
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	if err := s.rc.RespondToPermission(rctx, valid.SessionID, valid.PermissionID, valid.ChoiceID); err != nil {
		return s.fail(fmt.Errorf("session: answer the agent's question: %w", err))
	}
	if err := s.refreshState(ctx, valid.SessionID); err != nil {
		return s.afterAcceptedWrite(err)
	}
	s.notifyApplied()
	return nil
}

// Stop cancels the running turn of one session and refreshes its state. Only a
// turn the phone sees running is stopped, so the broker is never asked to stop
// an agent that rests. As with an answer, a stop the broker accepted does not
// become a failure because the state could not be read again.
func (s *Session) Stop(ctx context.Context, request app.StopRequest) error {
	valid, err := s.ctl.Agent().Stop(request.SessionID)
	if err != nil {
		// A turn of the session a bot runs is stopped as well: the Bots tab
		// holds what the agent of the bot is doing, and the phone never asks
		// the broker to stop a turn it does not see running.
		botValid, botErr := s.ctl.Bots().Stop(request.SessionID)
		if botErr != nil {
			// A session no bot runs keeps the refusal of the Agent tab; a bot
			// session that rests says why it has nothing to stop.
			if errors.Is(botErr, app.ErrUnknownSession) {
				return err
			}
			return botErr
		}
		valid = botValid
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	if err := s.rc.CancelSession(rctx, valid.SessionID); err != nil {
		return s.fail(fmt.Errorf("session: stop the agent: %w", err))
	}
	if err := s.refreshState(ctx, valid.SessionID); err != nil {
		return s.afterAcceptedWrite(err)
	}
	s.notifyApplied()
	return nil
}

// CreateSession opens a session of a registered project and returns it as the
// broker stores it. The phone sends nothing a paired device may not ask for: no
// working copy of the project and no session under another one.
//
// The session the broker answered is put into the list at once and the list is
// then read again from the broker. A session.created event may have arrived
// first, and the list holds one row for a session, not two.
func (s *Session) CreateSession(ctx context.Context, request app.CreateRequest) (client.Session, error) {
	valid, err := s.ctl.Agent().CreateSession(request.ProjectID, request.Title, request.Agent)
	if err != nil {
		return client.Session{}, err
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	created, err := s.rc.CreateSession(rctx, client.SessionCreate{
		ProjectID: valid.ProjectID,
		Title:     valid.Title,
		Agent:     valid.Agent,
		Options:   pickedOptions(request.Options),
	})
	if err != nil {
		return client.Session{}, s.fail(fmt.Errorf("session: open a session: %w", err))
	}
	s.ctl.Agent().UpsertSession(created)
	if err := s.refreshSessions(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return created, err
		}
		s.reportApplyError(refreshEvent, err)
	}
	s.notifyApplied()
	return created, nil
}

// pickedOptions keeps the values the operator picked on the new session page
// that are worth sending: an empty pick is not a pick, and a blank id names no
// option at all.
func pickedOptions(picks map[string]string) map[string]string {
	if len(picks) == 0 {
		return nil
	}
	sent := make(map[string]string, len(picks))
	for id, value := range picks {
		id, value = strings.TrimSpace(id), strings.TrimSpace(value)
		if id == "" || value == "" {
			continue
		}
		sent[id] = value
	}
	if len(sent) == 0 {
		return nil
	}
	return sent
}

// AgentOptions asks the broker what an agent lets a session pick in a project:
// the models it runs with, the effort it thinks at. A broker that serves no
// such method answers ErrAgentOptionsUnsupported, which the new session page
// says out loud instead of showing pickers nobody filled.
func (s *Session) AgentOptions(ctx context.Context, request app.SessionOptionsRequest) ([]app.SessionOption, error) {
	if strings.TrimSpace(request.Agent) == "" {
		return nil, app.ErrAgentOptionsUnsupported
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	offered, err := s.rc.AgentOptions(rctx, client.AgentOptionsParams{
		Agent:     strings.TrimSpace(request.Agent),
		ProjectID: strings.TrimSpace(request.ProjectID),
		Options:   pickedOptions(request.Options),
	})
	if err != nil {
		if errors.Is(err, client.ErrNotSupported) {
			return nil, app.ErrAgentOptionsUnsupported
		}
		var rpcErr *client.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == client.CodeMethodNotFound {
			return nil, app.ErrAgentOptionsUnsupported
		}
		return nil, s.fail(fmt.Errorf("session: read the options of the agent: %w", err))
	}
	options := make([]app.SessionOption, 0, len(offered))
	for _, option := range offered {
		id := strings.TrimSpace(option.ID)
		if id == "" || len(option.Choices) == 0 {
			continue
		}
		choices := make([]app.SessionOptionChoice, 0, len(option.Choices))
		for _, choice := range option.Choices {
			value := strings.TrimSpace(choice.Value)
			if value == "" {
				continue
			}
			name := strings.TrimSpace(choice.Name)
			if name == "" {
				name = value
			}
			choices = append(choices, app.SessionOptionChoice{
				Value:       value,
				Name:        name,
				Description: choice.Description,
				Group:       choice.Group,
			})
		}
		if len(choices) == 0 {
			continue
		}
		name := strings.TrimSpace(option.Name)
		if name == "" {
			name = id
		}
		options = append(options, app.SessionOption{
			ID:       id,
			Name:     name,
			Category: strings.TrimSpace(option.Category),
			Current:  strings.TrimSpace(option.Current),
			Choices:  choices,
		})
	}
	return options, nil
}

// SendMessage posts one plain text message of the operator to a session. The
// line the operator wrote stays on screen while the broker takes it, and the
// message the broker answers replaces it, so the transcript shows the message
// once whether the event or the answer reaches the phone first.
//
// A send the broker refused leaves no line behind and reaches the caller, which
// is what the screen explains to the operator.
func (s *Session) SendMessage(ctx context.Context, request app.SendRequest) error {
	if s.ctl.Bots().OwnsSession(request.SessionID) {
		return s.sendBotMessage(ctx, request)
	}
	valid, err := s.ctl.Agent().Send(request.SessionID, request.Text)
	if err != nil {
		return err
	}
	pendingID := s.ctl.Agent().BeginSend(valid)
	s.notifyApplied()
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	message, err := s.rc.SendSessionMessage(rctx, valid.SessionID, valid.Text)
	if err != nil {
		s.ctl.Agent().AbortSend(valid.SessionID, pendingID)
		s.notifyApplied()
		return s.fail(fmt.Errorf("session: send the message: %w", err))
	}
	s.ctl.Agent().ConfirmSend(valid.SessionID, pendingID, message)
	s.notifyApplied()
	return nil
}

// Steer hands one steering message to the turn a session is running now
// without ending it. A daemon that predates session.steer answers
// method-not-found, which the host detects to degrade to a normal message.
func (s *Session) Steer(ctx context.Context, request app.SteerRequest) error {
	valid, err := s.ctl.Agent().Steer(request.SessionID, request.Text)
	if err != nil {
		return err
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	result, err := s.rc.SteerSession(rctx, valid.Protocol())
	if err != nil {
		return s.fail(fmt.Errorf("session: steer the running turn: %w", err))
	}
	if !result.Accepted {
		reason := strings.TrimSpace(result.Reason)
		if reason == "" {
			reason = "the daemon did not accept the steer message"
		}
		return fmt.Errorf("session: steer the running turn: %s", reason)
	}
	if err := s.refreshState(ctx, valid.SessionID); err != nil {
		return s.afterAcceptedWrite(err)
	}
	s.notifyApplied()
	return nil
}

// sendBotMessage posts one plain text message of the operator to the session a
// bot runs. The Bots tab holds the line the operator wrote while the broker
// takes it, and the message the broker answers replaces it, so the
// conversation shows the message once whether the event or the answer reaches
// the phone first. A send the broker refused leaves no line behind.
func (s *Session) sendBotMessage(ctx context.Context, request app.SendRequest) error {
	valid, err := s.ctl.Bots().Send(request.SessionID, request.Text)
	if err != nil {
		return err
	}
	pendingID := s.ctl.Bots().BeginSend(valid)
	s.notifyApplied()
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	message, err := s.rc.SendSessionMessage(rctx, valid.SessionID, valid.Text)
	if err != nil {
		s.ctl.Bots().AbortSend(valid.SessionID, pendingID)
		s.notifyApplied()
		return s.fail(fmt.Errorf("session: send the message: %w", err))
	}
	s.ctl.Bots().ConfirmSend(valid.SessionID, pendingID, message)
	s.notifyApplied()
	return nil
}

// decideEscalation answers one escalation a bot raised and files the escalation
// as the daemon stored it. A decision the daemon accepted stands: a list that
// cannot be read again leaves a card the next event or reconnect corrects, so
// it is reported as a refetch rather than as a failed answer.
func (s *Session) decideEscalation(ctx context.Context, decision app.BotDecision) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	answered, err := s.rc.BotEscalationDecide(rctx, client.BotEscalationDecideParams{
		EscalationID: decision.EscalationID,
		Decision:     decision.Decision,
		Note:         decision.Note,
	})
	if err != nil {
		return s.fail(fmt.Errorf("session: answer the escalation: %w", err))
	}
	if strings.TrimSpace(answered.ID) == "" {
		if err := s.refreshEscalations(ctx); err != nil {
			return s.afterAcceptedWrite(err)
		}
	} else {
		s.ctl.Bots().ApplyEscalation(answered)
	}
	s.notifyApplied()
	return nil
}

// afterAcceptedWrite classifies a refresh that failed after the broker already
// took the write. The write stands, so the caller is not told it failed: the
// failure is reported as a refetch through the hooks, and the next event or
// reconnect reads the state again. A refused credential is the one failure that
// still reaches the caller, because the phone has to pair again.
func (s *Session) afterAcceptedWrite(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNeedsPairing) {
		return err
	}
	s.reportApplyError(refreshEvent, err)
	return nil
}

func (s *Session) refreshSessions(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	sessions, err := s.rc.SessionList(rctx)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the session list: %w", err))
	}
	s.ctl.Agent().SetSessions(sessions)
	return nil
}

// refreshProjects reads the projects registered on the computer the broker
// runs on, which is what the new session sheet offers. The folder of a project
// is not part of the read model: a phone opens a session in a project and never
// reads a path of the machine.
func (s *Session) refreshProjects(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	projects, err := s.rc.Projects(rctx)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the project list: %w", err))
	}
	options := make([]app.ProjectOption, 0, len(projects))
	for _, project := range projects {
		id := strings.TrimSpace(project.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(project.Name)
		if name == "" {
			name = id
		}
		options = append(options, app.ProjectOption{ID: id, Name: name})
	}
	s.ctl.Agent().SetProjects(options)
	return nil
}

// refreshAgents reads the coding agents the broker can drive. The sheet offers
// the agents the computer has installed: a phone can not install one.
func (s *Session) refreshAgents(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	agents, err := s.rc.ACPAgents(rctx)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the agent list: %w", err))
	}
	options := make([]app.AgentOption, 0, len(agents))
	for _, info := range agents {
		id := strings.TrimSpace(info.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(info.DisplayName)
		if name == "" {
			name = id
		}
		options = append(options, app.AgentOption{ID: id, Name: name, Installed: info.Installed})
	}
	s.ctl.Agent().SetAgents(options)
	return nil
}

// refreshHexMap reads the active plan hex map of the selected session's project,
// or of the project that changed last when no session is selected. A daemon with
// no map yet, or an older daemon that does not serve the method, simply leaves
// the Hive tab empty; a refused credential still ends the read.
func (s *Session) refreshHexMap(ctx context.Context) error {
	projectID := ""
	if selected, ok := s.ctl.Agent().SelectedSession(); ok {
		projectID = strings.TrimSpace(selected.ProjectID)
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	snap, err := s.rc.ActivePlanHexMap(rctx, projectID)
	if err != nil {
		err = s.fail(fmt.Errorf("session: read the active hex map: %w", err))
		if errors.Is(err, ErrNeedsPairing) || !isHexMapUnavailable(err) {
			return err
		}
		return nil
	}
	if err := s.ctl.Hive().ApplySnapshot(snap); err != nil {
		return fmt.Errorf("session: apply the hex map snapshot: %w", err)
	}
	s.notifyApplied()
	return nil
}

// refreshHexMapSoft treats a hex map read failure as a refetch error rather than
// a broken connection, except for a refused credential which needs pairing.
func (s *Session) refreshHexMapSoft(ctx context.Context) error {
	if err := s.refreshHexMap(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	return nil
}

// syncHexMapForSelection re-pulls the hex map when the selected session belongs
// to another project than the one on screen. The daemon already pushes
// plan.hexmap.updated on ordinary changes, so a project that has not changed
// needs no extra call.
func (s *Session) syncHexMapForSelection(ctx context.Context) error {
	selected, ok := s.ctl.Agent().SelectedSession()
	if !ok {
		return nil
	}
	projectID := strings.TrimSpace(selected.ProjectID)
	if projectID == "" || projectID == s.ctl.Hive().Snapshot().ProjectID {
		return nil
	}
	return s.refreshHexMapSoft(ctx)
}

// applyHexMapSnapshot applies a snapshot carried directly on an event payload.
// It reports whether the payload held a valid snapshot.
func (s *Session) applyHexMapSnapshot(payload json.RawMessage) bool {
	if len(payload) == 0 || string(payload) == "null" {
		return false
	}
	var snap protocol.PlanHexMapSnapshot
	if err := json.Unmarshal(payload, &snap); err != nil || snap.Validate() != nil {
		return false
	}
	return s.ctl.Hive().ApplySnapshot(snap) == nil
}

// isHexMapUnavailable reports whether a daemon has no map to serve yet or does
// not know the active hex map method at all.
func isHexMapUnavailable(err error) bool {
	if errors.Is(err, client.ErrNotSupported) {
		return true
	}
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) &&
		(rpcErr.Code == client.CodeNotFound || rpcErr.Code == client.CodeMethodNotFound)
}

// refreshBots reads the bots honeycombd serves and fills the Bots tab: the
// bots the person created on this computer, which run a session of their own,
// and the bots an external adapter of an earlier release serves.
//
// The conversation of every bot that runs a session is read as well, with what
// its agent is doing right now, because a paired device lists the sessions of
// projects alone: the Bots tab is the one place the phone keeps what a bot's
// agent said. The escalations the bots raised are read with them, so a bot that
// waits for a person is unblocked from the phone.
//
// One bot the daemon refuses to tell about never hides the others: its refusal
// is reported as a refetch that could not be applied, while a refused device
// credential still ends the read.
func (s *Session) refreshBots(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	bots, err := s.rc.Bots(rctx)
	cancel()
	if err != nil {
		return s.fail(fmt.Errorf("session: read the bot list: %w", err))
	}
	summaries := make([]app.BotSummary, 0, len(bots))
	for _, info := range bots {
		summary, ok := botSummary(info)
		if !ok {
			continue
		}
		summaries = append(summaries, summary)
	}
	if err := s.ctl.Bots().ApplyBots(summaries); err != nil {
		return fmt.Errorf("session: apply the bot list: %w", err)
	}
	for _, bot := range summaries {
		if bot.Kind != app.BotKindCustom || !bot.HasSession() {
			continue
		}
		if err := s.refreshState(ctx, bot.SessionID); err != nil {
			if errors.Is(err, ErrNeedsPairing) {
				return err
			}
			// A bot the person created a moment ago carries the session id the
			// computer gave it before the session holds a state or a line, so
			// the tab stays quiet instead of reporting a failure to read it.
			if !isSessionUnavailable(err) {
				s.reportApplyError(refreshEvent, err)
			}
			continue
		}
		if err := s.refreshBotTranscript(ctx, bot.SessionID); err != nil {
			if errors.Is(err, ErrNeedsPairing) {
				return err
			}
			if !isSessionUnavailable(err) {
				s.reportApplyError(refreshEvent, err)
			}
		}
	}
	if err := s.refreshEscalations(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	return nil
}

// botSummary maps one bot honeycombd lists to the row the Bots tab shows. A bot
// the person created on this computer runs a session of its own and carries its
// own name, description, agent and availability; a bot an external adapter of
// an earlier release serves is listed under the domain it answers for, with the
// adapters behind it. A bot that names neither is dropped: the phone never
// invents a conversation target the computer did not report.
func botSummary(info client.BotInfo) (app.BotSummary, bool) {
	id := strings.TrimSpace(info.ID)
	if id == "" {
		return app.BotSummary{}, false
	}
	if info.IsNative() {
		name := strings.TrimSpace(info.Name)
		if name == "" {
			name = strings.TrimSpace(info.Title)
		}
		if name == "" {
			name = id
		}
		return app.BotSummary{
			ID:          id,
			Kind:        app.BotKindCustom,
			Name:        name,
			Status:      botStatus(info),
			SessionID:   strings.TrimSpace(info.SessionID),
			Agent:       strings.TrimSpace(info.Agent),
			Description: strings.TrimSpace(info.Description),
			Enabled:     info.Enabled,
		}, true
	}
	domain := strings.TrimSpace(info.Domain)
	if domain == "" {
		return app.BotSummary{}, false
	}
	name := strings.TrimSpace(info.Title)
	if name == "" {
		name = domain
	}
	status := app.BotStatusOffline
	if info.Online {
		status = app.BotStatusOnline
	}
	return app.BotSummary{
		ID:       id,
		Kind:     app.BotKindDomain,
		Name:     name,
		DomainID: domain,
		Role:     strings.Join(info.Adapters, ", "),
		Status:   status,
	}, true
}

// botStatus maps what honeycombd reports about a bot to the availability the
// Bots tab shows. A bot the computer reports disabled, or one that holds no
// session yet, answers nothing and reads offline; one inside a turn, or one
// that waits for a person to answer an escalation it raised, reads busy.
func botStatus(info client.BotInfo) app.BotStatus {
	if !info.Enabled || strings.TrimSpace(info.SessionID) == "" {
		return app.BotStatusOffline
	}
	switch strings.TrimSpace(info.Status) {
	case client.BotStatusRunning, client.BotStatusAwaitingDecision:
		return app.BotStatusBusy
	default:
		return app.BotStatusOnline
	}
}

// refreshBotTranscript reads the conversation of the session a bot runs, which
// is what the Bots tab shows when the operator opens the bot.
func (s *Session) refreshBotTranscript(ctx context.Context, sessionID string) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	messages, err := s.rc.SessionMessages(rctx, sessionID)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the conversation of a bot: %w", err))
	}
	s.ctl.Bots().SetMessages(sessionID, messages)
	return nil
}

// refreshEscalations reads the requests bots raised for a person to answer.
// Answering one is the only say a paired device has over a bot, so the phone
// reads them with the bots themselves. A computer that does not serve the
// method holds no escalation the phone could show, which leaves the cards away
// instead of reporting a failure the operator cannot act on.
func (s *Session) refreshEscalations(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	escalations, err := s.rc.BotEscalationList(rctx, client.BotEscalationListParams{Limit: botEscalationLimit})
	if err != nil {
		if isBotEscalationUnavailable(err) {
			s.ctl.Bots().ApplyEscalations(nil)
			return nil
		}
		return s.fail(fmt.Errorf("session: read the escalations of the bots: %w", err))
	}
	s.ctl.Bots().ApplyEscalations(escalations)
	return nil
}

// isSessionUnavailable reports whether a computer holds nothing for a session
// yet, which a bot that was just created answers with until its first turn.
func isSessionUnavailable(err error) bool {
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == client.CodeNotFound
}

// isBotEscalationUnavailable reports whether a computer serves no escalations
// at all: one running without bots says so with a method-not-found refusal, and
// an earlier daemon knows no escalation method.
func isBotEscalationUnavailable(err error) bool {
	if errors.Is(err, client.ErrNotSupported) {
		return true
	}
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == client.CodeMethodNotFound
}

// loadSelected reads the transcript of one session and its live state. The
// transcript is what the operator opened, so it reaches the screen before the
// live state is asked for: a broker that refuses session.state - one running
// without coding agents says so with a JSON-RPC refusal - leaves the live state
// unknown instead of hiding the conversation, and the refusal is reported as a
// refresh that could not be applied. A refused credential still ends the read.
func (s *Session) loadSelected(ctx context.Context, sessionID string) error {
	rctx, cancel := rpcContext(ctx)
	messages, err := s.rc.SessionMessages(rctx, sessionID)
	cancel()
	if err != nil {
		return s.fail(fmt.Errorf("session: read the transcript: %w", err))
	}
	s.ctl.Agent().SetMessages(sessionID, messages)
	if err := s.refreshState(ctx, sessionID); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	// The Usage tab of the conversation the operator opened is read with it:
	// honeycombd holds the last snapshot the agent of the session reported.
	if err := s.refreshUsageSoft(ctx, sessionID); err != nil {
		return err
	}
	return nil
}

func (s *Session) refreshState(ctx context.Context, sessionID string) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	state, err := s.rc.SessionState(rctx, sessionID)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the session state: %w", err))
	}
	// What the agent of a bot is doing belongs to the Bots tab, which holds the
	// conversation that agent answers in; the sessions of projects belong to
	// the Agent tab.
	if s.ctl.Bots().OwnsSession(state.SessionID) {
		if err := s.ctl.Bots().SetState(state); err != nil {
			return fmt.Errorf("session: apply the session state: %w", err)
		}
		return nil
	}
	if err := s.ctl.Agent().SetState(state); err != nil {
		return fmt.Errorf("session: apply the session state: %w", err)
	}
	return nil
}

func (s *Session) refreshBadge(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	badge, err := s.rc.NotificationBadge(rctx)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the notification badge: %w", err))
	}
	if err := s.ctl.Bots().ApplyBadge(badge); err != nil {
		return fmt.Errorf("session: apply the notification badge: %w", err)
	}
	return nil
}

// refreshUsage reads the usage snapshot honeycombd holds for one session. A
// daemon that has none yet - a session whose agent reported nothing - answers
// not found, which leaves the Usage tab as it is instead of reporting a failure
// the operator cannot act on.
func (s *Session) refreshUsage(ctx context.Context, sessionID string) error {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil
	}
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	raw, err := s.rc.Call(rctx, client.MethodUsageGet, map[string]string{"sessionId": id})
	if err != nil {
		err = s.fail(fmt.Errorf("session: read the usage of session %s: %w", id, err))
		if errors.Is(err, ErrNeedsPairing) || !isUsageUnavailable(err) {
			return err
		}
		return nil
	}
	var snapshot protocol.UsageAndContextSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return fmt.Errorf("session: decode the usage snapshot of session %s: %w", id, err)
	}
	if err := s.ctl.Usage().ApplySnapshot(snapshot); err != nil {
		return fmt.Errorf("session: apply the usage snapshot: %w", err)
	}
	return nil
}

// refreshUsageSoft treats a usage read failure as a refetch error rather than a
// broken connection, except for a refused credential which needs pairing.
func (s *Session) refreshUsageSoft(ctx context.Context, sessionID string) error {
	if err := s.refreshUsage(ctx, sessionID); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	return nil
}

// refreshUsageFor reads the usage of the session an event names, when that is
// the conversation the operator is looking at, or when no conversation is open
// and the Usage tab shows whatever the daemon reported last.
func (s *Session) refreshUsageFor(ctx context.Context, sessionID string) error {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil
	}
	if selected := s.ctl.Agent().SelectedSessionID(); selected != "" && selected != id {
		return nil
	}
	return s.refreshUsageSoft(ctx, id)
}

// applyUsageSnapshot applies a usage snapshot carried directly on an event
// payload. It reports whether the payload held a valid snapshot.
func (s *Session) applyUsageSnapshot(payload json.RawMessage) bool {
	if len(payload) == 0 || string(payload) == "null" {
		return false
	}
	var snapshot protocol.UsageAndContextSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil || snapshot.Validate() != nil {
		return false
	}
	return s.ctl.Usage().ApplySnapshot(snapshot) == nil
}

// isUsageUnavailable reports whether a daemon holds no usage snapshot for a
// session yet, which one whose agent reported nothing answers, or serves no
// usage method at all.
func isUsageUnavailable(err error) bool {
	if errors.Is(err, client.ErrNotSupported) {
		return true
	}
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) &&
		(rpcErr.Code == client.CodeNotFound || rpcErr.Code == client.CodeMethodNotFound)
}

// refreshTheme reads the theme the computer is set to and paints the companion
// with it. The daemon reports the id of its active theme; the palette itself
// belongs to pkg/protocol, so the phone and the computer show the same colours.
func (s *Session) refreshTheme(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	raw, err := s.rc.Call(rctx, client.MethodThemeGet, nil)
	if err != nil {
		err = s.fail(fmt.Errorf("session: read the theme: %w", err))
		if errors.Is(err, ErrNeedsPairing) || !isHealthUnavailable(err) {
			return err
		}
		return nil
	}
	var answer struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return fmt.Errorf("session: decode the theme: %w", err)
	}
	theme, err := app.ThemeForID(answer.ID)
	if err != nil {
		return fmt.Errorf("session: resolve the theme of the broker: %w", err)
	}
	if err := s.ctl.SetTheme(theme); err != nil {
		return fmt.Errorf("session: apply the theme: %w", err)
	}
	return nil
}

// refreshThemeSoft reports a theme the companion can not read or resolve as a
// refetch error, so the phone keeps painting with the theme it has.
func (s *Session) refreshThemeSoft(ctx context.Context) error {
	if err := s.refreshTheme(ctx); err != nil {
		if errors.Is(err, ErrNeedsPairing) {
			return err
		}
		s.reportApplyError(refreshEvent, err)
	}
	return nil
}

// checkProtocol compares the protocol version the broker reports with the one
// this build speaks. A broker that serves no health at all is left alone; one
// that speaks another version is reported to the screen, which names both.
func (s *Session) checkProtocol(ctx context.Context) {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	health, err := s.rc.Health(rctx)
	if err != nil {
		err = s.fail(fmt.Errorf("session: read the health of the broker: %w", err))
		if errors.Is(err, ErrNeedsPairing) || isHealthUnavailable(err) {
			return
		}
		s.reportApplyError(refreshEvent, err)
		return
	}
	version := strings.TrimSpace(health.ProtocolVersion)
	if version == "" || version == protocol.Version {
		return
	}
	if s.hooks.OnProtocolMismatch != nil {
		s.hooks.OnProtocolMismatch(version)
	}
}

// isHealthUnavailable reports whether a broker serves no system.health at all,
// which an older daemon answers with a method-not-found refusal.
func isHealthUnavailable(err error) bool {
	if errors.Is(err, client.ErrNotSupported) {
		return true
	}
	var rpcErr *client.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == client.CodeMethodNotFound
}

// DispatchGenUIAction sends one action the operator raised from a decision card
// to honeycombd. The broker records the identity of this phone (device:<id>) as
// the actor of the action, so a phone answers a card in its own name and never
// in the name of the person at the computer.
func (s *Session) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	ack, err := s.rc.DispatchGenUIAction(rctx, event)
	if err != nil {
		return protocol.UIActionAck{}, s.fail(fmt.Errorf("session: dispatch the GenUI action: %w", err))
	}
	return ack, nil
}

// MarkNotificationsRead acknowledges the notifications the operator has read, so
// the unread badge of the broker clears. The daemon answers with the badge that
// is left and publishes it, which is what the phone paints.
func (s *Session) MarkNotificationsRead(ctx context.Context, ack client.ReadAck) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	if err := s.rc.MarkRead(rctx, ack); err != nil {
		return s.fail(fmt.Errorf("session: acknowledge the notifications: %w", err))
	}
	return nil
}

func (s *Session) snapshot(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	snapshot, err := s.rc.GenUISnapshot(rctx, protocol.GenUISnapshotRequest{})
	if err != nil {
		return s.fail(fmt.Errorf("session: read the GenUI snapshot: %w", err))
	}
	if boot := s.rc.BootID(); boot != "" && snapshot.BootID != boot {
		// A snapshot of a boot the stream already left behind. Applying it would
		// put the surfaces of a dead boot back on screen; the refetch the reset
		// woke reads the snapshot of the boot the stream follows now.
		return nil
	}
	if err := s.ctl.ApplyGenUISnapshot(snapshot); err != nil {
		if s.hooks.OnSnapshotError != nil {
			s.hooks.OnSnapshotError(err)
		}
		return fmt.Errorf("session: apply the GenUI snapshot: %w", err)
	}
	if s.hooks.OnSnapshot != nil {
		s.hooks.OnSnapshot(snapshot)
	}
	return nil
}

// fail recognizes a refused credential: it clears the stored token once and
// reports that the phone has to pair again.
func (s *Session) fail(err error) error {
	if err == nil || !errors.Is(err, client.ErrUnauthorized) {
		return err
	}
	s.authOnce.Do(func() {
		if clearErr := s.tokens.Clear(); clearErr != nil {
			err = errors.Join(err, fmt.Errorf("session: clear the refused credential: %w", clearErr))
		}
		if s.hooks.OnUnauthorized != nil {
			s.hooks.OnUnauthorized(err)
		}
	})
	return fmt.Errorf("%w: %w", ErrNeedsPairing, err)
}

func (s *Session) reportApplyError(event client.Event, err error) {
	if s.hooks.OnApplyError != nil {
		s.hooks.OnApplyError(event, err)
	}
}

func (s *Session) notifyApplied() {
	if s.hooks.OnApplied != nil {
		s.hooks.OnApplied()
	}
}

// rpcContext bounds one broker call when the caller's context has no deadline.
func rpcContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, rpcTimeout)
}

// waitRetry sleeps for delay and reports false when ctx ended first. A retry
// wake-up ends the wait early, so returning to the foreground dials at once.
func waitRetry(ctx context.Context, delay time.Duration, retry <-chan struct{}) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-retry:
		return true
	case <-ctx.Done():
		return false
	}
}

func reconnectBounds(policy client.ReconnectPolicy) (time.Duration, time.Duration) {
	minDelay := policy.MinDelay
	if minDelay <= 0 {
		minDelay = 100 * time.Millisecond
	}
	maxDelay := policy.MaxDelay
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	return minDelay, maxDelay
}

func nextDelay(current, maxDelay time.Duration) time.Duration {
	next := current * 2
	if next <= 0 || next > maxDelay {
		return maxDelay
	}
	return next
}
