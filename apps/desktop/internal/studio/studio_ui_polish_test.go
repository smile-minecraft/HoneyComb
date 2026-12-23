package studio

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// TestSettingsAnchoredInRailAndCenteredTwoColumnAtAllSizes verifies the
// settings button lives at the bottom of the left rail and opens a centered
// two-column settings view with five single-line navigation items across laptop
// and narrow window sizes.
func TestSettingsAnchoredInRailAndCenteredTwoColumnAtAllSizes(t *testing.T) {
	sizes := []struct {
		name          string
		width, height float32
	}{
		{"narrow 960x640", 960, 640},
		{"laptop 1280x800", 1280, 800},
		{"laptop 1440x900", 1440, 900},
	}
	for _, tc := range sizes {
		t.Run(tc.name, func(t *testing.T) {
			model, tt := sizedWindow(t, tc.width, tc.height)
			tt.Frame()

			settingsBtn := box(t, tt, "Settings")
			if settingsBtn.X < 0 || settingsBtn.X+settingsBtn.W > app.RailWidth+0.5 {
				t.Errorf("Settings button = %+v, want inside left rail [0, %d]", settingsBtn, app.RailWidth)
			}
			if settingsBtn.Y < tc.height/2 {
				t.Errorf("Settings button Y = %v, want anchored near bottom of rail (window height %v)", settingsBtn.Y, tc.height)
			}

			click(t, tt, "Settings")
			if !model.Shell().SettingsOpen() {
				t.Fatal("Settings did not open from rail bottom button")
			}

			var panel ui.Rect
			var foundPanel bool
			for _, info := range tt.AccessAll() {
				if info.Name == "Settings" && info.Role == ui.RoleDialog {
					panel = info.Bounds
					foundPanel = true
					break
				}
			}
			if !foundPanel {
				t.Fatal("Settings dialog not found in accessibility tree")
			}
			leftMargin := panel.X
			rightMargin := tc.width - (panel.X + panel.W)
			topMargin := panel.Y
			bottomMargin := tc.height - (panel.Y + panel.H)
			if math.Abs(float64(leftMargin-rightMargin)) > 4 {
				t.Errorf("Settings panel not horizontally centered: left=%v right=%v panel=%+v", leftMargin, rightMargin, panel)
			}
			if math.Abs(float64(topMargin-bottomMargin)) > 4 {
				t.Errorf("Settings panel not vertically centered: top=%v bottom=%v panel=%+v", topMargin, bottomMargin, panel)
			}
			if panel.X < 0 || panel.Y < 0 || panel.X+panel.W > tc.width+0.5 || panel.Y+panel.H > tc.height+0.5 {
				t.Errorf("Settings panel overflows window %vx%v: %+v", tc.width, tc.height, panel)
			}

			nav := box(t, tt, "Settings navigation")
			body := box(t, tt, "Settings body")
			if body.X < nav.X+nav.W-1 {
				t.Errorf("Settings body (%+v) overlaps left navigation (%+v)", body, nav)
			}

			wantPages := []string{"General", "Appearance", "Agents", "Models & Keys", "Integrations"}
			var prevY float32
			for i, label := range wantPages {
				item := box(t, tt, "Open the "+label+" settings page")
				if item.H > 40 {
					t.Errorf("nav item %q height = %v, want single-line item <= 40", label, item.H)
				}
				if i > 0 && item.Y <= prevY {
					t.Errorf("nav item %q Y=%v did not stack vertically below previous Y=%v", label, item.Y, prevY)
				}
				prevY = item.Y
			}

			// Clicking the dimmed backdrop closes the settings view.
			tt.ClickAt(ui.Point{X: 4, Y: 4})
			tt.Frame()
			if model.Shell().SettingsOpen() {
				t.Error("clicking the dimmed backdrop did not close Settings")
			}
		})
	}
}

// TestLegacySettingsPageAliasesMapToFiveCategories proves old page IDs still
// route to the five consolidated settings categories and WorkBee model only
// renders once on Models & Keys.
func TestLegacySettingsPageAliasesMapToFiveCategories(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	cases := []struct {
		legacy string
		want   string
	}{
		{settingsTabFonts, settingsTabAppearance},
		{settingsTabSubscriptions, settingsTabModels},
		{settingsTabAPIKeys, settingsTabModels},
		{settingsTabBackground, settingsTabGeneral},
	}
	for _, tc := range cases {
		model.openSettingsPage(tc.legacy)
		tt.Frame()
		if got := model.settingsTab.Peek(); got != tc.want {
			t.Errorf("openSettingsPage(%q) landed on %q, want %q", tc.legacy, got, tc.want)
		}
	}

	model.openSettingsPage(settingsTabModels)
	tt.Frame()
	workbeeCount := 0
	for _, text := range tt.Texts() {
		if text == "WorkBee model" {
			workbeeCount++
		}
	}
	if workbeeCount != 1 {
		t.Errorf("WorkBee model heading appeared %d times on Models & Keys, want 1", workbeeCount)
	}
}

// TestLongListsShowSummaryAndExpand verifies models, themes and notifications
// truncate beyond 8 entries and expand on "Show more".
func TestLongListsShowSummaryAndExpand(t *testing.T) {
	t.Run("models", func(t *testing.T) {
		model, tt := sizedWindow(t, 1280, 800)
		models := make([]daemonlink.SubscriptionModel, 0, 12)
		for i := 1; i <= 12; i++ {
			models = append(models, daemonlink.SubscriptionModel{
				ID:          fmt.Sprintf("model-%02d", i),
				DisplayName: fmt.Sprintf("Model %02d", i),
				AuthType:    daemonlink.AuthTypeAPIKey,
				PlanName:    "OpenAI",
			})
		}
		model.registry.models.Set(models)
		model.registry.workbee.Set("model-11")
		model.openSettingsPage(settingsTabModels)
		tt.Frame()

		// Selected item beyond the initial 8 stays visible; unselected item #12 is hidden until expanded.
		if _, ok := tt.Find("Model model-11"); !ok {
			t.Fatal("selected model-11 outside first 8 was not kept visible")
		}
		if _, ok := tt.Find("Model model-12"); ok {
			t.Fatal("model-12 should be hidden before clicking Show more")
		}
		// Ensure no middot separator concatenation in model rows.
		for _, text := range tt.Texts() {
			if strings.Contains(text, "·") {
				t.Errorf("model row contains middot separator: %q", text)
			}
		}

		reveal(t, tt, "Settings body", "Show more models")
		press(t, tt, "Show more models")
		if _, ok := tt.Find("Model model-12"); !ok {
			t.Fatal("model-12 was not shown after clicking Show more")
		}
		if _, ok := tt.Find("Show less models"); !ok {
			t.Fatal("Show less button did not appear after expanding models")
		}
	})

	t.Run("themes", func(t *testing.T) {
		model, tt := sizedWindow(t, 1280, 800)
		dir := t.TempDir()
		existing := len(model.Shell().Settings().Themes())
		for i := existing; i < 10; i++ {
			name := fmt.Sprintf("Extra Theme %02d", i)
			path := filepath.Join(dir, fmt.Sprintf("extra-%02d-color-theme.json", i))
			body := fmt.Sprintf(`{"name":%q,"type":"dark","colors":{"editor.background":"#18181b","editor.foreground":"#f4f4f5"}}`, name)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := model.Shell().ImportTheme(path); err != nil {
				t.Fatalf("ImportTheme(%s): %v", name, err)
			}
		}
		// Select the first built-in theme so the last extra theme sits past the preview limit.
		themes := model.Shell().Settings().Themes()
		if _, err := model.Shell().SelectTheme(themes[0].ID); err != nil {
			t.Fatal(err)
		}
		lastName := themes[len(themes)-1].Name
		model.openSettingsPage(settingsTabAppearance)
		tt.Frame()

		if _, ok := tt.Find("Theme " + lastName); ok {
			t.Fatalf("theme %q should be hidden before clicking Show more", lastName)
		}
		reveal(t, tt, "Settings body", "Show more themes")
		press(t, tt, "Show more themes")
		if _, ok := tt.Find("Theme " + lastName); !ok {
			t.Fatalf("theme %q was not shown after clicking Show more", lastName)
		}
	})

	t.Run("notifications", func(t *testing.T) {
		model, tt := sizedWindow(t, 1280, 800)
		for i := 1; i <= 10; i++ {
			_ = model.Shell().PushNotification(app.Notification{
				ID:        fmt.Sprintf("notif-extra-%02d", i),
				Title:     fmt.Sprintf("Notice %02d", i),
				Severity:  app.SeverityInfo,
				CreatedAt: fixedNow(),
			})
		}
		model.refresh()
		press(t, tt, "Notifications")
		tt.Frame()

		if _, ok := tt.Find("Show more notifications"); !ok {
			t.Fatalf("Show more notifications button missing (texts %q)", tt.Texts())
		}
		// Oldest extra notification should be hidden before expanding.
		if tt.HasText("Notice 01") {
			t.Error("Notice 01 should be hidden before clicking Show more")
		}
		reveal(t, tt, "Notifications list", "Show more notifications")
		press(t, tt, "Show more notifications")
		if !tt.HasText("Notice 01") {
			t.Error("Notice 01 was not shown after clicking Show more")
		}
	})
}

// TestTopLevelLightboxCoversFullWindowFromDeckAndConversation proves the
// unified lightbox mounted in view.go spans the entire window regardless of
// whether an image was opened from the Deck or Conversation.
func TestTopLevelLightboxCoversFullWindowFromDeckAndConversation(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	bmp := decodeWorkspaceBitmap(testImage(t, 80, 40), imagePreviewSide)
	if bmp == nil {
		t.Fatal("failed to decode test bitmap")
	}

	// Open from workspace/deck context and close via backdrop click.
	model.openImageLightbox(lightboxImage{
		ID: "deck-img", Name: "deck.png", Width: 80, Height: 40, Bytes: 512, Bitmap: bmp,
	})
	tt.Frame()
	overlay := box(t, tt, "Opened image")
	if overlay.W < 1279 || overlay.H < 799 {
		t.Errorf("top-level lightbox = %+v, want full 1280x800 window coverage", overlay)
	}
	click(t, tt, "Close image backdrop")
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Fatal("backdrop click did not close top-level lightbox")
	}

	// Open from conversation context and close via Escape.
	model.openImageLightbox(lightboxImage{
		ID: "conv-img", Name: "conv.png", Width: 80, Height: 40, Bytes: 512, Bitmap: bmp, FocusBack: true,
	})
	tt.Frame()
	overlay = box(t, tt, "Opened image")
	if overlay.W < 1279 || overlay.H < 799 {
		t.Errorf("conversation top-level lightbox = %+v, want full 1280x800 window coverage", overlay)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Fatal("Escape did not close top-level lightbox")
	}
}

// TestSidebarSelectionNoLayoutShiftAndStageHeaderAgentLogo verifies sidebar
// rows do not shift width when selected, default BOT/APP badges and Rev N are
// absent, and the stage header shows the active session's agent vector logo.
func TestSidebarSelectionNoLayoutShiftAndStageHeaderAgentLogo(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()

	before := box(t, tt, "Title of hivework-events")
	click(t, tt, "hivework-events")
	tt.Frame()
	after := box(t, tt, "Title of hivework-events")

	if math.Abs(float64(after.W-before.W)) > 0.5 || math.Abs(float64(after.H-before.H)) > 0.5 {
		t.Errorf("sidebar title shifted size on selection: before=%+v after=%+v", before, after)
	}

	// Conversation stream should not render default BOT/APP metadata badges or Rev N.
	for _, text := range tt.Texts() {
		if text == string(stage.BadgeBot) || text == string(stage.BadgeApp) {
			t.Errorf("unexpected default message badge %q rendered in conversation", text)
		}
		if strings.HasPrefix(text, "Rev ") {
			t.Errorf("unexpected technical revision label %q rendered in conversation", text)
		}
	}

	// Verify Stage header shows the active session's agent vector logo.
	agentID := model.activeSessionAgent()
	if agentID == "" {
		selectedID := model.Shell().Sidebar().SelectedID()
		model.mode = ModeLive
		model.live.snapshot.Sessions = append(model.live.snapshot.Sessions, daemonlink.Session{
			ID:    selectedID,
			Agent: "claude",
		})
		model.refresh()
		tt.Frame()
		agentID = "claude"
	}

	header := box(t, tt, "Stage header")
	logo := box(t, tt, "Stage agent logo "+agentID)
	if logo.X < header.X || logo.Y < header.Y || logo.Y+logo.H > header.Y+header.H+1 {
		t.Errorf("Stage header agent logo (%+v) is not inside Stage header (%+v)", logo, header)
	}
}
