package mobileui

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Labels of the kill switch controls that internal/app does not name.
const (
	KillSwitchCancelLabel  = "Cancel"
	KillSwitchResumeLabel  = "Resume runs"
	KillSwitchArmedPrompt  = "Confirm within 5 seconds, or the switch disarms itself."
	KillSwitchEngagedNotes = "Check each run before resuming. A request does not confirm that every run has stopped."
)

// Copy of the usage meters when the broker reported no capacity yet, and the
// mark of a bucket that passed its limit.
const (
	UsageOfflineNotice     = "Usage may be out of date."
	UsageNoContextCapacity = "Context window not reported yet."
	UsageNoQuotaCapacity   = "Limit unavailable."
	UsageOverLimitLabel    = "Limit reached"
)

// Measures of the usage bars: sleek, hairline-framed 14px bars with 4px
// micro-radius across phone and tablet, and the 10px compact handle at the foot
// of the tablet sidebar.
const (
	usageBarHeightPhone  = 24
	usageBarRadiusPhone  = 5
	usageBarHeightTablet = 30
	usageBarRadiusTablet = 6
	compactBarHeight     = 10
	compactBarRadius     = 4
)

// Measures shared by the hatching, the marks and the inline reset badge.
const (
	usageBarHatchStep   = 8
	usageBarHatchStroke = 1.0
	usageBarMarkGuard   = 4
	usageBarMarkCore    = 2
	usageBarPillIcon    = 11
)

// usageMark is one vertical threshold line inside a usage bar: where it sits
// and the semantic colour that gives it meaning.
type usageMark struct {
	percent float64
	token   app.Token
	opacity float32
}

// alpha is the opacity of the core line of the mark; an unset mark draws solid.
func (u usageMark) alpha() float32 {
	if u.opacity <= 0 {
		return 1
	}
	return u.opacity
}

// x is where the mark crosses a bar of the given bounds.
func (u usageMark) x(r ui.Rect) float32 {
	return r.X + r.W*float32(u.percent)/100
}

// usageView shows provider quota meters in a clean de-containerized
// edge-to-edge layout aligned with desktop Studio. Every provider gets one
// card holding its 5-hour and weekly windows together, so the operator reads
// both limits of a plan at a glance. The kill switch and the accent colour
// live in the settings sheet, not here.
func (m *Model) usageView() {
	ui.Dynamic(func() {
		m.rev.Get()
		usage := m.ctl.Usage()
		if !m.link.Get().Online {
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16, 0, 16)).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Radius(mobileCornerCard), s.Align(s.Center),
					s.Background(m.tok(app.TokenBgSurface)), s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
				).Children(func() {
					m.jellyIconView("warning", 16)
					ui.Text(UsageOfflineNotice).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
				})
			})
		}
		m.sectionLabel("Quotas")
		quotas := usage.Quotas()
		if len(quotas) == 0 {
			m.emptyJellyState("usage", "No quota reported yet.", "When your computer connects, usage appears here.", "", nil)
		}
		for _, group := range groupQuotasByProvider(quotas) {
			m.quotaProviderCard(group)
		}
	})
}

// Keep emergency actions beside the usage data, not in a dedicated empty pane.
// The tablet stage wears the same header as the other workspaces and keeps one
// readable column, so the kill switch never drifts into a right sidebar.
func (m *Model) usageTabletStage() {
	ui.Column().Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(m.tok(app.TokenBgCanvas)),
	).Children(func() {
		m.stageHeader(app.TabUsage, "Usage", nil, nil)
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure), s.Padding(16, 4)).Children(m.usageView)
			})
		})
	})
}

// quotaGroup is the quota buckets of one provider, in the order the broker
// reported them.
type quotaGroup struct {
	provider string
	label    string
	meters   []app.QuotaMeter
}

// groupQuotasByProvider collects the quota buckets of each provider into one
// card, keeping provider order and sorting each provider's windows in canonical
// order (5-hour, daily, weekly, monthly, task).
func groupQuotasByProvider(quotas []app.QuotaMeter) []quotaGroup {
	groups := make([]quotaGroup, 0, len(quotas))
	index := make(map[string]int, len(quotas))
	for _, meter := range quotas {
		key := strings.ToLower(strings.TrimSpace(meter.Provider))
		if i, ok := index[key]; ok {
			groups[i].meters = append(groups[i].meters, meter)
			if groups[i].label == "" && meter.Label != "" {
				groups[i].label = meter.Label
			}
			continue
		}
		index[key] = len(groups)
		groups = append(groups, quotaGroup{provider: meter.Provider, label: meter.Label, meters: []app.QuotaMeter{meter}})
	}
	for i := range groups {
		sort.SliceStable(groups[i].meters, func(a, b int) bool {
			return quotaWindowRank(groups[i].meters[a].Window) < quotaWindowRank(groups[i].meters[b].Window)
		})
	}
	return groups
}

// quotaWindowRank orders quota windows inside one provider card so 5-hour
// appears above daily and weekly.
func quotaWindowRank(window protocol.QuotaWindow) int {
	switch window {
	case protocol.QuotaWindowFiveHour:
		return 0
	case protocol.QuotaWindowDaily:
		return 1
	case protocol.QuotaWindowWeekly:
		return 2
	case protocol.QuotaWindowMonthly:
		return 3
	case protocol.QuotaWindowTask:
		return 4
	default:
		return 5
	}
}

// quotaProviderCard draws one provider as a soft jelly card shared across phone
// and tablet: the plan name and provider at the top, then one row per quota
// window (5-hour, weekly and any other window the broker reported).
func (m *Model) quotaProviderCard(group quotaGroup) {
	title := group.label
	if title == "" {
		title = group.provider
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 10, 16)).Children(func() {
		ui.Column().Label("Quota "+group.provider).Style(
			s.Width(s.Fill), s.Padding(14, 16), s.Gap(12),
			s.Radius(mobileCornerCard),
			s.Background(m.tok(app.TokenBgSurface)),
			s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Box().Style(
					s.Width(10), s.Height(10), s.Radius(5), s.NoShrink(true),
					s.Background(m.tok(providerBrandToken(group.provider))),
				)
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(title).Style(s.SingleLine(true), s.TextColor(m.tok(app.TokenTextPrimary)), s.FontSize(16), s.FontWeight(s.Semibold))
					if !strings.EqualFold(group.provider, title) {
						ui.Text(group.provider).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
					}
				})
			})
			for i, meter := range group.meters {
				if i > 0 {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(m.tok(app.TokenBorderHairline)))
				}
				m.quotaWindowRow(meter)
			}
		})
	})
}

// quotaWindowRow draws one quota window of a provider: the window name, the
// reset badge and tabular percentage, the rounded 14px bar and the detail copy.
func (m *Model) quotaWindowRow(meter app.QuotaMeter) {
	sized := meter.Limit > 0
	badge, resetsNow := m.compactResetBadge(meter.ResetAt)
	label := quotaBarLabel(meter)
	ui.Column().Label("Quota window "+string(meter.Window)).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Text(quotaWindowLabel(meter.Window)).Style(
				s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(13), s.FontWeight(s.Medium),
			)
			if sized {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if badge != "" {
						m.quotaResetChip(badge, !resetsNow)
					}
					pctSize := float32(16)
					if m.isTablet() {
						pctSize = 17
					}
					ui.Text(percentLabel(max(0, 100-meter.Percent))+" left").Style(
						s.FontFeatures("tnum"), s.NoShrink(true),
						s.FontSize(pctSize), s.FontWeight(s.Semibold), s.TextColor(m.tok(quotaInk(meter))),
					)
				})
			}
		})
		if !sized {
			ui.Text(UsageNoQuotaCapacity).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		m.usageBar(label, max(0, 100-meter.Percent), quotaFill(meter), meter.Track, quotaMarks(meter)...)
		detailInk := m.tok(app.TokenTextMuted)
		if meter.OverPace {
			detailInk = m.dangerInk
		}
		ui.Text(quotaDetail(meter)).Style(s.FontFeatures("tnum"), s.LineHeight(1.4), s.FontSize(12.5), s.TextColor(detailInk))
		if meter.Percent >= 100 {
			ui.Text(UsageOverLimitLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenSignalRed)))
		}
	})
}

// quotaWindowLabel names one quota window of a provider.
func quotaWindowLabel(window protocol.QuotaWindow) string {
	switch window {
	case protocol.QuotaWindowFiveHour:
		return "5-hour"
	case protocol.QuotaWindowDaily:
		return "Daily"
	case protocol.QuotaWindowWeekly:
		return "Weekly"
	case protocol.QuotaWindowMonthly:
		return "Monthly"
	case protocol.QuotaWindowTask:
		return "Task"
	default:
		if window == "" {
			return "Quota"
		}
		return string(window)
	}
}

func providerBrandToken(provider string) app.Token {
	return app.Token(protocol.ProviderColorToken(provider))
}

// quotaResetChip renders the compact reset countdown beside the percentage in
// the quota header row, keeping the progress bar itself light and uncluttered.
func (m *Model) quotaResetChip(badge string, showReload bool) {
	ui.Row().Style(
		s.Height(22), s.Padding(0, 8), s.Gap(5), s.Radius(mobileCornerPill), s.Align(s.Center), s.NoShrink(true),
		s.Background(m.tok(app.TokenBgElevated)),
	).Children(func() {
		if showReload {
			m.iconInk(reloadIcon, 12, func() s.Color { return m.pal.Get().Color(app.TokenTextSecondary) })
		}
		ui.Text(badge).Style(
			s.FontSize(11), s.FontFeatures("tnum"), s.FontWeight(s.Medium), s.SingleLine(true), s.NoShrink(true),
			s.TextColor(m.tok(app.TokenTextSecondary)),
		)
	})
}

// quotaBarLabel names the bar of one quota bucket for assistive technology.
func quotaBarLabel(meter app.QuotaMeter) string {
	parts := []string{"Quota bar", meter.Provider}
	if meter.Label != "" {
		parts = append(parts, meter.Label)
	}
	if meter.Window != "" {
		parts = append(parts, string(meter.Window))
	}
	return strings.Join(parts, " ")
}

// quotaFill is the fill token of a quota bar: danger red past the limit, and
// each provider's brand colour for every active usage level so Claude, Codex,
// Gemini and other providers remain visually distinct.
func quotaFill(meter app.QuotaMeter) app.Token {
	if meter.Percent >= 100 {
		return app.TokenSignalRed
	}
	return providerBrandToken(meter.Provider)
}

// quotaMarks is the pace marker of a quota bar, drawn in the primary ink so it
// stays legible over every fill colour.
func quotaMarks(meter app.QuotaMeter) []usageMark {
	if meter.PaceMarkerPercent <= 0 || meter.PaceMarkerPercent >= 100 {
		return nil
	}
	return []usageMark{{percent: 100 - meter.PaceMarkerPercent, token: app.TokenTextPrimary, opacity: 0.92}}
}

// quotaDetail is the quiet line under a quota bar: the raw amounts, the pace
// warning and the reset time the broker reported.
func quotaDetail(meter app.QuotaMeter) string {
	detail := fmt.Sprintf("%s of %s", trimFloat(meter.Used), trimFloat(meter.Limit))
	if meter.OverPace {
		detail += ", ahead of pace"
	}
	if meter.ResetAt != nil {
		detail += ", resets " + meter.ResetAt.UTC().Format("Jan 2 15:04 UTC")
	}
	return detail
}

// quotaInk picks the percent ink of a bucket: danger red past the limit, and
// the provider's brand colour otherwise.
func quotaInk(meter app.QuotaMeter) app.Token {
	if meter.Percent >= 100 {
		return app.TokenSignalRed
	}
	return providerBrandToken(meter.Provider)
}

// track draws a progress track filled to percent, with thin marks at the
// given percentages.
func (m *Model) track(percent float64, fill, track app.Token, marks ...float64) {
	bar := ui.Box().Style(s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(m.tok(track)))
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		width := r.W * float32(min(100, max(0, percent))/100)
		if width > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: width, H: r.H}, pal.Color(fill), r.H/2)
		}
		for _, mark := range marks {
			if mark <= 0 || mark >= 100 {
				continue
			}
			x := r.X + r.W*float32(mark/100)
			p.Line(x, r.Y, x, r.Y+r.H, 1.5, pal.Color(app.TokenTextPrimary).Alpha(.7))
		}
	})
	ui.Effect(func() {
		m.pal.Get()
		bar.Repaint()
	})
}

// isTablet reports whether the window is wide enough for the desktop aligned
// tablet workspace, so a usage bar picks its tablet measure.
func (m *Model) isTablet() bool { return isTabletWidth() }

// usageBar draws one sleek 14px usage bar with 4px micro-radius, subtle 45°
// diagonal hatching on the unfilled track, a 1px hairline border and a crisp
// vertical pace marker.
func (m *Model) usageBar(label string, percent float64, fill, track app.Token, marks ...usageMark) {
	height := float32(usageBarHeightPhone)
	radius := float32(usageBarRadiusPhone)
	if m.isTablet() {
		height = usageBarHeightTablet
		radius = usageBarRadiusTablet
	}
	bar := ui.Box().Label(label).Style(
		s.Width(s.Fill), s.Height(height), s.Radius(radius), s.Background(m.tok(track)),
	)
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		p.Fill(r, pal.Color(track), radius)
		fillW := r.W * barPercent(percent) / 100
		p.Clip(r, radius, func() {
			hatch := usageHatch(pal)
			for x := r.X - r.H; x < r.X+r.W+r.H; x += usageBarHatchStep {
				p.Line(x, r.Y+r.H, x+r.H, r.Y, usageBarHatchStroke, hatch)
			}
			if fillW > 0 {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, blendBarFill(pal, fill), radius)
			}
		})
		p.Border(r, pal.Color(app.TokenBorderHairline), 1, radius)
		for _, mark := range marks {
			if mark.percent <= 0 || mark.percent >= 100 {
				continue
			}
			x := mark.x(r)
			p.Fill(ui.Rect{X: x - usageBarMarkGuard/2, Y: r.Y + 1, W: usageBarMarkGuard, H: r.H - 2}, pal.Color(app.TokenBgCanvas).Alpha(0.62), 1)
			p.Fill(ui.Rect{X: x - usageBarMarkCore/2, Y: r.Y + 1.5, W: usageBarMarkCore, H: r.H - 3}, pal.Color(mark.token).Alpha(mark.alpha()), 1)
		}
	})
	ui.Effect(func() {
		m.pal.Get()
		bar.Repaint()
	})
}

// compactTrack draws the compact usage bar at the foot of the tablet sidebar,
// the 10 px handle of the desktop Studio sidebar: a hatched track with a
// hairline frame.
func (m *Model) compactTrack(percent float64, fill, track app.Token) {
	bar := ui.Box().Label("Sidebar usage track").Style(
		s.Width(s.Fill), s.Height(compactBarHeight), s.Radius(compactBarRadius), s.Background(m.tok(track)),
	)
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		p.Fill(r, pal.Color(track), compactBarRadius)
		width := r.W * barPercent(percent) / 100
		p.Clip(r, compactBarRadius, func() {
			hatch := usageHatch(pal)
			for x := r.X - r.H; x < r.X+r.W+r.H; x += usageBarHatchStep {
				p.Line(x, r.Y+r.H, x+r.H, r.Y, 1, hatch)
			}
			if width > 0 {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: width, H: r.H}, blendBarFill(pal, fill), compactBarRadius)
			}
		})
		p.Border(r, pal.Color(app.TokenBorderHairline), 1, compactBarRadius)
	})
	ui.Effect(func() {
		m.pal.Get()
		bar.Repaint()
	})
}

// usageHatch is the diagonal hatching of a usage track: a quiet hairline on
// dark themes and the default border ink on light ones.
func usageHatch(pal *Palette) s.Color {
	if pal.Dark {
		return pal.Color(app.TokenBorderHairline).Alpha(0.75)
	}
	return pal.Color(app.TokenBorderDefault).Alpha(0.38)
}

// blendBarFill softens the fill of a usage bar over the surface token while
// keeping each provider's brand hue unmistakably vivid on both dark and light
// themes.
func blendBarFill(pal *Palette, fill app.Token) s.Color {
	alpha := float32(0.78)
	if !pal.Dark {
		alpha = 0.84
	}
	return pal.Color(fill).Alpha(alpha).Over(pal.Color(app.TokenBgSurface))
}

// barPercent clamps a percentage into the 0..100 range of a usage bar.
func barPercent(percent float64) float32 {
	if math.IsNaN(percent) || percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return float32(percent)
}

// compactResetBadge renders the countdown of a quota window as the compact
// badge of a usage bar: "6d 21h", "2h 33m", "15m" or "resets now". It reports
// whether the window resets within the next minute, which drops the reload
// glyph of the badge. A bucket without a reset time shows no badge at all.
func (m *Model) compactResetBadge(resetAt *time.Time) (string, bool) {
	if resetAt == nil {
		return "", false
	}
	left := resetAt.Sub(m.nowTime())
	if left < time.Minute {
		return "resets now", true
	}
	minutes := int(left / time.Minute)
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes), false
	}
	hours := minutes / 60
	if hours < 24 {
		if rest := minutes % 60; rest > 0 {
			return fmt.Sprintf("%dh %dm", hours, rest), false
		}
		return fmt.Sprintf("%dh", hours), false
	}
	days := hours / 24
	if rest := hours % 24; rest > 0 {
		return fmt.Sprintf("%dd %dh", days, rest), false
	}
	return fmt.Sprintf("%dd", days), false
}

func (m *Model) killState() app.KillSwitchState {
	m.rev.Get()
	return m.ctl.Usage().KillSwitch().State()
}

// Keep the idle action as a soft jelly card aligned with the quota meters.
// Only an active emergency needs a persistent warning surface above the
// workspace.
func (m *Model) killSwitch(state app.KillSwitchState) {
	if !m.link.Get().Online {
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16)).Children(func() {
			ui.Column().Label("Kill switch card").Style(
				s.Width(s.Fill), s.Padding(14, 16), s.Gap(10), s.NoShrink(true), m.mobileJellySurface(),
			).Children(func() {
				ui.Text("Offline. Run status unknown.").Style(s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(m.dangerInk))
				if state == app.KillSwitchArmed {
					ui.Button("Cancel").Label("Cancel halt").Style(touchTarget()).OnClick(m.cancelKillSwitch)
				}
				if m.opts.Connect != nil && !m.settingsOpen.Get() {
					ui.Button("Reconnect").Style(touchTarget()).OnClick(func() { m.settingsOpen.Set(false); m.OpenPairing() })
				}
			})
		})
		return
	}
	if m.opts.Hooks.OnHalt == nil {
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16)).Children(func() {
			ui.Column().Label("Kill switch card").Style(
				s.Width(s.Fill), s.Padding(14, 16), s.Gap(6), s.NoShrink(true), m.mobileJellySurface(),
			).Children(func() {
				ui.Text("Remote halt unavailable. Stop runs on your computer.").Style(s.FontSize(13.5), s.LineHeight(1.4), s.TextColor(m.tok(app.TokenTextSecondary)))
			})
		})
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16)).Children(func() {
		area := ui.Column().Label("Kill switch card").Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(10), s.NoShrink(true), m.mobileJellySurface())
		if state != app.KillSwitchIdle {
			area.Style(s.Background(m.tint(app.TokenSignalRed, 0.08)), s.BorderColor(m.tint(app.TokenSignalRed, 0.28)))
		}
		area.Children(func() {
			switch state {
			case app.KillSwitchArmed:
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
					ui.Text(KillSwitchArmedPrompt).Style(s.Grow(1), s.MinWidth(0), s.LineHeight(1.4), s.FontSize(13), s.TextColor(m.dangerInk))
					ui.Text(func() string {
						m.rev.Get()
						end, ok := m.ctl.Usage().KillSwitch().ArmedUntil()
						if !ok {
							return ""
						}
						left := max(0, end.Sub(m.nowTime()))
						return fmt.Sprintf("%ds", (left+time.Second-1)/time.Second)
					}).Style(s.FontFeatures("tnum"), s.FontWeight(s.Semibold), s.NoShrink(true), s.TextColor(m.dangerInk))
				})
			case app.KillSwitchEngaged:
				ui.Text(app.KillSwitchLabelEngaged).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(m.dangerInk))
				ui.Text(KillSwitchEngagedNotes).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
			default:
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					m.jellyIconView("stop", 19)
					ui.Text("Stop all active runs on your computer.").Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
				})
			}
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
				switch state {
				case app.KillSwitchIdle:
					ui.Button(app.KillSwitchLabelIdle).Style(append(m.killButtonStyle(),
						s.Background(m.tint(app.TokenSignalRed, .10)), s.TextColor(m.dangerInk),
						s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .22)),
					)...).OnClick(m.armKillSwitch)
				case app.KillSwitchArmed:
					ui.Button(KillSwitchCancelLabel).Label("Cancel halt").Style(m.killButtonStyle()...).OnClick(m.cancelKillSwitch)
					m.killButton(app.KillSwitchLabelArmed, m.confirmKillSwitch)
				case app.KillSwitchEngaged:
					ui.Button(KillSwitchResumeLabel).Disabled(m.opts.Hooks.OnResume == nil).Style(m.killButtonStyle()...).OnClick(m.releaseKillSwitch)
				}
			})
		})
	})
}

// killButtonStyle is the shared measure of the kill switch buttons: a compact
// jelly control of natural width on both phone and tablet, so neither draws a
// full-width red band across the stage.
func (m *Model) killButtonStyle() []s.Attr {
	if isTabletWidth() {
		return []s.Attr{s.Height(34), s.MaxWidth(240), s.Padding(0, 18), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap()}
	}
	return []s.Attr{s.MinHeight(44), s.Padding(0, 18), s.Radius(mobileCornerControl), s.NoShrink(true), mobileJellyTap()}
}

// killButton draws the red kill switch button.
func (m *Model) killButton(label string, onClick func()) {
	ui.Button(label).Style(append(m.killButtonStyle(),
		s.Background(m.tok(app.TokenSignalRed)), s.TextColor(m.onFill(app.TokenSignalRed)),
		s.Dynamic(func() s.Attr {
			danger := m.pal.Get().Color(app.TokenSignalRed)
			return s.Of(s.Hover(s.Background(danger)), s.Pressed(s.Background(danger), s.Opacity(.88)))
		}),
		s.FontWeight(s.Semibold),
	)...).OnClick(onClick)
}

// armKillSwitch arms the switch, dismisses the settings sheet so the
// top-level confirmation banner is immediately visible at a separate tap
// target, and repaints once its window has passed.
func (m *Model) armKillSwitch() {
	if !m.link.Peek().Online || m.opts.Hooks.OnHalt == nil {
		return
	}
	if _, err := m.ctl.Usage().KillSwitch().Request(); err != nil {
		m.notice.Set(err.Error())
		m.bump()
		return
	}
	m.settingsOpen.Set(false)
	m.scheduleKillExpiry()
	m.bump()
}

// confirmKillSwitch engages an armed switch.
func (m *Model) confirmKillSwitch() {
	if !m.link.Peek().Online || m.opts.Hooks.OnHalt == nil {
		return
	}
	m.stopKillExpiry()
	if _, err := m.ctl.Usage().KillSwitch().Confirm(); err != nil {
		if errors.Is(err, app.ErrKillSwitchExpired) {
			m.notice.Set("The halt was not confirmed in time. Tap the switch again.")
		} else {
			m.notice.Set(err.Error())
		}
		m.bump()
		return
	}
	m.bump()
	if m.opts.Hooks.OnHalt != nil {
		m.opts.Hooks.OnHalt()
	}
}

// cancelKillSwitch disarms an armed switch.
func (m *Model) cancelKillSwitch() {
	m.stopKillExpiry()
	if err := m.ctl.Usage().KillSwitch().Cancel(); err != nil {
		m.notice.Set(err.Error())
	}
	m.bump()
}

// releaseKillSwitch clears an engaged switch after the fleet was restarted.
func (m *Model) releaseKillSwitch() {
	if !m.link.Peek().Online || m.opts.Hooks.OnResume == nil {
		return
	}
	if err := m.ctl.Usage().KillSwitch().Release(); err != nil {
		m.notice.Set(err.Error())
		m.bump()
		return
	}
	m.bump()
	m.opts.Hooks.OnResume()
}

// scheduleKillExpiry updates the countdown without extending the confirmation window.
func (m *Model) scheduleKillExpiry() {
	after := m.after
	if after == nil {
		return
	}
	until, ok := m.ctl.Usage().KillSwitch().ArmedUntil()
	if !ok {
		return
	}
	wait := time.Until(until)
	if now := m.now; now != nil {
		wait = until.Sub(now())
	}
	if wait < 0 {
		wait = 0
	}
	m.killMu.Lock()
	defer m.killMu.Unlock()
	if m.killExpiry != nil {
		m.killExpiry()
	}
	m.killExpiry = after(min(wait, time.Second)+time.Millisecond, func() {
		m.bump()
		if wait > time.Second {
			m.scheduleKillExpiry()
		}
	})
}

// stopKillExpiry cancels a pending expiry repaint.
func (m *Model) stopKillExpiry() {
	m.killMu.Lock()
	defer m.killMu.Unlock()
	if m.killExpiry != nil {
		m.killExpiry()
		m.killExpiry = nil
	}
}

// percentLabel renders a percentage without trailing zeros.
func percentLabel(v float64) string { return trimFloat(v) + "%" }

// trimFloat renders a number with at most one decimal.
func trimFloat(v float64) string {
	text := fmt.Sprintf("%.1f", v)
	if len(text) > 2 && text[len(text)-2:] == ".0" {
		return text[:len(text)-2]
	}
	return text
}

// Keep global appearance choices below the operational controls.
func (m *Model) accentPicker() {
	m.sectionLabel("Accent colour")
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 14, 16)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(14), s.Padding(14), m.mobileJellySurface()).Children(func() {
			ui.Row().Role(ui.RoleRadioGroup).Label("Accent colour").Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
				for _, opt := range []struct {
					token app.Token
					name  string
				}{{"", "Default"}, {app.TokenAccentBot, "Indigo"}, {app.TokenStatusReview, "Blue"}, {app.TokenStatusSuccess, "Green"}, {app.TokenSignalRed, "Red"}} {
					selected := m.pal.Get().accent == opt.token
					row := ui.Row().Role(ui.RoleRadio).Focusable().Checked(selected).Label("Accent "+opt.name).Style(
						s.Width(40), s.Height(40), s.Radius(20), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center),
						s.Cursor(s.CursorPointer), mobileJellyPress(),
						s.BorderWidth(1), s.BorderColor(m.mobileSoftBorder()),
					)
					if selected {
						row.Style(s.BorderWidth(2), s.BorderColor(m.tok(app.TokenTextPrimary)))
					}
					row.OnClick(func() {
						m.pal.Set(paletteWithAccent(m.ctl.Theme(), opt.token))
						m.accentDraft.reset(accentHex(m.Palette().Color(app.TokenAccentHoney)))
					}).Children(func() {
						color := m.pal.Get().Color(opt.token)
						if opt.token == "" {
							color = NewPalette(m.ctl.Theme()).Color(app.TokenAccentHoney)
						}
						ui.Box().Style(s.Width(28), s.Height(28), s.Radius(14), s.Background(color))
					})
				}
			})
			m.customAccent()
		})
	})
}
