package client

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The pull request watch surface of the daemon. A session opts in to watch one
// pull request in the background; the daemon polls the forge, wakes the session
// with one of the six events and stops on a stop condition. Watching shares the
// pull request state machine of the merge train: a pull request the train queued
// is never babysat twice.
const (
	// MethodPRWatchStart opts a session in to watch one pull request.
	MethodPRWatchStart = "pr.watch.start"
	// MethodPRWatchStatus lists every watch of the daemon.
	MethodPRWatchStatus = "pr.watch.status"
	// MethodPRWatchStop ends one watch at the request of its session.
	MethodPRWatchStop = "pr.watch.stop"
	// EventPRWatchEvent is published for every event that wakes a watching session.
	EventPRWatchEvent = "pr.watch.event"
)

// PRWatchStartParams asks the daemon to watch one pull request from one
// session. OptIn has to be true: watching costs tokens and stays off until the
// session asks for it.
type PRWatchStartParams struct {
	WatchID         string `json:"watchId,omitempty"`
	SessionID       string `json:"sessionId"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	Tier            string `json:"tier,omitempty"`
	Repo            string `json:"repo"`
	Number          int    `json:"number"`
	HeadSHA         string `json:"headSha,omitempty"`
	PRURL           string `json:"prUrl,omitempty"`
	OptIn           bool   `json:"optIn"`
	PollSeconds     int    `json:"pollSeconds,omitempty"`
	MaxPolls        int    `json:"maxPolls,omitempty"`
	MaxTokens       int    `json:"maxTokens,omitempty"`
}

// PRWatchEvent is one wake-up event of a watch.
type PRWatchEvent struct {
	WatchID   string    `json:"watchId"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	HeadSHA   string    `json:"headSha,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	Repo      string    `json:"repo,omitempty"`
	Number    int       `json:"number,omitempty"`
}

// PRWatchView is one watch as the daemon reports it.
type PRWatchView struct {
	ID         string         `json:"id"`
	SessionID  string         `json:"sessionId"`
	Repo       string         `json:"repo,omitempty"`
	Number     int            `json:"number"`
	HeadSHA    string         `json:"headSha,omitempty"`
	PRURL      string         `json:"prUrl,omitempty"`
	State      string         `json:"state"`
	StopReason string         `json:"stopReason,omitempty"`
	Polls      int            `json:"polls"`
	TokensUsed int            `json:"tokensUsed"`
	MaxPolls   int            `json:"maxPolls"`
	MaxTokens  int            `json:"maxTokens"`
	Events     []PRWatchEvent `json:"events,omitempty"`
	StartedAt  time.Time      `json:"startedAt"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	StoppedAt  *time.Time     `json:"stoppedAt,omitempty"`
}

// PRWatchList is every watch the daemon knows.
type PRWatchList struct {
	Watches []PRWatchView `json:"watches"`
}

// PRWatchStopParams ends one watch.
type PRWatchStopParams struct {
	WatchID   string `json:"watchId"`
	SessionID string `json:"sessionId,omitempty"`
}

// PRWatchStart asks the daemon to watch a pull request from one session. The
// request is checked before it is sent: an opt-in that is missing, a subagent
// watching or a pull request without a number never reaches the daemon.
func (b *rpcBase) PRWatchStart(ctx context.Context, params PRWatchStartParams) (PRWatchView, error) {
	if strings.TrimSpace(params.SessionID) == "" {
		return PRWatchView{}, fmt.Errorf("%w: sessionId is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(params.Repo) == "" {
		return PRWatchView{}, fmt.Errorf("%w: repo is required", ErrInvalidConfig)
	}
	if params.Number <= 0 {
		return PRWatchView{}, fmt.Errorf("%w: pull request number %d is not valid", ErrInvalidConfig, params.Number)
	}
	if !params.OptIn {
		return PRWatchView{}, fmt.Errorf("%w: watching needs an explicit opt-in", ErrInvalidConfig)
	}
	var out PRWatchView
	if err := b.callInto(ctx, MethodPRWatchStart, params, &out); err != nil {
		return PRWatchView{}, err
	}
	return out, nil
}

// PRWatchStatus lists every watch of the daemon.
func (b *rpcBase) PRWatchStatus(ctx context.Context) (PRWatchList, error) {
	var out PRWatchList
	if err := b.callInto(ctx, MethodPRWatchStatus, nil, &out); err != nil {
		return PRWatchList{}, err
	}
	return out, nil
}

// PRWatchStop ends one watch at the request of its session.
func (b *rpcBase) PRWatchStop(ctx context.Context, params PRWatchStopParams) (PRWatchView, error) {
	if strings.TrimSpace(params.WatchID) == "" {
		return PRWatchView{}, fmt.Errorf("%w: watchId is required", ErrInvalidConfig)
	}
	var out PRWatchView
	if err := b.callInto(ctx, MethodPRWatchStop, params, &out); err != nil {
		return PRWatchView{}, err
	}
	return out, nil
}
