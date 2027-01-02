package studio

import (
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// steerState is the steering request of the open conversation while it is on
// its way to the daemon, so a second click never sends the same text twice.
type steerState struct {
	busy bool
}

// steerRunning reports whether the open session has an agent inside a turn the
// window can steer right now.
func (m *Model) steerRunning() bool {
	if m.mode != ModeLive || m.live.link == nil {
		return false
	}
	session := m.run.session
	return session != "" && m.run.run.SessionID == session && m.run.run.Status.Busy()
}

// steerRunID names the turn a steering message must reach, when the window
// knows it. A session that is still starting its turn has none yet, so the
// message is queued for that turn instead of pinning an empty run.
func (m *Model) steerRunID() string {
	if m.run.run.Turn == nil {
		return ""
	}
	return strings.TrimSpace(m.run.run.Turn.ID)
}

// steerSupportsInFlight reports whether the running session's agent supports
// native in-flight steering (such as WorkBee). Providers without native steer
// support queue the message to run after the current turn finishes.
func (m *Model) steerSupportsInFlight() bool {
	if m.run.run.SupportsSessionSteer {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(m.run.run.Agent), "workbee")
}

// steerButtonLabel returns the short composer button label matching the active
// provider's steering capability.
func (m *Model) steerButtonLabel() string {
	if m.steerSupportsInFlight() {
		return m.t("Steer")
	}
	return m.t("Queue")
}

// steerButtonActionLabel returns the accessible label for the steer/queue
// button.
func (m *Model) steerButtonActionLabel() string {
	if m.steerSupportsInFlight() {
		return m.t("Steer running turn")
	}
	return m.t("Queue for next turn")
}

// steerButtonTooltip explains whether the message redirects the active turn
// immediately or queues after it completes.
func (m *Model) steerButtonTooltip() string {
	if m.steerSupportsInFlight() {
		return m.t("Redirect the running turn immediately")
	}
	return m.t("Queue to send after the current turn finishes")
}

// steerAvailable reports whether the composer offers the one-click steer/queue
// action: the agent is working and the draft carries words to hand it.
func (m *Model) steerAvailable() bool {
	if !m.steerRunning() || m.stream == nil || m.composerDraft == nil {
		return false
	}
	return strings.TrimSpace(m.composerDraft.Peek()) != ""
}

// steerComposer hands the draft to the running turn without stopping it.
//
// The message travels as session.steer in the in_flight mode so the agent picks
// it up before its next model request. A daemon that predates session.steer
// answers method-not-found, which degrades to sending the text as a normal
// message instead of losing what the user wrote.
func (m *Model) steerComposer() {
	if m.mode != ModeLive || m.live.link == nil || m.stream == nil || m.stream.steer.busy {
		return
	}
	if m.composerPreparing() {
		m.composerNotice.Set(m.t("The images are still being prepared."))
		m.refresh()
		return
	}
	text := strings.TrimSpace(m.composerDraft.Peek())
	if text == "" || !m.steerRunning() {
		return
	}
	if len(text) > protocol.MaxSteerTextBytes {
		m.composerNotice.Set(m.tf("The steer message must be at most %d bytes.", protocol.MaxSteerTextBytes))
		m.refresh()
		return
	}
	if !m.steerSupportsInFlight() {
		// Providers without native in-flight steering queue the message via
		// session.send so the running turn finishes without being interrupted.
		m.composerNotice.Set(m.t("The steer message was queued for the next turn."))
		m.setComposerDraft("")
		m.sendMessage(text)
		m.refresh()
		return
	}
	sessionID := m.run.session
	req := protocol.SteerRequest{
		SessionID: sessionID,
		RunID:     m.steerRunID(),
		Text:      text,
		Mode:      protocol.SteerDeliveryInFlight,
	}
	if req.RunID == "" {
		// The turn has not named its run yet, so the text waits for it.
		req.Mode = protocol.SteerDeliveryQueued
	}
	if err := req.Validate(); err != nil {
		m.composerNotice.Set(m.tf("The steer message could not be sent: %s", sentence(err)))
		m.refresh()
		return
	}
	m.stream.steer.busy = true
	m.composerNotice.Set("")
	m.setComposerDraft("")
	m.refresh()
	link := m.live.link
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		result, err := link.SteerSession(ctx, req)
		return func() {
			m.stream.steer.busy = false
			switch {
			case daemonlink.IsMethodNotFound(err):
				// An older daemon has no steering: deliver the text as a normal
				// message so nothing typed is lost.
				m.composerNotice.Set(m.t("The background service does not support steering yet. The message was sent normally."))
				m.sendMessage(text)
			case err != nil:
				m.restoreDraft(text)
				m.composerNotice.Set(m.tf("The steer message could not be sent: %s", sentence(err)))
			case !result.Accepted:
				m.restoreDraft(text)
				reason := strings.TrimSpace(result.Reason)
				if reason == "" {
					m.composerNotice.Set(m.t("The agent did not take the steer message."))
				} else {
					m.composerNotice.Set(m.tf("The steer message was not accepted: %s", startSentence(reason)))
				}
			case result.Mode == protocol.SteerDeliveryInFlight:
				m.composerNotice.Set(m.t("The running turn took the steer message."))
			default:
				m.composerNotice.Set(m.t("The steer message was queued for the next turn."))
			}
			m.refresh()
		}
	})
}

// mergeTrainState is the merge train surface of one pull request panel: the
// snapshot the daemon answered, whether the daemon serves the group at all and
// the pull requests whose action is on its way.
type mergeTrainState struct {
	loaded    bool
	supported bool
	loading   bool
	// readAt is the LiveReloads counter the last read was started at, so a
	// pr.train.updated event asks for one fresh read and no more.
	readAt int
	// generation increases on every read or write so an older pr.train.status
	// response never overwrites a newer enqueue/cancel snapshot or read.
	generation uint64
	readGen    uint64
	appliedGen uint64
	snapshot   protocol.MergeTrainSnapshot
	err        error
	notice     string
	busy       map[int]bool
}

// mergeTrainItem returns the newest item of one pull request in the train: a
// pull request that re-entered the train keeps its terminal history before its
// active entry, so the last match is the one that counts.
func (s mergeTrainState) mergeTrainItem(number int) (protocol.MergeTrainItem, bool) {
	items := s.snapshot.Items
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].PullRequestNumber == number {
			return items[i], true
		}
	}
	return protocol.MergeTrainItem{}, false
}

// mergeTrainActive returns the active item of one pull request, if it rides the
// train right now.
func (s mergeTrainState) mergeTrainActive(number int) (protocol.MergeTrainItem, bool) {
	item, ok := s.mergeTrainItem(number)
	if !ok || item.State.IsTerminal() {
		return protocol.MergeTrainItem{}, false
	}
	return item, true
}

// mergeTrainCounts counts the items of the train by the place they hold.
func (s mergeTrainState) mergeTrainCounts() (inFlight, queued, merged, failed int) {
	for _, item := range s.snapshot.Items {
		switch {
		case item.State.IsInFlight():
			inFlight++
		case item.State == protocol.MergeTrainStateQueued:
			queued++
		case item.State == protocol.MergeTrainStateMerged:
			merged++
		case item.State.IsFailure():
			failed++
		}
	}
	return inFlight, queued, merged, failed
}

// mergeTrainLabel is the translated state label of one item.
func (m *Model) mergeTrainLabel(state protocol.MergeTrainItemState) string {
	switch state {
	case protocol.MergeTrainStateQueued:
		return m.t("Queued")
	case protocol.MergeTrainStateRebasing:
		return m.t("Rebasing")
	case protocol.MergeTrainStateTesting:
		return m.t("Testing")
	case protocol.MergeTrainStateMerging:
		return m.t("Merging")
	case protocol.MergeTrainStateMerged:
		return m.t("Merged")
	case protocol.MergeTrainStateConflict:
		return m.t("Conflict")
	case protocol.MergeTrainStateChecksFailed:
		return m.t("Checks failed")
	case protocol.MergeTrainStateScopeViolation:
		return m.t("Scope violation")
	case protocol.MergeTrainStateCanceled:
		return m.t("Canceled")
	default:
		return string(state)
	}
}

// mergeTrainToken is the palette token of one item state.
func mergeTrainToken(state protocol.MergeTrainItemState) string {
	switch {
	case state == protocol.MergeTrainStateMerged:
		return "statusSuccess"
	case state.IsFailure():
		return "signalRed"
	case state.IsTerminal():
		return "textMuted"
	case state.IsInFlight():
		return "statusReview"
	default:
		return "textMuted"
	}
}

// mergeTrainReason explains a failed or cancelled item in the words of the
// person who meets it.
func (m *Model) mergeTrainReason(item protocol.MergeTrainItem, baseBranch string) string {
	reason := strings.TrimSpace(item.Reason)
	switch item.State {
	case protocol.MergeTrainStateConflict:
		base := strings.TrimSpace(baseBranch)
		if base == "" {
			return m.t("Conflicts with the base branch. Rebase and resolve the conflicts, then enqueue it again.")
		}
		return m.tf("Conflicts with %s. Rebase and resolve the conflicts, then enqueue it again.", base)
	case protocol.MergeTrainStateChecksFailed:
		if reason == "" {
			return m.t("Checks failed after the rebase.")
		}
		return m.tf("Checks failed after the rebase: %s", reason)
	case protocol.MergeTrainStateScopeViolation:
		if violations := strings.Join(item.ScopeViolations, ", "); violations != "" {
			return m.tf("Touches files outside its declared scope: %s", violations)
		}
		if reason != "" {
			return m.tf("Touches files outside its declared scope: %s", reason)
		}
		return m.t("Touches files outside its declared scope.")
	case protocol.MergeTrainStateCanceled:
		if reason != "" {
			return m.tf("Canceled: %s", reason)
		}
		return m.t("Canceled")
	default:
		if reason != "" {
			return m.tf("Merge train item failed: %s", reason)
		}
		return ""
	}
}

// showMergeTrain reads the merge train when the panel opens and again after a
// daemon event landed since the last read, so a pr.train.updated event moves the
// surface without a poll. The window reads nothing while the panel is away.
func (m *Model) showMergeTrain(state *prFlowState) {
	if m.mode != ModeLive || m.live.link == nil || state == nil || state.train.loading {
		return
	}
	reloads := m.LiveReloads()
	if state.train.readAt < reloads || (!state.train.loaded && state.train.readAt == 0) {
		state.train.readAt = reloads
		m.readMergeTrain(state)
	}
}

// readMergeTrain asks the daemon for the merge train. An older daemon that
// answers method-not-found is reported as unsupported instead of as a failure,
// so the pull request surface degrades quietly.
func (m *Model) readMergeTrain(state *prFlowState) {
	if m.mode != ModeLive || m.live.link == nil || state.train.loading {
		return
	}
	link := m.live.link
	state.train.loading = true
	state.train.generation++
	gen := state.train.generation
	state.train.readGen = gen
	ws := state.owner
	params := daemonlink.PRTrainStatusParams{
		TrainID:    strings.TrimSpace(state.train.snapshot.TrainID),
		BaseBranch: strings.TrimSpace(state.train.snapshot.BaseBranch),
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		report, err := link.MergeTrainStatus(ctx, params)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			if gen == state.train.readGen {
				state.train.loading = false
			}
			// Ignore a status response that predates a newer read or mutation
			// so an in-flight or completed enqueue/cancel is never clobbered.
			if gen < state.train.generation || gen < state.train.appliedGen {
				m.refresh()
				return
			}
			state.train.appliedGen = gen
			state.train.loaded = true
			switch {
			case err != nil:
				state.train.err = err
			default:
				state.train.err = nil
				state.train.supported = report.Supported
				if report.Supported {
					state.train.snapshot = report.Snapshot
				}
			}
			m.refresh()
		}
	})
}

// enqueueMergeTrain asks the train to land one pull request. The answer is the
// train as it stands afterwards, so the panel moves at once.
func (m *Model) enqueueMergeTrain(state *prFlowState, pr workspace.PullRequest) {
	if m.mode != ModeLive || m.live.link == nil || state == nil || pr.Number <= 0 || state.train.busy[pr.Number] {
		return
	}
	if state.train.busy == nil {
		state.train.busy = map[int]bool{}
	}
	state.train.busy[pr.Number] = true
	state.train.generation++
	gen := state.train.generation
	state.train.notice = ""
	m.refresh()
	req := daemonlink.PRTrainEnqueueRequest{
		TrainID:    state.train.snapshot.TrainID,
		BaseBranch: state.train.snapshot.BaseBranch,
		PullRequests: []daemonlink.PRTrainEnqueueItem{{
			PullRequestNumber: pr.Number,
			BranchName:        pr.HeadRefName,
			Title:             pr.Title,
			Author:            pr.Author.Login,
		}},
	}
	link := m.live.link
	ws := state.owner
	number := pr.Number
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		snapshot, err := link.PRTrainEnqueue(ctx, req)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			delete(state.train.busy, number)
			switch {
			case daemonlink.IsMethodNotFound(err):
				if gen >= state.train.appliedGen {
					state.train.appliedGen = gen
					state.train.loaded = true
					state.train.supported = false
				}
			case err != nil:
				state.train.notice = m.tf("Pull request #%d could not join the merge train: %s", number, sentence(err))
			default:
				if gen >= state.train.appliedGen {
					state.train.appliedGen = gen
					state.train.loaded = true
					state.train.err = nil
					state.train.supported = true
					state.train.snapshot = snapshot
				}
				state.train.notice = m.tf("Pull request #%d joined the merge train.", number)
			}
			m.refresh()
		}
	})
}

// cancelMergeTrain withdraws one pull request from the train.
func (m *Model) cancelMergeTrain(state *prFlowState, number int) {
	if m.mode != ModeLive || m.live.link == nil || state == nil || number <= 0 || state.train.busy[number] {
		return
	}
	if state.train.busy == nil {
		state.train.busy = map[int]bool{}
	}
	state.train.busy[number] = true
	state.train.generation++
	gen := state.train.generation
	state.train.notice = ""
	m.refresh()
	req := daemonlink.PRTrainCancelRequest{
		TrainID:           state.train.snapshot.TrainID,
		BaseBranch:        state.train.snapshot.BaseBranch,
		PullRequestNumber: number,
	}
	link := m.live.link
	ws := state.owner
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(state.ctl, prTimeout)
		defer cancel()
		snapshot, err := link.PRTrainCancel(ctx, req)
		return func() {
			if !m.workspaceAlive(ws) {
				return
			}
			delete(state.train.busy, number)
			switch {
			case daemonlink.IsMethodNotFound(err):
				if gen >= state.train.appliedGen {
					state.train.appliedGen = gen
					state.train.loaded = true
					state.train.supported = false
				}
			case err != nil:
				state.train.notice = m.tf("Pull request #%d could not leave the merge train: %s", number, sentence(err))
			default:
				if gen >= state.train.appliedGen {
					state.train.appliedGen = gen
					state.train.loaded = true
					state.train.err = nil
					state.train.supported = true
					state.train.snapshot = snapshot
				}
				state.train.notice = m.tf("Pull request #%d left the merge train.", number)
			}
			m.refresh()
		}
	})
}

// mergeTrainSection draws the merge train of the pull request panel: the batch
// status, the queued pull requests with their state and conflict hints, and the
// one-click actions to enqueue and withdraw.
func (m *Model) mergeTrainSection(state *prFlowState) {
	if m.mode != ModeLive || m.live.link == nil || state == nil {
		return
	}
	train := &state.train
	if train.loaded && !train.supported {
		ui.Text(m.t("Merge train is not available on this background service.")).Style(
			m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
		)
		return
	}
	if train.loading && !train.loaded {
		ui.Text(m.t("Loading merge train...")).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")),
		)
		return
	}
	if train.err != nil {
		m.prErrorBlock("Merge train unavailable", train.err, "")
		return
	}
	if !train.loaded {
		return
	}
	snapshot := train.snapshot
	base := strings.TrimSpace(snapshot.BaseBranch)
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(8), s.Padding(10), s.Radius(cornerCard),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.t("Merge train")).Style(
				m.uiText(12, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))),
			)
			if base != "" {
				ui.Text(m.tf("Base branch %s", base)).Style(
					m.metaText(), s.Shrink(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(m.tok("textMuted")),
				)
			}
			ui.Text(m.tf("Batch size %d", snapshot.Policy.MaxBatchSize)).Style(
				m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")),
			)
		})
		if notice := strings.TrimSpace(train.notice); notice != "" {
			m.prNoticeBlock(notice)
		}
		inFlight, queued, merged, failed := train.mergeTrainCounts()
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.tf("%d in flight, %d queued, %d merged", inFlight, queued, merged)).Style(
				m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
			)
			if failed > 0 {
				ui.Text(m.tf("%d failed", failed)).Style(
					m.metaText(), s.NoShrink(true), s.TextColor(m.tok("signalRed")),
				)
			}
		})
		if len(snapshot.Items) == 0 {
			ui.Text(m.t("No pull requests in the merge train.")).Style(
				m.metaText(), s.SingleLine(false), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
			)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			for _, listed := range snapshot.Items {
				item := listed
				m.mergeTrainItemRow(state, item, base)
			}
		})
	})
}

// mergeTrainItemRow draws one pull request of the train: its state, its branch
// and the reason a failed or cancelled item left, with the withdraw action
// while the item is still active.
func (m *Model) mergeTrainItemRow(state *prFlowState, item protocol.MergeTrainItem, baseBranch string) {
	number := item.PullRequestNumber
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = item.BranchName
	}
	if title == "" {
		title = fmt.Sprintf("#%d", number)
	}
	ui.Column().Label(m.tf("Merge train item #%d", number)).Style(
		s.Width(s.Fill), s.Gap(2), s.Padding(8, 8), s.Radius(cornerControl),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("#%d", number)).Style(
				m.codeText(11, s.SingleLine(true)), s.FontWeight(s.Bold), s.NoShrink(true), s.TextColor(m.tok("textSecondary")),
			)
			ui.Text(title).Style(
				m.uiText(12), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(m.tok("textPrimary")),
			)
			m.conversationChip(m.mergeTrainLabel(item.State), mergeTrainToken(item.State))
			if !item.State.IsTerminal() {
				busy := state.train.busy[number]
				action := m.textButtonDyn(m.tDyn("Remove"), func() bool { return false }, func() {
					m.cancelMergeTrain(state, number)
				})
				action.Label(m.tf("Remove pull request #%d from the merge train", number))
				if busy {
					action.Disabled(true)
				}
			}
		})
		if item.BranchName != "" && item.BranchName != title {
			ui.Text(item.BranchName).Style(
				m.codeText(11, s.SingleLine(true)), s.MinWidth(0), s.TextColor(m.tok("textMuted")),
			)
		}
		if reason := m.mergeTrainReason(item, baseBranch); reason != "" {
			ui.Text(reason).Style(
				m.uiText(11, s.SingleLine(false), s.MinWidth(0)),
				s.TextColor(m.tok(mergeTrainToken(item.State))),
			)
		}
	})
}

// mergeTrainPRCardAction draws the one-click enqueue action of one open pull
// request, or the chip that says it already rides the train.
func (m *Model) mergeTrainPRCardAction(state *prFlowState, pr workspace.PullRequest) {
	if m.mode != ModeLive || m.live.link == nil || state == nil {
		return
	}
	if !state.train.loaded || !state.train.supported {
		return
	}
	ui.Row().Style(s.Padding(2, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
		if _, active := state.train.mergeTrainActive(pr.Number); active {
			m.conversationChip(m.t("In merge train"), "statusReview")
			return
		}
		busy := state.train.busy[pr.Number]
		label := m.tf("Enqueue PR #%d", pr.Number)
		button := m.textButtonDyn(func() string { return label }, func() bool { return !busy }, func() {
			m.enqueueMergeTrain(state, pr)
		})
		button.Label(m.tf("Enqueue pull request #%d in the merge train", pr.Number))
		if busy {
			button.Disabled(true)
		}
	})
}

// mergeTrainDetailSection shows the state of the open pull request inside the
// merge train and the one-click action to enqueue or withdraw it.
func (m *Model) mergeTrainDetailSection(state *prFlowState, detail workspace.PRDetail) {
	if m.mode != ModeLive || m.live.link == nil || state == nil || detail.Number <= 0 {
		return
	}
	if !state.train.loaded || !state.train.supported {
		return
	}
	m.prSection("Merge train")
	item, listed := state.train.mergeTrainItem(detail.Number)
	if !listed {
		m.prHint("This pull request is not in the merge train.")
		m.mergeTrainDetailEnqueue(state, detail)
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			m.conversationChip(m.mergeTrainLabel(item.State), mergeTrainToken(item.State))
			ui.Row().Style(s.Grow(1), s.MinWidth(0))
			if !item.State.IsTerminal() {
				busy := state.train.busy[detail.Number]
				action := m.textButtonDyn(m.tDyn("Remove"), func() bool { return false }, func() {
					m.cancelMergeTrain(state, detail.Number)
				})
				action.Label(m.tf("Remove pull request #%d from the merge train", detail.Number))
				if busy {
					action.Disabled(true)
				}
			}
		})
		if reason := m.mergeTrainReason(item, state.train.snapshot.BaseBranch); reason != "" {
			ui.Text(reason).Style(
				m.uiText(11, s.SingleLine(false), s.MinWidth(0)),
				s.TextColor(m.tok(mergeTrainToken(item.State))),
			)
		}
		if item.State.IsTerminal() {
			m.mergeTrainDetailEnqueue(state, detail)
		}
	})
}

// mergeTrainDetailEnqueue draws the enqueue button of the open pull request.
func (m *Model) mergeTrainDetailEnqueue(state *prFlowState, detail workspace.PRDetail) {
	if state.train.loaded && !state.train.supported {
		return
	}
	busy := state.train.busy[detail.Number]
	label := m.tf("Enqueue PR #%d", detail.Number)
	button := m.textButtonDyn(func() string { return label }, func() bool { return !busy }, func() {
		m.enqueueMergeTrain(state, workspace.PullRequest{
			Number:      detail.Number,
			Title:       detail.Title,
			HeadRefName: detail.HeadRefName,
			BaseRefName: detail.BaseRefName,
		})
	})
	button.Label(m.tf("Enqueue pull request #%d in the merge train", detail.Number))
	if busy {
		button.Disabled(true)
	}
}
