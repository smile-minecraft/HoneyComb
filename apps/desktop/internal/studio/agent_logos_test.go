package studio

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestAgentLogoSVGCachesAllKnownAgents(t *testing.T) {
	logos := assets.ListAgentLogos()
	if len(logos) != 16 {
		t.Fatalf("expected 16 agent logos, got %d", len(logos))
	}
	for _, id := range logos {
		first := agentLogoSVG(id)
		if first == nil {
			t.Fatalf("agentLogoSVG(%q) returned nil", id)
		}
		second := agentLogoSVG(id)
		if first != second {
			t.Errorf("agentLogoSVG(%q) did not return cached instance", id)
		}
	}
	if got := agentLogoSVG("claude-code"); got != agentLogoSVG("claude") {
		t.Error("agentLogoSVG alias claude-code did not resolve to claude")
	}
	if got := agentLogoSVG("cursor"); got != agentLogoSVG("cursor-agent") {
		t.Error("agentLogoSVG alias cursor did not resolve to cursor-agent")
	}
	if got := agentLogoSVG("unknown-custom-agent"); got != nil {
		t.Errorf("agentLogoSVG(unknown) = %v, want nil", got)
	}
	if got := agentLogoSVG(""); got != nil {
		t.Errorf("agentLogoSVG(empty) = %v, want nil", got)
	}
}

func TestInferAgentLogoID(t *testing.T) {
	cases := []struct {
		name       string
		candidates []string
		want       string
	}{
		{name: "exact id", candidates: []string{"opencode"}, want: "opencode"},
		{name: "display name", candidates: []string{"Claude Code"}, want: "claude"},
		{name: "model prefix", candidates: []string{"group/workbee"}, want: "workbee"},
		{name: "reviewer bee", candidates: []string{"Reviewer Bee"}, want: "workbee"},
		{name: "cursor display", candidates: []string{"Cursor Agent"}, want: "cursor-agent"},
		{name: "alias", candidates: []string{"gemini-cli"}, want: "gemini"},
		{name: "fallback to second candidate", candidates: []string{"HoneyComb", "codex"}, want: "codex"},
		{name: "does not match pi inside api", candidates: []string{"api-worker"}, want: ""},
		{name: "unknown author", candidates: []string{"Dorothy", "OpenKodo"}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := inferAgentLogoID(tc.candidates...); got != tc.want {
				t.Errorf("inferAgentLogoID(%v) = %q, want %q", tc.candidates, got, tc.want)
			}
		})
	}
}

func TestDemoAndDaemonLinkPopulateSessionAgents(t *testing.T) {
	demo := NewDemo(time.Now())
	wantDemoAgents := map[string]string{
		"studio-native":   "claude",
		"hivework-events": "opencode",
		"workbee-release": "workbee",
		"theme-engine":    "codex",
	}
	for _, session := range demo.Sessions {
		want, ok := wantDemoAgents[session.ID]
		if !ok {
			continue
		}
		if session.Agent != want {
			t.Errorf("demo session %q agent = %q, want %q", session.ID, session.Agent, want)
		}
		if agentLogoSVG(session.Agent) == nil {
			t.Errorf("demo session %q agent %q has no logo", session.ID, session.Agent)
		}
	}

	converted := daemonlink.SidebarSessions([]daemonlink.Session{
		{ID: "s1", Title: "Main", Agent: "claude", Tier: string(protocol.TierLead)},
		{ID: "s2", Title: "Custom", Agent: "my-custom", Tier: string(protocol.TierSubagent)},
	}, protocol.NotificationBadgeState{})
	if len(converted) != 2 || converted[0].Agent != "claude" || converted[1].Agent != "my-custom" {
		t.Fatalf("daemonlink.SidebarSessions agents = %+v", converted)
	}
}

func TestAgentLogosRenderAcrossStudioViews(t *testing.T) {
	model, tt := newTestWindow(t)
	// Verify sidebar session rows carry demo agents.
	var sessionSection sidebar.SectionView
	for _, sec := range model.Shell().Sidebar().Sections() {
		if sec.Section == sidebar.SectionSessions {
			sessionSection = sec
			break
		}
	}
	if len(sessionSection.Rows) == 0 {
		t.Fatal("expected demo sidebar session rows")
	}
	for _, row := range sessionSection.Rows {
		if row.Agent == "" {
			t.Errorf("demo sidebar row %q missing Agent", row.ID)
		}
	}

	// Open the demo conversation (renders message avatars and subagent result card).
	click(t, tt, "studio-native-app")
	tt.Frame()
	if !tt.HasText("Theme hot switch review") {
		t.Errorf("expected subagent result card in demo conversation, got %q", tt.Texts())
	}

	// Open an empty session (renders empty conversation welcome with agent logo).
	click(t, tt, "hivework-events")
	tt.Frame()
	if got := model.activeSessionAgent(); got != "opencode" {
		t.Errorf("activeSessionAgent() = %q, want opencode", got)
	}
}
