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

// Texts of the pairing sheet and its validation. They name what the operator
// holds in their hand (the computer, the address, the code) and never the
// service names behind the screen. It asks for a device name rather than a
// phone name, so the sheet reads the same on a tablet.
const (
	// PairSheetTitle titles the pairing sheet.
	PairSheetTitle = "Pair with your computer"
	// PairSheetHelp says where the three fields come from, keeps the address
	// format hint and says that the code is not kept.
	PairSheetHelp = "On your computer, open Settings → Integrations. Use the https:// or wss:// address and pairing code. The code is never stored."
	// PairEndpointLabel labels the address field.
	PairEndpointLabel = "Address"
	// PairCodeLabel labels the pairing code field.
	PairCodeLabel = "Pairing code"
	// PairDeviceLabel labels the device name field.
	PairDeviceLabel = "Device name"
	// PairMissingEndpointNotice asks for the address.
	PairMissingEndpointNotice = "Enter the address."
	// PairInsecureAddressNotice asks for an encrypted address.
	PairInsecureAddressNotice = "Use an https:// or wss:// address."
	// PairInvalidAddressNotice rejects an address that is not valid.
	PairInvalidAddressNotice = "That address is not valid."
	// PairMissingCodeNotice asks for the pairing code.
	PairMissingCodeNotice = "Enter the pairing code."
	// PairMissingDeviceNotice asks for a device name.
	PairMissingDeviceNotice = "Enter a name for this device."
	// PairNeedsPairingNotice explains a refused pairing credential: the device
	// must pair again with a new code.
	PairNeedsPairingNotice = "This device is no longer paired. Pair again with a new code."
	// PairFailedNotice is the fallback line of a pairing that failed for a
	// reason the screen can not name. Internal error text never reaches the
	// operator.
	PairFailedNotice = "Could not pair. Check the address and the pairing code."
	// PairTooManyAttemptsNotice explains the lockout after too many wrong
	// pairing codes, and what the operator can do about it.
	PairTooManyAttemptsNotice = "Wait about five minutes, then try a new code."
)

// Sizes of the pairing sheet. A tablet sheet spans the whole window, so the
// form keeps a readable measure and stays centered instead of stretching the
// fields across the screen. The fields stop growing at pairFieldsMaxHeight, so
// the buttons sit next to the fields on a tall sheet while the fields still
// give way to the keyboard first.
const (
	pairFormMaxWidth    = 560
	pairFieldsMaxHeight = 400
)

// Examples of the three fields. They are captions under the input, never the
// value inside it, so an empty field can not be read as a filled one.
const (
	pairEndpointHint = "https://hive.example.ts.net"
	pairCodeHint     = "8 digits"
	pairDeviceHint   = "My device"
)

// PairRequest is what the operator typed into the pairing sheet: the address,
// the one-time pairing code the computer shows and the name this device shows
// in the paired device list. The host validates it through internal/remote and
// keeps the code off every screen, log and file.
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
	busy       *ui.Signal[bool]
	// policy is the transport policy the sheet validates an address with. It is
	// the policy the host pairs with, so the form and the session never disagree
	// about an address.
	policy *ui.Signal[remote.Policy]
}

func newPairing() *pairing {
	return &pairing{
		open:       ui.NewSignal(false),
		endpoint:   ui.NewSignal(""),
		code:       ui.NewSignal(""),
		deviceName: ui.NewSignal(""),
		err:        ui.NewSignal(""),
		busy:       ui.NewSignal(false),
		policy:     ui.NewSignal(remote.Policy{}),
	}
}

// SetPairingPolicy tells the sheet which addresses the host may pair with. The
// host hands over the policy it gives the session, so the sheet refuses an
// address only when the session would refuse it too, and a plaintext loopback
// endpoint the host allows reaches the session instead of the error line. It is
// safe to call from any goroutine.
func (m *Model) SetPairingPolicy(policy remote.Policy) {
	m.onUI(func() { m.pair.policy.Set(policy) })
}

// PairingDefaults returns the broker address and device name currently in
// the pairing sheet.
func (m *Model) PairingDefaults() (endpoint, deviceName string) {
	return m.pair.endpoint.Peek(), m.pair.deviceName.Peek()
}

// SetPairingDefaults prefills the broker address and device name of the
// pairing sheet when the fields are still empty, for example with the broker
// the phone paired with last time. It is safe to call from any goroutine.
func (m *Model) SetPairingDefaults(endpoint, deviceName string) {
	endpoint = strings.TrimSpace(endpoint)
	deviceName = strings.TrimSpace(deviceName)
	m.onUI(func() {
		if endpoint != "" && strings.TrimSpace(m.pair.endpoint.Peek()) == "" {
			m.pair.endpoint.Set(endpoint)
		}
		if deviceName != "" && strings.TrimSpace(m.pair.deviceName.Peek()) == "" {
			m.pair.deviceName.Set(deviceName)
		}
	})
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
		m.headerRoundButton("Pair with broker", "shield-check", func() s.Color {
			return m.pal.Get().Color(app.TokenBgSurface)
		}, m.OpenPairing)
	})
}

// connect validates the typed pairing and hands it to the host on a worker so
// the sheet stays responsive while the broker answers. The code field is
// cleared either way, so it never lingers on screen, and no error line repeats
// it. While a pairing is in flight the button shows Pairing... and a second
// tap is ignored.
func (m *Model) connect() {
	if m.pair.busy.Peek() {
		return
	}
	req := PairRequest{
		Endpoint:   strings.TrimSpace(m.pair.endpoint.Peek()),
		Code:       strings.TrimSpace(m.pair.code.Peek()),
		DeviceName: strings.TrimSpace(m.pair.deviceName.Peek()),
	}
	m.pair.code.Set("")
	if msg := validatePairRequest(req, m.pair.policy.Peek()); msg != "" {
		m.pair.err.Set(msg)
		return
	}
	m.pair.err.Set("")
	m.pair.busy.Set(true)
	m.opts.Async(func() {
		err := m.opts.Connect(req)
		m.onUI(func() {
			m.pair.busy.Set(false)
			if err != nil {
				if errors.Is(err, session.ErrNeedsPairing) {
					m.pair.err.Set(PairNeedsPairingNotice)
					return
				}
				m.pair.err.Set(pairErrorNotice(err))
				return
			}
			m.pair.err.Set("")
			m.pair.open.Set(false)
		})
	})
}

// validatePairRequest checks the three fields before the host contacts the
// broker. It returns the operator facing line of the first problem, or an
// empty string when the request can be sent. The address is checked with the
// policy the host pairs with, through the same remote.ValidateEndpoint the
// session calls, so the sheet never refuses an address the session accepts.
func validatePairRequest(req PairRequest, policy remote.Policy) string {
	if req.Endpoint == "" {
		return PairMissingEndpointNotice
	}
	if _, err := remote.ValidateEndpoint(req.Endpoint, policy); err != nil {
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
	case errors.Is(err, remote.ErrTooManyAttempts):
		return PairTooManyAttemptsNotice
	case errors.Is(err, remote.ErrInsecureEndpoint):
		return PairInsecureAddressNotice
	case errors.Is(err, remote.ErrInvalidEndpoint):
		return PairInvalidAddressNotice
	default:
		return PairFailedNotice
	}
}

// pairField names one field of the pairing sheet. pairFieldForm stands for
// the sheet as a whole: the broker answer and the pairing session.
type pairField int

const (
	pairFieldForm pairField = iota
	pairFieldEndpoint
	pairFieldCode
	pairFieldDevice
)

// pairNoticeField says which field a notice explains, so the line shows under
// the field the operator has to fix. An empty address and a missing pairing
// code are told apart by the field they belong to, not by the wording alone.
func pairNoticeField(notice string) pairField {
	switch notice {
	case PairMissingEndpointNotice, PairInsecureAddressNotice, PairInvalidAddressNotice:
		return pairFieldEndpoint
	case PairMissingCodeNotice:
		return pairFieldCode
	case PairMissingDeviceNotice:
		return pairFieldDevice
	default:
		return pairFieldForm
	}
}

// fieldNotice reports whether the current notice belongs to field.
func (m *Model) fieldNotice(field pairField) bool {
	notice := m.pair.err.Get()
	return notice != "" && pairNoticeField(notice) == field
}

// formNotice reports whether the current notice belongs to the sheet as a
// whole and not to one field.
func (m *Model) formNotice() bool {
	notice := m.pair.err.Get()
	return notice != "" && pairNoticeField(notice) == pairFieldForm
}

// connectPaint is the fill and the label ink of the Connect button. The
// enabled button is the honey accent with the ink that reads best on it. The
// busy button is disabled, and a faded accent would leave its label below a
// readable contrast, so it keeps the primary ink on a raised surface and
// carries the state in its label instead.
func (m *Model) connectPaint(busy bool) (fill, ink s.Color) {
	p := m.pal.Get()
	if busy {
		return p.Color(app.TokenBgElevated), p.Color(app.TokenTextPrimary)
	}
	return p.Color(app.TokenAccentHoney), m.onFill(app.TokenAccentHoney)()
}

// pairingSheet is the bottom sheet that pairs the phone or tablet with a broker.
func (m *Model) pairingSheet() {
	if m.opts.Connect == nil {
		return
	}
	mobile.Sheet(m.pair.open, mobile.SheetOptions{Detents: []float32{0.85}, Label: "Pairing"}, func() {
		// A tablet sheet spans the window: the form keeps a readable measure
		// and stays centered. The fields scroll and the buttons do not: the
		// keyboard takes about half of the sheet, and Connect has to stay in
		// reach, right under the fields it sends.
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Justify(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MaxWidth(pairFormMaxWidth), s.MinHeight(0)).Children(func() {
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MaxHeight(pairFieldsMaxHeight), s.MinHeight(0)).Children(m.pairingFields)
				// A press on a button would take the focus and with it the
				// keyboard, and the button would move away under the finger.
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 16, 16, 16), s.Gap(8)).
					KeepFocus().Children(m.pairingActions)
			})
		})
	})
}

// pairingFields are the texts and the inputs of the pairing sheet.
func (m *Model) pairingFields() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 16, 10, 16), s.Gap(10)).Children(func() {
		ui.Text(PairSheetTitle).Style(s.FontSize(20), s.FontWeight(s.Semibold))
		ui.Text(PairSheetHelp).Style(s.FontSize(14), s.LineHeight(1.4), s.TextColor(m.tok(app.TokenTextSecondary)))
		field := func(label, hint string, value *ui.Signal[string], secret bool, keyboard ui.KeyboardKind, which pairField) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(m.tok(app.TokenTextSecondary)))
				ui.TextInput(value).
					Password(secret).
					Keyboard(keyboard).
					Capitalize(ui.CapitalizeNone).
					Autocorrect(false).
					Label(label+" field").
					Style(s.Width(s.Fill), touchTarget(), s.Radius(mobileCornerPill))
				// The example is a caption under the input, never its value,
				// so an empty field is not mistaken for a filled one. A
				// problem with this field takes the caption's place, right
				// under the input it belongs to.
				ui.Show(func() bool { return m.fieldNotice(which) }, func() {
					ui.Text(m.pair.err).Style(s.FontSize(12), s.LineHeight(1.35), s.TextColor(m.dangerInk))
				})
				ui.Show(func() bool { return !m.fieldNotice(which) }, func() {
					ui.Text(hint).Style(s.FontSize(12), s.LineHeight(1.35), s.TextColor(m.tok(app.TokenTextSecondary)))
				})
			})
		}
		// iOS keeps a Chinese or Japanese keyboard up for a URL field. An
		// address is ASCII, so ask for the keyboard that can type it.
		field(PairEndpointLabel, pairEndpointHint, m.pair.endpoint, false, ui.KeyboardASCII, pairFieldEndpoint)
		field(PairCodeLabel, pairCodeHint, m.pair.code, true, ui.KeyboardNumber, pairFieldCode)
		field(PairDeviceLabel, pairDeviceHint, m.pair.deviceName, false, ui.KeyboardDefault, pairFieldDevice)
	})
}

// pairingActions are the last error and the buttons of the pairing sheet.
func (m *Model) pairingActions() {
	ui.Show(m.formNotice, func() {
		ui.Text(m.pair.err).Style(s.Padding(8), s.Radius(8), s.Background(m.tint(app.TokenSignalRed, .08)), s.LineHeight(1.4), s.FontSize(13), s.TextColor(m.dangerInk))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Button("Cancel").Label("Cancel pairing").Style(touchTarget()).OnClick(func() { m.pair.open.Set(false) })

		ui.PrimaryButton(func() string {
			if m.pair.busy.Get() {
				return "Pairing..."
			}
			return "Connect"
		}).
			Label(func() string {
				if m.pair.busy.Get() {
					return "Pairing..."
				}
				return "Connect to broker"
			}).
			Disabled(func() bool { return m.pair.busy.Get() }).
			// The engine dims a disabled button, which would take the label
			// below a readable contrast: connectPaint paints both states.
			DimDisabled(false).
			Style(touchTarget(), s.Grow(1), s.FontWeight(s.Semibold),
				s.Background(func() s.Color { fill, _ := m.connectPaint(m.pair.busy.Get()); return fill }),
				s.TextColor(func() s.Color { _, ink := m.connectPaint(m.pair.busy.Get()); return ink })).
			OnClick(m.connect)
	})
}
