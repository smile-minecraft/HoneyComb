package studio

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// dispatchWindow is a window over a fake daemon with one conversation that
// dispatched two others, and one that has nothing to do with them.
type dispatchWindow struct {
	*Model
	t    *testing.T
	fake *wtFake
	tt   *ui.Tester
}

func openDispatchWindow(t *testing.T, change func(*wtFake)) *dispatchWindow {
	t.Helper()
	fake := newWTFake(t, worktreeDir(t, "project", "README.md"))
	fake.runs = map[string]daemonlink.SessionRun{}
	for _, session := range []daemonlink.Session{
		{ID: "plan", Title: "Plan the garden"},
		{ID: "other", Title: "Fix the fence"},
		{ID: "roses", Title: "Plant roses", ParentID: "plan"},
		{ID: "tulips", Title: "Plant tulips", ParentID: "plan"},
	} {
		fake.addSession(session)
	}
	if change != nil {
		change(fake)
	}
	snap, err := fake.link.Load(daemontest.Context(t))
	if err != nil {
		t.Fatal(err)
	}
	model, tt := openLiveWindow(t, Options{Link: fake.link, Snapshot: &snap})
	tt.Frame()
	return &dispatchWindow{Model: model, t: t, fake: fake, tt: tt}
}

// look reads the daemon again, as an event has the window do.
func (w *dispatchWindow) look() {
	w.t.Helper()
	snap, err := w.fake.link.Load(daemontest.Context(w.t))
	if err != nil {
		w.t.Fatal(err)
	}
	w.applyEvents([]daemonlink.Event{{Type: daemonlink.EventSessionUpdated}}, snap)
	w.tt.Frame()
}

// row finds the button of a sidebar row by its title.
func (w *dispatchWindow) row(title string) (ui.AccessInfo, bool) {
	for _, info := range w.tt.AccessAll() {
		if info.Name == title && info.Role == ui.RoleButton && info.Bounds.X < 320 {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

// list writes the sessions the sidebar shows from top to bottom, those whose
// title starts further right behind a dash.
func (w *dispatchWindow) list() string {
	w.t.Helper()
	w.tt.Frame()
	type shown struct {
		title string
		y, x  float32
	}
	var rows []shown
	left := float32(1000)
	for _, session := range w.fake.snapshot().Sessions {
		info, ok := w.row(session.Title)
		if !ok {
			continue
		}
		x := w.titleBox(session.Title).X
		left = min(left, x)
		rows = append(rows, shown{session.Title, info.Bounds.Y, x})
	}
	slices.SortFunc(rows, func(a, b shown) int { return int(a.y - b.y) })
	var out []string
	for _, row := range rows {
		if row.x > left {
			row.title = "- " + row.title
		}
		out = append(out, row.title)
	}
	return strings.Join(out, ", ")
}

// titleBox is where the text of a sidebar row is.
func (w *dispatchWindow) titleBox(title string) ui.Rect {
	w.t.Helper()
	info, ok := w.row(title)
	if !ok {
		w.t.Fatalf("no row %q", title)
	}
	box, ok := w.tt.Find("Title of " + title)
	if !ok || box.Y < info.Bounds.Y || box.Y+box.H > info.Bounds.Y+info.Bounds.H {
		w.t.Fatalf("row %q at %+v has its title at %+v", title, info.Bounds, box)
	}
	return box
}

func (w *dispatchWindow) want(list string) {
	w.t.Helper()
	if got := w.list(); got != list {
		w.t.Fatalf("sidebar = %q, want %q", got, list)
	}
}

const (
	hideTwo = "Hide 2 dispatched sessions from Plan the garden"
	showTwo = "Show 2 dispatched sessions from Plan the garden"
)

func TestDispatchedSessionsStayBelowTheirOwn(t *testing.T) {
	w := openDispatchWindow(t, nil)
	w.want("Plan the garden, - Plant roses, - Plant tulips, Fix the fence")

	w.fake.addSession(daemonlink.Session{ID: "water", Title: "Water the lawn", ParentID: "plan"})
	w.look()
	w.want("Plan the garden, - Plant roses, - Plant tulips, - Water the lawn, Fix the fence")

	w.fake.setSession("roses", func(s *daemonlink.Session) { s.Title = "Plant white roses" })
	w.fake.setSession("tulips", func(s *daemonlink.Session) { s.Running = true })
	w.look()
	w.want("Plan the garden, - Plant white roses, - Plant tulips, - Water the lawn, Fix the fence")
	if !w.tt.HasText("Plant tulips is working") {
		t.Error("the row does not say that its agent works")
	}

	// The daemon lists them in another order.
	w.fake.mu.Lock()
	slices.Reverse(w.fake.sessions)
	w.fake.mu.Unlock()
	w.look()
	w.want("Fix the fence, Plan the garden, - Water the lawn, - Plant tulips, - Plant white roses")

	w.fake.removeSession("tulips")
	w.look()
	w.want("Fix the fence, Plan the garden, - Water the lawn, - Plant white roses")

	w.fake.removeSession("plan")
	w.look()
	w.want("Water the lawn, Plant white roses, Fix the fence")
}

// TestADispatchedSessionShowsUpByItself follows a real daemon: nothing but its
// events has the window look again.
func TestADispatchedSessionShowsUpByItself(t *testing.T) {
	daemon, link, project, origin, _ := startSeededDaemon(t, false)
	stub := &agentStub{parents: map[string]string{}}
	_, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	nested := func(title string) func() bool {
		return func() bool {
			top, ok := tt.Find("Title of " + origin.Title)
			box, below := tt.Find("Title of " + title)
			return ok && below && box.X > top.X && box.Y > top.Y && box.Y < top.Y+2*sidebar.RowHeight
		}
	}
	ctx := daemontest.Context(t)
	// The id is known only once the session is there, so its origin joins in
	// before the next event.
	session, err := link.CreateSession(ctx, project.ID, "Plant roses", "")
	if err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	stub.parents[session.ID] = origin.ID
	stub.mu.Unlock()
	if err := link.RenameSession(ctx, session.ID, "Plant white roses"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 10*time.Second, nested("Plant white roses"), "the dispatched session below its origin")
	if err := link.RenameSession(ctx, session.ID, "Plant red roses"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 10*time.Second, nested("Plant red roses"), "its new title")
	if _, err := link.DeleteSession(ctx, session.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 10*time.Second, func() bool {
		return !tt.HasText("Plant red roses") && tt.HasText(origin.Title)
	}, "the deleted session to go")
}

func TestASessionWithoutItsOriginShowsOnItsOwn(t *testing.T) {
	w := openDispatchWindow(t, func(f *wtFake) {
		garden := f.addProject(worktreeDir(t, "garden"), "garden")
		f.sessions = nil
		for _, session := range []daemonlink.Session{
			{ID: "elsewhere", Title: "In another project", ProjectID: garden.ID},
			{ID: "a", Title: "Origin elsewhere", ParentID: "elsewhere"},
			{ID: "b", Title: "Origin deleted", ParentID: "gone"},
			{ID: "c", Title: "Its own origin", ParentID: "c"},
			{ID: "d", Title: "Half a circle", ParentID: "e"},
			{ID: "e", Title: "The other half", ParentID: "d"},
		} {
			f.addSession(session)
		}
	})
	w.want("Origin elsewhere, Origin deleted, Its own origin, Half a circle, The other half")
	for _, title := range []string{"Origin elsewhere", "Origin deleted", "Its own origin", "Half a circle"} {
		press(t, w.tt, title)
		if got, _ := w.selectedSession(); got.Title != title {
			t.Errorf("a click on %q opens %q", title, got.Title)
		}
		for _, info := range w.tt.AccessAll() {
			if strings.HasPrefix(info.Name, "Dispatched from") {
				t.Errorf("%q says %q", title, info.Name)
			}
		}
	}
}

func TestDeeperSessionsShowOnOneLevel(t *testing.T) {
	w := openDispatchWindow(t, func(f *wtFake) {
		f.sessions[3].ParentID = "roses"
	})
	w.want("Plan the garden, - Plant roses, - Plant tulips, Fix the fence")
	if a, b := w.titleBox("Plant roses").X, w.titleBox("Plant tulips").X; a != b {
		t.Errorf("the titles start at %v and %v, want one level", a, b)
	}
	// The conversation still names the one that really asked for it.
	press(t, w.tt, "Plant tulips")
	if !w.tt.HasText("Dispatched from Plant roses") {
		t.Errorf("no way back to the origin in %q", w.tt.Texts())
	}
}

func TestFoldedSessionsAreCountedAndTheirStateShows(t *testing.T) {
	w := openDispatchWindow(t, func(f *wtFake) {
		f.badge = &protocol.NotificationBadgeState{
			TotalUnread: 7, ByChannel: map[string]int64{"roses": 3, "other": 4}, UpdatedAt: fixedNow(),
		}
	})
	if _, ok := w.row(hideTwo); !ok {
		t.Fatalf("no button to fold in %q", w.tt.Texts())
	}
	badge := func(title string) bool {
		info, _ := w.row(title)
		box, ok := w.tt.Find("3")
		return ok && box.Y > info.Bounds.Y && box.Y < info.Bounds.Y+info.Bounds.H
	}
	if !badge("Plant roses") || badge("Plan the garden") {
		t.Error("the unread count is not on the row it is about")
	}
	press(t, w.tt, hideTwo)
	w.want("Plan the garden, Fix the fence")
	info, ok := w.row(showTwo)
	if !ok || info.Expanded {
		t.Fatalf("the fold button = %+v, want it to offer the 2 sessions", info)
	}
	if !badge("Plan the garden") {
		t.Error("the unread count of a hidden session is lost")
	}
	if count, ok := w.tt.Find("2"); !ok || count.X < info.Bounds.X || count.Y < info.Bounds.Y || count.Y > info.Bounds.Y+info.Bounds.H {
		t.Error("the folded row does not show how many there are")
	}

	plain := w.dotColor(showTwo)
	w.fake.setSession("roses", func(s *daemonlink.Session) { s.Running = true })
	w.fake.setSession("tulips", func(s *daemonlink.Session) { s.Running = true })
	w.look()
	w.want("Plan the garden, Fix the fence")
	const working = "Show 2 dispatched sessions, 2 working from Plan the garden"
	if _, ok := w.row(working); !ok {
		t.Fatalf("the folded row does not say that both work: %q", w.tt.Texts())
	}
	w.fake.mu.Lock()
	w.fake.runs["tulips"] = daemonlink.SessionRun{Status: daemonlink.RunAwaitingPermission}
	w.fake.mu.Unlock()
	green := w.dotColor(working)
	w.look()
	const waiting = "Show 2 dispatched sessions, 1 waiting for your answer, 1 working from Plan the garden"
	if _, ok := w.row(waiting); !ok {
		t.Fatalf("the folded row does not say that one waits: %q", w.tt.Texts())
	}
	if honey := w.dotColor(waiting); plain || !green || !honey {
		t.Errorf("dots: idle %t, working %t, waiting %t, want none, one and one", plain, green, honey)
	}
	press(t, w.tt, waiting)
	w.want("Plan the garden, - Plant roses, - Plant tulips, Fix the fence")
	if !w.tt.HasText("Plant tulips is waiting for your answer") || !w.tt.HasText("Plant roses is working") {
		t.Errorf("the rows do not say what their agents do: %q", w.tt.Texts())
	}
}

// dotColor reports whether the folded row shows a dot in the colour its words
// call for.
func (w *dispatchWindow) dotColor(name string) bool {
	w.t.Helper()
	token := sidebar.TokenStatusSuccess
	if strings.Contains(name, "waiting") {
		token = sidebar.TokenAccentHoney
	}
	want := w.Palette().Token(token)
	info, ok := w.row(name)
	if !ok {
		w.t.Fatalf("no button %q", name)
	}
	img := w.tt.Image()
	for y := int(info.Bounds.Y); y < int(info.Bounds.Y+info.Bounds.H); y++ {
		for x := int(info.Bounds.X); x < int(info.Bounds.X+info.Bounds.W); x++ {
			if got := img.RGBAAt(x, y); got.R == want.R && got.G == want.G && got.B == want.B {
				return true
			}
		}
	}
	return false
}

func TestTheOpenSessionStaysInSightWhenItsGroupFolds(t *testing.T) {
	w := openDispatchWindow(t, nil)
	press(t, w.tt, "Plant tulips")
	press(t, w.tt, hideTwo)
	w.want("Plan the garden, - Plant tulips, Fix the fence")
	if got, _ := w.selectedSession(); got.ID != "tulips" {
		t.Errorf("folding opens %q", got.ID)
	}
	w.look()
	w.want("Plan the garden, - Plant tulips, Fix the fence")
	press(t, w.tt, "Fix the fence")
	w.want("Plan the garden, Fix the fence")
	press(t, w.tt, showTwo)
	w.want("Plan the garden, - Plant roses, - Plant tulips, Fix the fence")
}

func TestTheConversationLeadsBackToItsOrigin(t *testing.T) {
	w := openDispatchWindow(t, nil)
	press(t, w.tt, "Plan the garden")
	if w.tt.HasText("Dispatched from Plan the garden") {
		t.Fatal("a conversation the user started names an origin")
	}
	press(t, w.tt, "Plant roses")
	origin, ok := w.tt.Find("Dispatched from Plan the garden")
	title, _ := w.tt.Find("Stage title")
	if !ok || origin.X+origin.W > title.X || origin.Y > 100 {
		t.Fatalf("origin at %+v, title at %+v, want it before the title", origin, title)
	}
	press(t, w.tt, "Dispatched from Plan the garden")
	if got, _ := w.selectedSession(); got.ID != "plan" {
		t.Errorf("the origin opens %q", got.ID)
	}
	press(t, w.tt, "Plant roses")
	press(t, w.tt, "Hex Map")
	if w.tt.HasText("Dispatched from Plan the garden") {
		t.Error("the hex map names the origin of a conversation")
	}
}

func TestADispatchedSessionIsLikeAnyOther(t *testing.T) {
	w := openDispatchWindow(t, func(f *wtFake) {
		f.sessions[2].Running = true
		f.runs["roses"] = daemonlink.SessionRun{Status: daemonlink.RunRunning, AgentName: "Codex"}
	})
	press(t, w.tt, "Plant roses")
	waitUntil(t, w.tt, 5*time.Second, func() bool { return w.tt.HasText("Codex is working") }, "the run")
	press(t, w.tt, "Stop")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return !w.tt.HasText("Codex is working")
	}, "the agent to stop")
	if calls := w.fake.recorded(daemonlink.MethodSessionCancel); len(calls) != 1 || calls[0].params["sessionId"] != "roses" {
		t.Errorf("session.cancel = %+v", calls)
	}

	if err := w.tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	w.tt.Type("Only the white ones")
	press(t, w.tt, "Send message")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.tt.HasText("Only the white ones") && len(w.fake.recorded(daemonlink.MethodSessionSend)) == 1
	}, "the message")
	if got := w.fake.recorded(daemonlink.MethodSessionSend)[0].params["sessionId"]; got != "roses" {
		t.Errorf("the message went to %v", got)
	}

	if err := w.tt.RightClick("Plant roses"); err != nil {
		t.Fatal(err)
	}
	if err := w.tt.ChooseMenuItem("Rename..."); err != nil {
		t.Fatal(err)
	}
	w.tt.Frame()
	w.sessions.title.Set("Plant white roses")
	press(t, w.tt, "Rename")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.list() == "Plan the garden, - Plant white roses, - Plant tulips, Fix the fence"
	}, "the new title")

	if err := w.tt.RightClick("Plant tulips"); err != nil {
		t.Fatal(err)
	}
	if err := w.tt.ChooseMenuItem("Delete..."); err != nil {
		t.Fatal(err)
	}
	w.tt.Frame()
	if strings.Contains(strings.Join(w.tt.Texts(), " "), "dispatched stay") {
		t.Error("the question speaks of dispatched sessions this one has none of")
	}
	press(t, w.tt, "Delete")
	waitUntil(t, w.tt, 5*time.Second, func() bool {
		return w.list() == "Plan the garden, - Plant white roses, Fix the fence"
	}, "the session to go")
}

func TestDeletingTheOriginKeepsWhatItDispatched(t *testing.T) {
	for name, worktree := range map[string]bool{"plain": false, "with a working copy": true} {
		t.Run(name, func(t *testing.T) {
			w := openDispatchWindow(t, func(f *wtFake) {
				if worktree {
					f.sessions[0].Worktree = &daemonlink.SessionWorktree{Path: worktreeDir(t, "copy"), Branch: "workbee/plan"}
					f.checkInfo["plan"] = daemonlink.SessionWorktreeCheckSession{NeedsConfirmation: true, Uncommitted: true}
				}
			})
			if err := w.tt.RightClick("Plan the garden"); err != nil {
				t.Fatal(err)
			}
			if err := w.tt.ChooseMenuItem("Delete..."); err != nil {
				t.Fatal(err)
			}
			w.tt.Frame()
			says := func() bool {
				return strings.Contains(strings.Join(w.tt.Texts(), " "), "The 2 sessions it dispatched stay.")
			}
			if !says() {
				t.Fatalf("the question does not say what stays: %q", w.tt.Texts())
			}
			press(t, w.tt, "Delete")
			if worktree {
				waitUntil(t, w.tt, 5*time.Second, func() bool {
					return w.tt.HasText("Keep copy and delete session") && !w.worktreeDelete.loading
				}, "the question about the copy")
				if !says() {
					t.Errorf("the question about the copy does not say what stays: %q", w.tt.Texts())
				}
				press(t, w.tt, "Keep copy and delete session")
				waitUntil(t, w.tt, 5*time.Second, func() bool { return w.tt.HasText("Done") }, "the outcome")
				press(t, w.tt, "Done")
			}
			waitUntil(t, w.tt, 5*time.Second, func() bool {
				return w.list() == "Fix the fence, Plant roses, Plant tulips"
			}, "the dispatched sessions on their own")
		})
	}
}

func TestArrowsGoThroughDispatchedSessions(t *testing.T) {
	w := openDispatchWindow(t, nil)
	if err := w.tt.Focus("Plan the garden"); err != nil {
		t.Fatal(err)
	}
	step := func(k ui.Key, want string) {
		t.Helper()
		key(w.tt, k)
		if got := focused(w.tt); got != want {
			t.Fatalf("the focus is on %q, want %q", got, want)
		}
	}
	step(ui.KeyDown, "Plant roses")
	step(ui.KeyDown, "Plant tulips")
	step(ui.KeyDown, "Fix the fence")
	step(ui.KeyDown, "Hex Map")
	step(ui.KeyUp, "Fix the fence")
	step(ui.KeyUp, "Plant tulips")
	step(ui.KeyUp, "Plant roses")
	step(ui.KeyUp, "Plan the garden")
	step(ui.KeyRight, "Plant roses")
	step(ui.KeyLeft, "Plan the garden")
	step(ui.KeyLeft, "Plan the garden")
	w.want("Plan the garden, Fix the fence")
	step(ui.KeyDown, "Fix the fence")
	step(ui.KeyUp, "Plan the garden")
	step(ui.KeyRight, "Plan the garden")
	w.want("Plan the garden, - Plant roses, - Plant tulips, Fix the fence")
	step(ui.KeyEnd, "Fix the fence")
	step(ui.KeyHome, "Hex Map")
	if err := w.tt.Focus("Plant tulips"); err != nil {
		t.Fatal(err)
	}
	step(ui.KeyEnter, "Message composer")
	if got, _ := w.selectedSession(); got.ID != "tulips" {
		t.Errorf("Enter opens %q", got.ID)
	}
	if info, _ := w.row("Plant tulips"); info.Current != ui.CurrentPage {
		t.Error("the open session is not marked")
	}
	if info, _ := w.row("Plan the garden"); info.Current == ui.CurrentPage {
		t.Error("its origin is marked as well")
	}
	checkControls(t, w.tt, "dispatched sessions")
}

func TestThePaletteFindsDispatchedSessions(t *testing.T) {
	w := openDispatchWindow(t, nil)
	press(t, w.tt, hideTwo)
	find := func(query string) []string {
		w.openPalette()
		w.tt.Frame()
		w.tt.Type(query)
		w.tt.Frame()
		var found []string
		for _, text := range w.tt.Texts() {
			if title, ok := strings.CutPrefix(text, "Open Session: "); ok && !slices.Contains(found, title) {
				found = append(found, title)
			}
		}
		return found
	}
	if got := find("tulips"); !slices.Equal(got, []string{"Plant tulips"}) {
		t.Fatalf("the palette finds %q", got)
	}
	key(w.tt, ui.KeyEnter)
	if got, _ := w.selectedSession(); got.ID != "tulips" {
		t.Fatalf("the palette opens %q", got.ID)
	}
	w.want("Plan the garden, - Plant tulips, Fix the fence")

	w.fake.setSession("roses", func(s *daemonlink.Session) { s.Title = "Plant lilies" })
	w.fake.removeSession("tulips")
	w.look()
	if got := find("plant"); slices.Contains(got, "Plant tulips") || slices.Contains(got, "Plant roses") || !slices.Contains(got, "Plant lilies") {
		t.Errorf("after a rename and a deletion the palette finds %q", got)
	}
}

func TestLongTitlesKeepTheSidebarInShape(t *testing.T) {
	long := strings.Repeat("A very long title of a session ", 6)
	w := openDispatchWindow(t, func(f *wtFake) {
		for i := range f.sessions {
			f.sessions[i].Title = long + f.sessions[i].ID
			f.sessions[i].Running = true
			f.sessions[i].Worktree = &daemonlink.SessionWorktree{Path: worktreeDir(t, "copy"), Branch: "b"}
		}
		f.badge = &protocol.NotificationBadgeState{
			TotalUnread: 400, ByChannel: map[string]int64{"plan": 200, "roses": 200}, UpdatedAt: fixedNow(),
		}
	})
	w.tt.Resize(MinWindowWidth, MinWindowHeight)
	// The sidebar gives way to an open deck in a window this narrow.
	press(t, w.tt, "Deck")
	column := func() ui.Rect {
		w.tt.Frame()
		box, ok := w.tt.Find("Sidebar")
		if !ok {
			t.Fatal("no sidebar")
		}
		return box
	}
	check := func(state string) {
		t.Helper()
		side := column()
		for _, id := range []string{"plan", "roses", "tulips", "other"} {
			info, ok := w.row(long + id)
			if !ok {
				continue
			}
			title := w.titleBox(long + id)
			if title.W < 40 || title.X+title.W > info.Bounds.X+info.Bounds.W || info.Bounds.X+info.Bounds.W > side.X+side.W {
				t.Errorf("%s: %s: title %+v, row %+v, sidebar %+v", state, id, title, info.Bounds, side)
			}
			if info.Bounds.H != sidebar.RowHeight {
				t.Errorf("%s: %s is %v high", state, id, info.Bounds.H)
			}
		}
		for _, info := range w.tt.AccessAll() {
			if strings.Contains(info.Name, "dispatched sessions") {
				plan, _ := w.row(long + "plan")
				if info.Bounds.X < plan.Bounds.X+plan.Bounds.W || info.Bounds.X+info.Bounds.W > side.X+side.W {
					t.Errorf("%s: the fold button %+v covers the row %+v", state, info.Bounds, plan.Bounds)
				}
			}
		}
	}
	check("unfolded")
	w.foldDispatched("plan", true)
	check("folded")
	w.foldDispatched("plan", false)
	w.tt.Frame()
	press(t, w.tt, long+"roses")
	press(t, w.tt, "Deck")
	origin, _ := w.tt.Find("Dispatched from " + long + "plan")
	title, _ := w.tt.Find("Stage title")
	stageBox, _ := w.tt.Find("Stage")
	if origin.W < 56 || origin.X+origin.W > title.X || title.W < 40 || title.X+title.W > stageBox.X+stageBox.W {
		t.Errorf("header: origin %+v, title %+v, stage %+v", origin, title, stageBox)
	}
}

// TestADispatchedSessionLeavesTheAgentOfTheUser starts a new conversation after
// an agent dispatched one: the agent is still the one the user worked with.
func TestADispatchedSessionLeavesTheAgentOfTheUser(t *testing.T) {
	w := openDispatchWindow(t, func(f *wtFake) {
		f.agents = append(f.agents, daemonlink.ACPAgent{ID: "opencode", DisplayName: "OpenCode", Installed: true})
		f.sessions[0].Agent = "opencode"
		f.sessions[2].Agent = "codex"
		f.sessions[2].CreatedAt = fixedNow().Add(time.Hour)
	})
	if got := w.nextAgent().ID; got != "opencode" {
		t.Errorf("next agent = %q, want the one the user worked with", got)
	}
}
