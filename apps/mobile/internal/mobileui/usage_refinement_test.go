package mobileui

import (
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestUsageHidesMetersWithoutCapacity checks that an empty usage state shows no
// fake progress and does not place a context meter on the Usage page.
func TestUsageHidesMetersWithoutCapacity(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.wantText("No quota reported yet.")
	h.wantNoText("0 of 0 tokens")
	h.wantNoText("Prune at 0%")
	h.wantNoText("compact at 0%")
	if _, ok := h.tt.Find("Context bar"); ok {
		t.Fatal("Context bar should not appear on the Usage page")
	}
}

// TestUsageQuotaWithoutLimitHidesTrack checks that a bucket without a limit
// shows no track and no percentage.
func TestUsageQuotaWithoutLimitHidesTrack(t *testing.T) {
	h := newHarness(t)
	snapshot := testUsageSnapshot()
	snapshot.Quotas = []protocol.QuotaBucket{{
		Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour,
		Used: 0, Limit: 0, Percent: 0, PaceMarkerPercent: 0,
	}}
	h.apply(app.KindUsageUpdated, snapshot)
	h.selectTab(app.TabUsage)
	h.wantText("Claude Max")
	h.wantText(UsageNoQuotaCapacity)
	h.wantNoText("0 of 0")
}

// TestUsageMarksOverLimitAndAheadOfPace checks that a bucket past its limit is
// called out and that an ahead-of-pace bucket keeps its pace note.
func TestUsageMarksOverLimitAndAheadOfPace(t *testing.T) {
	h := newHarness(t)
	snapshot := testUsageSnapshot()
	snapshot.Quotas = []protocol.QuotaBucket{
		{Provider: "openai", Label: "Codex Pro", Window: protocol.QuotaWindowDaily, Used: 120, Limit: 100, Percent: 100, PaceMarkerPercent: 60},
		{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour, Used: 88, Limit: 100, Percent: 88, PaceMarkerPercent: 60},
	}
	h.apply(app.KindUsageUpdated, snapshot)
	h.selectTab(app.TabUsage)
	h.wantText("120 of 100")
	h.wantText(UsageOverLimitLabel)
	h.wantText("88 of 100, ahead of pace")
}

// TestUsageOfflineNotice checks that the meters say when the broker is offline.
func TestUsageOfflineNotice(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.wantText(UsageOfflineNotice)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(UsageOfflineNotice)
}

// TestUsageTabletKeepsOneColumn checks that the tablet Usage page shows only
// quota meters in a single centred column, while the kill switch lives in the
// Settings sheet.
func TestUsageTabletKeepsOneColumn(t *testing.T) {
	h := newHarness(t)
	h.tt.Resize(768, 1024)
	h.apply(app.KindUsageUpdated, testUsageSnapshot())
	h.selectTab(app.TabUsage)
	h.wantText("Claude Max")
	h.wantNoText("Kill switch")
	h.wantNoText("Accent colour")
	if _, ok := h.tt.Find("Context bar"); ok {
		t.Fatal("Context bar should not appear on the tablet Usage page")
	}
	h.click("Settings")
	h.wantText("Kill switch")
	h.wantText("Accent colour")
	card, ok := h.tt.Find("Kill switch card")
	if !ok {
		t.Fatal("settings sheet has no kill switch card")
	}
	if card.W <= 0 {
		t.Fatalf("kill switch card %v has empty width", card)
	}
}

// TestUsageBarsWearTheWideMeasure checks that the context and quota bars keep
// the wide, solid measure of the desktop Studio on phones and tablets alike.
func TestUsageBarsWearTheWideMeasure(t *testing.T) {
	cases := []struct {
		name          string
		width, height float32
		want          float32
	}{
		{"phone", phoneWidth, phoneHeight, usageBarHeightPhone},
		{"tablet", 768, 1024, usageBarHeightTablet},
		{"tablet-wide", 1024, 768, usageBarHeightTablet},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.tt.Resize(tc.width, tc.height)
			h.apply(app.KindUsageUpdated, testUsageSnapshot())
			h.selectTab(app.TabUsage)
			for _, label := range []string{"Quota bar anthropic Claude Max 5h", "Quota bar openai Codex Pro daily"} {
				bar, ok := h.tt.Find(label)
				if !ok {
					t.Fatalf("%s missing; texts %q", label, h.tt.Texts())
				}
				if bar.H != tc.want {
					t.Fatalf("%s is %g tall, want %g", label, bar.H, tc.want)
				}
				if bar.W < 240 {
					t.Fatalf("%s is %g wide, want a wide bar across the measure", label, bar.W)
				}
				if bar.X < 0 || bar.X+bar.W > tc.width+.5 {
					t.Fatalf("%s at %v overflows the %g wide window", label, bar, tc.width)
				}
			}
			if _, ok := h.tt.Find("Context bar"); ok {
				t.Fatal("Context bar should not appear on the Usage page")
			}
		})
	}
}

// TestUsageBarsDrawInEveryTheme checks that the bold bars, their threshold
// marks and the reset pill inside them paint in every builtin palette, on a
// phone and on a tablet.
func TestUsageBarsDrawInEveryTheme(t *testing.T) {
	for _, pal := range BuiltinPalettes() {
		for _, size := range []struct {
			name          string
			width, height float32
			want          float32
		}{
			{"phone", phoneWidth, phoneHeight, usageBarHeightPhone},
			{"tablet", 768, 1024, usageBarHeightTablet},
		} {
			t.Run(pal.ID+"/"+size.name, func(t *testing.T) {
				h := newHarness(t)
				theme, err := app.NewTheme(pal)
				if err != nil {
					t.Fatalf("NewTheme: %v", err)
				}
				if err := h.model.ApplyTheme(theme); err != nil {
					t.Fatalf("ApplyTheme: %v", err)
				}
				h.tt.Resize(size.width, size.height)
				h.apply(app.KindUsageUpdated, testUsageSnapshot())
				h.selectTab(app.TabUsage)
				h.tt.Frame()
				bar, ok := h.tt.Find("Quota bar anthropic Claude Max 5h")
				if !ok {
					t.Fatalf("quota bar missing; texts %q", h.tt.Texts())
				}
				if bar.H != size.want {
					t.Fatalf("quota bar is %g tall, want %g", bar.H, size.want)
				}
				if bar.X < 0 || bar.X+bar.W > size.width+.5 {
					t.Fatalf("quota bar %v overflows the %g wide window", bar, size.width)
				}
				h.wantText("88 of 100")
			})
		}
	}
}

// TestUsageUsesProviderBrandColorsAndShowsResetBadge checks that each provider
// renders in its brand token independently of status tokens,
// red past 100%, and that the reset badge sits cleanly beside the percentage.
func TestUsageUsesProviderBrandColorsAndShowsResetBadge(t *testing.T) {
	if got := quotaFill(app.QuotaMeter{Provider: "anthropic", Percent: 42}); got != "provider.claude" {
		t.Fatalf("anthropic quota fill = %s, want %s", got, "provider.claude")
	}
	if got := quotaFill(app.QuotaMeter{Provider: "openai", OverPace: true, Percent: 88}); got != "provider.codex" {
		t.Fatalf("openai quota fill = %s, want %s", got, "provider.codex")
	}
	if got := quotaFill(app.QuotaMeter{Provider: "google", Percent: 35}); got != "provider.gemini" {
		t.Fatalf("google quota fill = %s, want %s", got, "provider.gemini")
	}
	if got := quotaInk(app.QuotaMeter{Provider: "openai", OverPace: true, Percent: 100, Text: app.TokenTextPrimary}); got != app.TokenSignalRed {
		t.Fatalf("over-limit quota ink = %s, want %s", got, app.TokenSignalRed)
	}
	h := newHarness(t)
	h.tt.Resize(1024, 768)
	h.model.SetLink(LinkState{Online: true, Label: "hive.ts.net"})
	h.apply(app.KindUsageUpdated, testUsageSnapshot())
	h.selectTab(app.TabUsage)
	h.wantText("3h")
	h.wantText("58% left")
	h.wantText("12% left")
	// On tablet, the broker endpoint appears once in the bottom-left footer.
	count := 0
	for _, txt := range h.tt.Texts() {
		if txt == "hive.ts.net" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("hive.ts.net appeared %d times on tablet, want 1", count)
	}
}

// TestCompactResetBadgeFormats checks the compact countdown a quota bar carries
// inside its reset pill.
func TestCompactResetBadgeFormats(t *testing.T) {
	h := newHarness(t)
	at := func(left time.Duration) *time.Time {
		when := h.clock.Now().Add(left)
		return &when
	}
	if text, resetsNow := h.model.compactResetBadge(nil); text != "" || resetsNow {
		t.Fatalf("badge without a reset time = %q (resetsNow %v), want empty", text, resetsNow)
	}
	cases := []struct {
		left      time.Duration
		want      string
		resetsNow bool
	}{
		{time.Second, "resets now", true},
		{15 * time.Minute, "15m", false},
		{2*time.Hour + 33*time.Minute, "2h 33m", false},
		{3 * time.Hour, "3h", false},
		{6*24*time.Hour + 21*time.Hour, "6d 21h", false},
		{48 * time.Hour, "2d", false},
	}
	for _, tc := range cases {
		text, resetsNow := h.model.compactResetBadge(at(tc.left))
		if text != tc.want || resetsNow != tc.resetsNow {
			t.Fatalf("badge for %s = %q (resetsNow %v), want %q (resetsNow %v)", tc.left, text, resetsNow, tc.want, tc.resetsNow)
		}
	}
}

// TestTabletSidebarUsageBarKeepsTheCompactTrack checks that the foot of the
// tablet sidebar keeps the compact 10 px usage handle of the desktop Studio
// sidebar instead of stretching into a full stage bar.
func TestTabletSidebarUsageBarKeepsTheCompactTrack(t *testing.T) {
	for _, size := range []struct {
		name          string
		width, height float32
	}{
		{"tablet", 768, 1024},
		{"tablet-wide", 1024, 768},
	} {
		t.Run(size.name, func(t *testing.T) {
			h := newHarness(t)
			h.tt.Resize(size.width, size.height)
			h.apply(app.KindUsageUpdated, testUsageSnapshot())
			h.selectTab(app.TabUsage)
			bar, ok := h.tt.Find("Usage bar")
			if !ok {
				t.Fatalf("tablet sidebar has no usage bar; texts %q", h.tt.Texts())
			}
			track, ok := h.tt.Find("Sidebar usage track")
			if !ok {
				t.Fatalf("sidebar usage bar %v has no track inside", bar)
			}
			if track.H != compactBarHeight {
				t.Fatalf("sidebar usage track is %g tall, want %d", track.H, compactBarHeight)
			}
			if track.X < bar.X-.5 || track.X+track.W > bar.X+bar.W+.5 {
				t.Fatalf("sidebar usage track %v escapes its row %v", track, bar)
			}
			h.wantText("60% context")
		})
	}
}

func TestPaceUsesRemainingScale(t *testing.T) {
	marks := quotaMarks(app.QuotaMeter{Percent: 88, PaceMarkerPercent: 60})
	if len(marks) != 1 || marks[0].percent != 40 {
		t.Fatalf("expected 40%% remaining, got %#v", marks)
	}
}
