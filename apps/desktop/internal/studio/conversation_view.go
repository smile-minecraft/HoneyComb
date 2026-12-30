package studio

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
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
	// decisions counts the local approval decisions the window itself edited,
	// so a card that painted a decision the host then refused rebuilds even
	// though its revision never moved.
	decisions uint64
	// steer holds the steering request of the running turn while it is on its
	// way, so a second click never sends the same text twice.
	steer steerState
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
		m.conversationScrollView()
		m.sessionRunView()
		ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
			m.uiText(12, s.Width(s.Fill), s.SingleLine(false), s.NoShrink(true), s.Padding(8, conversationComposerInset),
				s.Background(m.tok("bgSurface")), s.TextColor(m.tok("signalRed"))))
		ui.Show(func() bool { return !m.noBotOpen() }, m.conversationComposerView)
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
		m.conversationJumpToBottomView()
	})
	m.stream.bindViewport(viewport)
	m.anchorView()
}

// conversationJumpToBottomView is the button that floats over the corner of the
// stream while the reader sits in the history. One press puts the newest turn
// back in view and resumes following it, which is what a wheel back down to the
// tail does.
func (m *Model) conversationJumpToBottomView() {
	ui.Show(func() bool { return m.stream.offset.Get() > conversationJumpThreshold }, func() {
		label := m.t("Jump to bottom")
		button := asButton(ui.Row()).Label(label).Tooltip(label).Style(
			s.Position(s.Absolute), s.Right(conversationStreamSide), s.Bottom(conversationStreamPadding),
			s.Height(32), s.Padding(0, 12), s.Gap(6), s.NoShrink(true),
			s.Align(s.Center), s.Radius(cornerControl), s.Cursor(s.CursorPointer),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			m.panelShadow(),
		).OnClick(func() {
			m.stream.follow()
		})
		m.hoverFill(button, cornerControl)
		button.Children(func() {
			m.iconView("chevron-down", 14, "textSecondary")
			ui.Text(label).Style(
				m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("textSecondary"))),
			)
		})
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
	ui.Column().Style(s.Gap(6), s.Padding(0, 0, 6, 0), s.MaxWidth(560)).Children(func() {
		ui.Row().Children(func() {
			if agentID != "" && m.agentLogo(agentID).valid() {
				m.agentLogoView(agentID, 32, "accentHoney")
				return
			}
			m.iconView(icon, 32, "accentHoney")
		})
		ui.Text(title).Style(m.uiText(22, s.FontWeight(s.Bold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.emptyConversationText()).Style(m.uiText(13, s.SingleLine(false)), s.TextColor(m.tok("textSecondary")))
	})
}

// conversationEntryID names one transcript entry, so a binding can find it
// again after the transcript changed under it.
func conversationEntryID(entry stage.ConversationEntry) string {
	switch entry.Kind {
	case stage.EntryBotMessage:
		return entry.Message.ID
	case stage.EntryWorkGroup:
		return entry.Group.ID
	case stage.EntryUIArtifact:
		return entry.Artifact.ArtifactID
	default:
		return ""
	}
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
		for _, step := range group.Steps {
			_, _ = fmt.Fprintf(hash, "|step|%s|%s|%s|%s|%s|%s|%d",
				step.ID, step.Kind, step.FilePath, step.Label, step.Detail, step.Status, step.DurationMs)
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
						m.conversationMessageActions(message.Text)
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
		})
	})
}

// conversationMessageActions puts the actions a user's own message offers under
// its bubble: its words go back into the composer to be
// edited, or go out again exactly as they are, without another conversation.
//
// Both are icon buttons named for the message they act on, and the word is the
// tooltip. A second bare "Retry" in the window would be one word too many with
// the retry of the options row above the composer, which a reader of the
// window has no way to tell apart from this one.
func (m *Model) conversationMessageActions(text string) {
	ui.Row().Style(s.MinWidth(0), s.Gap(4), s.Justify(s.End), s.Align(s.Center)).Children(func() {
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

// conversationGroupView renders a collapsible turn work group: the capsule that
// names how long the turn worked, and, while it is open, the steps and the
// subagent result cards inside it.
func (m *Model) conversationGroupView(group protocol.TurnWorkGroup) {
	groupID := group.ID
	statusToken := conversationGroupToken(group.Status)
	// named is what the capsule says before translation, so the group's title is
	// compared with the words the capsule shows in any language.
	named := stage.CapsuleLabel(group)
	label := m.t(named)
	ui.Column().Label(m.t("Work group")+" "+groupID).Style(s.Width(s.Fill), s.Gap(6), s.Padding(0, 0, 0, conversationGutter)).Children(func() {
		capsule := asButton(ui.Row()).Expanded(!group.Collapsed).Label(label).Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.MinHeight(30), s.Padding(3, 12), s.Gap(conversationStepGap),
			s.Align(s.Center), s.Radius(cornerPill), s.Background(m.tok("bgSurface")), s.Cursor(s.CursorPointer),
			jellyButtonMotion(),
		).OnClick(func() {
			m.act(func() error {
				m.shell.Stage().Conversation().ToggleGroup(groupID)
				return nil
			})
		})
		m.hoverFill(capsule, 15)
		capsule.Children(func() {
			chevron := "chevron-right"
			if !group.Collapsed {
				chevron = "chevron-down"
			}
			m.iconView(chevron, conversationStepIcon, "textMuted")
			ui.Text(label).Style(
				m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(statusToken))),
			)
			if len(group.Steps) > 1 {
				ui.Text(m.tf("%d steps", len(group.Steps))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
			if group.Title != "" && group.Title != named {
				ui.Text(group.Title).Style(m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
			}
		})
		if group.Collapsed {
			return
		}
		m.activityLog(group.Steps)
		for _, result := range group.SubagentResults {
			m.conversationResultCard(result)
		}
	})
}

// stepDetailLine puts what a step reported on one line, without the Markdown
// fences agents wrap the output of a command in.
func stepDetailLine(detail string) string {
	var words []string
	for line := range strings.Lines(detail) {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			words = append(words, strings.Fields(line)...)
		}
	}
	return strings.Join(words, " ")
}

// conversationResultCard renders one subagent result inside an open work group.
func (m *Model) conversationResultCard(result protocol.SubagentResultCard) {
	role := strings.TrimSpace(string(result.Role))
	model := strings.TrimSpace(result.Model)
	subAgent := inferAgentLogoID(result.Model, string(result.Role), result.Title)
	ui.Column().Label(m.t("Subagent result")+" "+result.Title).Style(
		s.Margin(4, 0, 0, conversationStepIcon+conversationStepGap), s.Padding(14), s.Radius(cornerCard), s.Background(m.tok("bgSurface")), s.Gap(6), m.jellyCardShadow(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if subAgent != "" {
				m.agentLogoView(subAgent, 14, "accentHoney")
			}
			ui.Text(result.Title).Style(
				m.uiText(12, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(m.tok("textPrimary"))),
			)
			if result.DurationMs > 0 {
				ui.Text(stage.FormatDuration(result.DurationMs)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if result.Verdict != "" {
				m.conversationChip(string(result.Verdict), conversationVerdictToken(result.Verdict))
			}
			if role != "" {
				ui.Text(role).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
			if model != "" {
				ui.Text(model).Style(m.metaText(), s.MinWidth(0), s.TextColor(m.tok("textMuted")))
			}
		})
		if result.Summary != "" {
			ui.Text(result.Summary).Style(
				m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("textSecondary"))),
			)
		}
	})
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
	ui.Row().Label(label).Style(
		s.MinHeight(22), s.Padding(2, 10), s.Radius(cornerPill), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center),
		s.Background(m.chipFill(token)),
	).Children(func() {
		ui.Text(label).Style(
			m.uiText(10, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("textPrimary"))),
		)
	})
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
		s.Width(s.Fill), s.NoShrink(true), s.Padding(0, conversationComposerInset, 0, conversationComposerInset),
	).OnFileDrop(m.attachFiles).OnFileDragOver(func(over bool) {
		m.composerDrop.Set(over)
	}).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(12, 16, 10, 18), s.Gap(6), s.Radius(24),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(func() s.Color {
				if m.composerDrop.Get() || m.composerFocus.Get() {
					return m.pal.Get().Honey.Alpha(0.65)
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
			area := ui.TextAreaBase(draft).Lines(1, conversationComposerLines).Placeholder(m.composerPlaceholder)
			area.OnTextKey(func(key ui.TextKey) bool {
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
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.End)).Children(func() {
				// The menus take a second line when one is too narrow, so that they
				// keep the value they are set to and never push the send button out.
				ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Wrap(true), s.Align(s.Center), s.AlignContent(s.Center), s.MinHeight(iconButtonSize)).Children(func() {
					ui.Dynamic(func() {
						m.read()
						m.agentPicker()
						m.accountPicker()
						m.optionPickers()
						m.newConversationWorktreeToggle()
						m.botEscalatePress()
					})
				})
				m.iconButton("attach", m.t("Attach images"), never, m.pickAttachments)
				ui.Show(func() bool {
					m.rev.Get()
					return m.steerAvailable()
				}, func() {
					steer := m.textButtonDyn(m.tDyn("Steer"), func() bool {
						return m.stream != nil && !m.stream.steer.busy
					}, m.steerComposer)
					steer.Label(m.t("Steer running turn")).Disabled(func() bool {
						return m.stream != nil && m.stream.steer.busy
					}).Style(s.Height(34))
				})
				send := m.iconButton("send", m.t("Send message"), func() bool {
					m.composerImagesRev.Get()
					return strings.TrimSpace(draft.Get()) != "" || m.composerHasImages()
				}, submit)
				send.Style(s.Width(34), s.Height(34), s.Radius(17), s.Background(func() s.Color {
					m.composerImagesRev.Get()
					if strings.TrimSpace(draft.Get()) != "" || m.composerHasImages() {
						return m.pal.Get().Honey.Alpha(0.28).Over(m.pal.Get().Elevated)
					}
					return m.pal.Get().Text.Alpha(0.05)
				}))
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
		card.problem = "This card could not be rendered: " + err.Error()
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
					settle("The GenUI action failed: " + ackErr.Error())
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
		return genuiAckReplayReason
	}
	if genuiAckRefused(ack) {
		return genuiAckReason(ack)
	}
	return ""
}

func genuiAckRefused(ack protocol.UIActionAck) bool {
	switch ack.Status {
	case protocol.UIActionAckDenied, protocol.UIActionAckSessionInactive, protocol.UIActionAckError:
		return true
	default:
		return false
	}
}

// genuiAckReason turns a refused ack into the line the stage footer shows.
func genuiAckReason(ack protocol.UIActionAck) string {
	if message := strings.TrimSpace(ack.Message); message != "" {
		return message
	}
	return "The host refused the action (" + string(ack.Status) + ")"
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
	if node.Type == protocol.UINodeApproval && len(node.Props) > 0 {
		var props protocol.ApprovalProps
		if err := json.Unmarshal(node.Props, &props); err == nil && props.ApprovalID == approvalID {
			return node.ID, props, true
		}
	}
	for _, child := range node.Children {
		if nodeID, props, found := genuiApprovalNode(child, approvalID); found {
			return nodeID, props, true
		}
	}
	return "", protocol.ApprovalProps{}, false
}

// conversationGroupToken names the tone of a work group status.
func conversationGroupToken(status protocol.TurnWorkGroupStatus) string {
	switch status {
	case protocol.TurnStatusRunning:
		return "accentBot"
	case protocol.TurnStatusFailed:
		return "signalRed"
	case protocol.TurnStatusCancelled:
		return "textMuted"
	default:
		return "textSecondary"
	}
}

// conversationStepToken names the tone of one work step status.
func conversationStepToken(status protocol.TurnWorkGroupStatus) string {
	switch status {
	case protocol.TurnStatusRunning:
		return "accentBot"
	case protocol.TurnStatusFailed:
		return "signalRed"
	case protocol.TurnStatusCancelled:
		return "textMuted"
	default:
		return "textMuted"
	}
}

// conversationStepIconDefault names the icon of a step that says nothing about
// the work it did: the agent that ran it.
const conversationStepIconDefault = "bot"

// conversationStepKindIcons names the icon of each kind a step reports doing.
var conversationStepKindIcons = map[string]string{
	"thinking": "inspect", "reasoning": "inspect", "file_change": "editor", "permission_request": "key", "subagent_report": "bot",

	"read": "files", "list": "files", "view": "files", "open": "files", "load": "files",
	"edit": "editor", "write": "editor", "apply": "editor",
	"run": "terminal", "command": "terminal", "shell": "terminal", "exec": "terminal",
	"build": "terminal", "test": "terminal",
	"search": "search", "grep": "search", "find": "search", "query": "search",
	"browse": "browser", "browser": "browser", "fetch": "browser", "web": "browser",
	"diff": "diff", "compare": "diff", "review": "diff",
	"git": "branch", "branch": "branch", "commit": "branch", "worktree": "branch", "pr": "branch",
	"tool": "plug", "mcp": "plug", "plugin": "plug", "integration": "plug", "connect": "plug",
	"check": "check", "verify": "check", "validate": "check",
	"inspect": "inspect", "plan": "inspect", "think": "inspect", "reason": "inspect",
	"agent": "bot", "subagent": "bot", "delegate": "bot", "ask": "bot", "model": "bot",
}

// conversationStepIconWords reads the icon of the work a step describes from
// the words of its label and detail, in the order the words win: a step that
// names a diff is a diff before it is an edit, and one that names a command is
// a command before it is the file it mentions.
var conversationStepIconWords = []struct {
	icon  string
	words []string
}{
	{"diff", []string{"diff", "patch", "compare", "review"}},
	{"browser", []string{"browser", "page", "web", "url", "screenshot", "navigat", "http"}},
	{"files", []string{"read", "file", "open", "list", "load", "folder"}},
	{"search", []string{"search", "grep", "find", "query", "lookup", "locate"}},
	{"branch", []string{"branch", "git", "commit", "worktree", "merge", "rebase", "checkout", "push", "pull"}},
	{"plug", []string{"plugin", "mcp", "integration", "install", "connect", "api"}},
	{"terminal", []string{"run", "command", "shell", "script", "terminal", "build", "test", "compile", "exec"}},
	{"editor", []string{"edit", "write", "appl", "refactor", "rename", "add", "draft", "creat"}},
	{"inspect", []string{"inspect", "plan", "think", "reason", "decide", "analyz", "analys", "consider"}},
	{"bot", []string{"agent", "subagent", "delegate", "model", "ask", "spawn"}},
	{"check", []string{"check", "verif", "confirm", "validat"}},
}

// conversationStepIconName picks the icon of one work step: the icon of what it
// failed to do or stopped doing, else of the kind of work it reports, else of
// the work its label and detail describe, and the agent's own icon for a step
// that says nothing about either.
func conversationStepIconName(step protocol.TurnWorkStep) string {
	switch step.Status {
	case protocol.TurnStatusFailed:
		return "warning"
	case protocol.TurnStatusCancelled:
		return "pause"
	}
	if icon, ok := conversationStepKindIcons[strings.ToLower(strings.TrimSpace(step.Kind))]; ok {
		return icon
	}
	if step.Kind == "tool_call" || step.Kind == "tool_result" {
		label := strings.ToLower(strings.TrimSpace(step.Label))
		switch {
		case strings.HasPrefix(label, "file "), step.FilePath != "":
			return "files"
		case strings.HasPrefix(label, "mcp "):
			return "plug"
		case strings.HasPrefix(label, "thinking"):
			return "inspect"
		case strings.HasPrefix(label, "rg "), strings.HasPrefix(label, "grep "):
			return "search"
		case strings.HasPrefix(label, "git "):
			return "branch"
		case strings.HasPrefix(label, "$ "), strings.HasPrefix(label, "go "), strings.HasPrefix(label, "ls "), strings.HasPrefix(label, "bash "):
			return "terminal"
		}
		return "plug"
	}
	said := step.Label + " " + step.Detail
	for _, guess := range conversationStepIconWords {
		if conversationStepSaid(said, guess.words) {
			return guess.icon
		}
	}
	return conversationStepIconDefault
}

// conversationStepSaid reports whether any word of what a step said starts with
// one of the words of a guess, so that a step that ran is a run and one that
// edited is an edit.
func conversationStepSaid(said string, words []string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(said), func(r rune) bool { return r < 'a' || r > 'z' }) {
		for _, want := range words {
			if strings.HasPrefix(word, want) {
				return true
			}
		}
	}
	return false
}

// conversationVerdictToken names the tone of a subagent verdict.
func conversationVerdictToken(verdict protocol.ReviewVerdict) string {
	switch verdict {
	case protocol.VerdictApprove:
		return "statusSuccess"
	case protocol.VerdictConcerns:
		return "statusReview"
	case protocol.VerdictReject:
		return "signalRed"
	default:
		return "textMuted"
	}
}
