package stage

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Conversation layout metrics.
const (
	conversationPadding      = 20.0
	conversationGutter       = 56.0
	conversationAvatar       = 40.0
	conversationAvatarCorner = 12.0
	conversationHeader       = 22.0
	conversationLine         = 20.0
	conversationGap          = 12.0
	conversationCapsule      = 32.0
	conversationStep         = 24.0
	conversationResult       = 70.0
	conversationResultGap    = 8.0
	conversationResultInset  = 16.0
	conversationCorner       = 10.0
	conversationBodyFont     = 13.0
	conversationMetaFont     = 11.0
	conversationBadgeHeight  = 14.0
	conversationArtifact     = 220.0
	composerHeight           = 60.0
	composerPadding          = 12.0
	composerButtonWidth      = 76.0
	composerButtonGap        = 10.0
	composerPlaceholder      = "Message"
	composerSendLabel        = "Send"
	defaultGroupTitle        = "Work"
	leadAuthor               = "Lead"
)

// AuthorBadge classifies a transcript author the way a chat client does.
type AuthorBadge string

const (
	// BadgeApp marks the primary app agent.
	BadgeApp AuthorBadge = "APP"
	// BadgeBot marks a domain bot.
	BadgeBot AuthorBadge = "BOT"
)

// BotMessage is one Discord-style bot utterance in the transcript.
type BotMessage struct {
	ID        string
	SessionID string
	TurnID    string
	Author    string
	Avatar    Token
	Badge     AuthorBadge
	// FromUser marks what the person at the window wrote. Badges tell apps
	// and bots apart, so such a message has none.
	FromUser  bool
	Timestamp time.Time
	Text      string
	Streaming bool
	// Attachments are the images and files of the message. The bytes are not
	// carried here: the window reads an image by the reference inside it, so a
	// transcript stays small and a message may be attachments alone.
	Attachments []MessageImage
}

// MessageImage is one attachment a transcript message carries. It names the
// stored file and the type it holds; the bytes come from the daemon once the
// window reads them. An image carries its width and height, while a document
// or a source file carries neither.
type MessageImage struct {
	ID       string
	Name     string
	MIMEType string
	Bytes    int
	Width    int
	Height   int
}

// EntryKind distinguishes bot messages from collapsible work groups and
// embedded GenUI cards.
type EntryKind string

const (
	// EntryBotMessage is a bot message entry.
	EntryBotMessage EntryKind = "bot_message"
	// EntryWorkGroup is a collapsible turn work group entry.
	EntryWorkGroup EntryKind = "work_group"
	// EntryUIArtifact is an inline GenUI card embedded in the transcript.
	EntryUIArtifact EntryKind = "ui_artifact"
)

// UIArtifactEntry is the transcript presentation state of one inline GenUI
// card. The card content belongs to the GenUI feed, so the headless model
// carries only what the transcript stacks and scrolls: the artifact identity,
// the revision it shows, and the height the card takes.
type UIArtifactEntry struct {
	ArtifactID string
	Title      string
	Revision   int
	Height     float64
}

// ConversationEntry is a read-only snapshot of one transcript entry.
type ConversationEntry struct {
	Kind     EntryKind
	Message  BotMessage
	Group    protocol.TurnWorkGroup
	Artifact UIArtifactEntry
	Rect     Rect
}

// conversationEntry is the mutable internal transcript entry.
type conversationEntry struct {
	kind     EntryKind
	message  BotMessage
	group    protocol.TurnWorkGroup
	artifact UIArtifactEntry
	rect     Rect
}

// Composer models the minimal message composer pinned to the bottom of the
// stream.
type Composer struct {
	Draft    string
	Disabled bool
}

// CanSend reports whether the draft can be submitted.
func (c Composer) CanSend() bool {
	return !c.Disabled && strings.TrimSpace(c.Draft) != ""
}

// AppendText appends typed text to the draft while the composer is enabled.
func (c *Composer) AppendText(text string) bool {
	if c.Disabled || text == "" {
		return false
	}
	c.Draft += text
	return true
}

// Backspace removes the last rune of the draft.
func (c *Composer) Backspace() bool {
	runes := []rune(c.Draft)
	if len(runes) == 0 {
		return false
	}
	c.Draft = string(runes[:len(runes)-1])
	return true
}

// Clear empties the draft and reports whether anything was cleared.
func (c *Composer) Clear() bool {
	if c.Draft == "" {
		return false
	}
	c.Draft = ""
	return true
}

// Submit returns the trimmed draft and clears it when the composer can send.
func (c *Composer) Submit() (string, bool) {
	if !c.CanSend() {
		return "", false
	}
	text := strings.TrimSpace(c.Draft)
	c.Draft = ""
	return text, true
}

// ConversationView renders the lead-agent transcript of bot messages and
// collapsible turn work groups.
type ConversationView struct {
	entries    []conversationEntry
	composer   Composer
	bounds     Rect
	seenEvents map[string]struct{}
	groupSeq   int
}

// NewConversationView returns an empty transcript with an enabled composer.
func NewConversationView() *ConversationView {
	return &ConversationView{seenEvents: make(map[string]struct{})}
}

// SetBounds records the viewport and reflows the transcript.
func (v *ConversationView) SetBounds(bounds Rect) {
	v.bounds = normalizeRect(bounds)
	v.relayout()
}

// Entries returns a snapshot of the transcript entries with their rectangles.
func (v *ConversationView) Entries() []ConversationEntry {
	out := make([]ConversationEntry, 0, len(v.entries))
	for _, entry := range v.entries {
		out = append(out, ConversationEntry{
			Kind:     entry.kind,
			Message:  entry.message,
			Group:    cloneGroup(entry.group),
			Artifact: entry.artifact,
			Rect:     entry.rect,
		})
	}
	return out
}

// Messages returns every bot message in transcript order.
func (v *ConversationView) Messages() []BotMessage {
	out := make([]BotMessage, 0, len(v.entries))
	for _, entry := range v.entries {
		if entry.kind == EntryBotMessage {
			out = append(out, entry.message)
		}
	}
	return out
}

// Groups returns every work group in transcript order.
func (v *ConversationView) Groups() []protocol.TurnWorkGroup {
	out := make([]protocol.TurnWorkGroup, 0, len(v.entries))
	for _, entry := range v.entries {
		if entry.kind == EntryWorkGroup {
			out = append(out, cloneGroup(entry.group))
		}
	}
	return out
}

// Composer returns the current composer state.
func (v *ConversationView) Composer() Composer { return v.composer }

// SetDraft replaces the draft text, ignoring the write while disabled.
func (v *ConversationView) SetDraft(text string) bool {
	if v.composer.Disabled {
		return false
	}
	v.composer.Draft = text
	return true
}

// ClearDraft empties the draft and reports whether anything was cleared.
func (v *ConversationView) ClearDraft() bool { return v.composer.Clear() }

// SubmitDraft sends the draft through the composer.
func (v *ConversationView) SubmitDraft() (string, bool) { return v.composer.Submit() }

// SetComposerDisabled toggles whether the composer accepts input.
func (v *ConversationView) SetComposerDisabled(disabled bool) { v.composer.Disabled = disabled }

// appendMessage appends a bot message entry, filling the default avatar and
// badge for its author.
func (v *ConversationView) appendMessage(message BotMessage) {
	if message.Author == "" {
		message.Author = leadAuthor
	}
	if message.Badge == "" && !message.FromUser {
		if message.Author == leadAuthor {
			message.Badge = BadgeApp
		} else {
			message.Badge = BadgeBot
		}
	}
	if message.Avatar == TokenNone {
		message.Avatar = avatarForBadge(message.Badge)
	}
	v.entries = append(v.entries, conversationEntry{kind: EntryBotMessage, message: message})
}

// AppendMessage appends a bot message entry and reflows the transcript.
func (v *ConversationView) AppendMessage(message BotMessage) {
	v.appendMessage(message)
	v.relayout()
}

// UpsertMessage installs a message, replacing the one with the same id in
// place. A reply that streams in keeps one entry this way instead of adding a
// row per chunk.
func (v *ConversationView) UpsertMessage(message BotMessage) {
	for i := range v.entries {
		if v.entries[i].kind != EntryBotMessage || v.entries[i].message.ID != message.ID {
			continue
		}
		current := v.entries[i].message
		current.Text = message.Text
		current.Streaming = message.Streaming
		v.entries[i].message = current
		v.relayout()
		return
	}
	v.AppendMessage(message)
}

// RemoveMessage drops one message and reports whether it was there.
func (v *ConversationView) RemoveMessage(id string) bool {
	for i := range v.entries {
		if v.entries[i].kind == EntryBotMessage && v.entries[i].message.ID == id {
			v.entries = append(v.entries[:i], v.entries[i+1:]...)
			v.relayout()
			return true
		}
	}
	return false
}

// avatarForBadge returns the avatar token of an author badge.
func avatarForBadge(badge AuthorBadge) Token {
	if badge == BadgeApp {
		return TokenAvatarLead
	}
	return TokenAvatarBot
}

// cloneGroup copies a work group so callers never share its slices.
func cloneGroup(group protocol.TurnWorkGroup) protocol.TurnWorkGroup {
	out := group
	out.Steps = append([]protocol.TurnWorkStep(nil), group.Steps...)
	out.SubagentResults = append([]protocol.SubagentResultCard(nil), group.SubagentResults...)
	if group.EndedAt != nil {
		ended := *group.EndedAt
		out.EndedAt = &ended
	}
	return out
}

// UpsertWorkGroup installs an authoritative work group, replacing the group
// with the same id when it is already in the transcript.
func (v *ConversationView) UpsertWorkGroup(group protocol.TurnWorkGroup) {
	for i := range v.entries {
		if v.entries[i].kind == EntryWorkGroup && v.entries[i].group.ID == group.ID {
			v.entries[i].group = cloneGroup(group)
			v.relayout()
			return
		}
	}
	v.entries = append(v.entries, conversationEntry{kind: EntryWorkGroup, group: cloneGroup(group)})
	v.relayout()
}

// UpsertUIArtifact installs an inline GenUI card in the transcript, replacing
// the card of the same artifact id when it is already embedded, and reports
// whether anything changed. A new card lands at the tail of the transcript,
// below the turn that produced it. The host keeps the card content in its GenUI
// feed, so a revision bump only moves the revision the slot shows.
func (v *ConversationView) UpsertUIArtifact(artifactID, title string, revision int) bool {
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" {
		return false
	}
	for i := range v.entries {
		if v.entries[i].kind != EntryUIArtifact || v.entries[i].artifact.ArtifactID != artifactID {
			continue
		}
		entry := &v.entries[i].artifact
		changed := entry.Revision != revision || entry.Title != title
		entry.Revision = revision
		entry.Title = title
		if changed {
			v.relayout()
		}
		return changed
	}
	v.entries = append(v.entries, conversationEntry{
		kind: EntryUIArtifact,
		artifact: UIArtifactEntry{
			ArtifactID: artifactID,
			Title:      title,
			Revision:   revision,
			Height:     conversationArtifact,
		},
	})
	v.relayout()
	return true
}

// CloseUIArtifact drops an embedded GenUI card from the transcript and reports
// whether it was there. It is how a card the host retired, or one that belongs
// to another session, leaves the stream.
func (v *ConversationView) CloseUIArtifact(artifactID string) bool {
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" {
		return false
	}
	for i := range v.entries {
		if v.entries[i].kind == EntryUIArtifact && v.entries[i].artifact.ArtifactID == artifactID {
			v.entries = append(v.entries[:i], v.entries[i+1:]...)
			v.relayout()
			return true
		}
	}
	return false
}

// SetArtifactHeight records the height the native card measured, so the
// headless layout stacks the following entries where the card really ends.
func (v *ConversationView) SetArtifactHeight(artifactID string, height float64) bool {
	if height <= 0 {
		return false
	}
	for i := range v.entries {
		if v.entries[i].kind == EntryUIArtifact && v.entries[i].artifact.ArtifactID == artifactID {
			if v.entries[i].artifact.Height == height {
				return false
			}
			v.entries[i].artifact.Height = height
			v.relayout()
			return true
		}
	}
	return false
}

// Artifacts returns every GenUI card embedded in the transcript, in transcript
// order.
func (v *ConversationView) Artifacts() []UIArtifactEntry {
	out := make([]UIArtifactEntry, 0, len(v.entries))
	for _, entry := range v.entries {
		if entry.kind == EntryUIArtifact {
			out = append(out, entry.artifact)
		}
	}
	return out
}

// HasArtifact reports whether a GenUI card with the id is embedded in the
// transcript.
func (v *ConversationView) HasArtifact(artifactID string) bool {
	if artifactID == "" {
		return false
	}
	for _, entry := range v.entries {
		if entry.kind == EntryUIArtifact && entry.artifact.ArtifactID == artifactID {
			return true
		}
	}
	return false
}

// ApplyStreamEvent folds one incremental agent stream event into the
// transcript. Duplicate event ids are ignored, so a replayed stream is
// idempotent. Text events extend a streaming bot message; every other kind is
// grouped into a collapsed turn work group.
func (v *ConversationView) ApplyStreamEvent(ev protocol.AgentStreamEvent) {
	if id := strings.TrimSpace(ev.ID); id != "" {
		if _, seen := v.seenEvents[id]; seen {
			return
		}
		v.seenEvents[id] = struct{}{}
	}
	if ev.Kind == protocol.StreamEventText {
		v.applyTextEvent(ev)
	} else {
		v.applyStepEvent(ev)
	}
	v.relayout()
}

// applyTextEvent appends streamed text to the trailing bot message of the
// same session, turn, and author, or opens a new bot message.
func (v *ConversationView) applyTextEvent(ev protocol.AgentStreamEvent) {
	author := firstNonEmpty(ev.Actor, ev.Model, leadAuthor)
	if n := len(v.entries); n > 0 {
		last := &v.entries[n-1]
		if last.kind == EntryBotMessage &&
			last.message.Author == author &&
			last.message.TurnID == ev.TurnID &&
			last.message.SessionID == ev.SessionID {
			last.message.Text += ev.Text
			last.message.Streaming = true
			return
		}
	}
	badge := BadgeBot
	if author == leadAuthor {
		badge = BadgeApp
	}
	id := "msg:" + strings.TrimSpace(ev.ID)
	if strings.TrimSpace(ev.ID) == "" {
		id = "msg:" + strconv.Itoa(len(v.entries)+1)
	}
	v.entries = append(v.entries, conversationEntry{
		kind: EntryBotMessage,
		message: BotMessage{
			ID:        id,
			SessionID: ev.SessionID,
			TurnID:    ev.TurnID,
			Author:    author,
			Avatar:    avatarForBadge(badge),
			Badge:     badge,
			Timestamp: ev.Timestamp,
			Text:      ev.Text,
			Streaming: true,
		},
	})
}

// applyStepEvent groups one non-text stream event into the trailing running
// work group of its turn, opening a new group when the turn moved on.
func (v *ConversationView) applyStepEvent(ev protocol.AgentStreamEvent) {
	if n := len(v.entries); n > 0 && v.entries[n-1].kind == EntryBotMessage {
		v.entries[n-1].message.Streaming = false
	}
	index := v.ensureGroup(ev)
	group := &v.entries[index].group
	step := stepFromEvent(ev)
	group.Steps = append(group.Steps, step)
	group.DurationMs += step.DurationMs
	if ev.Kind == protocol.StreamEventSubagentReport {
		group.SubagentResults = append(group.SubagentResults, subagentCardFromEvent(ev))
	}
	if group.Title == "" {
		group.Title = defaultGroupTitle
	}
	switch {
	case step.Status == protocol.TurnStatusFailed:
		group.Status = protocol.TurnStatusFailed
		ended := ev.Timestamp
		group.EndedAt = &ended
	case ev.Kind == protocol.StreamEventStatus:
		if status, ok := groupStatusFromText(ev); ok {
			group.Status = status
			ended := ev.Timestamp
			group.EndedAt = &ended
		}
	}
}

// ensureGroup returns the index of the trailing running work group of the
// event's session and turn, appending a new collapsed group when none matches.
func (v *ConversationView) ensureGroup(ev protocol.AgentStreamEvent) int {
	if n := len(v.entries); n > 0 {
		last := v.entries[n-1]
		if last.kind == EntryWorkGroup &&
			last.group.SessionID == ev.SessionID &&
			last.group.TurnID == ev.TurnID &&
			last.group.Status == protocol.TurnStatusRunning {
			return n - 1
		}
	}
	v.groupSeq++
	group := protocol.TurnWorkGroup{
		ID:        "grp:" + strconv.Itoa(v.groupSeq),
		SessionID: ev.SessionID,
		TurnID:    ev.TurnID,
		Title:     defaultGroupTitle,
		Status:    protocol.TurnStatusRunning,
		StartedAt: ev.Timestamp,
		Collapsed: true,
	}
	v.entries = append(v.entries, conversationEntry{kind: EntryWorkGroup, group: group})
	return len(v.entries) - 1
}

// groupStatusFromText maps a status stream event onto a terminal group state.
func groupStatusFromText(ev protocol.AgentStreamEvent) (protocol.TurnWorkGroupStatus, bool) {
	value := strings.ToLower(firstNonEmpty(ev.Text, ev.Title, ev.ToolOutput))
	switch value {
	case "completed", "complete", "done", "finished", "succeeded":
		return protocol.TurnStatusCompleted, true
	case "cancelled", "canceled":
		return protocol.TurnStatusCancelled, true
	case "failed", "error":
		return protocol.TurnStatusFailed, true
	}
	return "", false
}

// stepFromEvent derives one collapsed work step from a stream event.
func stepFromEvent(ev protocol.AgentStreamEvent) protocol.TurnWorkStep {
	return protocol.TurnWorkStep{
		ID:         ev.ID,
		Kind:       string(ev.Kind),
		Label:      stepLabel(ev),
		Detail:     stepDetail(ev),
		DurationMs: ev.DurationMs,
		Status:     stepStatus(ev),
		FilePath:   ev.FilePath,
	}
}

// stepLabel returns the single-line label of a stream event.
func stepLabel(ev protocol.AgentStreamEvent) string {
	switch ev.Kind {
	case protocol.StreamEventThinking:
		return firstNonEmpty(ev.Title, "Thinking")
	case protocol.StreamEventToolCall:
		return firstNonEmpty(ev.Title, ev.ToolName, "Tool call")
	case protocol.StreamEventToolResult:
		return firstNonEmpty(ev.Title, ev.ToolName, "Tool result")
	case protocol.StreamEventFileChange:
		return firstNonEmpty(ev.Title, ev.FilePath, "File change")
	case protocol.StreamEventPermissionRequest:
		return firstNonEmpty(ev.Title, "Permission request")
	case protocol.StreamEventSubagentReport:
		return firstNonEmpty(ev.Title, "Subagent report")
	case protocol.StreamEventStatus:
		return firstNonEmpty(ev.Title, ev.Text, "Status")
	case protocol.StreamEventError:
		return firstNonEmpty(ev.Title, "Error")
	default:
		return firstNonEmpty(ev.Title, ev.Text, string(ev.Kind))
	}
}

// stepDetail returns the secondary line of a stream event.
func stepDetail(ev protocol.AgentStreamEvent) string {
	switch ev.Kind {
	case protocol.StreamEventToolCall:
		return truncateText(firstNonEmpty(ev.Text, ev.ToolName), 80)
	case protocol.StreamEventToolResult:
		return truncateText(firstNonEmpty(ev.ToolOutput, ev.Text), 80)
	case protocol.StreamEventFileChange:
		return truncateText(firstNonEmpty(ev.DiffSummary, ev.FilePath), 80)
	case protocol.StreamEventStatus:
		// The status text already names the step, so the detail stays empty.
		return ""
	default:
		return truncateText(ev.Text, 80)
	}
}

// stepStatus returns the step state of a stream event.
func stepStatus(ev protocol.AgentStreamEvent) protocol.TurnWorkGroupStatus {
	if ev.IsError || ev.Kind == protocol.StreamEventError {
		return protocol.TurnStatusFailed
	}
	return protocol.TurnStatusCompleted
}

// subagentCardFromEvent derives the embedded result card of a subagent
// report event. The authoritative role, verdict, and branch arrive through
// UpsertWorkGroup.
func subagentCardFromEvent(ev protocol.AgentStreamEvent) protocol.SubagentResultCard {
	return protocol.SubagentResultCard{
		RunID:      firstNonEmpty(ev.Actor, ev.ID),
		WorkID:     ev.WorkID,
		Role:       protocol.RunRoleWorker,
		Model:      ev.Model,
		Title:      firstNonEmpty(ev.Title, "Subagent report"),
		Summary:    ev.Text,
		DurationMs: ev.DurationMs,
	}
}

// ToggleGroup flips the collapsed state of a work group and reports whether
// the group exists.
func (v *ConversationView) ToggleGroup(groupID string) bool {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	for i := range v.entries {
		if v.entries[i].kind == EntryWorkGroup && v.entries[i].group.ID == groupID {
			v.entries[i].group.Collapsed = !v.entries[i].group.Collapsed
			v.relayout()
			return true
		}
	}
	return false
}

// Key handles typing, backspace, enter, and escape while the conversation is
// active.
func (v *ConversationView) Key(key string) Outcome {
	switch key {
	case KeyEnter:
		if text, sent := v.composer.Submit(); sent {
			return Outcome{Handled: true, Changed: true, Action: ActionSendMessage, Text: text}
		}
		return Outcome{Handled: true}
	case KeyBackspace:
		if v.composer.Backspace() {
			return Outcome{Handled: true, Changed: true}
		}
		return Outcome{Handled: true}
	case KeyEscape:
		if v.composer.Clear() {
			return Outcome{Handled: true, Changed: true}
		}
		return Outcome{}
	}
	if runeLen(key) == 1 {
		if v.composer.AppendText(key) {
			return Outcome{Handled: true, Changed: true}
		}
		return Outcome{Handled: true}
	}
	return Outcome{}
}

// Click resolves one transcript click: work group capsules toggle, the send
// button submits the draft, and the composer field takes focus.
func (v *ConversationView) Click(p Point) Outcome {
	for i := range v.entries {
		entry := v.entries[i]
		if entry.kind != EntryWorkGroup || !entry.rect.Contains(p) {
			continue
		}
		groupID := entry.group.ID
		v.ToggleGroup(groupID)
		return Outcome{Handled: true, Changed: true, Action: ActionToggleWorkGroup, GroupID: groupID}
	}
	field, button := v.composerRects()
	if button.Contains(p) {
		if text, sent := v.composer.Submit(); sent {
			return Outcome{Handled: true, Changed: true, Action: ActionSendMessage, Text: text}
		}
		return Outcome{Handled: true}
	}
	if field.Contains(p) {
		return Outcome{Handled: true}
	}
	return Outcome{}
}

// composerBarRect returns the composer bar pinned to the bottom of the view.
func (v *ConversationView) composerBarRect() Rect {
	height := composerHeight
	if height > v.bounds.Height {
		height = v.bounds.Height
	}
	return Rect{
		X:      v.bounds.X,
		Y:      v.bounds.Y + v.bounds.Height - height,
		Width:  v.bounds.Width,
		Height: height,
	}
}

// composerRects returns the draft field and send button rectangles.
func (v *ConversationView) composerRects() (Rect, Rect) {
	inner := v.composerBarRect().Inset(composerPadding)
	button := Rect{
		X:      inner.Right() - composerButtonWidth,
		Y:      inner.Y,
		Width:  composerButtonWidth,
		Height: inner.Height,
	}
	field := Rect{
		X:      inner.X,
		Y:      inner.Y,
		Width:  inner.Width - composerButtonWidth - composerButtonGap,
		Height: inner.Height,
	}
	if field.Width < 0 {
		field.Width = 0
	}
	return field, button
}

// transcriptRect returns the transcript area above the composer.
func (v *ConversationView) transcriptRect() Rect {
	height := v.bounds.Height - composerHeight
	if height < 0 {
		height = 0
	}
	return Rect{X: v.bounds.X, Y: v.bounds.Y, Width: v.bounds.Width, Height: height}
}

// relayout stacks the transcript entries top to bottom.
func (v *ConversationView) relayout() {
	body := v.transcriptRect()
	y := body.Y
	for i := range v.entries {
		entry := &v.entries[i]
		height := entryHeight(*entry, body.Width)
		entry.rect = Rect{X: body.X, Y: y, Width: body.Width, Height: height}
		y += height + conversationGap
	}
}

// entryHeight returns the stacked height of one transcript entry.
func entryHeight(entry conversationEntry, width float64) float64 {
	if entry.kind == EntryBotMessage {
		textWidth := width - conversationGutter - 2*conversationPadding
		lines := len(wrapText(entry.message.Text, textWidth, conversationBodyFont))
		return conversationHeader + float64(lines)*conversationLine + conversationGap
	}
	if entry.kind == EntryUIArtifact {
		return entry.artifact.Height + conversationGap
	}
	height := conversationCapsule
	if !entry.group.Collapsed {
		height += float64(len(entry.group.Steps)) * conversationStep
		height += float64(len(entry.group.SubagentResults)) * (conversationResult + conversationResultGap)
		height += conversationGap
	}
	return height
}

// CapsuleLabel renders the collapsed capsule title of a turn work group, for
// example "Worked for 9m 40s".
func CapsuleLabel(group protocol.TurnWorkGroup) string {
	if group.DurationMs > 0 {
		return "Worked for " + FormatDuration(group.DurationMs)
	}
	if title := strings.TrimSpace(group.Title); title != "" {
		return title
	}
	if group.Status == protocol.TurnStatusRunning {
		return "Working"
	}
	return "Worked"
}

// groupStatusToken returns the text token of a work group status.
func groupStatusToken(status protocol.TurnWorkGroupStatus) Token {
	switch status {
	case protocol.TurnStatusRunning:
		return TokenBotAccent
	case protocol.TurnStatusFailed:
		return TokenDanger
	case protocol.TurnStatusCancelled:
		return TokenTextMuted
	default:
		return TokenTextSecondary
	}
}

// stepStatusToken returns the icon token of a work step status.
func stepStatusToken(status protocol.TurnWorkGroupStatus) Token {
	switch status {
	case protocol.TurnStatusRunning:
		return TokenBotAccent
	case protocol.TurnStatusFailed:
		return TokenDanger
	case protocol.TurnStatusCancelled:
		return TokenTextMuted
	default:
		return TokenSuccess
	}
}

// verdictToken returns the token of a subagent review verdict.
func verdictToken(verdict protocol.ReviewVerdict) Token {
	switch verdict {
	case protocol.VerdictApprove:
		return TokenSuccess
	case protocol.VerdictConcerns:
		return TokenReview
	case protocol.VerdictReject:
		return TokenDanger
	default:
		return TokenTextMuted
	}
}

// Render emits the declarative draw commands of the transcript and composer.
func (v *ConversationView) Render(int64) []DrawCommand {
	commands := make([]DrawCommand, 0, len(v.entries)*8)
	for _, entry := range v.entries {
		switch entry.kind {
		case EntryBotMessage:
			commands = append(commands, v.messageCommands(entry)...)
		case EntryUIArtifact:
			commands = append(commands, v.artifactCommands(entry)...)
		default:
			commands = append(commands, v.groupCommands(entry)...)
		}
	}
	commands = append(commands, v.composerCommands()...)
	return commands
}

// messageCommands builds the avatar, author line, badge, and body of a bot
// message entry.
func (v *ConversationView) messageCommands(entry conversationEntry) []DrawCommand {
	message := entry.message
	avatarRect := Rect{
		X:      entry.rect.X + conversationPadding,
		Y:      entry.rect.Y,
		Width:  conversationAvatar,
		Height: conversationAvatar,
	}
	initial := "?"
	if runes := []rune(strings.TrimSpace(message.Author)); len(runes) > 0 {
		initial = strings.ToUpper(string(runes[0]))
	}
	commands := []DrawCommand{
		roundRectCmd("conversation.avatar", avatarRect, conversationAvatarCorner, message.Avatar, 1, TokenNone, 0, LayerSurface),
		textCmd("conversation.avatar.glyph", initial, avatarRect, TokenCanvas, FontSizeTitle, AlignCenter, LayerContent),
	}
	textX := entry.rect.X + conversationPadding + conversationGutter
	textWidth := entry.rect.Width - conversationGutter - 2*conversationPadding
	nameRect := Rect{X: textX, Y: entry.rect.Y, Width: textWidth, Height: conversationHeader}
	commands = append(commands, textCmd("conversation.author", message.Author, nameRect, TokenTextPrimary, conversationBodyFont, AlignLeft, LayerContent))
	badgeWidth := float64(runeLen(string(message.Badge)))*charAdvance(conversationMetaFont) + 12
	badgeX := textX + float64(runeLen(message.Author))*charAdvance(conversationBodyFont) + 8
	badgeRect := Rect{X: badgeX, Y: entry.rect.Y + 4, Width: badgeWidth, Height: conversationBadgeHeight}
	badgeFill := TokenBotAccent
	if message.Badge == BadgeApp {
		badgeFill = TokenHoney
	}
	if message.Badge != "" {
		commands = append(commands,
			roundRectCmd("conversation.badge", badgeRect, 4, badgeFill, 0.2, badgeFill, 1, LayerContent),
			textCmd("conversation.badge.label", string(message.Badge), badgeRect, badgeFill, conversationMetaFont, AlignCenter, LayerContent),
		)
	}
	timestampRect := Rect{X: textX, Y: entry.rect.Y, Width: textWidth, Height: conversationHeader}
	commands = append(commands, textCmd("conversation.timestamp", FormatClock(message.Timestamp), timestampRect, TokenTextMuted, conversationMetaFont, AlignRight, LayerContent))
	y := entry.rect.Y + conversationHeader
	for _, line := range wrapText(message.Text, textWidth, conversationBodyFont) {
		commands = append(commands, textCmd(
			"conversation.body",
			line,
			Rect{X: textX, Y: y, Width: textWidth, Height: conversationLine},
			TokenTextPrimary,
			conversationBodyFont,
			AlignLeft,
			LayerContent,
		))
		y += conversationLine
	}
	return commands
}

// artifactCommands builds the canvas stand-in of an inline GenUI card: the
// frame the native card occupies, with the artifact title and revision. Studio
// renders the card itself natively above this slot, and the headless model
// keeps the same slot so layout and tests stay in step.
func (v *ConversationView) artifactCommands(entry conversationEntry) []DrawCommand {
	cardRect := Rect{
		X:      entry.rect.X + conversationPadding,
		Y:      entry.rect.Y,
		Width:  entry.rect.Width - 2*conversationPadding,
		Height: entry.artifact.Height,
	}
	if cardRect.Width <= 0 || cardRect.Height <= 0 {
		return nil
	}
	title := strings.TrimSpace(entry.artifact.Title)
	if title == "" {
		title = entry.artifact.ArtifactID
	}
	inner := cardRect.Inset(12)
	revision := "Rev " + strconv.Itoa(entry.artifact.Revision)
	revisionWidth := math.Min(inner.Width, 72)
	return []DrawCommand{
		roundRectCmd("conversation.artifact", cardRect, conversationCorner, TokenElevated, 1, TokenHairline, 1, LayerSurface),
		textCmd("conversation.artifact.title", truncateText(title, 44), Rect{
			X:      inner.X,
			Y:      inner.Y,
			Width:  inner.Width - revisionWidth,
			Height: 18,
		}, TokenTextPrimary, FontSizeButton, AlignLeft, LayerContent),
		textCmd("conversation.artifact.revision", revision, Rect{
			X:      inner.Right() - revisionWidth,
			Y:      inner.Y,
			Width:  revisionWidth,
			Height: 18,
		}, TokenTextMuted, conversationMetaFont, AlignRight, LayerContent),
	}
}

// groupCommands builds the collapsed capsule and, when expanded, the step list
// and the embedded subagent result cards of a work group.
func (v *ConversationView) groupCommands(entry conversationEntry) []DrawCommand {
	group := entry.group
	capsuleRect := Rect{
		X:      entry.rect.X + conversationPadding,
		Y:      entry.rect.Y,
		Width:  entry.rect.Width - 2*conversationPadding,
		Height: conversationCapsule,
	}
	chevron := ">"
	if !group.Collapsed {
		chevron = "v"
	}
	commands := []DrawCommand{
		roundRectCmd("conversation.group.capsule", capsuleRect, conversationCapsule/2, TokenSurface, 1, TokenHairline, 1, LayerSurface),
		textCmd("conversation.group.label", CapsuleLabel(group), Rect{
			X:      capsuleRect.X + 14,
			Y:      capsuleRect.Y,
			Width:  capsuleRect.Width - 42,
			Height: conversationCapsule,
		}, groupStatusToken(group.Status), FontSizeButton, AlignLeft, LayerContent),
		textCmd("conversation.group.chevron", chevron, Rect{
			X:      capsuleRect.Right() - 28,
			Y:      capsuleRect.Y,
			Width:  18,
			Height: conversationCapsule,
		}, TokenTextMuted, FontSizeButton, AlignCenter, LayerContent),
	}
	if group.Collapsed {
		return commands
	}
	y := capsuleRect.Bottom()
	stepX := capsuleRect.X + 14
	stepWidth := capsuleRect.Width - 28
	for _, step := range group.Steps {
		iconCenter := Point{X: stepX + 5, Y: y + conversationStep/2}
		commands = append(commands,
			circleCmd("conversation.step.icon", iconCenter, 4, stepStatusToken(step.Status), 1, TokenNone, 0, LayerContent),
			textCmd("conversation.step.label", truncateText(step.Label, 30), Rect{X: stepX + 20, Y: y, Width: stepWidth * 0.55, Height: conversationStep}, TokenTextSecondary, FontSizeButton, AlignLeft, LayerContent),
			textCmd("conversation.step.detail", truncateText(step.Detail, 32), Rect{X: stepX + 20 + stepWidth*0.55, Y: y, Width: stepWidth * 0.32, Height: conversationStep}, TokenTextMuted, conversationMetaFont, AlignLeft, LayerContent),
			textCmd("conversation.step.duration", FormatDuration(step.DurationMs), Rect{X: stepX + stepWidth - stepWidth*0.13, Y: y, Width: stepWidth * 0.13, Height: conversationStep}, TokenTextMuted, conversationMetaFont, AlignRight, LayerContent),
		)
		y += conversationStep
	}
	cardX := capsuleRect.X + conversationResultInset
	cardWidth := capsuleRect.Width - conversationResultInset
	for _, result := range group.SubagentResults {
		cardRect := Rect{X: cardX, Y: y, Width: cardWidth, Height: conversationResult}
		commands = append(commands, v.resultCardCommands(result, cardRect)...)
		y += conversationResult + conversationResultGap
	}
	return commands
}

// resultCardCommands builds the embedded subagent result card of a work group.
func (v *ConversationView) resultCardCommands(result protocol.SubagentResultCard, cardRect Rect) []DrawCommand {
	inner := cardRect.Inset(12)
	meta := result.Role
	if strings.TrimSpace(result.Model) != "" {
		meta += " / " + result.Model
	}
	commands := []DrawCommand{
		roundRectCmd("conversation.result", cardRect, conversationCorner, TokenElevated, 1, TokenHairline, 1, LayerSurface),
		textCmd("conversation.result.title", truncateText(result.Title, 44), Rect{X: inner.X, Y: inner.Y, Width: inner.Width, Height: 18}, TokenTextPrimary, FontSizeButton, AlignLeft, LayerContent),
		textCmd("conversation.result.meta", truncateText(meta, 36), Rect{X: inner.X, Y: inner.Y + 18, Width: inner.Width, Height: 16}, TokenTextMuted, conversationMetaFont, AlignLeft, LayerContent),
		textCmd("conversation.result.summary", truncateText(result.Summary, 52), Rect{X: inner.X, Y: inner.Y + 34, Width: inner.Width, Height: 16}, TokenTextSecondary, conversationMetaFont, AlignLeft, LayerContent),
		textCmd("conversation.result.duration", FormatDuration(result.DurationMs), Rect{X: inner.X, Y: inner.Y + 48, Width: inner.Width, Height: 14}, TokenTextMuted, conversationMetaFont, AlignRight, LayerContent),
	}
	if result.Verdict != "" {
		commands = append(commands, textCmd(
			"conversation.result.verdict",
			string(result.Verdict),
			Rect{X: inner.X, Y: inner.Y + 48, Width: inner.Width, Height: 14},
			verdictToken(result.Verdict),
			conversationMetaFont,
			AlignLeft,
			LayerContent,
		))
	}
	return commands
}

// composerCommands builds the minimal composer bar at the bottom of the view.
func (v *ConversationView) composerCommands() []DrawCommand {
	bar := v.composerBarRect()
	field, button := v.composerRects()
	fieldFill := TokenSurface
	textToken := TokenTextPrimary
	display := v.composer.Draft
	if v.composer.Disabled {
		fieldFill = TokenTrackBg
		textToken = TokenTextMuted
	}
	if strings.TrimSpace(display) == "" {
		display = composerPlaceholder
		textToken = TokenTextMuted
	}
	sendFill := TokenHover
	sendText := TokenTextMuted
	if v.composer.CanSend() {
		sendFill = TokenHoney
		sendText = TokenCanvas
	}
	return []DrawCommand{
		roundRectCmd("conversation.composer.bar", bar, 0, TokenCanvas, 1, TokenNone, 0, LayerSurface),
		roundRectCmd("conversation.composer.field", field, conversationCorner, fieldFill, 1, TokenHairline, 1, LayerSurface),
		textCmd("conversation.composer.draft", truncateText(display, 72), Rect{
			X:      field.X + 12,
			Y:      field.Y,
			Width:  field.Width - 24,
			Height: field.Height,
		}, textToken, FontSizeBody, AlignLeft, LayerContent),
		roundRectCmd("conversation.composer.send", button, conversationCorner, sendFill, 1, TokenHairline, 1, LayerSurface),
		textCmd("conversation.composer.send.label", composerSendLabel, button, sendText, FontSizeButton, AlignCenter, LayerContent),
	}
}

// Clear empties the transcript, keeping the composer draft, so the view can
// show another session's messages.
func (v *ConversationView) Clear() {
	v.entries = nil
	v.seenEvents = make(map[string]struct{})
	v.groupSeq = 0
	v.relayout()
}

// HasMessage reports whether a message with id is in the transcript.
func (v *ConversationView) HasMessage(id string) bool {
	if id == "" {
		return false
	}
	for _, entry := range v.entries {
		if entry.kind == EntryBotMessage && entry.message.ID == id {
			return true
		}
	}
	return false
}
