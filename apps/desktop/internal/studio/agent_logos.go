package studio

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// agentLogoCache holds parsed vector logos keyed by their canonical agent ID.
// A stored nil value caches a negative lookup for unknown custom agents.
var agentLogoCache sync.Map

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

// agentLogoSVG resolves an agent ID (or known alias) to its parsed vector SVG,
// returning nil when no bundled logo matches.
func agentLogoSVG(agentID string) *ui.SVG {
	canonical := assets.CanonicalAgentLogoID(agentID)
	if canonical == "" {
		return nil
	}
	if cached, ok := agentLogoCache.Load(canonical); ok {
		svg, _ := cached.(*ui.SVG)
		return svg
	}
	var svg *ui.SVG
	if data, ok := app.ResolveAgentLogoSVG(canonical); ok {
		if parsed, err := ui.ParseSVG(data); err == nil {
			svg = parsed
		}
	}
	agentLogoCache.Store(canonical, svg)
	return svg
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

// agentLogoView renders the vector logo for agentID in the requested palette
// token colour, safely falling back to the generic bot icon for unknown custom
// agents.
func (m *Model) agentLogoView(agentID string, size float32, colorToken string) {
	svg := agentLogoSVG(agentID)
	if svg == nil {
		m.iconView("bot", size, colorToken)
		return
	}
	ui.Icon(svg).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(m.tok(colorToken)))
}

// agentAvatarView renders a conversation message avatar. When the message is
// from an agent/bot (badge != "") and resolves to a known agent logo (from the
// author name or session agent ID), it draws the centered agent vector logo;
// user messages and unrecognized authors keep the crisp initial avatar.
func (m *Model) agentAvatarView(agentID, author string, badge stage.AuthorBadge, avatarToken stage.Token) {
	fill, ink := "bgElevated", "textPrimary"
	var resolvedLogo *ui.SVG
	if badge != "" {
		fill, ink = firstToken(string(avatarToken), string(stage.TokenAvatarBot)), "bgCanvas"
		if matched := inferAgentLogoID(author, agentID); matched != "" {
			resolvedLogo = agentLogoSVG(matched)
		}
	}
	ui.Row().Style(
		s.Width(conversationAvatar), s.Height(conversationAvatar), s.NoShrink(true), s.Radius(conversationAvatar/2),
		s.Align(s.Center), s.Justify(s.Center), s.Background(m.tok(fill)),
	).Children(func() {
		if resolvedLogo != nil {
			ui.Icon(resolvedLogo).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.TextColor(m.tok(ink)))
			return
		}
		ui.Text(genuiInitial(author)).Style(
			m.uiText(14, s.FontWeight(s.Bold), s.SingleLine(true), s.TextColor(m.tok(ink))),
		)
	})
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
