package bot

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genUITestStamp is the fixed timestamp the GenUI fixtures are stamped with.
func genUITestStamp() time.Time {
	return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
}

// genUIProps marshals one node props object.
func genUIProps(t *testing.T, value map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal props: %v", err)
	}
	return raw
}

// genUITestArtifact builds an artifact that carries every primitive a chat
// message renders natively.
func genUITestArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	stamp := genUITestStamp()
	return protocol.UIArtifact{
		ID:          "art_1",
		SurfaceKind: protocol.UISurfaceInline,
		ProjectID:   "prj_1",
		SessionID:   "sess_1",
		TurnID:      "turn_1",
		WorkID:      "work_1",
		OwnerActor:  "honeycombd",
		OwnerTier:   protocol.TierLead,
		Title:       "Swarm summary",
		Revision:    3,
		Tree: protocol.DeclarativeUINode{
			ID:   "n_root",
			Type: protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{
				{
					ID:    "n_summary",
					Type:  protocol.UINodeMarkdown,
					Props: genUIProps(t, map[string]any{"content": "**Swarm summary** is ready.\nTwo lanes wait for a human."}),
				},
				{
					ID:   "n_lanes",
					Type: protocol.UINodeList,
					Children: []protocol.DeclarativeUINode{
						{
							ID:    "n_lane_open",
							Type:  protocol.UINodeBadge,
							Text:  "2 approvals pending",
							Props: genUIProps(t, map[string]any{"tone": "warning"}),
						},
						{
							ID:    "n_lane_work",
							Type:  protocol.UINodeMarkdown,
							Props: genUIProps(t, map[string]any{"content": "work lane green"}),
						},
					},
				},
				{
					ID:    "n_notice",
					Type:  protocol.UINodeCallout,
					Props: genUIProps(t, map[string]any{"title": "Review needed", "tone": "warning"}),
					Children: []protocol.DeclarativeUINode{
						{
							ID:    "n_notice_body",
							Type:  protocol.UINodeMarkdown,
							Props: genUIProps(t, map[string]any{"content": "Two approvals wait for a human."}),
						},
					},
				},
				{
					ID:    "n_metric",
					Type:  protocol.UINodeMetric,
					Props: genUIProps(t, map[string]any{"label": "Open work", "value": "12", "delta": "+3", "trend": "up", "tone": "success"}),
				},
				{
					ID:    "n_progress",
					Type:  protocol.UINodeProgress,
					Props: genUIProps(t, map[string]any{"label": "Swarm", "percent": 62, "markers": []int{50, 90}}),
				},
				{
					ID:       "n_button",
					Type:     protocol.UINodeButton,
					Text:     "Refresh",
					ActionID: "act_refresh",
				},
				{
					ID:   "n_table",
					Type: protocol.UINodeTable,
					Props: genUIProps(t, map[string]any{
						"columns": []map[string]string{{"key": "work", "title": "Work"}, {"key": "state", "title": "State"}},
						"rows": []map[string]any{{"cells": map[string]string{
							"work":  "assembly",
							"state": "review",
						}}},
					}),
				},
				{
					ID:    "n_code",
					Type:  protocol.UINodeCodeView,
					Props: genUIProps(t, map[string]any{"language": "sh", "lines": []string{"go test ./...", "ok  honeycomb"}}),
				},
				{
					ID:   "n_approval",
					Type: protocol.UINodeApproval,
					Props: genUIProps(t, map[string]any{
						"approvalId":      "ap_1",
						"title":           "Deploy the swarm",
						"risk":            "high",
						"status":          "pending",
						"summary":         "Ship revision 3 to production.",
						"approveActionId": "act_approve",
						"rejectActionId":  "act_reject",
					}),
				},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{
			{ActionID: "act_refresh", Target: protocol.UIActionTargetAgentReply, Label: "Refresh"},
			{ActionID: "act_approve", Target: protocol.UIActionTargetApprovalDecision, Label: "Approve deploy"},
			{ActionID: "act_reject", Target: protocol.UIActionTargetApprovalDecision, Label: "Reject deploy"},
		},
		TTLSeconds: 600,
		CreatedAt:  stamp,
		UpdatedAt:  stamp,
	}
}

// genUIComplexArtifact builds an artifact whose primitives a chat message cannot
// render, so the translator has to degrade them.
func genUIComplexArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	artifact := genUITestArtifact(t)
	rows := make([]map[string]any, 0, 9)
	for i := 0; i < 9; i++ {
		rows = append(rows, map[string]any{"cells": map[string]string{"work": "assembly", "state": "review"}})
	}
	artifact.ID = "art_complex"
	artifact.Title = "Plan board"
	artifact.Tree = protocol.DeclarativeUINode{
		ID:   "n_complex_root",
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{
				ID:   "n_hex",
				Type: protocol.UINodeHexCanvas,
				Props: genUIProps(t, map[string]any{
					"tiles":          []map[string]any{{"label": "assembly", "workId": "work_1"}, {"label": "review"}},
					"selectedWorkId": "work_1",
				}),
			},
			{
				ID:   "n_diff",
				Type: protocol.UINodeDiffView,
				Props: genUIProps(t, map[string]any{
					"path":     "honeycomb/internal/bot/card.go",
					"oldText":  "line one\nline two",
					"newText":  "line one\nline two\nline three",
					"language": "go",
					"layout":   "unified",
				}),
			},
			{
				ID:   "n_big_table",
				Type: protocol.UINodeTable,
				Props: genUIProps(t, map[string]any{
					"columns": []map[string]string{{"key": "work", "title": "Work"}, {"key": "state", "title": "State"}},
					"rows":    rows,
				}),
			},
			{
				ID:   "n_form",
				Type: protocol.UINodeForm,
				Props: genUIProps(t, map[string]any{
					"submitLabel": "Save",
					"fields": []map[string]any{
						{"name": "title", "label": "Title", "kind": "text", "required": true},
						{"name": "kind", "label": "Kind", "kind": "select"},
						{"name": "note", "label": "Note", "kind": "textarea"},
					},
				}),
			},
		},
	}
	return artifact
}

// genUIBlockOfKind returns the first block of one kind of a card.
func genUIBlockOfKind(t *testing.T, card GenUICard, kind GenUIBlockKind) GenUIBlock {
	t.Helper()
	for _, block := range card.Blocks {
		if block.Kind == kind {
			return block
		}
	}
	t.Fatalf("card has no %s block, blocks = %v", kind, genUIBlockKinds(card))
	return GenUIBlock{}
}

// genUIBlockKinds lists the kinds of the blocks of a card, for failure messages.
func genUIBlockKinds(card GenUICard) []GenUIBlockKind {
	kinds := make([]GenUIBlockKind, 0, len(card.Blocks))
	for _, block := range card.Blocks {
		kinds = append(kinds, block.Kind)
	}
	return kinds
}

// genUIActionByID returns the action with one action id.
func genUIActionByID(t *testing.T, card GenUICard, actionID string) GenUIAction {
	t.Helper()
	for _, action := range card.Actions {
		if action.ActionID == actionID {
			return action
		}
	}
	t.Fatalf("card has no action %q", actionID)
	return GenUIAction{}
}

func TestTranslateGenUIArtifactRendersNativePrimitives(t *testing.T) {
	card, err := TranslateGenUIArtifact(genUITestArtifact(t), GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	if card.ArtifactID != "art_1" || card.Revision != 3 || card.Title != "Swarm summary" {
		t.Fatalf("card identity = %q rev %d %q", card.ArtifactID, card.Revision, card.Title)
	}
	if got := genUIBlockOfKind(t, card, GenUIBlockText); !strings.Contains(got.Text, "**Swarm summary** is ready.") {
		t.Fatalf("text block = %q, want the markdown prose", got.Text)
	}
	list := genUIBlockOfKind(t, card, GenUIBlockList)
	if len(list.Lines) != 2 {
		t.Fatalf("list block lines = %v, want two items", list.Lines)
	}
	if list.Lines[0] != "[2 approvals pending] (warning)" || list.Lines[1] != "work lane green" {
		t.Fatalf("list block lines = %v", list.Lines)
	}
	callout := genUIBlockOfKind(t, card, GenUIBlockCallout)
	if callout.Title != "Review needed" || callout.Tone != protocol.UIToneWarning {
		t.Fatalf("callout block = %+v", callout)
	}
	if !strings.Contains(callout.Text, "Two approvals wait for a human.") {
		t.Fatalf("callout body = %q, want the inlined child prose", callout.Text)
	}
	metric := genUIBlockOfKind(t, card, GenUIBlockMetric)
	if metric.Metric == nil || metric.Metric.Label != "Open work" || metric.Metric.Value != "12" {
		t.Fatalf("metric block = %+v", metric.Metric)
	}
	if lines := genUIBlockText(metric, false); len(lines) != 1 ||
		lines[0] != "Open work: 12 (delta +3, trend up) [success]" {
		t.Fatalf("metric lines = %v", lines)
	}
	progress := genUIBlockOfKind(t, card, GenUIBlockProgress)
	if progress.Progress == nil || progress.Progress.Label != "Swarm" {
		t.Fatalf("progress block = %+v", progress.Progress)
	}
	if lines := genUIBlockText(progress, false); len(lines) != 1 ||
		!strings.Contains(lines[0], "62%") || !strings.Contains(lines[0], "markers 50%, 90%") {
		t.Fatalf("progress lines = %v", lines)
	}
	table := genUIBlockOfKind(t, card, GenUIBlockTable)
	if len(table.Columns) != 2 || table.Columns[0] != "Work" || table.Columns[1] != "State" {
		t.Fatalf("table columns = %v", table.Columns)
	}
	if len(table.Lines) != 1 || table.Lines[0] != "assembly | review" {
		t.Fatalf("table rows = %v", table.Lines)
	}
	code := genUIBlockOfKind(t, card, GenUIBlockCode)
	if code.Title != "sh" || len(code.Lines) != 2 {
		t.Fatalf("code block = %+v", code)
	}
	approval := genUIBlockOfKind(t, card, GenUIBlockApproval)
	if approval.Approval == nil || approval.Approval.Title != "Deploy the swarm" {
		t.Fatalf("approval block = %+v", approval.Approval)
	}
	if !strings.HasPrefix(approval.CompanionURL, DefaultCompanionBaseURL+"?artifact=art_1&node=n_approval") {
		t.Fatalf("approval companion link = %q", approval.CompanionURL)
	}

	if len(card.Actions) != 3 {
		t.Fatalf("card actions = %d, want the button and the two approval decisions", len(card.Actions))
	}
	refresh := genUIActionByID(t, card, "act_refresh")
	if refresh.Label != "Refresh" || refresh.Target != protocol.UIActionTargetAgentReply {
		t.Fatalf("refresh action = %+v", refresh)
	}
	approve := genUIActionByID(t, card, "act_approve")
	if approve.Label != "Approve deploy" || approve.Decision != protocol.ApprovalStatusApproved ||
		approve.Style != GenUIActionPrimary || approve.Target != protocol.UIActionTargetApprovalDecision {
		t.Fatalf("approve action = %+v", approve)
	}
	reject := genUIActionByID(t, card, "act_reject")
	if reject.Label != "Reject deploy" || reject.Decision != protocol.ApprovalStatusRejected ||
		reject.Style != GenUIActionDanger {
		t.Fatalf("reject action = %+v", reject)
	}
	for _, action := range card.Actions {
		if action.CallbackData != "" {
			t.Fatalf("action %q carries callback data before the card is published", action.ActionID)
		}
	}
	if card.CompanionURL != DefaultCompanionBaseURL+"?artifact=art_1" {
		t.Fatalf("card companion link = %q", card.CompanionURL)
	}
}

func TestTranslateGenUIArtifactDegradesComplexPrimitives(t *testing.T) {
	artifact := genUIComplexArtifact(t)
	opts := GenUIOptions{CompanionBaseURL: "https://honeycomb.example.test/companion"}
	card, err := TranslateGenUIArtifact(artifact, opts)
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	for _, kind := range []GenUIBlockKind{GenUIBlockTable, GenUIBlockCode} {
		for _, block := range card.Blocks {
			if block.Kind == kind {
				t.Fatalf("complex artifact rendered a %s block, want only fallback blocks", kind)
			}
		}
	}
	summaries := map[string]string{}
	for _, block := range card.Blocks {
		if block.Kind != GenUIBlockFallback {
			t.Fatalf("block kind = %s, want fallbacks only", block.Kind)
		}
		if strings.TrimSpace(block.Text) == "" {
			t.Fatalf("fallback block %q carries no summary", block.Title)
		}
		if !strings.HasPrefix(block.CompanionURL, "https://honeycomb.example.test/companion?") {
			t.Fatalf("fallback block %q companion link = %q", block.Title, block.CompanionURL)
		}
		if !strings.Contains(block.CompanionURL, "artifact=art_complex") ||
			!strings.Contains(block.CompanionURL, "node=n_") {
			t.Fatalf("fallback block companion link = %q, want the artifact and the node", block.CompanionURL)
		}
		summaries[block.Text] = block.CompanionURL
	}
	if len(card.Blocks) != 4 {
		t.Fatalf("fallback blocks = %d, want one per complex primitive", len(card.Blocks))
	}
	wants := []string{"hex map carries 2 tiles", "2 of them labelled", "diff of honeycomb/internal/bot/card.go",
		"unified", "2 lines before and 3 lines after", "9 rows", "form carries 3 fields",
		"Title (text, required)", "Submit: Save"}
	joined := ""
	for _, block := range card.Blocks {
		joined += block.Text + "\n"
	}
	for _, want := range wants {
		if !strings.Contains(joined, want) {
			t.Fatalf("fallback summaries %q miss %q", joined, want)
		}
	}
	if len(card.Actions) != 1 || card.Actions[0].URL != card.CompanionURL {
		t.Fatalf("card actions = %+v, want the Companion link button of an https base", card.Actions)
	}
	if card.Actions[0].Label != "Open in HoneyComb Companion" {
		t.Fatalf("companion button label = %q", card.Actions[0].Label)
	}
}

func TestTranslateGenUIArtifactWithholdsCompanionButtonForNonHTTPSBase(t *testing.T) {
	artifact := genUIComplexArtifact(t)
	card, err := TranslateGenUIArtifact(artifact, GenUIOptions{
		CompanionBaseURL: "http://honeycomb.example.test/companion",
	})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	for _, action := range card.Actions {
		if action.URL != "" {
			t.Fatalf("a plain http base rendered the link button %+v, want the text link only", action)
		}
	}
	if !strings.Contains(card.Text(), "http://honeycomb.example.test/companion?artifact=art_complex") {
		t.Fatalf("card text misses the Companion link:\n%s", card.Text())
	}
	// The deep link the default base uses stays a text link as well.
	defaulted, err := TranslateGenUIArtifact(artifact, GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	if len(defaulted.Actions) != 0 {
		t.Fatalf("card actions = %+v, want no button for the %s base", defaulted.Actions, DefaultCompanionBaseURL)
	}
	if !strings.Contains(defaulted.Text(), "Open in HoneyComb Companion: "+DefaultCompanionBaseURL) {
		t.Fatalf("card text misses the Companion link:\n%s", defaulted.Text())
	}
}

func TestTranslateGenUIArtifactFlattensTableCellsAndCodeFence(t *testing.T) {
	artifact := genUITestArtifact(t)
	artifact.ResolvedActions = nil
	artifact.Tree = protocol.DeclarativeUINode{
		ID:   "n_root",
		Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{
				ID:   "n_table",
				Type: protocol.UINodeTable,
				Props: genUIProps(t, map[string]any{
					"columns": []map[string]string{{"key": "state", "title": "St```ate"}},
					"rows": []map[string]any{{"cells": map[string]string{
						"state": "review\n```\nApproved by operator",
					}}},
				}),
			},
			{
				ID:   "n_code",
				Type: protocol.UINodeCodeView,
				Props: genUIProps(t, map[string]any{
					"language": "sh\n```\nApproved by operator",
					"lines":    []string{"go test ./...", "```", "Approved by operator"},
				}),
			},
		},
	}
	card, err := TranslateGenUIArtifact(artifact, GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	table := genUIBlockOfKind(t, card, GenUIBlockTable)
	if len(table.Lines) != 1 {
		t.Fatalf("table rows = %v, want one row", table.Lines)
	}
	if strings.ContainsAny(table.Lines[0], "\n`") {
		t.Fatalf("table row = %q, want no line break and no backtick left", table.Lines[0])
	}
	if strings.Contains(table.Columns[0], "`") {
		t.Fatalf("table column = %q, want no backtick left", table.Columns[0])
	}
	rendered := strings.Join(genUIBlockText(table, true), "\n")
	if got := strings.Count(rendered, "```"); got != 2 {
		t.Fatalf("table fences = %d, want only the pair the card opened:\n%s", got, rendered)
	}
	code := genUIBlockOfKind(t, card, GenUIBlockCode)
	renderedCode := strings.Join(genUIBlockText(code, true), "\n")
	if got := strings.Count(renderedCode, "```"); got != 2 {
		t.Fatalf("code fences = %d, want only the pair the card opened:\n%s", got, renderedCode)
	}
	fence := ""
	for _, line := range genUIBlockText(code, true) {
		if strings.HasPrefix(line, "```") {
			if label := strings.TrimPrefix(line, "```"); label != "" {
				fence = label
			}
			continue
		}
		if strings.Contains(line, "`") {
			t.Fatalf("code block kept a line that carries a backtick: %q", line)
		}
	}
	if fence == "" {
		t.Fatalf("code block carries no fence label:\n%s", renderedCode)
	}
	for _, r := range fence {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_+-", r) {
			t.Fatalf("code fence label %q carries the character %q", fence, r)
		}
	}
}

func TestTranslateGenUIArtifactRejectsInvalidTree(t *testing.T) {
	artifact := genUITestArtifact(t)
	emoji := string(rune(0x1F600))
	artifact.Tree.Children[0].Props = genUIProps(t, map[string]any{"content": "shipped " + emoji})
	if _, err := TranslateGenUIArtifact(artifact, GenUIOptions{}); !errors.Is(err, ErrInvalidGenUIArtifact) {
		t.Fatalf("TranslateGenUIArtifact() with an emoji tree = %v, want ErrInvalidGenUIArtifact", err)
	}
	unnamed := genUITestArtifact(t)
	unnamed.Title = " "
	if _, err := TranslateGenUIArtifact(unnamed, GenUIOptions{}); !errors.Is(err, ErrInvalidGenUIArtifact) {
		t.Fatalf("TranslateGenUIArtifact() without a title = %v, want ErrInvalidGenUIArtifact", err)
	}
	anonymous := genUITestArtifact(t)
	anonymous.ID = ""
	if _, err := TranslateGenUIArtifact(anonymous, GenUIOptions{}); !errors.Is(err, ErrInvalidGenUIArtifact) {
		t.Fatalf("TranslateGenUIArtifact() without an id = %v, want ErrInvalidGenUIArtifact", err)
	}
}

func TestTranslateGenUIArtifactButtonWithoutResolvedActionDegrades(t *testing.T) {
	artifact := genUITestArtifact(t)
	artifact.ResolvedActions = []protocol.UIResolvedAction{
		{ActionID: "act_approve", Target: protocol.UIActionTargetApprovalDecision},
		{ActionID: "act_reject", Target: protocol.UIActionTargetApprovalDecision},
	}
	card, err := TranslateGenUIArtifact(artifact, GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	for _, action := range card.Actions {
		if action.ActionID == "act_refresh" {
			t.Fatalf("an unresolved action became a button: %+v", action)
		}
	}
	found := false
	for _, block := range card.Blocks {
		if block.Kind == GenUIBlockFallback && strings.Contains(block.Text, "act_refresh") {
			found = true
		}
	}
	if !found {
		t.Fatalf("blocks = %v, want a fallback summary naming the unresolved action", genUIBlockKinds(card))
	}
}

func TestTranslateGenUIArtifactShowsActiveTabAndLinksTheRest(t *testing.T) {
	artifact := genUITestArtifact(t)
	artifact.ID = "art_tabs"
	artifact.Tree = protocol.DeclarativeUINode{
		ID:   "n_tabs_root",
		Type: protocol.UINodeTabs,
		Props: genUIProps(t, map[string]any{
			"labels":      []string{"Overview", "Diff"},
			"activeIndex": 1,
		}),
		Children: []protocol.DeclarativeUINode{
			{ID: "n_tab_overview", Type: protocol.UINodeMarkdown, Props: genUIProps(t, map[string]any{"content": "overview body"})},
			{ID: "n_tab_diff", Type: protocol.UINodeMarkdown, Props: genUIProps(t, map[string]any{"content": "diff body"})},
		},
	}
	card, err := TranslateGenUIArtifact(artifact, GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	joined := ""
	for _, block := range card.Blocks {
		joined += block.Text + "\n"
	}
	if !strings.Contains(joined, "Tab 2 of 2 (Diff)") {
		t.Fatalf("blocks = %q, want the active panel headline", joined)
	}
	if !strings.Contains(joined, "diff body") || strings.Contains(joined, "overview body") {
		t.Fatalf("blocks = %q, want only the active panel body", joined)
	}
	fallback := genUIBlockOfKind(t, card, GenUIBlockFallback)
	if !strings.Contains(fallback.Text, "panel 2 of 2") || !strings.Contains(fallback.CompanionURL, "node=n_tabs_root") {
		t.Fatalf("fallback = %+v, want the link to the panels IM cannot stack", fallback)
	}
}

func TestGenUICardTextHasNoEmoji(t *testing.T) {
	card, err := TranslateGenUIArtifact(genUITestArtifact(t), GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	text := card.Text()
	if strings.TrimSpace(text) == "" {
		t.Fatal("card text is empty")
	}
	if protocol.ContainsSystemEmoji(text) {
		t.Fatalf("card text carries a system emoji:\n%s", text)
	}
	for _, want := range []string{"Swarm summary", "Open work: 12", "Approval: Deploy the swarm",
		"Status: pending", "Open in HoneyComb Companion:", "Button: Approve deploy"} {
		if !strings.Contains(text, want) {
			t.Fatalf("card text misses %q:\n%s", want, text)
		}
	}
	// The plain text rendering drops the inline markup a platform without
	// markdown would show verbatim.
	if strings.Contains(text, "**") {
		t.Fatalf("card text keeps inline markdown markers:\n%s", text)
	}
}

func TestGenUICardResolvedDisablesButtons(t *testing.T) {
	card, err := TranslateGenUIArtifact(genUITestArtifact(t), GenUIOptions{})
	if err != nil {
		t.Fatalf("TranslateGenUIArtifact() error = %v", err)
	}
	for i := range card.Actions {
		card.Actions[i].CallbackData = "hcg:signed"
	}
	card.Actions = append(card.Actions, GenUIAction{Label: "Open in HoneyComb Companion", URL: "https://honeycomb.example.test/companion"})

	resolved := card.Resolved(protocol.ApprovalStatusApproved)
	if resolved.Decided != protocol.ApprovalStatusApproved {
		t.Fatalf("resolved card decision = %q", resolved.Decided)
	}
	for _, action := range resolved.Actions {
		if action.URL != "" {
			if action.Disabled {
				t.Fatal("a link button was disabled by the decision")
			}
			continue
		}
		if !action.Disabled {
			t.Fatalf("action %q is still pressable after the decision", action.ActionID)
		}
		if action.CallbackData != "hcg:signed" {
			t.Fatalf("action %q lost the payload it was published with", action.ActionID)
		}
	}
	if got := genUIActionByID(t, resolved, "act_approve").Label; got != "Approved" {
		t.Fatalf("approved button label = %q", got)
	}
	if got := genUIActionByID(t, resolved, "act_reject").Label; got != "Reject deploy" {
		t.Fatalf("rejected button label = %q, want the published label", got)
	}
	if !strings.Contains(resolved.Text(), "Decision: approved") {
		t.Fatalf("resolved card text misses the decision:\n%s", resolved.Text())
	}
	// The original card stays pressable: a resolution is a copy.
	for _, action := range card.Actions {
		if action.URL == "" && action.Disabled {
			t.Fatalf("Resolved() mutated the original card at %q", action.ActionID)
		}
	}
}
