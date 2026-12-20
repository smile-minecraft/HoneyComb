package stage

import (
	"strings"
	"testing"
	"time"
)

func TestConversationEmbedsAnInlineGenUIArtifact(t *testing.T) {
	view := newTestConversation(t)
	view.AppendMessage(BotMessage{
		ID:        "msg-1",
		Author:    "HoneyComb",
		Badge:     BadgeApp,
		Text:      "Plan is ready.",
		Timestamp: testNow,
	})
	if !view.UpsertUIArtifact("art-plan", "Plan comparison", 1) {
		t.Fatal("UpsertUIArtifact reported no change for a new card")
	}
	entries := view.Entries()
	if len(entries) != 2 {
		t.Fatalf("transcript has %d entries, want 2", len(entries))
	}
	card := entries[1]
	if card.Kind != EntryUIArtifact {
		t.Fatalf("second entry kind = %q, want %q", card.Kind, EntryUIArtifact)
	}
	if card.Artifact.ArtifactID != "art-plan" || card.Artifact.Title != "Plan comparison" {
		t.Errorf("artifact entry = %+v", card.Artifact)
	}
	if card.Artifact.Revision != 1 {
		t.Errorf("artifact revision = %d, want 1", card.Artifact.Revision)
	}
	// The card stacks below the message that produced it and occupies a slot.
	if card.Rect.Y <= entries[0].Rect.Y {
		t.Errorf("card sits at y %v, above the message at %v", card.Rect.Y, entries[0].Rect.Y)
	}
	if card.Rect.Height != conversationArtifact+conversationGap {
		t.Errorf("card slot height = %v, want %v", card.Rect.Height, conversationArtifact+conversationGap)
	}
	if !view.HasArtifact("art-plan") || view.HasArtifact("art-missing") {
		t.Error("HasArtifact does not report the embedded card alone")
	}
}

func TestConversationUIPatchKeepsTheArtifactSlotAndRevision(t *testing.T) {
	view := newTestConversation(t)
	view.AppendMessage(BotMessage{ID: "msg-1", Author: "HoneyComb", Text: "Plan is ready.", Timestamp: testNow})
	view.UpsertUIArtifact("art-plan", "Plan comparison", 1)
	before := view.Entries()[1].Rect

	// A newer revision updates the card in place: same slot, new revision.
	if !view.UpsertUIArtifact("art-plan", "Plan comparison", 2) {
		t.Fatal("UpsertUIArtifact reported no change for a revision bump")
	}
	entries := view.Entries()
	if len(entries) != 2 {
		t.Fatalf("a revision bump moved the card: %d entries", len(entries))
	}
	if entries[1].Artifact.Revision != 2 {
		t.Errorf("artifact revision = %d, want 2", entries[1].Artifact.Revision)
	}
	if entries[1].Rect != before {
		t.Errorf("card rect moved from %+v to %+v", before, entries[1].Rect)
	}
	// The same revision again changes nothing, so a redelivered event costs no
	// relayout.
	if view.UpsertUIArtifact("art-plan", "Plan comparison", 2) {
		t.Error("UpsertUIArtifact reported a change for the revision it already held")
	}
}

func TestConversationClosesAndMeasuresItsArtifacts(t *testing.T) {
	view := newTestConversation(t)
	view.AppendMessage(BotMessage{ID: "msg-1", Author: "HoneyComb", Text: "Plan is ready.", Timestamp: testNow})
	view.UpsertUIArtifact("art-plan", "Plan comparison", 1)
	view.UpsertUIArtifact("art-decision", "Decision card", 1)

	// The host measures the native card, and the following entries move down.
	before := view.Entries()[2].Rect.Y
	if !view.SetArtifactHeight("art-plan", 320) {
		t.Fatal("SetArtifactHeight reported no change")
	}
	if got := view.Entries()[2].Rect.Y - before; got != 100 {
		t.Errorf("decision card moved %v after the first card grew by 100", got)
	}
	if view.SetArtifactHeight("art-plan", 320) {
		t.Error("SetArtifactHeight reported a change for the height it already held")
	}
	if view.SetArtifactHeight("art-missing", 200) {
		t.Error("SetArtifactHeight reported a change for a card that is not embedded")
	}

	// Closing a card leaves the transcript and the remaining card closes up.
	if !view.CloseUIArtifact("art-plan") {
		t.Fatal("CloseUIArtifact reported no change")
	}
	artifacts := view.Artifacts()
	if len(artifacts) != 1 || artifacts[0].ArtifactID != "art-decision" {
		t.Fatalf("artifacts after close = %+v", artifacts)
	}
	if view.CloseUIArtifact("art-plan") {
		t.Error("CloseUIArtifact reported a change for a card that is already gone")
	}
}

func TestConversationRenderPaintsTheArtifactCard(t *testing.T) {
	view := newTestConversation(t)
	view.UpsertUIArtifact("art-plan", "Plan comparison", 3)
	commands := view.Render(testNow.UnixMilli())
	var frame Token
	var title, revision string
	for _, cmd := range commands {
		switch cmd.Tag {
		case "conversation.artifact":
			frame = cmd.Fill
		case "conversation.artifact.title":
			title = cmd.Text
		case "conversation.artifact.revision":
			revision = cmd.Text
		}
	}
	if frame != TokenElevated {
		t.Errorf("card frame fill = %q, want the elevated surface", frame)
	}
	if title != "Plan comparison" {
		t.Errorf("card title = %q", title)
	}
	if !strings.Contains(revision, "3") {
		t.Errorf("card revision = %q, want the revision the card shows", revision)
	}
}

func TestConversationClearsEmbeddedArtifacts(t *testing.T) {
	view := newTestConversation(t)
	view.UpsertUIArtifact("art-plan", "Plan comparison", 1)
	view.Clear()
	if len(view.Artifacts()) != 0 {
		t.Errorf("Clear kept %d embedded cards", len(view.Artifacts()))
	}
	if view.UpsertUIArtifact("", "Nameless", 1) {
		t.Error("UpsertUIArtifact accepted an empty artifact id")
	}
	_ = time.Now
}
