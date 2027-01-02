package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	daemonlog "github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	hpty "github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Gateway event types the Studio read models publish. A desktop shell that
// follows the event stream refetches the matching read model when one of them
// arrives, so every list stays live without polling.
const (
	eventProjectRegistered   = "project.registered"
	eventProjectRemoved      = "project.removed"
	eventWorkChanged         = "work.changed"
	eventSessionCreated      = "session.created"
	eventSessionRenamed      = "session.renamed"
	eventSessionDeleted      = "session.deleted"
	eventSessionMessage      = "session.message"
	eventNotificationCreated = "notification.created"
	eventNotificationsRead   = "notifications.read"
	eventUsageReported       = "usage.reported"
	eventPluginChanged       = "plugin.changed"
	eventThemeChanged        = "theme.changed"
)

// studioDomainSlug is the HiveWork domain a project registered from the
// Studio lands in when the caller names none.
const studioDomainSlug = "work"

// studioActor is the actor recorded on a work write that names none.
const studioActor = "studio"

// registerStudioMethods installs the Studio read models and their few write
// methods. Reads are served on both listeners, together with the writes a
// paired device has - opening a session, posting a plain text message of its
// own user, and driving a terminal of a registered project; every other write
// and the plugin execution stay on the trusted unix socket.
func (d *Daemon) registerStudioMethods() error {
	reads := map[string]gateway.RPCHandlerFunc{
		client.MethodProjectList:         d.handleProjectList,
		client.MethodSessionList:         d.handleSessionList,
		client.MethodSessionMessages:     d.handleSessionMessages,
		client.MethodBotList:             d.handleBotList,
		client.MethodBotGet:              d.handleBotGet,
		client.MethodBotEscalationList:   d.handleBotEscalationList,
		client.MethodNotificationsList:   d.handleNotificationsList,
		client.MethodUsageGet:            d.handleUsageGet,
		client.MethodPluginContributions: d.handlePluginContributions,
		client.MethodSystemCapabilities:  d.handleCapabilities,
		client.MethodWorkGet:             d.handleWorkGet,
		// The files of a registered project are a read model too: the daemon
		// resolves the folder itself and answers only paths below it.
		client.MethodProjectFiles:    d.handleProjectFiles,
		client.MethodProjectFileRead: d.handleProjectFileRead,
	}
	// localOnly reads name folders of this computer, so a paired device never
	// sees them.
	localOnly := map[string]gateway.RPCHandlerFunc{
		client.MethodSessionWorktreeCheck: d.handleSessionWorktreeCheck,
		// The lifecycle of a native bot stays on the trusted socket: it makes and
		// removes folders of this computer, so a paired device never creates,
		// changes, resets or removes a bot of somebody else's machine and never
		// raises a request in that bot's name. A paired device reads the bots and
		// their escalations, and answers one of them below.
		client.MethodBotCreate:   d.handleBotCreate,
		client.MethodBotUpdate:   d.handleBotUpdate,
		client.MethodBotDelete:   d.handleBotDelete,
		client.MethodBotReset:    d.handleBotReset,
		client.MethodBotEscalate: d.handleBotEscalate,
	}
	// pairedWrites are the writes a paired device may make: it opens a session
	// of a project of this computer, posts a plain text message of its own
	// user, and drives a terminal it opened in such a project itself. Every
	// handler holds a call from the remote gateway to its own narrower rules:
	// remoteSessionCreate, remoteSessionSend, remotePTYStart and the close of a
	// terminal the device owns.
	pairedWrites := map[string]gateway.RPCHandlerFunc{
		client.MethodSessionCreate:       d.handleSessionCreate,
		client.MethodSessionSend:         d.handleSessionSend,
		client.MethodBotEscalationDecide: d.handleBotEscalationDecide,
		client.MethodPTYStart:            d.handlePTYStart,
		client.MethodPTYClose:            d.handlePTYClose,
	}
	writes := map[string]gateway.RPCHandlerFunc{
		client.MethodProjectRegister:  d.handleProjectRegister,
		client.MethodProjectRemove:    d.handleProjectRemove,
		client.MethodWorkCreate:       d.handleWorkCreate,
		client.MethodWorkUpdate:       d.handleWorkUpdate,
		client.MethodSessionRename:    d.handleSessionRename,
		client.MethodSessionConfigure: d.handleSessionConfigure,
		client.MethodAgentOptions:     d.handleAgentOptions,
		client.MethodSessionDelete:    d.handleSessionDelete,
		// The images of a message are read on the local socket alone: a paired
		// device reads the transcript, never the pictures in it.
		client.MethodSessionAttachment: d.handleSessionAttachment,
		client.MethodNotificationsPush: d.handleNotificationsPush,
		client.MethodUsageReport:       d.handleUsageReport,
		client.MethodPluginRender:      d.handlePluginRender,
		client.MethodPluginCommand:     d.handlePluginCommand,
	}
	for name, handler := range reads {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range localOnly {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range writes {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	for name, handler := range pairedWrites {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	// The accounts of the coding agents stay on the trusted socket: the settings
	// folder of an account is nobody else's business.
	return d.registerAccountMethods()
}

// publish appends one Studio event to the gateway log.
func (d *Daemon) publish(kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	d.events.Append(gateway.GatewayEvent{Type: kind, Payload: raw, Timestamp: d.now().UTC()})
}

// decodeParams decodes the params of one call. Absent params decode to the
// zero value; malformed params are an invalid-params answer.
func decodeParams(params json.RawMessage, out any) error {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	if err := json.Unmarshal(params, out); err != nil {
		return &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	return nil
}

// invalidParams builds an invalid-params answer.
func invalidParams(format string, args ...any) error {
	return &gateway.RPCError{Code: codeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// internalError builds an internal-error answer.
func internalError(err error) error {
	return &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
}

// notFound builds a not-found answer.
func notFound(format string, args ...any) error {
	return &gateway.RPCError{Code: codeNotFound, Message: fmt.Sprintf(format, args...)}
}

// engine reports the HiveWork engine of the open runtime.
func (d *Daemon) engine() (engine.Engine, error) {
	rt := d.Runtime()
	if rt == nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: "the runtime is not open"}
	}
	hive := rt.Engine()
	if hive == nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: "the runtime opened no engine"}
	}
	return hive, nil
}

// capabilitiesResult names the optional method groups this daemon serves, so
// a shell can degrade feature by feature against an older daemon.
type capabilitiesResult struct {
	Version  string   `json:"version"`
	Features []string `json:"features"`
	PTY      bool     `json:"pty"`
}

// handleCapabilities answers system.capabilities.
func (d *Daemon) handleCapabilities(_ context.Context, _ json.RawMessage) (any, error) {
	out := capabilitiesResult{
		Version: d.cfg.Version,
		Features: []string{
			"projects", "work", "sessions", "bots", "notifications", "usage", "plugins", "pty", "events",
			"acp", "subscriptions", "workbee_model",
		},
		PTY: d.pty != nil,
	}
	if d.agents != nil {
		out.Features = append(out.Features, "agent_sessions")
	}
	return out, nil
}

// handleProjectList answers project.list with every registered project.
func (d *Daemon) handleProjectList(ctx context.Context, _ json.RawMessage) (any, error) {
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return nil, internalError(err)
	}
	if projects == nil {
		projects = []engine.Project{}
	}
	return projects, nil
}

// projectRegisterParams is the payload of project.register.
type projectRegisterParams struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	RootPath string `json:"rootPath"`
	Domain   string `json:"domain,omitempty"`
}

// handleProjectRegister answers project.register: it makes sure the domain
// exists and registers the project root, which must be an existing directory.
func (d *Daemon) handleProjectRegister(ctx context.Context, params json.RawMessage) (any, error) {
	var p projectRegisterParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	root := strings.TrimSpace(p.RootPath)
	if name == "" || root == "" {
		return nil, invalidParams("name and rootPath are required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, invalidParams("rootPath: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, invalidParams("rootPath %q is not a directory", abs)
	}
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	slug := strings.TrimSpace(p.Domain)
	if slug == "" {
		slug = studioDomainSlug
	}
	domain, err := hive.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: slug, Name: displayName(slug)})
	if err != nil {
		return nil, internalError(err)
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		if id, err = freeProjectID(ctx, hive, name, abs); err != nil {
			return nil, internalError(err)
		}
	}
	project, err := hive.RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: id,
		DomainID:  domain.ID,
		RootPath:  abs,
		CommonDir: abs,
		Name:      name,
	})
	if err != nil {
		return nil, internalError(err)
	}
	d.publish(eventProjectRegistered, map[string]string{"projectId": project.ID})
	return project, nil
}

// handleProjectRemove answers project.remove on the trusted local socket only:
// it unregisters the project from HiveWork without touching any files on disk.
func (d *Daemon) handleProjectRemove(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.ProjectRemoveParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.ProjectID)
	if id == "" {
		id = strings.TrimSpace(p.ID)
	}
	if id == "" {
		return nil, invalidParams("projectId is required")
	}
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	removed, err := hive.RemoveProject(ctx, engine.RemoveProjectInput{ProjectID: id})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return nil, notFound("project %q is not registered", id)
		}
		return nil, internalError(err)
	}
	if d.sessions != nil {
		for _, session := range d.sessions.List(removed.ID) {
			_, _ = d.deleteSession(ctx, client.SessionDeleteRequest{
				SessionID: session.ID,
				Worktree:  client.SessionWorktreeKeep,
			})
		}
	}
	d.publish(eventProjectRemoved, map[string]string{"projectId": removed.ID, "name": removed.Name})
	return client.ProjectRemoveResult{
		OK:       true,
		ID:       removed.ID,
		Name:     removed.Name,
		RootPath: removed.RootPath,
	}, nil
}

// freeProjectID picks the id of a project registered without one. A directory
// that is registered already keeps its project, and two directories of the same
// name get two projects instead of the second one replacing the first.
func freeProjectID(ctx context.Context, hive engine.Engine, name, root string) (string, error) {
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return "", err
	}
	taken := make(map[string]bool, len(projects))
	for _, project := range projects {
		if project.RootPath == root {
			return project.ID, nil
		}
		taken[project.ID] = true
	}
	base := "proj-" + name
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	return id, nil
}

// displayName capitalises a slug for a display title.
func displayName(slug string) string {
	if slug == "" {
		return slug
	}
	return strings.ToUpper(slug[:1]) + slug[1:]
}

// handleWorkGet answers work.get with one work item and its edges.
func (d *Daemon) handleWorkGet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		WorkID string `json:"workId"`
		ID     string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.WorkID)
	if id == "" {
		id = strings.TrimSpace(p.ID)
	}
	if id == "" {
		return nil, invalidParams("workId is required")
	}
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	detail, err := hive.GetWork(ctx, id)
	if err != nil {
		return nil, &gateway.RPCError{Code: codeNotFound, Message: err.Error()}
	}
	return detail, nil
}

// handleWorkCreate answers work.create.
func (d *Daemon) handleWorkCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var in engine.CreateWorkInput
	if err := decodeParams(params, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.Title) == "" {
		return nil, invalidParams("projectId and title are required")
	}
	if strings.TrimSpace(in.Actor) == "" {
		in.Actor = studioActor
	}
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	work, err := hive.CreateWork(ctx, in)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	d.publish(eventWorkChanged, map[string]string{"workId": work.WorkID, "projectId": work.ProjectID, "status": work.Status})
	d.askHexMap(work.ProjectID)
	return work, nil
}

// handleWorkUpdate answers work.update.
func (d *Daemon) handleWorkUpdate(ctx context.Context, params json.RawMessage) (any, error) {
	var in engine.UpdateWorkInput
	if err := decodeParams(params, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.WorkID) == "" {
		return nil, invalidParams("workId is required")
	}
	if strings.TrimSpace(in.Actor) == "" {
		in.Actor = studioActor
	}
	hive, err := d.engine()
	if err != nil {
		return nil, err
	}
	work, err := hive.UpdateWork(ctx, in)
	if err != nil {
		return nil, invalidParams("%v", err)
	}
	d.publish(eventWorkChanged, map[string]string{"workId": work.WorkID, "projectId": work.ProjectID, "status": work.Status})
	d.askHexMap(work.ProjectID)
	return work, nil
}

// handleSessionList answers session.list. A paired device learns that a session
// has a working copy, which branch it is on and where it started, but never the
// folder it lives in: those are folders of this computer.
func (d *Daemon) handleSessionList(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ProjectID string `json:"projectId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	sessions := d.sessions.List(strings.TrimSpace(p.ProjectID))
	if _, local := localCaller(ctx); !local {
		for i := range sessions {
			sessions[i] = sessions[i].WithoutWorktreePaths()
		}
	}
	return sessions, nil
}

// localCaller reports the identity of a call and whether it came over the
// trusted local socket. A call that carries no identity at all - a test that
// calls the handler itself - is treated as local, because nothing leaves the
// process.
func localCaller(ctx context.Context) (gateway.Identity, bool) {
	identity, ok := gateway.IdentityFromContext(ctx)
	if !ok {
		return gateway.Identity{}, true
	}
	return identity, identity.Kind() == gateway.IdentityKindLocal
}

// handleSessionCreate answers session.create. A session that asks for a working
// copy of its own gets one before the shell hears of it, so an open conversation
// always knows where it works.
//
// A paired device opens sessions of the projects registered on this computer
// and nothing else: it names the project, gets no working copy and hangs the
// session off no other one. The answer it reads names no folder of this
// computer, exactly like session.list.
func (d *Daemon) handleSessionCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionCreate
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	_, local := localCaller(ctx)
	if !local {
		if err := d.remoteSessionCreate(ctx, &p); err != nil {
			return nil, err
		}
	}
	opening, err := d.prepareSession(ctx, p)
	if err != nil {
		return nil, err
	}
	session, _, err := d.addSession(ctx, opening, nil)
	if err != nil {
		return nil, err
	}
	if !local {
		session = session.WithoutWorktreePaths()
	}
	return session, nil
}

// remoteSessionCreate holds a session a paired device asked for to the projects
// registered on this computer. A working copy lives in a folder of this
// computer and is made with the git of this computer, and a session under
// another one shares its copy, so neither belongs to a phone.
func (d *Daemon) remoteSessionCreate(ctx context.Context, p *client.SessionCreate) error {
	p.ProjectID = strings.TrimSpace(p.ProjectID)
	if p.ProjectID == "" {
		return invalidParams("projectId is required")
	}
	if err := d.checkProjectRegistered(ctx, p.ProjectID); err != nil {
		return err
	}
	if p.Worktree {
		return invalidParams("a paired device can not ask for a working copy of the project")
	}
	if strings.TrimSpace(p.ParentID) != "" {
		return invalidParams("a paired device can not open a session under another one")
	}
	return nil
}

// checkProjectRegistered refuses a project id this daemon has not registered,
// so a paired device can not open a session in a folder nobody gave the daemon.
func (d *Daemon) checkProjectRegistered(ctx context.Context, projectID string) error {
	hive, err := d.engine()
	if err != nil {
		return err
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return internalError(err)
	}
	for _, project := range projects {
		if project.ID == projectID {
			return nil
		}
	}
	return notFound("project %q is not registered", projectID)
}

// prepareSession makes everything a session needs, for the user or for the agent
// of another one, while nobody can find it.
func (d *Daemon) prepareSession(ctx context.Context, p client.SessionCreate) (*openingSession, error) {
	p.Account = strings.TrimSpace(p.Account)
	agent, err := d.sessionAgentFor(p.Agent, p.Account)
	if err != nil {
		return nil, err
	}
	p.Agent = agent
	if err := d.checkSessionAgent(p.Agent); err != nil {
		return nil, err
	}
	if err := d.checkSessionAccount(p.Agent, p.Account); err != nil {
		return nil, err
	}
	picked, err := pickedOptions(p.Options)
	if err != nil {
		return nil, err
	}
	p.Options = picked
	opening := &openingSession{}
	if p.Worktree {
		// Nobody hears of the session before its copy stands: a message or a
		// terminal that found it earlier would work in the project folder of the
		// user instead.
		if opening, err = d.prepareSessionInCopy(ctx, p); err != nil {
			return nil, err
		}
	} else if opening.session, err = d.sessions.Reserve(p); err != nil {
		return nil, invalidParams("%v", err)
	}
	return opening, nil
}

// openingSession is a session that has everything it needs and that nobody can
// find yet. It ends with addSession, or with dropOpening when it is not wanted
// after all. That is the last moment to take it back: a session somebody could
// have written in is never deleted by the daemon itself.
type openingSession struct {
	session client.Session
	// made is the working copy that was made for it, if it has one.
	made *sessionworktree.Copy
}

// addSession puts a prepared session into the list, together with its first
// message when it has one, and tells every shell about it. It returns the session
// as it is in the list, with the copy it shares. One that can not be added is
// dropped.
func (d *Daemon) addSession(ctx context.Context, opening *openingSession, first *client.SessionSend) (client.Session, client.SessionMessage, error) {
	defer d.sessions.Release(opening.session.ID)
	var session client.Session
	var message client.SessionMessage
	if err := d.addSessionForAccount(opening.session.Account, func() error {
		var err error
		session, message, err = d.sessions.Add(opening.session, first)
		return err
	}); err != nil {
		cleanup := d.dropOpening(ctx, opening)
		switch {
		case errors.Is(err, errAccountGoneForSession):
			reason := fmt.Errorf("%w; open a new conversation with another account", err)
			if cleanup != nil {
				reason = fmt.Errorf("%w (the working copy was taken back: %v)", reason, cleanup)
			}
			return session, message, refused(reason)
		case errors.Is(err, errSessionNotFound):
			// Its parent was deleted while it was being made.
			return session, message, refused(errors.Join(errParentDeleted, cleanup))
		}
		return session, message, internalError(errors.Join(err, cleanup))
	}
	// The event is what every connected shell and every paired device sees, so
	// it names the copy but not the folders of this computer; a local shell
	// reads the folders from session.list.
	d.publish(eventSessionCreated, session.WithoutWorktreePaths())
	if first != nil {
		d.publish(eventSessionMessage, message)
	}
	// A new conversation is a new mark on the hex map of its project, whether
	// the user opened it or the agent of another session asked for it.
	d.askHexMap(session.ProjectID)
	return session, message, nil
}

// dropOpening gives up a session that was never added. A copy without the
// session that owns it is a folder nobody can find again, so it goes along. It
// was made for this session and never worked, so its branch goes with it.
func (d *Daemon) dropOpening(ctx context.Context, opening *openingSession) error {
	d.sessions.Release(opening.session.ID)
	if opening.made == nil {
		return nil
	}
	back, err := sessionworktree.Remove(context.WithoutCancel(ctx), d.worktreeGit, *opening.made,
		sessionworktree.BranchRemoval{Name: opening.made.Branch, Whatever: true})
	if back.Notice != "" {
		err = errors.Join(err, errors.New(back.Notice))
	}
	return err
}

// handleSessionRename answers session.rename.
func (d *Daemon) handleSessionRename(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SessionRename
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.SessionID)
	title := strings.TrimSpace(p.Title)
	if id == "" || title == "" {
		return nil, invalidParams("sessionId and title are required")
	}
	session, err := d.sessions.Rename(id, title)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return nil, notFound("session %q is not found", id)
		}
		return nil, internalError(err)
	}
	d.publish(eventSessionRenamed, session.WithoutWorktreePaths())
	d.askHexMap(session.ProjectID)
	return session, nil
}

// handleSessionDelete answers session.delete. A copy that still holds work is a
// question for the user, and asking costs the session nothing: the look that
// comes first only reads, so the agent keeps running, the transcript stays and
// the copy stays with it. Only when the copy may go - the caller confirmed it,
// or it holds nothing to lose - is the agent stopped and its terminals closed,
// and the copy is looked at once more before it is removed. The project folder
// of the session is never touched.
func (d *Daemon) handleSessionDelete(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionDeleteRequest
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	result, err := d.deleteSession(ctx, p)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// deleteSession removes one session, or asks about its working copy.
func (d *Daemon) deleteSession(ctx context.Context, p client.SessionDeleteRequest) (client.SessionDeleteResult, error) {
	id := strings.TrimSpace(p.SessionID)
	if id == "" {
		return client.SessionDeleteResult{}, invalidParams("sessionId is required")
	}
	choice := strings.TrimSpace(p.Worktree)
	switch choice {
	case "", client.SessionWorktreeKeep, client.SessionWorktreeDiscard:
	default:
		return client.SessionDeleteResult{}, invalidParams("worktree %q is unknown; use %q or %q", choice, client.SessionWorktreeKeep, client.SessionWorktreeDiscard)
	}
	record, ok := d.sessions.Find(id)
	if !ok {
		return client.SessionDeleteResult{}, notFound("session %q is not found", id)
	}
	// The mark goes up between two tasks that start: one that is in the list by
	// now counts below as one that works in the copy, and a later one is refused.
	d.dispatch.mu.Lock()
	_, busy := d.deleting.LoadOrStore(id, false)
	d.dispatch.mu.Unlock()
	if busy {
		return client.SessionDeleteResult{}, refused(fmt.Errorf("session %q is being deleted already", id))
	}
	defer d.deleting.Delete(id)
	asked, question, err := d.askAboutSessionWorktree(ctx, record, choice)
	if err != nil {
		return client.SessionDeleteResult{}, err
	}
	if question {
		return asked, nil
	}
	if d.agents != nil {
		// The agent of a session that is going away is stopped and waited for,
		// and no message starts another one while the copy is being removed.
		// The mark goes away with this call: a session that stays - the answer
		// of the copy turned out to be a question, or the removal failed - has
		// to keep working.
		defer d.agents.ForgetSession(id)
		for _, sharing := range d.sessions.Sharing(id) {
			// The agents of these stop only when the copy they work in goes.
			defer d.agents.ForgetSession(sharing.ID)
		}
		d.deleting.Store(id, true)
		if err := d.agents.CloseSession(ctx, id); err != nil {
			return client.SessionDeleteResult{}, internalError(err)
		}
	}
	settled, drop, err := d.settleSessionWorktree(ctx, record, choice)
	if err != nil {
		return client.SessionDeleteResult{}, err
	}
	if !drop {
		// The copy holds work the caller has not answered about, or a folder
		// this daemon cannot account for: neither the session nor the copy was
		// deleted, and the session still answers.
		return settled, nil
	}
	children := d.sessions.Children(id)
	removed, err := d.sessions.Delete(id)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return client.SessionDeleteResult{}, notFound("session %q is not found", id)
		}
		if settled.Worktree != nil && settled.Worktree.Action == client.SessionWorktreeRemoved {
			// The copy is gone and only the record is left: calling again finds
			// the copy missing and finishes the deletion.
			return client.SessionDeleteResult{}, internalError(fmt.Errorf("%w; the working copy was already deleted, so deleting the session again finishes the job", err))
		}
		return client.SessionDeleteResult{}, internalError(err)
	}
	// The folder of images of the session goes with it; another session keeps
	// its own copy of any image it holds.
	d.dropSessionAttachments(removed.ID)
	d.forgetSessionUsage(removed.ID)
	d.dispatch.forget(removed.ID)
	d.publish(eventSessionDeleted, map[string]string{"sessionId": removed.ID, "projectId": removed.ProjectID})
	for _, child := range children {
		// What it handed out stays, and is an ordinary conversation now.
		d.publish(string(agentsession.TopicUpdated), map[string]string{"sessionId": child.ID})
	}
	// The map of the project loses the mark of the session that went away, and
	// the marks of the tasks it had handed out change with it.
	d.askHexMap(removed.ProjectID)
	settled.ID = removed.ID
	return settled, nil
}

// handleSessionMessages answers session.messages.
func (d *Daemon) handleSessionMessages(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	messages, err := d.sessions.Messages(strings.TrimSpace(p.SessionID), p.Limit)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return nil, &gateway.RPCError{Code: codeNotFound, Message: err.Error()}
		}
		return nil, invalidParams("%v", err)
	}
	return messages, nil
}

// handleSessionSend answers session.send: the message is stored on the
// session and broadcast on the event stream.
//
// A paired device posts a plain text message of its own user and nothing else:
// the words of the daemon, of an agent and of a bot are written on this
// computer, and the images of a message stay on the trusted socket. The actor
// of the delivery is the authenticated device, which deliverMessage takes from
// the connection identity, never from the author the payload names.
func (d *Daemon) handleSessionSend(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.SessionSend
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if _, local := localCaller(ctx); !local {
		if err := remoteSessionSend(&p); err != nil {
			return nil, err
		}
	}
	message, _, err := d.sendMessage(ctx, p)
	if err != nil {
		return nil, err
	}
	return message, nil
}

// remoteSessionSend holds a message a paired device posted to a plain text
// message of the user: a role it does not have is refused before anything is
// stored, so no transcript ever shows a phone as the daemon or as an agent.
func remoteSessionSend(p *client.SessionSend) error {
	if role := strings.TrimSpace(p.Role); role != "" && role != client.SessionRoleUser {
		return invalidParams("a paired device may only post a message of the user, not of role %q", role)
	}
	p.Role = client.SessionRoleUser
	if len(p.Attachments) > 0 {
		return invalidParams("a paired device may only post a plain text message")
	}
	if strings.TrimSpace(p.Text) == "" {
		return invalidParams("text is required")
	}
	return nil
}

// sendMessage stores a message of the user, or of the agent that handed the
// session out, and hands it to the agent of the session. The delivery says what
// became of a message that is stored already.
func (d *Daemon) sendMessage(ctx context.Context, p client.SessionSend) (client.SessionMessage, orchestrator.AgentDelivery, error) {
	var delivery orchestrator.AgentDelivery
	fail := func(err error) (client.SessionMessage, orchestrator.AgentDelivery, error) {
		return client.SessionMessage{}, delivery, err
	}
	if err := d.checkAccountOfSession(strings.TrimSpace(p.SessionID)); err != nil {
		return fail(err)
	}
	// An agent that already said in its handshake that it takes no images gets
	// no message that carries one: the message is refused here, before it is
	// stored, so nothing has to be undone and no image is dropped on the way.
	// A file that is not an image is still stored, and reaches the agent as
	// text or as a document instead.
	if len(p.Attachments) > 0 && d.agents != nil && draftsIncludeImage(p.Attachments) {
		if supported, known := d.agents.ImagesSupported(strings.TrimSpace(p.SessionID)); known && !supported {
			return fail(invalidParams("%s does not accept images in a prompt", d.agentNameOf(strings.TrimSpace(p.SessionID))))
		}
	}
	// The images travel inside this call: they are checked and stored before
	// the message that names them is written, so a transcript never points at
	// an image that is not there. storeMessage holds the images and the message
	// under one lock, and a send that fails takes back out only the images it
	// stored itself.
	message, err := d.storeMessage(p)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return fail(&gateway.RPCError{Code: codeNotFound, Message: err.Error()})
		}
		return fail(invalidParams("%v", err))
	}
	d.publish(eventSessionMessage, message)
	d.askHexMap(d.sessionProject(message.SessionID))
	delivery, err = d.deliverMessage(ctx, message)
	if err != nil {
		return fail(err)
	}
	return message, delivery, nil
}

// deliverMessage hands a stored message to the agent of its session and says
// what became of it.
func (d *Daemon) deliverMessage(ctx context.Context, message client.SessionMessage) (delivery orchestrator.AgentDelivery, err error) {
	// The transcript is the durable record of the message; handing it to a live
	// agent goes through the same session action router a GenUI agent_reply
	// uses, so both paths deliver a prompt the same way. Only a message the user
	// wrote is an agent prompt: an agent or bot message that is already in the
	// transcript must never be fed back to the agent that wrote it. A session
	// with no live agent answers session_inactive, which leaves the stored
	// transcript untouched: the router holds no message back.
	//
	// The actor of the delivery is the authenticated connection identity, the
	// same one genui.dispatchAction hands the runtime. The author of the payload
	// is a display name the caller wrote, so it is stored with the transcript and
	// never used as the identity that acts; a connection that carries no identity
	// is recorded as the router default actor.
	if d.genuiRouter != nil && message.Role == client.SessionRoleUser {
		actor, ok := gateway.ActorFromContext(ctx)
		if !ok {
			actor = orchestrator.DefaultRouterActor
		}
		delivery, err = d.genuiRouter.DeliverAgentMessage(agentsession.WithPromptID(ctx, message.ID), orchestrator.SessionMessage{
			SessionID:   message.SessionID,
			ProjectID:   d.sessionProject(message.SessionID),
			Actor:       actor,
			Text:        message.Text,
			Attachments: messageAttachments(message),
		})
		if err != nil {
			return delivery, internalError(err)
		}
		if d.agents != nil && delivery.State == orchestrator.DeliveryDenied {
			// The message is in the transcript already, so the refusal goes
			// right below it instead of making the caller send it twice.
			notice := "The agent did not get this message: " + delivery.Message + "."
			if err := (agentStore{d: d}).Notice(message.SessionID, notice); err != nil {
				return delivery, internalError(err)
			}
		}
	}
	return delivery, nil
}

// sessionProject reports the project of one stored session, or an empty string
// when the session is gone.
func (d *Daemon) sessionProject(sessionID string) string {
	for _, session := range d.sessions.List("") {
		if session.ID == sessionID {
			return session.ProjectID
		}
	}
	return ""
}

// handleBotList answers bot.list: the native bots the person created, in the
// order they were stored, followed by one bot per domain an adapter of the bot
// gateway actually serves. The adapter bots keep a shell of an earlier release
// reading the bots its adapters answer for; the native ones carry the session
// they run and what that session is doing. A data directory without a bot and
// without a configured adapter has no bots at all, so a clean daemon answers an
// empty list instead of inventing defaults nobody wired up.
func (d *Daemon) handleBotList(_ context.Context, params json.RawMessage) (any, error) {
	var filter client.BotListParams
	if err := decodeParams(params, &filter); err != nil {
		return nil, err
	}
	native := d.botStore.List(filter)
	out := make([]client.BotInfo, 0, len(native))
	for _, stored := range native {
		out = append(out, d.botAnswer(stored))
	}
	if filter.Kind == "" || filter.Kind == client.BotKindAdapter {
		out = append(out, d.adapterBots(filter)...)
	}
	return out, nil
}

// adapterBots is one bot per domain an adapter of the bot gateway serves,
// narrowed by the filter of bot.list. An adapter bot answers for as long as this
// daemon serves it, so it is reported as enabled and online.
func (d *Daemon) adapterBots(filter client.BotListParams) []client.BotInfo {
	served := map[bot.Domain][]string{}
	if d.bots != nil {
		for _, adapter := range d.bots.Adapters() {
			for _, domain := range adapter.Domains() {
				served[domain] = append(served[domain], adapter.Name())
			}
		}
	}
	out := make([]client.BotInfo, 0, len(served))
	for _, domain := range bot.Domains() {
		adapters := served[domain]
		if len(adapters) == 0 {
			continue
		}
		if filter.Domain != "" && filter.Domain != string(domain) {
			continue
		}
		out = append(out, client.BotInfo{
			ID:       "bot-" + string(domain),
			Kind:     client.BotKindAdapter,
			Domain:   string(domain),
			Title:    displayName(string(domain)) + " Bot",
			Adapters: adapters,
			Enabled:  true,
			Online:   true,
		})
	}
	return out
}

// handleNotificationsList answers notifications.list with the newest
// notifications first.
func (d *Daemon) handleNotificationsList(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Limit int `json:"limit"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	return d.notifications.List(p.Limit), nil
}

// handleNotificationsPush answers notifications.push: the notification joins
// the feed and the badge projection counts it as unread.
func (d *Daemon) handleNotificationsPush(_ context.Context, params json.RawMessage) (any, error) {
	var p client.NotificationPush
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	item, err := d.notify(p)
	if err != nil {
		return nil, err
	}
	return item, nil
}

// handleUsageGet answers usage.get with the last usage snapshot an agent
// reported for a session.
func (d *Daemon) handleUsageGet(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(p.SessionID)
	if id == "" {
		return nil, invalidParams("sessionId is required")
	}
	snap, ok := d.readModels.UsageSnapshot(id)
	if !ok {
		return nil, &gateway.RPCError{Code: codeNotFound, Message: "usage snapshot not found"}
	}
	if identity, ok := gateway.IdentityFromContext(ctx); ok && identity.Kind() == gateway.IdentityKindDevice {
		// The folder of a working copy is a folder on this machine, so a paired
		// phone reads the branch and counts of the copy but never its path.
		snap = withoutWorktreePath(snap)
	}
	return snap, nil
}

// withoutWorktreePath returns the snapshot with the local path of its working
// copy removed and the git summary of the snapshot left as it was otherwise.
func withoutWorktreePath(s protocol.UsageAndContextSnapshot) protocol.UsageAndContextSnapshot {
	if s.Git == nil {
		return s
	}
	git := *s.Git
	git.WorktreePath = ""
	s.Git = &git
	return s
}

// handleUsageReport answers usage.report: an agent host records the usage and
// context snapshot of one session.
func (d *Daemon) handleUsageReport(_ context.Context, params json.RawMessage) (any, error) {
	var snap protocol.UsageAndContextSnapshot
	if err := decodeParams(params, &snap); err != nil {
		return nil, err
	}
	if snap.UpdatedAt.IsZero() {
		snap.UpdatedAt = d.now().UTC()
	}
	if err := snap.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if err := d.readModels.SetUsageSnapshot(snap); err != nil {
		return nil, internalError(err)
	}
	d.publish(eventUsageReported, map[string]string{"sessionId": snap.SessionID, "projectId": snap.ProjectID})
	return map[string]any{"ok": true, "sessionId": snap.SessionID}, nil
}

// handlePluginContributions answers plugin.contributions: every plugin the
// host knows with the contributions its enabled runtime registered.
func (d *Daemon) handlePluginContributions(_ context.Context, _ json.RawMessage) (any, error) {
	statuses := pluginStatuses(d.plugins)
	byID := make(map[string]*client.PluginContributions, len(statuses))
	out := make([]client.PluginContributions, 0, len(statuses))
	for _, status := range statuses {
		out = append(out, client.PluginContributions{
			ID: status.ID, Name: status.Name, Version: status.Version, Runtime: status.Runtime,
			State: string(status.State), Trusted: status.Trusted, Reason: status.Reason,
			Contributes: protocol.PluginContributes{},
		})
	}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	if d.plugins != nil {
		registry := d.plugins.Registry()
		for _, entry := range registry.Channels() {
			if target, ok := byID[entry.PluginID]; ok {
				target.Contributes.Channels = append(target.Contributes.Channels, entry.Contribution)
			}
		}
		for _, entry := range registry.Surfaces() {
			if target, ok := byID[entry.PluginID]; ok {
				target.Contributes.Surfaces = append(target.Contributes.Surfaces, entry.Contribution)
			}
		}
		for _, entry := range registry.UsageActions() {
			if target, ok := byID[entry.PluginID]; ok {
				target.Contributes.UsageActions = append(target.Contributes.UsageActions, entry.Contribution)
			}
		}
		for _, entry := range registry.Commands() {
			if target, ok := byID[entry.PluginID]; ok {
				target.Contributes.Commands = append(target.Contributes.Commands, entry.Contribution)
			}
		}
	}
	return out, nil
}

// handlePluginRender answers plugin.render: the owning plugin renders one
// surface into a validated declarative UI tree.
func (d *Daemon) handlePluginRender(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SurfaceID string          `json:"surfaceId"`
		Payload   json.RawMessage `json:"payload,omitempty"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.SurfaceID) == "" {
		return nil, invalidParams("surfaceId is required")
	}
	node, err := d.plugins.RenderSurface(ctx, p.SurfaceID, p.Payload)
	if err != nil {
		return nil, pluginCallError(err)
	}
	return node, nil
}

// handlePluginCommand answers plugin.command: the owning plugin runs one
// registered command.
func (d *Daemon) handlePluginCommand(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		CommandID string          `json:"commandId"`
		Payload   json.RawMessage `json:"payload,omitempty"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.CommandID) == "" {
		return nil, invalidParams("commandId is required")
	}
	result, err := d.plugins.InvokeCommand(ctx, p.CommandID, p.Payload)
	if err != nil {
		return nil, pluginCallError(err)
	}
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	d.publish(eventPluginChanged, map[string]string{"commandId": p.CommandID})
	return map[string]json.RawMessage{"result": result}, nil
}

// pluginCallError maps a plugin runtime failure onto an RPC answer.
func pluginCallError(err error) error {
	if errors.Is(err, plugins.ErrHandlerNotFound) {
		return &gateway.RPCError{Code: codeNotFound, Message: err.Error()}
	}
	return internalError(err)
}

// ptyStartResult is the answer of pty.start.
type ptyStartResult struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// handlePTYStart answers pty.start: a login shell, or the named command, on a
// new pseudo-terminal whose bytes stream over the gateway /pty/{id} socket. A
// terminal of a session opens in the working copy the session owns, a terminal
// of a project in the folder of that project.
//
// A paired device has none of that freedom: remotePTYStart narrows the call to
// the shell of this computer in the folder of a registered project or of a
// session of one, and the terminal it opened is remembered as its own.
func (d *Daemon) handlePTYStart(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.PTYStart
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	identity, local := localCaller(ctx)
	pairedOwner := ""
	if !local {
		owner, err := d.remotePTYStart(ctx, &p)
		if err != nil {
			return nil, err
		}
		pairedOwner = owner
	}
	unset, endAccountUse, err := d.accountPTYStart(&p)
	if err != nil {
		return nil, err
	}
	defer endAccountUse()
	command := strings.TrimSpace(p.Command)
	if command == "" {
		command = defaultShell()
	}
	dir := strings.TrimSpace(p.Dir)
	owner := strings.TrimSpace(p.SessionID)
	if project := strings.TrimSpace(p.ProjectID); project != "" {
		if dir != "" {
			return nil, invalidParams("projectId and dir cannot both say where the terminal opens")
		}
		if owner != "" {
			return nil, invalidParams("projectId and sessionId cannot both say where the terminal opens")
		}
		projectDir, err := d.registeredProjectDir(ctx, project)
		if err != nil {
			return nil, err
		}
		dir = projectDir
	}
	if owner != "" {
		if dir != "" {
			return nil, invalidParams("sessionId and dir cannot both say where the terminal opens")
		}
		sessionDir, err := d.sessionTerminalDir(owner)
		if err != nil {
			return nil, err
		}
		dir = sessionDir
	}
	if dir != "" {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return nil, invalidParams("dir %q is not a directory", dir)
		}
	}
	env := dropEnvKeys(append(os.Environ(), "TERM=xterm-256color"), unset)
	for key, value := range p.Env {
		if strings.ContainsAny(key, "=\x00") {
			return nil, invalidParams("env key %q is invalid", key)
		}
		// The value of the caller takes the place of the one of the host.
		env = append(dropEnvKeys(env, []string{key}), key+"="+value)
	}
	session, err := d.pty.Start(hpty.StartRequest{
		Command: command, Args: p.Args, Dir: dir, Env: env, Cols: p.Cols, Rows: p.Rows,
	})
	if err != nil {
		return nil, internalError(err)
	}
	d.noteAccountTerminal(p.AccountID, session.ID())
	if !local {
		// The call of a paired device carries no session of its own: the one the
		// daemon resolved is what the terminal belongs to.
		owner = pairedOwner
	}
	// A terminal of a session is remembered as its own, so deleting the session
	// closes it before the working copy it stands in is removed.
	d.rememberTerminal(session.ID(), owner)
	if !local {
		// Only the device that started a terminal reaches its stream and closes
		// it: remotePTYProvider and handlePTYClose answer for this record alone.
		d.rememberRemoteTerminal(session.ID(), identity.DeviceID())
	}
	// If a short-lived PTY already exited between d.pty.Start and remember*,
	// OnExit ran before the map entries existed; drop any stale records now.
	if d.pty != nil {
		if _, alive := d.pty.Session(session.ID()); !alive {
			d.forgetTerminal(session.ID())
			d.forgetRemoteTerminal(session.ID())
		}
	}
	cols, rows := p.Cols, p.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	return ptyStartResult{ID: session.ID(), Path: "/pty/" + session.ID(), Cols: cols, Rows: rows}, nil
}

// remotePTYStart narrows a terminal a paired device asked for to the one it may
// have: the shell of this computer, started by this daemon, in the folder of a
// project registered here or of a session of one. A device names no command, no
// argument, no environment, no account and no folder of its own. The answer is
// the session the terminal belongs to, empty for a terminal of a project.
func (d *Daemon) remotePTYStart(ctx context.Context, p *client.PTYStart) (string, error) {
	if strings.TrimSpace(p.Dir) != "" {
		return "", invalidParams("a paired device can not name the folder of a terminal")
	}
	if strings.TrimSpace(p.Command) != "" || len(p.Args) > 0 || len(p.Env) > 0 {
		return "", invalidParams("a paired device can not name the command of a terminal")
	}
	if strings.TrimSpace(p.AccountID) != "" {
		return "", invalidParams("a paired device can not open the terminal of an added account")
	}
	projectID := strings.TrimSpace(p.ProjectID)
	sessionID := strings.TrimSpace(p.SessionID)
	switch {
	case projectID == "" && sessionID == "":
		return "", invalidParams("a paired device names the project or the session of the terminal")
	case projectID != "" && sessionID != "":
		return "", invalidParams("projectId and sessionId cannot both say where the terminal opens")
	}
	var (
		dir   string
		owner string
		err   error
	)
	if projectID != "" {
		if dir, err = d.registeredProjectDir(ctx, projectID); err != nil {
			return "", err
		}
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return "", refused(fmt.Errorf("the folder of project %q is gone", projectID))
		}
	} else {
		if dir, err = d.sessionTerminalDir(sessionID); err != nil {
			return "", err
		}
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return "", refused(fmt.Errorf("the folder of session %q is gone", sessionID))
		}
		owner = sessionID
	}
	// The call leaves this function carrying the shell of this computer in the
	// folder the daemon resolved, and nothing of what the device sent.
	*p = client.PTYStart{
		Command: defaultShell(),
		Dir:     dir,
		Cols:    p.Cols,
		Rows:    p.Rows,
	}
	return owner, nil
}

// handlePTYClose answers pty.close. A paired device closes the terminals it
// started and no others: a terminal of the person at this computer, and the
// terminal of another paired device, do not exist for it.
func (d *Daemon) handlePTYClose(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return nil, invalidParams("id is required")
	}
	_, local := localCaller(ctx)
	if !local {
		identity, _ := gateway.IdentityFromContext(ctx)
		if device := identity.DeviceID(); device == "" || d.remoteTerminalDevice(p.ID) != device {
			return nil, notFound("terminal %q does not exist", p.ID)
		}
	}
	live, ok := d.pty.Session(p.ID)
	err := d.pty.Close(p.ID)
	d.forgetRemoteTerminal(p.ID)
	d.forgetTerminal(p.ID)
	if err != nil {
		return nil, &gateway.RPCError{Code: codeNotFound, Message: err.Error()}
	}
	// The shell of the closed terminal is waited for, so the folder it stood in
	// can be removed as soon as the caller hears that it is closed. Windows
	// keeps a folder a process stands in until the process is gone.
	if ok {
		d.waitForTerminal(ctx, live)
	}
	return map[string]any{"ok": true, "id": p.ID}, nil
}

// terminalEndTimeout bounds the wait for the shell of a closed terminal to end.
const terminalEndTimeout = 5 * time.Second

// waitForTerminal waits until the shell of a terminal that was closed has
// ended, and says so in the log when it outlives the bound: a process that
// does not end on a kill is worth knowing about, and the answer of pty.close
// still reaches its caller.
func (d *Daemon) waitForTerminal(ctx context.Context, live *hpty.Session) {
	if live == nil {
		return
	}
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalEndTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = live.Wait()
	}()
	select {
	case <-done:
	case <-waitCtx.Done():
		if d.logger != nil {
			d.logger.Error("the shell of a closed terminal did not end", daemonlog.ErrorKey, waitCtx.Err())
		}
	}
}

// rememberRemoteTerminal records which paired device a terminal of pty.start
// belongs to, so the stream of that terminal and its close stay with the device
// that started it.
func (d *Daemon) rememberRemoteTerminal(ptyID, deviceID string) {
	if ptyID == "" || deviceID == "" {
		return
	}
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	if d.remotePTYs == nil {
		d.remotePTYs = map[string]string{}
	}
	d.remotePTYs[ptyID] = deviceID
}

// remoteTerminalDevice names the paired device a terminal belongs to, empty
// when no device started it.
func (d *Daemon) remoteTerminalDevice(ptyID string) string {
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	return d.remotePTYs[ptyID]
}

// forgetRemoteTerminal drops the record of a terminal that ended.
func (d *Daemon) forgetRemoteTerminal(ptyID string) {
	d.ptyMu.Lock()
	defer d.ptyMu.Unlock()
	delete(d.remotePTYs, ptyID)
}

// closeRemoteTerminals closes every terminal a revoked device started. Its
// stream is already closed by the gateway; the shell behind it would otherwise
// keep running with nobody left who may reach it.
func (d *Daemon) closeRemoteTerminals(deviceID string) {
	if deviceID == "" {
		return
	}
	d.ptyMu.Lock()
	ids := make([]string, 0, len(d.remotePTYs))
	for id, owner := range d.remotePTYs {
		if owner == deviceID {
			ids = append(ids, id)
		}
	}
	d.ptyMu.Unlock()
	for _, id := range ids {
		_ = d.pty.Close(id)
		d.forgetRemoteTerminal(id)
		d.forgetTerminal(id)
	}
}

// remotePTYProvider serves the terminal streams of the authenticated listener.
// Only the paired device that started a terminal may attach to its stream: a
// terminal of the person at this computer or of another paired device does not
// exist for this caller.
type remotePTYProvider struct{ d *Daemon }

// Session refuses unscoped lookups on the remote listener; callers always go
// through SessionFor with the authenticated device identity.
func (p remotePTYProvider) Session(string) (*hpty.Session, bool) {
	return nil, false
}

// SessionFor reports one terminal for the gateway /pty/{id} socket only when
// the authenticated paired device owns that terminal.
func (p remotePTYProvider) SessionFor(identity gateway.Identity, id string) (*hpty.Session, bool) {
	if id == "" || identity.Kind() != gateway.IdentityKindDevice || identity.DeviceID() == "" {
		return nil, false
	}
	if p.d.remoteTerminalDevice(id) != identity.DeviceID() {
		return nil, false
	}
	return p.d.pty.Session(id)
}

// defaultShell picks the interactive shell of pty.start.
func defaultShell() string {
	if goruntime.GOOS == "windows" {
		if comspec := strings.TrimSpace(os.Getenv("ComSpec")); comspec != "" {
			return comspec
		}
		return "cmd.exe"
	}
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return shell
	}
	return "/bin/sh"
}
