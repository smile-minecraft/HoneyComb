package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// The native bots of this computer are the ones the person created. The daemon
// ships none and seeds none: a data directory without bots.json holds no bot, no
// bot workspace and no bot session, and the first bot comes from bot.create.
//
// Every bot owns two things of its own: an isolated folder below the data
// directory, <DataDir>/bots/<id>/workspace, that its agent works in, and one
// conversation session whose id the daemon derives from the bot id. Both are
// made by bot.create and only bot.delete takes them away again: bot.reset and
// bot.update stop the agent and start the conversation over, and neither ever
// touches a file the bot wrote.

// botSessionPrefix starts the id of the conversation session of a native bot.
// The daemon derives the id from the bot id, so bots.json never has to carry one
// and a session that is missing is recognized as missing instead of being looked
// up under an id nobody stored.
const botSessionPrefix = "bot-session-"

// botActorPrefix names the actor a bot session reaches the capability broker as.
// It is the identity the broker records on the plan draft a bot escalates.
const botActorPrefix = "bot:"

// botSessionID is the id of the conversation session of one native bot.
func botSessionID(botID string) string { return botSessionPrefix + botID }

// botActor is the actor of one native bot in the capability broker.
func botActor(botID string) string { return botActorPrefix + botID }

// botSessionOf reads the settings the conversation session of one bot runs with.
func botSessionOf(bot client.BotInfo) botSession {
	return botSession{BotID: bot.ID, Title: bot.Name, Agent: bot.Agent, Account: bot.Account, Options: bot.Options}
}

// handleBotGet answers bot.get.
func (d *Daemon) handleBotGet(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	bot, err := d.botByID(strings.TrimSpace(p.ID))
	if err != nil {
		return nil, err
	}
	return d.botAnswer(bot), nil
}

// handleBotCreate answers bot.create: the only way a bot comes to exist. The bot
// is stored first, then its isolated workspace and its conversation session are
// made. A bot whose folder or session could not be made is taken back out of the
// list, so no half-made bot stays behind.
func (d *Daemon) handleBotCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.BotCreateParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if err := checkBotSettings(p.Name, map[string]string{
		"description":   p.Description,
		"avatar":        p.Avatar,
		"domain":        p.Domain,
		"system prompt": p.SystemPrompt,
		"agent":         p.Agent,
		"account":       p.Account,
	}, p.Options); err != nil {
		return nil, err
	}
	if err := d.checkBotAgent(p.Agent); err != nil {
		return nil, err
	}
	bot, err := d.botStore.Create(p)
	if err != nil {
		return nil, botStoreError(err)
	}
	if _, err := d.botStore.EnsureWorkspace(bot.ID); err != nil {
		return nil, d.dropHalfMadeBot(bot.ID, err)
	}
	if _, err := d.openBotSession(ctx, bot); err != nil {
		return nil, d.dropHalfMadeBot(bot.ID, err)
	}
	d.publishBotUpdated(bot)
	return d.botAnswer(bot), nil
}

// handleBotUpdate answers bot.update. A change of the system prompt, the agent,
// the account or the picks of the model takes effect with the next message: the
// agent of the bot is stopped and its conversation started over, while the
// isolated workspace of the bot stays exactly where it is.
func (d *Daemon) handleBotUpdate(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.BotUpdateParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, invalidParams("a bot id is required")
	}
	before, err := d.botByID(p.ID)
	if err != nil {
		return nil, err
	}
	texts := map[string]string{}
	name := before.Name
	if p.Name != nil {
		name = *p.Name
	}
	for field, value := range map[string]*string{
		"description": p.Description, "avatar": p.Avatar, "domain": p.Domain,
		"system prompt": p.SystemPrompt, "agent": p.Agent, "account": p.Account,
	} {
		if value != nil {
			texts[field] = *value
		}
	}
	if err := checkBotSettings(name, texts, p.Options); err != nil {
		return nil, err
	}
	if p.Agent != nil {
		if err := d.checkBotAgent(*p.Agent); err != nil {
			return nil, err
		}
	}
	bot, err := d.botStore.Update(p)
	if err != nil {
		return nil, botStoreError(err)
	}
	if err := d.retuneBotSession(ctx, before, bot); err != nil {
		// The session of the bot could not carry the change, so the settings are
		// taken back: a bot whose stored settings say one thing while the session
		// it runs says another is a bot that lies to the person reading it. When
		// the rollback fails too, the state that stayed stored is what is
		// announced, so a shell never shows a bot that is not there.
		restored, rollbackErr := d.botStore.Update(botRestoringParams(before))
		if rollbackErr != nil {
			d.publishBotUpdated(bot)
			return nil, internalError(errors.Join(err, rollbackErr))
		}
		// The session follows the settings that are stored again, so the bot and
		// the session it runs never disagree. A session that still refuses is
		// reported: the stored settings are the ones a person reads.
		if retuneErr := d.retuneBotSession(ctx, bot, restored); retuneErr != nil {
			d.warnBot("the session of a bot could not be brought back to its stored settings", bot.ID, retuneErr)
		}
		d.publishBotUpdated(restored)
		return nil, internalError(err)
	}
	d.publishBotUpdated(bot)
	return d.botAnswer(bot), nil
}

// handleBotReset answers bot.reset: the conversation of the bot starts over with
// the settings the bot is stored with. The agent is stopped, the conversation it
// held is forgotten and the transcript of the bot is cleared. The isolated
// workspace of the bot is never touched, so a reset costs the bot its
// conversation and nothing it wrote.
func (d *Daemon) handleBotReset(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	bot, err := d.botByID(strings.TrimSpace(p.ID))
	if err != nil {
		return nil, err
	}
	if err := d.resetBotSession(ctx, bot); err != nil {
		return nil, internalError(err)
	}
	d.publishBotUpdated(bot)
	return d.botAnswer(bot), nil
}

// handleBotDelete answers bot.delete. The agent of the bot is stopped, its
// conversation session is removed with its transcript and the whole isolated
// folder of the bot - workspace included - is cleaned up. This is the only call
// that removes a workspace; bot.reset and bot.update never do.
func (d *Daemon) handleBotDelete(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	bot, err := d.botByID(strings.TrimSpace(p.ID))
	if err != nil {
		return nil, err
	}
	if err := d.dropBotSession(ctx, botSessionID(bot.ID)); err != nil {
		// The bot stays stored when its agent could not be stopped, so a second
		// call finishes the deletion instead of finding the bot gone with its
		// session still running.
		return nil, internalError(err)
	}
	if _, err := d.botStore.Delete(bot.ID); err != nil {
		// A delete that could not clean the folder still took the bot out of
		// bots.json. The bot is gone from every read by then, so the removal is
		// announced and its escalations are closed before the failure is
		// reported: a shell that never hears of it keeps a bot that answers
		// nothing, and its requests stay waiting for a bot that will never
		// answer them.
		if _, gone := d.botStore.Get(bot.ID); gone == nil {
			return nil, botStoreError(err)
		}
		d.announceBotDeleted(bot.ID)
		d.warnBot("the folder of a deleted bot was left behind", bot.ID, err)
		return nil, internalError(err)
	}
	d.announceBotDeleted(bot.ID)
	return map[string]any{"ok": true, "id": bot.ID}, nil
}

// announceBotDeleted closes every pending escalation of a bot that left the
// bot list and tells the connected shells that the bot is gone. The escalations
// go first: a shell that rebuilds its view from the deletion reads them in the
// same breath. A store that can not be written is reported rather than hidden,
// and the deletion is announced either way.
func (d *Daemon) announceBotDeleted(botID string) {
	closed, err := d.botEscalations.rejectPendingForBot(botID, "bot deleted")
	if err != nil {
		d.warnBot("the escalations of a deleted bot are still waiting", botID, err)
	}
	for _, escalation := range closed {
		d.publish(client.EventBotEscalationDecided, escalation.answer())
	}
	d.publish(client.EventBotDeleted, map[string]string{"id": botID})
}

// warnBot writes one line about a bot. A daemon built without a logger, as a
// test builds one, stays quiet.
func (d *Daemon) warnBot(message, botID string, err error) {
	if err == nil || d.logger == nil {
		return
	}
	d.logger.Warn(message, "bot", botID, daemonlog.ErrorKey, err)
}

// botRestoringParams turns a bot as it was stored back into the update that
// restores it, so a change whose follow-up failed is taken back in one write.
func botRestoringParams(bot client.BotInfo) client.BotUpdateParams {
	name, description, avatar := bot.Name, bot.Description, bot.Avatar
	domain, systemPrompt, agent := bot.Domain, bot.SystemPrompt, bot.Agent
	account, enabled := bot.Account, bot.Enabled
	// An empty map clears the picks, which is how a bot that had none before
	// the change gets them back.
	options := cloneBotOptions(bot.Options)
	if options == nil {
		options = map[string]string{}
	}
	return client.BotUpdateParams{
		ID: bot.ID, Name: &name, Description: &description, Avatar: &avatar,
		Domain: &domain, SystemPrompt: &systemPrompt, Agent: &agent,
		Account: &account, Options: options, Enabled: &enabled,
	}
}

// botByID reads one native bot and turns a missing one into the not-found answer
// of the control plane.
func (d *Daemon) botByID(id string) (client.BotInfo, error) {
	if id == "" {
		return client.BotInfo{}, invalidParams("a bot id is required")
	}
	bot, err := d.botStore.Get(id)
	if err != nil {
		return client.BotInfo{}, botStoreError(err)
	}
	return bot, nil
}

// botAnswer is one native bot as the control plane answers it: with the session
// it runs and what that session is doing right now. A bot whose session is gone
// answers with no session at all, so a shell never shows a bot that works
// nowhere.
func (d *Daemon) botAnswer(bot client.BotInfo) client.BotInfo {
	bot.Kind = client.BotKindNative
	id := botSessionID(bot.ID)
	if _, ok := d.sessions.Find(id); !ok {
		bot.SessionID, bot.Status = "", ""
		return bot
	}
	bot.SessionID, bot.Status = id, d.botStatus(bot, id)
	return bot
}

// botStatus reports what a bot does right now: it waits for a person while one
// of its escalations is open, it runs inside a turn, its last turn failed or it
// sits idle.
func (d *Daemon) botStatus(bot client.BotInfo, sessionID string) string {
	if d.botEscalations.hasPending(bot.ID) {
		return client.BotStatusAwaitingDecision
	}
	if d.agents != nil {
		if state, err := d.agents.State(sessionID); err == nil {
			switch {
			case state.Status.Busy():
				return client.BotStatusRunning
			case state.Status == agentsession.StatusFailed:
				return client.BotStatusFailed
			}
		}
	}
	return client.BotStatusIdle
}

// publishBotUpdated tells every connected shell what a bot looks like now: its
// settings, the session it runs and what that session is doing.
func (d *Daemon) publishBotUpdated(bot client.BotInfo) {
	d.publish(client.EventBotUpdated, d.botAnswer(bot))
}

// botWorkspace returns the isolated folder the agent of one bot works in. The
// folder is made again when it is missing, and a bot that left the list never
// gets one back: a bot that is gone can not be given a place to work.
func (d *Daemon) botWorkspace(botID string) (string, error) {
	workspace, err := d.botStore.EnsureWorkspace(botID)
	if err != nil {
		return "", fmt.Errorf("the workspace of bot %s is not available: %w", botID, err)
	}
	return workspace, nil
}

// openBotSession opens the one conversation session of a native bot. The session
// is durable: it lives in sessions.json with Kind "bot" and the id of its bot,
// so a bot answers in the same conversation across boots.
func (d *Daemon) openBotSession(_ context.Context, bot client.BotInfo) (client.Session, error) {
	session, err := d.sessions.AddBot(botSessionOf(bot))
	if err != nil {
		return client.Session{}, fmt.Errorf("open the session of bot %s: %w", bot.ID, err)
	}
	d.publish(eventSessionCreated, session)
	return session, nil
}

// dropBotSession stops the agent of a bot session and removes the session with
// its transcript. It is the session side of bot.delete: the isolated folder of
// the bot is removed by the bot store afterwards.
func (d *Daemon) dropBotSession(ctx context.Context, sessionID string) error {
	if d.agents != nil {
		// The retirement mark goes away with this call: a stop that failed leaves
		// the session able to answer again.
		defer d.agents.ForgetSession(sessionID)
		if err := d.agents.CloseSession(ctx, sessionID); err != nil {
			return err
		}
	}
	removed, err := d.sessions.Delete(sessionID)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return nil
		}
		return err
	}
	d.dropSessionAttachments(removed.ID)
	d.forgetSessionUsage(removed.ID)
	d.dispatch.forget(removed.ID)
	d.publish(eventSessionDeleted, map[string]string{"sessionId": removed.ID, "projectId": removed.ProjectID})
	return nil
}

// retuneBotSession makes the conversation session of a bot carry the settings
// the bot has now and starts its conversation over when any of them changed, so
// the next message is led by the new system prompt, agent, account and picks
// instead of by the old conversation. The isolated workspace of the bot is left
// alone: a bot that was retuned keeps every file it wrote.
func (d *Daemon) retuneBotSession(ctx context.Context, before, after client.BotInfo) error {
	sessionID := botSessionID(after.ID)
	if _, ok := d.sessions.Find(sessionID); !ok {
		// A bot without its session gets one, so an update never leaves a bot
		// that can not answer at all.
		_, err := d.openBotSession(ctx, after)
		return err
	}
	settings := botSessionOf(after)
	if before.Name != after.Name || before.Agent != after.Agent || before.Account != after.Account || !maps.Equal(before.Options, after.Options) {
		if _, err := d.sessions.retuneBotSession(sessionID, settings); err != nil {
			return fmt.Errorf("store the settings of bot %s on its session: %w", after.ID, err)
		}
	}
	if before.SystemPrompt == after.SystemPrompt && before.Agent == after.Agent &&
		before.Account == after.Account && maps.Equal(before.Options, after.Options) {
		return nil
	}
	// The prompt, the agent, the account or the picks of the model changed, so
	// the conversation the agent held is no longer the one the bot asks for: it
	// starts over with the settings stored right now.
	return d.resetBotSession(ctx, after)
}

// resetBotSession stops the conversation of one bot and starts it over: the
// agent is stopped, the conversation the provider held is forgotten and the
// transcript is cleared, so the next message is led by the settings of the bot
// as they are stored and by nothing of the conversation before it. No file of
// the isolated workspace of the bot is touched.
func (d *Daemon) resetBotSession(ctx context.Context, bot client.BotInfo) error {
	sessionID := botSessionID(bot.ID)
	if _, ok := d.sessions.Find(sessionID); !ok {
		// The session of a bot that lost it is opened again rather than left
		// missing: reset answers with a bot that can answer.
		_, err := d.openBotSession(ctx, bot)
		return err
	}
	if d.agents != nil {
		if err := d.agents.Reset(ctx, sessionID); err != nil {
			return fmt.Errorf("start the conversation of bot %s over: %w", bot.ID, err)
		}
	}
	if _, err := d.sessions.clearConversation(sessionID); err != nil && !errors.Is(err, errSessionNotFound) {
		return fmt.Errorf("clear the conversation of bot %s: %w", bot.ID, err)
	}
	// The images of the messages that are gone belong to no message any more.
	d.dropSessionAttachments(sessionID)
	d.publish(string(agentsession.TopicUpdated), map[string]string{"sessionId": sessionID})
	return nil
}

// dropHalfMadeBot takes a bot back out of the list when its folder or its
// session could not be made, so no bot stays stored that can not work anywhere.
func (d *Daemon) dropHalfMadeBot(id string, cause error) error {
	if _, err := d.botStore.Delete(id); err != nil {
		return internalError(errors.Join(cause, err))
	}
	return internalError(cause)
}

// checkBotAgent refuses an agent this daemon does not know at all. Whether that
// agent is installed on this computer is not decided here: a bot keeps its
// settings, and its first turn reports a missing install the way a session does.
func (d *Daemon) checkBotAgent(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || d.acp == nil {
		return nil
	}
	if _, err := d.acp.matrix.Lookup(id); err != nil {
		return invalidParams("the coding agent %q is not known", id)
	}
	return nil
}

// checkBotSettings refuses a bot whose name, stored text or picked options the
// bot store would not keep, so the caller reads an invalid-params answer instead
// of an internal error.
func checkBotSettings(name string, texts map[string]string, options map[string]string) error {
	if _, err := botName(name); err != nil {
		return invalidParams("%v", err)
	}
	for field, value := range texts {
		if err := checkBotText(field, value); err != nil {
			return invalidParams("%v", err)
		}
	}
	if err := checkBotOptions(options); err != nil {
		return invalidParams("%v", err)
	}
	return nil
}

// botStoreError turns a refusal of the bot store into the answer of the control
// plane: a bot that is not there is a not-found, an identifier the store refuses
// is an invalid-params, and anything else is internal.
func botStoreError(err error) error {
	switch {
	case errors.Is(err, errBotNotFound):
		return notFound("%v", err)
	case errors.Is(err, errInvalidBotID), errors.Is(err, errBotExists), errors.Is(err, errBotInvalid):
		return invalidParams("%v", err)
	}
	return internalError(err)
}

// botToolBackend serves the broker-owned L1 bot tools from this daemon: the
// projects a bot session may observe, the read-only summary of one of them and
// the plan draft a bot escalates to a person. The broker owns the identity and
// the authorization of every call; this backend only reads and records what the
// broker resolved, and it never creates an executable work item.
type botToolBackend struct{ d *Daemon }

// ListProjects implements capbroker.BotToolBackend. An empty domain lists every
// project of this computer, which is the zero-domain default of a bot that names
// no domain.
func (b botToolBackend) ListProjects(ctx context.Context, domainID string) ([]capbroker.BotProject, error) {
	hive, err := b.d.engine()
	if err != nil {
		return nil, errors.New("this daemon has no HiveWork engine open")
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	domainID = strings.TrimSpace(domainID)
	out := make([]capbroker.BotProject, 0, len(projects))
	for _, project := range projects {
		if domainID != "" && project.DomainID != domainID {
			continue
		}
		out = append(out, capbroker.BotProject{ProjectID: project.ID, DomainID: project.DomainID, Name: project.Name})
	}
	return out, nil
}

// ProjectSummary implements capbroker.BotToolBackend: the read-only view of one
// project with the number of its work items per status. DomainID is reported as
// the engine holds it, so the domain scope of the broker is enforced against the
// real domain of the project instead of a value a caller sent.
func (b botToolBackend) ProjectSummary(ctx context.Context, projectID string) (capbroker.BotProjectSummary, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return capbroker.BotProjectSummary{}, errors.New("a project id is required")
	}
	hive, err := b.d.engine()
	if err != nil {
		return capbroker.BotProjectSummary{}, errors.New("this daemon has no HiveWork engine open")
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return capbroker.BotProjectSummary{}, err
	}
	project, ok := findProject(projects, projectID)
	if !ok {
		return capbroker.BotProjectSummary{}, fmt.Errorf("project %q is not registered", projectID)
	}
	summary, err := hive.Summary(ctx, engine.SummaryInput{ProjectID: projectID, ListLimit: 1})
	if err != nil {
		return capbroker.BotProjectSummary{}, err
	}
	return capbroker.BotProjectSummary{
		ProjectID:  project.ID,
		DomainID:   project.DomainID,
		Name:       project.Name,
		OpenWork:   summary.WorkCounts["open"],
		ActiveWork: summary.WorkCounts["in_progress"] + summary.WorkCounts["blocked"],
		ReviewWork: summary.WorkCounts["review"],
	}, nil
}

// CreatePlanDraft implements capbroker.BotToolBackend: it records the plan draft
// as an escalation of the bot that asked for it, waiting for a person. No work
// item is created and nothing is dispatched: the plan of the project is created
// when a person approves the escalation.
func (b botToolBackend) CreatePlanDraft(ctx context.Context, draft capbroker.BotPlanDraft) (capbroker.BotPlanDraft, error) {
	botID := strings.TrimPrefix(strings.TrimSpace(draft.RequestedBy), botActorPrefix)
	bot, err := b.d.botStore.Get(botID)
	if err != nil {
		return capbroker.BotPlanDraft{}, fmt.Errorf("the bot %q that asked for the plan is not stored on this computer", botID)
	}
	projectID := strings.TrimSpace(draft.ProjectID)
	if projectID == "" {
		return capbroker.BotPlanDraft{}, errors.New("a plan draft names the project it is for")
	}
	escalation, err := b.d.raiseBotEscalation(bot, botEscalationInput{
		SessionID: botSessionID(bot.ID),
		Title:     draft.Title,
		Question:  draft.Rationale,
		ProjectID: projectID,
		Steps:     draft.Steps,
	})
	if err != nil {
		return capbroker.BotPlanDraft{}, err
	}
	draft.DraftID, draft.ProjectID = escalation.ID, projectID
	draft.DomainID = escalation.DomainID
	draft.Status = capbroker.BotPlanDraftPendingHuman
	if strings.TrimSpace(draft.RequestedBy) == "" {
		draft.RequestedBy = botActor(bot.ID)
	}
	return draft, nil
}
