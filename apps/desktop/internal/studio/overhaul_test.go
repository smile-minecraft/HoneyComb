package studio

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestMultiLanguageLiveSwitchingAndPersistence(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()

	// Open Settings -> General and switch to Traditional Chinese.
	model.openSettingsPage(settingsTabGeneral)
	tt.Frame()
	if !tt.HasText("Language") {
		t.Fatalf("expected Language heading in General settings, got %q", tt.Texts())
	}

	press(t, tt, "Language zh-TW")
	tt.Frame()

	if got := model.Shell().Locale(); got != string(i18n.LocaleZhTW) {
		t.Fatalf("Shell().Locale() = %q, want %q", got, i18n.LocaleZhTW)
	}
	for _, want := range []string{"顯示語言", "一般", "外觀", "蜂巢狀態", "任務看板", "用量"} {
		if !tt.HasText(want) {
			t.Errorf("expected translated zh-TW text %q after language switch", want)
		}
	}

	// Switch to Japanese and verify live update.
	press(t, tt, "Language ja")
	tt.Frame()
	if got := model.Shell().Locale(); got != string(i18n.LocaleJA) {
		t.Fatalf("Shell().Locale() = %q, want %q", got, i18n.LocaleJA)
	}
	if !tt.HasText("表示言語") || !tt.HasText("使用量") {
		t.Errorf("expected Japanese UI labels after switch to ja, got %q", tt.Texts())
	}

	// Switch back to English cleanly.
	press(t, tt, "Language en")
	tt.Frame()
	if !tt.HasText("Hex Map") || !tt.HasText("Usage") {
		t.Errorf("expected English labels restored after switch to en")
	}
}

func TestInlinePlanCardAndOneClickLeadDispatch(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation) = %v", err)
	}
	tt.Frame()

	plans := model.activeConversationPlans()
	if len(plans) == 0 {
		t.Fatal("expected demo conversation to project at least one active plan")
	}
	plan := plans[0]
	if plan.OpenCount == 0 {
		t.Fatalf("expected demo plan to have open subtasks before dispatch, got %+v", plan)
	}

	// Inline plan card and primary Run plan button must be visible inside conversation.
	if _, ok := tt.Find("Plan card " + plan.ID); !ok {
		t.Fatalf("inline Plan card %q not found in conversation stream", plan.ID)
	}
	if !tt.HasText("In progress") {
		t.Fatal("running plan must show progress")
	}
	press(t, tt, "Toggle subtasks "+plan.ID)
	if _, ok := tt.Find("Run plan " + plan.ID); !ok {
		t.Fatalf("Run plan button for %q not found in conversation stream", plan.ID)
	}

	// Click Run plan: lead takes over and auto-dispatches every open subtask.
	press(t, tt, "Run plan "+plan.ID)
	tt.Frame()

	updated := model.activeConversationPlans()
	if len(updated) == 0 || updated[0].OpenCount != 0 {
		t.Fatalf("expected all open subtasks dispatched after Run plan, got %+v", updated)
	}
	if !tt.HasText("Lead orchestrating") {
		t.Errorf("expected Lead orchestrating status after dispatch")
	}

	// Verify the Hex Map also received active subagent AI-girls for dispatched tasks.
	hexSnap := model.Shell().Stage().HexMap().Snapshot()
	activeWithModels := 0
	for _, tile := range hexSnap.Tiles {
		if tile.Bee != nil && tile.Bee.Model != "" {
			activeWithModels++
		}
	}
	if activeWithModels < 5 {
		t.Errorf("expected dispatched subagents with models on Hex Map, got %d", activeWithModels)
	}
}

func TestUsagePageRendersProvidersAndMonthlySubscriptionWindow(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()

	// Click Usage in sidebar overview.
	press(t, tt, "Usage")
	tt.Frame()

	if !model.usagePageOpen.Peek() {
		t.Fatal("Usage page did not open after clicking sidebar Usage row")
	}
	for _, want := range []string{"Claude", "OpenCode", "Go monthly", "Monthly", "left"} {
		if !tt.HasText(want) {
			t.Errorf("Usage page missing %q (texts: %q)", want, tt.Texts())
		}
	}

	// Closing the centered Usage modal via its close control restores the stage cleanly.
	press(t, tt, "Close usage")
	tt.Frame()
	if model.usagePageOpen.Peek() {
		t.Error("Usage modal stayed open after clicking Close usage")
	}
	press(t, tt, "Hex Map")
	tt.Frame()
	if model.usagePageOpen.Peek() {
		t.Error("Usage modal stayed open after selecting Hex Map")
	}
}

func TestMonthlySubscriptionPlanAutomaticallyGetsMonthlyWindow(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	snap := protocol.UsageAndContextSnapshot{
		SessionID: "s1",
		ProjectID: "p1",
		Context:   protocol.ContextThreshold{UsedTokens: 1000, MaxTokens: 100000, Percent: 1},
		Quotas: []protocol.QuotaBucket{
			{Provider: "opencode", Label: "Go session", Window: protocol.QuotaWindowFiveHour, Used: 20, Limit: 100, Percent: 20},
		},
		UpdatedAt: now,
	}
	plans := []daemonlink.SubscriptionPlan{
		{ID: "sub-1", Name: "OpenCode Go", Kind: "opencodego", AuthType: daemonlink.AuthTypeSubscription, Enabled: true},
		{ID: "sub-2", Name: "Command Code", Kind: "commandcode", AuthType: daemonlink.AuthTypeSubscription, Enabled: true},
	}

	groups := buildUsageProviderGroups(snap, true, plans, now, func(key string) string { return key })
	if len(groups) < 2 {
		t.Fatalf("expected at least 2 provider groups, got %d", len(groups))
	}
	for _, g := range groups {
		foundMonthly := false
		for _, b := range g.Buckets {
			if b.Window == protocol.QuotaWindowMonthly {
				foundMonthly = true
				if b.ResetAt == nil || !b.ResetAt.After(now) {
					t.Errorf("provider %s monthly window missing future ResetAt", g.ProviderID)
				}
			}
		}
		if !foundMonthly {
			t.Errorf("monthly subscription provider %s did not receive a Monthly quota window", g.ProviderID)
		}
	}
}

func TestHexMascotFrameAndBudgetHelpers(t *testing.T) {
	lead := protocol.WorkBeeInstance{
		RunID:          "run-lead",
		Name:           "Gemini Lead",
		Role:           protocol.RunRoleLead,
		Model:          "gemini-4-hydrogen",
		Status:         protocol.WorkBeeStatusRunning,
		ContextPercent: 44,
		Steps:          12,
		MaxSteps:       40,
		Action:         "thinking",
		IsLead:         true,
	}
	if kind := assets.DetectMascot(lead.Model); kind != assets.MascotGemini {
		t.Errorf("DetectMascot(lead) = %q, want gemini", kind)
	}
	if svg := mascotSVG(assets.MascotGemini, assets.ActionThinking, 1); svg == nil {
		t.Fatal("mascotSVG returned nil for Gemini thinking frame")
	}
	if f := mascotFrameFor(lead, 900, true); f != 0 {
		t.Errorf("reduced motion frame = %d, want 0", f)
	}
	ratio, label, ok := beeBudgetRatio(lead)
	if !ok || label != "44%" || ratio < 0.43 || ratio > 0.45 {
		t.Errorf("beeBudgetRatio(lead) = (%v, %q, %v), want (~0.44, 44%%, true)", ratio, label, ok)
	}

	stepOnly := protocol.WorkBeeInstance{
		RunID:    "run-steps",
		Steps:    15,
		MaxSteps: 30,
		Status:   protocol.WorkBeeStatusRunning,
	}
	ratio, label, ok = beeBudgetRatio(stepOnly)
	if !ok || label != "15/30" || ratio < 0.49 || ratio > 0.51 {
		t.Errorf("beeBudgetRatio(stepOnly) = (%v, %q, %v), want (0.5, 15/30, true)", ratio, label, ok)
	}
}

func TestHexMapRendersAnimatedMascotsAtNarrowAndLaptopSizes(t *testing.T) {
	for _, size := range []ui.Size{{Width: 960, Height: 640}, {Width: 1440, Height: 900}} {
		model, tt := sizedWindow(t, size.Width, size.Height)
		if err := model.ShowView(stage.ViewHexMap); err != nil {
			t.Fatalf("ShowView(hex_map) = %v", err)
		}
		tt.Frame()
		// Open a hex popover and verify Model + Context + Steps telemetry rows appear cleanly without density jargon.
		if !model.Shell().Stage().HexMap().SelectWork("native-window") {
			t.Fatal("SelectWork(native-window) failed")
		}
		model.refresh()
		tt.Frame()
		for _, banned := range []string{"COMPACT", "INLINE", "SURFACE", "No WorkBee GenUI actions"} {
			if tt.HasText(banned) {
				t.Errorf("hex popover at %vx%v leaked banned UI text %q", size.Width, size.Height, banned)
			}
		}
		if !tt.HasText("gemini-4-hydrogen") || !tt.HasText("44%") {
			t.Errorf("hex popover missing live model/context telemetry at %vx%v (texts: %q)", size.Width, size.Height, tt.Texts())
		}
	}
}
