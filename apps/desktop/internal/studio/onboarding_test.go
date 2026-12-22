package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// press frames the window and then clicks the element labeled name. A test
// that changed the model itself needs the frame first: the pointer reaches
// what is painted, and the click repaints what it changes for the next press.
func press(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

// TestSetupWizardSkipClosesItAndNeverReopensByItself proves Skip closes the
// wizard and a finished install does not get it again on the next start.
func TestSetupWizardSkipClosesItAndNeverReopensByItself(t *testing.T) {
	model, tt := newTestWindow(t)
	model.OpenOnboarding()
	if !tt.HasText("Setup wizard") {
		t.Fatal("the wizard panel did not render")
	}
	press(t, tt, "Skip the setup wizard")
	if model.Shell().Onboarding().IsOpen() {
		t.Fatal("Skip left the wizard open")
	}
	if !model.Shell().Onboarding().Completed() {
		t.Fatal("Skip did not record that setup was answered")
	}
	model.OpenOnboardingOnFirstRun()
	if model.Shell().Onboarding().IsOpen() {
		t.Error("a finished install opened the wizard again")
	}
}
