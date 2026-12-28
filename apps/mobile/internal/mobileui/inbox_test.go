package mobileui

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestPhoneInboxOpensRealConversation(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true, Label: "Connected"})
	sessions := testSessions()
	sessions[1].Tier = string(protocol.TierBot)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.applyAgent(sessions...)
	h.afterSelect = func(id string) {
		if err := h.ctl.Agent().SelectSession(id); err != nil {
			t.Fatal(err)
		}
		h.ctl.Agent().SetMessages(id, testSessionMessages(id))
	}
	h.click("Bot Core Lead")
	if len(h.selected) != 0 {
		t.Fatal("a directory id must never be sent as a session id")
	}
	h.click("Open chat Docs pass")
	h.wantText("The mobile suite is green.")
	h.model.composer.text.Set("Check this")
	h.click(AgentSendActionLabel)
	if len(h.sent) != 1 || h.sent[0] != (app.SendRequest{SessionID: "session-docs", Text: "Check this"}) {
		t.Fatalf("wrong destination: %+v", h.sent)
	}
	h.model.composer.text.Set("Private draft")
	h.click("Back to inbox")
	h.click("Open chat Core refactor")
	if got := h.model.composer.text.Peek(); got != "" {
		t.Fatalf("draft leaked into a different chat: %s", got)
	}
	h.click("Back to inbox")
	h.click("Open chat Docs pass")
	if got := h.model.composer.text.Peek(); got != "Private draft" {
		t.Fatalf("lost draft: %q", got)
	}
}
