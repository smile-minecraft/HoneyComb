package app

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfigFile writes a raw settings file and returns its path.
func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "studio.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}
	return path
}

func TestDefaultConfigShipsAppearanceDefaults(t *testing.T) {
	settings := DefaultConfig().Settings
	if DefaultUIScale != 1.0 {
		t.Fatalf("DefaultUIScale = %v, want 1.0", DefaultUIScale)
	}
	if settings.UIScale != 1.0 {
		t.Fatalf("default ui scale = %v, want 1.0", settings.UIScale)
	}
	if settings.UIFontFamily != "Inter" {
		t.Fatalf("default ui font = %q, want %q", settings.UIFontFamily, "Inter")
	}
	if settings.CodeFontFamily != "Fira Code" || settings.TerminalFontFamily != "Fira Code" {
		t.Fatalf("default code and terminal fonts = %q and %q", settings.CodeFontFamily, settings.TerminalFontFamily)
	}
	if !settings.CodeLigaturesEnabled() {
		t.Fatal("default code ligatures must be enabled")
	}
	if settings.UIFontSize != 13 || settings.CodeFontSize != 12 || settings.TerminalFontSize != 12 {
		t.Fatalf("default font sizes = %d, %d, %d", settings.UIFontSize, settings.CodeFontSize, settings.TerminalFontSize)
	}
	if !settings.BackgroundRunEnabled() {
		t.Fatal("a fresh install keeps running in the menu bar after the window closes")
	}
	if settings.OnboardingCompleted {
		t.Fatal("a fresh install opens the welcome wizard, so onboarding must start incomplete")
	}
}

func TestLegacyConfigLoadsWithSafeAppearanceDefaults(t *testing.T) {
	legacy := `{
  "version": 1,
  "layout": {
    "windowWidth": 1440,
    "windowHeight": 900,
    "deckWidth": 420,
    "deckCollapsed": false,
    "sidebarCollapsed": false,
    "usageExpanded": false,
    "stageView": "hex_map"
  },
  "settings": {
    "themeId": "",
    "preserveHoneyAccent": true,
    "disabledPlugins": ["board-notes"]
  }
}`
	cfg, err := LoadConfig(writeConfigFile(t, legacy))
	if err != nil {
		t.Fatalf("a settings file written before zoom and fonts existed must still load: %v", err)
	}
	if !cfg.Settings.PreserveHoneyAccent {
		t.Fatal("the legacy accent lock must survive the upgrade")
	}
	if len(cfg.Settings.DisabledPlugins) != 1 || cfg.Settings.DisabledPlugins[0] != "board-notes" {
		t.Fatalf("legacy plugin flags = %v", cfg.Settings.DisabledPlugins)
	}
	settings := cfg.Settings
	if settings.UIScale != DefaultUIScale {
		t.Fatalf("legacy ui scale = %v, want the default %v", settings.UIScale, DefaultUIScale)
	}
	if settings.UIFontFamily != DefaultUIFontFamily ||
		settings.CodeFontFamily != DefaultCodeFontFamily ||
		settings.TerminalFontFamily != DefaultTerminalFontFamily {
		t.Fatalf("legacy fonts = %q, %q, %q", settings.UIFontFamily, settings.CodeFontFamily, settings.TerminalFontFamily)
	}
	if settings.UIFontSize != DefaultUIFontSize ||
		settings.CodeFontSize != DefaultCodeFontSize ||
		settings.TerminalFontSize != DefaultTerminalFontSize {
		t.Fatalf("legacy font sizes = %d, %d, %d", settings.UIFontSize, settings.CodeFontSize, settings.TerminalFontSize)
	}
	if !settings.BackgroundRunEnabled() {
		t.Fatal("a legacy file must keep the menu bar residency the app ships with")
	}
	if !settings.CodeLigaturesEnabled() {
		t.Fatal("a legacy file must default code ligatures to enabled")
	}
	if settings.OnboardingCompleted {
		t.Fatal("a legacy file must still open the welcome wizard once")
	}
}

func TestConfigRejectsUnknownSettingsFields(t *testing.T) {
	body := `{"version": 1, "settings": {"uiScale": 1.1, "unknownKnob": true}}`
	if _, err := LoadConfig(writeConfigFile(t, body)); err == nil {
		t.Fatal("an unknown settings field must be rejected")
	}
}

func TestConfigNormalizesAppearanceOutOfRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio.json")
	cfg := DefaultConfig()
	cfg.Settings.UIScale = 9
	cfg.Settings.UIFontFamily = "   "
	cfg.Settings.CodeFontSize = 400
	cfg.Settings.TerminalFontSize = 1
	cfg.Settings.UIFontSize = 0
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	settings := loaded.Settings
	if settings.UIScale != MaxUIScale {
		t.Fatalf("out of range ui scale clamped to %v, want %v", settings.UIScale, MaxUIScale)
	}
	if settings.UIFontFamily != DefaultUIFontFamily {
		t.Fatalf("blank ui font normalized to %q, want %q", settings.UIFontFamily, DefaultUIFontFamily)
	}
	if settings.CodeFontSize != MaxCodeFontSize {
		t.Fatalf("oversized code font clamped to %d, want %d", settings.CodeFontSize, MaxCodeFontSize)
	}
	if settings.TerminalFontSize != MinTerminalFontSize {
		t.Fatalf("undersized terminal font clamped to %d, want %d", settings.TerminalFontSize, MinTerminalFontSize)
	}
	if settings.UIFontSize != DefaultUIFontSize {
		t.Fatalf("unset ui font size normalized to %d, want %d", settings.UIFontSize, DefaultUIFontSize)
	}
}

func TestConfigRoundTripsAppearanceThroughJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio.json")
	cfg := DefaultConfig()
	cfg.Settings.UIScale = 1.25
	cfg.Settings.UIFontFamily = "Inter"
	cfg.Settings.CodeFontFamily = "SF Mono"
	cfg.Settings.TerminalFontFamily = "Iosevka"
	cfg.Settings.UIFontSize = 15
	cfg.Settings.CodeFontSize = 14
	cfg.Settings.TerminalFontSize = 16
	cfg.Settings.CodeLigatures = boolPointer(false)
	cfg.Settings.BackgroundRun = boolPointer(false)
	cfg.Settings.OnboardingCompleted = true
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	var document struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("the saved config must stay a settings object: %v", err)
	}
	for _, field := range []string{
		"uiScale", "uiFontFamily", "codeFontFamily", "terminalFontFamily",
		"uiFontSize", "codeFontSize", "terminalFontSize", "codeLigatures", "backgroundRun", "onboardingCompleted",
	} {
		if _, ok := document.Settings[field]; !ok {
			t.Fatalf("the saved config is missing the %q field", field)
		}
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if loaded.Settings.UIScale != 1.25 || loaded.Settings.CodeFontFamily != "SF Mono" {
		t.Fatalf("appearance did not survive the round trip: %+v", loaded.Settings)
	}
	if loaded.Settings.BackgroundRunEnabled() {
		t.Fatal("background running must stay off after a round trip")
	}
	if loaded.Settings.CodeLigaturesEnabled() {
		t.Fatal("code ligatures must stay off after a round trip")
	}
	if !loaded.Settings.OnboardingCompleted {
		t.Fatal("the onboarding flag must survive a round trip")
	}
}

func TestSettingsZoomStepsAndRejectsOutOfRange(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	var notified []AppearanceUpdate
	settings.SubscribeAppearance(func(update AppearanceUpdate) {
		notified = append(notified, update)
	})

	update, err := settings.ZoomIn()
	if err != nil {
		t.Fatalf("ZoomIn failed: %v", err)
	}
	if update.UIScale != 1.10 {
		t.Fatalf("zoom in from 1.0 = %v, want 1.10", update.UIScale)
	}
	for i := 0; i < 3; i++ {
		if update, err = settings.ZoomOut(); err != nil {
			t.Fatalf("ZoomOut failed: %v", err)
		}
	}
	if update.UIScale != 0.80 {
		t.Fatalf("zooming out three steps from 1.10 = %v, want 0.80", update.UIScale)
	}
	if update, err = settings.ZoomReset(); err != nil {
		t.Fatalf("ZoomReset failed: %v", err)
	}
	if update.UIScale != DefaultUIScale {
		t.Fatalf("zoom reset = %v, want %v", update.UIScale, DefaultUIScale)
	}
	if len(notified) != 5 {
		t.Fatalf("five zoom changes must notify five updates, got %d", len(notified))
	}
	for i := 1; i < len(notified); i++ {
		if notified[i].Generation <= notified[i-1].Generation {
			t.Fatalf("generation must grow on every change: %d then %d", notified[i-1].Generation, notified[i].Generation)
		}
	}
	for _, bad := range []float64{0.5, 0.74, 1.76, 2.0} {
		if _, err := settings.SetUIScale(bad); !errors.Is(err, ErrUIScaleOutOfRange) {
			t.Fatalf("SetUIScale(%v) returned %v, want %v", bad, err, ErrUIScaleOutOfRange)
		}
	}
	if _, err := settings.SetUIScale(1.25); err != nil {
		t.Fatalf("SetUIScale(1.25) failed: %v", err)
	}
	if got := settings.UIScale(); got != 1.25 {
		t.Fatalf("ui scale = %v, want 1.25", got)
	}
}

func TestSettingsZoomStopsAtTheBounds(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	if _, err := settings.SetUIScale(1.7); err != nil {
		t.Fatalf("SetUIScale(1.7) failed: %v", err)
	}
	update, err := settings.ZoomIn()
	if err != nil {
		t.Fatalf("ZoomIn failed: %v", err)
	}
	if update.UIScale != MaxUIScale {
		t.Fatalf("zoom in past the top bound = %v, want %v", update.UIScale, MaxUIScale)
	}
	if update, err = settings.ZoomIn(); err != nil || update.UIScale != MaxUIScale {
		t.Fatalf("zoom in at the top bound = %v %v, want the bound", update.UIScale, err)
	}
	if _, err := settings.SetUIScale(0.8); err != nil {
		t.Fatalf("SetUIScale(0.8) failed: %v", err)
	}
	if update, err = settings.ZoomOut(); err != nil || update.UIScale != MinUIScale {
		t.Fatalf("zoom out past the bottom bound = %v %v, want %v", update.UIScale, err, MinUIScale)
	}
	if update, err = settings.ZoomOut(); err != nil || update.UIScale != MinUIScale {
		t.Fatalf("zoom out at the bottom bound = %v %v, want the bound", update.UIScale, err)
	}
}

func TestSettingsFontsValidateRangesAndOfferPresets(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	wanted := FontSettings{
		UIFontFamily:       "Inter",
		CodeFontFamily:     "SF Mono",
		TerminalFontFamily: "Menlo",
		UIFontSize:         15,
		CodeFontSize:       14,
		TerminalFontSize:   13,
	}
	update, err := settings.SetFonts(wanted)
	if err != nil {
		t.Fatalf("SetFonts failed: %v", err)
	}
	if update.UIFontFamily != "Inter" || update.CodeFontFamily != "SF Mono" || update.TerminalFontFamily != "Menlo" {
		t.Fatalf("fonts = %+v", update)
	}
	if update.UIFontSize != 15 || update.CodeFontSize != 14 || update.TerminalFontSize != 13 {
		t.Fatalf("font sizes = %d, %d, %d", update.UIFontSize, update.CodeFontSize, update.TerminalFontSize)
	}

	badSize := wanted
	badSize.UIFontSize = MaxUIFontSize + 1
	if _, err := settings.SetFonts(badSize); !errors.Is(err, ErrFontSizeOutOfRange) {
		t.Fatalf("an oversized interface font returned %v, want %v", err, ErrFontSizeOutOfRange)
	}
	badCode := wanted
	badCode.CodeFontSize = MinCodeFontSize - 1
	if _, err := settings.SetFonts(badCode); !errors.Is(err, ErrFontSizeOutOfRange) {
		t.Fatalf("an undersized code font returned %v, want %v", err, ErrFontSizeOutOfRange)
	}
	badTerminal := wanted
	badTerminal.TerminalFontSize = MaxTerminalFontSize + 3
	if _, err := settings.SetFonts(badTerminal); !errors.Is(err, ErrFontSizeOutOfRange) {
		t.Fatalf("an oversized terminal font returned %v, want %v", err, ErrFontSizeOutOfRange)
	}
	badFamily := wanted
	badFamily.CodeFontFamily = "   "
	if _, err := settings.SetFonts(badFamily); !errors.Is(err, ErrFontFamilyRequired) {
		t.Fatalf("a blank code font family returned %v, want %v", err, ErrFontFamilyRequired)
	}
	if got := settings.Appearance(); got.UIFontFamily != "Inter" || got.UIFontSize != 15 {
		t.Fatalf("a rejected font change must leave the appearance untouched, got %+v", got)
	}

	presets := settings.FontPresets()
	roles := map[string]bool{}
	firstForRole := map[string]string{}
	for _, preset := range presets {
		if preset.Family == "" || preset.Label == "" {
			t.Fatalf("font preset %+v must carry a family and a label", preset)
		}
		if _, seen := firstForRole[preset.Role]; !seen {
			firstForRole[preset.Role] = preset.Family
		}
		roles[preset.Role] = true
	}
	for _, role := range []string{FontRoleUI, FontRoleCode, FontRoleTerminal} {
		if !roles[role] {
			t.Fatalf("the font presets offer nothing for the %q role", role)
		}
	}
	if firstForRole[FontRoleUI] != DefaultUIFontFamily ||
		firstForRole[FontRoleCode] != DefaultCodeFontFamily ||
		firstForRole[FontRoleTerminal] != DefaultTerminalFontFamily {
		t.Fatalf("each role must list its shipped default first, got %v", firstForRole)
	}
}

func TestSettingsBackgroundRunAndOnboardingFlags(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	if !settings.BackgroundRun() {
		t.Fatal("background running must default to on")
	}
	update, err := settings.SetBackgroundRun(false)
	if err != nil {
		t.Fatalf("SetBackgroundRun failed: %v", err)
	}
	if update.BackgroundRun || settings.BackgroundRun() {
		t.Fatal("background running must be off after the switch is cleared")
	}
	if settings.OnboardingCompleted() {
		t.Fatal("a fresh controller must report onboarding as incomplete")
	}
	if _, err := settings.CompleteOnboarding(); err != nil {
		t.Fatalf("CompleteOnboarding failed: %v", err)
	}
	if !settings.OnboardingCompleted() {
		t.Fatal("CompleteOnboarding must persist the flag")
	}
	if _, err := settings.ResetOnboarding(); err != nil {
		t.Fatalf("ResetOnboarding failed: %v", err)
	}
	if settings.OnboardingCompleted() {
		t.Fatal("ResetOnboarding must clear the flag")
	}
}

func TestShellPersistsAppearanceAcrossRestart(t *testing.T) {
	shell := newTestShell(t)
	if _, err := shell.SetUIScale(1.3); err != nil {
		t.Fatalf("SetUIScale failed: %v", err)
	}
	if _, err := shell.SetFonts(FontSettings{
		UIFontFamily:       "Inter",
		CodeFontFamily:     "SF Mono",
		TerminalFontFamily: "Menlo",
		UIFontSize:         16,
		CodeFontSize:       15,
		TerminalFontSize:   15,
	}); err != nil {
		t.Fatalf("SetFonts failed: %v", err)
	}
	if _, err := shell.SetBackgroundRun(false); err != nil {
		t.Fatalf("SetBackgroundRun failed: %v", err)
	}
	if err := shell.CompleteOnboarding(); err != nil {
		t.Fatalf("CompleteOnboarding failed: %v", err)
	}
	if err := shell.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	reopened, err := NewShell(testShellOptionsFrom(t, shell.ConfigPath()))
	if err != nil {
		t.Fatalf("reopen NewShell failed: %v", err)
	}
	appearance := reopened.Appearance()
	if appearance.UIScale != 1.3 {
		t.Fatalf("ui scale after restart = %v, want 1.3", appearance.UIScale)
	}
	if appearance.UIFontFamily != "Inter" || appearance.CodeFontFamily != "SF Mono" || appearance.TerminalFontFamily != "Menlo" {
		t.Fatalf("fonts after restart = %+v", appearance)
	}
	if appearance.UIFontSize != 16 || appearance.CodeFontSize != 15 || appearance.TerminalFontSize != 15 {
		t.Fatalf("font sizes after restart = %+v", appearance)
	}
	if reopened.BackgroundRun() {
		t.Fatal("background running must stay off after a restart")
	}
	if !appearance.OnboardingCompleted || reopened.Onboarding().IsOpen() {
		t.Fatal("a completed welcome wizard must stay closed after a restart")
	}
}

func TestZoomKeybindingsAndCommandsDriveTheShell(t *testing.T) {
	shell := newTestShell(t)
	result, err := shell.HandleKey(chordEvent(ModCmd, "=", true))
	if err != nil {
		t.Fatalf("cmd+= failed: %v", err)
	}
	if result.Action != ActionZoomIn || result.Scale != 1.10 {
		t.Fatalf("cmd+= returned %+v, want the zoom in action at 1.10", result)
	}
	if result, err = shell.HandleKey(chordEvent(ModCtrl, "+", true)); err != nil {
		t.Fatalf("cmd++ failed: %v", err)
	}
	if result.Action != ActionZoomIn || result.Scale != 1.20 {
		t.Fatalf("cmd++ returned %+v, want the zoom in action at 1.20", result)
	}
	if result, err = shell.HandleKey(chordEvent(ModCmd, "-", true)); err != nil {
		t.Fatalf("cmd+- failed: %v", err)
	}
	if result.Action != ActionZoomOut || result.Scale != 1.10 {
		t.Fatalf("cmd+- returned %+v, want the zoom out action at 1.10", result)
	}
	if result, err = shell.HandleKey(chordEvent(ModCmd, "0", true)); err != nil {
		t.Fatalf("cmd+0 failed: %v", err)
	}
	if result.Action != ActionZoomReset || result.Scale != DefaultUIScale {
		t.Fatalf("cmd+0 returned %+v, want the zoom reset at %v", result, DefaultUIScale)
	}

	index := shell.Index()
	zoomIn, ok := index.Lookup("view.zoomIn")
	if !ok {
		t.Fatal("the command palette is missing view.zoomIn")
	}
	if err := zoomIn.Run(); err != nil {
		t.Fatalf("the zoom in command failed: %v", err)
	}
	if got := shell.UIScale(); got != 1.10 {
		t.Fatalf("the zoom in command set the scale to %v, want 1.10", got)
	}
	for _, id := range []string{"view.zoomOut", "view.zoomReset", "app.onboarding"} {
		if _, ok := index.Lookup(id); !ok {
			t.Fatalf("the command palette is missing %q", id)
		}
	}
	zoomOut, _ := index.Lookup("view.zoomOut")
	if err := zoomOut.Run(); err != nil {
		t.Fatalf("the zoom out command failed: %v", err)
	}
	if got := shell.UIScale(); got != DefaultUIScale {
		t.Fatalf("the zoom out command set the scale to %v, want %v", got, DefaultUIScale)
	}
	onboarding, _ := index.Lookup("app.onboarding")
	if err := onboarding.Run(); err != nil {
		t.Fatalf("the onboarding command failed: %v", err)
	}
	if !shell.Onboarding().IsOpen() {
		t.Fatal("app.onboarding must reopen the welcome wizard")
	}
}

func TestZoomIsHeldToTheRoomOfTheWindow(t *testing.T) {
	shell, err := NewShell(Options{})
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	// A 14-inch laptop window (1280x800) must reach MaxUIScale without being
	// locked prematurely.
	if err := shell.ResizeWindow(1280, 800); err != nil {
		t.Fatalf("ResizeWindow(1280, 800) failed: %v", err)
	}
	for range 10 {
		if _, err := shell.ZoomIn(); err != nil {
			t.Fatalf("ZoomIn failed: %v", err)
		}
	}
	if got := shell.Zoom(); math.Abs(got-MaxUIScale) > 0.001 || shell.ZoomHeld() {
		t.Fatalf("zoom of a 1280x800 window = %v (held=%v), want %v (held=false)", got, shell.ZoomHeld(), MaxUIScale)
	}

	// Reset and check the narrowest window (960x640), which holds zoom at 1.5x
	// (leaving ZoomMinContentWidth px of content width).
	if _, err := shell.ZoomReset(); err != nil {
		t.Fatalf("ZoomReset failed: %v", err)
	}
	if err := shell.ResizeWindow(LayoutMinWidth, LayoutMinHeight); err != nil {
		t.Fatalf("ResizeWindow failed: %v", err)
	}
	for range 10 {
		if _, err := shell.ZoomIn(); err != nil {
			t.Fatalf("ZoomIn failed: %v", err)
		}
	}
	wantHeldZoom := float64(LayoutMinWidth) / ZoomMinContentWidth
	if got := shell.Zoom(); math.Abs(got-wantHeldZoom) > 0.001 {
		t.Fatalf("zoom of a %d px window = %v, want what leaves %d px (%v)", LayoutMinWidth, got, ZoomMinContentWidth, wantHeldZoom)
	}
	if !shell.ZoomHeld() || math.Abs(shell.UIScale()-1.6) > 0.001 {
		t.Fatalf("held = %v at %v, want zooming in to stop at the first step the window can not show (1.6)", shell.ZoomHeld(), shell.UIScale())
	}
	shown := shell.Zoom()
	if _, err := shell.ZoomOut(); err != nil {
		t.Fatalf("ZoomOut failed: %v", err)
	}
	if got := shell.Zoom(); got >= shown || math.Abs(got-1.4) > 0.001 {
		t.Fatalf("zoom out from %v = %v, want a step that shows (1.4)", shown, got)
	}
	if _, err := shell.SetUIScale(MinUIScale); err != nil {
		t.Fatalf("SetUIScale failed: %v", err)
	}
	if got := shell.Zoom(); got != MinUIScale {
		t.Fatalf("zoom = %v, want %v", got, MinUIScale)
	}
	if got, want := shell.Layout().WindowWidth, LayoutMinWidth/MinUIScale; math.Abs(got-want) > 0.01 {
		t.Fatalf("the panes share %v px, want %v", got, want)
	}
}

// TestSettingsUserAvatarMovesTheRevisionForEveryChange proves the appearance
// snapshot carries the stored avatar reference and counts every change of it,
// so a transcript repaints the picture it already drew, and that a reference
// reaching outside the settings folder is refused.
func TestSettingsUserAvatarMovesTheRevisionForEveryChange(t *testing.T) {
	shell := newTestShell(t)
	settings := shell.Settings()
	var notified []AppearanceUpdate
	settings.SubscribeAppearance(func(update AppearanceUpdate) {
		notified = append(notified, update)
	})

	if got := settings.UserAvatar(); got != "" {
		t.Fatalf("a fresh install shows the default letter avatar, got %q", got)
	}
	update, err := settings.SetUserAvatar("avatars/user-avatar.png")
	if err != nil {
		t.Fatalf("SetUserAvatar failed: %v", err)
	}
	if update.UserAvatar != "avatars/user-avatar.png" {
		t.Fatalf("UserAvatar = %q, want the stored reference", update.UserAvatar)
	}
	if update.UserAvatarRevision != 1 {
		t.Fatalf("UserAvatarRevision = %d, want 1", update.UserAvatarRevision)
	}
	if len(notified) == 0 || notified[len(notified)-1].UserAvatarRevision != 1 {
		t.Fatalf("listeners were not told about the new avatar: %+v", notified)
	}
	if got := settings.Appearance().UserAvatar; got != "avatars/user-avatar.png" {
		t.Fatalf("Appearance().UserAvatar = %q, want the stored reference", got)
	}

	// Another picture lands on the same file, so the revision has to move even
	// though the reference is the one it was.
	again, err := settings.SetUserAvatar("avatars/user-avatar.png")
	if err != nil {
		t.Fatalf("second SetUserAvatar failed: %v", err)
	}
	if again.UserAvatarRevision != 2 {
		t.Fatalf("UserAvatarRevision = %d, want 2", again.UserAvatarRevision)
	}

	// A reference outside the settings folder is no avatar at all.
	outside, err := settings.SetUserAvatar("../../etc/passwd")
	if err != nil {
		t.Fatalf("SetUserAvatar of a path outside the settings folder failed: %v", err)
	}
	if outside.UserAvatar != "" || settings.UserAvatar() != "" {
		t.Fatalf("UserAvatar = %q, want none for a path outside the settings folder", outside.UserAvatar)
	}
	if outside.UserAvatarRevision != 3 {
		t.Fatalf("UserAvatarRevision = %d, want 3", outside.UserAvatarRevision)
	}
}

// TestShellPersistsUserAvatarAcrossRestart proves a chosen avatar survives a
// restart of the window and that resetting it clears the field again.
func TestShellPersistsUserAvatarAcrossRestart(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "studio.json")
	shell, err := NewShell(testShellOptionsFrom(t, configPath))
	if err != nil {
		t.Fatalf("NewShell failed: %v", err)
	}
	if _, err := shell.SetUserAvatar("avatars/user-avatar.png"); err != nil {
		t.Fatalf("SetUserAvatar failed: %v", err)
	}
	if got := shell.UserAvatar(); got != "avatars/user-avatar.png" {
		t.Fatalf("UserAvatar = %q, want the stored reference", got)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read the saved settings: %v", err)
	}
	if !strings.Contains(string(raw), `"userAvatar": "avatars/user-avatar.png"`) {
		t.Fatalf("the saved settings do not carry the avatar: %s", raw)
	}

	reopened, err := NewShell(testShellOptionsFrom(t, configPath))
	if err != nil {
		t.Fatalf("NewShell on the saved settings failed: %v", err)
	}
	if got := reopened.UserAvatar(); got != "avatars/user-avatar.png" {
		t.Fatalf("the avatar did not survive a restart: %q", got)
	}

	if _, err := reopened.SetUserAvatar(""); err != nil {
		t.Fatalf("resetting the avatar failed: %v", err)
	}
	reset, err := NewShell(testShellOptionsFrom(t, configPath))
	if err != nil {
		t.Fatalf("NewShell after the reset failed: %v", err)
	}
	if got := reset.UserAvatar(); got != "" {
		t.Fatalf("the avatar came back after a reset: %q", got)
	}
}
