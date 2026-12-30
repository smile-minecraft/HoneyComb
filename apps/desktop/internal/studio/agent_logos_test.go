package studio

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// remoteAgentLogoSVG is a provider logo shaped like the ones the official ACP
// Registry publishes: a monochrome drawing on its own grid.
const remoteAgentLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M2 2h12v12H2z" fill="currentColor"/></svg>`

// remoteColorAgentLogoSVG is a full colour provider logo, the way WorkBee
// publishes its character.
const remoteColorAgentLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M2 2h12v12H2z" fill="#ffcc00"/></svg>`

func TestAgentLogoSVGCachesAllKnownAgents(t *testing.T) {
	logos := assets.ListAgentLogos()
	if len(logos) != 14 {
		t.Fatalf("expected 14 agent logos (13 official ACP Registry providers plus WorkBee), got %d", len(logos))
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
	if got := agentLogoSVG("claude-acp"); got != agentLogoSVG("claude") {
		t.Error("agentLogoSVG alias claude-acp did not resolve to claude")
	}
	for _, id := range []string{"omp", "openclaw", "unknown-custom-agent", ""} {
		if got := agentLogoSVG(id); got != nil {
			t.Errorf("agentLogoSVG(%q) = %v, want nil", id, got)
		}
	}
}

func TestBundledAgentLogosReportTheirPainting(t *testing.T) {
	// WorkBee draws its own character, so the window must keep its palette.
	if logo := bundledAgentLogo("workbee"); !logo.valid() {
		t.Fatal("bundledAgentLogo(workbee) has no logo")
	} else if logo.monochrome {
		t.Error("the WorkBee character is a full colour drawing, want monochrome=false")
	}
	// The official ACP Registry logos paint with currentColor.
	for _, id := range []string{"claude", "codex", "opencode", "cursor-agent"} {
		logo := bundledAgentLogo(id)
		if !logo.valid() {
			t.Fatalf("bundledAgentLogo(%q) has no logo", id)
		}
		if !logo.monochrome {
			t.Errorf("bundledAgentLogo(%q) monochrome = false, want true", id)
		}
	}
	for _, id := range []string{"omp", "openclaw", "unknown-custom-agent"} {
		if logo := bundledAgentLogo(id); logo.valid() {
			t.Errorf("bundledAgentLogo(%q) = %v, want the zero logo", id, logo.svg)
		}
	}
}

// agentLogoTestServer serves one provider logo and counts its requests.
func agentLogoTestServer(t *testing.T, body string, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

// waitForAgentLogo polls a window until the remote logo of an agent landed.
func waitForAgentLogo(t *testing.T, model *Model, agentID string) agentLogo {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if logo := model.agentLogo(agentID); logo.valid() {
			return logo
		}
		if time.Now().After(deadline) {
			t.Fatalf("agentLogo(%q) never landed a logo", agentID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRemoteAgentLogoIsFetchedValidatedAndCached(t *testing.T) {
	var requests atomic.Int32
	server := agentLogoTestServer(t, remoteAgentLogoSVG, &requests)
	model, _ := newTestWindow(t)
	model.logoClient = server.Client()
	model.registry.agents.Set([]daemonlink.ACPAgent{{
		ID:   "github-copilot-cli",
		Icon: server.URL + "/github-copilot-cli.svg",
	}})

	// While the download is on its way the window keeps its fallback icon.
	if logo := model.agentLogo("github-copilot-cli"); logo.valid() {
		t.Fatal("agentLogo returned a logo before the download landed")
	}
	logo := waitForAgentLogo(t, model, "github-copilot-cli")
	if !logo.monochrome {
		t.Error("a currentColor provider logo must be painted as a monochrome icon")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("icon requests = %d, want 1", got)
	}

	// The logo is cached by its URL: another window reuses it.
	other, _ := newTestWindow(t)
	other.logoClient = server.Client()
	other.registry.agents.Set([]daemonlink.ACPAgent{{
		ID:   "github-copilot-cli",
		Icon: server.URL + "/github-copilot-cli.svg",
	}})
	if got := other.agentLogo("github-copilot-cli"); !got.valid() {
		t.Error("a second window did not reuse the cached provider logo")
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("icon requests = %d after the cache hit, want 1", got)
	}
}

func TestRemoteColorAgentLogoKeepsItsPalette(t *testing.T) {
	var requests atomic.Int32
	server := agentLogoTestServer(t, remoteColorAgentLogoSVG, &requests)
	model, _ := newTestWindow(t)
	model.logoClient = server.Client()
	model.registry.agents.Set([]daemonlink.ACPAgent{{
		ID:   "devin",
		Icon: server.URL + "/devin.svg",
	}})

	if logo := waitForAgentLogo(t, model, "devin"); logo.monochrome {
		t.Error("a full colour provider logo must be painted as an image, want monochrome=false")
	}
}

func TestRemoteAgentLogosRefuseUnsafeAnswers(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "oversized", body: strings.Repeat("a", maxAgentLogoBytes+1)},
		{name: "not svg", body: "this is not an svg document"},
		{name: "empty", body: ""},
		{name: "emoji", body: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><text>` + "\U0001F600" + `</text></svg>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := agentLogoTestServer(t, tc.body, &requests)
			model, _ := newTestWindow(t)
			model.logoClient = server.Client()
			iconURL := server.URL + "/" + strings.ReplaceAll(tc.name, " ", "-") + ".svg"
			model.registry.agents.Set([]daemonlink.ACPAgent{{ID: "junie", Icon: iconURL}})

			if logo := model.agentLogo("junie"); logo.valid() {
				t.Fatal("agentLogo returned a logo before the download landed")
			}
			deadline := time.Now().Add(2 * time.Second)
			for requests.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("icon requests = %d, want 1", got)
			}
			if logo := model.agentLogo("junie"); logo.valid() {
				t.Error("a refused provider logo must not reach the renderer")
			}
		})
	}
}

func TestAgentLogoURLPolicy(t *testing.T) {
	allowed := []string{
		"https://cdn.agentclientprotocol.com/registry/v1/latest/claude-acp.svg",
		"http://127.0.0.1:8080/claude-acp.svg",
		"http://localhost:8080/claude-acp.svg",
	}
	for _, raw := range allowed {
		if _, ok := agentLogoURL(raw); !ok {
			t.Errorf("agentLogoURL(%q) = false, want true", raw)
		}
	}
	refused := []string{
		"",
		"   ",
		"claude-acp.svg",
		"http://cdn.agentclientprotocol.com/registry/v1/latest/claude-acp.svg",
		"ftp://cdn.agentclientprotocol.com/claude-acp.svg",
		"file:///tmp/claude-acp.svg",
		"javascript:alert(1)",
	}
	for _, raw := range refused {
		if got, ok := agentLogoURL(raw); ok || got != "" {
			t.Errorf("agentLogoURL(%q) = (%q, %v), want it refused", raw, got, ok)
		}
	}
}

func TestDemoWindowNeverFetchesProviderLogos(t *testing.T) {
	var requests atomic.Int32
	server := agentLogoTestServer(t, remoteAgentLogoSVG, &requests)
	model, _ := newTestWindow(t)
	model.registry.agents.Set([]daemonlink.ACPAgent{{
		ID:   "kilo",
		Icon: server.URL + "/kilo.svg",
	}})

	if logo := model.agentLogo("kilo"); logo.valid() {
		t.Fatal("a demo window must not resolve a remote provider logo")
	}
	time.Sleep(50 * time.Millisecond)
	if got := requests.Load(); got != 0 {
		t.Errorf("icon requests = %d, want 0: a demo window never reaches the network", got)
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

// TestAgentAvatarCoversEveryMessageAuthor proves the window holds one parsed
// AI-girl avatar per model family, that no two families share the same art, and
// that an author no family claims - which is every HoneyComb system message and
// every domain bot - still paints the default one.
func TestAgentAvatarCoversEveryMessageAuthor(t *testing.T) {
	portraits := chatPortraits()
	kinds := assets.ListMascotKinds()
	if len(portraits) != len(kinds) {
		t.Fatalf("cached %d avatars, want %d", len(portraits), len(kinds))
	}
	seen := make(map[string]assets.MascotKind, len(kinds))
	for _, kind := range kinds {
		portrait, ok := portraits[kind]
		if !ok || !portrait.valid() {
			t.Fatalf("no AI-girl avatar cached for %s", kind)
		}
		if portrait.monochrome {
			t.Errorf("avatar %s is painted as a monochrome icon, want a colour drawing", kind)
		}
		art := string(assets.CompanionSVG(kind))
		if previous, duplicate := seen[art]; duplicate {
			t.Errorf("avatar %s paints the same art as %s", kind, previous)
		}
		seen[art] = kind
		if got := agentAvatarPortrait(kind); got.svg != portrait.svg {
			t.Errorf("agentAvatarPortrait(%s) did not hand back the cached avatar", kind)
		}
	}
	for _, author := range []string{"HoneyComb", "Domain Bot", "openkodo", ""} {
		if got := agentAvatarPortrait(assets.DetectMascot(author)); !got.valid() {
			t.Errorf("author %q paints no avatar", author)
		}
	}
	if got := agentAvatarPortrait(assets.MascotKind("no-such-family")); !got.valid() {
		t.Error("an unknown family paints no avatar")
	}
}

// TestAgentAvatarPaintsTheAIGirlInTheMessageGutter proves the transcript paints
// the circular AI-girl plate beside a message that did not come from the user:
// the corners of the avatar box stay the surface behind it, so the plate is a
// circle, while the face inside it paints the skin, the white headdress and the
// dark eyes of the drawing.
func TestAgentAvatarPaintsTheAIGirlInTheMessageGutter(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	label := ""
	for _, entry := range model.Shell().Stage().Conversation().Entries() {
		if entry.Kind == stage.EntryBotMessage && !entry.Message.FromUser {
			label = conversationEntryLabel(entry)
			break
		}
	}
	if label == "" {
		t.Fatal("the demo transcript holds no message from an agent")
	}
	box := scrollIntoView(t, model, tt, label)
	picture := tt.Image()
	left, top := int(box.X), int(box.Y)
	size := int(conversationAvatar)
	surface := picture.RGBAAt(left+1, top+1)
	for _, corner := range [][2]int{
		{left + 1, top + 1},
		{left + size - 2, top + 1},
		{left + 1, top + size - 2},
		{left + size - 2, top + size - 2},
	} {
		if got := picture.RGBAAt(corner[0], corner[1]); !nearColor(got, surface) {
			t.Errorf("avatar corner %v paints %v, want the surface %v: the plate is not a circle", corner, got, surface)
		}
	}
	colours := map[[3]uint8]bool{}
	skin, eyes, white := 0, 0, 0
	for y := top + 2; y < top+size-2; y++ {
		for x := left + 2; x < left+size-2; x++ {
			c := picture.RGBAAt(x, y)
			colours[[3]uint8{c.R >> 4, c.G >> 4, c.B >> 4}] = true
			switch {
			case c.R > 235 && c.G > 195 && c.G < 245 && c.B > 175 && c.B < 230:
				skin++
			case c.R < 80 && c.G < 80 && c.B < 100:
				eyes++
			case c.R > 235 && c.G > 235 && c.B > 240:
				white++
			}
		}
	}
	if len(colours) < 8 {
		t.Errorf("the avatar paints %d colours, want a flat colour drawing", len(colours))
	}
	if skin == 0 {
		t.Error("the avatar paints no skin: the AI girl is not drawn")
	}
	if eyes == 0 {
		t.Error("the avatar paints no eyes")
	}
	if white == 0 {
		t.Error("the avatar paints no white headdress")
	}
}
