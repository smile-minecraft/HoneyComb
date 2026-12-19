package mobileui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// PairRequest is what the operator typed into the pairing sheet: the broker
// address and the pairing credential shown by honeycombd. The host validates
// it through internal/remote and keeps the secret in memory only.
type PairRequest struct {
	Endpoint  string
	SessionID string
	Secret    string
}

// pairing holds the fields of the pairing sheet.
type pairing struct {
	open      *ui.Signal[bool]
	endpoint  *ui.Signal[string]
	sessionID *ui.Signal[string]
	secret    *ui.Signal[string]
	err       *ui.Signal[string]
}

func newPairing() *pairing {
	return &pairing{
		open:      ui.NewSignal(false),
		endpoint:  ui.NewSignal(""),
		sessionID: ui.NewSignal(""),
		secret:    ui.NewSignal(""),
		err:       ui.NewSignal(""),
	}
}

// OpenPairing presents the pairing sheet, when the host can connect.
func (m *Model) OpenPairing() {
	if m.opts.Connect == nil {
		return
	}
	m.pair.err.Set("")
	m.pair.open.Set(true)
}

// pairButton shows the header button that opens the pairing sheet.
func (m *Model) pairButton() {
	if m.opts.Connect == nil {
		return
	}
	ui.Show(func() bool { return !m.link.Get().Online }, func() {
		ui.Button("Pair").Label("Pair with broker").OnClick(m.OpenPairing)
	})
}

// connect hands the typed pairing to the host. The secret field is cleared
// either way, so it never lingers on screen.
func (m *Model) connect() {
	req := PairRequest{
		Endpoint:  m.pair.endpoint.Peek(),
		SessionID: m.pair.sessionID.Peek(),
		Secret:    m.pair.secret.Peek(),
	}
	m.pair.secret.Set("")
	if err := m.opts.Connect(req); err != nil {
		m.pair.err.Set(err.Error())
		return
	}
	m.pair.err.Set("")
	m.pair.open.Set(false)
}

// pairingSheet is the bottom sheet that pairs the phone with a broker.
func (m *Model) pairingSheet() {
	if m.opts.Connect == nil {
		return
	}
	mobile.Sheet(m.pair.open, mobile.SheetOptions{Detents: []float32{0.7}, Label: "Pairing"}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 16, 16, 16), s.Gap(10)).Children(func() {
			ui.Text("Pair with honeycombd").Style(s.FontSize(17), s.FontWeight(s.Semibold))
			ui.Text("Use the https or wss address and the pairing code your broker shows. The code stays in memory and is asked again after a restart.").
				Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
			field := func(label, placeholder string, value *ui.Signal[string], secret bool, keyboard ui.KeyboardKind) {
				ui.Text(label).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				ui.TextInput(value).
					Placeholder(placeholder).
					Password(secret).
					Keyboard(keyboard).
					Capitalize(ui.CapitalizeNone).
					Autocorrect(false).
					Label(label + " field").
					Style(s.Width(s.Fill))
			}
			field("Broker address", "wss://hive.example.ts.net/companion/events", m.pair.endpoint, false, ui.KeyboardURL)
			field("Pairing session", "session id", m.pair.sessionID, false, ui.KeyboardDefault)
			field("Pairing code", "code", m.pair.secret, true, ui.KeyboardDefault)
			ui.Show(func() bool { return m.pair.err.Get() != "" }, func() {
				ui.Text(m.pair.err).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenSignalRed)))
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				ui.Button("Cancel").Label("Cancel pairing").OnClick(func() { m.pair.open.Set(false) })
				ui.Box().Style(s.Grow(1))
				ui.Button("Connect").
					Style(s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail))).
					OnClick(m.connect)
			})
		})
	})
}
