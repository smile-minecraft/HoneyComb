package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Stream layout metrics.
const (
	conversationStreamPadding = 18
	conversationStreamSide    = 24
	conversationStreamGap     = 14
	conversationComposerInset = 16
	conversationComposerBar   = 12
	conversationComposerField = 36
	conversationComposerSend  = 74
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
}

// genuiCard is the rendered view of one inline GenUI artifact at one revision
// and one theme generation. A card is rebuilt when either changes, so a patch
// that streams in shows at once and a hot theme switch repaints the whole card
// without a reload.
type genuiCard struct {
	revision int
	theme    uint64
	view     *pluginui.View
	problem  string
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
// tail stops there, which is what resumes following the newest content.
func (st *conversationStreamState) scrollBy(delta float32) bool {
	if delta == 0 {
		return false
	}
	current := st.offset.Peek()
	next := current - delta
	if next < 0 {
		next = 0
	}
	if next == current {
		return false
	}
	st.offset.Set(next)
	return true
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

// conversationStreamView renders the stage conversation as native MyGo widgets:
// the scrolling transcript above a fixed composer field. It is laid out below
// the canvas view switcher, over the canvas rectangle, so the switcher keeps
// its pointer targets while the stream content is a real widget tree.
func (m *Model) conversationStreamView() {
	ui.Column().Label("Conversation").Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0),
		s.Top(stage.SwitcherHeight), s.Bottom(0),
	).Children(func() {
		m.conversationScrollView()
		m.conversationComposerView()
	})
}

// conversationScrollView is the transcript viewport. The content column is
// anchored to the bottom edge of the viewport rather than to the top, so a
// stream that follows the tail keeps the newest entry in view without measuring
// anything: as entries arrive the column grows upward from the same anchor.
func (m *Model) conversationScrollView() {
	ui.Box().Label("Conversation stream").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	).OnScroll(func(e ui.ScrollEvent) bool {
		return m.scrollConversation(e)
	}).Children(func() {
		m.conversationStreamContent()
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
	entries string
	theme   uint64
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
		session: shell.Sidebar().SelectedID(),
		entries: strings.Join(ids, "|"),
		theme:   m.pal.Get().Generation,
	}
}

// conversationStreamContent renders the transcript entries of the open session.
func (m *Model) conversationStreamContent() {
	ui.DynamicOn(m.conversationStreamListKey, func(conversationStreamListKey) {
		entries := m.shell.Stage().Conversation().Entries()
		ui.Column().Label("Conversation stream content").Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0),
			s.Bottom(func() s.Length { return s.Px(-m.stream.offset.Get()) }),
			s.Padding(conversationStreamPadding, conversationStreamSide),
			s.Gap(conversationStreamGap),
		).Children(func() {
			if len(entries) == 0 {
				ui.Text("No messages in this session").Style(
					m.uiText(13, s.SingleLine(false), s.TextColor(m.tok("textMuted"))),
				)
				return
			}
			for _, entry := range entries {
				m.conversationEntryView(conversationEntryID(entry), entry.Kind)
			}
		})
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
// text of a streaming message, the collapsed state of a work group or the
// revision of a GenUI card moves the digest, and only that entry rebuilds.
func conversationEntryDigest(entry stage.ConversationEntry) uint64 {
	hash := fnv.New64a()
	switch entry.Kind {
	case stage.EntryBotMessage:
		message := entry.Message
		_, _ = fmt.Fprintf(hash, "message|%s|%s|%t|%s|%d|%d",
			message.Author, string(message.Badge), message.Streaming, message.Text,
			message.Timestamp.UnixNano(), len(message.Text))
	case stage.EntryWorkGroup:
		group := entry.Group
		_, _ = fmt.Fprintf(hash, "group|%s|%t|%s|%d|%d",
			group.Title, group.Collapsed, group.Status, group.DurationMs, len(group.Steps))
		for _, step := range group.Steps {
			_, _ = fmt.Fprintf(hash, "|step|%s|%s|%s|%s|%d",
				step.ID, step.Label, step.Detail, step.Status, step.DurationMs)
		}
		for _, result := range group.SubagentResults {
			_, _ = fmt.Fprintf(hash, "|card|%s|%s|%s|%s|%s|%d",
				result.RunID, result.Title, result.Role, result.Summary, result.Verdict, result.DurationMs)
		}
	case stage.EntryUIArtifact:
		_, _ = fmt.Fprintf(hash, "artifact|%s|%s|%d",
			entry.Artifact.ArtifactID, entry.Artifact.Title, entry.Artifact.Revision)
	}
	return hash.Sum64()
}

// conversationEntryView binds one transcript entry to its own key, so the entry
// re-renders on its own content and never because a neighbour streamed.
func (m *Model) conversationEntryView(id string, kind stage.EntryKind) {
	ui.DynamicOn(func() conversationEntryKey {
		m.read()
		key := conversationEntryKey{id: id, theme: m.pal.Get().Generation}
		if entry, ok := m.conversationEntry(id, kind); ok {
			key.digest = conversationEntryDigest(entry)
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

// conversationMessageView renders one bot message: the author line with the
// author badge, and the body as Markdown in the active theme.
func (m *Model) conversationMessageView(message stage.BotMessage) {
	ui.Column().Label("Message "+message.ID).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			avatar := string(message.Avatar)
			if avatar == "" {
				avatar = string(stage.TokenAvatarBot)
			}
			ui.Box().Style(s.Width(24), s.Height(24), s.Radius(7), s.Background(m.tok(avatar))).Children(func() {
				ui.Text(genuiInitial(message.Author)).Style(
					m.uiText(11, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("bgCanvas"))),
				)
			})
			ui.Text(message.Author).Style(
				m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("textPrimary"))),
			)
			if message.Badge != "" {
				token := "accentBot"
				if message.Badge == stage.BadgeApp {
					token = "signalHoney"
				}
				m.conversationChip(string(message.Badge), token)
			}
			ui.Text(stage.FormatClock(message.Timestamp)).Style(
				m.metaText(), s.TextColor(m.tok("textMuted")),
			)
			if message.Streaming {
				m.conversationChip("Streaming", "statusSuccess")
			}
		})
		m.markdownColumn(message.Text, 6)
	})
}

// conversationGroupView renders a collapsible turn work group: the capsule that
// names how long the turn worked, and, while it is open, the steps and the
// subagent result cards inside it.
func (m *Model) conversationGroupView(group protocol.TurnWorkGroup) {
	groupID := group.ID
	statusToken := conversationGroupToken(group.Status)
	ui.Column().Label("Work group "+groupID).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		capsule := ui.Row().Label(stage.CapsuleLabel(group)).Style(
			s.Width(s.Fill), s.Height(30), s.Padding(0, 12), s.Gap(8), s.Radius(15), s.Align(s.Center),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
			s.Cursor(s.CursorPointer),
		).OnClick(func() {
			m.act(func() error {
				m.shell.Stage().Conversation().ToggleGroup(groupID)
				return nil
			})
		})
		m.hoverFill(capsule, 15)
		capsule.Children(func() {
			ui.Text(stage.CapsuleLabel(group)).Style(
				m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(statusToken))),
			)
			if group.Title != "" && group.Title != stage.CapsuleLabel(group) {
				ui.Text(group.Title).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
			chevron := ">"
			if !group.Collapsed {
				chevron = "v"
			}
			ui.Text(chevron).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		})
		if group.Collapsed {
			return
		}
		for _, step := range group.Steps {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(m.tok(conversationStepToken(step.Status))))
				ui.Text(step.Label).Style(
					m.uiText(12, s.SingleLine(true), s.TextColor(m.tok("textSecondary"))),
				)
				if step.Detail != "" {
					ui.Text(step.Detail).Style(
						m.uiText(11, s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted"))),
					)
				}
				if step.DurationMs > 0 {
					ui.Text(stage.FormatDuration(step.DurationMs)).Style(
						m.metaText(), s.TextColor(m.tok("textMuted")),
					)
				}
			})
		}
		for _, result := range group.SubagentResults {
			m.conversationResultCard(result)
		}
	})
}

// conversationResultCard renders one subagent result inside an open work group.
func (m *Model) conversationResultCard(result protocol.SubagentResultCard) {
	meta := string(result.Role)
	if model := strings.TrimSpace(result.Model); model != "" {
		meta += " / " + model
	}
	ui.Column().Label("Subagent result "+result.Title).Style(
		s.Width(s.Fill), s.Padding(10), s.Gap(3), s.Radius(8), s.Margin(0, 0, 0, 14),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(result.Title).Style(
				m.uiText(12, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(m.tok("textPrimary"))),
			)
			if result.DurationMs > 0 {
				ui.Text(stage.FormatDuration(result.DurationMs)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
			}
		})
		ui.Text(meta).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		if result.Summary != "" {
			ui.Text(result.Summary).Style(
				m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("textSecondary"))),
			)
		}
		if result.Verdict != "" {
			m.conversationChip(string(result.Verdict), conversationVerdictToken(result.Verdict))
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
	ui.Column().Label("GenUI card "+entry.ArtifactID).Style(
		s.Width(s.Fill), s.Padding(12), s.Gap(10), s.Radius(10),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(
				m.uiText(14, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(m.tok("textPrimary"))),
			)
			m.conversationChip(fmt.Sprintf("Rev %d", entry.Revision), "textMuted")
		})
		if !held {
			ui.Text("The host no longer serves this card.").Style(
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

// conversationChip paints one small rounded label, such as a badge or a
// revision.
func (m *Model) conversationChip(label, token string) {
	ui.Row().Label(label).Style(
		s.Height(18), s.Padding(0, 6), s.Radius(9), s.Justify(s.Center), s.Align(s.Center),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok(token)),
	).Children(func() {
		ui.Text(label).Style(
			m.uiText(10, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(token))),
		)
	})
}

// conversationComposerView is the fixed native composer at the bottom of the
// stream. It is a real ui.TextInput in normal flow, which is what gives the
// field IME support for Traditional Chinese composition: the field keeps its
// own editing state, and only the submitted text ever reaches the stage.
func (m *Model) conversationComposerView() {
	draft := ui.NewSignal("")
	ui.Watch(draft.Get, func(text, _ string) {
		conversation := m.shell.Stage().Conversation()
		if conversation.Composer().Draft == text {
			return
		}
		conversation.SetDraft(text)
		m.refresh()
	})
	submit := func() {
		m.act(func() error {
			outcome, err := m.shell.KeyStage(stage.KeyEnter)
			m.echoSent(outcome)
			return err
		})
		draft.Set("")
	}
	ui.Row().Label("Conversation composer").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(conversationComposerBar, conversationComposerInset),
		s.Gap(8), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.TextInput(draft).Placeholder("Message").OnSubmit(submit).Label("Message composer").Style(
			s.Grow(1), s.MinWidth(0), s.Height(conversationComposerField),
		)
		m.pill("Send", func() bool { return false }, func() {
			if strings.TrimSpace(draft.Peek()) == "" {
				return
			}
			submit()
		}).Label("Send message")
	})
}

// genuiCard returns the rendered view of one inline artifact, rebuilding it
// only when the artifact revision or the theme generation changed.
func (m *Model) genuiCard(artifact protocol.UIArtifact) (*pluginui.View, string) {
	theme := m.shell.ThemeGeneration()
	m.stream.mu.Lock()
	cached := m.stream.cards[artifact.ID]
	m.stream.mu.Unlock()
	if cached != nil && cached.revision == artifact.Revision && cached.theme == theme {
		return cached.view, cached.problem
	}
	card := &genuiCard{revision: artifact.Revision, theme: theme}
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
				if genuiAckRefused(ack) {
					settle(genuiAckReason(ack))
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

// genuiRequestSeq numbers the action request ids of the window. A request id is
// the host's idempotency key, so every attempt takes a new one.
var genuiRequestSeq atomic.Int64

// genuiRequestID allocates the idempotency key of one action attempt.
func (m *Model) genuiRequestID() string {
	return fmt.Sprintf("studio-%d", genuiRequestSeq.Add(1))
}

// genuiAckRefused reports whether the host refused an action.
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
	if _, needSnapshot := m.genui.ApplyPatch(patched); needSnapshot {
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
		return "statusSuccess"
	}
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

// genuiInitial returns the up to two leading letters naming an author.
func genuiInitial(name string) string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) == 0 {
		return "?"
	}
	return strings.ToUpper(string(runes[0]))
}
