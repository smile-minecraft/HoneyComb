package mobileui

import (
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/session"
)

// Texts of the pairing sheet and its validation.
const (
	// PairSheetTitle titles the pairing sheet.
	PairSheetTitle = "Pair with honeycombd"
	// PairSheetHelp explains the three fields and that the code is not kept.
	PairSheetHelp = "Use the https:// or wss:// broker address, a pairing code honeycombd shows and a name for this phone. The code is sent once and never stored."
	// PairEndpointLabel labels the broker address field.
	PairEndpointLabel = "Broker address"
	// PairCodeLabel labels the pairing code field.
	PairCodeLabel = "Pairing code"
	// PairDeviceLabel labels the device name field.
	PairDeviceLabel = "Device name"
	// PairMissingEndpointNotice asks for the broker address.
	PairMissingEndpointNotice = "Enter the broker address."
	// PairInsecureAddressNotice asks for an encrypted broker address.
	PairInsecureAddressNotice = "Use the https:// or wss:// address of your broker."
	// PairInvalidAddressNotice rejects an address that is not a broker origin.
	PairInvalidAddressNotice = "That broker address is not valid."
	// PairMissingCodeNotice asks for the pairing code.
	PairMissingCodeNotice = "Enter the pairing code your broker shows."
	// PairMissingDeviceNotice asks for a device name.
	PairMissingDeviceNotice = "Enter a name for this phone."
	// PairNeedsPairingNotice explains a broker that refused the pairing
	// credential: the phone must pair again with a new code.
	PairNeedsPairingNotice = "The broker refused this phone's pairing. Pair again with a new code."
	// PairFailedNotice is the fallback line of a pairing that failed for a
	// reason the screen can not name. Internal error text never reaches the
	// operator.
	PairFailedNotice = "Could not pair with the broker. Check the broker address and pairing code."
)

// PairRequest is what the operator typed into the pairing sheet: the broker
// address, the one-time pairing code honeycombd shows and the name this phone
// shows in the broker's device list. The host validates it through
// internal/remote and keeps the code off every screen, log and file.
type PairRequest struct {
	Endpoint   string
	Code       string
	DeviceName string
}

// pairing holds the fields of the pairing sheet.
type pairing struct {
	open       *ui.Signal[bool]
	endpoint   *ui.Signal[string]
	code       *ui.Signal[string]
	deviceName *ui.Signal[string]
	err        *ui.Signal[string]
}

func newPairing() *pairing {
	return &pairing{
		open:       ui.NewSignal(false),
		endpoint:   ui.NewSignal(""),
		code:       ui.NewSignal(""),
		deviceName: ui.NewSignal(""),
		err:        ui.NewSignal(""),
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
		ui.Button("Pair").Label("Pair with broker").Style(s.MinHeight(44)).OnClick(m.OpenPairing)
	})
}

// connect validates the typed pairing and hands it to the host. The code
// field is cleared either way, so it never lingers on screen, and no error
// line repeats it.
func (m *Model) connect() {
	req := PairRequest{
		Endpoint:   strings.TrimSpace(m.pair.endpoint.Peek()),
		Code:       strings.TrimSpace(m.pair.code.Peek()),
		DeviceName: strings.TrimSpace(m.pair.deviceName.Peek()),
	}
	m.pair.code.Set("")
	if msg := validatePairRequest(req); msg != "" {
		m.pair.err.Set(msg)
		return
	}
	if err := m.opts.Connect(req); err != nil {
		if errors.Is(err, session.ErrNeedsPairing) {
			m.pair.err.Set(PairNeedsPairingNotice)
			return
		}
		m.pair.err.Set(pairErrorNotice(err))
		return
	}
	m.pair.err.Set("")
	m.pair.open.Set(false)
}

// validatePairRequest checks the three fields before the host contacts the
// broker. It returns the operator facing line of the first problem, or an
// empty string when the request can be sent.
func validatePairRequest(req PairRequest) string {
	if req.Endpoint == "" {
		return PairMissingEndpointNotice
	}
	if _, err := remote.ValidateEndpoint(req.Endpoint, remote.Policy{}); err != nil {
		if errors.Is(err, remote.ErrInsecureEndpoint) {
			return PairInsecureAddressNotice
		}
		return PairInvalidAddressNotice
	}
	if req.Code == "" {
		return PairMissingCodeNotice
	}
	if req.DeviceName == "" {
		return PairMissingDeviceNotice
	}
	return ""
}

// pairErrorNotice turns a host pairing failure into the line the sheet shows.
// The raw error stays with the host: it may carry the broker's answer.
func pairErrorNotice(err error) string {
	switch {
	case errors.Is(err, session.ErrNeedsPairing):
		return PairNeedsPairingNotice
	case errors.Is(err, remote.ErrInsecureEndpoint):
		return PairInsecureAddressNotice
	case errors.Is(err, remote.ErrInvalidEndpoint):
		return PairInvalidAddressNotice
	default:
		return PairFailedNotice
	}
}

// pairingSheet is the bottom sheet that pairs the phone with a broker.
func (m *Model) pairingSheet() {
	if m.opts.Connect == nil {
		return
	}
	mobile.Sheet(m.pair.open, mobile.SheetOptions{Detents: []float32{0.8}, Label: "Pairing"}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 16, 16, 16), s.Gap(10)).Children(func() {
			ui.Text(PairSheetTitle).Style(s.FontSize(17), s.FontWeight(s.Semibold))
			ui.Text(PairSheetHelp).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
			field := func(label, placeholder string, value *ui.Signal[string], secret bool, keyboard ui.KeyboardKind) {
				ui.Text(label).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				ui.TextInput(value).
					Placeholder(placeholder).
					Password(secret).
					Keyboard(keyboard).
					Capitalize(ui.CapitalizeNone).
					Autocorrect(false).
					Label(label+" field").
					Style(s.Width(s.Fill), s.MinHeight(44))
			}
			field(PairEndpointLabel, "https://hive.example.ts.net", m.pair.endpoint, false, ui.KeyboardURL)
			field(PairCodeLabel, "code shown by honeycombd", m.pair.code, true, ui.KeyboardDefault)
			field(PairDeviceLabel, "My Phone", m.pair.deviceName, false, ui.KeyboardDefault)
			ui.Show(func() bool { return m.pair.err.Get() != "" }, func() {
				ui.Text(m.pair.err).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenSignalRed)))
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				ui.Button("Cancel").Label("Cancel pairing").Style(s.MinHeight(44)).OnClick(func() { m.pair.open.Set(false) })
				ui.Box().Style(s.Grow(1))
				ui.Button("Connect").
					Label("Connect to broker").
					Style(s.MinHeight(44), s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail))).
					OnClick(m.connect)
			})
		})
	})
}
