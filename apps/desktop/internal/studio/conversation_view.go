package studio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	pathpkg "path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	studioconv "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/conversation"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Stream layout metrics.
const (
	conversationStreamPadding = 18
	conversationStreamSide    = 24
	conversationStreamGap     = 16
	// conversationAvatar and the gap beside it make the gutter every entry
	// keeps free, so names, text, steps and cards share one left edge.
	conversationAvatar    = 36
	conversationAvatarGap = 12
	conversationGutter    = conversationAvatar + conversationAvatarGap
	// conversationStepIcon and the gap beside it line the steps of a work
	// group up under its title.
	conversationStepIcon      = 14
	conversationStepGap       = 8
	conversationComposerInset = 16
	conversationComposerField = 78
	// conversationComposerLines is how far the composer grows before it
	// scrolls.
	conversationComposerLines = 8
	// conversationComposerHeight is the whole composer bar, which is what a
	// line the stage footer shows has to clear while the conversation view is
	// native.
	conversationComposerHeight = conversationComposerInset + conversationComposerField
	// conversationStatusInset is how far the stage footer line sits above the
	// composer, so an error never paints over the field the user is typing in.
	conversationStatusInset = conversationComposerHeight + 12
	// conversationJumpThreshold is how far above the tail the reader has to be
	// before the stream offers them a way back to the newest turn: a nudge of
	// the wheel is not a departure, reading the history is.
	conversationJumpThreshold = 24
	// conversationPageShare is how much of the screen one PageUp or PageDown of
	// the transcript moves, kept a little under a whole screen so the line the
	// reader was on stays in sight.
	conversationPageShare = 0.9
	// conversationThumbWidth and conversationThumbMin size the scrollbar of
	// the transcript: a slim bar, never shorter than a reader can find.
	conversationThumbWidth = 6
	conversationThumbMin   = 24
	// conversationThumbInset keeps the scrollbar off the edge of the stream.
	conversationThumbInset = 4
)

// genuiStudioActor names the desktop window in every action it raises. The
// daemon overwrites the actor with the authenticated principal, so this is only
// the label the event carries before the host answers it.
const genuiStudioActor = "studio"

// conversationStreamState is the window-side state of the native conversation
// stream: the sticky-bottom scroll position and the rendered view of every
// inline GenUI card.
//
// Both belong to the window and not to the transcript model, because both hold
// values the headless stage model never sees: a ui.Signal the layout binds to,
// and a pluginui.View built against the active theme palette.
type conversationStreamState struct {
	// offset is the distance between the bottom of the viewport and the bottom
	// of the stream, in DIPs. Zero means the stream follows the newest content.
	offset *ui.Signal[float32]

	mu    sync.Mutex
	cards map[string]*genuiCard
	// content and viewport are the boxes of the last build, so the post-frame
	// hook measures the transcript column and the clip it scrolls in.
	content  ui.Element
	viewport ui.Element
	// height and span are the content height and the viewport height of the
	// last frame. The stream can move as far as their difference.
	height float32
	span   float32
	// layout counts the frames that changed the measured height of the column
	// or the viewport, so the scrollbar of the stream repaints with them.
	layout uint64
	// decisions counts the local approval decisions the window itself edited,
	// so a card that painted a decision the host then refused rebuilds even
	// though its revision never moved.
	decisions uint64
	// steer holds the steering request of the running turn while it is on its
	// way, so a second click never sends the same text twice.
	steer steerState
	// expandedSteps tracks which work group steps are expanded in the
	// transcript, keyed by workgroupStepKey(groupID, index, step).
	expandedSteps map[string]bool
	// atMention holds the active @file autocomplete selection and dismissal
	// state for the composer without forcing transcript rebuilds.
	atRev       *ui.Signal[uint64]
	atQuery     string
	atIndex     int
	atDismissed string
}

// isStepExpanded reports whether the work group step with key is expanded.
func (st *conversationStreamState) isStepExpanded(key string) bool {
	if st == nil || key == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.expandedSteps[key]
}

// toggleStepExpanded flips the expanded state of one work group step and
// returns its new value.
func (st *conversationStreamState) toggleStepExpanded(key string) bool {
	if st == nil || key == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.expandedSteps == nil {
		st.expandedSteps = map[string]bool{}
	}
	next := !st.expandedSteps[key]
	if next {
		st.expandedSteps[key] = true
	} else {
		delete(st.expandedSteps, key)
	}
	return next
}

// genuiCard is the rendered view of one inline GenUI artifact at one revision
// and one theme generation. A card is rebuilt when either changes, so a patch
// that streams in shows at once and a hot theme switch repaints the whole card
// without a reload.
type genuiCard struct {
	revision int
	theme    uint64
	// decisions is the local decision generation the view was rendered at. A
	// rendered view is baked, so a decision the window took or had refused is
	// only on the card when the view was built after it.
	decisions uint64
	view      *pluginui.View
	problem   string
}

// newConversationStreamState makes a stream that follows its tail, with no
// rendered cards yet.
func newConversationStreamState() *conversationStreamState {
	return &conversationStreamState{
		offset: ui.NewSignal(float32(0)),
		cards:  map[string]*genuiCard{},
		atRev:  ui.NewSignal(uint64(0)),
	}
}

// scrollBy moves the stream by delta DIPs, where a positive delta moves it
// towards the tail. It reports whether the position changed: a scroll past the
// tail stops there, which is what resumes following the newest content, and a
// scroll past the oldest content stops at the top.
func (st *conversationStreamState) scrollBy(delta float32) bool {
	if delta == 0 {
		return false
	}
	current := st.offset.Peek()
	next := current - delta
	if next < 0 {
		next = 0
	}
	if limit, ok := st.maxOffset(); ok && next > limit {
		next = limit
	}
	if next == current {
		return false
	}
	st.offset.Set(next)
	return true
}

// pageBy scrolls the stream by a share of the screen it shows, towards its
// newest entry for a positive direction and towards its oldest for a negative
// one. The wheel is not the only way back through the transcript: the keyboard
// pages it by what the reader can see at once.
func (st *conversationStreamState) pageBy(direction int) bool {
	st.mu.Lock()
	span := st.span
	st.mu.Unlock()
	if span <= 0 {
		return false
	}
	return st.scrollBy(float32(direction) * span * conversationPageShare)
}

// toOldest scrolls the stream to its oldest entry and holds it there.
func (st *conversationStreamState) toOldest() bool {
	limit, ok := st.maxOffset()
	if !ok || st.offset.Peek() == limit {
		return false
	}
	st.offset.Set(limit)
	return true
}

// toTail puts the newest turn back in view and resumes following it.
func (st *conversationStreamState) toTail() bool {
	if st.following() {
		return false
	}
	st.follow()
	return true
}

// scrollKey is the value the scrollbar of the stream repaints on: where the
// reader stands, and the last frame that measured the column and the viewport.
type scrollKey struct {
	offset float32
	layout uint64
}

// scrollKey reads the position and the measurements the scrollbar is drawn from.
func (st *conversationStreamState) scrollKey() scrollKey {
	st.mu.Lock()
	layout := st.layout
	st.mu.Unlock()
	return scrollKey{offset: st.offset.Get(), layout: layout}
}

// thumb reports where the scrollbar thumb starts inside the viewport and how
// tall it is, and whether the stream holds more than the viewport shows.
func (st *conversationStreamState) thumb() (top, height float32, shown bool) {
	st.mu.Lock()
	page, span := st.height, st.span
	st.mu.Unlock()
	return studioconv.ScrollThumbMetrics(page, span, st.offset.Peek())
}

// maxOffset is how far the stream can scroll towards its oldest entry: the
// content height less the viewport height. It reports false until a frame has
// measured both, so a stream that has not been laid out yet is unbounded rather
// than stuck at zero.
func (st *conversationStreamState) maxOffset() (float32, bool) {
	st.mu.Lock()
	height, span := st.height, st.span
	st.mu.Unlock()
	if height <= 0 || span <= 0 {
		return 0, false
	}
	if limit := height - span; limit > 0 {
		return limit, true
	}
	return 0, true
}

// bindContent remembers the transcript column of the last build, so the
// post-frame hook can read the box the layout gives it.
func (st *conversationStreamState) bindContent(content ui.Element) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.content = content
}

// bindViewport remembers the clip the transcript scrolls in.
func (st *conversationStreamState) bindViewport(viewport ui.Element) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.viewport = viewport
}

// observe measures the boxes of the frame that just ran and keeps a reader who
// is above the tail where they were.
//
// The transcript column is anchored to the bottom edge of the viewport, so a
// turn that streams in above the reader pushes the whole column up and the lines
// they were reading drift away. The growth of the column is therefore added to
// the offset, which moves the column back down by exactly as much: the line at
// the top of the viewport stays the line that was there. A reader at the tail
// follows the new content instead of being held back.
//
// It reports whether the offset moved.
func (st *conversationStreamState) observe() bool {
	st.mu.Lock()
	content, viewport := st.content, st.viewport
	previous := st.height
	st.mu.Unlock()
	height := content.Bounds().H
	if height <= 0 {
		// No frame has laid the column out yet: there is nothing to measure
		// and nothing to anchor.
		return false
	}
	st.mu.Lock()
	if span := viewport.Bounds().H; span != st.span || height != st.height {
		st.layout++
	}
	st.height, st.span = height, viewport.Bounds().H
	st.mu.Unlock()
	next := st.offset.Peek()
	if previous > 0 && height > previous && next > 0 {
		next += height - previous
	}
	if limit, bounded := st.maxOffset(); bounded && next > limit {
		next = limit
	}
	if next == st.offset.Peek() {
		return false
	}
	st.offset.Set(next)
	return true
}

// anchorView registers the post-frame hook that keeps the sticky scroll in step
// with the layout: the offset follows the height the transcript column actually
// took, which is the only measure of how far the visible content moved.
func (m *Model) anchorView() {
	ui.AfterFrame(func() { m.stream.observe() })
}

// following reports whether the stream is pinned to the newest content.
func (st *conversationStreamState) following() bool { return st.offset.Peek() <= 0 }

// follow resumes following the tail, as a new send does.
func (st *conversationStreamState) follow() {
	if st.offset.Peek() != 0 {
		st.offset.Set(0)
	}
}

// forgetCard drops the rendered view of one artifact, so the next render builds
// it from the tree the feed holds again.
func (st *conversationStreamState) forgetCard(artifactID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.cards, artifactID)
}

// bumpDecisions records that a local approval decision changed, so the card
// that painted it rebuilds on the next frame.
func (st *conversationStreamState) bumpDecisions() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.decisions++
}

// decisionGeneration is how many local decision edits the window made.
func (st *conversationStreamState) decisionGeneration() uint64 {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.decisions
}

// hasCard reports whether the rendered view of one artifact is still cached.
func (st *conversationStreamState) hasCard(artifactID string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, held := st.cards[artifactID]
	return held
}

// conversationStreamView renders the stage conversation as native MyGo widgets:
// the scrolling transcript above the composer. It is laid out below the stage
// header, over the canvas rectangle.
func (m *Model) conversationStreamView() {
	ui.Column().Label(m.t("Conversation")).Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0),
		s.Top(stage.HeaderHeight), s.Bottom(0),
	).Children(func() {
		ui.DynamicOn(m.newConversationOpen, func(fresh bool) {
			if fresh {
				m.sessionStartView()
				return
			}
			m.conversationScrollView()
			m.sessionRunView()
		})
		ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
			m.uiText(12, s.Width(s.Fill), s.SingleLine(false), s.NoShrink(true), s.Padding(8, conversationComposerInset),
				s.Background(m.tok("bgSurface")), s.TextColor(m.tok("signalRed"))))
		ui.Show(func() bool { return !m.noBotOpen() }, m.conversationComposerView)
		ui.Show(m.newConversationOpen, func() { ui.Box().Style(s.Grow(1)) })
		m.typingView()
		// The manual escalate form lies over the conversation while it is open.
		m.botEscalationFormView()
	})
}

// conversationScrollView is the transcript viewport. The content column is
// anchored to the bottom edge of the viewport rather than to the top, so a
// stream that follows the tail keeps the newest entry in view without measuring
// anything: as entries arrive the column grows upward from the same anchor.
func (m *Model) conversationScrollView() {
	var viewport ui.Element
	ui.Box().Ref(&viewport).Label(m.t("Conversation stream")).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).OnScroll(func(e ui.ScrollEvent) bool {
		return m.scrollConversation(e)
	}).Children(func() {
		m.conversationStreamContent()
		m.conversationScrollThumbView()
		m.conversationJumpToBottomView()
	})
	m.stream.bindViewport(viewport)
	m.anchorView()
}

// conversationScrollThumbView paints the scrollbar of the transcript: a slim
// bar down the right of the stream while the transcript holds more than the
// viewport shows. It says how much of the history the reader sees and where in
// it they stand, which the transcript otherwise left to the wheel to tell.
func (m *Model) conversationScrollThumbView() {
	ui.Dynamic(func() {
		m.stream.scrollKey()
		top, height, shown := m.stream.thumb()
		if !shown {
			return
		}
		studioconv.ScrollThumbView(m.uiTheme(), m.t("Conversation scroll position"), top, height)
	})
}

// stageConversationKey scrolls the transcript from the keyboard while the
// conversation view shows: PageUp and PageDown page it by a screen, Home takes
// it to its oldest entry and End back to its tail. The wheel is not the only
// way back through the history.
func (m *Model) stageConversationKey(key ui.Key) bool {
	if m.shell.Stage().View() != stage.ViewConversation {
		return false
	}
	switch key {
	case ui.KeyPageUp:
		return m.stream.pageBy(-1)
	case ui.KeyPageDown:
		return m.stream.pageBy(1)
	case ui.KeyHome:
		return m.stream.toOldest()
	case ui.KeyEnd:
		return m.stream.toTail()
	}
	return false
}

// conversationJumpToBottomView is the button that floats over the corner of the
// stream while the reader sits in the history. One press puts the newest turn
// back in view and resumes following it, which is what a wheel back down to the
// tail does.
func (m *Model) conversationJumpToBottomView() {
	ui.Show(func() bool { return m.stream.offset.Get() > conversationJumpThreshold }, func() {
		studioconv.JumpToBottomButton(
			m.uiTheme(),
			m.t("Jump to bottom"),
			func() { m.iconView("chevron-down", 14, "textSecondary") },
			func() { m.stream.follow() },
		)
	})
}

// scrollConversation routes one wheel event to the sticky-bottom scroll. A
// wheel away from the tail pauses following and a wheel back to the tail
// resumes it, which is the whole of the sticky behaviour.
func (m *Model) scrollConversation(e ui.ScrollEvent) bool {
	if m.read().Stage().View() != stage.ViewConversation {
		return false
	}
	delta := e.DY
	if delta == 0 {
		delta = e.DX
	}
	return m.stream.scrollBy(delta)
}

// conversationStreamListKey is the comparable value the transcript list
// re-renders on. Entry contents are deliberately left out: every entry owns its
// own key, so a message streaming in never rebuilds the GenUI card a user is
// typing into.
type conversationStreamListKey struct {
	session string
	agent   string
	// loading and noBot decide what an empty transcript says.
	loading bool
	noBot   bool
	entries string
	plans   uint64
	// escalations names the bot escalation cards the stream shows, and is
	// empty while no bot asks for an answer.
	escalations string
	theme       uint64
}

// conversationStreamListKey reads the shell state the transcript list depends
// on: which session is open, which entries it holds and the theme generation.
func (m *Model) conversationStreamListKey() conversationStreamListKey {
	shell := m.read()
	entries := shell.Stage().Conversation().Entries()
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, string(entry.Kind)+":"+conversationEntryID(entry))
	}
	return conversationStreamListKey{
		session:     shell.Sidebar().SelectedID(),
		agent:       m.activeSessionAgent(),
		loading:     m.transcriptLoading(),
		noBot:       m.noBotOpen(),
		entries:     strings.Join(ids, "|"),
		plans:       m.conversationPlansDigest(),
		escalations: m.botEscalationDigest(shell.BotEscalations()),
		theme:       m.themeGeneration(),
	}
}

// themeGeneration is the one theme generation every rendered entry and card
// keys on: the palette's, which the window re-resolves on a hot theme switch.
// The transcript list, the entries and the cached card views all read it here,
// so none of them can keep painting a theme another already replaced.
func (m *Model) themeGeneration() uint64 {
	if pal := m.pal.Get(); pal != nil {
		return pal.Generation
	}
	return m.shell.ThemeGeneration()
}

// botEscalationCards draws the escalation confirm cards of the bot
// conversation: the plan a bot asks a person to sign off, and the answer the
// person gives it. The cards are made anew with the transcript list, whose key
// carries their digest, so the stream never nests a binding of its own.
func (m *Model) botEscalationCards() {
	escalations := m.shell.BotEscalations()
	if len(escalations) == 0 {
		return
	}
	ui.Column().Label("Bot escalations").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		for _, escalation := range escalations {
			m.botEscalationCard(escalation)
		}
	})
}

// conversationStreamContent renders the transcript entries of the open session.
//
// The column is Selectable, so a drag across a message, the steps of a work
// group or the text of a card selects it and Cmd+C copies it. A control inside
// the column — the capsule that folds a group, a button on a card — keeps its
// own press, so selecting never costs a click.
func (m *Model) conversationStreamContent() {
	ui.DynamicOn(m.conversationStreamListKey, func(conversationStreamListKey) {
		entries := m.shell.Stage().Conversation().Entries()
		var content ui.Element
		ui.Column().Ref(&content).Label(m.t("Conversation stream content")).
			Role(ui.RoleLog).Focusable().Selectable().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0),
			// Offset, not Px: Px clamps to zero, and the stream scrolls by a
			// negative bottom inset that moves the column down past the
			// viewport's bottom edge.
			s.Bottom(func() s.Length { return s.Offset(-m.stream.offset.Get()) }),
			s.Padding(conversationStreamPadding, conversationStreamSide),
			s.Gap(conversationStreamGap),
		).Children(func() {
			if len(entries) == 0 {
				if !m.transcriptLoading() {
					m.emptyConversationView()
				}
				m.conversationPlanCardsView()
				m.botEscalationCards()
				return
			}
			for _, entry := range entries {
				m.conversationEntryView(conversationEntryID(entry), entry.Kind)
			}
			m.conversationPlanCardsView()
			// A bot that asks a person to answer the project plan it raised
			// shows the confirm card of that request in its own conversation.
			m.botEscalationCards()
		})
		m.stream.bindContent(content)
	})
}

// emptyConversationView opens a conversation nobody wrote in yet: what it is
// and what to do with it, right above the composer that does it.
func (m *Model) emptyConversationView() {
	icon, title := m.stageTitle()
	agentID := m.activeSessionAgent()
	studioconv.EmptyView(m.uiTheme(), title, m.emptyConversationText(), func() {
		if agentID != "" && m.agentLogo(agentID).valid() {
			m.agentLogoView(agentID, 32, "accentHoney")
			return
		}
		m.iconView(icon, 32, "accentHoney")
	})
}

// conversationEntryID names one transcript entry, so a binding can find it
// again after the transcript changed under it.
func conversationEntryID(entry stage.ConversationEntry) string {
	return studioconv.EntryID(entry)
}

// conversationEntry returns the newest snapshot of one transcript entry by
// identity. A binding that re-renders a single entry reads through it, so it
// paints the content of the newest transcript instead of the snapshot the list
// around it was built from.
func (m *Model) conversationEntry(id string, kind stage.EntryKind) (stage.ConversationEntry, bool) {
	if id == "" {
		return stage.ConversationEntry{}, false
	}
	conversation := m.shell.Stage().Conversation()
	switch kind {
	case stage.EntryBotMessage:
		for _, message := range conversation.Messages() {
			if message.ID == id {
				return stage.ConversationEntry{Kind: kind, Message: message}, true
			}
		}
	case stage.EntryWorkGroup:
		for _, group := range conversation.Groups() {
			if group.ID == id {
				return stage.ConversationEntry{Kind: kind, Group: group}, true
			}
		}
	case stage.EntryUIArtifact:
		for _, artifact := range conversation.Artifacts() {
			if artifact.ArtifactID == id {
				return stage.ConversationEntry{Kind: kind, Artifact: artifact}, true
			}
		}
	}
	return stage.ConversationEntry{}, false
}

// conversationEntryKey is the comparable value one transcript entry re-renders
// on: its identity, a digest of everything it paints, and the theme generation.
type conversationEntryKey struct {
	id     string
	digest uint64
	theme  uint64
}

// conversationEntryDigest hashes everything one entry paints. A change to the
// text of a streaming message, the collapsed state of a work group, the
// revision of a GenUI card or a decision the window took on one moves the
// digest, and only that entry rebuilds.
func (m *Model) conversationEntryDigest(entry stage.ConversationEntry) uint64 {
	hash := fnv.New64a()
	switch entry.Kind {
	case stage.EntryBotMessage:
		message := entry.Message
		if !message.FromUser {
			_, _ = hash.Write([]byte(m.chatKind(message.Author, message.SessionID)))
		} else {
			// The avatar beside a user's own message is part of what it shows:
			// a new picture and a reset one both move the digest, so the
			// messages already on screen paint again without a restart.
			_, _ = fmt.Fprintf(hash, "avatar|%d|%s", m.appearance().UserAvatarRevision, m.shell.Settings().UserAvatar())
		}
		_, _ = fmt.Fprintf(hash, "message|%t|%s|%s|%t|%s|%d|%d",
			message.FromUser, message.Author, string(message.Badge), message.Streaming, message.Text,
			message.Timestamp.UnixNano(), len(message.Text))
		// An image the window just read is part of what the message shows, so
		// the digest carries how far its reading got.
		for _, image := range message.Attachments {
			_, _ = fmt.Fprintf(hash, "|image|%s|%s|%s|%d|%d",
				image.ID, image.MIMEType, m.images.get(image.ID).stamp(), image.Width, image.Height)
		}
	case stage.EntryWorkGroup:
		group := entry.Group
		_, _ = fmt.Fprintf(hash, "group|%s|%t|%s|%d|%d",
			group.Title, group.Collapsed, group.Status, group.DurationMs, len(group.Steps))
		for i, step := range group.Steps {
			stepKey := workgroupStepKey(group.ID, i, step)
			_, _ = fmt.Fprintf(hash, "|step|%s|%s|%s|%s|%s|%s|%s|%t|%d|%t|%d|%d|%d",
				step.ID, step.Kind, step.ToolName, step.FilePath, step.Label, step.Detail, step.Status,
				step.IsError, step.DurationMs, m.stream.isStepExpanded(stepKey),
				len(step.Input), len(step.Output), len(step.Diff))
			if step.Input != "" {
				_, _ = hash.Write([]byte(step.Input))
			}
			if step.Output != "" {
				_, _ = hash.Write([]byte(step.Output))
			}
			if step.Diff != "" {
				_, _ = hash.Write([]byte(step.Diff))
			}
		}
		for _, result := range group.SubagentResults {
			_, _ = fmt.Fprintf(hash, "|card|%s|%s|%s|%s|%s|%d",
				result.RunID, result.Title, result.Role, result.Summary, result.Verdict, result.DurationMs)
		}
	case stage.EntryUIArtifact:
		// The local decision the card painted is part of what it shows: a
		// decision the host refused has to leave the card even though the
		// artifact's revision is the one it always was.
		_, _ = fmt.Fprintf(hash, "artifact|%s|%s|%d|%d",
			entry.Artifact.ArtifactID, entry.Artifact.Title, entry.Artifact.Revision,
			m.stream.decisionGeneration())
	}
	return hash.Sum64()
}

// conversationEntryView binds one transcript entry to its own key, so the entry
// re-renders on its own content and never because a neighbour streamed.
func (m *Model) conversationEntryView(id string, kind stage.EntryKind) {
	ui.DynamicOn(func() conversationEntryKey {
		m.read()
		key := conversationEntryKey{id: id, theme: m.themeGeneration()}
		if entry, ok := m.conversationEntry(id, kind); ok {
			key.digest = m.conversationEntryDigest(entry)
		}
		return key
	}, func(conversationEntryKey) {
		entry, ok := m.conversationEntry(id, kind)
		if !ok {
			return
		}
		switch entry.Kind {
		case stage.EntryBotMessage:
			m.conversationMessageView(entry.Message)
		case stage.EntryWorkGroup:
			m.conversationGroupView(entry.Group)
		case stage.EntryUIArtifact:
			m.conversationArtifactView(entry.Artifact)
		}
	})
}

// conversationMessageView keeps incoming text flush with the activity log.
func (m *Model) conversationMessageView(message stage.BotMessage) {
	label := m.t("Message") + " " + message.ID
	if message.FromUser {
		ui.Row().Label(label).Style(s.Width(s.Fill), s.Gap(conversationAvatarGap), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Align(s.End), s.Gap(4)).Children(func() {
				ui.Column().Label("Outgoing bubble").Style(
					s.MaxWidth(s.Percent(85)), s.MinWidth(0), s.Gap(6), s.Padding(11, 16),
					s.Radius(12, 12, 4, 12), s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()), m.jellyCardShadow(),
				).Children(func() {
					if len(message.Attachments) > 0 {
						m.messageAttachmentsView(message)
					}
					if strings.TrimSpace(message.Text) != "" {
						m.markdownColumn(message.Text, 6)
					}
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(stage.FormatClock(message.Timestamp)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
					if strings.TrimSpace(message.Text) != "" {
						m.conversationMessageActions(message)
					}
				})
			})
			m.userAvatarView(conversationAvatar, message.Author, "Message avatar", "Message letter avatar")
		})
		return
	}
	ui.Row().Label(label).Style(s.Width(s.Fill), s.Gap(conversationAvatarGap), s.Align(s.Start)).Children(func() {
		m.agentAvatarView(m.chatKind(message.Author, message.SessionID))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(20), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(message.Author).Style(m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("textPrimary"))), s.MinWidth(0)).TooltipTruncated()
				ui.Text(stage.FormatClock(message.Timestamp)).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			})
			if len(message.Attachments) > 0 {
				m.messageAttachmentsView(message)
			}
			m.markdownColumn(message.Text, 6)
			if strings.TrimSpace(message.Text) != "" {
				m.conversationAgentActions(message)
			}
		})
	})
}

// conversationAgentActions puts the quiet action row under an agent's answer:
// the words of the answer go back on the clipboard exactly as the transcript
// holds them, Markdown and all.
func (m *Model) conversationAgentActions(message stage.BotMessage) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Align(s.Center)).Children(func() {
		m.conversationCopyAction(message)
	})
}

// conversationMessageActions puts the actions a user's own message offers under
// its bubble: its words go to the clipboard, go back into the composer to be
// edited, or go out again exactly as they are, without another conversation.
//
// Every one of them is named for the message it acts on, and the word is the
// tooltip. A second bare "Retry" in the window would be one word too many with
// the retry of the options row above the composer, which a reader of the
// window has no way to tell apart from this one.
func (m *Model) conversationMessageActions(message stage.BotMessage) {
	text := message.Text
	ui.Row().Style(s.MinWidth(0), s.Gap(4), s.Justify(s.End), s.Align(s.Center)).Children(func() {
		m.conversationCopyAction(message)
		m.conversationMessageAction("editor", m.t("Edit message"), m.t("Edit"), func() {
			m.setComposerDraft(text)
			m.composerFocus.Set(true)
			m.refresh()
		})
		m.conversationMessageAction("retry", m.t("Retry message"), m.t("Retry"), func() {
			m.sendMessage(text)
			m.refresh()
		})
	})
}

// conversationCopiedShown is how long the Copy action of a message says that it
// copied before it offers the copy again.
const conversationCopiedShown = 2 * time.Second

// conversationCopiedMessage names the message whose Copy action is saying that
// it copied. The window holds no field for every message it paints, so the
// confirmation lives here, keyed by the message it belongs to.
var conversationCopiedMessage = ui.NewSignal("")

// conversationMessageCopyKey names the Copy action of one message, so the
// button that was pressed says it copied on its own message only.
func conversationMessageCopyKey(message stage.BotMessage) string {
	role := "agent"
	if message.FromUser {
		role = "user"
	}
	if id := strings.TrimSpace(message.ID); id != "" {
		return role + ":" + id
	}
	return role + ":" + message.Text
}

// conversationCopyAction is the button that puts the whole text of one message
// on the clipboard, agent answer or user prompt. It carries the name of the
// message it copies, so the keyboard and a screen reader reach it, and it says
// that it copied for a moment after the words land.
func (m *Model) conversationCopyAction(message stage.BotMessage) {
	key := conversationMessageCopyKey(message)
	ui.Dynamic(func() {
		copied := conversationCopiedMessage.Get() == key
		label, name, icon := m.t("Copy"), m.t("Copy message"), "copy"
		if copied {
			label, name, icon = m.t("Copied"), m.t("Copied message"), "check"
		}
		if id := strings.TrimSpace(message.ID); id != "" {
			name += " " + id
		}
		button := asButton(ui.Row()).Label(name).Tooltip(label).Style(
			s.Height(22), s.Padding(0, 9), s.Gap(5), s.Radius(cornerPill), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Background(m.tok("bgElevated")), jellyButtonMotion(),
		).OnClick(func() { m.copyConversationMessage(key, message.Text) })
		m.hoverFill(button, cornerPill)
		button.Children(func() {
			m.iconView(icon, 12, "textSecondary")
			ui.Text(label).Style(
				m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true)),
				s.TextColor(m.tok("textSecondary")),
			)
		})
	})
}

// copyConversationMessage puts the whole text of one message on the clipboard.
// The button that was pressed confirms the copy for a moment; a window without
// a clipboard, and a clipboard that refuses the words, say in the status line
// what went wrong.
func (m *Model) copyConversationMessage(key, text string) {
	if m.ctx == nil {
		m.status.Set(m.t("Could not copy the message: this window has no clipboard."))
		return
	}
	m.status.Set("")
	m.ctx.WriteClipboardThen(text, func(err error) {
		if err != nil {
			m.status.Set(m.tf("Could not copy the message: %s", err.Error()))
			return
		}
		copied := conversationCopiedMessage
		copied.Set(key)
		m.ctx.After(conversationCopiedShown, func() {
			if copied.Peek() == key {
				copied.Set("")
			}
		})
	})
}

// conversationMessageAction draws one quiet circular Jelly action disc under a message.
func (m *Model) conversationMessageAction(icon, name, tooltip string, onClick func()) {
	button := asButton(ui.Row()).Label(name).Tooltip(tooltip).Style(
		s.Width(26), s.Height(26), s.NoShrink(true), s.Radius(13),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color { return m.pal.Get().Text.Alpha(0.045) }),
		jellyDiscMotion(),
	).OnClick(onClick)
	m.hoverFill(button, 13)
	button.Children(func() {
		m.iconView(icon, 14, "textMuted")
	})
}

// conversationResultCard renders one subagent result inside an open work group.
func (m *Model) conversationResultCard(result protocol.SubagentResultCard) {
	subAgent := inferAgentLogoID(result.Model, string(result.Role), result.Title)
	var renderLogo func()
	if subAgent != "" {
		renderLogo = func() { m.agentLogoView(subAgent, 14, "accentHoney") }
	}
	studioconv.ResultCard(m.uiTheme(), m.t("Subagent result"), result, renderLogo)
}

// conversationArtifactView renders one inline GenUI card: the card frame, its
// title and revision, and the artifact tree through the shared native GenUI
// renderer at inline density.
func (m *Model) conversationArtifactView(entry stage.UIArtifactEntry) {
	artifact, held := m.genui.Artifact(entry.ArtifactID)
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = strings.TrimSpace(artifact.Title)
	}
	if title == "" {
		title = entry.ArtifactID
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, conversationGutter)).Children(func() {
		m.conversationArtifactCard(entry, title, artifact, held)
	})
}

// conversationArtifactCard is the card itself.
func (m *Model) conversationArtifactCard(entry stage.UIArtifactEntry, title string, artifact protocol.UIArtifact, held bool) {
	ui.Column().Label(m.t("GenUI card")+" "+entry.ArtifactID).Style(
		s.Grow(1), s.MinWidth(0), s.Padding(18), s.Gap(12), s.Radius(cornerPanel),
		s.Background(m.tok("bgSurface")), m.jellyCardShadow(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(
				m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(m.tok("textPrimary"))),
			)
		})
		if !held {
			ui.Text(m.t("Card unavailable.")).Style(
				m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("textMuted"))),
			)
			return
		}
		view, problem := m.genuiCard(artifact)
		if problem != "" || view == nil {
			ui.Text(problem).Style(
				m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("signalRed"))),
			)
			return
		}
		render := m.newGenUIRender(
			artifact.ID, genuiDensityInline,
			m.genuiState.Artifact(artifact.ID), m.genuiCardDispatch(artifact.ID),
		)
		render.node(view.Root())
	})
}

// conversationChip paints one small pill label, such as a badge or a revision.
func (m *Model) conversationChip(label, token string) {
	studioconv.Chip(m.uiTheme(), label, token)
}

// conversationComposerView is the fixed native composer at the bottom of the
// stream. It is a real ui.TextArea in normal flow, which is what gives the
// field IME support for Traditional Chinese composition: the field keeps its
// own editing state, and only the submitted text ever reaches the stage.
//
// The draft signal belongs to the window and not to this subtree, so a turn
// that streams in, or a trip to another stage view and back, rebuilds the
// composer around the text the user already typed instead of around an empty
// field.
func (m *Model) conversationComposerView() {
	draft := m.composerDraft
	ui.Watch(draft.Get, func(text, _ string) {
		conversation := m.shell.Stage().Conversation()
		if conversation.Composer().Draft == text {
			return
		}
		conversation.SetDraft(text)
		m.refresh()
	})
	submit := func() {
		// An attachment that is still being read, shrunk or encoded is neither
		// lost nor sent half done: the message waits for it, and the composer
		// says why nothing went out.
		if m.composerPreparing() {
			m.composerNotice.Set(m.t("The attachments are still being prepared."))
			m.refresh()
			return
		}
		attachments := m.composerAttachmentPayloads()
		if strings.TrimSpace(draft.Peek()) == "" && len(attachments) == 0 {
			return
		}
		if len(attachments) > 0 {
			// A message with attachments does not travel through the stage
			// outcome, which carries text alone: the window sends it itself,
			// images and files and all, and a message of attachments alone is
			// a message.
			text := draft.Get()
			m.setComposerImages(nil)
			m.composerNotice.Set("")
			draft.Set("")
			conversation := m.shell.Stage().Conversation()
			conversation.SetDraft("")
			m.act(func() error {
				m.sendMessageAttachments(text, attachments)
				return nil
			})
			m.composerFocus.Set(true)
			return
		}
		var outcome stage.Outcome
		m.act(func() (err error) {
			outcome, err = m.shell.KeyStage(stage.KeyEnter)
			return err
		})
		// The field is empty before the message goes out, so that a message
		// which can not be sent comes back into it.
		draft.Set("")
		m.act(func() error {
			m.echoSent(outcome)
			return nil
		})
		m.composerFocus.Set(true)
	}
	ui.Row().Label(m.t("Conversation composer")).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Justify(s.Center), s.Padding(0, conversationComposerInset, 0, conversationComposerInset),
	).OnFileDrop(m.attachFiles).OnFileDragOver(func(over bool) {
		m.composerDrop.Set(over)
	}).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Dynamic(func() s.Attr {
				if m.newConversationOpen() {
					return s.MaxWidth(newSessionMaxWidth)
				}
				return s.MaxWidth(s.Percent(100))
			}),
			s.Padding(14, 16, 10, 18), s.Gap(8), s.Radius(20),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(func() s.Color {
				if m.composerDrop.Get() {
					return m.pal.Get().Honey.Alpha(0.50)
				}
				if m.composerFocus.Get() {
					return m.pal.Get().Text.Alpha(0.16)
				}
				return m.jellySoftBorder()()
			}),
			m.jellyCardShadow(),
		).Children(func() {
			ui.Show(func() bool {
				m.composerImagesRev.Get()
				return m.composerHasImages()
			}, m.composerImagesView)
			ui.Show(func() bool { return m.composerNotice.Get() != "" }, m.composerNoticeView)
			ui.Show(func() bool {
				m.rev.Get()
				return m.sessionAccountRemoved()
			}, m.accountRemovedNoticeView)
			ui.Show(func() bool {
				m.rev.Get()
				return m.nextAccountRemoved()
			}, m.nextAccountRemovedNoticeView)
			ui.Show(m.composerDrop.Get, m.composerDropHintView)
			m.composerAtPopupView(draft)
			area := ui.TextAreaBase(draft).Lines(1, conversationComposerLines).Placeholder(m.composerPlaceholder)
			area.OnTextKey(func(key ui.TextKey) bool {
				if !area.Composing() && m.handleComposerAtKey(key, draft) {
					return true
				}
				// Enter sends and Shift+Enter starts a line. While an input
				// method composes, Enter belongs to it.
				if key.Key != ui.KeyEnter || key.Mods&ui.Shift != 0 || area.Composing() {
					return false
				}
				submit()
				return true
			})
			// A paste of an image attaches it; a paste of text is a paste of
			// text, exactly as it was before images could be attached.
			area.OnPaste(m.attachPastedImage)
			area.Label(m.t("Message composer")).FocusBind(m.composerFocus, true).Style(
				m.uiText(15), s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Padding(3, 0), s.TextColor(m.tok("textPrimary")),
			)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				// The menus take a second line when one is too narrow, so that they
				// keep the value they are set to and never push the send button out.
				ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Wrap(true), s.Align(s.Center), s.AlignContent(s.Center), s.MinHeight(30)).Children(func() {
					ui.Dynamic(func() {
						m.read()
						m.agentPicker()
						m.accountPicker()
						m.optionPickers()
						m.botEscalatePress()
					})
				})
				attach := m.iconButton("attach", m.t("Attach images"), never, m.pickAttachments)
				attach.Style(s.Width(30), s.Height(30), s.Radius(15), s.Background(s.Transparent))
				ui.Show(func() bool {
					m.rev.Get()
					return m.steerAvailable()
				}, func() {
					ui.DynamicOn(func() bool {
						m.rev.Get()
						return m.steerSupportsInFlight()
					}, func(bool) {
						steer := m.textButtonDyn(func() string {
							m.rev.Get()
							return m.steerButtonLabel()
						}, func() bool {
							return m.stream != nil && !m.stream.steer.busy
						}, m.steerComposer)
						steer.Label(m.steerButtonActionLabel()).Tooltip(m.steerButtonTooltip()).Disabled(func() bool {
							return m.stream != nil && m.stream.steer.busy
						}).Style(s.Height(34))
					})
				})
				send := m.iconButton("send", m.t("Send message"), func() bool {
					m.composerImagesRev.Get()
					return strings.TrimSpace(draft.Get()) != "" || m.composerHasImages()
				}, submit)
				send.Style(s.Width(30), s.Height(30), s.Radius(15), s.Background(s.Transparent))
			})
			m.newConversationWorktreeHint()
		})
	})
}

// botEscalatePress is the press that opens the manual "Escalate to project
// plan" form of the bot conversation on screen. A window that shows no bot
// conversation has nothing to escalate, and neither has a bot the daemon opened
// no session for, so neither draws the press.
func (m *Model) botEscalatePress() {
	bot, ok := m.selectedBot()
	if !ok {
		return
	}
	session := strings.TrimSpace(bot.SessionID)
	if session == "" {
		return
	}
	id := bot.ID
	m.textButtonDyn(m.tDyn("Escalate to project plan"), never, func() {
		m.openBotEscalationForm(id, session)
	}).Label("Open the escalate to project plan form")
}

// composerPlaceholder says where a message goes.
func (m *Model) composerPlaceholder() string {
	m.read()
	if m.shell.Sidebar().SelectedID() == "" {
		return m.t("Describe what you want changed")
	}
	if m.shell.Rail().Mode() == rail.ModeProject {
		return m.t("Send a message")
	}
	_, title := m.stageTitle()
	return m.t("Message") + " " + sessionTitle(title)
}

// genuiCard returns the rendered view of one inline artifact, rebuilding it
// only when the artifact revision or the theme generation changed.
func (m *Model) genuiCard(artifact protocol.UIArtifact) (*pluginui.View, string) {
	theme := m.themeGeneration()
	decisions := m.stream.decisionGeneration()
	m.stream.mu.Lock()
	cached := m.stream.cards[artifact.ID]
	m.stream.mu.Unlock()
	if cached != nil && cached.revision == artifact.Revision && cached.theme == theme && cached.decisions == decisions {
		return cached.view, cached.problem
	}
	card := &genuiCard{revision: artifact.Revision, theme: theme, decisions: decisions}
	renderer := pluginui.NewRenderer(pluginui.NewPaletteResolver(m.shell.ActivePalette()))
	view, err := pluginui.NewView(renderer, artifact.Tree)
	if err != nil {
		card.problem = m.tf("This card could not be rendered: %s", err.Error())
	} else {
		card.view = view
		// A new revision replaces nodes, so the component state of the nodes it
		// dropped is pruned here. The state of a node that is still live is left
		// alone, which is what keeps a form draft and a tab selection across a
		// patch.
		m.genuiState.Prune(artifact.ID, genuiTreeIDs(view.Root()))
	}
	m.stream.mu.Lock()
	m.stream.cards[artifact.ID] = card
	m.stream.mu.Unlock()
	return card.view, card.problem
}

// genuiCardDispatch routes the actions of one inline GenUI card back to the
// host. The optimistic lock goes on before the round trip, so a double click
// never reaches the daemon twice, and a refused action clears the optimistic
// approval decision so the card reads the host's status again instead of
// staying frozen on a decision nobody accepted.
func (m *Model) genuiCardDispatch(artifactID string) func(genuiAction) {
	return func(action genuiAction) {
		state := m.genuiState.Artifact(artifactID)
		scope := genuiActionScope(action)
		if !state.Begin(scope) {
			return
		}
		artifact, held := m.genui.Artifact(artifactID)
		if !held {
			state.End(scope)
			return
		}
		view, problem := m.genuiCard(artifact)
		if problem != "" || view == nil {
			state.End(scope)
			m.status.Set(problem)
			return
		}
		settle := func(failure string) {
			if failure != "" {
				if approvalID := strings.TrimSpace(action.ApprovalID); approvalID != "" {
					state.ClearDecision(approvalID)
				}
				m.status.Set(failure)
			}
			state.End(scope)
			if failure == "" && action.Kind == genuiActionSubmit {
				// The host took what the form carried, so the form gives it up:
				// a form that keeps the values it just sent reads as a submit
				// that did nothing.
				state.ResetForm(action.NodeID)
			}
			// The decision the card previewed changed in this window, so the
			// card rebuilds on the next frame whether or not the host moved
			// its revision.
			m.stream.bumpDecisions()
			m.refresh()
		}
		var (
			event pluginui.Event
			err   error
		)
		switch action.Kind {
		case genuiActionSubmit:
			event, err = view.Submit(action.NodeID, action.Values)
		default:
			event = pluginui.Event{
				Kind:     pluginui.EventClick,
				NodeID:   action.NodeID,
				ActionID: action.ActionID,
				Values:   action.Values,
			}
		}
		if err != nil {
			settle(err.Error())
			return
		}
		raised, err := m.genuiActionEvent(artifact, event)
		if err != nil {
			settle(err.Error())
			return
		}
		// Remember what this request id was raised against, so a later
		// genui.action.resolved that refuses it can clear the decision it was
		// meant to settle.
		m.genui.NoteDispatch(raised.RequestID, artifact.ID, action.ApprovalID)
		if m.mode != ModeLive || m.live.link == nil {
			// The demo window is its own host: the action is answered locally,
			// and an approval decision still goes through the same revision
			// check the daemon feed goes through.
			settle(m.resolveGenUIActionDemo(raised))
			return
		}
		link := m.live.link
		m.async(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
			defer cancel()
			ack, ackErr := link.DispatchGenUIAction(ctx, raised)
			return func() {
				if ackErr != nil {
					settle(m.tf("The GenUI action failed: %s", ackErr.Error()))
					return
				}
				m.genui.Resolve(protocol.UIActionResolved{
					RequestID:  ack.RequestID,
					ArtifactID: artifact.ID,
					NodeID:     raised.NodeID,
					ActionID:   raised.ActionID,
					Status:     ack.Status,
					Revision:   ack.UpdatedRevision,
				})
				if problem := m.genuiAckProblem(ack, artifact.ID, action.ApprovalID); problem != "" {
					settle(problem)
					return
				}
				settle("")
			}
		})
	}
}

// genuiActionEvent turns one rendered pluginui event into the action event the
// host accepts. The target is the one the artifact resolved for the action id,
// so the window can never send an action the artifact does not expose.
func (m *Model) genuiActionEvent(artifact protocol.UIArtifact, event pluginui.Event) (protocol.UIActionEvent, error) {
	target, resolved := genuiActionTarget(artifact, event.ActionID)
	if !resolved {
		return protocol.UIActionEvent{}, fmt.Errorf("this card does not expose the action %q", event.ActionID)
	}
	raised := protocol.UIActionEvent{
		RequestID:       m.genuiRequestID(),
		ArtifactID:      artifact.ID,
		ArtifactVersion: artifact.Revision,
		NodeID:          event.NodeID,
		ActionID:        event.ActionID,
		Target:          target,
		Values:          event.Values,
		Actor:           genuiStudioActor,
		Timestamp:       m.now().UTC(),
	}
	if err := raised.Validate(); err != nil {
		return protocol.UIActionEvent{}, fmt.Errorf("this action is not valid: %w", err)
	}
	return raised, nil
}

// genuiActionTarget resolves the target the artifact bound to one action id.
func genuiActionTarget(artifact protocol.UIArtifact, actionID string) (protocol.UIActionTarget, bool) {
	for _, resolved := range artifact.ResolvedActions {
		if resolved.ActionID == actionID {
			return resolved.Target, true
		}
	}
	return "", false
}

// genuiRequestPrefix names the desktop window in every action request id.
const genuiRequestPrefix = "studio"

// genuiProcessToken is the per-process part of every request id, minted once as
// the window starts.
//
// A request id is the host's idempotency key, and the host keeps
// (sessionId, requestId) for a day after answering it. A bare counter would
// hand a restarted window the same "studio-1" a previous run already spent, and
// the host would replay that run's answer instead of routing the new action.
var genuiProcessToken = genuiNewProcessToken()

// genuiRequestSeq numbers the action request ids of one process.
var genuiRequestSeq atomic.Int64

// genuiNewProcessToken mints the per-process part of a request id: four bytes
// of cryptographic randomness, so no two runs of the window share a key the
// host still remembers.
func genuiNewProcessToken() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand does not fail on the platforms the desktop ships on. If
		// it ever did, the clock still separates two runs, which is all the
		// prefix has to do.
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(buf[:])
}

// genuiRequestIDFor builds the idempotency key of one attempt of one process.
func genuiRequestIDFor(token string) string {
	return fmt.Sprintf("%s-%s-%d", genuiRequestPrefix, token, genuiRequestSeq.Add(1))
}

// genuiRequestID allocates the idempotency key of one action attempt.
func (m *Model) genuiRequestID() string {
	return genuiRequestIDFor(genuiProcessToken)
}

// genuiAckRefused reports whether the host refused an action.
// genuiAckReplayReason is the line a replayed idempotency key puts in the stage
// footer: the action never reached the host, so the user has to take it again.
const genuiAckReplayReason = "The host replayed an old answer for this action instead of routing it. Try again."

// genuiAckProblem turns the host's answer to one action into the failure line
// the window shows, and "" when the action was routed.
//
// An already_resolved ack is the host replaying an idempotency key rather than
// routing the action: nothing the user just clicked happened. It is only
// believed when the window holds the decision it answers, which is a retry of a
// decision this run already took; otherwise the decision the card previewed is
// cleared and the user is asked to take it again.
func (m *Model) genuiAckProblem(ack protocol.UIActionAck, artifactID, approvalID string) string {
	if ack.Status == protocol.UIActionAckAlreadyResolved {
		if approvalID != "" {
			if _, decided := m.genuiState.Artifact(artifactID).Decision(approvalID); decided {
				return ""
			}
		}
		return m.t(genuiAckReplayReason)
	}
	if genuiAckRefused(ack) {
		return m.genuiAckReason(ack)
	}
	return ""
}

func genuiAckRefused(ack protocol.UIActionAck) bool {
	return studioconv.GenUIAckRefused(ack)
}

// genuiAckReason turns a refused ack into the line the stage footer shows.
func (m *Model) genuiAckReason(ack protocol.UIActionAck) string {
	return studioconv.GenUIAckReason(ack, m.tf)
}

// resolveGenUIActionDemo answers one action without a daemon, the way the demo
// host does: the action is recorded as delivered, and an approval decision is
// applied as the patch the host would send, so the card shows the decided state
// through the same revision check a live window applies.
func (m *Model) resolveGenUIActionDemo(raised protocol.UIActionEvent) string {
	m.genui.Resolve(protocol.UIActionResolved{
		RequestID:  raised.RequestID,
		ArtifactID: raised.ArtifactID,
		NodeID:     raised.NodeID,
		ActionID:   raised.ActionID,
		Status:     protocol.UIActionAckDelivered,
	})
	decision := protocol.ApprovalStatus(strings.TrimSpace(raised.Values["decision"]))
	if decision == "" {
		return ""
	}
	if err := m.genuiDecideDemo(raised.ArtifactID, raised.Values["approvalId"], decision); err != nil {
		return err.Error()
	}
	return ""
}

// genuiDecideDemo patches one approval of a demo artifact to the decision the
// user took, exactly as the host would: a setProps operation against the
// revision the card showed.
func (m *Model) genuiDecideDemo(artifactID, approvalID string, status protocol.ApprovalStatus) error {
	artifact, held := m.genui.Artifact(artifactID)
	if !held {
		return fmt.Errorf("this card is no longer served")
	}
	nodeID, props, found := genuiApprovalNode(artifact.Tree, approvalID)
	if !found {
		return fmt.Errorf("this card no longer holds the approval %q", approvalID)
	}
	props.Status = status
	encoded, err := json.Marshal(props)
	if err != nil {
		return fmt.Errorf("the decision could not be applied: %w", err)
	}
	patched := protocol.UIArtifactPatched{
		ArtifactID:   artifact.ID,
		SessionID:    artifact.SessionID,
		BaseRevision: artifact.Revision,
		Revision:     artifact.Revision + 1,
		Patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpSetProps,
			NodeID: nodeID,
			Props:  encoded,
		}}},
	}
	// The demo window is its own host, so the patch carries no boot id.
	if _, needSnapshot := m.genui.ApplyPatch("", patched); needSnapshot {
		m.genui.NoteResync()
		return fmt.Errorf("the card moved on before the decision was applied")
	}
	m.syncConversationArtifacts()
	return nil
}

// genuiApprovalNode finds the approval node of one approval id and decodes its
// props, so a decision can be patched into it.
func genuiApprovalNode(node protocol.DeclarativeUINode, approvalID string) (string, protocol.ApprovalProps, bool) {
	return studioconv.GenUIApprovalNode(node, approvalID)
}

// conversationVerdictToken names the tone of a subagent verdict.
func conversationVerdictToken(verdict protocol.ReviewVerdict) string {
	return studioconv.VerdictToken(verdict)
}

const composerAtMaxResults = 8

// activeAtMention inspects the trailing token of text and returns the active
// @file query and byte offset of '@' when the user is typing a file mention.
func activeAtMention(text string) (query string, start int, ok bool) {
	if text == "" {
		return "", 0, false
	}
	i := len(text)
	for i > 0 {
		r, size := decodeLastRune(text[:i])
		if unicode.IsSpace(r) {
			break
		}
		i -= size
	}
	token := text[i:]
	if !strings.HasPrefix(token, "@") {
		return "", 0, false
	}
	return token[1:], i, true
}

func decodeLastRune(s string) (rune, int) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i]&0xc0 != 0x80 {
			for _, r := range s[i:] {
				return r, len(s) - i
			}
		}
	}
	return rune(s[len(s)-1]), 1
}

type scoredFilePath struct {
	path  string
	score int
}

// fuzzyMatchWorkspaceFiles ranks cached project-relative file paths against
// query without touching the filesystem on the UI thread.
func fuzzyMatchWorkspaceFiles(entries []deck.FileEntry, query string, limit int) []string {
	if limit <= 0 {
		limit = composerAtMaxResults
	}
	query = strings.TrimSpace(strings.ToLower(strings.ReplaceAll(query, `\`, "/")))
	scored := make([]scoredFilePath, 0, len(entries))
	for _, entry := range entries {
		p := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(entry.Path), `\`, "/"), "./")
		if p == "" || strings.HasSuffix(p, "/") {
			continue
		}
		if query == "" {
			scored = append(scored, scoredFilePath{path: p, score: len(p)})
			continue
		}
		score, ok := fuzzyScorePath(p, query)
		if ok {
			scored = append(scored, scoredFilePath{path: p, score: score})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score < scored[j].score
		}
		if len(scored[i].path) != len(scored[j].path) {
			return len(scored[i].path) < len(scored[j].path)
		}
		return scored[i].path < scored[j].path
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]string, len(scored))
	for i, item := range scored {
		out[i] = item.path
	}
	return out
}

// fuzzyScorePath returns a lower-is-better rank for path against a lowercase
// query. It rewards basename prefix matches, then basename/path substrings,
// then ordered subsequence matches.
func fuzzyScorePath(relPath, query string) (int, bool) {
	lower := strings.ToLower(relPath)
	base := pathpkg.Base(lower)
	if strings.HasPrefix(base, query) {
		return len(base) - len(query), true
	}
	if idx := strings.Index(base, query); idx >= 0 {
		return 100 + idx*2 + len(base), true
	}
	if idx := strings.Index(lower, query); idx >= 0 {
		return 300 + idx*2 + len(lower), true
	}
	qi := 0
	gaps := 0
	lastMatch := -1
	qRunes := []rune(query)
	for pos, r := range []rune(lower) {
		if qi < len(qRunes) && r == qRunes[qi] {
			if lastMatch >= 0 && pos > lastMatch+1 {
				gaps += pos - lastMatch - 1
			}
			lastMatch = pos
			qi++
		}
	}
	if qi != len(qRunes) {
		return 0, false
	}
	return 600 + gaps*3 + len(lower), true
}

func (m *Model) workspaceFileEntries() []deck.FileEntry {
	if m.ws != nil && len(m.ws.tree.Entries) > 0 {
		return m.ws.tree.Entries
	}
	if m.ws == nil || m.ws.root == "" {
		return m.demo.Files
	}
	return nil
}

func (m *Model) composerAtCandidates(text string) (query string, start int, matches []string) {
	query, start, ok := activeAtMention(text)
	if !ok {
		return "", 0, nil
	}
	if m.stream != nil {
		m.stream.mu.Lock()
		dismissed := m.stream.atDismissed == "@"+query
		if m.stream.atQuery != query {
			m.stream.atQuery = query
			m.stream.atIndex = 0
			if !dismissed {
				m.stream.atDismissed = ""
			}
		}
		m.stream.mu.Unlock()
		if dismissed {
			return query, start, nil
		}
	}
	matches = fuzzyMatchWorkspaceFiles(m.workspaceFileEntries(), query, composerAtMaxResults)
	return query, start, matches
}

func (m *Model) composerAtSelected(count int) int {
	if m.stream == nil || count <= 0 {
		return 0
	}
	m.stream.mu.Lock()
	defer m.stream.mu.Unlock()
	if m.stream.atIndex < 0 {
		m.stream.atIndex = 0
	}
	if m.stream.atIndex >= count {
		m.stream.atIndex = count - 1
	}
	return m.stream.atIndex
}

func (m *Model) bumpAtPopup() {
	if m.stream != nil && m.stream.atRev != nil {
		m.stream.atRev.Set(m.stream.atRev.Peek() + 1)
	}
}

func (m *Model) applyComposerAtSelection(draft *ui.Signal[string], start int, relPath string) {
	text := draft.Peek()
	if start < 0 || start > len(text) {
		return
	}
	draft.Set(text[:start] + "@" + relPath + " ")
	if m.stream != nil {
		m.stream.mu.Lock()
		m.stream.atIndex = 0
		m.stream.atQuery = ""
		m.stream.atDismissed = ""
		m.stream.mu.Unlock()
	}
	m.bumpAtPopup()
	m.composerFocus.Set(true)
}

func (m *Model) handleComposerAtKey(key ui.TextKey, draft *ui.Signal[string]) bool {
	query, start, matches := m.composerAtCandidates(draft.Peek())
	if len(matches) == 0 {
		return false
	}
	switch key.Key {
	case ui.KeyDown:
		if m.stream != nil {
			m.stream.mu.Lock()
			m.stream.atIndex = (m.stream.atIndex + 1) % len(matches)
			m.stream.mu.Unlock()
			m.bumpAtPopup()
		}
		return true
	case ui.KeyUp:
		if m.stream != nil {
			m.stream.mu.Lock()
			m.stream.atIndex = (m.stream.atIndex - 1 + len(matches)) % len(matches)
			m.stream.mu.Unlock()
			m.bumpAtPopup()
		}
		return true
	case ui.KeyEscape:
		if m.stream != nil {
			m.stream.mu.Lock()
			m.stream.atDismissed = "@" + query
			m.stream.mu.Unlock()
			m.bumpAtPopup()
		}
		return true
	case ui.KeyEnter, ui.KeyTab:
		if key.Key == ui.KeyEnter && key.Mods&ui.Shift != 0 {
			return false
		}
		idx := m.composerAtSelected(len(matches))
		m.applyComposerAtSelection(draft, start, matches[idx])
		return true
	default:
		return false
	}
}

type composerAtPopupKey struct {
	query string
	start int
	index int
	count int
	first string
	theme uint64
}

func (m *Model) composerAtPopupView(draft *ui.Signal[string]) {
	ui.DynamicOn(func() composerAtPopupKey {
		m.read()
		if m.stream != nil && m.stream.atRev != nil {
			m.stream.atRev.Get()
		}
		query, start, matches := m.composerAtCandidates(draft.Get())
		key := composerAtPopupKey{
			query: query,
			start: start,
			index: m.composerAtSelected(len(matches)),
			count: len(matches),
			theme: m.themeGeneration(),
		}
		if len(matches) > 0 {
			key.first = matches[0]
		}
		return key
	}, func(key composerAtPopupKey) {
		if key.count == 0 {
			return
		}
		_, start, matches := m.composerAtCandidates(draft.Peek())
		if len(matches) == 0 {
			return
		}
		selected := m.composerAtSelected(len(matches))
		ui.Column().Label(m.t("File suggestions")).Style(
			s.Width(s.Fill), s.Gap(2), s.Padding(6), s.Radius(10),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			for i, relPath := range matches {
				pathCopy := relPath
				active := i == selected
				row := asButton(ui.Row()).Label(pathCopy).Style(
					s.Width(s.Fill), s.MinHeight(26), s.Padding(3, 8), s.Gap(8),
					s.Align(s.Center), s.Radius(6), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					m.applyComposerAtSelection(draft, start, pathCopy)
				})
				if active {
					row.Style(s.Background(func() s.Color { return m.pal.Get().Bot.Alpha(0.14) }))
				} else {
					m.hoverFill(row, 6)
				}
				row.Children(func() {
					iconTone := "textMuted"
					textTone := "textSecondary"
					if active {
						iconTone = "accentBot"
						textTone = "textPrimary"
					}
					m.iconView("files", 13, iconTone)
					ui.Text(pathCopy).Style(
						m.codeText(12, s.SingleLine(true)), s.Grow(1), s.MinWidth(0),
						s.TextColor(m.tok(textTone)),
					).TooltipTruncated()
				})
			}
		})
	})
}
