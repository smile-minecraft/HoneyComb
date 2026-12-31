package studio

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// usageProviderGroup holds one provider's logo, display name, optional tooltip,
// and ordered quota window buckets for the dedicated Usage page.
type usageProviderGroup struct {
	ProviderID  string
	DisplayName string
	LogoID      string
	AccentToken string
	InfoTooltip string
	Buckets     []protocol.QuotaBucket
}

// isMonthlySubscriptionKind reports whether a provider or subscription kind is
// billed on a monthly cycle and should always include a monthly quota window.
func isMonthlySubscriptionKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "opencode", "opencodego", "commandcode", "openkodo", "claude", "anthropic", "copilot", "workbee", "cursor", "cursor-agent", "gemini":
		return true
	default:
		return false
	}
}

// canonicalUsageProvider normalises a raw provider or subscription kind into a
// display identity (id, displayName, logoID, accentToken).
func canonicalUsageProvider(raw, displayOverride string) (id, name, logo, accent string) {
	key := strings.ToLower(strings.TrimSpace(raw))
	switch key {
	case "claude", "anthropic", "claude-code", "claude-agent":
		id, name, logo = "claude", "Claude", "claude"
	case "opencode", "opencodego", "opencode-go":
		id, name, logo = "opencode", "OpenCode", "opencode"
	case "openai", "codex", "chatgpt":
		id, name, logo = "openai", "OpenAI", "codex"
	case "antigravity":
		id, name, logo = "antigravity", "Antigravity", "antigravity"
	case "gemini", "google":
		id, name, logo = "gemini", "Gemini", "gemini"
	case "workbee", "magpie":
		id, name, logo = "workbee", "WorkBee", "workbee"
	case "commandcode", "command-code":
		id, name, logo = "commandcode", "Command Code", "opencode"
	case "openkodo":
		id, name, logo = "openkodo", "OpenKodo", "opencode"
	case "deepseek":
		id, name, logo = "deepseek", "DeepSeek", ""
	case "qwen":
		id, name, logo = "qwen", "Qwen", "qwen"
	case "kimi", "moonshot":
		id, name, logo = "kimi", "Kimi", "kimi"
	case "copilot":
		id, name, logo = "copilot", "GitHub Copilot", ""
	default:
		if key == "" {
			key = "provider"
		}
		id = key
		name = strings.ToUpper(key[:1]) + key[1:]
		logo = inferAgentLogoID(key)

	}
	accent = protocol.ProviderColorToken(raw)
	if ov := strings.TrimSpace(displayOverride); ov != "" {
		name = ov
	}
	return id, name, logo, accent
}

// nextMonthlyReset computes the next calendar month boundary and elapsed ratio
// of the current month in [0, 100] for monthly subscription windows.
func nextMonthlyReset(now time.Time) (time.Time, float64) {
	if now.IsZero() {
		now = time.Now()
	}
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	total := end.Sub(start).Seconds()
	elapsed := utc.Sub(start).Seconds()
	pace := 0.0
	if total > 0 && elapsed > 0 {
		pace = math.Min(100, math.Max(0, elapsed/total*100))
	}
	return end, pace
}

// buildUsageProviderGroups aggregates quota buckets by provider and ensures
// every active monthly subscription plan displays a Monthly window.
func buildUsageProviderGroups(snap protocol.UsageAndContextSnapshot, hasSnap bool, plans []daemonlink.SubscriptionPlan, now time.Time, t func(string) string) []usageProviderGroup {
	byID := map[string]*usageProviderGroup{}
	var order []string
	ensureGroup := func(rawProvider, displayOverride, tooltip string) *usageProviderGroup {
		id, name, logo, accent := canonicalUsageProvider(rawProvider, displayOverride)
		g, ok := byID[id]
		if !ok {
			g = &usageProviderGroup{
				ProviderID:  id,
				DisplayName: name,
				LogoID:      logo,
				AccentToken: accent,
				InfoTooltip: strings.TrimSpace(tooltip),
			}
			byID[id] = g
			order = append(order, id)
		} else {
			if g.InfoTooltip == "" && strings.TrimSpace(tooltip) != "" {
				g.InfoTooltip = strings.TrimSpace(tooltip)
			}
			if strings.TrimSpace(displayOverride) != "" {
				g.DisplayName = strings.TrimSpace(displayOverride)
			}
		}
		return g
	}

	if hasSnap {
		for _, bucket := range snap.Quotas {
			g := ensureGroup(bucket.Provider, bucket.ProviderDisplay, bucket.InfoTooltip)
			g.Buckets = append(g.Buckets, bucket)
		}
	}

	// Ensure every enabled monthly subscription plan has a Monthly window card.
	resetEnd, monthPace := nextMonthlyReset(now)
	for _, plan := range plans {
		if !plan.Enabled {
			continue
		}
		isSub := strings.EqualFold(plan.AuthType, daemonlink.AuthTypeSubscription) || isMonthlySubscriptionKind(plan.Kind)
		if !isSub {
			continue
		}
		tooltip := t("Monthly subscription quota resets at the start of each billing cycle.")
		g := ensureGroup(plan.Kind, plan.Name, tooltip)
		hasMonthly := false
		for _, b := range g.Buckets {
			if b.Window == protocol.QuotaWindowMonthly {
				hasMonthly = true
				break
			}
		}
		if !hasMonthly {
			resetCopy := resetEnd
			g.Buckets = append(g.Buckets, protocol.QuotaBucket{
				Provider:          g.ProviderID,
				ProviderDisplay:   g.DisplayName,
				Label:             "Monthly",
				Window:            protocol.QuotaWindowMonthly,
				BillingCycle:      "monthly",
				InfoTooltip:       tooltip,
				Used:              0,
				Limit:             100,
				Percent:           0,
				ResetAt:           &resetCopy,
				PaceMarkerPercent: monthPace,
			})
		}
	}

	// Also guarantee any group whose buckets declare a monthly billing cycle
	// carries a monthly window if none was emitted yet.
	for _, id := range order {
		g := byID[id]
		wantsMonthly := false
		hasMonthly := false
		for _, b := range g.Buckets {
			if b.Window == protocol.QuotaWindowMonthly {
				hasMonthly = true
			}
			if strings.EqualFold(b.BillingCycle, "monthly") {
				wantsMonthly = true
			}
		}
		if wantsMonthly && !hasMonthly {
			resetCopy := resetEnd
			g.Buckets = append(g.Buckets, protocol.QuotaBucket{
				Provider:          g.ProviderID,
				ProviderDisplay:   g.DisplayName,
				Label:             "Monthly",
				Window:            protocol.QuotaWindowMonthly,
				BillingCycle:      "monthly",
				Used:              0,
				Limit:             100,
				Percent:           0,
				ResetAt:           &resetCopy,
				PaceMarkerPercent: monthPace,
			})
		}
	}

	// Order windows consistently inside each provider group: 5h -> daily -> weekly -> monthly -> task.
	windowRank := func(w protocol.QuotaWindow) int {
		switch w {
		case protocol.QuotaWindowFiveHour:
			return 0
		case protocol.QuotaWindowDaily:
			return 1
		case protocol.QuotaWindowWeekly:
			return 2
		case protocol.QuotaWindowMonthly:
			return 3
		default:
			return 4
		}
	}

	groups := make([]usageProviderGroup, 0, len(order))
	for _, id := range order {
		g := byID[id]
		sort.SliceStable(g.Buckets, func(i, j int) bool {
			return windowRank(g.Buckets[i].Window) < windowRank(g.Buckets[j].Window)
		})
		groups = append(groups, *g)
	}
	return groups
}

// openUsagePage opens the centered T3 Code-style Usage modal dialog.
func (m *Model) openUsagePage() {
	if !m.usagePageOpen.Peek() {
		m.usagePageOpen.Set(true)
		m.refresh()
	}
}

// closeUsagePage closes the Usage modal dialog.
func (m *Model) closeUsagePage() {
	if m.usagePageOpen.Peek() {
		m.usagePageOpen.Set(false)
		m.refresh()
	}
}

// usageModalView renders the centered T3 Code-style Usage modal above a dimmed
// backdrop, giving quota bars wide horizontal runway free of sidebar/deck squeeze.
func (m *Model) usageModalView() {
	ui.Show(m.usagePageOpen.Get, func() {
		ui.Box().Style(
			s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			asButton(ui.Box()).TabStop(false).FocusRing(false).Label("Close usage backdrop").Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
				s.Background(func() s.Color {
					pal := m.pal.Get()
					if pal.Dark {
						return pal.Rail.Alpha(0.66)
					}
					return pal.Text.Alpha(0.22)
				}),
			).OnClick(m.closeUsagePage)

			m.floatingPanel(m.closeUsagePage).Label("Usage modal").Style(
				s.Width(940), s.MaxWidth(s.Percent(92)), s.Height(740), s.MaxHeight(s.Percent(90)),
				s.Overflow(s.Clip), s.Radius(14),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				m.panelShadow(),
				jellyPanelEnter(),
			).Children(func() {
				ui.Column().Style(fillBox).Children(func() {
					// Modal header bar matching T3 Code's Usage modal top bar.
					ui.Row().Style(
						s.Width(s.Fill), s.Height(52), s.NoShrink(true), s.Padding(0, 16, 0, 22), s.Gap(10),
						s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok("borderHairline")),
					).Children(func() {
						m.iconView("usage", 18, "accentHoney")
						ui.Text(m.tDyn("Usage")).Style(
							m.uiText(15, s.FontWeight(s.Semibold), s.SingleLine(true)),
							s.TextColor(m.tok("textPrimary")),
						)
						ui.Spacer()
						m.iconButton("close", "Close usage", never, m.closeUsagePage)
					})

					ui.ScrollView().Label("Usage page").Style(
						s.Grow(1), s.Basis(0), s.MinHeight(0), s.Width(s.Fill),
					).Children(func() {
						ui.Dynamic(func() {
							shell := m.read()
							m.pal.Get()
							snap, hasSnap := shell.Usage().Snapshot()
							groups := buildUsageProviderGroups(snap, hasSnap, m.registry.plans.Get(), m.now(), m.t)

							ui.Column().Style(
								s.Width(s.Fill), s.Padding(22, 26, 28, 26), s.Gap(24),
							).Children(func() {
								if len(groups) == 0 {
									m.usageEmptyView()
									return
								}

								for _, group := range groups {
									m.usageProviderSection(group)
								}
							})
						})
					})
				})
			})
		})
	})
}

// usageEmptyView renders a restrained empty state when no usage data has been
// reported yet.
func (m *Model) usageEmptyView() {
	ui.Column().Label("Usage empty state").Style(
		s.Width(s.Fill), s.Padding(28, 24), s.Gap(8), s.Radius(cornerPanel),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.jellySoftBorder()),
		m.jellyCardShadow(),
	).Children(func() {
		ui.Text(m.t("No usage data yet")).Style(
			m.uiText(15, s.FontWeight(s.Semibold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")),
		)
		ui.Text(m.t("Usage windows appear once a session or subscription reports quota.")).Style(
			m.uiText(13, s.SingleLine(false)), s.TextColor(m.tok("textSecondary")),
		)
	})
}

// usageProviderSection renders one provider header (logo + name + optional
// tooltip icon) followed by its stacked quota window cards.
func (m *Model) usageProviderSection(group usageProviderGroup) {
	ui.Column().Label("Usage provider "+group.DisplayName).Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if group.LogoID != "" && m.agentLogo(group.LogoID).valid() {
				m.agentLogoView(group.LogoID, 18, group.AccentToken)
			} else {
				m.iconView("usage", 18, group.AccentToken)
			}
			ui.Text(group.DisplayName).Style(
				m.uiText(15, s.FontWeight(s.Semibold), s.SingleLine(true)), s.TextColor(m.tok("textPrimary")),
			)
			if group.InfoTooltip != "" {
				ui.Row().Label(group.DisplayName+" quota details").Tooltip(group.InfoTooltip).Style(
					s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					m.iconView("info", 14, "textMuted")
				})
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			for _, bucket := range group.Buckets {
				m.usageQuotaCard(group, bucket)
			}
		})
	})
}

// usageQuotaCard renders one T3 Code-style horizontal quota card inside the
// wide Usage modal: left 188px metric block + wide hatched quota bar with
// internal translucent countdown pill.
func (m *Model) usageQuotaCard(group usageProviderGroup, bucket protocol.QuotaBucket) {
	usedPct := bucket.Percent
	if usedPct == 0 && bucket.Limit > 0 && bucket.Used > 0 {
		usedPct = bucket.Used / bucket.Limit * 100
	}
	usedPct = clampFloat(usedPct, 0, 100)
	remainingPct := clampFloat(100-usedPct, 0, 100)
	windowTitle := m.usageWindowTitle(bucket)
	resetText, isNow := m.usageResetBadge(bucket.ResetAt)
	paceState := usagePaceState(usedPct, bucket.PaceMarkerPercent)

	ui.Row().Label("Quota "+group.DisplayName+" "+windowTitle).Style(
		s.Width(s.Fill), s.Padding(16, 18), s.Gap(18), s.Wrap(true), s.Radius(cornerPanel), s.Align(s.Center),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		// Left fixed-width metric block (188px keeps long labels to 2 balanced lines).
		ui.Column().Style(s.Width(188), s.MaxWidth(s.Percent(100)), s.Gap(4)).Children(func() {
			ui.Text(windowTitle).Style(
				m.uiText(13, s.FontWeight(s.Medium), s.SingleLine(false)),
				s.TextColor(m.tok("textSecondary")),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(fmt.Sprintf("%.0f%%", math.Round(remainingPct))).Style(
					m.uiText(24, s.FontWeight(s.Bold), s.SingleLine(true)), s.FontFeatures("tnum"),
					s.TextColor(m.tok("textPrimary")),
				)
				ui.Text(m.t("left")).Style(
					m.uiText(13, s.SingleLine(true)),
					s.TextColor(m.tok("textMuted")),
				)
				if bucket.PaceMarkerPercent > 0 {
					m.usagePaceGlyph(paceState)
				}
			})
		})

		// Wide horizontal progress bar with diagonal hatching, pace line, and internal reset pill.
		m.usageQuotaBar(group.AccentToken, remainingPct, bucket.PaceMarkerPercent, resetText, isNow)
	})
}

// usageWindowTitle returns the human-readable window title, translating standard
// window labels while preserving custom provider labels like "Go monthly".
func (m *Model) usageWindowTitle(bucket protocol.QuotaBucket) string {
	label := strings.TrimSpace(bucket.Label)
	switch strings.ToLower(label) {
	case "", "5h", "5h window", "session":
		if bucket.Window == protocol.QuotaWindowFiveHour {
			return m.t("Session")
		}
	case "daily":
		return m.t("Daily")
	case "weekly":
		return m.t("Weekly")
	case "monthly":
		return m.t("Monthly")
	case "task":
		return m.t("Task budget")
	}
	if label != "" {
		return m.t(label)
	}
	switch bucket.Window {
	case protocol.QuotaWindowFiveHour:
		return m.t("Session")
	case protocol.QuotaWindowDaily:
		return m.t("Daily")
	case protocol.QuotaWindowWeekly:
		return m.t("Weekly")
	case protocol.QuotaWindowMonthly:
		return m.t("Monthly")
	default:
		return m.t("Task budget")
	}
}

// usageResetBadge formats a reset timestamp into T3 Code's compact countdown
// label ("resets now", "5d 13h", "4h 58m", "19d 7h").
func (m *Model) usageResetBadge(resetAt *time.Time) (string, bool) {
	if resetAt == nil || resetAt.IsZero() {
		return m.t("resets now"), true
	}
	remaining := resetAt.Sub(m.now())
	if remaining <= time.Minute {
		return m.t("resets now"), true
	}
	days := int(remaining / (24 * time.Hour))
	hours := int((remaining % (24 * time.Hour)) / time.Hour)
	mins := int((remaining % time.Hour) / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours), false
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins), false
	default:
		return fmt.Sprintf("%dm", max(1, mins)), false
	}
}

type paceKind int

const (
	paceSteady paceKind = iota
	paceUnder           // using slower than elapsed window (healthy)
	paceOver            // burning faster than elapsed window (watch out)
)

func usagePaceState(usedPct, pacePct float64) paceKind {
	if pacePct <= 0 {
		return paceSteady
	}
	diff := usedPct - pacePct
	switch {
	case diff >= 12:
		return paceOver
	case diff <= -12:
		return paceUnder
	default:
		return paceSteady
	}
}

// usagePaceGlyph paints a tiny 14x14 monochrome straight-line pace indicator
// matching T3 Code's trend / gauge marks beside "left".
func (m *Model) usagePaceGlyph(kind paceKind) {
	ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		col := m.pal.Peek().Muted
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		switch kind {
		case paceUnder:
			// Gentle downward-right trend line (below expected burn rate).
			p.StrokePolyline([][2]float32{
				{r.X + 2, cy - 2},
				{cx, cy + 1},
				{cx + 2, cy - 1},
				{r.X + r.W - 2, cy + 3},
			}, 1.3, col)
		case paceOver:
			// Upward-right trend line (ahead of expected burn rate).
			p.StrokePolyline([][2]float32{
				{r.X + 2, cy + 3},
				{cx, cy},
				{cx + 2, cy + 1},
				{r.X + r.W - 2, cy - 3},
			}, 1.3, col)
		default:
			// Minimal semicircle pace dial with center tick.
			var arc ui.Path
			arc.MoveTo(r.X+2.5, cy+2.5)
			arc.QuadTo(cx, r.Y+1.5, r.X+r.W-2.5, cy+2.5)
			p.StrokePath(&arc, 1.3, col)
			p.Line(cx, cy+2, cx+2.5, cy-1.5, 1.3, col)
		}
	})
}

// usageBarHeight and usageBarRadius keep every quota and context bar on the
// Usage page at one chunky height, so both cards read as one family.
const (
	usageBarHeight = float32(44)
	usageBarRadius = float32(8)
)

// paintHatchedTrack fills the unfilled track and lays 45-degree diagonal
// hatching over it, clipped to the rounded corners.
func paintHatchedTrack(p *ui.Painter, r ui.Rect, radius float32, pal *Palette) {
	p.Fill(r, pal.TrackBg, radius)
	hatchCol := pal.Hairline.Alpha(0.72)
	if !pal.Dark {
		hatchCol = pal.Border.Alpha(0.38)
	}
	p.Clip(r, radius, func() {
		const step = float32(9)
		for x := r.X - r.H; x < r.X+r.W+r.H; x += step {
			p.Line(x, r.Y+r.H, x+r.H, r.Y, 1.15, hatchCol)
		}
	})
}

// paintUsageMarker draws one high-contrast vertical marker: a dark guard slot
// keeps the 2px line crisp over the hatching and over the fill alike.
func paintUsageMarker(p *ui.Painter, r ui.Rect, x float32, color s.Color, pal *Palette) {
	guard := pal.Canvas.Alpha(0.58)
	if !pal.Dark {
		guard = pal.Canvas.Alpha(0.72)
	}
	p.Fill(ui.Rect{X: x - 2, Y: r.Y + 2, W: 4, H: r.H - 4}, guard, 2)
	p.Fill(ui.Rect{X: x - 1, Y: r.Y + 3, W: 2, H: r.H - 6}, color, 1)
}

// usagePillInset keeps breathing room between a bar edge and its internal reset pill.
const usagePillInset = float32(8)

func usagePillSlots(r ui.Rect, pillW float32) (left, right float32) {
	return r.X + usagePillInset, r.X + r.W - pillW - usagePillInset
}

func usagePillClearance(x, pillX, pillW float32) float32 {
	if x <= pillX {
		return pillX - x
	}
	if x >= pillX+pillW {
		return x - (pillX + pillW)
	}
	return 0
}

func usagePillX(r ui.Rect, pillW, remainingPct, paceX float32) float32 {
	left, right := usagePillSlots(r, pillW)
	if right <= left {
		return left
	}
	remW := r.W * float32(clampFloat(float64(remainingPct), 0, 100)/100)
	cutLeft := remW > usagePillInset && remW < pillW+24
	paceNearLeft := paceX > 0 && paceX < left+pillW+20
	paceNearRight := paceX > 0 && paceX > right-20
	switch {
	case !cutLeft && !paceNearLeft:
		return left
	case !paceNearRight:
		return right
	case usagePillClearance(paceX, left, pillW) >= usagePillClearance(paceX, right, pillW):
		return left
	default:
		return right
	}
}

// usageQuotaBar draws one wide rounded progress bar with a hatched track,
// remaining quota fill, a corner-safe vertical pace marker, and a T3 Code-style
// translucent reset pill that slides clear of the fill seam and pace marker.
func (m *Model) usageQuotaBar(accentToken string, remainingPct, paceMarkerPct float64, resetText string, resetsNow bool) {
	ui.Box().Label("Quota bar").Style(s.Grow(1), s.Basis(240), s.MinWidth(0), s.Height(usageBarHeight), s.Radius(usageBarRadius)).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()

		// 1. Hatched track base.
		paintHatchedTrack(p, r, usageBarRadius, pal)

		// 2. Remaining quota bar on the left, softly blended with the provider accent.
		remW := r.W * float32(clampFloat(remainingPct, 0, 100)/100)
		if remW > 0 {
			p.Clip(r, usageBarRadius, func() {
				fillCol := blendTint(pal.Surface, pal.Token(accentToken), pal.Dark)
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: remW, H: r.H}, fillCol, usageBarRadius)
			})
		}

		// Subtle 1px outer frame for crisp bar boundaries.
		p.Border(r, pal.Hairline, 1, usageBarRadius)

		// 3. Vertical pace marker kept safely inside the 8px rounded corner curve.
		paceX := float32(0)
		if paceMarkerPct > 0 {
			expectedRem := clampFloat(100-paceMarkerPct, 0, 100)
			paceX = r.X + r.W*float32(expectedRem/100)
			const cornerGuard = float32(6)
			if r.W > cornerGuard*2 {
				if paceX < r.X+cornerGuard {
					paceX = r.X + cornerGuard
				}
				if paceX > r.X+r.W-cornerGuard {
					paceX = r.X + r.W - cornerGuard
				}
			}
			paintUsageMarker(p, r, paceX, pal.Text.Alpha(0.92), pal)
		}

		// 4. Internal T3 Code countdown pill on whichever side clears the fill seam & marker.
		if resetText == "" {
			return
		}
		layout := p.ShapeText(resetText, m.uiConstText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.FontFeatures("tnum")), r.W)
		iconSpace := float32(0)
		var reloadSVG *ui.SVG
		if !resetsNow {
			reloadSVG = iconSVG("reload")
			if reloadSVG != nil {
				iconSpace = 15
			}
		}
		pillW := layout.Width + iconSpace + 16
		if r.W <= pillW+16 {
			return
		}
		pillH := float32(24)
		pillRect := ui.Rect{
			X: usagePillX(r, pillW, float32(clampFloat(remainingPct, 0, 100)), paceX),
			Y: r.Y + (r.H-pillH)/2,
			W: pillW,
			H: pillH,
		}
		pillBg := pal.Canvas.Alpha(0.78)
		if !pal.Dark {
			pillBg = pal.Elevated.Alpha(0.92)
		}
		p.Fill(pillRect, pillBg, 6)
		textX := pillRect.X + 8
		if reloadSVG != nil {
			iconRect := ui.Rect{X: textX, Y: pillRect.Y + (pillH-12)/2, W: 12, H: 12}
			p.Image(reloadSVG, iconRect, ui.Contain)
			textX += iconSpace
		}
		p.Text(layout, textX, pillRect.Y+(pillH-layout.Height)/2, pal.Text)
	})
}

func blendTint(surface, accent s.Color, dark bool) s.Color {
	alpha := float32(0.45)
	if !dark {
		alpha = 0.32
	}
	return accent.Alpha(alpha).Over(surface)
}

func clampFloat(v, low, high float64) float64 {
	if math.IsNaN(v) || v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
