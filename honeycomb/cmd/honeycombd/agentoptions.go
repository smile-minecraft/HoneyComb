package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/promptprelude"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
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
//
// The HoneyComb context block of the conversation rides on the launch as well,
// so the agent reads it in front of its first message without it ever reaching
// the transcript of the session.
//
// The conversation session of a native bot is its own case: its agent works in
// the isolated workspace of that bot, reads the system prompt of the bot and
// changes nothing. It is read-only and never hands work to another agent, so the
// dispatch server is never mounted for it.
func (d *Daemon) launchFor(_ context.Context, stored agentsession.Session) (agentsession.Launch, error) {
	launch, isolated, err := d.launchDirFor(stored)
	if err != nil {
		return agentsession.Launch{}, err
	}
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
	if !isolated {
		// A bot session of this computer is a bot, not a lead: it hands no work
		// to another agent, so it never gets the dispatch server.
		d.offerDispatch(&launch, stored)
	}
	// The capability bridge is added after the dispatch server, and its
	// revocation is chained after the one that server ends with, so neither
	// takes the other away.
	d.offerCapabilities(&launch, stored)
	// The prelude is rendered after every capability and dispatch server has
	// been mounted so it describes only the tools this launch actually carries.
	d.applyPrelude(&launch, stored)
	// The shared toolchain cache and the parallel job bound of this computer ride
	// on every launch, whatever agent it is: a swarm then downloads and compiles a
	// dependency once instead of once per agent.
	d.toolCacheOverlay(&launch, stored)
	// How long the process of a session may rest follows from its place: the
	// conversation the user opened keeps it longest, and a task a swarm handed
	// out for one answer the shortest.
	launch.IdleTimeout = d.idleTimeoutFor(stored)
	return launch, nil
}

// launchDirFor says where the agent of a session works and whether that is the
// isolated workspace of a native bot.
//
// The conversation session of a bot works in <DataDir>/bots/<id>/workspace and
// nowhere else, reads the system prompt of the bot and may change nothing. A
// workspace that can not be reached is an error: a bot never falls back to a
// project folder or to the data directory it sits in.
func (d *Daemon) launchDirFor(stored agentsession.Session) (agentsession.Launch, bool, error) {
	record, known := d.sessions.Find(stored.ID)
	if known && record.Session.IsBot() {
		bot, err := d.botStore.Get(record.Session.BotID)
		if err != nil {
			return agentsession.Launch{}, true, fmt.Errorf("the bot %s of this session is not stored: %w", record.Session.BotID, err)
		}
		workspace, err := d.botWorkspace(bot.ID)
		if err != nil {
			return agentsession.Launch{}, true, err
		}
		return agentsession.Launch{
			WorkingDir:   workspace,
			SystemPrompt: bot.SystemPrompt,
			ReadOnly:     true,
		}, true, nil
	}
	dir := stored.ProjectRoot
	if known {
		if owner, copied := record.workingCopy(); copied != nil {
			folder, err := d.sessionCopy(owner, copied)
			if err != nil {
				return agentsession.Launch{}, false, err
			}
			dir = folder
		}
	}
	// A task a swarm handed out for reading alone changes nothing: its agent
	// works where the conversation it belongs to works, and the session asks the
	// person before any permission it would need to write, so a read-only task
	// costs no working copy of its own.
	return agentsession.Launch{WorkingDir: dir, ReadOnly: d.sessionIsReadOnly(stored.ID)}, false, nil
}

// applyPrelude renders the HoneyComb context block of one conversation into the
// launch it starts with.
//
// The block is what the agent reads in front of the first message: what it is
// for, how a lead collaborates with its workers, the skill index of a lead, the
// swarm quota the pools allow and the language the user asked to be answered
// in. It travels in Launch.Prelude, which the session manager hands to the agent
// beside the first message and keeps out of the transcript, so the conversation
// the user reads is the conversation the user wrote.
//
// The role follows the place of the conversation in the dispatch tree: the
// conversation the user opened leads the work, and the one a lead handed out is
// a worker inside the scope it was given. A conversation the store does not
// know is a question about the options of an agent, which sends no message at
// all, so it gets no block.
func (d *Daemon) applyPrelude(launch *agentsession.Launch, stored agentsession.Session) {
	record, ok := d.sessions.Find(stored.ID)
	if !ok {
		return
	}
	role := protocol.RunRoleLead
	switch {
	case record.Session.IsBot():
		// A bot is the L1 of this computer: it observes and asks, so its block is
		// the subagent boundary of the role it reaches the broker as.
		role = protocol.RunRoleBot
	case record.Session.ParentID != "":
		role = protocol.RunRoleWorker
	}
	// Standard providers statically known not to support dynamic MCP (and with
	// no isolated config adapter) will not receive launch.MCPServers over
	// session/new, so only an account-level bridge (HONEYCOMB_CAP_TOKEN) counts
	// as mounted for their prelude. Catalog and custom providers keep optimistic
	// detection based on launch.MCPServers because their support is negotiated
	// during initialize.
	canMountDynamicMCP := true
	if caps, err := d.acp.matrix.Lookup(stored.Agent); err == nil {
		_, isCustom := findCustomAgentSpec(d.acp.registry.ListCustom(), stored.Agent)
		if _, knownStandard := d.acp.standard[stored.Agent]; knownStandard && !isCustom && !caps.SupportsDynamicMCP && !caps.SupportsIsolatedMCPConfig {
			canMountDynamicMCP = false
		}
	}
	hasCapBroker := (canMountDynamicMCP && hasLaunchMCPServer(launch.MCPServers, capServerName)) || launch.Env[capTokenEnv] != ""
	hasDispatch := canMountDynamicMCP && hasLaunchMCPServer(launch.MCPServers, dispatchServerName)
	// Only a lead with the capability broker mounted carries the skill index.
	var skills capbroker.CompiledIndex
	if role == protocol.RunRoleLead && hasCapBroker {
		skills = d.previewSkills(role, record.Session.ProjectID)
	}
	result := promptprelude.Build(promptprelude.Input{
		Role:         role,
		Policy:       d.settings.promptInjection(),
		Concurrency:  d.settings.swarmQuota(),
		Skills:       skills,
		HasCapBroker: hasCapBroker,
		HasDispatch:  hasDispatch,
	})
	launch.Prelude = result.Text
}

// hasLaunchMCPServer reports whether servers includes a spec with the given name.
func hasLaunchMCPServer(servers []protocol.MCPServerSpec, name string) bool {
	for _, spec := range servers {
		if spec.Name == name {
			return true
		}
	}
	return false
}
