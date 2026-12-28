package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// agentOptionsTTL is how long an answer of an agent about its options is good
// for. A new model or a new sign-in shows up after that, or when a shell asks
// for a fresh answer.
const agentOptionsTTL = 10 * time.Minute

// agentOptionsMemory keeps what the agents offered, so that opening a picker
// does not start a process every time.
type agentOptionsMemory struct {
	mu    sync.Mutex
	known map[string]rememberedOptions
}

type rememberedOptions struct {
	options []client.AgentOption
	at      time.Time
}

// agentOptionsKey names one question: which agent, which account of it, where,
// with what picked. The account belongs in the key because two sign-ins of one
// agent reach different models and different limits.
func agentOptionsKey(stored agentsession.Session) string {
	// The encoder sorts the keys of a map.
	raw, _ := json.Marshal([]any{stored.Agent, stored.Account, stored.ProjectRoot, stored.Options})
	return string(raw)
}

func (m *agentOptionsMemory) get(key string, now time.Time) ([]client.AgentOption, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found, ok := m.known[key]
	if !ok || now.Sub(found.at) > agentOptionsTTL {
		return nil, false
	}
	return found.options, true
}

func (m *agentOptionsMemory) put(key string, options []client.AgentOption, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.known == nil {
		m.known = map[string]rememberedOptions{}
	}
	maps.DeleteFunc(m.known, func(_ string, old rememberedOptions) bool { return now.Sub(old.at) > agentOptionsTTL })
	m.known[key] = rememberedOptions{options: options, at: now}
}

// forget drops every answer. A changed agent may offer something else.
func (m *agentOptionsMemory) forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.known)
}

func agentOptions(options []acp.ConfigOption) []client.AgentOption {
	out := make([]client.AgentOption, 0, len(options))
	for _, option := range options {
		next := client.AgentOption{
			ID: option.ID, Name: option.Name, Category: option.Category, Current: option.Current,
			Choices: make([]client.AgentOptionChoice, 0, len(option.Choices)),
		}
		for _, choice := range option.Choices {
			next.Choices = append(next.Choices, client.AgentOptionChoice(choice))
		}
		out = append(out, next)
	}
	return out
}

// handleAgentOptions answers agent.options. It runs the agent, so it stays on
// the trusted local socket.
func (d *Daemon) handleAgentOptions(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.AgentOptionsParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	p.Account = strings.TrimSpace(p.Account)
	agent, err := d.sessionAgentFor(p.Agent, p.Account)
	if err != nil {
		return nil, err
	}
	if p.Agent = agent; p.Agent == "" {
		return nil, invalidParams("agent is required")
	}
	if d.agents == nil {
		return nil, refused(errors.New("this daemon runs without coding agents"))
	}
	if err := d.checkSessionAgent(p.Agent); err != nil {
		return nil, err
	}
	if err := d.checkSessionAccount(p.Agent, p.Account); err != nil {
		return nil, err
	}
	root := d.projectRoot(strings.TrimSpace(p.ProjectID))
	if root == "" {
		return nil, notFound("project %q is not found", p.ProjectID)
	}
	picked, err := pickedOptions(p.Options)
	if err != nil {
		return nil, err
	}
	return d.askAgentOptions(ctx, agentsession.Session{Agent: p.Agent, Account: p.Account, ProjectRoot: root, Options: picked}, p.Fresh)
}

// askAgentOptions returns what an agent offers to pick, from memory when the
// answer is recent and nobody asked for a fresh one, or from the agent itself.
func (d *Daemon) askAgentOptions(ctx context.Context, question agentsession.Session, fresh bool) ([]client.AgentOption, error) {
	key := agentOptionsKey(question)
	if !fresh {
		if known, ok := d.agentOptions.get(key, d.cfg.Now()); ok {
			return known, nil
		}
	}
	// A probe runs the agent in the settings folder of the account, so it counts
	// as running there: a removal of the account cancels it and waits for it
	// before the folder goes away.
	probeCtx, endProbe, err := d.useAccount(question.Account, ctx)
	if err != nil {
		return nil, refused(err)
	}
	defer endProbe()
	found, err := d.agents.Probe(probeCtx, question)
	if err != nil {
		return nil, refused(err)
	}
	options := agentOptions(found)
	d.agentOptions.put(key, options, d.cfg.Now())
	return options, nil
}

// pickedOptions checks the values a shell picked.
func pickedOptions(options map[string]string) (map[string]string, error) {
	const maxOptions, maxOptionBytes = 32, 512
	if len(options) == 0 {
		return nil, nil
	}
	if len(options) > maxOptions {
		return nil, invalidParams("at most %d options can be set", maxOptions)
	}
	for id, value := range options {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(value) == "" || len(id) > maxOptionBytes || len(value) > maxOptionBytes {
			return nil, invalidParams("every option needs an id and a value of at most %d bytes", maxOptionBytes)
		}
	}
	return maps.Clone(options), nil
}

// handleSessionConfigure answers session.configure. The agent takes the picks
// over right before its next turn.
func (d *Daemon) handleSessionConfigure(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SessionConfigure
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.SessionID)
	if id == "" || len(p.Options) == 0 {
		return nil, invalidParams("sessionId and options are required")
	}
	picked, err := pickedOptions(p.Options)
	if err != nil {
		return nil, err
	}
	err = d.sessions.update(id, func(record *sessionRecord) {
		// A new map: readers of the store hold on to the old one.
		merged := maps.Clone(record.Session.Options)
		if merged == nil {
			merged = map[string]string{}
		}
		maps.Copy(merged, picked)
		record.Session.Options = merged
	})
	if errors.Is(err, errSessionNotFound) {
		return nil, notFound("session %q is not found", id)
	} else if err != nil {
		return nil, internalError(err)
	}
	record, ok := d.sessions.Find(id)
	if !ok {
		return nil, notFound("session %q is not found", id)
	}
	d.publish(string(agentsession.TopicUpdated), map[string]string{"sessionId": id})
	return record.Session, nil
}

// launchFor says where and how the agent of a session runs: in the working copy
// the session owns or shares, or in the project folder of a session without one.
//
// A copy that is gone is an error. The agent never falls back to the project
// folder, because a conversation that was opened for a copy must not start
// editing the files of the user.
//
// The account of the session adds the variable that points the agent at its own
// settings folder; it stays with this launch, so two accounts run at the same
// time without seeing each other.
func (d *Daemon) launchFor(_ context.Context, stored agentsession.Session) (agentsession.Launch, error) {
	dir := stored.ProjectRoot
	if record, ok := d.sessions.Find(stored.ID); ok {
		if owner, copied := record.workingCopy(); copied != nil {
			folder, err := d.sessionCopy(owner, copied)
			if err != nil {
				return agentsession.Launch{}, err
			}
			dir = folder
		}
	}
	launch := agentsession.Launch{WorkingDir: dir}
	if spec, ok := findCustomAgentSpec(d.acp.registry.ListCustom(), stored.Agent); ok {
		launch.Env = maps.Clone(spec.Env)
	}
	if err := d.applyAccountEnv(&launch, stored); err != nil {
		return agentsession.Launch{}, err
	}
	// The capabilities of an isolated account reach it before its agent starts:
	// the managed skills are projected into its settings folder, and the agent is
	// handed the bridge of the capability broker in the form it reads. A
	// conversation without an account is the Default sign-in and is left alone.
	if err := d.applyAccountCapabilities(&launch, stored); err != nil {
		return agentsession.Launch{}, err
	}
	d.offerDispatch(&launch, stored)
	// The capability bridge is added after the dispatch server, and its
	// revocation is chained after the one that server ends with, so neither
	// takes the other away.
	d.offerCapabilities(&launch, stored)
	return launch, nil
}
