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
	// eventRefresh names the refetch of every read model in a report: a failure
	// there belongs to no single daemon event.
	eventRefresh = "session.refresh"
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

// Select chooses the session whose transcript and state the phone shows and
// loads both from the broker.
func (s *Session) Select(ctx context.Context, sessionID string) error {
	if err := s.ctl.Agent().SelectSession(sessionID); err != nil {
		return err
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
	s.notifyApplied()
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
	valid, err := s.ctl.Agent().Answer(request.SessionID, request.PermissionID, request.ChoiceID)
	if err != nil {
		return err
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
		return err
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

// SendMessage posts one plain text message of the operator to a session. The
// line the operator wrote stays on screen while the broker takes it, and the
// message the broker answers replaces it, so the transcript shows the message
// once whether the event or the answer reaches the phone first.
//
// A send the broker refused leaves no line behind and reaches the caller, which
// is what the screen explains to the operator.
func (s *Session) SendMessage(ctx context.Context, request app.SendRequest) error {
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

// refreshBots reads the bots honeycombd serves and fills the Bots tab. A
// domain bot is listed with the adapters that serve it and whether one of
// them is online.
func (s *Session) refreshBots(ctx context.Context) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	bots, err := s.rc.Bots(rctx)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the bot list: %w", err))
	}
	summaries := make([]app.BotSummary, 0, len(bots))
	for _, info := range bots {
		id := strings.TrimSpace(info.ID)
		domain := strings.TrimSpace(info.Domain)
		if id == "" || domain == "" {
			continue
		}
		name := strings.TrimSpace(info.Title)
		if name == "" {
			name = domain
		}
		status := app.BotStatusOffline
		if info.Online {
			status = app.BotStatusOnline
		}
		summaries = append(summaries, app.BotSummary{
			ID:       id,
			Kind:     app.BotKindDomain,
			Name:     name,
			DomainID: domain,
			Role:     strings.Join(info.Adapters, ", "),
			Status:   status,
		})
	}
	if err := s.ctl.Bots().ApplyBots(summaries); err != nil {
		return fmt.Errorf("session: apply the bot list: %w", err)
	}
	return nil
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
	return nil
}

func (s *Session) refreshState(ctx context.Context, sessionID string) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	state, err := s.rc.SessionState(rctx, sessionID)
	if err != nil {
		return s.fail(fmt.Errorf("session: read the session state: %w", err))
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
