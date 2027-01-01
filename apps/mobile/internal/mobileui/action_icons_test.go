package mobileui

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// companionActionIcons are the operation glyphs the companion shares with
// Studio: the arrow that leaves a conversation and the plus of a new session.
var companionActionIcons = []string{"arrow-left", "plus"}

// TestCompanionActionIconsAreWhiteStrokesOnADisc proves the companion ships the
// same white line art on a coloured disc as Studio, so the glyphs hold their
// contrast on a light phone theme.
func TestCompanionActionIconsAreWhiteStrokesOnADisc(t *testing.T) {
	for _, name := range companionActionIcons {
		name := name
		t.Run(name, func(t *testing.T) {
			data, err := iconAssets.ReadFile("assets/icons/" + name + ".svg")
			if err != nil {
				t.Fatalf("companion icon %q is missing: %v", name, err)
			}
			svg := string(data)
			if !strings.Contains(svg, `<circle cx="0" cy="0" r="10.5" fill="#339CFF"/>`) {
				t.Errorf("icon %q has no coloured disc behind its strokes: %s", name, svg)
			}
			if !strings.Contains(svg, `stroke="white"`) {
				t.Errorf("icon %q is not drawn with white line strokes: %s", name, svg)
			}
			if strings.Contains(svg, `stroke="#`) {
				t.Errorf("icon %q strokes its glyph in colour: %s", name, svg)
			}
			if got := strings.Count(svg, `fill="#`); got != 1 {
				t.Errorf("icon %q has %d coloured fills, want the single disc behind the strokes: %s", name, got, svg)
			}
			if loadIconSVG(name) == nil {
				t.Errorf("icon %q no longer parses as a vector asset", name)
			}
		})
	}
}

// TestCompanionColourIconsKeepTheirPalette proves the rest of the companion set
// keeps its full-colour Jelly drawing.
func TestCompanionColourIconsKeepTheirPalette(t *testing.T) {
	cases := map[string]string{
		"close":    "#FF4769",
		"hex-map":  "#FFC544",
		"search":   "#977AFF",
		"settings": "#22CA91",
	}
	for name, ink := range cases {
		name, ink := name, ink
		t.Run(name, func(t *testing.T) {
			data, err := iconAssets.ReadFile("assets/icons/" + name + ".svg")
			if err != nil {
				t.Fatalf("companion icon %q is missing: %v", name, err)
			}
			if !strings.Contains(string(data), ink) {
				t.Errorf("icon %q lost its %s drawing: %s", name, ink, data)
			}
		})
	}
}

// TestPhoneConversationKeepsItsLabelledBackTapTarget proves the restyled arrow
// still sits in the labelled row that takes the person back to the inbox, and
// that the row keeps the companion's minimum tap target.
func TestPhoneConversationKeepsItsLabelledBackTapTarget(t *testing.T) {
	h := chatHarness(t)
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	sessions := append(testSessions(), client.Session{
		ID: "bot-domain-core", ProjectID: "project-core", Title: "Core Lead",
		Tier: string(protocol.TierBot), Running: true, Agent: "claude",
		CreatedAt: testTime, UpdatedAt: testTime,
	})
	h.applyAgent(sessions...)
	h.afterSelect = func(id string) {
		if err := h.ctl.Agent().SelectSession(id); err != nil {
			t.Errorf("SelectSession %s: %v", id, err)
			return
		}
		h.ctl.Agent().SetMessages(id, []client.SessionMessage{
			{ID: "b-msg", SessionID: id, Role: client.SessionRoleBot, Author: "Core Lead", Text: "Bot chat ready.", CreatedAt: testTime},
		})
	}
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click("Bot Core Lead")
	h.wantText("Back to inbox")

	node, ok := h.tt.AccessNamed("Back to inbox")
	if !ok {
		t.Fatalf("the back row is not labelled for assistive technology (texts %q)", h.tt.Texts())
	}
	if node.Bounds.H < 45 || node.Bounds.W < 45 {
		t.Errorf("the back row measures %.0f x %.0f, want at least the 45 px tap target", node.Bounds.W, node.Bounds.H)
	}
}
