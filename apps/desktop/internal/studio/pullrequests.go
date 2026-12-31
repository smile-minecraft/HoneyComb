package studio

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// prTimeout bounds one pull request request of the window: a listing, a detail
// read, a review or a merge. The flow that creates a pull request runs several
// commands in a row and carries a timeout of its own per command.
const prTimeout = 2 * time.Minute

const (
	// prStale is how old what the panel shows may get before it is read again
	// as the user comes back to it.
	prStale = 30 * time.Second
	// prSettle is how long newer facts wait after the user left the review
	// field, so that the click which left it finds its button still there.
	prSettle = 400 * time.Millisecond
)

// prView is the page the pull request panel shows.
type prView int

const (
	prViewList prView = iota
	prViewCreate
	prViewDetail
)

// prFlowState is what the pull request panel holds: the page it shows, the
// form that creates a pull request, the pull request it opened and the review
// being written.
//
// It belongs to one project root. A window that switches project starts with a
// new state, and work that started for the old root is dropped instead of
// landing in the new one.
type prFlowState struct {
	view prView

	title   *ui.Signal[string]
	message *ui.Signal[string]
	branch  *ui.Signal[string]
	base    *ui.Signal[string]
	body    *ui.Signal[string]
	draft   *ui.Signal[bool]
	review  *ui.Signal[string]
	include map[string]*ui.Signal[bool]

	// The repository the create form reads.
	repo     workspace.PRRepository
	repoRead bool
	repoBusy bool
	repoErr  error
	// run is how far the create flow got, kept across a failure so a retry
	// carries on where it stopped.
	run    workspace.PRCreateRun
	step   workspace.PRStep
	busy   bool
	err    error
	result workspace.PRCreateResult

	// ctl ends the commands of this panel when the window leaves the project
	// they belong to, so nothing keeps running for a folder nobody shows.
	ctl    context.Context
	ctlEnd context.CancelFunc
	// runPlan is the form the create flow currently belongs to. A form the user
	// changed after a failure starts the flow again instead of carrying the
	// branch and the commit of the run that failed.
	runPlan string

	// The pull request the panel opened.
	number     int
	detail     workspace.PRDetail
	detailBusy bool
	detailErr  error
	// detailGen counts the reads of this panel: an answer that belongs to an
	// older read is dropped, so a slow read of one pull request never fills the
	// page of another.
	detailGen uint64
	diff      []workspace.PRFileDiff
	diffPath  string
	diffErr   error

	// detailAt is when the panel last asked for the pull request it shows, so
	// one that grew old is read again when the user comes back to it.
	detailAt time.Time
	// waiting puts newer facts on the page. It is held while they would get in
	// the way of the user, who writes a review or decides on a merge.
	waiting func()
	// reviewArea is the field the review is written in, and reviewSize how
	// large it is on the screen.
	reviewArea ui.Element
	reviewSize ui.Reader[ui.Size]

	methods    workspace.PRMergeMethods
	methodsErr error
	method     workspace.PRMergeMethod
	confirm    bool

	// acting names the pull requests whose review or merge is on its way to
	// GitHub, so one of them never holds up another.
	acting map[int]bool
	// reviewing and merging tell which kind of action is in flight for one
	// pull request, so one section never reports the other's work.
	reviewing map[int]bool
	merging   map[int]bool
	reviewErr error
	mergeErr  error
	notice    string
	// reviews keeps the words typed into the review of a pull request whose
	// page the user left, so they are there again when it opens.
	reviews map[int]string
	// createGen counts the visits of the create form: a flow of an earlier
	// visit never moves the page or the words of a later one.
	createGen uint64
	// outcomes is what came of the actions whose page the user left before the
	// answer arrived, each with what it belongs to. The list shows them.
	outcomes []string
	// train is the merge train surface of this panel: the snapshot the daemon
	// answered, the last refusal and the pull requests whose action is on its
	// way.
	train mergeTrainState
	// owner is the folder whose pull request panel this state is. Every git and
	// gh command of the panel works in that folder.
	owner *workspaceState
}

// prMaxOutcomes is how many outcomes the list keeps.
const prMaxOutcomes = 5

// addOutcome keeps one more outcome for the list.
func (s *prFlowState) addOutcome(text string) {
	s.outcomes = append(s.outcomes, text)
	if extra := len(s.outcomes) - prMaxOutcomes; extra > 0 {
		s.outcomes = slices.Delete(s.outcomes, 0, extra)
	}
}

// showsDetail reports whether the panel shows the page of one pull request.
func (s *prFlowState) showsDetail(number int) bool {
	return s.view == prViewDetail && s.number == number
}

// reviewSent clears the words of a review that arrived. Words typed since then
// were never sent, so they stay.
func (s *prFlowState) reviewSent(number int, text string) {
	if s.number == number {
		if s.review.Peek() == text {
			s.review.Set("")
		}
		return
	}
	if s.reviews[number] == text {
		delete(s.reviews, number)
	}
}

// newPRFlowState starts the panel with an empty form and every file chosen.
func newPRFlowState() *prFlowState {
	ctx, cancel := context.WithCancel(context.Background())
	return &prFlowState{
		ctl:       ctx,
		ctlEnd:    cancel,
		title:     ui.NewSignal(""),
		message:   ui.NewSignal(""),
		branch:    ui.NewSignal(""),
		base:      ui.NewSignal(""),
		body:      ui.NewSignal(""),
		draft:     ui.NewSignal(false),
		review:    ui.NewSignal(""),
		include:   map[string]*ui.Signal[bool]{},
		acting:    map[int]bool{},
		reviewing: map[int]bool{},
		merging:   map[int]bool{},
		reviews:   map[int]string{},
		train:     mergeTrainState{busy: map[int]bool{}},
	}
}

// prState is the pull request panel of the project the deck shows.
func (m *Model) prState() *prFlowState {
	if m.ws.pr == nil {
		m.ws.pr = newPRFlowState()
	}
	m.ws.pr.owner = m.ws
	return m.ws.pr
}

// root is the folder this panel works in, fixed when the state was made.
func (s *prFlowState) root() string {
	if s.owner != nil {
		return s.owner.root
	}
	return ""
}

// atWork reports whether the user is in the middle of something the page must
// not move under: writing a review, or deciding on a merge.
func (s *prFlowState) atWork() bool {
	return s.confirm || s.acting[s.number] || s.reviewArea.Valid() && s.reviewArea.Focused()
}

// remade reports whether the page was made anew and is not on the screen yet.
// The review field only has the focus back once it is, so until then nobody can
// tell whether the user writes in it.
func (s *prFlowState) remade() bool {
	return s.reviewArea.Valid() && s.reviewSize.Peek() == (ui.Size{})
}

// alive reports whether the folder of this panel is still kept.
func (s *prFlowState) alive(m *Model) bool {
	return s.owner == nil || m.workspaceAlive(s.owner)
}

// changedFiles are the changed files of the folder this panel works in.
func (s *prFlowState) changedFiles() []deck.FileEntry {
	if s.owner != nil {
		return s.owner.changed
	}
	return nil
}

// stop ends the git and gh commands this panel started, so a window that leaves
// the project stops waiting on them: the answers they still send belong to a
// folder nobody shows.
func (s *prFlowState) stop() {
	if s.ctlEnd != nil {
		s.ctlEnd()
	}
}

// workDir is the folder the pull request flows work in. It is the project root
// today and becomes the working copy of the open conversation later: every git
// and gh command of the panel reads its directory from here.
func (m *Model) workDir() string { return m.ws.root }

// prShell is the runner the pull request flows use: the one the window was
// opened with, and the commands of this machine when it has none.
func (m *Model) prShell() workspace.Shell {
	return workspace.Shell{Run: m.prRunner, Input: m.prInputRunner}
}

// prInclude is whether one changed file goes into the commit. Every file
// starts chosen; the panel keeps the answer per path.
func (s *prFlowState) prInclude(path string) *ui.Signal[bool] {
	sig, ok := s.include[path]
	if !ok {
		sig = ui.NewSignal(true)
		s.include[path] = sig
	}
	return sig
}

// prChosen counts the changed files the form keeps chosen.
func (m *Model) prChosen(state *prFlowState) int {
	chosen := 0
	for _, entry := range state.changedFiles() {
		if sig := state.include[entry.Path]; sig != nil && !sig.Peek() {
			continue
		}
		chosen++
	}
	return chosen
}

// prSelectAll chooses every changed file, or clears the choice.
func (m *Model) prSelectAll(state *prFlowState, chosen bool) {
	for _, entry := range state.changedFiles() {
		state.prInclude(entry.Path).Set(chosen)
	}
	m.refresh()
}

// pullRequestPane draws the pull request surface: the list, the form that
// opens a pull request and the detail of one pull request.
func (m *Model) pullRequestPane() {
	// The pane is made as its tab opens, and stays while the deck is folded.
	m.renewPullRequests()
	ui.Watch(func() bool { return m.read().Deck().Collapsed() }, func(collapsed, _ bool) {
		if !collapsed {
			m.renewPullRequests()
		}
	})
	ui.Dynamic(func() {
		m.read()
		if reason := m.worktreeMissingReason(); reason != "" {
			m.prBar("Pull requests", nil, "", nil)
			ui.Column().Style(s.Grow(1), s.Padding(24), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text(m.t(reason)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
				ui.Text(m.t("Nothing is read from the project folder in its place.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			})
			return
		}
		state := m.prState()
		m.showMergeTrain(state)
		switch state.view {
		case prViewCreate:
			m.pullRequestCreatePane(state)
		case prViewDetail:
			m.pullRequestDetailPane(state)
		default:
			m.pullRequestListPane(state)
		}
	})
}

// prBar draws the top bar of a pull request page: what it is, and the way back
// when the page sits below the list.
func (m *Model) prBar(title string, onBack func(), backLabel string, action func()) {
	ui.Row().Style(
		s.MinHeight(40), s.NoShrink(true), s.Padding(4, 12), s.Gap(8), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		if onBack != nil {
			m.textButtonDyn(m.tDyn("Back"), func() bool { return false }, onBack).Label(backLabel)
		}
		ui.Text(m.tDyn(title)).Style(
			m.uiText(13), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			s.TextColor(m.tok("textPrimary")),
		)
		if action != nil {
			action()
		}
	})
}

// prSection names one part of a pull request page.
func (m *Model) prSection(title string) {
	ui.Text(strings.ToUpper(m.t(title))).Style(m.sectionLabel(), s.TextColor(m.tok("textMuted")))
}

// prHint is one line of explanation under a section.
func (m *Model) prHint(text string) {
	ui.Text(m.tDyn(text)).Style(m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
}

// Keep compact review fields on the same radius and type scale across
// single-line and multi-line editors.
func (m *Model) prFieldStyle() s.Attr {
	return s.Of(m.uiText(13), s.Width(s.Fill), s.MinWidth(0), s.Radius(6))
}

// prTextArea is a field of the panel for several lines of text, from least to
// most of them. It has the frame, the inset and the focus of the one-line
// fields beside it.
func (m *Model) prTextArea(text *ui.Signal[string], least, most int, label, placeholder string) ui.Element {
	return ui.TextArea(text).Lines(least, most).Label(label).Placeholder(m.tDyn(placeholder)).Style(
		m.prFieldStyle(), s.MinHeight(0),
	)
}

// prProblem puts what stopped a git or gh command in the words of the person
// who meets it: what is wrong and what to do about it. The command itself is
// not one of them. A cause nobody foresaw keeps everything the command said.
func prProblem(err error) string {
	switch {
	case errors.Is(err, workspace.ErrGHUnavailable):
		return "The GitHub CLI (gh) is not installed. Get it from cli.github.com, sign in with \"gh auth login\", and try again."
	case errors.Is(err, workspace.ErrGHNotLoggedIn):
		return "The GitHub CLI is not signed in. Run \"gh auth login\" in the terminal and try again."
	case errors.Is(err, workspace.ErrNotGitRepository):
		return "This folder is not a git repository. Run \"git init\" in the terminal, or open a project that is one."
	case errors.Is(err, workspace.ErrNoGitHubRemote):
		return "This project is not connected to GitHub: none of its git remotes points there. Run \"git remote add origin\" with the address of the repository in the terminal, and try again."
	case errors.Is(err, workspace.ErrOwnPullRequest):
		return "GitHub does not let you approve your own pull request or request changes to it. You can still send a comment."
	case errors.Is(err, workspace.ErrTimedOut):
		return "This took too long and was stopped. Check the connection and try again."
	case errors.Is(err, workspace.ErrNetwork):
		text := "GitHub could not be reached. Check the connection and try again."
		var failed *workspace.CommandError
		if errors.As(err, &failed) && failed.Detail != "" {
			text += " (" + failed.Detail + ")"
		}
		return text
	}
	return err.Error()
}

// prErrorBlock says what went wrong, in the words of the cause the command
// reported.
func (m *Model) prErrorBlock(headline string, err error, step workspace.PRStep) {
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(4), s.Padding(8, 10), s.Radius(cornerControl),
		s.BorderWidth(1), s.BorderColor(m.tok("signalRed")),
	).Children(func() {
		ui.Text(m.tDyn(headline)).Style(m.uiText(12, s.FontWeight(s.Semibold), s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("signalRed")))
		if err != nil {
			ui.Text(func() string { return m.t(prProblem(err)) }).Style(m.uiText(12, s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("textSecondary")))
		}
		if step != "" {
			ui.Text(func() string { return m.tf("Stopped at: %s", m.t(workspace.PRStepTitle(step))) }).Style(m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
		}
	})
}

// prNoticeBlock confirms something that worked.
func (m *Model) prNoticeBlock(text string) {
	ui.Text(text).Style(
		m.uiText(12, s.SingleLine(false), s.MinWidth(0)), s.Padding(8, 10), s.Radius(cornerControl),
		s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), s.TextColor(m.tok("textSecondary")),
	)
}

// prOutcomeBlocks says what came of the actions whose page the user left.
func (m *Model) prOutcomeBlocks(state *prFlowState) {
	for _, outcome := range state.outcomes {
		m.prNoticeBlock(outcome)
	}
}

// pullRequestListPane lists the open pull requests and offers the way to open
// another one.
func (m *Model) pullRequestListPane(state *prFlowState) {
	if !m.ws.prLoaded && !m.ws.prBusy {
		m.loadPullRequests()
	}
	m.prBar("Pull Requests", nil, "", func() {
		m.textButtonDyn(m.tDyn("Refresh"), func() bool { return false }, func() {
			state.outcomes = nil
			state.train.readAt = 0
			state.train.loaded = false
			state.train.err = nil
			m.showMergeTrain(state)
			m.loadPullRequests()
			m.refresh()
		}).Label("Refresh pull requests")
	})
	ui.ScrollView().Label("Pull requests list").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Dynamic(func() {
			shell := m.read()
			ui.Column().Style(s.Padding(12), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					m.primaryButton("Create pull request", func() { m.openPRCreate(state) }).Label("Create pull request")
				})
				m.prOutcomeBlocks(state)
				m.mergeTrainSection(state)
				if m.ws.prBusy && !m.ws.prQuiet {
					ui.Text(m.tDyn("Loading pull requests via gh...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					return
				}
				if m.ws.prErr != nil {
					m.prErrorBlock("Pull requests unavailable", m.ws.prErr, "")
					return
				}
				if len(m.ws.prs) == 0 {
					ui.Text(m.tDyn("No open pull requests in this repository.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
					return
				}
				selectedNum := shell.Deck().PullRequests().Number()
				ui.Column().Children(func() {
					for _, item := range m.ws.prs {
						pr := item
						selected := pr.Number == selectedNum
						ui.Column().Style(
							s.Width(s.Fill), s.Gap(2),
							s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
						).Children(func() {
							card := asButton(ui.Column()).Current(current(selected)).Label(fmt.Sprintf("PR #%d %s", pr.Number, pr.Title)).Style(
								s.Padding(10, 0), s.Gap(4), s.Cursor(s.CursorPointer),
								s.Background(func() s.Color {
									if selected {
										return m.pal.Get().Active
									}
									return s.Transparent
								}),
							).OnClick(func() {
								m.act(func() error {
									return m.shell.Deck().PullRequests().Load(pr.Number, pr.Title)
								})
								m.openPRDetail(state, pr.Number)
							})
							card.Children(func() {
								ui.Row().Style(s.Gap(8), s.Padding(0, 12)).Children(func() {
									ui.Text(fmt.Sprintf("#%d", pr.Number)).Style(m.codeText(11, s.SingleLine(true)), s.FontWeight(s.Bold), s.TextColor(m.tok("textSecondary")))
									ui.Text(pr.Title).Style(m.uiText(12), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
									ui.Text(workspace.PRStatusLabel(pr)).Style(
										m.metaText(), s.Padding(2, 6), s.Radius(4), s.NoShrink(true),
										s.Background(m.tok("bgSurface")), s.TextColor(m.tok("statusReview")),
									)
								})
								ui.Row().Style(s.Gap(10), s.Padding(0, 12), s.Align(s.Center)).Children(func() {
									ui.Text(pr.HeadRefName+" -> "+pr.BaseRefName).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
									if pr.Author.Login != "" {
										ui.Text("@"+pr.Author.Login).Style(m.metaText(), s.Shrink(1), s.SingleLine(true), s.TextColor(m.tok("textSecondary")))
									}
									ui.Text(fmt.Sprintf("+%d -%d", pr.Additions, pr.Deletions)).Style(m.codeText(11, s.SingleLine(true)), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
								})
							})
							m.mergeTrainPRCardAction(state, pr)
						})
					}
				})
			})
		})
	})
}

// openPRDetail shows one pull request and reads it.
func (m *Model) openPRDetail(state *prFlowState, number int) {
	if state.number != number {
		if words := state.review.Peek(); words != "" {
			state.reviews[state.number] = words
		} else {
			delete(state.reviews, state.number)
		}
		state.review.Set(state.reviews[number])
	}
	state.view = prViewDetail
	state.number = number
	state.outcomes = nil
	state.detail = workspace.PRDetail{}
	state.detailErr = nil
	state.diff = nil
	state.diffPath = ""
	state.diffErr = nil
	state.confirm = false
	state.reviewErr, state.mergeErr = nil, nil
	m.loadPRDetail(state, number)
	m.refresh()
}

// closePRDetail returns to the list, and reads it again when it grew old.
func (m *Model) closePRDetail(state *prFlowState) {
	state.view = prViewList
	// The answers this page still waits for belong to a page nobody shows.
	state.detailGen++
	state.detailBusy = false
	state.waiting = nil
	state.confirm = false
	state.reviewErr, state.mergeErr = nil, nil
	state.notice = ""
	m.renewPullRequests()
	m.refresh()
}

// prOutcome words what came of an action on one pull request.
func (m *Model) prOutcome(number int, done, failed string, err error) string {
	if err != nil {
		return m.tf("Pull request #%d: %s. %s", number, failed, prProblem(err))
	}
	return m.tf("Pull request #%d: %s.", number, done)
}

// prRead is everything the page of one pull request is drawn from.
type prRead struct {
	detail     workspace.PRDetail
	diff       []workspace.PRFileDiff
	methods    workspace.PRMergeMethods
	err        error
	diffErr    error
	methodsErr error
}

// loadPRDetail reads one pull request: what it says, how its checks went, what
// was said about it, the files it changes and the merge methods GitHub allows.
// The page is empty until it is there.
func (m *Model) loadPRDetail(state *prFlowState, number int) {
	if state.root() == "" || number <= 0 || !state.alive(m) {
		return
	}
	state.detailBusy = true
	state.detail = workspace.PRDetail{}
	state.detailErr = nil
	state.diff, state.diffErr = nil, nil
	m.readPRDetail(state, number, func(read prRead) {
		state.detailBusy = false
		m.showPRDetail(state, read)
	})
}

// renewPRDetail reads the pull request on the page again behind it: the page
// stays as it is until the answer lands, and stays when there is none.
func (m *Model) renewPRDetail(state *prFlowState) {
	m.readPRDetail(state, state.number, func(read prRead) {
		if read.err != nil {
			return
		}
		if read.diffErr != nil {
			read.diff, read.diffErr = state.diff, state.diffErr
		}
		if read.methodsErr != nil {
			read.methods, read.methodsErr = state.methods, state.methodsErr
		}
		if state.detailErr == nil && reflect.DeepEqual(read, prRead{
			detail: state.detail, diff: state.diff, methods: state.methods,
			diffErr: state.diffErr, methodsErr: state.methodsErr,
		}) {
			return
		}
		state.waiting = func() { m.showPRDetail(state, read) }
		m.showWaitingPRDetail(state)
	})
}

// readPRDetail asks GitHub for one pull request and hands the answer to land on
// the window's thread.
func (m *Model) readPRDetail(state *prFlowState, number int, land func(prRead)) {
	root, ws, shell := state.root(), state.owner, m.prShell()
	state.detailGen++
	gen := state.detailGen
	state.waiting = nil
	state.detailAt = m.now()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		var read prRead
		read.detail, read.err = workspace.ViewPullRequest(ctx, shell, root, number)
		read.diff, read.diffErr = workspace.PRDiff(ctx, shell, root, number)
		read.methods, read.methodsErr = workspace.ReadMergeMethods(ctx, shell, root)
		return func() {
			// An answer of an older read, or of another pull request than the
			// one the page shows, is dropped: the page is the pull request the
			// user opened last, and nothing else may fill it.
			if !m.workspaceAlive(ws) || gen != state.detailGen || state.number != number {
				return
			}
			land(read)
		}
	})
}

// showPRDetail puts what was read on the page.
func (m *Model) showPRDetail(state *prFlowState, read prRead) {
	state.detail, state.detailErr = read.detail, read.err
	state.diff, state.diffErr = read.diff, read.diffErr
	state.methods, state.methodsErr = read.methods, read.methodsErr
	if state.method == "" || !read.methods.Allows(state.method) {
		if allowed := read.methods.Allowed(); len(allowed) > 0 {
			state.method = allowed[0]
		}
	}
	if !slices.ContainsFunc(read.diff, func(file workspace.PRFileDiff) bool { return file.Path == state.diffPath }) {
		state.diffPath = ""
	}
	if state.diffPath == "" && len(read.diff) > 0 {
		state.diffPath = read.diff[0].Path
	}
	m.refresh()
}

// showWaitingPRDetail puts the newer facts that wait on the page, unless the
// user is still in the middle of something there.
func (m *Model) showWaitingPRDetail(state *prFlowState) {
	if state.waiting == nil || !state.alive(m) {
		return
	}
	if state.remade() && !m.shell.Deck().Collapsed() {
		m.showWaitingPRDetailSoon(state)
		return
	}
	if state.atWork() {
		return
	}
	show := state.waiting
	state.waiting = nil
	show()
}

// showWaitingPRDetailSoon does so in a moment: the click that took the focus
// off the review is often on a button of this very page, which must still be
// there when the button is let go.
func (m *Model) showWaitingPRDetailSoon(state *prFlowState) {
	if state.waiting != nil {
		m.after(state.ctl, prSettle, func() { m.showWaitingPRDetail(state) })
	}
}

// renewPullRequests reads what the pull request panel shows again when it grew
// old. It runs when the user comes to the panel or back to the window, never by
// itself, and does nothing while the panel is not on the screen.
func (m *Model) renewPullRequests() {
	d, state := m.shell.Deck(), m.ws.pr
	if state == nil || d.Collapsed() || d.Active() != deck.TabPullRequest || !state.alive(m) || state.root() == "" {
		return
	}
	switch state.view {
	case prViewDetail:
		m.showWaitingPRDetail(state)
		if state.number > 0 && !state.detailBusy && !state.acting[state.number] && m.now().Sub(state.detailAt) >= prStale {
			m.renewPRDetail(state)
		}
	case prViewList:
		if m.ws.prLoaded && !m.ws.prBusy && m.now().Sub(m.ws.prAt) >= prStale {
			m.readPullRequestsFor(m.ws, true)
		}
	}
}

// pullRequestDetailPane shows one pull request: its description, its checks,
// its conversation, its files and the two things left to do with it, a review
// and a merge.
func (m *Model) pullRequestDetailPane(state *prFlowState) {
	title := fmt.Sprintf("#%d", state.number)
	if state.detail.Title != "" {
		title = fmt.Sprintf("#%d %s", state.number, state.detail.Title)
	}
	m.prBar(title, func() { m.closePRDetail(state) }, "Back to the pull request list", func() {
		m.textButtonDyn(m.tDyn("Reload"), func() bool { return false }, func() {
			m.loadPRDetail(state, state.number)
			m.refresh()
		}).Label("Reload this pull request")
	})
	ui.ScrollView().Label("Pull request").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Padding(12), s.Gap(12)).Children(func() {
			if state.notice != "" {
				m.prNoticeBlock(state.notice)
			}
			if state.detailBusy {
				ui.Text(m.tDyn("Loading the pull request via gh...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
				return
			}
			if state.detailErr != nil {
				m.prErrorBlock("This pull request could not be read", state.detailErr, "")
				return
			}
			detail := state.detail
			if detail.Number == 0 {
				ui.Text(m.tDyn("No pull request is open.")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
				return
			}
			m.prDetailMeta(detail)
			m.mergeTrainDetailSection(state, detail)
			m.prDetailDescription(detail)
			m.prDetailChecks(detail)
			m.prDetailConversation(detail)
			m.prDetailFiles(state, detail)
			m.prDetailReview(state, detail)
			m.prDetailMerge(state, detail)
		})
	})
}

// prDetailMeta names the pull request: its title, who wrote it, the branches,
// the commit the panel saw and the way to the browser.
func (m *Model) prDetailMeta(detail workspace.PRDetail) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(detail.Title).Style(m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if detail.Author != "" {
				ui.Text("@"+detail.Author).Style(m.metaText(), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
			}
			ui.Text(detail.HeadRefName+" -> "+detail.BaseRefName).Style(
				m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
			)
			ui.Text(detail.State).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("+%d -%d", detail.Additions, detail.Deletions)).Style(
				m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
			)
			if detail.URL != "" && ui.SafeToOpen(detail.URL) {
				ui.Link("Open in browser", detail.URL).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textSecondary")))
			}
		})
		if detail.HeadRefOID != "" {
			ui.Text(func() string { return m.tf("Head commit %s", shortSHA(detail.HeadRefOID)) }).Style(
				m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")),
			)
		}
	})
}

// shortSHA is the first seven characters of a commit id, as GitHub shows it.
func shortSHA(sha string) string {
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

// prDetailDescription shows what the pull request says, as Markdown.
func (m *Model) prDetailDescription(detail workspace.PRDetail) {
	m.prSection("Description")
	if strings.TrimSpace(detail.Body) == "" {
		m.prHint("No description.")
		return
	}
	m.markdownColumn(detail.Body, 8)
}

// prDetailChecks lists every check of the pull request with its result.
func (m *Model) prDetailChecks(detail workspace.PRDetail) {
	m.prSection("Checks")
	if len(detail.Checks) == 0 {
		m.prHint("No checks reported.")
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		for _, check := range detail.Checks {
			result := check.Result()
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(check.Name).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))
				ui.Text(result).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok(prCheckToken(result))))
			})
		}
	})
}

// prCheckToken is the colour of one check result.
func prCheckToken(result string) string {
	switch result {
	case "Passed":
		return "statusSuccess"
	case "Failed":
		return "signalRed"
	}
	return "textMuted"
}

// prDetailConversation shows the reviews and the comments of the pull request.
func (m *Model) prDetailConversation(detail workspace.PRDetail) {
	if len(detail.Reviews) == 0 && len(detail.Comments) == 0 {
		return
	}
	m.prSection("Conversation")
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		for _, review := range detail.Reviews {
			m.prSay(review.Author, strings.ToLower(review.State), review.Body)
		}
		for _, comment := range detail.Comments {
			m.prSay(comment.Author, "", comment.Body)
		}
	})
}

// prSay is one voice in the conversation of a pull request.
func (m *Model) prSay(author, kind, body string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if author != "" {
				ui.Text("@"+author).Style(m.metaText(), s.FontWeight(s.Semibold), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
			}
			if kind != "" {
				ui.Text(kind).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
			}
		})
		if text := strings.TrimSpace(body); text != "" {
			ui.Text(text).Style(m.uiText(12, s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("textSecondary")))
		}
	})
}

// prDetailFiles lists the changed files and draws the diff of the open one in
// the diff viewer the editor already uses.
func (m *Model) prDetailFiles(state *prFlowState, detail workspace.PRDetail) {
	m.prSection("Files")
	if state.diffErr != nil {
		m.prHint(m.tf("The changes could not be read: %s", prProblem(state.diffErr)))
		return
	}
	if len(state.diff) == 0 {
		m.prHint("This pull request changes no file.")
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for _, entry := range state.diff {
			file := entry
			selected := file.Path == state.diffPath
			row := asButton(ui.Row()).Label("Show the changes of "+file.Path).Current(current(selected)).Style(
				s.Width(s.Fill), s.Height(24), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.Radius(4), s.Padding(0, 4),
				s.Background(func() s.Color {
					if selected {
						return m.pal.Get().Active
					}
					return s.Transparent
				}),
			).OnClick(func() {
				state.diffPath = file.Path
				m.refresh()
			})
			row.Children(func() {
				ui.Text(file.Path).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
				ui.Text(fmt.Sprintf("+%d -%d", file.Added, file.Deleted)).Style(
					m.codeText(11, s.SingleLine(true)), s.NoShrink(true), s.TextColor(m.tok("textMuted")),
				)
			})
		}
	})
	file, ok := state.prDiffFile()
	if !ok {
		return
	}
	m.prDiffView(file)
}

// prDiffFile is the file whose changes the panel shows.
func (s *prFlowState) prDiffFile() (workspace.PRFileDiff, bool) {
	for _, file := range s.diff {
		if file.Path == s.diffPath {
			return file, true
		}
	}
	return workspace.PRFileDiff{}, false
}

// prDiffView draws the changes of one file of a pull request in the diff
// viewer, in the layout the editor is set to.
func (m *Model) prDiffView(file workspace.PRFileDiff) {
	pal := m.pal.Get()
	language := editor.LanguageFor(file.Path)
	before, after := editor.NewBuffer(file.Old), editor.NewBuffer(file.New)
	before.SetLanguage(language)
	after.SetLanguage(language)
	state := &editor.DiffState{Wrap: true, Old: before, New: after, Theme: pal.EditorTheme(pal.UITheme(), m.shell.TokenRules()), Font: m.editorFont()}
	if m.shell.Deck().Editor().DiffLayout() == deck.DiffLayoutUnified {
		state.Layout = editor.DiffUnified
	} else {
		state.Layout = editor.DiffSplit
	}
	editor.DiffView(state).Label("Changes of "+file.Path).Style(s.Width(s.Fill), s.Height(280))
}

// prDetailReview sends a comment, an approval or a request for changes.
func (m *Model) prDetailReview(state *prFlowState, detail workspace.PRDetail) {
	m.prSection("Review")
	state.reviewArea = m.prTextArea(state.review, 2, 5, "Review comment", "Say what you think, or what to change").
		OnFocus(func(in bool) {
			if !in {
				m.showWaitingPRDetailSoon(state)
			}
		})
	state.reviewSize = state.reviewArea.Size()
	if state.reviewErr != nil {
		m.prErrorBlock("The review did not go through", state.reviewErr, "")
	}
	if state.reviewing[detail.Number] {
		ui.Text(m.tDyn("Talking to GitHub...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		m.textButtonDyn(m.tDyn("Comment"), func() bool { return false }, func() {
			m.sendPRReview(state, detail.Number, workspace.ReviewComment)
		}).Label("Send the comment")
		m.textButtonDyn(m.tDyn("Approve"), func() bool { return false }, func() {
			m.sendPRReview(state, detail.Number, workspace.ReviewApprove)
		}).Label("Approve this pull request")
		m.textButtonDyn(m.tDyn("Request changes"), func() bool { return false }, func() {
			m.sendPRReview(state, detail.Number, workspace.ReviewRequestChanges)
		}).Label("Request changes to this pull request")
	})
}

// sendPRReview sends one review through gh. GitHub refuses an approval of a
// pull request its author wrote, and the panel says so in those words.
func (m *Model) sendPRReview(state *prFlowState, number int, action workspace.PRReviewAction) {
	if state.acting[number] {
		return
	}
	root := state.root()
	if root == "" || number <= 0 || !state.alive(m) {
		return
	}
	if state.number != number || state.detail.Number != number {
		state.reviewErr = fmt.Errorf("pull request #%d is no longer the one on this page, so nothing was sent; open it again", number)
		m.refresh()
		return
	}
	text := state.review.Peek()
	switch action {
	case workspace.ReviewComment:
		if strings.TrimSpace(text) == "" {
			state.reviewErr = errors.New("a comment needs some words in it")
			m.refresh()
			return
		}
	case workspace.ReviewRequestChanges:
		if strings.TrimSpace(text) == "" {
			state.reviewErr = errors.New("requesting changes needs a comment that says what to change")
			m.refresh()
			return
		}
	}
	ws, shell := state.owner, m.prShell()
	state.acting[number] = true
	state.reviewing[number] = true
	state.reviewErr = nil
	state.notice = ""
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		err := workspace.ReviewPullRequest(ctx, shell, root, number, action, text)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			delete(state.acting, number)
			delete(state.reviewing, number)
			if err == nil {
				state.reviewSent(number, text)
				// A review can leave the list behind: read it again so the
				// review state of each pull request is the one GitHub holds now.
				m.loadPullRequestsFor(ws)
			}
			if !state.showsDetail(number) {
				// The answer belongs to the pull request it was sent for. Its
				// page is gone, so the list says what came of it, and the page
				// that took its place shows no word of it.
				state.addOutcome(m.prOutcome(number, m.tf("%s sent", reviewActionTitle(action)), m.tf("%s not sent", reviewActionTitle(action)), err))
				m.refresh()
				return
			}
			state.reviewErr = err
			if err == nil {
				state.notice = m.tf("Pull request #%d: %s sent.", number, reviewActionTitle(action))
				m.loadPRDetail(state, number)
			}
			m.showWaitingPRDetail(state)
			m.refresh()
		}
	})
}

// reviewActionTitle names one review in a sentence.
func reviewActionTitle(action workspace.PRReviewAction) string {
	switch action {
	case workspace.ReviewApprove:
		return "approval"
	case workspace.ReviewRequestChanges:
		return "request for changes"
	}
	return "comment"
}

// prDetailMerge offers the merge methods GitHub allows, asks once more, and
// merges only the head commit the panel showed.
func (m *Model) prDetailMerge(state *prFlowState, detail workspace.PRDetail) {
	m.prSection("Merge")
	for _, check := range detail.Checks {
		if check.Result() == "Failed" {
			checkName := check.Name
			ui.Text(func() string { return m.tf("Failed check · %s", checkName) }).Style(m.uiText(15, s.SingleLine(false)), s.TextColor(m.tok("signalRed")))
		}
	}
	if state.methodsErr != nil {
		m.prHint(m.tf("The merge methods of this repository could not be read: %s", prProblem(state.methodsErr)))
		return
	}
	methods := state.methods.Allowed()
	if len(methods) == 0 {
		m.prHint("This repository allows no merge method.")
		return
	}
	method := state.method
	if !state.methods.Allows(method) {
		method = methods[0]
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			for _, allowed := range methods {
				choice := allowed
				m.textButton(prMergeChoiceName(choice), func() bool { return method == choice }, func() {
					state.method = choice
					state.confirm = false
					m.refresh()
				}).Label("Merge with " + workspace.PRMergeTitle(choice))
			}
		})
		if detail.Conflicting() {
			m.prHint(m.tf("GitHub reports a conflict with %s. Resolve it in the branch before merging.", detail.BaseRefName))
		}
		if state.mergeErr != nil {
			m.prErrorBlock("The merge did not go through", state.mergeErr, "")
		}
		if state.merging[detail.Number] {
			ui.Text(m.tDyn("Merging on GitHub...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			return
		}
		if state.confirm {
			m.prMergeConfirm(state, detail, method)
			return
		}
		m.primaryButton(workspace.PRMergeTitle(method), func() {
			state.confirm = true
			state.mergeErr = nil
			m.refresh()
		})
	})
}

// prMergeChoiceName is the short name of one merge method, so the choice of a
// method reads apart from the button that merges.
func prMergeChoiceName(method workspace.PRMergeMethod) string {
	switch method {
	case workspace.MergeSquash:
		return "Squash"
	case workspace.MergeCommit:
		return "Merge"
	case workspace.MergeRebase:
		return "Rebase"
	}
	return string(method)
}

// prMergeConfirm asks once more, naming the pull request, the branch it goes
// into, how it is merged and the commit that is.
func (m *Model) prMergeConfirm(state *prFlowState, detail workspace.PRDetail, method workspace.PRMergeMethod) {
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(6), s.Padding(8, 10), s.Radius(cornerControl),
		s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
	).Children(func() {
		ui.Text(func() string {
			return m.tf("Merge #%d %q into %s with %s?", detail.Number, detail.Title, detail.BaseRefName, strings.ToLower(m.t(workspace.PRMergeTitle(method))))
		}).Style(
			m.uiText(12, s.FontWeight(s.Semibold), s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")),
		)
		m.prHint(m.tf("GitHub merges it only while the head commit is still %s.", shortSHA(detail.HeadRefOID)))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			m.primaryButton("Confirm merge", func() { m.mergePullRequest(state, detail, method) }).Label("Confirm merge")
			m.textButtonDyn(m.tDyn("Cancel"), func() bool { return false }, func() {
				state.confirm = false
				m.showWaitingPRDetail(state)
				m.refresh()
			}).Label("Cancel the merge")
		})
	})
}

// mergePullRequest merges the pull request the panel shows, at the head commit
// the screen showed.
func (m *Model) mergePullRequest(state *prFlowState, detail workspace.PRDetail, method workspace.PRMergeMethod) {
	if state.acting[detail.Number] {
		return
	}
	root := state.root()
	if root == "" || detail.Number <= 0 || !state.alive(m) {
		return
	}
	if state.number != detail.Number || state.detail.Number != detail.Number || state.detail.HeadRefOID != detail.HeadRefOID {
		state.confirm = false
		state.mergeErr = fmt.Errorf("pull request #%d is no longer the one this page showed, so nothing was merged; reload it first", detail.Number)
		m.refresh()
		return
	}
	if err := workspace.ValidCommitSHA(detail.HeadRefOID); err != nil {
		state.confirm = false
		state.mergeErr = fmt.Errorf("%w. Reload the pull request before merging.", err)
		m.refresh()
		return
	}
	ws, shell := state.owner, m.prShell()
	number, head, choice := detail.Number, detail.HeadRefOID, method
	state.acting[number] = true
	state.merging[number] = true
	state.mergeErr = nil
	m.refresh()
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		err := workspace.MergePullRequest(ctx, shell, root, number, choice, head)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			delete(state.acting, number)
			delete(state.merging, number)
			if !state.showsDetail(number) {
				// A page the user opened meanwhile is never told about this
				// merge: the list is.
				state.addOutcome(m.prOutcome(number, m.tf("merged with %s", strings.ToLower(workspace.PRMergeTitle(choice))), m.t("not merged"), err))
				if err == nil {
					m.loadPullRequestsFor(ws)
				}
				m.refresh()
				return
			}
			state.mergeErr = err
			state.confirm = false
			if err == nil {
				state.notice = m.tf("Pull request #%d merged with %s.", number, strings.ToLower(workspace.PRMergeTitle(choice)))
				m.loadPullRequestsFor(ws)
				m.loadPRDetail(state, number)
			}
			m.showWaitingPRDetail(state)
			m.refresh()
		}
	})
}

// openPRCreate shows the form that opens a pull request and reads the
// repository it works in.
func (m *Model) openPRCreate(state *prFlowState) {
	state.view = prViewCreate
	state.outcomes = nil
	// The form starts a flow of its own: the branch and the commit of a run
	// that stopped before belong to the words it held, not to these. A flow of
	// an earlier visit that still runs keeps its step on the screen.
	state.createGen++
	state.run = workspace.PRCreateRun{}
	state.runPlan = ""
	state.err = nil
	if !state.busy {
		state.step = ""
	}
	state.notice = ""
	state.reviewErr, state.mergeErr = nil, nil
	state.confirm = false
	// A commit that landed but whose push failed takes its files off the
	// changed list. Read it again, so the next try does not send files that no
	// longer have a change and can retry the push of what is still there.
	m.reloadChangedFilesFor(state.owner)
	m.loadPRRepository(state)
	m.refresh()
}

// loadPRRepository reads the branch and the remote the form needs: on the
// default branch the flow makes a new branch, on a branch of its own it commits
// where it is.
func (m *Model) loadPRRepository(state *prFlowState) {
	root := state.root()
	if root == "" || !state.alive(m) {
		state.repoErr = errors.New("open a project folder first")
		state.repoRead = true
		return
	}
	if state.repoBusy {
		return
	}
	ws, shell := state.owner, m.prShell()
	state.repoBusy = true
	state.repoErr = nil
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		repo, err := workspace.ReadRepository(ctx, shell, root)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			state.repoBusy = false
			state.repoRead = true
			state.repo, state.repoErr = repo, err
			if ws == m.ws {
				m.refresh()
			}
		}
	})
}

// pullRequestCreatePane is the form that turns the changed files into a pull
// request: what to commit, the branch, the pull request itself.
func (m *Model) pullRequestCreatePane(state *prFlowState) {
	m.prBar("Create pull request", func() {
		state.view = prViewList
		// The form the user leaves is done with: a next visit starts a flow of
		// its own instead of carrying this branch and this commit.
		state.createGen++
		state.run = workspace.PRCreateRun{}
		state.runPlan = ""
		state.err = nil
		m.refresh()
	}, "Back to the pull request list", nil)
	ui.ScrollView().Label("Create a pull request").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Padding(12), s.Gap(12)).Children(func() {
			m.prOutcomeBlocks(state)
			if state.repoErr != nil {
				m.prErrorBlock("This folder can not open a pull request yet", state.repoErr, "")
			} else if state.repoBusy {
				ui.Text(m.tDyn("Reading the repository...")).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			}
			m.prCreateFiles(state)
			m.prSection("Commit message")
			m.prTextArea(state.message, 2, 5, "Commit message", "Describe the change")
			m.prCreateBranch(state)
			m.prSection("Base branch")
			ui.TextInput(state.base).Label("Base branch").Placeholder(state.repo.DefaultBranch).Style(m.prFieldStyle())
			if state.repoRead && state.repoErr == nil && !state.repo.DefaultKnown {
				m.prHint("Name the branch the pull request goes into: the default branch of this repository could not be read.")
			} else {
				m.prHint("An empty base branch goes to the branch the repository is checked out on by default.")
			}
			m.prSection("Title")
			ui.TextInput(state.title).Label("Pull request title").Placeholder(m.tDyn("A short title")).Style(m.prFieldStyle())
			m.prSection("Description")
			m.prTextArea(state.body, 3, 8, "Pull request description", "What changes and why")
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(m.tDyn("Open as a draft")).Style(m.uiText(12, s.Grow(1), s.MinWidth(0), s.SingleLine(true)), s.TextColor(m.tok("textSecondary")))
				ui.Dynamic(func() {
					on := state.draft.Get()
					label := "Off"
					if on {
						label = "On"
					}
					asSwitch(m.textButton(label, func() bool { return on }, func() {
						state.draft.Set(!state.draft.Peek())
						m.refresh()
					}), func() bool { return on }).Label("Open as a draft")
				})
			})
			if state.err != nil {
				step, _ := workspace.FailedStep(state.err)
				m.prErrorBlock("The pull request could not be opened", state.err, step)
			}
			if state.busy {
				ui.Text(func() string {
					return m.tf("Step %d of %d: %s", workspace.PRStepNumber(state.step), len(workspace.PRSteps), m.t(workspace.PRStepTitle(state.step)))
				}).Style(
					m.uiText(12, s.SingleLine(false), s.MinWidth(0)), s.TextColor(m.tok("textSecondary")),
				)
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				m.primaryButton("Create pull request", func() { m.createPullRequest(state) }).Label("Create pull request")
			})
		})
	})
}

// prCreateFiles lists the changed files with a mark on each one that goes into
// the commit. A working tree with nothing to commit says so and skips the
// commit.
func (m *Model) prCreateFiles(state *prFlowState) {
	m.prSection("Changes to commit")
	changed := state.changedFiles()
	if len(changed) == 0 {
		m.prHint("No uncommitted changes. The flow opens the pull request without a commit.")
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for _, entry := range changed {
			item := entry
			sig := state.prInclude(item.Path)
			row := asButton(ui.Row()).Label("Include "+item.Path).Checked(func() bool { return sig.Peek() }).Style(
				s.Width(s.Fill), s.Height(24), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.Radius(4), s.Padding(0, 4),
			).OnClick(func() {
				sig.Set(!sig.Peek())
				m.refresh()
			})
			row.Children(func() {
				ui.Box().Style(
					s.Width(12), s.Height(12), s.NoShrink(true), s.Radius(3), s.BorderWidth(1),
					s.BorderColor(m.tok("borderDefault")), s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color {
						if sig.Peek() {
							return m.pal.Get().Honey
						}
						return s.Transparent
					}),
				).Children(func() {
					if sig.Peek() {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(2), s.Background(m.tok("bgSurface")))
					}
				})
				ui.Text(item.Path).Style(m.codeText(11, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
				ui.Text(item.Status.Badge()).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			})
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		m.textButtonDyn(m.tDyn("All"), func() bool { return false }, func() { m.prSelectAll(state, true) }).Label("Select every changed file")
		m.textButtonDyn(m.tDyn("None"), func() bool { return false }, func() { m.prSelectAll(state, false) }).Label("Choose no changed file")
		ui.Text(func() string { return m.tf("%d of %d chosen", m.prChosen(state), len(state.changedFiles())) }).Style(
			m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
		)
	})
}

// prCreateBranch names the branch the work goes to: the one the repository sits
// on, or a new one the flow makes out of the title of the pull request.
func (m *Model) prCreateBranch(state *prFlowState) {
	m.prSection("Branch")
	if state.repoRead && state.repoErr == nil && !state.repo.OnDefaultBranch() {
		ui.Text(state.repo.Current).Style(m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textPrimary")))
		m.prHint("The commit and the push go to this branch. When the remote says it is the default branch, the flow makes a new one instead.")
		return
	}
	ui.TextInput(state.branch).Label("Branch name").Placeholder(workspace.BranchFromTitle(state.title.Peek())).Style(m.prFieldStyle())
	ui.Dynamic(func() {
		name := strings.TrimSpace(state.branch.Get())
		if name == "" {
			name = workspace.BranchFromTitle(state.title.Get())
		}
		ui.Text(func() string { return m.tf("New branch: %s", name) }).Style(m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")))
	})
	if state.repoRead && state.repoErr == nil && !state.repo.DefaultKnown {
		m.prHint("The default branch of this repository could not be read, so the flow never commits to the branch it finds: it makes a new branch.")
	}
}

// createPullRequest runs the flow that takes the changed files to an open pull
// request. The form keeps its words when a step fails and the next try carries
// on at that step, without repeating the commit that already landed.
func (m *Model) createPullRequest(state *prFlowState) {
	if state.busy {
		return
	}
	root := state.root()
	if root == "" || !state.alive(m) {
		state.err = errors.New("open a project folder first")
		m.refresh()
		return
	}
	request := m.prCreateRequest(state, root)
	if plan := prRunPlan(request); plan != state.runPlan {
		// The form changed since the run stopped: the branch and the commit of
		// that run answer another form, so this one starts at the beginning.
		state.run = workspace.PRCreateRun{}
		state.runPlan = plan
	}
	run := state.run.Clone()
	ws, shell, post := state.owner, m.prShell(), m.post
	gen, sent := state.createGen, prFormWords(state)
	state.busy = true
	state.err = nil
	state.notice = ""
	state.step = workspace.StepInspect
	report := func(step workspace.PRStep) {
		apply := func() {
			if !m.workspaceAlive(ws) {
				return
			}
			state.step = step
			if ws == m.ws {
				m.refresh()
			}
		}
		if post == nil {
			apply()
			return
		}
		post(apply)
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		result, err := workspace.CreatePullRequest(ctx, shell, request, run, report)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			state.busy = false
			state.step = ""
			if err == nil {
				// The words that were sent are done with. Words the user changed
				// since then belong to the next pull request.
				if prFormWords(state) == sent {
					m.resetPRCreateForm(state)
				}
				m.loadPullRequestsFor(ws)
			}
			if gen != state.createGen || state.view != prViewCreate {
				// The user left the form: what came of it is said on the list
				// and on the form, and the page they are on now stays the one
				// they opened.
				if err != nil {
					state.addOutcome(m.tf("The pull request could not be opened. %s", err.Error()))
				} else {
					state.addOutcome(m.tf("Pull request #%d is open for %s.", result.Number, result.Branch))
				}
				if state.view == prViewCreate {
					// The flow may have moved the repository to another branch.
					m.loadPRRepository(state)
				}
				m.refresh()
				return
			}
			state.run = *run
			state.err = err
			if err != nil {
				m.refresh()
				return
			}
			state.result = result
			state.run = workspace.PRCreateRun{}
			if result.Existing {
				state.notice = m.tf("Pull request #%d was already open for %s.", result.Number, result.Branch)
			}
			if result.Number > 0 {
				m.openPRDetail(state, result.Number)
			}
			m.refresh()
		}
	})
}

// prCreateRequest reads the form into what the flow sends.
func (m *Model) prCreateRequest(state *prFlowState, root string) workspace.PRCreateRequest {
	changed := state.changedFiles()
	files := make([]string, 0, len(changed))
	for _, entry := range changed {
		if sig := state.include[entry.Path]; sig != nil && !sig.Peek() {
			continue
		}
		files = append(files, entry.Path)
	}
	return workspace.PRCreateRequest{
		Root:    root,
		Files:   files,
		Message: strings.TrimSpace(state.message.Peek()),
		Branch:  strings.TrimSpace(state.branch.Peek()),
		Base:    strings.TrimSpace(state.base.Peek()),
		Title:   strings.TrimSpace(state.title.Peek()),
		Body:    state.body.Peek(),
		Draft:   state.draft.Peek(),
	}
}

// prRunPlan is the form the create flow reads, as one string. A form whose
// files, branch, base or title differ from it answers a different run.
func prRunPlan(req workspace.PRCreateRequest) string {
	var plan strings.Builder
	fields := append(append([]string{}, req.Files...), req.Branch, req.Base, req.Title)
	for _, field := range fields {
		fmt.Fprintf(&plan, "%d:%s", len(field), field)
	}
	return plan.String()
}

// prFormWords is everything the user can change in the create form, as one
// string. The changed files themselves stay out of it: a commit takes them off
// the list without the user touching the form.
func prFormWords(state *prFlowState) string {
	left := make([]string, 0, len(state.include))
	for path, sig := range state.include {
		if !sig.Peek() {
			left = append(left, path)
		}
	}
	slices.Sort(left)
	return fmt.Sprintf("%q", append(left,
		state.title.Peek(), state.message.Peek(), state.branch.Peek(), state.base.Peek(), state.body.Peek(),
		fmt.Sprint(state.draft.Peek()),
	))
}

// resetPRCreateForm clears the form after a pull request opened, and chooses
// every file again for the next one.
func (m *Model) resetPRCreateForm(state *prFlowState) {
	state.title.Set("")
	state.message.Set("")
	state.branch.Set("")
	state.base.Set("")
	state.body.Set("")
	state.draft.Set(false)
	for _, sig := range state.include {
		sig.Set(true)
	}
}
