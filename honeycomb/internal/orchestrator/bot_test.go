package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestBotPromptOpensOneSessionAndServesTurns pins that an L1 bot keeps one
// provider session between messages: the second turn must not open a second
// session, and the bot sleeps in the idle state after answering.
func TestBotPromptOpensOneSessionAndServesTurns(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	first, err := bot.Prompt(ctx, "what is the state of proj-1?")
	if err != nil {
		t.Fatalf("Prompt() = %v", err)
	}
	if first.SessionID == "" {
		t.Fatal("Prompt() reported no session id")
	}
	if first.ResumeMode != "" {
		t.Errorf("ResumeMode of the first turn = %q, want none", first.ResumeMode)
	}
	second, err := bot.Prompt(ctx, "and the ready work?")
	if err != nil {
		t.Fatalf("Prompt() = %v", err)
	}
	if second.SessionID != first.SessionID {
		t.Errorf("second turn session = %q, want %q", second.SessionID, first.SessionID)
	}

	status, err := bot.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.SessionOpens != 1 || status.Prompts != 2 || status.Resumes != 0 {
		t.Errorf("status = %+v, want one session, two prompts and no resume", status)
	}
	if status.State != BotStateIdle {
		t.Errorf("State = %q, want %q", status.State, BotStateIdle)
	}
	if status.ConsecutiveFailures != 0 || status.LastError != "" {
		t.Errorf("status = %+v, want a clean failure record", status)
	}

	host, built := env.hosts.latest()
	if built != 1 {
		t.Errorf("opened %d session hosts, want 1", built)
	}
	prompts, texts := host.promptCounts()
	if prompts != 2 {
		t.Errorf("host served %d prompts, want 2", prompts)
	}
	if len(texts) != 2 || !strings.Contains(texts[0], "proj-1") {
		t.Errorf("host prompts = %v, want the caller text first", texts)
	}
}

// TestBotPromptRejectsEmptyText keeps a bot from spending a turn on nothing.
func TestBotPromptRejectsEmptyText(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	if _, err := env.bot("work").Prompt(ctx, "   "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Prompt() error = %v, want %v", err, ErrInvalidConfig)
	}
}

// TestBotReconnectResumesSessionThroughSessionLoad pins the disconnect path of a
// provider that supports session/load: the bot rebuilds the session in place,
// counts the failure and keeps serving on the resumed session.
func TestBotReconnectResumesSessionThroughSessionLoad(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	first, err := bot.Prompt(ctx, "first")
	if err != nil {
		t.Fatalf("Prompt() = %v", err)
	}
	host, _ := env.hosts.latest()
	host.setFailPrompt(1)

	if _, err := bot.Prompt(ctx, "second"); !errors.Is(err, ErrSessionUnavailable) {
		t.Fatalf("Prompt() error = %v, want %v", err, ErrSessionUnavailable)
	}

	status, err := bot.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.Resumes != 1 {
		t.Errorf("Resumes = %d, want 1", status.Resumes)
	}
	if status.ResumeMode != acp.ResumeModeSessionLoad {
		t.Errorf("ResumeMode = %q, want %q", status.ResumeMode, acp.ResumeModeSessionLoad)
	}
	if status.ConsecutiveFailures != 1 {
		t.Errorf("ConsecutiveFailures = %d, want 1", status.ConsecutiveFailures)
	}
	if status.State != BotStateIdle {
		t.Errorf("State = %q, want %q after a successful resume", status.State, BotStateIdle)
	}
	if status.SessionID != first.SessionID {
		t.Errorf("SessionID = %q, want the resumed %q", status.SessionID, first.SessionID)
	}

	resumed, err := bot.Prompt(ctx, "third")
	if err != nil {
		t.Fatalf("Prompt() = %v", err)
	}
	if resumed.ResumeMode != acp.ResumeModeSessionLoad {
		t.Errorf("ResumeMode = %q, want the resumed session", resumed.ResumeMode)
	}
	after, err := bot.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if after.ConsecutiveFailures != 0 {
		t.Errorf("ConsecutiveFailures = %d, want a clean record after a successful turn", after.ConsecutiveFailures)
	}
	if after.Prompts != 2 {
		t.Errorf("Prompts = %d, want 2", after.Prompts)
	}
	restarted, built := env.hosts.latest()
	if built != 2 {
		t.Errorf("built %d session hosts, want the original and the restarted one", built)
	}
	if opened, loads := restarted.sessionCounts(); opened != 0 || loads != 1 {
		t.Errorf("restarted host opened %d sessions and loaded %d, want the resume to load one session without opening another", opened, loads)
	}
}

// TestBotReconnectUsesHandoffSummaryWhenSessionLoadIsUnsupported pins the other
// resume path of acp.ResumeSession: a provider without session/load is handed the
// rendered handoff summary, and the resumed session continues the same goal.
func TestBotReconnectUsesHandoffSummaryWhenSessionLoadIsUnsupported(t *testing.T) {
	env := newTestEnv(t, nil)
	env.hosts.build = func(int) *fakeHost { return newFakeHost("handoff-host", false) }
	ctx := testContext(t)
	bot := env.bot("work")

	if _, err := bot.Prompt(ctx, "first"); err != nil {
		t.Fatalf("Prompt() = %v", err)
	}
	host, _ := env.hosts.latest()
	host.setFailPrompt(1)

	if _, err := bot.Prompt(ctx, "second"); !errors.Is(err, ErrSessionUnavailable) {
		t.Fatalf("Prompt() error = %v, want %v", err, ErrSessionUnavailable)
	}

	status, err := bot.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.Resumes != 1 {
		t.Errorf("Resumes = %d, want 1", status.Resumes)
	}
	if status.ResumeMode != acp.ResumeModeHandoff {
		t.Errorf("ResumeMode = %q, want %q", status.ResumeMode, acp.ResumeModeHandoff)
	}
	restarted, built := env.hosts.latest()
	if built != 2 {
		t.Fatalf("built %d session hosts, want the original and the restarted one", built)
	}
	summary := restarted.handoff()
	if !strings.Contains(summary, "Handoff Summary") {
		t.Fatalf("handoff prompt = %q, want the rendered handoff summary", summary)
	}
	if !strings.Contains(summary, "keep work moving") {
		t.Errorf("handoff prompt = %q, want the bot goal", summary)
	}
}

// TestBotRaisesOneSystemAlertAfterThreeConsecutiveFailures pins the alert
// threshold: three failed message attempts stay quiet, the fourth raises one
// system alert and the bot reports itself degraded.
func TestBotRaisesOneSystemAlertAfterThreeConsecutiveFailures(t *testing.T) {
	env := newTestEnv(t, nil)
	env.hosts.build = func(int) *fakeHost {
		host := newFakeHost("broken-host", true)
		host.setFailPrompt(1)
		host.setFailLoad(1)
		return host
	}
	ctx := testContext(t)
	bot := env.bot("work")

	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := bot.Prompt(ctx, "ping"); !errors.Is(err, ErrSessionUnavailable) {
			t.Fatalf("attempt %d: Prompt() error = %v, want %v", attempt, err, ErrSessionUnavailable)
		}
		status, err := bot.Status(ctx)
		if err != nil {
			t.Fatalf("Status() = %v", err)
		}
		if status.ConsecutiveFailures != attempt {
			t.Fatalf("attempt %d: ConsecutiveFailures = %d, want %d", attempt, status.ConsecutiveFailures, attempt)
		}
		if alerts := env.sup.AlertsByKind(EventBotSessionAlert); len(alerts) != 0 {
			t.Fatalf("attempt %d: raised %d alerts, want none below the threshold", attempt, len(alerts))
		}
	}

	if _, err := bot.Prompt(ctx, "ping"); !errors.Is(err, ErrSessionUnavailable) {
		t.Fatalf("fourth attempt: Prompt() error = %v, want %v", err, ErrSessionUnavailable)
	}
	alerts := env.sup.AlertsByKind(EventBotSessionAlert)
	if len(alerts) != 1 {
		t.Fatalf("fourth attempt raised %d alerts, want exactly one", len(alerts))
	}
	alert := alerts[0]
	if alert.Severity != SeverityCritical {
		t.Errorf("Severity = %q, want %q", alert.Severity, SeverityCritical)
	}
	if alert.DomainID != "work" {
		t.Errorf("DomainID = %q, want work", alert.DomainID)
	}
	if !strings.Contains(alert.Message, "4 times in a row") {
		t.Errorf("Message = %q, want the failure count", alert.Message)
	}
	if env.events.count(EventBotSessionAlert) != 1 {
		t.Errorf("published %d session alerts, want 1", env.events.count(EventBotSessionAlert))
	}

	status, err := bot.Status(ctx)
	if err != nil {
		t.Fatalf("Status() = %v", err)
	}
	if status.State != BotStateDegraded {
		t.Errorf("State = %q, want %q", status.State, BotStateDegraded)
	}
	if status.Alerts != 1 {
		t.Errorf("Alerts = %d, want 1", status.Alerts)
	}
	if !strings.Contains(status.LastError, "reconnect") {
		t.Errorf("LastError = %q, want the failed reconnect", status.LastError)
	}

	// A further failure must not repeat the alert: one streak, one alert.
	if _, err := bot.Prompt(ctx, "ping"); !errors.Is(err, ErrSessionUnavailable) {
		t.Fatalf("fifth attempt: Prompt() error = %v, want %v", err, ErrSessionUnavailable)
	}
	if got := len(env.sup.AlertsByKind(EventBotSessionAlert)); got != 1 {
		t.Errorf("alerts after a fifth failure = %d, want the same single alert", got)
	}
}

// TestBotRefusesPromptWhileKillSwitchEngaged pins that an L1 turn is refused, and
// no provider session is opened, while the workspace switch is engaged. Resetting
// the switch makes the bot usable again.
func TestBotRefusesPromptWhileKillSwitchEngaged(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")

	canceled := env.sup.KillSwitch().Engage("operator", "stop the workspace")
	if canceled != 0 {
		t.Errorf("Engage() canceled %d executions, want 0 on an idle tree", canceled)
	}
	if _, err := bot.Prompt(ctx, "hello"); !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("Prompt() error = %v, want %v", err, ErrKillSwitchEngaged)
	}
	if _, built := env.hosts.latest(); built != 0 {
		t.Errorf("opened %d session hosts while engaged, want none", built)
	}

	env.sup.KillSwitch().Reset("operator", "resume")
	if _, err := bot.Prompt(ctx, "hello"); err != nil {
		t.Fatalf("Prompt() after Reset() = %v", err)
	}
	if _, built := env.hosts.latest(); built != 1 {
		t.Errorf("opened %d session hosts after Reset(), want 1", built)
	}
}

// TestReadOnlyRoleGuardRejectsMutatingRoles pins the read-only policy of the bot
// tier: the capability broker decides which roles are read-only, and the
// escalation path refuses every role that may write.
func TestReadOnlyRoleGuardRejectsMutatingRoles(t *testing.T) {
	cases := []struct {
		role    string
		wantErr bool
	}{
		{role: protocol.RunRoleBot},
		{role: protocol.RunRoleReviewer},
		{role: protocol.RunRoleWorker, wantErr: true},
		{role: protocol.RunRoleLead, wantErr: true},
	}
	for _, tc := range cases {
		err := assertReadOnlyRole(tc.role)
		if tc.wantErr {
			if !errors.Is(err, ErrReadOnlyRole) {
				t.Errorf("assertReadOnlyRole(%q) = %v, want %v", tc.role, err, ErrReadOnlyRole)
			}
			continue
		}
		if err != nil {
			t.Errorf("assertReadOnlyRole(%q) = %v, want nil", tc.role, err)
		}
	}
}

// TestSupervisorRequiresSessionHostsForBots pins that a configured bot without a
// session host factory is refused instead of failing on its first message.
func TestSupervisorRequiresSessionHostsForBots(t *testing.T) {
	_, err := NewSupervisor(nil, Config{
		Work: newFakeWork(),
		Bots: []BotConfig{{DomainID: "work", ProviderID: "fake"}},
	})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewSupervisor() error = %v, want %v", err, ErrInvalidConfig)
	}
}

// TestSupervisorRequiresWorkStore pins that a tree without a work store is
// refused: the escalation path has nowhere to draft a plan.
func TestSupervisorRequiresWorkStore(t *testing.T) {
	if _, err := NewSupervisor(nil, Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewSupervisor() error = %v, want %v", err, ErrInvalidConfig)
	}
}

// TestSupervisorCloseIsIdempotent pins that a closed tree refuses further work
// and that a second Close reports nil.
func TestSupervisorCloseIsIdempotent(t *testing.T) {
	env := newTestEnv(t, nil)
	ctx := testContext(t)
	bot := env.bot("work")
	if err := env.sup.Close(ctx); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := env.sup.Close(ctx); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	if _, err := bot.Prompt(ctx, "hello"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Prompt() after Close() = %v, want %v", err, ErrClosed)
	}
}
