package daemonlink

import (
	"cmp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// projectAccents alternate the rail accent of consecutive projects.
var projectAccents = []string{rail.TokenAccentHoney, rail.TokenAccentBot}

// Workspace converts the structural read models into the shell workspace. The
// bots of this computer travel as the domain state the shell caches, so a bot
// event the daemon emits later updates the same cache the first load filled.
func (s Snapshot) Workspace() app.Workspace {
	return app.Workspace{
		Projects:  ProjectSlots(s.Projects),
		Sessions:  SidebarSessions(s.Sessions, s.Badge),
		Bots:      SidebarBots(s.Bots, s.Badge),
		LocalBots: NativeBots(s.Bots),
		Plugins:   PluginManifests(s.Plugins),
	}
}

// ProjectSlots converts registered projects into rail slots.
func ProjectSlots(projects []Project) []rail.ProjectSlot {
	out := make([]rail.ProjectSlot, 0, len(projects))
	for i, project := range projects {
		name := strings.TrimSpace(project.Name)
		if name == "" {
			name = project.ID
		}
		out = append(out, rail.ProjectSlot{
			ID: project.ID, Name: name, Icon: "hexagon", Accent: projectAccents[i%len(projectAccents)],
		})
	}
	return out
}

// SidebarSessions converts daemon sessions into sidebar rows. A session a bot
// runs is dropped: a bot conversation belongs to the bot list and never joins
// the project session list of the sidebar. A session's unread count is its
// channel bucket of the badge projection.
func SidebarSessions(sessions []Session, badge protocol.NotificationBadgeState) []sidebar.Session {
	out := make([]sidebar.Session, 0, len(sessions))
	for _, session := range sessions {
		if session.Kind == SessionKindBot {
			continue
		}
		tier := protocol.AgentTier(session.Tier)
		if tier.Validate() != nil {
			tier = protocol.TierLead
		}
		title := strings.TrimSpace(session.Title)
		if title == "" {
			title = session.ID
		}
		var worktreePath, worktreeBranch string
		if worktree := session.WorkingCopy(); worktree != nil {
			worktreePath = worktree.Path
			worktreeBranch = worktree.Branch
		}
		out = append(out, sidebar.Session{
			ID: session.ID, Title: title, Agent: strings.TrimSpace(session.Agent),
			Kind: session.Kind, Tier: tier, Running: session.Running,
			Unread: badge.ByChannel[session.ID], Icon: sidebar.IconSession,
			WorktreePath: worktreePath, WorktreeBranch: worktreeBranch,
			WorktreeShared: session.Worktree == nil && worktreePath != "",
			ParentID:       session.ParentID, Waiting: session.Waiting,
		})
	}
	return out
}

// SidebarBots converts the bots of bot.list into bot direct message rows. Every
// bot is one the user created, so the row carries the name the user gave it and
// the optional domain label they filed it under; the list ships no built-in bot
// and groups none of them by domain.
func SidebarBots(bots []NativeBot, badge protocol.NotificationBadgeState) []sidebar.BotDM {
	out := make([]sidebar.BotDM, 0, len(bots))
	for _, bot := range bots {
		out = append(out, sidebar.BotDM{
			ID:     bot.ID,
			Title:  botRowTitle(bot),
			Detail: botRowDetail(bot),
			Kind:   bot.EffectiveKind(),
			Domain: strings.TrimSpace(bot.Domain),
			Status: bot.Status,
			Online: bot.Online,
			Unread: badge.ByDomain[bot.Domain],
		})
	}
	return out
}

// botRowTitle is the accessible title of a bot row: the name the user gave the
// bot, and its identifier when the daemon answered neither a name nor a title.
func botRowTitle(bot NativeBot) string {
	if name := bot.DisplayName(); name != "" {
		return name
	}
	return bot.ID
}

// botRowDetail is the one line under the bot name: what the bot is for, or the
// adapters that serve an adapter bot of an earlier release.
func botRowDetail(bot NativeBot) string {
	if description := strings.TrimSpace(bot.Description); description != "" {
		return description
	}
	if len(bot.Adapters) > 0 {
		return "via " + strings.Join(bot.Adapters, ", ")
	}
	if bot.IsAdapter() {
		return "No adapter configured"
	}
	return ""
}

// NativeBots converts the bots of bot.list into the domain state the shell
// caches and updates from the bot events of the gateway stream.
func NativeBots(bots []NativeBot) []app.LocalBot {
	out := make([]app.LocalBot, 0, len(bots))
	for _, bot := range bots {
		out = append(out, app.LocalBot{
			ID:           bot.ID,
			Kind:         bot.EffectiveKind(),
			Name:         botRowTitle(bot),
			Description:  bot.Description,
			Avatar:       bot.Avatar,
			Domain:       strings.TrimSpace(bot.Domain),
			SystemPrompt: bot.SystemPrompt,
			Agent:        bot.Agent,
			Account:      bot.Account,
			Options:      bot.Options,
			SessionID:    bot.SessionID,
			Enabled:      bot.Enabled,
			Status:       bot.Status,
			Online:       bot.Online,
			Adapters:     bot.Adapters,
		})
	}
	return out
}

// PluginManifests converts the enabled plugins into manifests whose
// contributions the panes mount. Asset paths are dropped from icons, since
// the panes draw icons from their own atlas and fall back to the plugin icon.
func PluginManifests(plugins []Plugin) []protocol.PluginManifest {
	out := make([]protocol.PluginManifest, 0, len(plugins))
	for _, plugin := range plugins {
		if !plugin.Enabled() {
			continue
		}
		contributes := protocol.PluginContributes{}
		for _, c := range plugin.Contributes.Channels {
			c.Icon = atlasIcon(c.Icon)
			contributes.Channels = append(contributes.Channels, c)
		}
		for _, c := range plugin.Contributes.Surfaces {
			c.Icon = atlasIcon(c.Icon)
			c.WebviewPreview = ""
			contributes.Surfaces = append(contributes.Surfaces, c)
		}
		for _, c := range plugin.Contributes.UsageActions {
			c.Icon = atlasIcon(c.Icon)
			contributes.UsageActions = append(contributes.UsageActions, c)
		}
		contributes.Commands = append(contributes.Commands, plugin.Contributes.Commands...)
		out = append(out, protocol.PluginManifest{
			ID: plugin.ID, Name: plugin.Name, Version: plugin.Version,
			Runtime: protocol.PluginRuntime(plugin.Runtime), Contributes: contributes,
		})
	}
	return out
}

// atlasIcon keeps an icon only when it is an atlas key rather than a path.
func atlasIcon(icon string) string {
	if strings.ContainsAny(icon, "/\\.") {
		return ""
	}
	return icon
}

// WorkItems converts HiveWork items of one project into stage work items. A
// task whose parent is a plan carries that plan as its plan id.
func WorkItems(works []Work, projectID string) []protocol.WorkItem {
	plans := map[string]bool{}
	for _, work := range works {
		if work.Kind == string(protocol.WorkKindPlan) {
			plans[work.WorkID] = true
		}
	}
	out := make([]protocol.WorkItem, 0, len(works))
	for _, work := range works {
		if projectID != "" && work.ProjectID != projectID {
			continue
		}
		if work.Kind == string(protocol.WorkKindPlan) {
			continue
		}
		item := protocol.WorkItem{
			ID: work.WorkID, ProjectID: work.ProjectID, Kind: protocol.WorkKind(work.Kind),
			WorkType: protocol.WorkType(work.WorkType), Title: work.Title, Status: protocol.WorkStatus(work.Status),
			Owner: work.Owner, WorkerSessionID: work.WorkerSessionID, Priority: protocol.Priority(work.Priority), Objective: work.Objective,
			Acceptance: append([]string(nil), work.Acceptance...), ScopePaths: append([]string(nil), work.ScopePaths...),
			Risk: protocol.RiskLevel(work.Risk), WorktreePath: work.WorktreePath, BranchName: work.BranchName,
		}
		if item.Priority == "" {
			item.Priority = protocol.PriorityNormal
		}
		if plans[work.ParentID] {
			item.PlanID = work.ParentID
		}
		out = append(out, item)
	}
	return out
}

// hexDirections are the six axial neighbour steps, in ring walking order.
var hexDirections = []protocol.AxialCoord{{Q: 1, R: 0}, {Q: 1, R: -1}, {Q: 0, R: -1}, {Q: -1, R: 0}, {Q: -1, R: 1}, {Q: 0, R: 1}}

// spiral returns the first n axial coordinates of a hex spiral around the
// origin, ring by ring, so tiles pack tightly as the map grows.
func spiral(n int) []protocol.AxialCoord {
	out := make([]protocol.AxialCoord, 0, n)
	if n <= 0 {
		return out
	}
	out = append(out, protocol.AxialCoord{})
	for ring := 1; len(out) < n; ring++ {
		hex := protocol.AxialCoord{Q: -ring, R: ring}
		for _, dir := range hexDirections {
			for step := 0; step < ring && len(out) < n; step++ {
				out = append(out, hex)
				hex = protocol.AxialCoord{Q: hex.Q + dir.Q, R: hex.R + dir.R}
			}
		}
	}
	return out
}

// HexMap lays the tasks of one project's active plan out as a hex map. The
// active plan is the most recently updated plan that is not done; a project
// without plans maps its whole backlog. Tasks in progress, in review or
// blocked carry a bee for their owner.
func HexMap(works []Work, projectID string, now time.Time) (protocol.PlanHexMapSnapshot, bool) {
	return HexMapWithSessions(works, nil, projectID, now)
}

// EventPlanHexMapUpdated is the event honeycombd publishes when the hex map of
// a plan changed.
const EventPlanHexMapUpdated = "plan.hexmap.updated"

// HexMapWithSessions lays the live sessions of one project and its HiveWork
// tasks out as a hex map. The representative main session of the project sits
// in the middle as the lead bee, and the sessions its agent dispatched, with
// the other sessions of the project, ring it as worker and reviewer bees that
// carry the model and the branch they really run in. The tasks of the active
// plan fill the tiles around them, so the map shows the conversation and the
// plan at once. HexMap keeps the map of the plan alone.
func HexMapWithSessions(works []Work, sessions []Session, projectID string, now time.Time) (protocol.PlanHexMapSnapshot, bool) {
	planID, planTitle, tasks, planned := hexMapPlan(works, projectID)
	live := projectHexSessions(sessions, projectID)
	if !planned && len(live) == 0 {
		return protocol.PlanHexMapSnapshot{}, false
	}
	coords := spiral(len(live) + len(tasks))
	snap := protocol.PlanHexMapSnapshot{ProjectID: projectID, PlanID: planID, PlanTitle: planTitle, UpdatedAt: now.UTC()}
	for i, session := range live {
		snap.Tiles = append(snap.Tiles, sessionTile(session, coords[i], i == 0, now))
	}
	for i, task := range tasks {
		state := tileState(task.Status)
		tile := protocol.HexTile{Coord: coords[len(live)+i], WorkID: task.WorkID, ShortTitle: shortTitle(task.Title), State: state}
		tile.Bee = beeFor(task, state, live, now)
		snap.Tiles = append(snap.Tiles, tile)
	}
	return snap, true
}

// hexMapPlan picks the plan one project's map shows and the tasks it lays out.
// The active plan is the most recently updated plan that is not done; a project
// without plans maps its whole backlog. planned reports whether the project has
// a plan or a task to map at all.
func hexMapPlan(works []Work, projectID string) (planID, planTitle string, tasks []Work, planned bool) {
	var plans []Work
	for _, work := range works {
		if work.ProjectID == projectID && work.Kind == string(protocol.WorkKindPlan) {
			plans = append(plans, work)
		}
	}
	sort.SliceStable(plans, func(i, j int) bool {
		doneI, doneJ := plans[i].Status == string(protocol.WorkStatusDone), plans[j].Status == string(protocol.WorkStatusDone)
		if doneI != doneJ {
			return !doneI
		}
		return plans[i].UpdatedAt.After(plans[j].UpdatedAt)
	})
	planID, planTitle = projectID+"-backlog", "Project backlog"
	if len(plans) > 0 {
		planID, planTitle = plans[0].WorkID, plans[0].Title
	}
	for _, work := range works {
		if work.ProjectID != projectID || work.Kind == string(protocol.WorkKindPlan) || work.Status == string(protocol.WorkStatusCancelled) {
			continue
		}
		if len(plans) > 0 && work.ParentID != planID {
			continue
		}
		tasks = append(tasks, work)
	}
	if len(tasks) == 0 && len(plans) == 0 {
		return planID, planTitle, nil, false
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].CreatedAt.Before(tasks[j].CreatedAt) })
	return planID, planTitle, tasks, true
}

// sessionWorkPrefix names the hex tile of a session, so a tile of the
// conversation never reads as the tile of a work item.
const sessionWorkPrefix = "session:"

// projectHexSessions returns the sessions of one project in the order the hex
// map lays them out: the representative main session first, then the sessions
// its agent dispatched and the other sessions of the project, the busy ones
// ahead of the idle ones.
func projectHexSessions(sessions []Session, projectID string) []Session {
	owned := make([]Session, 0, len(sessions))
	for _, session := range sessions {
		if session.ProjectID == projectID {
			owned = append(owned, session)
		}
	}
	if len(owned) == 0 {
		return nil
	}
	// A session that runs is the one the person is talking to; the newest of
	// them leads the map, and a project of idle sessions leads with its latest.
	sort.SliceStable(owned, func(i, j int) bool {
		if owned[i].Running != owned[j].Running {
			return owned[i].Running
		}
		if !owned[i].UpdatedAt.Equal(owned[j].UpdatedAt) {
			return owned[i].UpdatedAt.After(owned[j].UpdatedAt)
		}
		return owned[i].ID < owned[j].ID
	})
	lead := 0
	for i, session := range owned {
		if session.ParentID == "" {
			lead = i
			break
		}
	}
	out := make([]Session, 0, len(owned))
	out = append(out, owned[lead])
	rest := make([]Session, 0, len(owned)-1)
	for i, session := range owned {
		if i != lead {
			rest = append(rest, session)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		dispatchedI, dispatchedJ := rest[i].ParentID != "", rest[j].ParentID != ""
		if dispatchedI != dispatchedJ {
			return dispatchedI
		}
		activeI, activeJ := rest[i].Running || rest[i].Waiting, rest[j].Running || rest[j].Waiting
		if activeI != activeJ {
			return activeI
		}
		if !rest[i].UpdatedAt.Equal(rest[j].UpdatedAt) {
			return rest[i].UpdatedAt.After(rest[j].UpdatedAt)
		}
		return rest[i].ID < rest[j].ID
	})
	return append(out, rest...)
}

// sessionTile is the hex tile of one session: its title, its state and the bee
// that carries the model, the branch and the status of the session.
func sessionTile(session Session, coord protocol.AxialCoord, lead bool, now time.Time) protocol.HexTile {
	state := sessionTileState(session)
	tile := protocol.HexTile{
		Coord: coord, WorkID: sessionWorkPrefix + session.ID,
		ShortTitle: shortTitle(sessionLabel(session)), State: state,
	}
	tile.Bee = sessionBee(session, lead, now)
	return tile
}

// sessionTileState maps a session onto the hex tile state it shows.
func sessionTileState(session Session) protocol.HexTileState {
	switch {
	case session.Running:
		return protocol.HexTileInProgress
	case session.Waiting:
		return protocol.HexTileBlocked
	default:
		return protocol.HexTileOpen
	}
}

// sessionBee builds the bee of one session. The main session of the project
// leads the map; a session about review reviews; every other session works.
func sessionBee(session Session, lead bool, now time.Time) *protocol.WorkBeeInstance {
	name := sessionLabel(session)
	role := protocol.RunRoleWorker
	switch {
	case lead:
		role = protocol.RunRoleLead
	case reviewSession(session):
		role = protocol.RunRoleReviewer
	}
	bee := &protocol.WorkBeeInstance{
		RunID: "run-" + sessionWorkPrefix + session.ID, Name: name, Role: role,
		Model: sessionModel(session), TaskID: sessionWorkPrefix + session.ID,
		BranchName: sessionBranch(session), ElapsedMs: maxInt64(0, now.Sub(session.CreatedAt).Milliseconds()),
		IsLead: lead,
	}
	switch {
	case session.Running && role == protocol.RunRoleReviewer:
		bee.Variant, bee.Status, bee.Action = protocol.BeeVisualReviewerBlue, protocol.WorkBeeStatusReviewing, "inspecting"
		bee.CurrentStep = "Reviewing " + name
	case session.Running && lead:
		bee.Variant, bee.Status, bee.Action = protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusRunning, "thinking"
		bee.CurrentStep = "Coordinating " + name
	case session.Running:
		bee.Variant, bee.Status, bee.Action = protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusRunning, "coding"
		bee.CurrentStep = "Working on " + name
	case session.Waiting:
		bee.Variant, bee.Status, bee.Action = protocol.BeeVisualHaltedGray, protocol.WorkBeeStatusBlocked, "blocked"
		bee.CurrentStep = "Waiting for your answer"
	default:
		bee.Variant, bee.Status, bee.Action = protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusIdle, "idle"
	}
	return bee
}

// sessionLabel is the name a session shows on the map: its title, the agent it
// runs, or the last word of a session that has neither.
func sessionLabel(session Session) string {
	for _, word := range []string{session.Title, session.Agent, session.ID} {
		if trimmed := strings.TrimSpace(word); trimmed != "" {
			return trimmed
		}
	}
	return "Session"
}

// sessionModel is the model a session runs: the one the person picked for it,
// else the agent of the session.
func sessionModel(session Session) string {
	if model := strings.TrimSpace(session.Options["model"]); model != "" {
		return model
	}
	return strings.TrimSpace(session.Agent)
}

// sessionBranch is the branch of the working copy a session works in.
func sessionBranch(session Session) string {
	if worktree := session.WorkingCopy(); worktree != nil {
		return strings.TrimSpace(worktree.Branch)
	}
	return ""
}

// reviewSession reports whether a session is about review.
func reviewSession(session Session) bool {
	return strings.Contains(strings.ToLower(session.Title), "review") ||
		strings.Contains(strings.ToLower(session.Agent), "review")
}

// tileState maps a HiveWork status onto a hex tile state.
func tileState(status string) protocol.HexTileState {
	switch protocol.WorkStatus(status) {
	case protocol.WorkStatusInProgress:
		return protocol.HexTileInProgress
	case protocol.WorkStatusReview:
		return protocol.HexTileReview
	case protocol.WorkStatusBlocked:
		return protocol.HexTileBlocked
	case protocol.WorkStatusDone:
		return protocol.HexTileDone
	default:
		return protocol.HexTileOpen
	}
}

// beeFor builds the bee that works a tile, or nil when nobody does. A task
// that still says in progress is only drawn as a bee at work while the session
// it names is in the live sessions and is running: a row a closed session left
// behind is a ghost, and the map shows it waiting to be picked up again instead
// of a bee that keeps coding with nobody behind it.
func beeFor(task Work, state protocol.HexTileState, sessions []Session, now time.Time) *protocol.WorkBeeInstance {
	owner := strings.TrimSpace(task.Owner)
	if owner == "" {
		return nil
	}
	bee := &protocol.WorkBeeInstance{
		RunID: "run-" + task.WorkID, Name: owner, Model: owner, TaskID: task.WorkID, BranchName: task.BranchName,
		ElapsedMs: maxInt64(0, now.Sub(task.UpdatedAt).Milliseconds()),
	}
	switch state {
	case protocol.HexTileInProgress:
		if !taskRunning(task, sessions) {
			bee.Role, bee.Variant, bee.Status = protocol.RunRoleWorker, protocol.BeeVisualHaltedGray, protocol.WorkBeeStatusPaused
			bee.CurrentStep, bee.Action = "Waiting for a session", "waiting"
			return bee
		}
		bee.Role, bee.Variant, bee.Status, bee.CurrentStep, bee.Action = protocol.RunRoleWorker, protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusRunning, "Working on "+task.Title, "coding"
	case protocol.HexTileReview:
		bee.Role, bee.Variant, bee.Status, bee.CurrentStep, bee.Action = protocol.RunRoleReviewer, protocol.BeeVisualReviewerBlue, protocol.WorkBeeStatusReviewing, "Waiting for review", "inspecting"
	case protocol.HexTileBlocked:
		bee.Role, bee.Variant, bee.Status, bee.CurrentStep, bee.Action = protocol.RunRoleWorker, protocol.BeeVisualHaltedGray, protocol.WorkBeeStatusBlocked, "Blocked", "blocked"
	default:
		return nil
	}
	return bee
}

// taskRunning reports whether a task is really being worked on: the session it
// names is one of the live sessions and it is running. A task whose session is
// gone, and a task that names no session at all, is only a database row that
// still says in progress, and no bee is executing it.
func taskRunning(task Work, sessions []Session) bool {
	id := strings.TrimSpace(task.WorkerSessionID)
	if id == "" {
		return false
	}
	for _, session := range sessions {
		if session.ID == id {
			return session.Running
		}
	}
	return false
}

// shortTitle trims a title to what fits on a hex tile.
func shortTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Untitled"
	}
	const limit = 22
	if utf8.RuneCountInString(title) <= limit {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:limit-1])) + "..."
}

// Notifications converts the daemon feed into drawer notifications. Their words
// quote conversation titles, so an emoji in one is dropped rather than letting
// the drawer refuse the whole feed.
func Notifications(items []Notification) []app.Notification {
	out := make([]app.Notification, 0, len(items))
	for _, item := range items {
		severity := app.SeverityInfo
		switch {
		case item.Alert || item.Level == "error":
			severity = app.SeverityAlert
		case item.Level == "warning":
			severity = app.SeverityWarning
		}
		out = append(out, app.Notification{
			ID: item.ID, ProjectID: item.ProjectID, ChannelID: item.ChannelID, SessionID: item.SessionID, Domain: item.Domain,
			Title:    cmp.Or(strings.TrimSpace(assets.WithoutEmoji(item.Title)), "Notification"),
			Body:     assets.WithoutEmoji(item.Body),
			Severity: severity, CreatedAt: item.CreatedAt.Local(), Read: item.Read,
		})
	}
	return out
}

// Messages converts a session transcript into conversation messages.
func Messages(messages []SessionMessage) []stage.BotMessage {
	out := make([]stage.BotMessage, 0, len(messages))
	for _, message := range messages {
		out = append(out, Message(message))
	}
	return out
}

// Message converts one transcript entry.
func Message(message SessionMessage) stage.BotMessage {
	badge := stage.BadgeBot
	author := strings.TrimSpace(message.Author)
	fromUser := message.Role == "user"
	switch message.Role {
	case "user":
		badge = ""
		if author == "" {
			author = "You"
		}
	case "agent", "system":
		badge = stage.BadgeApp
	}
	if author == "" {
		author = "HoneyComb"
	}
	attachments := make([]stage.MessageImage, 0, len(message.Attachments))
	for _, attachment := range message.Attachments {
		attachments = append(attachments, stage.MessageImage{
			ID: attachment.ID, Name: attachment.Name, MIMEType: attachment.MIMEType,
			Bytes: attachment.Bytes, Width: attachment.Width, Height: attachment.Height,
		})
	}
	return stage.BotMessage{
		ID: message.ID, SessionID: message.SessionID, TurnID: message.ID, Author: author,
		Badge: badge, FromUser: fromUser, Timestamp: message.CreatedAt.Local(), Text: message.Text,
		Attachments: attachments,
	}
}

// ProjectRoot reports the root path of a project, or "" when unknown.
func (s Snapshot) ProjectRoot(projectID string) string {
	for _, project := range s.Projects {
		if project.ID == projectID {
			return project.RootPath
		}
	}
	return ""
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
