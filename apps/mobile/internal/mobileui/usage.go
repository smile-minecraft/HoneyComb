package mobileui

import (
	"errors"
	"fmt"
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
	KillSwitchEngagedNotes = "Every run stops at its next step. Resume once the fleet is safe."
)

// usageView shows the context meter, the provider quota meters and the kill
// switch, all read from UsageState.
func (m *Model) usageView() {
	ui.Dynamic(func() {
		m.rev.Get()
		usage := m.ctl.Usage()
		if id := usage.SessionID(); id != "" {
			ui.Text("Session "+id).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		m.sectionLabel("Context")
		m.contextMeter(usage.Context())
		m.sectionLabel("Quotas")
		quotas := usage.Quotas()
		if len(quotas) == 0 {
			ui.Text("No quota reported yet.").Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextMuted)))
		}
		for _, quota := range quotas {
			m.quotaMeter(quota)
		}
		m.sectionLabel("Kill switch")
		m.killSwitch(usage.KillSwitch())
	})
}

// contextMeter draws the context window meter with its prune and compact
// marks.
func (m *Model) contextMeter(meter app.ContextMeter) {
	m.card().Label("Context meter").Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("%s of %s tokens", compactTokens(meter.UsedTokens), compactTokens(meter.MaxTokens))).Style(s.FontSize(13), s.Grow(1))
			ui.Text(percentLabel(meter.Percent)).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(meter.Text)))
		})
		m.track(meter.Percent, meter.Fill, meter.Track, meter.PruneThresholdPercent, meter.CompactThresholdPercent)
		status := fmt.Sprintf("Prune at %s, compact at %s", percentLabel(meter.PruneThresholdPercent), percentLabel(meter.CompactThresholdPercent))
		switch {
		case meter.NeedsCompact:
			status = "Compaction due"
		case meter.NeedsPrune:
			status = "Pruning old tool output"
		}
		ui.Text(status).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}

// quotaMeter draws one provider quota bucket with its pace marker.
func (m *Model) quotaMeter(meter app.QuotaMeter) {
	m.card().Label("Quota " + meter.Provider + " " + meter.Label).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text(meter.Label).Style(s.FontSize(14), s.FontWeight(s.Semibold))
				ui.Text(meter.Provider+" / "+string(meter.Window)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			ui.Text(percentLabel(meter.Percent)).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(m.tok(meter.Text)))
		})
		m.track(meter.Percent, meter.Fill, meter.Track, meter.PaceMarkerPercent)
		detail := fmt.Sprintf("%s of %s", trimFloat(meter.Used), trimFloat(meter.Limit))
		if meter.OverPace {
			detail += ", ahead of pace"
		}
		if meter.ResetAt != nil {
			detail += ", resets " + meter.ResetAt.UTC().Format("Jan 2 15:04 UTC")
		}
		ui.Text(detail).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
	})
}

// track draws a progress track filled to percent, with thin marks at the
// given percentages.
func (m *Model) track(percent float64, fill, track app.Token, marks ...float64) {
	bar := ui.Box().Style(s.Width(s.Fill), s.Height(8), s.Radius(4), s.Background(m.tok(track)))
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		width := r.W * float32(percent/100)
		if width > 0 {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: width, H: r.H}, pal.Color(fill), r.H/2)
		}
		for _, mark := range marks {
			if mark <= 0 || mark >= 100 {
				continue
			}
			x := r.X + r.W*float32(mark/100)
			p.Line(x, r.Y-2, x, r.Y+r.H+2, 1.5, pal.Color(app.TokenTextPrimary))
		}
	})
	ui.Effect(func() {
		m.pal.Get()
		bar.Repaint()
	})
}

// killSwitch draws the two-step emergency stop: the first tap arms it, the
// second tap within the confirmation window engages it, and Cancel disarms.
func (m *Model) killSwitch(kill *app.KillSwitch) {
	state := kill.State()
	m.card().Label("Kill switch card").Style(s.BorderColor(func() s.Color {
		if state == app.KillSwitchIdle {
			return m.pal.Get().Color(app.TokenBorderDefault)
		}
		return m.pal.Get().Color(app.TokenSignalRed)
	})).Children(func() {
		switch state {
		case app.KillSwitchArmed:
			ui.Text(KillSwitchArmedPrompt).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenSignalRed)))
		case app.KillSwitchEngaged:
			ui.Text(app.KillSwitchLabelEngaged).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(m.tok(app.TokenSignalRed)))
			ui.Text(KillSwitchEngagedNotes).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
		default:
			ui.Text("Stops every bee and lead run of this broker.").Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextSecondary)))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			switch state {
			case app.KillSwitchIdle:
				m.killButton(app.KillSwitchLabelIdle, m.armKillSwitch)
			case app.KillSwitchArmed:
				ui.Button(KillSwitchCancelLabel).Label("Cancel halt").OnClick(m.cancelKillSwitch)
				ui.Box().Style(s.Grow(1))
				m.killButton(app.KillSwitchLabelArmed, m.confirmKillSwitch)
			case app.KillSwitchEngaged:
				ui.Button(KillSwitchResumeLabel).OnClick(m.releaseKillSwitch)
			}
		})
	})
}

// killButton draws the red kill switch button.
func (m *Model) killButton(label string, onClick func()) {
	ui.Button(label).Style(
		s.Background(m.tok(app.TokenSignalRed)), s.TextColor(m.tok(app.TokenTextPrimary)),
		s.FontWeight(s.Semibold),
	).OnClick(onClick)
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

// scheduleKillExpiry repaints the switch once its confirmation window ended.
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
	m.killExpiry = after(wait+time.Millisecond, m.bump)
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
