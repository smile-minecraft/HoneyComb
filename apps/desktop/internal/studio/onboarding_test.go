package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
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

// TestSetupWizardWalksTheFourSteps opens the wizard from the window model and
// walks it forward, back and out through Skip, checking the shell, the page
// and the heading all follow.
func TestSetupWizardWalksTheFourSteps(t *testing.T) {
	model, tt := newTestWindow(t)
	if model.Shell().Onboarding().IsOpen() {
		t.Fatal("the wizard opened on its own in the demo workspace")
	}
	model.OpenOnboarding()
	if !model.Shell().Onboarding().IsOpen() {
		t.Fatal("OpenOnboarding did not open the wizard")
	}
	snapshot := model.wizardSnapshot()
	if snapshot.Step != app.OnboardingStepServices {
		t.Fatalf("wizard opened at step %q, want the services step", snapshot.Step)
	}
	if !tt.HasText("Service: Offline") {
		t.Fatalf("the services step does not report the daemon state: %q", tt.Texts())
	}
	for step := 0; step < snapshot.Total-1; step++ {
		press(t, tt, "Next")
		if got := model.wizardSnapshot(); got.Index != step+1 {
			t.Fatalf("after Next the wizard is at index %d, want %d", got.Index, step+1)
		}
	}
	if got := model.wizardSnapshot(); got.Step != app.OnboardingStepAppearance {
		t.Fatalf("the last step is %q, want the appearance step", got.Step)
	}
	press(t, tt, "Back")
	if got := model.wizardSnapshot(); got.Step != app.OnboardingStepAgents {
		t.Fatalf("after Back the wizard is at %q, want the agents step", got.Step)
	}
	press(t, tt, "Next")
	if got := model.wizardSnapshot(); got.Step != app.OnboardingStepAppearance {
		t.Fatalf("after Next the wizard is at %q, want the appearance step again", got.Step)
	}
	press(t, tt, "Finish Setup")
	if got := model.wizardSnapshot(); got.Open {
		t.Fatal("Finish Setup left the wizard open")
	}
	if !model.Shell().Onboarding().Completed() {
		t.Error("Finish Setup did not mark the wizard complete")
	}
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

// TestSetupWizardLastStepEditsAppearance drives the zoom and theme controls the
// last wizard page offers, so the wizard reaches the same settings as the
// settings panel.
func TestSetupWizardLastStepEditsAppearance(t *testing.T) {
	model, tt := newTestWindow(t)
	model.OpenOnboarding()
	for model.wizardSnapshot().Step != app.OnboardingStepAppearance {
		press(t, tt, "Next")
	}
	if !tt.HasText("Zoom in") || !tt.HasText("Fonts") {
		t.Fatalf("the appearance step has no zoom or font control: %q", tt.Texts())
	}
	press(t, tt, "Zoom in")
	if zoom := model.Shell().UIScale(); zoom <= app.DefaultUIScale {
		t.Fatalf("zoom after the wizard Zoom in = %v, want more than %v", zoom, app.DefaultUIScale)
	}
	press(t, tt, "Skip the setup wizard")
	if model.Shell().Onboarding().IsOpen() {
		t.Fatal("Skip on the last step left the wizard open")
	}
}

// TestSetupWizardFirstStepCarriesTheBackgroundSwitch proves the services page
// offers the menu bar switch and that it reaches the shell settings the window
// close handler reads.
func TestSetupWizardFirstStepCarriesTheBackgroundSwitch(t *testing.T) {
	model, tt := newTestWindow(t)
	model.OpenOnboarding()
	want := !model.Shell().Settings().BackgroundRun()
	press(t, tt, "Toggle background running")
	if got := model.Shell().Settings().BackgroundRun(); got != want {
		t.Fatalf("the switch left background running at %v, want %v", got, want)
	}
	if got := model.Shell().BackgroundRun(); got != want {
		t.Errorf("the shell reports background running %v, want %v", got, want)
	}
}

// TestSetupWizardPlansStepSeparatesSubscriptionsAndAPIKeys proves the plans
// step offers the scheme subscription form and the API key form, which carries
// the Magpie gateway, as their own sections instead of one mixed import form.
func TestSetupWizardPlansStepSeparatesSubscriptionsAndAPIKeys(t *testing.T) {
	model, tt := newTestWindow(t)
	model.OpenOnboarding()
	press(t, tt, "Next")
	if got := model.wizardSnapshot(); got.Step != app.OnboardingStepSubscriptions {
		t.Fatalf("after Next the wizard is at %q, want the plans step", got.Step)
	}
	if !hasUpperText(tt.Texts(), "SUBSCRIPTIONS") {
		t.Errorf("plans step has no Subscriptions section heading: %q", tt.Texts())
	}
	if !hasUpperText(tt.Texts(), "API KEYS") {
		t.Errorf("plans step has no API Keys section heading: %q", tt.Texts())
	}
	for _, want := range []string{"OpenCode Go", "Command Code", "OpenKodo", "Copilot", "Magpie", "OpenAI", "Anthropic", "DeepSeek"} {
		if !tt.HasText(want) {
			t.Errorf("plans step does not offer vendor %q: %q", want, tt.Texts())
		}
	}
	if got := model.registry.subVendor.Peek(); got != "opencode-go" {
		t.Errorf("wizard subscriptions form vendor = %q, want opencode-go", got)
	}
	if got := model.registry.keyVendor.Peek(); got != "openai" {
		t.Errorf("wizard API key form vendor = %q, want openai", got)
	}
	reveal(t, tt, "Setup wizard body", "Save the API key")
	press(t, tt, "Save the API key")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "honeycombd is not connected") {
		t.Errorf("api key save notice = %q, want the not connected explanation", got)
	}
}
