package studio

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
)

// Bounds of one provider logo fetched from the official ACP Registry: a logo
// is decoration, so a hostile or broken answer must neither exhaust memory nor
// hold the window.
const (
	// maxAgentLogoBytes is the largest icon the window accepts.
	maxAgentLogoBytes = 64 << 10
	// agentLogoFetchTimeout bounds one icon download.
	agentLogoFetchTimeout = 5 * time.Second
)

// agentLogo is one resolved provider logo together with how it has to be
// painted. The zero value reports a logo the window has none of.
type agentLogo struct {
	svg *ui.SVG
	// monochrome reports that the SVG paints with currentColor only, so the
	// theme colour applies. A full colour drawing keeps its own palette.
	monochrome bool
}

// valid reports whether the logo holds a parsed SVG.
func (l agentLogo) valid() bool { return l.svg != nil }

// agentLogoCache holds the bundled logos keyed by their canonical agent ID. The
// zero logo caches a negative lookup for unknown custom agents.
var agentLogoCache sync.Map

// remoteAgentLogos caches the outcome of one icon URL: the parsed logo, or the
// zero logo when the answer was refused. Both outcomes are cached so a broken
// provider is not fetched again for every frame.
var remoteAgentLogos sync.Map

// remoteAgentLogoFetches holds the icon URLs whose download is under way, so
// the same URL is never requested twice at a time.
var remoteAgentLogoFetches sync.Map

// isMonochromeSVG reports whether an SVG paints with currentColor only. Such a
// logo follows the theme colour; anything else keeps the colours it carries.
func isMonochromeSVG(data []byte) bool {
	text := string(data)
	if !strings.Contains(text, "currentColor") {
		return false
	}
	return !strings.Contains(text, `fill="#`) && !strings.Contains(text, `stroke="#`)
}

// parseAgentLogo validates one provider logo and reports how it has to be
// painted. A logo that carries emoji, that does not parse or that needs SVG
// features the renderer does not implement is refused.
func parseAgentLogo(data []byte) agentLogo {
	if len(data) == 0 {
		return agentLogo{}
	}
	if err := assets.ValidateZeroEmojiIn("agent logo", data); err != nil {
		return agentLogo{}
	}
	parsed, err := ui.ParseSVG(data)
	if err != nil {
		return agentLogo{}
	}
	if len(parsed.Unsupported()) > 0 {
		return agentLogo{}
	}
	return agentLogo{svg: parsed, monochrome: isMonochromeSVG(data)}
}

// agentLogoURL reports the URL the window may fetch a provider logo from. The
// official ACP Registry serves its icons over https; a loopback address is
// accepted as well, so a test can serve one without reaching the network.
func agentLogoURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	switch parsed.Scheme {
	case "https":
		return parsed.String(), true
	case "http":
		switch parsed.Hostname() {
		case "127.0.0.1", "::1", "localhost":
			return parsed.String(), true
		}
	}
	return "", false
}

// fetchAgentLogo downloads and validates one provider logo. Every failure is
// reported as the zero logo, so a refused answer only costs the fallback icon.
func fetchAgentLogo(client *http.Client, iconURL string) agentLogo {
	ctx, cancel := context.WithTimeout(context.Background(), agentLogoFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iconURL, nil)
	if err != nil {
		return agentLogo{}
	}
	req.Header.Set("Accept", "image/svg+xml")
	resp, err := client.Do(req)
	if err != nil {
		return agentLogo{}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAgentLogoBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return agentLogo{}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAgentLogoBytes+1))
	if err != nil || len(data) > maxAgentLogoBytes {
		return agentLogo{}
	}
	return parseAgentLogo(data)
}

// agentDisplayNameAliases maps human-readable agent display names onto their
// canonical logo IDs.
var agentDisplayNameAliases = map[string]string{
	"claude code":  "claude",
	"claude agent": "claude",
	"openai codex": "codex",
	"cursor agent": "cursor-agent",
	"gemini cli":   "gemini",
	"kimi code":    "kimi",
	"qwen code":    "qwen",
	"oh-my-pi":     "omp",
	"oh my pi":     "omp",
	"workbee":      "workbee",
	"worker bee":   "workbee",
	"reviewer bee": "workbee",
	"halted bee":   "workbee",
}

// bundledAgentLogo resolves an agent ID (or known alias) to the logo embedded
// with the window, which is the provider logo of the official ACP Registry, or
// the WorkBee character. Unknown IDs, and the providers the official registry
// does not publish, resolve to the zero logo.
func bundledAgentLogo(agentID string) agentLogo {
	canonical := assets.CanonicalAgentLogoID(agentID)
	if canonical == "" {
		return agentLogo{}
	}
	if cached, ok := agentLogoCache.Load(canonical); ok {
		logo, _ := cached.(agentLogo)
		return logo
	}
	var logo agentLogo
	if data, ok := app.ResolveAgentLogoSVG(canonical); ok {
		if parsed, err := ui.ParseSVG(data); err == nil {
			logo = agentLogo{svg: parsed, monochrome: isMonochromeSVG(data)}
		}
	}
	agentLogoCache.Store(canonical, logo)
	return logo
}

// agentLogoSVG resolves an agent ID (or known alias) to its bundled vector SVG,
// returning nil when no bundled logo matches.
func agentLogoSVG(agentID string) *ui.SVG {
	return bundledAgentLogo(agentID).svg
}

// agentLogo resolves the provider logo of one agent for this window: the logo
// embedded with the window first, else the icon the official ACP Registry
// publishes for an agent the window has not embedded yet. The zero logo comes
// back while that icon is still on its way, so the caller draws the fallback.
func (m *Model) agentLogo(agentID string) agentLogo {
	if logo := bundledAgentLogo(agentID); logo.valid() {
		return logo
	}
	canonical := assets.CanonicalAgentLogoID(agentID)
	if canonical == "" {
		return agentLogo{}
	}
	return m.remoteAgentLogo(m.agentIconURL(canonical))
}

// agentIconURL reports the provider logo URL the daemon published for an agent
// of the official ACP Registry, or the empty string when it published none.
func (m *Model) agentIconURL(agentID string) string {
	for _, agent := range m.registry.agents.Get() {
		if assets.CanonicalAgentLogoID(agent.ID) != agentID {
			continue
		}
		return strings.TrimSpace(agent.Icon)
	}
	return ""
}

// agentLogosFetchable reports whether the window may download a provider logo.
// Only a window talking to a daemon, or a test that injected its own client,
// downloads one: a demo window never reaches the network.
func (m *Model) agentLogosFetchable() bool {
	return m.logoClient != nil || m.mode == ModeLive
}

// agentLogoClient returns the client the window downloads provider logos with.
func (m *Model) agentLogoClient() *http.Client {
	if m.logoClient != nil {
		return m.logoClient
	}
	return &http.Client{Timeout: agentLogoFetchTimeout}
}

// remoteAgentLogo returns the cached logo of one icon URL, starting its
// download the first time the URL is asked for. It reports the zero logo while
// the answer is unknown, and for every URL the window may not fetch.
func (m *Model) remoteAgentLogo(iconURL string) agentLogo {
	safeURL, ok := agentLogoURL(iconURL)
	if !ok {
		return agentLogo{}
	}
	if cached, hit := remoteAgentLogos.Load(safeURL); hit {
		logo, _ := cached.(agentLogo)
		return logo
	}
	if !m.agentLogosFetchable() {
		return agentLogo{}
	}
	m.startAgentLogoFetch(safeURL)
	return agentLogo{}
}

// startAgentLogoFetch downloads one provider logo off the frame loop. The same
// URL is never requested twice at a time, and a logo that arrived repaints the
// window so it replaces the fallback icon.
func (m *Model) startAgentLogoFetch(iconURL string) {
	if _, busy := remoteAgentLogoFetches.LoadOrStore(iconURL, struct{}{}); busy {
		return
	}
	client := m.agentLogoClient()
	m.async(func() func() {
		logo := fetchAgentLogo(client, iconURL)
		remoteAgentLogoFetches.Delete(iconURL)
		remoteAgentLogos.Store(iconURL, logo)
		if !logo.valid() {
			return nil
		}
		return m.refresh
	})
}

// inferAgentLogoID inspects candidate strings (such as an agent ID, display
// name, author label, or model identifier like "group/workbee") and returns the
// first matching canonical agent logo ID, or "" if none matches.
func inferAgentLogoID(candidates ...string) string {
	for _, raw := range candidates {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if agentLogoSVG(trimmed) != nil {
			return assets.CanonicalAgentLogoID(trimmed)
		}
		lower := strings.ToLower(trimmed)
		if id, ok := agentDisplayNameAliases[lower]; ok && agentLogoSVG(id) != nil {
			return id
		}
		// Inspect delimited tokens (for example "group/workbee" or "Claude Code (review)")
		// without matching arbitrary substrings inside unrelated words.
		tokens := strings.FieldsFunc(lower, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
		})
		for _, tok := range tokens {
			if agentLogoSVG(tok) != nil {
				return assets.CanonicalAgentLogoID(tok)
			}
		}
	}
	return ""
}

// agentLogoView renders the provider logo for agentID, safely falling back to
// the generic bot icon while the window has none. A monochrome logo takes the
// requested palette token colour; a full colour drawing such as the WorkBee
// character keeps its own palette.
func (m *Model) agentLogoView(agentID string, size float32, colorToken string) {
	logo := m.agentLogo(agentID)
	if !logo.valid() {
		m.iconView("bot", size, colorToken)
		return
	}
	m.agentLogoElement(logo, size, size, colorToken)
}

// agentLogoElement draws one resolved provider logo at the requested size. A
// monochrome logo is an icon that follows colorToken; a full colour drawing is
// an image, so it keeps every colour it was published with.
func (m *Model) agentLogoElement(logo agentLogo, width, height float32, colorToken string) {
	if logo.monochrome {
		ui.Icon(logo.svg).Style(s.Width(width), s.Height(height), s.NoShrink(true), s.TextColor(m.tok(colorToken)))
		return
	}
	ui.Image(logo.svg).Style(s.Width(width), s.Height(height), s.NoShrink(true))
}

// The chat portrait is local: the Q-style companion the hive already shows is
// cut down to one headshot, in the palette of the model family the message came
// from. Provider marks remain in the picker and the sidebar.
//
// Every kind is parsed once and cached, so a transcript entry, a plan card and a
// kanban card paint an avatar the window already holds instead of parsing one
// per frame.
var chatPortraits = sync.OnceValue(func() map[assets.MascotKind]agentLogo {
	out := make(map[assets.MascotKind]agentLogo)
	for _, kind := range assets.ListMascotKinds() {
		out[kind] = parseAgentLogo(assets.CompanionSVG(kind))
	}
	return out
})

// agentAvatarPortrait returns the cached companion headshot of one model family,
// and the default HoneyComb / Grok Bot portrait for a family the window has none
// for.
func agentAvatarPortrait(kind assets.MascotKind) agentLogo {
	portraits := chatPortraits()
	if portrait, ok := portraits[kind]; ok && portrait.valid() {
		return portrait
	}
	return portraits[assets.MascotDefault]
}

func (m *Model) chatKind(author, sessionID string) assets.MascotKind {
	if sessionID != "" && m.mode == ModeLive {
		for _, session := range m.Snapshot().Sessions {
			if session.ID == sessionID {
				return assets.DetectMascot(session.Options["model"], author, session.Agent)
			}
		}
	}
	return assets.DetectMascot(author, m.sessionAgentByID(sessionID))
}

// agentAvatarView paints the chat avatar of one message author: the same
// Q-style companion headshot for an agent, a HoneyComb system message and a
// domain bot, in the palette of the model family the transcript picked.
func (m *Model) agentAvatarView(kind assets.MascotKind) {
	if portrait := agentAvatarPortrait(kind); portrait.valid() {
		m.agentLogoElement(portrait, conversationAvatar, conversationAvatar, "textPrimary")
		return
	}
	m.iconView("bot", conversationAvatar, "textSecondary")
}

// sessionAgentByID returns the agent ID bound to the given session, looking up
// both the sidebar session model and the live daemon snapshot.
func (m *Model) sessionAgentByID(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	for _, session := range m.shell.Sessions() {
		if session.ID == sessionID && strings.TrimSpace(session.Agent) != "" {
			return strings.TrimSpace(session.Agent)
		}
	}
	if m.mode == ModeLive {
		for _, record := range m.Snapshot().Sessions {
			if record.ID == sessionID && strings.TrimSpace(record.Agent) != "" {
				return strings.TrimSpace(record.Agent)
			}
		}
	}
	return ""
}

// activeSessionAgent returns the agent ID for the currently open project
// conversation, or the next agent for an unstarted conversation in live mode.
func (m *Model) activeSessionAgent() string {
	if m.shell.Rail().Mode() == rail.ModeBotDM {
		return ""
	}
	if session, ok := m.selectedSession(); ok {
		if agent := strings.TrimSpace(session.Agent); agent != "" {
			return agent
		}
		return m.sessionAgentByID(session.ID)
	}
	if m.mode == ModeLive {
		return strings.TrimSpace(m.nextAgent().ID)
	}
	return ""
}
