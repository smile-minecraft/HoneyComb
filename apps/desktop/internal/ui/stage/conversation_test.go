package stage

import (
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func textEvent(id, turnID, text string) protocol.AgentStreamEvent {
	return protocol.AgentStreamEvent{
		ID:        id,
		SessionID: "session-a",
		TurnID:    turnID,
		Kind:      protocol.StreamEventText,
		Actor:     leadAuthor,
		Text:      text,
		Timestamp: testNow,
	}
}

func stepEvent(id, turnID string, kind protocol.AgentStreamEventKind) protocol.AgentStreamEvent {
	return protocol.AgentStreamEvent{
		ID:        id,
		SessionID: "session-a",
		TurnID:    turnID,
		Kind:      kind,
		Timestamp: testNow,
	}
}

func newTestConversation(t *testing.T) *ConversationView {
	t.Helper()
	view := NewConversationView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 900, Height: 720})
	return view
}

func TestFormatDurationLabels(t *testing.T) {
	tests := []struct {
		ms   int64
		want string
	}{
		{ms: -5, want: "0s"},
		{ms: 0, want: "0s"},
		{ms: 999, want: "0s"},
		{ms: 45000, want: "45s"},
		{ms: 60000, want: "1m"},
		{ms: 580000, want: "9m 40s"},
		{ms: 3600000, want: "1h"},
		{ms: 3720000, want: "1h 2m"},
		{ms: 7325000, want: "2h 2m"},
	}
	for _, test := range tests {
		if got := FormatDuration(test.ms); got != test.want {
			t.Fatalf("FormatDuration(%d) = %q, want %q", test.ms, got, test.want)
		}
	}
}

func TestCapsuleLabel(t *testing.T) {
	tests := []struct {
		name  string
		group protocol.TurnWorkGroup
		want  string
	}{
		{name: "duration wins", group: protocol.TurnWorkGroup{DurationMs: 580000, Title: "Work"}, want: "Worked for 9m 40s"},
		{name: "short duration", group: protocol.TurnWorkGroup{DurationMs: 45000}, want: "Worked for 45s"},
		{name: "title fallback", group: protocol.TurnWorkGroup{Title: "Audit"}, want: "Audit"},
		{name: "blank fallback", group: protocol.TurnWorkGroup{Title: "   "}, want: "Worked"},
		{name: "still going", group: protocol.TurnWorkGroup{Status: protocol.TurnStatusRunning}, want: "Working"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := CapsuleLabel(test.group); got != test.want {
				t.Fatalf("CapsuleLabel(%+v) = %q, want %q", test.group, got, test.want)
			}
		})
	}
}

func TestApplyStreamEventGroupsWork(t *testing.T) {
	view := newTestConversation(t)

	first := textEvent("evt-1", "turn-a", "Starting the work")
	first.Seq = 1
	view.ApplyStreamEvent(first)
	second := textEvent("evt-2", "turn-a", " now.")
	second.Seq = 2
	view.ApplyStreamEvent(second)

	messages := view.Messages()
	if len(messages) != 1 {
		t.Fatalf("streamed text chunks must merge into one message, got %d", len(messages))
	}
	message := messages[0]
	if message.Text != "Starting the work now." {
		t.Fatalf("message text = %q, want the concatenated chunks", message.Text)
	}
	if message.ID != "msg:evt-1" || message.SessionID != "session-a" || message.TurnID != "turn-a" {
		t.Fatalf("message identity = %+v, want msg:evt-1 of session-a/turn-a", message)
	}
	if message.Author != leadAuthor || message.Badge != BadgeApp || message.Avatar != TokenAvatarLead {
		t.Fatalf("message author = %q/%q/%q, want the lead agent APP identity", message.Author, message.Badge, message.Avatar)
	}
	if !message.Streaming {
		t.Fatalf("text only message must stream")
	}

	toolCall := stepEvent("evt-3", "turn-a", protocol.StreamEventToolCall)
	toolCall.ToolName = "read_file"
	toolCall.Title = "Read main.go"
	toolCall.DurationMs = 580000
	view.ApplyStreamEvent(toolCall)

	if view.Messages()[0].Streaming {
		t.Fatalf("a step after text must stop the message streaming")
	}

	toolResult := stepEvent("evt-4", "turn-a", protocol.StreamEventToolResult)
	toolResult.ToolName = "read_file"
	toolResult.ToolOutput = "package main"
	toolResult.DurationMs = 1200
	view.ApplyStreamEvent(toolResult)

	status := stepEvent("evt-5", "turn-a", protocol.StreamEventStatus)
	status.Text = "completed"
	view.ApplyStreamEvent(status)

	if len(view.Messages()) != 1 {
		t.Fatalf("steps must not create extra messages, got %d", len(view.Messages()))
	}
	groups := view.Groups()
	if len(groups) != 1 {
		t.Fatalf("got %d work groups, want 1", len(groups))
	}
	group := groups[0]
	if group.ID != "grp:1" || group.SessionID != "session-a" || group.TurnID != "turn-a" {
		t.Fatalf("group identity = %+v, want grp:1 of session-a/turn-a", group)
	}
	if group.Title != defaultGroupTitle || !group.Collapsed {
		t.Fatalf("group title/collapsed = %q/%v, want %q collapsed", group.Title, group.Collapsed, defaultGroupTitle)
	}
	if group.Status != protocol.TurnStatusCompleted {
		t.Fatalf("group status = %q, want completed", group.Status)
	}
	if group.StartedAt != testNow {
		t.Fatalf("group started at %v, want %v", group.StartedAt, testNow)
	}
	if group.EndedAt == nil || *group.EndedAt != testNow {
		t.Fatalf("group ended at %v, want %v", group.EndedAt, testNow)
	}
	if len(group.Steps) != 3 {
		t.Fatalf("group has %d steps, want 3", len(group.Steps))
	}
	wantLabels := []string{"Read main.go", "read_file", "completed"}
	wantKinds := []string{"tool_call", "tool_result", "status"}
	wantDetails := []string{"read_file", "package main", ""}
	for i, step := range group.Steps {
		if step.Label != wantLabels[i] || step.Kind != wantKinds[i] || step.Detail != wantDetails[i] {
			t.Fatalf("step %d = %+v, want label %q kind %q detail %q", i, step, wantLabels[i], wantKinds[i], wantDetails[i])
		}
		if step.Status != protocol.TurnStatusCompleted {
			t.Fatalf("step %d status = %q, want completed", i, step.Status)
		}
	}
	if group.DurationMs != 581200 {
		t.Fatalf("group duration = %d, want 581200", group.DurationMs)
	}
	if got := CapsuleLabel(group); got != "Worked for 9m 41s" {
		t.Fatalf("capsule label = %q, want Worked for 9m 41s", got)
	}
	if got := CapsuleLabel(protocol.TurnWorkGroup{DurationMs: 580000}); got != "Worked for 9m 40s" {
		t.Fatalf("capsule label = %q, want Worked for 9m 40s", got)
	}
}

func TestApplyStreamEventIsIdempotentAndSplitsTurns(t *testing.T) {
	view := newTestConversation(t)
	event := stepEvent("evt-dup", "turn-a", protocol.StreamEventThinking)
	inline := event
	inline.Title = "Checking layout"
	inline.DurationMs = 500
	view.ApplyStreamEvent(inline)
	view.ApplyStreamEvent(inline)
	if groups := view.Groups(); len(groups) != 1 || len(groups[0].Steps) != 1 {
		t.Fatalf("duplicate event ids must be ignored, got %+v", groups)
	}

	// A second turn opens a second group and a second message.
	view.ApplyStreamEvent(textEvent("evt-next", "turn-b", "Next turn"))
	view.ApplyStreamEvent(stepEvent("evt-next-step", "turn-b", protocol.StreamEventThinking))
	groups := view.Groups()
	if len(groups) != 2 {
		t.Fatalf("got %d groups, want 2", len(groups))
	}
	if groups[1].ID != "grp:2" || groups[1].TurnID != "turn-b" || groups[1].Status != protocol.TurnStatusRunning {
		t.Fatalf("second group = %+v, want grp:2 running on turn-b", groups[1])
	}
	if groups[1].Steps[0].Label != "Thinking" {
		t.Fatalf("default thinking label = %q, want Thinking", groups[1].Steps[0].Label)
	}
	if len(view.Messages()) != 1 || view.Messages()[0].TurnID != "turn-b" {
		t.Fatalf("messages = %+v, want one message for turn-b", view.Messages())
	}
	if kinds := entryKinds(view); strings.Join(kinds, ",") != "work_group,bot_message,work_group" {
		t.Fatalf("entry order = %v, want the turn-b message between the two work groups", kinds)
	}

	// A step after a terminal group starts a fresh group on the same turn.
	terminal := stepEvent("evt-done", "turn-b", protocol.StreamEventStatus)
	terminal.Text = "done"
	view.ApplyStreamEvent(terminal)
	view.ApplyStreamEvent(stepEvent("evt-after", "turn-b", protocol.StreamEventToolCall))
	groups = view.Groups()
	if len(groups) != 3 || groups[1].Status != protocol.TurnStatusCompleted || groups[2].Status != protocol.TurnStatusRunning {
		t.Fatalf("groups after a terminal status = %+v, want a fresh running group", groups)
	}
}

func entryKinds(view *ConversationView) []string {
	kinds := make([]string, 0, len(view.Entries()))
	for _, entry := range view.Entries() {
		kinds = append(kinds, string(entry.Kind))
	}
	return kinds
}

func TestApplyStreamEventErrorAndSubagentReport(t *testing.T) {
	view := newTestConversation(t)
	view.ApplyStreamEvent(stepEvent("evt-1", "turn-a", protocol.StreamEventToolCall))

	report := stepEvent("evt-2", "turn-a", protocol.StreamEventSubagentReport)
	report.Actor = "run-reviewer"
	report.WorkID = "task-b"
	report.Model = "test-model"
	report.Title = "Review patch"
	report.Text = "Found one issue"
	report.DurationMs = 40000
	view.ApplyStreamEvent(report)

	failure := stepEvent("evt-3", "turn-a", protocol.StreamEventError)
	failure.Text = "Tool crashed"
	failure.DurationMs = 2000
	view.ApplyStreamEvent(failure)

	groups := view.Groups()
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1", len(groups))
	}
	group := groups[0]
	if len(group.SubagentResults) != 1 {
		t.Fatalf("group has %d subagent results, want 1", len(group.SubagentResults))
	}
	card := group.SubagentResults[0]
	if card.RunID != "run-reviewer" || card.WorkID != "task-b" || card.Role != protocol.RunRoleWorker || card.Model != "test-model" {
		t.Fatalf("subagent card = %+v, want the report event fields", card)
	}
	if card.Title != "Review patch" || card.Summary != "Found one issue" || card.DurationMs != 40000 {
		t.Fatalf("subagent card copy = %+v", card)
	}
	if group.Status != protocol.TurnStatusFailed || group.EndedAt == nil {
		t.Fatalf("group status/ended = %q/%v, want failed with an end time", group.Status, group.EndedAt)
	}
	last := group.Steps[len(group.Steps)-1]
	if last.Status != protocol.TurnStatusFailed || last.Label != "Error" || last.Detail != "Tool crashed" {
		t.Fatalf("failure step = %+v, want an Error step carrying the failure text", last)
	}
	if group.DurationMs != 42000 {
		t.Fatalf("group duration = %d, want 42000", group.DurationMs)
	}
}

func TestApplyStreamEventSubagentCardFollowsActorRole(t *testing.T) {
	view := newTestConversation(t)
	report := stepEvent("evt-1", "turn-a", protocol.StreamEventSubagentReport)
	report.Actor = "run-1"
	view.ApplyStreamEvent(report)
	groups := view.Groups()
	if len(groups) != 1 || groups[0].SubagentResults[0].Role != protocol.RunRoleWorker {
		t.Fatalf("unattributed subagent report must default to the worker role, got %+v", groups)
	}
	if groups[0].SubagentResults[0].Title != "Subagent report" {
		t.Fatalf("untitled subagent report = %q, want Subagent report", groups[0].SubagentResults[0].Title)
	}
}

func TestUpsertWorkGroupRendersCapsuleStepsAndResult(t *testing.T) {
	view := newTestConversation(t)
	view.AppendMessage(BotMessage{Author: "Lead", Text: "Hello team", Timestamp: testNow})

	ended := testNow.Add(580 * time.Second)
	group := protocol.TurnWorkGroup{
		ID:         "grp-loaded",
		SessionID:  "session-a",
		TurnID:     "turn-a",
		Title:      "Work",
		Status:     protocol.TurnStatusCompleted,
		StartedAt:  testNow,
		EndedAt:    &ended,
		DurationMs: 580000,
		Collapsed:  false,
		Steps: []protocol.TurnWorkStep{
			{ID: "step-1", Kind: "thinking", Label: "Planning", Status: protocol.TurnStatusCompleted, DurationMs: 1000},
			{ID: "step-2", Kind: "file_change", Label: "Edited kanban.go", Detail: "12 insertions", FilePath: "kanban.go", Status: protocol.TurnStatusCompleted, DurationMs: 2000},
		},
		SubagentResults: []protocol.SubagentResultCard{
			{
				RunID:      "run-reviewer",
				WorkID:     "task-b",
				Role:       protocol.RunRoleReviewer,
				Model:      "test-model",
				Title:      "Review pass",
				Summary:    "Clean diff",
				Verdict:    protocol.VerdictApprove,
				DurationMs: 65000,
			},
		},
	}
	view.UpsertWorkGroup(group)

	entries := view.Entries()
	if len(entries) != 2 || entries[0].Kind != EntryBotMessage || entries[1].Kind != EntryWorkGroup {
		t.Fatalf("entries = %+v, want a message then the loaded group", entries)
	}
	wantHeight := conversationCapsule + 2*conversationStep + (conversationResult + conversationResultGap) + conversationGap
	if entries[1].Rect.Height != wantHeight {
		t.Fatalf("expanded group height = %v, want %v", entries[1].Rect.Height, wantHeight)
	}

	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)

	labels := commandsWithTag(commands, "conversation.group.label")
	if len(labels) != 1 || labels[0].Text != "Worked for 9m 40s" {
		t.Fatalf("capsule label commands = %+v, want Worked for 9m 40s", labels)
	}
	if chevrons := commandsWithTag(commands, "conversation.group.chevron"); len(chevrons) != 1 || chevrons[0].Text != "v" {
		t.Fatalf("expanded chevron = %+v, want v", chevrons)
	}
	stepLabels := commandsWithTag(commands, "conversation.step.label")
	if len(stepLabels) != 2 || stepLabels[0].Text != "Planning" || stepLabels[1].Text != "Edited kanban.go" {
		t.Fatalf("step labels = %+v, want Planning then Edited kanban.go", stepLabels)
	}
	details := commandsWithTag(commands, "conversation.step.detail")
	if len(details) != 2 || details[1].Text != "12 insertions" {
		t.Fatalf("step details = %+v, want the file change summary", details)
	}
	durations := commandsWithTag(commands, "conversation.step.duration")
	if len(durations) != 2 || durations[0].Text != "1s" || durations[1].Text != "2s" {
		t.Fatalf("step durations = %+v, want 1s and 2s", durations)
	}
	icons := commandsWithTag(commands, "conversation.step.icon")
	if len(icons) != 2 || icons[0].Fill != TokenSuccess {
		t.Fatalf("step icons = %+v, want success steps", icons)
	}
	if len(commandsWithTag(commands, "conversation.result")) != 1 {
		t.Fatalf("expected one embedded subagent result card")
	}
	resultTitles := commandsWithTag(commands, "conversation.result.title")
	if len(resultTitles) != 1 || resultTitles[0].Text != "Review pass" {
		t.Fatalf("result title = %+v, want Review pass", resultTitles)
	}
	resultMeta := commandsWithTag(commands, "conversation.result.meta")
	if len(resultMeta) != 1 || resultMeta[0].Text != "reviewer / test-model" {
		t.Fatalf("result meta = %+v, want reviewer / test-model", resultMeta)
	}
	verdict := commandsWithTag(commands, "conversation.result.verdict")
	if len(verdict) != 1 || verdict[0].Text != string(protocol.VerdictApprove) || verdict[0].TextToken != TokenSuccess {
		t.Fatalf("result verdict = %+v, want approve in the success token", verdict)
	}
	if sums := commandsWithTag(commands, "conversation.result.summary"); len(sums) != 1 || sums[0].Text != "Clean diff" {
		t.Fatalf("result summary = %+v, want Clean diff", sums)
	}
	if durs := commandsWithTag(commands, "conversation.result.duration"); len(durs) != 1 || durs[0].Text != "1m 5s" {
		t.Fatalf("result duration = %+v, want 1m 5s", durs)
	}
	if body := commandsWithTag(commands, "conversation.body"); len(body) == 0 || body[0].Text != "Hello team" {
		t.Fatalf("message body = %+v, want Hello team", body)
	}
	if badges := commandsWithTag(commands, "conversation.badge.label"); len(badges) != 1 || badges[0].Text != string(BadgeApp) {
		t.Fatalf("badge label = %+v, want APP", badges)
	}
	wantStamp := testNow.Local().Format("15:04")
	if stamps := commandsWithTag(commands, "conversation.timestamp"); len(stamps) != 1 || stamps[0].Text != wantStamp {
		t.Fatalf("timestamp = %+v, want %s", stamps, wantStamp)
	}

	// Collapsing hides the steps and the result card and shrinks the entry.
	if !view.ToggleGroup("grp-loaded") {
		t.Fatalf("ToggleGroup(grp-loaded) must find the group")
	}
	collapsed := view.Render(0)
	assertCommandsUseTokens(t, collapsed)
	if len(commandsWithTag(collapsed, "conversation.step.label")) != 0 || len(commandsWithTag(collapsed, "conversation.result")) != 0 {
		t.Fatalf("collapsed group must hide steps and results")
	}
	if chevrons := commandsWithTag(collapsed, "conversation.group.chevron"); len(chevrons) != 1 || chevrons[0].Text != ">" {
		t.Fatalf("collapsed chevron = %+v, want >", chevrons)
	}
	if height := view.Entries()[1].Rect.Height; height != conversationCapsule {
		t.Fatalf("collapsed group height = %v, want %v", height, conversationCapsule)
	}
	if view.ToggleGroup("grp-missing") || view.ToggleGroup("") {
		t.Fatalf("toggling unknown or blank group ids must be rejected")
	}

	// Re-upserting the same group replaces it in place.
	replacement := group
	replacement.Title = "Work"
	replacement.DurationMs = 45000
	replacement.Collapsed = true
	view.UpsertWorkGroup(replacement)
	if len(view.Entries()) != 2 {
		t.Fatalf("upsert must replace in place, got %d entries", len(view.Entries()))
	}
	reloaded := view.Groups()[0]
	if reloaded.ID != "grp-loaded" || reloaded.DurationMs != 45000 || !reloaded.Collapsed {
		t.Fatalf("reloaded group = %+v, want the replacement", reloaded)
	}
}

func TestConversationClickTogglesGroupAndComposer(t *testing.T) {
	view := newTestConversation(t)
	group := protocol.TurnWorkGroup{
		ID:        "grp-click",
		SessionID: "session-a",
		TurnID:    "turn-a",
		Title:     "Work",
		Status:    protocol.TurnStatusCompleted,
		StartedAt: testNow,
		Collapsed: true,
	}
	view.UpsertWorkGroup(group)

	entries := view.Entries()
	out := view.Click(entries[0].Rect.Center())
	if !out.Handled || !out.Changed || out.Action != ActionToggleWorkGroup || out.GroupID != "grp-click" {
		t.Fatalf("capsule click outcome = %+v, want toggle_work_group grp-click", out)
	}
	if view.Groups()[0].Collapsed {
		t.Fatalf("capsule click must expand the group")
	}

	field, button := view.composerRects()
	if out := view.Click(field.Center()); !out.Handled || out.Changed {
		t.Fatalf("composer field click outcome = %+v, want handled focus only", out)
	}

	view.SetDraft("ship it")
	out = view.Click(button.Center())
	if !out.Handled || !out.Changed || out.Action != ActionSendMessage || out.Text != "ship it" {
		t.Fatalf("send click outcome = %+v, want send_message ship it", out)
	}
	if view.Composer().Draft != "" {
		t.Fatalf("sending must clear the draft, got %q", view.Composer().Draft)
	}

	emptyOut := view.Click(button.Center())
	if !emptyOut.Handled || emptyOut.Changed || emptyOut.Action != ActionNone {
		t.Fatalf("send click with an empty draft = %+v, want a handled no-op", emptyOut)
	}

	if out := view.Click(Point{X: 10, Y: 400}); out.Handled {
		t.Fatalf("click on empty transcript = %+v, want an unhandled miss", out)
	}
}

func TestConversationComposerDraftStates(t *testing.T) {
	view := newTestConversation(t)

	for _, key := range []string{"h", "i", "!"} {
		if out := view.Key(key); !out.Handled || !out.Changed {
			t.Fatalf("typing %q outcome = %+v, want handled change", key, out)
		}
	}
	if draft := view.Composer().Draft; draft != "hi!" {
		t.Fatalf("draft = %q, want hi!", draft)
	}
	if !view.Composer().CanSend() {
		t.Fatalf("a non-blank draft must be sendable")
	}
	if out := view.Key(KeyBackspace); !out.Handled || !out.Changed {
		t.Fatalf("backspace outcome = %+v, want handled change", out)
	}
	if draft := view.Composer().Draft; draft != "hi" {
		t.Fatalf("draft after backspace = %q, want hi", draft)
	}
	if out := view.Key(KeyEnter); !out.Handled || !out.Changed || out.Action != ActionSendMessage || out.Text != "hi" {
		t.Fatalf("enter outcome = %+v, want send_message hi", out)
	}
	if view.Composer().Draft != "" {
		t.Fatalf("enter must clear the draft")
	}
	if out := view.Key(KeyEnter); !out.Handled || out.Changed || out.Action != ActionNone {
		t.Fatalf("enter with an empty draft = %+v, want a handled no-op", out)
	}
	if out := view.Key(KeyBackspace); !out.Handled || out.Changed {
		t.Fatalf("backspace on an empty draft = %+v, want a handled no-op", out)
	}

	if !view.SetDraft("   ") {
		t.Fatalf("SetDraft must work while enabled")
	}
	if view.Composer().CanSend() {
		t.Fatalf("a blank draft must not be sendable")
	}
	if _, sent := view.SubmitDraft(); sent {
		t.Fatalf("SubmitDraft must refuse a blank draft")
	}
	if out := view.Key(KeyEscape); !out.Handled || !out.Changed {
		t.Fatalf("escape with a draft = %+v, want the draft cleared", out)
	}
	if view.Composer().Draft != "" {
		t.Fatalf("escape must clear the draft")
	}
	if out := view.Key(KeyEscape); out.Handled {
		t.Fatalf("escape without a draft = %+v, want an unhandled no-op", out)
	}

	if !view.SetDraft("disabled text") || !view.ClearDraft() {
		t.Fatalf("draft edit and clear must report progress")
	}
	if view.ClearDraft() {
		t.Fatalf("clearing an empty draft must report no change")
	}

	view.SetComposerDisabled(true)
	if view.SetDraft("blocked") {
		t.Fatalf("a disabled composer must reject SetDraft")
	}
	if out := view.Key("x"); !out.Handled || out.Changed {
		t.Fatalf("typing into a disabled composer = %+v, want a handled no-op", out)
	}
	if view.Composer().Draft != "" || view.Composer().CanSend() {
		t.Fatalf("disabled composer state = %+v, want an empty unsendable draft", view.Composer())
	}
	if _, sent := view.SubmitDraft(); sent {
		t.Fatalf("a disabled composer must not submit")
	}
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	field := commandsWithTag(commands, "conversation.composer.field")
	if len(field) != 1 || field[0].Fill != TokenTrackBg {
		t.Fatalf("disabled composer field = %+v, want the track background token", field)
	}
	sendLabel := commandsWithTag(commands, "conversation.composer.send.label")
	if len(sendLabel) != 1 || sendLabel[0].TextToken != TokenTextMuted {
		t.Fatalf("disabled send label = %+v, want the muted token", sendLabel)
	}
	if placeholders := commandsWithTag(commands, "conversation.composer.draft"); len(placeholders) != 1 || placeholders[0].Text != composerPlaceholder {
		t.Fatalf("empty composer draft = %+v, want the placeholder", placeholders)
	}

	view.SetComposerDisabled(false)
	view.SetDraft("ready to send")
	enabled := view.Render(0)
	assertCommandsUseTokens(t, enabled)
	sendFill := commandsWithTag(enabled, "conversation.composer.send")
	if len(sendFill) != 1 || sendFill[0].Fill != TokenHoney {
		t.Fatalf("sendable send button = %+v, want the honey token", sendFill)
	}
	draft := commandsWithTag(enabled, "conversation.composer.draft")
	if len(draft) != 1 || draft[0].Text != "ready to send" || draft[0].TextToken != TokenTextPrimary {
		t.Fatalf("composer draft text = %+v, want the typed draft", draft)
	}
	if text, sent := view.SubmitDraft(); !sent || text != "ready to send" {
		t.Fatalf("SubmitDraft = %q/%v, want ready to send", text, sent)
	}
}

func TestConversationRenderBotMessageVariants(t *testing.T) {
	view := newTestConversation(t)
	view.AppendMessage(BotMessage{Author: "Lead", Text: "Lead reporting", Timestamp: testNow})
	view.AppendMessage(BotMessage{Author: "HiveBot", Text: "Bot reporting", Timestamp: testNow, Badge: BadgeBot})

	messages := view.Messages()
	if len(messages) != 2 {
		t.Fatalf("got %d messages, want 2", len(messages))
	}
	if messages[0].Badge != BadgeApp || messages[0].Avatar != TokenAvatarLead {
		t.Fatalf("lead message identity = %q/%q, want APP/avatarLead", messages[0].Badge, messages[0].Avatar)
	}
	if messages[1].Badge != BadgeBot || messages[1].Avatar != TokenAvatarBot {
		t.Fatalf("bot message identity = %q/%q, want BOT/avatarBot", messages[1].Badge, messages[1].Avatar)
	}

	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	if avatars := commandsWithTag(commands, "conversation.avatar"); len(avatars) != 2 {
		t.Fatalf("rendered %d avatars, want 2", len(avatars))
	}
	badgeLabels := commandsWithTag(commands, "conversation.badge.label")
	if len(badgeLabels) != 2 || badgeLabels[0].Text != string(BadgeApp) || badgeLabels[1].Text != string(BadgeBot) {
		t.Fatalf("badge labels = %+v, want APP then BOT", badgeLabels)
	}
	glyphs := commandsWithTag(commands, "conversation.avatar.glyph")
	if len(glyphs) != 2 || glyphs[0].Text != "L" || glyphs[1].Text != "H" {
		t.Fatalf("avatar glyphs = %+v, want L and H", glyphs)
	}
	if authors := commandsWithTag(commands, "conversation.author"); len(authors) != 2 || authors[1].Text != "HiveBot" {
		t.Fatalf("author labels = %+v, want HiveBot second", authors)
	}

	// Long text wraps into several body lines.
	long := strings.Repeat("honeycomb ", 60)
	view.AppendMessage(BotMessage{Author: "Lead", Text: long, Timestamp: testNow})
	bodyLines := commandsWithTag(view.Render(0), "conversation.body")
	if len(bodyLines) <= 2 {
		t.Fatalf("long message produced %d body lines, want wrapped lines", len(bodyLines))
	}
	for _, line := range bodyLines {
		if line.Text != long && runeLen(line.Text) > 200 {
			t.Fatalf("wrapped line %q is too long", line.Text)
		}
	}

	// Narrowing the canvas reflows the transcript taller.
	wideHeight := view.Entries()[2].Rect.Height
	view.SetBounds(Rect{X: 0, Y: 0, Width: 320, Height: 720})
	narrowHeight := view.Entries()[2].Rect.Height
	if narrowHeight <= wideHeight {
		t.Fatalf("narrowing the canvas must add wrapped lines: %v then %v", wideHeight, narrowHeight)
	}
	reflowed := view.Render(0)
	assertCommandsUseTokens(t, reflowed)
	narrowBody := commandsWithTag(reflowed, "conversation.body")
	for _, line := range narrowBody {
		if runeLen(line.Text) > 80 {
			t.Fatalf("narrow body line %q was not wrapped", line.Text)
		}
	}
}

func TestConversationStatusTokens(t *testing.T) {
	groupCases := []struct {
		status protocol.TurnWorkGroupStatus
		want   Token
	}{
		{status: protocol.TurnStatusRunning, want: TokenBotAccent},
		{status: protocol.TurnStatusCompleted, want: TokenTextSecondary},
		{status: protocol.TurnStatusFailed, want: TokenDanger},
		{status: protocol.TurnStatusCancelled, want: TokenTextMuted},
	}
	for _, test := range groupCases {
		if got := groupStatusToken(test.status); got != test.want {
			t.Fatalf("groupStatusToken(%q) = %q, want %q", test.status, got, test.want)
		}
	}
	stepCases := []struct {
		status protocol.TurnWorkGroupStatus
		want   Token
	}{
		{status: protocol.TurnStatusRunning, want: TokenBotAccent},
		{status: protocol.TurnStatusCompleted, want: TokenSuccess},
		{status: protocol.TurnStatusFailed, want: TokenDanger},
		{status: protocol.TurnStatusCancelled, want: TokenTextMuted},
	}
	for _, test := range stepCases {
		if got := stepStatusToken(test.status); got != test.want {
			t.Fatalf("stepStatusToken(%q) = %q, want %q", test.status, got, test.want)
		}
	}
	verdictCases := []struct {
		verdict protocol.ReviewVerdict
		want    Token
	}{
		{verdict: protocol.VerdictApprove, want: TokenSuccess},
		{verdict: protocol.VerdictConcerns, want: TokenReview},
		{verdict: protocol.VerdictReject, want: TokenDanger},
		{verdict: "", want: TokenTextMuted},
	}
	for _, test := range verdictCases {
		if got := verdictToken(test.verdict); got != test.want {
			t.Fatalf("verdictToken(%q) = %q, want %q", test.verdict, got, test.want)
		}
	}
}

func TestConversationStreamEventMetadata(t *testing.T) {
	view := newTestConversation(t)
	event := stepEvent("evt-meta", "turn-a", protocol.StreamEventPermissionRequest)
	event.Title = "Allow shell"
	view.ApplyStreamEvent(event)
	groups := view.Groups()
	if len(groups) != 1 || len(groups[0].Steps) != 1 {
		t.Fatalf("groups = %+v, want one permission step", groups)
	}
	step := groups[0].Steps[0]
	if step.ID != "evt-meta" || step.Kind != "permission_request" || step.Label != "Allow shell" {
		t.Fatalf("step = %+v, want the permission request", step)
	}
	if groups[0].Status != protocol.TurnStatusRunning || groups[0].EndedAt != nil {
		t.Fatalf("running group = %+v, want no end time", groups[0])
	}

	auto := stepEvent("evt-auto", "turn-a", protocol.StreamEventFileChange)
	auto.FilePath = "stage.go"
	view.ApplyStreamEvent(auto)
	groups = view.Groups()
	last := groups[0].Steps[1]
	if last.Label != "stage.go" || last.FilePath != "stage.go" {
		t.Fatalf("file change step = %+v, want the label to fall back to the file path", last)
	}
}
