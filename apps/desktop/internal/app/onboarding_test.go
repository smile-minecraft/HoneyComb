package app

import (
	"errors"
	"strings"
	"testing"
)

func TestOnboardingStateMachineWalksTheFourSteps(t *testing.T) {
	controller := NewOnboardingController(nil)
	if controller.Completed() {
		t.Fatal("a new wizard starts incomplete")
	}
	snapshot := controller.Open()
	if !snapshot.Open || snapshot.Index != 0 || snapshot.Step != OnboardingStepServices {
		t.Fatalf("Open returned %+v, want the services page", snapshot)
	}
	if snapshot.Total != 4 || len(snapshot.Steps) != 4 {
		t.Fatalf("the wizard must have four pages, got %d and %d", snapshot.Total, len(snapshot.Steps))
	}
	wantedOrder := []OnboardingStep{
		OnboardingStepServices,
		OnboardingStepSubscriptions,
		OnboardingStepAgents,
		OnboardingStepAppearance,
	}
	for i, step := range wantedOrder {
		if snapshot.Steps[i].ID != step {
			t.Fatalf("page %d is %q, want %q", i, snapshot.Steps[i].ID, step)
		}
		if strings.TrimSpace(snapshot.Steps[i].Title) == "" || strings.TrimSpace(snapshot.Steps[i].Summary) == "" {
			t.Fatalf("page %q must carry a title and a summary", step)
		}
		if snapshot.Steps[i].Current != (i == 0) {
			t.Fatalf("only the first page is current, got %+v", snapshot.Steps[i])
		}
	}

	snapshot = controller.Next()
	if snapshot.Step != OnboardingStepSubscriptions || snapshot.Index != 1 {
		t.Fatalf("the second page must be the subscription and model page, got %+v", snapshot)
	}
	if !snapshot.Steps[0].Toured || snapshot.Steps[1].Toured {
		t.Fatalf("pages behind the wizard count as toured, got %+v", snapshot.Steps)
	}
	snapshot = controller.Next()
	if snapshot.Step != OnboardingStepAgents || snapshot.Index != 2 {
		t.Fatalf("the third page must detect the agents, got %+v", snapshot)
	}
	snapshot = controller.Next()
	if snapshot.Step != OnboardingStepAppearance || snapshot.Index != 3 {
		t.Fatalf("the fourth page must be the appearance page, got %+v", snapshot)
	}
	if controller.Step() != OnboardingStepAppearance {
		t.Fatalf("Step = %q, want %q", controller.Step(), OnboardingStepAppearance)
	}
	snapshot = controller.Prev()
	if snapshot.Step != OnboardingStepAgents || snapshot.Index != 2 {
		t.Fatalf("Prev must step back one page, got %+v", snapshot)
	}
	for i := 0; i < 4; i++ {
		snapshot = controller.Prev()
	}
	if snapshot.Index != 0 || snapshot.Step != OnboardingStepServices {
		t.Fatalf("Prev must stop at the first page, got %+v", snapshot)
	}
	if controller.Completed() {
		t.Fatal("walking the pages without finishing keeps the wizard incomplete")
	}

	if _, err := controller.GoTo(OnboardingStepAppearance); err != nil {
		t.Fatalf("GoTo(appearance) failed: %v", err)
	}
	if controller.Step() != OnboardingStepAppearance {
		t.Fatalf("GoTo left the wizard on %q", controller.Step())
	}
	if _, err := controller.GoTo(OnboardingStep("bee-facts")); !errors.Is(err, ErrUnknownOnboardingStep) {
		t.Fatalf("GoTo with an unknown page returned %v, want %v", err, ErrUnknownOnboardingStep)
	}
	snapshot = controller.Complete()
	if snapshot.Open || !snapshot.Completed {
		t.Fatalf("Complete must close the wizard and mark it done, got %+v", snapshot)
	}
	if snapshot.Step != OnboardingStepAppearance {
		t.Fatalf("Complete must show the last page, got %q", snapshot.Step)
	}
	if !controller.Completed() {
		t.Fatal("the wizard must report itself completed")
	}
}

func TestOnboardingNextOnTheLastPageCompletesTheWizard(t *testing.T) {
	controller := NewOnboardingController(nil)
	controller.Open()
	if _, err := controller.GoTo(OnboardingStepAppearance); err != nil {
		t.Fatalf("GoTo(appearance) failed: %v", err)
	}
	snapshot := controller.Next()
	if snapshot.Open || !snapshot.Completed {
		t.Fatalf("Next on the last page must finish the wizard, got %+v", snapshot)
	}
}

func TestOnboardingSkipCountsAsCompleted(t *testing.T) {
	controller := NewOnboardingController(nil)
	controller.Open()
	controller.Next()
	snapshot := controller.Skip()
	if snapshot.Open || !snapshot.Completed || !snapshot.Skipped {
		t.Fatalf("Skip must close the wizard and mark it skipped, got %+v", snapshot)
	}
	if snapshot.Step != OnboardingStepSubscriptions {
		t.Fatalf("Skip must not move the page, got %q", snapshot.Step)
	}
	if !controller.Skipped() || !controller.Completed() {
		t.Fatal("a skipped wizard counts as completed")
	}
	reopened := controller.Open()
	if reopened.Skipped || reopened.Index != 0 || !reopened.Open {
		t.Fatalf("a rerun starts from the first page, got %+v", reopened)
	}
}

func TestOnboardingCloseAndSubscribe(t *testing.T) {
	controller := NewOnboardingController(nil)
	seen := 0
	controller.Subscribe(func(OnboardingSnapshot) { seen++ })
	controller.Open()
	controller.Close()
	if seen != 2 {
		t.Fatalf("every state change must notify the listener, got %d notifications", seen)
	}
	if controller.IsOpen() {
		t.Fatal("Close must hide the wizard")
	}
	if controller.Completed() {
		t.Fatal("closing the wizard is not completing it")
	}
}

func TestOnboardingResetClearsTheFlags(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.CompleteOnboarding(); err != nil {
		t.Fatalf("CompleteOnboarding failed: %v", err)
	}
	if err := shell.ResetOnboarding(); err != nil {
		t.Fatalf("ResetOnboarding failed: %v", err)
	}
	if shell.Settings().OnboardingCompleted() {
		t.Fatal("ResetOnboarding must clear the persisted flag")
	}
	if shell.Onboarding().Completed() || shell.Onboarding().Skipped() {
		t.Fatal("ResetOnboarding must clear the wizard state")
	}
}

func TestShellOpensTheWizardOnACleanInstallAndRemembersCompletion(t *testing.T) {
	shell := newTestShell(t)
	wizard := shell.Onboarding()
	if !wizard.IsOpen() {
		t.Fatal("a fresh install must open the welcome wizard")
	}
	snapshot := wizard.Snapshot()
	if snapshot.Step != OnboardingStepServices {
		t.Fatalf("the wizard must start on the services page, got %q", snapshot.Step)
	}
	if snapshot.Completed {
		t.Fatal("the wizard must not report itself completed on a fresh install")
	}
	if err := shell.CompleteOnboarding(); err != nil {
		t.Fatalf("CompleteOnboarding failed: %v", err)
	}
	if wizard.IsOpen() {
		t.Fatal("completing the wizard must close it")
	}
	if err := shell.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	if reopened.Onboarding().IsOpen() {
		t.Fatal("a completed wizard must stay closed on the next start")
	}
	if !reopened.Onboarding().Completed() {
		t.Fatal("the completion flag must survive a restart")
	}
	rerun := reopened.OpenOnboarding()
	if !rerun.Open || rerun.Index != 0 {
		t.Fatalf("the onboarding command must reopen the wizard from the first page, got %+v", rerun)
	}
}

func TestOnboardingControllerDirectSkipPersistsImmediately(t *testing.T) {
	shell := newTestShell(t)
	if !shell.Onboarding().IsOpen() {
		t.Fatal("fresh install must open onboarding")
	}
	// Calling Skip directly on OnboardingController must persist without needing Shutdown.
	shell.Onboarding().Skip()
	cfg, err := LoadConfig(shell.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after direct Skip failed: %v", err)
	}
	if !cfg.Settings.OnboardingCompleted {
		t.Fatal("direct Onboarding().Skip() did not persist onboardingCompleted to disk")
	}
}
