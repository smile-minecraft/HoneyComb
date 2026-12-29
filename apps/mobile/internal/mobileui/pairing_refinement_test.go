package mobileui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// pairingTesterAt opens the pairing sheet in a window of the given size, so a
// tablet and a phone can be compared side by side.
func pairingTesterAt(t *testing.T, width, height float32, connect func(PairRequest) error) (*Model, *ui.Tester) {
	t.Helper()
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	model, err := NewModel(app.NewController(theme, nil), Options{
		Connect: connect,
		Async:   func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, width, height)
	t.Cleanup(tt.Close)
	if width >= tabletBreakpoint {
		if err := tt.Click("Settings"); err != nil {
			t.Fatalf("settings button: %v (texts %q)", err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	if err := tt.Click("Pair with broker"); err != nil {
		t.Fatalf("pair button: %v (texts %q)", err, tt.Texts())
	}
	tt.Advance(time.Second)
	return model, tt
}

// pairRect finds one node of the pairing sheet by its text or its label.
func pairRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no %q in the pairing sheet; texts %q", name, tt.Texts())
	}
	return r
}

// TestPairingFormIsCenteredAndCappedOnATablet keeps the form a readable
// measure in the middle of a tablet sheet instead of stretching it edge to
// edge.
func TestPairingFormIsCenteredAndCappedOnATablet(t *testing.T) {
	for _, size := range []ui.Size{{Width: 768, Height: 1024}, {Width: 1024, Height: 768}} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			_, tt := pairingTesterAt(t, size.Width, size.Height, func(PairRequest) error { return nil })
			field := pairRect(t, tt, PairEndpointLabel+" field")
			if field.W > pairFormMaxWidth-32+1 {
				t.Fatalf("the broker address field is %.0f wide, want at most %d", field.W, pairFormMaxWidth-32)
			}
			if center := field.X + field.W/2; math.Abs(float64(center-size.Width/2)) > 2 {
				t.Fatalf("the form is centered at %.0f, want the window center %.0f", center, size.Width/2)
			}
			button := pairRect(t, tt, "Connect to broker")
			if button.W > pairFormMaxWidth {
				t.Fatalf("the connect button is %.0f wide, want at most %d", button.W, pairFormMaxWidth)
			}
		})
	}
}

// TestPairingButtonsSitUnderTheFieldsOnATablet keeps the buttons next to the
// fields they send, not at the far end of a tall tablet sheet.
func TestPairingButtonsSitUnderTheFieldsOnATablet(t *testing.T) {
	_, tt := pairingTesterAt(t, 1024, 768, func(PairRequest) error { return nil })
	last := pairRect(t, tt, PairDeviceLabel+" field")
	button := pairRect(t, tt, "Connect to broker")
	if button.Y < last.Y+last.H {
		t.Fatalf("the connect button %v is not under the last field %v", button, last)
	}
	if gap := button.Y - (last.Y + last.H); gap > 140 {
		t.Fatalf("the connect button sits %.0f below the last field, want it next to the fields", gap)
	}
}

// TestPairingButtonsStayAboveTheKeyboardOnATablet keeps the keyboard
// avoidance of the sheet on a tablet as well.
func TestPairingButtonsStayAboveTheKeyboardOnATablet(t *testing.T) {
	const (
		width, height = 768, 1024
		top, keyboard = 24, 320
	)
	_, tt := pairingTesterAt(t, width, height, func(PairRequest) error { return nil })
	tt.SetInsets(top, 0, 34, 0)
	tt.Advance(time.Second)
	if err := tt.Focus(PairDeviceLabel + " field"); err != nil {
		t.Fatal(err)
	}
	tt.SetInsets(top, 0, keyboard, 0)
	tt.Advance(time.Second)

	free := float32(height - keyboard)
	caret, ok := tt.TextCaret()
	if !ok {
		t.Fatal("no caret in the device name field")
	}
	for _, label := range []string{"Connect to broker", "Cancel pairing"} {
		button := pairRect(t, tt, label)
		if button.Y+button.H > free {
			t.Errorf("%s ends at %.0f, under the keyboard that starts at %.0f", label, button.Y+button.H, free)
		}
		if caret.Y+caret.H > button.Y {
			t.Errorf("the line being typed ends at %.0f, under %s at %.0f", caret.Y+caret.H, label, button.Y)
		}
	}
}

// TestPairingFieldNoticesFollowTheirField puts every notice under the field it
// explains, so an empty address and a missing pairing code are told apart.
func TestPairingFieldNoticesFollowTheirField(t *testing.T) {
	_, tt := pairingView(t, func(PairRequest) error { return nil })
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)

	endpoint := pairRect(t, tt, PairEndpointLabel+" field")
	code := pairRect(t, tt, PairCodeLabel+" field")
	notice := pairRect(t, tt, PairMissingEndpointNotice)
	if notice.Y < endpoint.Y+endpoint.H {
		t.Fatalf("the empty address notice %v is not under its field %v", notice, endpoint)
	}
	if notice.Y+notice.H > code.Y {
		t.Fatalf("the empty address notice %v runs into the pairing code field %v", notice, code)
	}
	if tt.HasText(PairMissingCodeNotice) {
		t.Fatal("the pairing code notice shows while the address is still empty")
	}

	fillPairingField(t, tt, PairEndpointLabel, "https://broker.example")
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText(PairMissingEndpointNotice) {
		t.Fatal("the empty address notice stayed after the address was typed")
	}
	code = pairRect(t, tt, PairCodeLabel+" field")
	device := pairRect(t, tt, PairDeviceLabel+" field")
	codeNotice := pairRect(t, tt, PairMissingCodeNotice)
	if codeNotice.Y < code.Y+code.H || codeNotice.Y+codeNotice.H > device.Y {
		t.Fatalf("the pairing code notice %v is not between the code field %v and the device field %v", codeNotice, code, device)
	}
}

// TestPairingExamplesAreCaptionsNotValues keeps the example of a field out of
// the field itself, so an empty field never looks filled.
func TestPairingExamplesAreCaptionsNotValues(t *testing.T) {
	_, tt := pairingView(t, func(PairRequest) error { return nil })
	for _, hint := range []string{pairEndpointHint, pairCodeHint, pairDeviceHint} {
		if !tt.HasText(hint) {
			t.Fatalf("the example %q is not shown under its field; texts %q", hint, tt.Texts())
		}
	}
	const typed = "https://broker.example"
	fillPairingField(t, tt, PairEndpointLabel, typed)
	tt.Advance(time.Second)
	if textsContain(tt, typed) {
		t.Fatalf("the typed address is drawn as a caption; texts %q", tt.Texts())
	}
	if !tt.HasText(pairEndpointHint) {
		t.Fatal("the example disappeared while the field was being filled")
	}
}

// TestPairingConnectButtonKeepsContrastWhileBusy keeps the label of the
// disabled Connect button readable in every built-in theme.
func TestPairingConnectButtonKeepsContrastWhileBusy(t *testing.T) {
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	model, err := NewModel(app.NewController(theme, nil), Options{
		Connect: func(PairRequest) error { return nil },
		Async:   func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, pal := range BuiltinPalettes() {
		theme, err := app.NewTheme(pal)
		if err != nil {
			t.Fatal(err)
		}
		if err := model.ApplyTheme(theme); err != nil {
			t.Fatal(err)
		}
		enabledFill, enabledInk := model.connectPaint(false)
		busyFill, busyInk := model.connectPaint(true)
		if ratio := pairContrastRatio(enabledInk, enabledFill); ratio < 4.5 {
			t.Errorf("%s: the Connect label contrast is %.2f, want at least 4.5", pal.ID, ratio)
		}
		if ratio := pairContrastRatio(busyInk, busyFill); ratio < 4.5 {
			t.Errorf("%s: the Pairing... label contrast is %.2f, want at least 4.5", pal.ID, ratio)
		}
		if busyFill.R == enabledFill.R && busyFill.G == enabledFill.G && busyFill.B == enabledFill.B {
			t.Errorf("%s: the busy button is painted like the enabled one", pal.ID)
		}
	}
}

// TestPairingCopyReadsForTablets keeps the wording of the sheet off the phone,
// so the same sheet reads right on a tablet.
func TestPairingCopyReadsForTablets(t *testing.T) {
	for name, text := range map[string]string{
		"help":           PairSheetHelp,
		"missing device": PairMissingDeviceNotice,
		"device example": pairDeviceHint,
	} {
		if strings.Contains(strings.ToLower(text), "phone") {
			t.Errorf("%s still talks about a phone: %q", name, text)
		}
	}
}

// TestPairingCopyKeepsInternalNamesOutOfTheSheet keeps the service names of
// the host off the sheet: the operator pairs with a computer, not with a daemon
// or a broker.
func TestPairingCopyKeepsInternalNamesOutOfTheSheet(t *testing.T) {
	for name, text := range map[string]string{
		"title":            PairSheetTitle,
		"help":             PairSheetHelp,
		"address label":    PairEndpointLabel,
		"address example":  pairEndpointHint,
		"code example":     pairCodeHint,
		"device example":   pairDeviceHint,
		"missing address":  PairMissingEndpointNotice,
		"insecure address": PairInsecureAddressNotice,
		"invalid address":  PairInvalidAddressNotice,
		"missing code":     PairMissingCodeNotice,
		"missing device":   PairMissingDeviceNotice,
		"needs pairing":    PairNeedsPairingNotice,
		"failed":           PairFailedNotice,
		"too many":         PairTooManyAttemptsNotice,
	} {
		lowered := strings.ToLower(text)
		for _, internal := range []string{"honeycombd", "broker", "daemon"} {
			if strings.Contains(lowered, internal) {
				t.Errorf("%s still names %q: %q", name, internal, text)
			}
		}
	}
}

// TestPairingCopyKeepsTheAddressFormatAndSecurityNote keeps the two things the
// operator needs while typing: which addresses are accepted, and that the code
// is not kept.
func TestPairingCopyKeepsTheAddressFormatAndSecurityNote(t *testing.T) {
	help := strings.ToLower(PairSheetHelp)
	for _, want := range []string{"https://", "wss://", "never stored"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help %q does not say %q", PairSheetHelp, want)
		}
	}
	if !strings.HasPrefix(pairEndpointHint, "https://") {
		t.Errorf("the address example %q does not show an https:// address", pairEndpointHint)
	}
	notice := strings.ToLower(PairInsecureAddressNotice)
	for _, want := range []string{"https://", "wss://"} {
		if !strings.Contains(notice, want) {
			t.Errorf("the insecure address notice %q does not show %q", PairInsecureAddressNotice, want)
		}
	}
}

// TestPairingFormFitsTheFieldArea keeps the whole form inside the field area of
// the sheet, so the sheet stays short and the last field keeps its caption.
func TestPairingFormFitsTheFieldArea(t *testing.T) {
	_, tt := pairingTesterAt(t, 768, 1024, func(PairRequest) error { return nil })
	title := pairRect(t, tt, PairSheetTitle)
	hint := pairRect(t, tt, pairDeviceHint)
	if span := hint.Y + hint.H - title.Y; span > pairFieldsMaxHeight {
		t.Fatalf("the form spans %.0f, want it inside the %d field area", span, pairFieldsMaxHeight)
	}
}

// pairContrastRatio returns the WCAG contrast ratio of two colours.
func pairContrastRatio(a, b s.Color) float64 {
	first, second := pairLuminance(a), pairLuminance(b)
	if first < second {
		first, second = second, first
	}
	return (first + 0.05) / (second + 0.05)
}

// pairLuminance returns the relative luminance of a colour.
func pairLuminance(c s.Color) float64 {
	linear := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}
