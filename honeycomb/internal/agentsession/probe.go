package agentsession

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// Probe starts the agent of a session that has no conversation yet, asks what
// can be picked in it with the options of stored applied, and ends it again.
// Nothing is stored, and the conversation the agent opened for the question is
// removed from its history when the agent allows that.
func (m *Manager) Probe(ctx context.Context, stored Session) (_ []acp.ConfigOption, err error) {
	caps, err := m.cfg.AgentFor(stored.Agent)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrClosed
	}
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()

	ctx, cancel := context.WithTimeoutCause(ctx, m.cfg.StartTimeout,
		fmt.Errorf("the agent was not ready within %s", m.cfg.StartTimeout))
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	defer func() { err = notReady(ctx, err) }()

	launch, err := m.cfg.LaunchFor(ctx, stored.runBy(caps))
	if err != nil {
		return nil, err
	}
	defer launch.ended()()
	if err := checkFolder(launch.WorkingDir); err != nil {
		return nil, err
	}
	client, err := acp.Start(ctx, caps, launch.profile(caps.ID), append([]acp.Option{acp.WithClock(m.cfg.Now), acp.WithSecrets(launch.Secrets...)}, m.cfg.ClientOptions...)...)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.Initialize(ctx); err != nil {
		return nil, fmt.Errorf("start %s: %w", displayName(caps), err)
	}
	conversation, err := client.NewSession(ctx)
	if err != nil {
		if signedOut(err) {
			return nil, signInError(displayName(caps))
		}
		return nil, fmt.Errorf("open a conversation with %s: %w", displayName(caps), err)
	}
	// Not every agent keeps a history a host may edit.
	defer func() { _ = client.DeleteSession(ctx, conversation) }()
	live := &link{client: client, sessionID: conversation}
	return live.configure(ctx, caps, stored.Options)
}
