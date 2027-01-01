package mobileui

import (
	"embed"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

//go:embed assets/agents/*.svg
var agentLogoAssets embed.FS

//go:embed assets/workbee-worker.svg
var workBeeWorkerLogoSVG []byte

// agentLogoAliases matches the desktop canonical mapping so mobile and desktop
// resolve every ACP provider ID and display alias to the same vendor mark.
var agentLogoAliases = map[string]string{
	"amp-acp":         "amp",
	"antigravity-acp": "antigravity",
	"claude-acp":      "claude",
	"claude-code":     "claude",
	"claude-agent":    "claude",
	"codex-acp":       "codex",
	"cursor":          "cursor-agent",
	"gemini-cli":      "gemini",
	"kimi-code":       "kimi",
	"pi-acp":          "pi",
	"qwen-code":       "qwen",
	"openai":          "codex",
	"bee":             "workbee",
}

var mobileAgentLogoCache sync.Map

type mobileAgentLogo struct {
	svg        *ui.SVG
	monochrome bool
}

func (l mobileAgentLogo) valid() bool { return l.svg != nil }

func canonicalAgentLogoID(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" {
		return ""
	}
	if mapped, ok := agentLogoAliases[id]; ok {
		return mapped
	}
	return id
}

func isMonochromeAgentSVG(data []byte) bool {
	text := string(data)
	if !strings.Contains(text, "currentColor") {
		return false
	}
	return !strings.Contains(text, `fill="#`) && !strings.Contains(text, `stroke="#`)
}

func bundledMobileAgentLogo(agentID string) mobileAgentLogo {
	canonical := canonicalAgentLogoID(agentID)
	if canonical == "" {
		return mobileAgentLogo{}
	}
	if cached, ok := mobileAgentLogoCache.Load(canonical); ok {
		logo, _ := cached.(mobileAgentLogo)
		return logo
	}
	var data []byte
	var err error
	if canonical == "workbee" {
		data = workBeeWorkerLogoSVG
	} else {
		data, err = agentLogoAssets.ReadFile("assets/agents/" + canonical + ".svg")
	}
	var logo mobileAgentLogo
	if err == nil && len(data) > 0 {
		if parsed, parseErr := ui.ParseSVG(data); parseErr == nil && len(parsed.Unsupported()) == 0 {
			logo = mobileAgentLogo{svg: parsed, monochrome: isMonochromeAgentSVG(data)}
		}
	}
	mobileAgentLogoCache.Store(canonical, logo)
	return logo
}

// inferMobileAgentLogoID resolves an agent logo from an ID or display name,
// inspecting delimited tokens so names like "group/workbee" or "Claude Code"
// still match cleanly.
func inferMobileAgentLogoID(candidates ...string) string {
	for _, raw := range candidates {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if canonical := canonicalAgentLogoID(trimmed); bundledMobileAgentLogo(canonical).valid() {
			return canonical
		}
		lower := strings.ToLower(trimmed)
		tokens := strings.FieldsFunc(lower, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
		})
		for _, tok := range tokens {
			if canonical := canonicalAgentLogoID(tok); bundledMobileAgentLogo(canonical).valid() {
				return canonical
			}
		}
	}
	return ""
}

// agentLogoView renders the ACP vendor mark for agentID, following colorToken
// for monochrome SVGs, preserving full-colour drawings (such as WorkBee), and
// falling back to the generic bot icon when no vendor mark matches.
func (m *Model) agentLogoView(agentID string, size float32, colorToken app.Token) {
	logo := bundledMobileAgentLogo(inferMobileAgentLogoID(agentID))
	if !logo.valid() {
		m.jellyIconView("bot", size)
		return
	}
	if logo.monochrome {
		ui.Icon(logo.svg).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(m.tok(colorToken)))
		return
	}
	ui.Image(logo.svg).Style(s.Width(size), s.Height(size), s.NoShrink(true))
}
