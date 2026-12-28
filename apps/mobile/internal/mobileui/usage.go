package mobileui

import (
	"errors"
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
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
	UsageOfflineNotice     = "Offline. Meters may be stale until the broker reconnects."
	UsageNoContextCapacity = "Context window not reported yet."
	UsageNoQuotaCapacity   = "Quota limit not reported yet."
	UsageOverLimitLabel    = "Limit reached"
)

// Measures of the usage bars: the solid, wide bars of the desktop Studio on a
// phone and a tablet, and the compact handle of the desktop sidebar at the foot
// of the tablet sidebar.
const (
	usageBarHeightPhone  = 34
	usageBarRadiusPhone  = 7
	usageBarHeightTablet = 44
	usageBarRadiusTablet = 8
	compactBarHeight     = 10
	compactBarRadius     = 5
)

// Measures shared by the hatching, the marks and the reset pill of a bar.
const (
	usageBarHatchStep   = 9
	usageBarHatchStroke = 1.15
	usageBarMarkGuard   = 4
	usageBarMarkCore    = 2
	usageBarPillInset   = 7
	usageBarPillRadius  = 5
	usageBarPillPhone   = 20
	usageBarPillTablet  = 24
	usageBarPillIcon    = 11
	usageBarPillSpace   = 13
	usageCardLabelWidth = 196
	usageBarBasis       = 180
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

// usageView shows the context meter, provider quota meters and kill switch in a
// clean de-containerized edge-to-edge layout aligned with desktop Studio.
func (m *Model) usageView() {
	ui.Dynamic(func() {
		m.rev.Get()
		usage := m.ctl.Usage()
		if !m.link.Get().Online {
			ui.Text(UsageOfflineNotice).Style(s.Padding(8, 16), s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		if id := usage.SessionID(); id != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16, 2, 16)).Children(func() {
				ui.Text("Session "+id).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
		}
		m.sectionLabel("Context")
		m.hairline()
		m.contextMeter(usage.Context())
		m.sectionLabel("Quotas")
		m.hairline()
		quotas := usage.Quotas()
		if len(quotas) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16)).Children(func() {
				ui.Text("No quota reported yet.").Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextMuted)))
			})
		}
		for _, quota := range quotas {
			m.quotaMeter(quota)
		}
		if usage.KillSwitch().State() == app.KillSwitchIdle {
			m.sectionLabel("Kill switch")
			m.hairline()
			m.killSwitch(app.KillSwitchIdle)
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
		ui.Dynamic(func() {
			m.rev.Get()
			meter := m.ctl.Usage().Context()
			m.stageHeader(app.TabUsage, "Usage", func() {
				if meter.MaxTokens <= 0 {
					return
				}
				ui.Text(percentLabel(meter.Percent)+" context").Style(
					s.FontSize(12), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
					s.TextColor(m.tok(app.TokenTextMuted)),
				)
			}, nil)
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(stageMeasure), s.Padding(16, 24)).Children(m.usageView)
			})
		})
	})
}

func (m *Model) contextMeter(meter app.ContextMeter) {
	ui.Column().Label("Context meter").Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		if meter.MaxTokens <= 0 {
			ui.Text(UsageNoContextCapacity).Style(s.LineHeight(1.4), s.FontSize(13), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		tokens := fmt.Sprintf("%s of %s tokens", compactTokens(meter.UsedTokens), compactTokens(meter.MaxTokens))
		if m.isTablet() {
			// The tablet wears the desktop Studio meter card: the readout on the
			// left, the wide bar beside it.
			ui.Row().Style(m.usageCardStyle()...).Children(func() {
				ui.Column().Style(s.Width(usageCardLabelWidth), s.NoShrink(true), s.Gap(4)).Children(func() {
					ui.Text(tokens).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
					ui.Text(percentLabel(meter.Percent)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.NoShrink(true), s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(m.tok(meter.Text)))
					if status := contextStatus(meter); status != "" {
						ui.Text(status).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
					}
				})
				m.usageBarBeside("Context bar", meter.Percent, meter.Fill, meter.Track, "", false, contextMarks(meter)...)
			})
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(tokens).Style(s.FontSize(13), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.MaxLines(2))
			ui.Text(percentLabel(meter.Percent)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.NoShrink(true), s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(meter.Text)))
		})
		m.usageBar("Context bar", meter.Percent, meter.Fill, meter.Track, "", false, contextMarks(meter)...)
		if status := contextStatus(meter); status != "" {
			ui.Text(status).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
	})
}

// contextMarks are the prune and compact thresholds of a context meter, marked
// in the review and danger colours of the desktop Studio.
func contextMarks(meter app.ContextMeter) []usageMark {
	var marks []usageMark
	if meter.PruneThresholdPercent > 0 && meter.PruneThresholdPercent < 100 {
		marks = append(marks, usageMark{percent: meter.PruneThresholdPercent, token: app.TokenStatusReview})
	}
	if meter.CompactThresholdPercent > 0 && meter.CompactThresholdPercent < 100 {
		marks = append(marks, usageMark{percent: meter.CompactThresholdPercent, token: app.TokenSignalRed})
	}
	return marks
}

// contextStatus describes the prune and compact thresholds, skipping the ones
// the broker did not report.
func contextStatus(meter app.ContextMeter) string {
	switch {
	case meter.NeedsCompact:
		return "Compaction due"
	case meter.NeedsPrune:
		return "Pruning old tool output"
	}
	switch {
	case meter.PruneThresholdPercent > 0 && meter.CompactThresholdPercent > 0:
		return fmt.Sprintf("Prune at %s, compact at %s", percentLabel(meter.PruneThresholdPercent), percentLabel(meter.CompactThresholdPercent))
	case meter.PruneThresholdPercent > 0:
		return "Prune at " + percentLabel(meter.PruneThresholdPercent)
	case meter.CompactThresholdPercent > 0:
		return "Compact at " + percentLabel(meter.CompactThresholdPercent)
	}
	return ""
}

// quotaMeter draws one provider quota bucket as a flat hairline row. A bucket
// without a limit shows no track, and a bucket past its limit or ahead of its
// pace marker is marked in the danger and review colors.
func (m *Model) quotaMeter(meter app.QuotaMeter) {
	ui.Column().Label("Quota "+meter.Provider+" "+meter.Label).Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(m.tok(app.TokenBorderHairline)),
	).Children(func() {
		sized := meter.Limit > 0
		badge, resetsNow := m.compactResetBadge(meter.ResetAt)
		label := quotaBarLabel(meter)
		if m.isTablet() {
			// The desktop Studio quota card: the window readout on the left and
			// the wide bar with its reset pill beside it.
			ui.Row().Style(m.usageCardStyle()...).Children(func() {
				ui.Column().Style(s.Width(usageCardLabelWidth), s.NoShrink(true), s.Gap(4)).Children(func() {
					ui.Text(meter.Label).Style(s.SingleLine(true), s.FontSize(14), s.FontWeight(s.Medium))
					ui.Text(meter.Provider+" / "+string(meter.Window)).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
					if !sized {
						ui.Text(UsageNoQuotaCapacity).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
						return
					}
					ui.Text(percentLabel(meter.Percent)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.NoShrink(true), s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(m.tok(quotaInk(meter))))
					ui.Text(quotaDetail(meter)).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
					if meter.Percent >= 100 {
						ui.Text(UsageOverLimitLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenSignalRed)))
					}
				})
				if !sized {
					return
				}
				m.usageBarBeside(label, meter.Percent, quotaFill(meter), meter.Track, badge, !resetsNow, quotaMarks(meter)...)
			})
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(meter.Label).Style(s.SingleLine(true), s.FontSize(14), s.FontWeight(s.Medium))
				ui.Text(meter.Provider+" / "+string(meter.Window)).Style(s.SingleLine(true), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			if sized {
				ui.Text(percentLabel(meter.Percent)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.NoShrink(true), s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(quotaInk(meter))))
			}
		})
		if !sized {
			ui.Text(UsageNoQuotaCapacity).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			return
		}
		m.usageBar(label, meter.Percent, quotaFill(meter), meter.Track, badge, !resetsNow, quotaMarks(meter)...)
		ui.Text(quotaDetail(meter)).Style(s.LineHeight(1.4), s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		if meter.Percent >= 100 {
			ui.Text(UsageOverLimitLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenSignalRed)))
		}
	})
}

// quotaBarLabel names the bar of one quota bucket for assistive technology.
func quotaBarLabel(meter app.QuotaMeter) string {
	return "Quota bar " + meter.Provider + " " + meter.Label
}

// quotaFill is the fill token of a quota bar: the danger and review inks take
// over past the limit and ahead of the pace marker.
func quotaFill(meter app.QuotaMeter) app.Token {
	if meter.OverPace || meter.Percent >= 100 {
		return quotaInk(meter)
	}
	return meter.Fill
}

// quotaMarks is the pace marker of a quota bar, drawn in the primary ink so it
// stays legible over every fill colour.
func quotaMarks(meter app.QuotaMeter) []usageMark {
	if meter.PaceMarkerPercent <= 0 || meter.PaceMarkerPercent >= 100 {
		return nil
	}
	return []usageMark{{percent: meter.PaceMarkerPercent, token: app.TokenTextPrimary, opacity: 0.92}}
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

// quotaInk picks the percent ink of a bucket: the danger color past the limit,
// the review color ahead of pace, and the meter ink otherwise.
func quotaInk(meter app.QuotaMeter) app.Token {
	switch {
	case meter.Percent >= 100:
		return app.TokenSignalRed
	case meter.OverPace:
		return app.TokenStatusReview
	default:
		return meter.Text
	}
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

// usageCardStyle is the desktop Studio meter card: a padded surface inside a
// hairline frame, so the tablet Usage page reads like the desktop one. The card
// wraps like the desktop card, so a narrow tablet stage puts the bar under the
// readout instead of squeezing it.
func (m *Model) usageCardStyle() []s.Attr {
	return []s.Attr{
		s.Width(s.Fill), s.Padding(16), s.Gap(16), s.Wrap(true), s.Align(s.Center), s.Radius(10),
		s.Background(m.tok(app.TokenBgSurface)),
		s.BorderWidth(1), s.BorderColor(m.tok(app.TokenBorderHairline)),
	}
}

// usageBarBeside places a usage bar in the flexible column of a meter card, so
// the bar takes the width beside the readout without stretching the readout.
func (m *Model) usageBarBeside(label string, percent float64, fill, track app.Token, badge string, showReload bool, marks ...usageMark) {
	ui.Column().Style(s.Grow(1), s.Basis(usageBarBasis), s.MinWidth(0), s.Align(s.Stretch)).Children(func() {
		m.usageBar(label, percent, fill, track, badge, showReload, marks...)
	})
}

// usageBar draws one wide usage bar of the Usage page: the solid, hatched bar
// of the desktop Studio, with a hairline frame, the threshold marks of the
// meter and the reset countdown of a quota bucket inside the track.
func (m *Model) usageBar(label string, percent float64, fill, track app.Token, badge string, showReload bool, marks ...usageMark) {
	height := float32(usageBarHeightPhone)
	radius := float32(usageBarRadiusPhone)
	pillH := float32(usageBarPillPhone)
	if m.isTablet() {
		height = usageBarHeightTablet
		radius = usageBarRadiusTablet
		pillH = usageBarPillTablet
	}
	bar := ui.Box().Label(label).Style(
		s.Width(s.Fill), s.Height(height), s.Radius(radius), s.Background(m.tok(track)),
	)
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		// The track base, hatched at 45 degrees and clipped to the rounded bar.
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
			// A guard slot keeps the core line legible over the hatch and the
			// fill alike.
			p.Fill(ui.Rect{X: x - usageBarMarkGuard/2, Y: r.Y + 2, W: usageBarMarkGuard, H: r.H - 4}, pal.Color(app.TokenBgCanvas).Alpha(0.62), 1)
			p.Fill(ui.Rect{X: x - usageBarMarkCore/2, Y: r.Y + 3, W: usageBarMarkCore, H: r.H - 6}, pal.Color(mark.token).Alpha(mark.alpha()), 1)
		}
		if badge != "" {
			m.drawResetPill(p, pal, r, badge, showReload, fillW, pillH, marks)
		}
	})
	ui.Effect(func() {
		m.pal.Get()
		bar.Repaint()
	})
}

// drawResetPill paints the translucent reset countdown inside a usage bar,
// with the vector reload glyph while the window is still counting down.
func (m *Model) drawResetPill(p *ui.Painter, pal *Palette, r ui.Rect, badge string, showReload bool, fillW, pillH float32, marks []usageMark) {
	layout := p.ShapeText(badge, s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.SingleLine(true)), 0)
	iconSpace := float32(0)
	if showReload {
		iconSpace = usageBarPillSpace
	}
	pillW := layout.Width + iconSpace + 2*usageBarPillInset
	pill := ui.Rect{
		X: usageBarPillX(r, fillW, pillW, marks),
		Y: r.Y + (r.H-pillH)/2,
		W: pillW,
		H: pillH,
	}
	bg := pal.Color(app.TokenBgCanvas).Alpha(0.78)
	if !pal.Dark {
		bg = pal.Color(app.TokenBgElevated).Alpha(0.92)
	}
	p.Fill(pill, bg, usageBarPillRadius)
	textX := pill.X + usageBarPillInset
	if showReload {
		reloadIcon(p, ui.Rect{X: textX, Y: pill.Y + (pillH-usageBarPillIcon)/2, W: usageBarPillIcon, H: usageBarPillIcon}, pal.Color(app.TokenTextSecondary))
		textX += iconSpace
	}
	p.Text(layout, textX, pill.Y+(pillH-layout.Height)/2, pal.Color(app.TokenTextPrimary))
}

// usageBarPillX picks the inner edge of a bar for the reset pill: the side that
// keeps the widest gap from the fill edge and from every threshold mark, so the
// countdown never covers a mark or straddles the boundary of the fill.
func usageBarPillX(r ui.Rect, fillW, pillW float32, marks []usageMark) float32 {
	left := r.X + usageBarPillInset
	right := r.X + r.W - pillW - usageBarPillInset
	if right <= left {
		// A bar too narrow for both insets pins the pill inside its track.
		if x := r.X + r.W - pillW; x > r.X {
			return x
		}
		return r.X
	}
	obstacles := make([]float32, 0, len(marks)+1)
	obstacles = append(obstacles, r.X+fillW)
	for _, mark := range marks {
		if mark.percent <= 0 || mark.percent >= 100 {
			continue
		}
		obstacles = append(obstacles, mark.x(r))
	}
	clearance := func(x float32) float32 {
		gap := float32(math.MaxFloat32)
		for _, o := range obstacles {
			d := float32(0)
			switch {
			case o < x:
				d = x - o
			case o > x+pillW:
				d = o - (x + pillW)
			}
			if d < gap {
				gap = d
			}
		}
		return gap
	}
	if clearance(right) >= clearance(left) {
		return right
	}
	return left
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

// blendBarFill softens the fill of a usage bar over the surface token, so the
// bar reads as solid as the desktop one while every state colour keeps its
// identity.
func blendBarFill(pal *Palette, fill app.Token) s.Color {
	alpha := float32(0.42)
	if !pal.Dark {
		alpha = 0.30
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

// killSwitch draws the two-step emergency stop as a full-bleed tinted danger
// zone without unnecessary nested rounded borders.
func (m *Model) killSwitch(state app.KillSwitchState) {
	ui.Column().Label("Kill switch card").Style(
		s.Width(s.Fill), s.Padding(12, 16), s.Gap(10), s.NoShrink(true),
		s.Background(m.tint(app.TokenSignalRed, 0.06)),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(func() s.Color {
			if state == app.KillSwitchIdle {
				return m.pal.Get().Color(app.TokenBorderHairline)
			}
			return m.pal.Get().Color(app.TokenSignalRed).Alpha(0.55)
		}),
	).Children(func() {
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
			ui.Text(func() string {
				if !m.link.Get().Online {
					return "Offline. Reconnect to send a halt request."
				}
				return "Stops every bee and lead run of this broker."
			}).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		if state != app.KillSwitchIdle {
			ui.Show(func() bool { return !m.link.Get().Online }, func() {
				ui.Text("Offline. Reconnect to send a halt request.").Style(s.FontSize(12), s.TextColor(m.dangerInk))
			})
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			switch state {
			case app.KillSwitchIdle:
				ui.Row().Style(s.Width(s.Fill)).Children(func() {
					ui.Button(app.KillSwitchLabelIdle).Style(append(m.killButtonStyle(),
						s.Background(m.tint(app.TokenSignalRed, .06)), s.TextColor(m.dangerInk),
						s.BorderWidth(1), s.BorderColor(m.tint(app.TokenSignalRed, .28)),
					)...).OnClick(m.armKillSwitch)
				})
			case app.KillSwitchArmed:
				ui.Button(KillSwitchCancelLabel).Label("Cancel halt").Style(m.killButtonStyle()...).OnClick(m.cancelKillSwitch)
				m.killButton(app.KillSwitchLabelArmed, m.confirmKillSwitch)
			case app.KillSwitchEngaged:
				ui.Button(KillSwitchResumeLabel).Style(m.killButtonStyle()...).OnClick(m.releaseKillSwitch)
			}
		})
	})
}

// killButtonStyle is the shared measure of the kill switch buttons: a thumb
// sized target on phones and the compact 34 DIP control of the desktop Studio
// on tablets, so a tablet never draws a red band across the whole stage.
func (m *Model) killButtonStyle() []s.Attr {
	if isTabletWidth() {
		return []s.Attr{s.Height(34), s.MaxWidth(240), s.Padding(0, 16), s.Radius(6), s.NoShrink(true)}
	}
	return []s.Attr{touchTarget(), s.Width(s.Fill)}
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

// armKillSwitch arms the switch and repaints once its window has passed, so
// a switch that disarmed itself shows idle again.
func (m *Model) armKillSwitch() {
	if _, err := m.ctl.Usage().KillSwitch().Request(); err != nil {
		m.notice.Set(err.Error())
		m.bump()
		return
	}
	m.scheduleKillExpiry()
	m.bump()
}

// confirmKillSwitch engages an armed switch.
func (m *Model) confirmKillSwitch() {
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
	if err := m.ctl.Usage().KillSwitch().Release(); err != nil {
		m.notice.Set(err.Error())
		m.bump()
		return
	}
	m.bump()
	if m.opts.Hooks.OnResume != nil {
		m.opts.Hooks.OnResume()
	}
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

// compactTokens renders a token count as 12.5K or 1.2M.
func compactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return trimFloat(float64(n)/1_000_000) + "M"
	case n >= 1_000:
		return trimFloat(float64(n)/1_000) + "K"
	default:
		return fmt.Sprintf("%d", n)
	}
}
