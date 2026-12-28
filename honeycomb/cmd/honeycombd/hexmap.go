package main

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The hex map of one project, as the desktop and the mobile shells draw it. The
// map folds two sources into one picture: the HiveWork tasks of the project and
// the conversations of this daemon, so it shows both what has to be done and
// who is doing it right now.
const (
	// eventPlanHexMapUpdated carries a protocol.PlanHexMapSnapshot payload, which
	// is the event a shell follows the map on.
	eventPlanHexMapUpdated = "plan.hexmap.updated"
	// hexSessionTilePrefix keeps the tile of a conversation apart from the tile
	// of a HiveWork task, which carries the work id of the task itself.
	hexSessionTilePrefix = "session:"
	// hexWorkLimit bounds how many work items one rebuild reads.
	hexWorkLimit = 500
	// hexRebuildTimeout bounds one rebuild, so a work store that answers slowly
	// never holds the rebuild of the next change back.
	hexRebuildTimeout = 10 * time.Second
	// hexTitleLimit is how many runes of a title a tile shows.
	hexTitleLimit = 22
	// hexBacklogSuffix names the map of a project that has no plan yet, and
	// hexBacklogTitle is what that map is called.
	hexBacklogSuffix = "-backlog"
	hexBacklogTitle  = "Project backlog"
)

// hexDirections are the six axial neighbour steps, in ring walking order.
var hexDirections = []protocol.AxialCoord{
	{Q: 1, R: 0}, {Q: 1, R: -1}, {Q: 0, R: -1}, {Q: -1, R: 0}, {Q: -1, R: 1}, {Q: 0, R: 1},
}

// hexSpiral returns the first n axial coordinates of a hex spiral around the
// origin, ring by ring, so the tiles of a growing map pack tightly.
func hexSpiral(n int) []protocol.AxialCoord {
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

// --- Rebuilding ---

// hexMapSyncer rebuilds the hex map of a project off the goroutine that changed
// it. Every request that arrives while one rebuild runs is folded into the next
// one, so a burst of changes costs one rebuild per project.
type hexMapSyncer struct {
	rebuild func(projectID string)

	mu      sync.Mutex
	pending map[string]struct{}
	closed  bool

	wake chan struct{}
	quit chan struct{}
	done chan struct{}
}

// newHexMapSyncer starts the rebuild worker.
func newHexMapSyncer(rebuild func(projectID string)) *hexMapSyncer {
	s := &hexMapSyncer{
		rebuild: rebuild,
		pending: make(map[string]struct{}),
		wake:    make(chan struct{}, 1),
		quit:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go s.run()
	return s
}

// ask schedules one rebuild of a project. It never blocks, so it is safe to
// call it from the path that changed what the map shows, and from the updates
// the agents report.
func (s *hexMapSyncer) ask(projectID string) {
	if s == nil {
		return
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.pending[projectID] = struct{}{}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// close stops the worker and waits for the rebuild that runs to end.
func (s *hexMapSyncer) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	close(s.quit)
	<-s.done
}

// run rebuilds what was asked for until the syncer closes.
func (s *hexMapSyncer) run() {
	defer close(s.done)
	for {
		select {
		case <-s.wake:
		case <-s.quit:
			return
		}
		for {
			for _, projectID := range s.take() {
				s.rebuild(projectID)
			}
			s.mu.Lock()
			idle := len(s.pending) == 0
			s.mu.Unlock()
			if idle {
				break
			}
		}
	}
}

// take hands out the projects that wait for a rebuild, in a stable order, and
// forgets them.
func (s *hexMapSyncer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.pending))
	for projectID := range s.pending {
		out = append(out, projectID)
		delete(s.pending, projectID)
	}
	sort.Strings(out)
	return out
}

// askHexMap asks for the hex map of a project to be rebuilt. Every operation
// that changes what the map shows calls it, so the read models and the event
// stream follow the work and the conversations without the caller waiting.
func (d *Daemon) askHexMap(projectID string) {
	if d == nil {
		return
	}
	d.hexMap.ask(projectID)
}

// rebuildProjectHexMap computes the hex map of one project, stores it in the
// read models and publishes it on the event stream.
func (d *Daemon) rebuildProjectHexMap(projectID string) {
	ctx, cancel := context.WithTimeout(context.Background(), hexRebuildTimeout)
	defer cancel()
	if err := d.syncProjectHexMap(ctx, projectID); err != nil && d.logger != nil {
		d.logger.Warn("hex map not rebuilt", "project", projectID, daemonlog.ErrorKey, err)
	}
}

// syncProjectHexMap rebuilds the hex map of one project, stores it in the read
// models and publishes it, so every shell and every paired device follows the
// map as it changes. A project with nothing to show leaves the map it had.
func (d *Daemon) syncProjectHexMap(ctx context.Context, projectID string) error {
	snap, ok, err := d.projectHexMap(ctx, projectID)
	if err != nil || !ok {
		return err
	}
	if err := d.readModels.SetPlanHexMap(snap); err != nil {
		return err
	}
	d.publish(eventPlanHexMapUpdated, snap)
	return nil
}

// projectHexMap projects one project onto its hex map, reading the work items
// of the project and the conversations of this daemon.
func (d *Daemon) projectHexMap(ctx context.Context, projectID string) (protocol.PlanHexMapSnapshot, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return protocol.PlanHexMapSnapshot{}, false, nil
	}
	hive, err := d.engine()
	if err != nil {
		return protocol.PlanHexMapSnapshot{}, false, err
	}
	works, err := hive.ListWork(ctx, engine.ListWorkInput{ProjectID: projectID, Limit: hexWorkLimit})
	if err != nil {
		return protocol.PlanHexMapSnapshot{}, false, err
	}
	var sessions []client.Session
	if d.sessions != nil {
		sessions = d.sessions.List(projectID)
	}
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	snap, ok := projectHexMapSnapshot(projectID, works, sessions, d.liveAgentState, now())
	return snap, ok, nil
}

// seedProjectHexMaps stores the hex map of every registered project, so a shell
// that reads the map before the first change arrives finds one. Nothing is
// published: the seed is the state every shell asks for itself.
func (d *Daemon) seedProjectHexMaps(ctx context.Context) {
	hive, err := d.engine()
	if err != nil {
		d.logger.Warn("hex maps not seeded", daemonlog.ErrorKey, err)
		return
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		d.logger.Warn("hex maps not seeded", daemonlog.ErrorKey, err)
		return
	}
	for _, project := range projects {
		snap, ok, err := d.projectHexMap(ctx, project.ID)
		if err != nil || !ok {
			if err != nil {
				d.logger.Warn("hex map not seeded", "project", project.ID, daemonlog.ErrorKey, err)
			}
			continue
		}
		if err := d.readModels.SetPlanHexMap(snap); err != nil {
			d.logger.Warn("hex map not seeded", "project", project.ID, daemonlog.ErrorKey, err)
		}
	}
}

// liveAgentState reports what the agent of one conversation is doing right now,
// and whether a live agent knows the conversation at all.
func (d *Daemon) liveAgentState(sessionID string) (agentsession.State, bool) {
	if d == nil || d.agents == nil {
		return agentsession.State{}, false
	}
	state, err := d.agents.State(sessionID)
	if err != nil {
		return agentsession.State{}, false
	}
	return state, true
}

// --- Projection ---

// hexSession is one conversation the map shows, and whether it leads the project.
type hexSession struct {
	session client.Session
	lead    bool
}

// projectHexMapSnapshot projects one project onto its hex map: the live
// conversations first, the lead at the centre, and the tasks of the active plan
// around them. live reports what the agent of a conversation is doing and now
// stamps the snapshot. A project with neither a conversation nor a task has no
// map.
func projectHexMapSnapshot(
	projectID string,
	works []engine.Work,
	sessions []client.Session,
	live func(sessionID string) (agentsession.State, bool),
	now time.Time,
) (protocol.PlanHexMapSnapshot, bool) {
	planID, planTitle, tasks := hexPlan(projectID, works)
	shown := hexSessions(projectID, sessions, live)
	total := len(shown) + len(tasks)
	if total == 0 {
		return protocol.PlanHexMapSnapshot{}, false
	}
	coords := hexSpiral(total)
	snap := protocol.PlanHexMapSnapshot{
		ProjectID: projectID,
		PlanID:    planID,
		PlanTitle: planTitle,
		UpdatedAt: now.UTC(),
	}
	seen := make(map[string]struct{}, total)
	add := func(tile protocol.HexTile, bee *protocol.WorkBeeInstance) {
		if len(snap.Tiles) >= len(coords) {
			return
		}
		if _, duplicate := seen[tile.WorkID]; duplicate {
			return
		}
		seen[tile.WorkID] = struct{}{}
		tile.Coord = coords[len(snap.Tiles)]
		snap.Tiles = append(snap.Tiles, tile)
		if bee != nil && bee.Status != protocol.WorkBeeStatusIdle {
			snap.ActiveBees = append(snap.ActiveBees, *bee)
		}
	}
	for _, entry := range shown {
		tile, bee := hexSessionTile(entry, live, now)
		add(tile, bee)
	}
	for _, task := range tasks {
		tile, bee := hexTaskTile(task, now)
		add(tile, bee)
	}
	if len(snap.Tiles) == 0 {
		return protocol.PlanHexMapSnapshot{}, false
	}
	return snap, true
}

// hexPlan picks the plan a project's map is drawn against: the plan that is not
// done and moved last, or the backlog of a project that has no plan at all, and
// returns the tasks of that plan, oldest first.
func hexPlan(projectID string, works []engine.Work) (planID, planTitle string, tasks []engine.Work) {
	var plans []engine.Work
	for _, work := range works {
		if work.ProjectID == projectID && work.Kind == string(protocol.WorkKindPlan) {
			plans = append(plans, work)
		}
	}
	sort.SliceStable(plans, func(i, j int) bool {
		doneI := plans[i].Status == string(protocol.WorkStatusDone)
		doneJ := plans[j].Status == string(protocol.WorkStatusDone)
		if doneI != doneJ {
			return !doneI
		}
		return plans[i].UpdatedAt.After(plans[j].UpdatedAt)
	})
	planID, planTitle = projectID+hexBacklogSuffix, hexBacklogTitle
	if len(plans) > 0 {
		planID, planTitle = plans[0].WorkID, plans[0].Title
	}
	if strings.TrimSpace(planTitle) == "" {
		planTitle = hexBacklogTitle
	}
	for _, work := range works {
		switch {
		case work.ProjectID != projectID,
			work.Kind == string(protocol.WorkKindPlan),
			work.Status == string(protocol.WorkStatusCancelled):
			continue
		case len(plans) > 0 && work.ParentID != planID:
			continue
		}
		tasks = append(tasks, work)
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].CreatedAt.Before(tasks[j].CreatedAt) })
	return planID, planTitle, tasks
}

// hexSessions returns the conversations of a project the map shows: the lead at
// the centre, then the tasks that lead handed out and every other conversation
// that is working right now. A conversation that rests and leads nothing has
// nothing to show on the map.
func hexSessions(projectID string, sessions []client.Session, live func(string) (agentsession.State, bool)) []hexSession {
	var leads, rest []client.Session
	for _, session := range sessions {
		if session.ProjectID != projectID {
			continue
		}
		if strings.TrimSpace(session.ParentID) == "" {
			leads = append(leads, session)
			continue
		}
		rest = append(rest, session)
	}
	out := make([]hexSession, 0, len(sessions))
	lead, hasLead := hexLeadSession(leads, live)
	if hasLead {
		out = append(out, hexSession{session: lead, lead: true})
	}
	for _, session := range leads {
		if hasLead && session.ID == lead.ID {
			continue
		}
		if hexSessionBusy(session, live) {
			rest = append(rest, session)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool { return hexSessionBefore(rest[i], rest[j], live) })
	for _, session := range rest {
		out = append(out, hexSession{session: session})
	}
	return out
}

// hexLeadSession picks the conversation the map centres on: one that is working
// right now, else the one that moved last.
func hexLeadSession(leads []client.Session, live func(string) (agentsession.State, bool)) (client.Session, bool) {
	if len(leads) == 0 {
		return client.Session{}, false
	}
	best := leads[0]
	for _, candidate := range leads[1:] {
		if hexSessionBefore(candidate, best, live) {
			best = candidate
		}
	}
	return best, true
}

// hexSessionBefore orders conversations by what they are doing: one that works
// comes first, then the one that moved last, then by id so two rebuilds of the
// same project draw the same map.
func hexSessionBefore(a, b client.Session, live func(string) (agentsession.State, bool)) bool {
	busyA, busyB := hexSessionBusy(a, live), hexSessionBusy(b, live)
	if busyA != busyB {
		return busyA
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return a.ID < b.ID
}

// hexSessionBusy reports whether the agent of a conversation works right now.
func hexSessionBusy(session client.Session, live func(string) (agentsession.State, bool)) bool {
	if session.Running {
		return true
	}
	if live == nil {
		return false
	}
	state, known := live(session.ID)
	return known && state.Status.Busy()
}

// hexSessionTile builds the tile and the marker of one conversation.
func hexSessionTile(entry hexSession, live func(string) (agentsession.State, bool), now time.Time) (protocol.HexTile, *protocol.WorkBeeInstance) {
	var state agentsession.State
	known := false
	if live != nil {
		state, known = live(entry.session.ID)
	}
	// A lead is drawn with the amber worker marker: the protocol has no variant
	// of its own for a lead yet, and a purple one would not survive Validate.
	role, variant := protocol.RunRoleWorker, protocol.BeeVisualWorkerAmber
	if entry.lead {
		role = protocol.RunRoleLead
	}
	tileState, beeStatus, step, action := hexSessionStatus(entry.session, state, known)
	if beeStatus == protocol.WorkBeeStatusBlocked || beeStatus == protocol.WorkBeeStatusPaused {
		variant = protocol.BeeVisualHaltedGray
	}
	workID := hexSessionTilePrefix + entry.session.ID
	bee := protocol.WorkBeeInstance{
		RunID:       "run:" + entry.session.ID,
		Name:        hexSessionTitle(entry.session),
		Role:        role,
		Variant:     variant,
		Model:       hexSessionModel(entry.session),
		TaskID:      workID,
		CurrentStep: step,
		Status:      beeStatus,
		ElapsedMs:   hexElapsed(now, entry.session.UpdatedAt),
		BranchName:  hexSessionBranch(entry.session),
		Action:      action,
		IsLead:      entry.lead,
	}
	tile := protocol.HexTile{
		WorkID:     workID,
		ShortTitle: hexShortTitle(entry.session.Title),
		State:      tileState,
		Bee:        &bee,
	}
	return tile, &bee
}

// hexSessionStatus maps what the agent of a conversation is doing onto the
// state of its tile, the state of its marker, the step its card names and the
// activity the map animates.
func hexSessionStatus(session client.Session, state agentsession.State, known bool) (protocol.HexTileState, protocol.WorkBeeStatus, string, string) {
	if !known {
		if session.Running {
			return protocol.HexTileInProgress, protocol.WorkBeeStatusRunning, "Working", "coding"
		}
		return protocol.HexTileOpen, protocol.WorkBeeStatusIdle, "", "idle"
	}
	switch state.Status {
	case agentsession.StatusStarting, agentsession.StatusRunning:
		return protocol.HexTileInProgress, protocol.WorkBeeStatusRunning, "Working", "coding"
	case agentsession.StatusAwaitingPermission:
		return protocol.HexTileBlocked, protocol.WorkBeeStatusPaused, "Waiting for permission", "waiting"
	case agentsession.StatusFailed:
		return protocol.HexTileBlocked, protocol.WorkBeeStatusBlocked, "The last turn failed", "blocked"
	}
	switch state.Outcome {
	case agentsession.MomentDone:
		return protocol.HexTileDone, protocol.WorkBeeStatusIdle, "Done", "done"
	case agentsession.MomentFailed:
		return protocol.HexTileBlocked, protocol.WorkBeeStatusBlocked, "The last turn failed", "blocked"
	}
	if session.Running {
		return protocol.HexTileInProgress, protocol.WorkBeeStatusRunning, "Working", "coding"
	}
	return protocol.HexTileOpen, protocol.WorkBeeStatusIdle, "", "idle"
}

// hexTaskTile builds the tile and, for a task somebody owns, the marker of one
// HiveWork task.
func hexTaskTile(task engine.Work, now time.Time) (protocol.HexTile, *protocol.WorkBeeInstance) {
	state := hexTileState(task.Status)
	tile := protocol.HexTile{WorkID: task.WorkID, ShortTitle: hexShortTitle(task.Title), State: state}
	bee := hexTaskBee(task, state, now)
	tile.Bee = bee
	return tile, bee
}

// hexTileState maps a HiveWork status onto the state of its tile.
func hexTileState(status string) protocol.HexTileState {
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

// hexTaskBee builds the marker of the one who works a task, or nil when nobody
// does.
func hexTaskBee(task engine.Work, state protocol.HexTileState, now time.Time) *protocol.WorkBeeInstance {
	owner := strings.TrimSpace(task.Owner)
	if owner == "" {
		return nil
	}
	bee := &protocol.WorkBeeInstance{
		RunID:      "run:" + task.WorkID,
		Name:       owner,
		Model:      owner,
		TaskID:     task.WorkID,
		BranchName: task.BranchName,
		ElapsedMs:  hexElapsed(now, task.UpdatedAt),
	}
	switch state {
	case protocol.HexTileInProgress:
		bee.Role, bee.Variant, bee.Status = protocol.RunRoleWorker, protocol.BeeVisualWorkerAmber, protocol.WorkBeeStatusRunning
		bee.CurrentStep, bee.Action = "Working on "+hexShortTitle(task.Title), "coding"
	case protocol.HexTileReview:
		bee.Role, bee.Variant, bee.Status = protocol.RunRoleReviewer, protocol.BeeVisualReviewerBlue, protocol.WorkBeeStatusReviewing
		bee.CurrentStep, bee.Action = "Waiting for review", "inspecting"
	case protocol.HexTileBlocked:
		bee.Role, bee.Variant, bee.Status = protocol.RunRoleWorker, protocol.BeeVisualHaltedGray, protocol.WorkBeeStatusBlocked
		bee.CurrentStep, bee.Action = "Blocked", "blocked"
	default:
		return nil
	}
	return bee
}

// hexSessionTitle is what a conversation is called on the map: its title, or
// its id while it has none.
func hexSessionTitle(session client.Session) string {
	if title := strings.TrimSpace(session.Title); title != "" {
		return title
	}
	return session.ID
}

// hexSessionModel reports the model a conversation runs on: the model the user
// picked for it, and the agent that runs it while it has none.
func hexSessionModel(session client.Session) string {
	ids := make([]string, 0, len(session.Options))
	for id := range session.Options {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !strings.Contains(strings.ToLower(id), "model") {
			continue
		}
		if value := strings.TrimSpace(session.Options[id]); value != "" {
			return value
		}
	}
	return strings.TrimSpace(session.Agent)
}

// hexSessionBranch reports the branch the working copy of a conversation is on.
// The folder of the copy stays on this computer and is never part of the map.
func hexSessionBranch(session client.Session) string {
	for _, copy := range []*client.SessionWorktree{session.Worktree, session.SharedWorktree} {
		if copy == nil {
			continue
		}
		if branch := strings.TrimSpace(copy.Branch); branch != "" {
			return branch
		}
	}
	return ""
}

// hexShortTitle trims a title to what fits on a hex tile.
func hexShortTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Untitled"
	}
	if utf8.RuneCountInString(title) <= hexTitleLimit {
		return title
	}
	runes := []rune(title)
	return strings.TrimSpace(string(runes[:hexTitleLimit-1])) + "..."
}

// hexElapsed is how long ago something moved, never negative.
func hexElapsed(now, stamp time.Time) int64 {
	if elapsed := now.Sub(stamp).Milliseconds(); elapsed > 0 {
		return elapsed
	}
	return 0
}
