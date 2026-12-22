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
)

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
	// subscription stays up; later events or a reconnect refill the reads.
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
	// OnDisconnected runs when a connected Run ends, including on error.
	OnDisconnected func(err error)
}

// Session is one paired phone's view of one honeycombd broker.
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
	// authOnce keeps one refused credential from calling OnUnauthorized on
	// every later RPC.
	authOnce sync.Once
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
	return &Session{
		ctl:    ctl,
		rc:     rc,
		tokens: tokens,
		hooks:  hooks,
		reconn: cfg.Reconnect,
		resets: make(chan struct{}, 1),
	}, nil
}

// Run subscribes to the broker's event stream and keeps the read models
// filled until ctx is cancelled. A dropped subscription is retried with
// exponential backoff. Rebuilding the subscription, a daemon restart (cursor
// reset) and an events.truncated notice all refetch every read model, because
// events alone cannot prove what changed while the phone was away.
func (s *Session) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.rc.SetCursorResetHandler(func(reset client.CursorReset) {
		s.cursor.Store(0)
		s.ctl.ResetGenUIBoot(reset.BootID)
		select {
		case s.resets <- struct{}{}:
		default:
		}
	})
	defer s.rc.SetCursorResetHandler(nil)
	defer func() { _ = s.rc.Close() }()

	minDelay, maxDelay := reconnectBounds(s.reconn)
	delay := minDelay
	connected := false
	var runErr error
	defer func() {
		if connected && s.hooks.OnDisconnected != nil {
			s.hooks.OnDisconnected(runErr)
		}
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		subCtx, cancel := context.WithCancel(ctx)
		events, err := s.rc.Subscribe(subCtx, s.cursor.Load())
		if err == nil {
			if refreshErr := s.Refresh(ctx); refreshErr != nil {
				cancel()
				if errors.Is(refreshErr, ErrNeedsPairing) {
					runErr = refreshErr
					return runErr
				}
				s.reportApplyError(client.Event{Type: "session.refresh"}, refreshErr)
			} else {
				if !connected {
					connected = true
					if s.hooks.OnConnected != nil {
						s.hooks.OnConnected()
					}
				}
				s.notifyApplied()
			}
		} else if errors.Is(err, client.ErrClosed) {
			cancel()
			return nil
		} else if errors.Is(err, client.ErrUnauthorized) {
			cancel()
			runErr = s.fail(err)
			return runErr
		} else {
			cancel()
			s.reportApplyError(client.Event{Type: "session.refresh"}, err)
		}

		if err == nil {
			open := true
			for open {
				select {
				case <-ctx.Done():
					cancel()
					return nil
				case <-s.resets:
					if err := s.Refresh(ctx); err != nil {
						if errors.Is(err, ErrNeedsPairing) {
							cancel()
							runErr = err
							return err
						}
						s.reportApplyError(client.Event{Type: eventSessionUpdated}, err)
					} else {
						s.notifyApplied()
					}
				case ev, ok := <-events:
					if !ok {
						open = false
						break
					}
					delay = minDelay
					if ev.Type != protocol.EventLogTruncatedType {
						for {
							cur := s.cursor.Load()
							if ev.Seq <= cur {
								break
							}
							if s.cursor.CompareAndSwap(cur, ev.Seq) {
								break
							}
						}
					}
					if err := s.applyEvent(ctx, ev); err != nil {
						if errors.Is(err, ErrNeedsPairing) {
							cancel()
							runErr = err
							return err
						}
						s.reportApplyError(ev, err)
						continue
					}
					s.notifyApplied()
				}
			}
		}
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil
		}
		delay = nextDelay(delay, maxDelay)
	}
}

// applyEvent applies one daemon event to the controller. Events that the
// session must refetch rather than trust are handled here; the remaining
// controller events pass through Controller.ApplyEvent.
func (s *Session) applyEvent(ctx context.Context, event client.Event) error {
	switch event.Type {
	case protocol.EventLogTruncatedType:
		return s.Refresh(ctx)
	case eventSessionUpdated:
		return s.refreshSessions(ctx)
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
		return s.refreshState(ctx, notice.SessionID)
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
	s.notifyApplied()
	return nil
}

// Refresh refetches every read model the phone holds: the session list, the
// selected transcript and live state, the GenUI snapshot and the unread badge.
func (s *Session) Refresh(ctx context.Context) error {
	if err := s.refreshSessions(ctx); err != nil {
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
// permission questions and refreshes that session's state.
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
		return err
	}
	s.notifyApplied()
	return nil
}

// Stop cancels the running turn of one session and refreshes its state.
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
		return err
	}
	s.notifyApplied()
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

func (s *Session) loadSelected(ctx context.Context, sessionID string) error {
	rctx, cancel := rpcContext(ctx)
	messages, err := s.rc.SessionMessages(rctx, sessionID)
	cancel()
	if err != nil {
		return s.fail(fmt.Errorf("session: read the transcript: %w", err))
	}
	rctx, cancel = rpcContext(ctx)
	state, err := s.rc.SessionState(rctx, sessionID)
	cancel()
	if err != nil {
		return s.fail(fmt.Errorf("session: read the session state: %w", err))
	}
	s.ctl.Agent().SetMessages(sessionID, messages)
	if err := s.ctl.Agent().SetState(state); err != nil {
		return fmt.Errorf("session: apply the session state: %w", err)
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
