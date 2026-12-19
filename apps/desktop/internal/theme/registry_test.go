package theme

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// updateTimeout bounds every wait on a subscription so a hang fails the test.
const updateTimeout = 2 * time.Second

func newTestRegistry(t *testing.T, opts RegistryOptions) *Registry {
	t.Helper()
	registry, err := NewRegistry(opts)
	if err != nil {
		t.Fatalf("NewRegistry returned error: %v", err)
	}
	return registry
}

func receiveUpdate(t *testing.T, channel <-chan Update) Update {
	t.Helper()
	select {
	case update, ok := <-channel:
		if !ok {
			t.Fatal("subscription channel closed unexpectedly")
		}
		return update
	case <-time.After(updateTimeout):
		t.Fatal("timed out waiting for a theme update")
		return Update{}
	}
}

func assertNoPendingUpdate(t *testing.T, channel <-chan Update) {
	t.Helper()
	select {
	case update, ok := <-channel:
		if !ok {
			return
		}
		t.Fatalf("unexpected pending update for %q at generation %d", update.Entry.ID, update.Generation)
	default:
	}
}

func TestRegistryStartsWithDefaultPreset(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	if got := registry.Active().ID; got != PresetMidnightPlumDarkID {
		t.Errorf("active id = %q, want %q", got, PresetMidnightPlumDarkID)
	}
	palette := registry.Current()
	if palette == nil {
		t.Fatal("Current returned nil")
	}
	if palette.BgCanvas != "#1A1726" {
		t.Errorf("bgCanvas = %q, want #1A1726", palette.BgCanvas)
	}
	if got := registry.Generation(); got != 1 {
		t.Errorf("generation = %d, want 1", got)
	}
	if got := len(registry.List()); got != len(BuiltinPresets()) {
		t.Errorf("List returned %d entries, want the %d presets", got, len(BuiltinPresets()))
	}
	if got := registry.subscriberCount(); got != 0 {
		t.Errorf("subscriber count = %d, want 0", got)
	}
}

func TestRegistryHonoursInitialThemeID(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{InitialThemeID: PresetDaylightHoneycombID})
	if got := registry.Active().ID; got != PresetDaylightHoneycombID {
		t.Errorf("active id = %q, want %q", got, PresetDaylightHoneycombID)
	}
	if got := registry.Current().BgCanvas; got != "#FBF7EF" {
		t.Errorf("bgCanvas = %q, want #FBF7EF", got)
	}
	if got := registry.Generation(); got != 1 {
		t.Errorf("generation = %d, want 1", got)
	}
}

func TestRegistryNewFailsOnUnknownInitialTheme(t *testing.T) {
	if _, err := NewRegistry(RegistryOptions{InitialThemeID: "missing"}); err == nil {
		t.Fatal("NewRegistry should reject an unknown initial theme")
	}
}

func TestRegistryApplySwitchesPaletteAndNotifies(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := registry.Subscribe(ctx)

	if err := registry.Apply(PresetDaylightHoneycombID); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	update := receiveUpdate(t, channel)
	if update.Entry.ID != PresetDaylightHoneycombID {
		t.Errorf("update entry = %q, want %q", update.Entry.ID, PresetDaylightHoneycombID)
	}
	if update.Palette.BgCanvas != "#FBF7EF" {
		t.Errorf("update bgCanvas = %q, want #FBF7EF", update.Palette.BgCanvas)
	}
	if update.Generation != 2 {
		t.Errorf("update generation = %d, want 2", update.Generation)
	}
	if update.Palette != registry.Current() {
		t.Error("update palette should be the published palette pointer")
	}
	if got := registry.Active().Kind; got != KindLight {
		t.Errorf("active kind = %q, want %q", got, KindLight)
	}
}

func TestRegistryApplyRejectsUnknownIDs(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	for _, id := range []string{"", "  ", "nope", PresetMidnightPlumDarkID} {
		err := registry.Apply(id)
		if id == PresetMidnightPlumDarkID {
			if err != nil {
				t.Errorf("Apply(%q) returned error: %v", id, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("Apply(%q) should fail", id)
		}
	}
	if got := registry.Current().BgCanvas; got != "#1A1726" {
		t.Errorf("bgCanvas = %q, want the preset to remain active", got)
	}
}

func TestRegistrySubscribeCoalescesBurstUpdates(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := registry.Subscribe(ctx)

	for i := 0; i < 4; i++ {
		target := PresetDaylightHoneycombID
		if i%2 == 1 {
			target = PresetMidnightPlumDarkID
		}
		if err := registry.Apply(target); err != nil {
			t.Fatalf("Apply returned error: %v", err)
		}
	}

	update := receiveUpdate(t, channel)
	if update.Generation != 5 {
		t.Errorf("coalesced update generation = %d, want the newest (5)", update.Generation)
	}
	if update.Entry.ID != PresetMidnightPlumDarkID {
		t.Errorf("coalesced update entry = %q, want %q", update.Entry.ID, PresetMidnightPlumDarkID)
	}
	assertNoPendingUpdate(t, channel)
}

func TestRegistrySubscribeClosesOnContextCancel(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	channel := registry.Subscribe(ctx)
	if got := registry.subscriberCount(); got != 1 {
		t.Fatalf("subscriber count = %d, want 1", got)
	}
	cancel()
	select {
	case _, ok := <-channel:
		if ok {
			t.Fatal("expected the subscription channel to be closed")
		}
	case <-time.After(updateTimeout):
		t.Fatal("timed out waiting for the subscription to close")
	}
	if got := registry.subscriberCount(); got != 0 {
		t.Errorf("subscriber count after cancel = %d, want 0", got)
	}
	if err := registry.Apply(PresetDaylightHoneycombID); err != nil {
		t.Fatalf("Apply after cancel returned error: %v", err)
	}
}

func TestRegistrySubscribeWithoutContextStillDelivers(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	channel := registry.Subscribe(nil)
	if err := registry.Apply(PresetDaylightHoneycombID); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	update := receiveUpdate(t, channel)
	if update.Entry.ID != PresetDaylightHoneycombID {
		t.Errorf("update entry = %q, want %q", update.Entry.ID, PresetDaylightHoneycombID)
	}
}

func TestRegistryApplyOverrides(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := registry.Subscribe(ctx)

	if err := registry.ApplyOverrides(map[string]string{"notAToken": "#FFFFFF"}); err == nil {
		t.Error("unknown override token should fail")
	}
	if err := registry.ApplyOverrides(map[string]string{"bgCanvas": "purple-ish"}); err == nil {
		t.Error("invalid override colour should fail")
	}
	if err := registry.ApplyOverrides(map[string]string{"bgRail": "#111111", "BgRail": "#222222"}); err == nil {
		t.Error("conflicting override keys should fail")
	}
	if got := registry.Current().BgRail; got != "#100E17" {
		t.Errorf("bgRail = %q, rejected overrides must not change the palette", got)
	}
	if got := registry.Generation(); got != 1 {
		t.Errorf("generation = %d, want 1 after rejected overrides", got)
	}

	if err := registry.ApplyOverrides(map[string]string{"accentHoney": "#112233", "bg_rail": "#0A0A0F"}); err != nil {
		t.Fatalf("ApplyOverrides returned error: %v", err)
	}
	palette := registry.Current()
	if palette.AccentHoney != "#112233" {
		t.Errorf("accentHoney = %q, want #112233", palette.AccentHoney)
	}
	if palette.BgRail != "#0A0A0F" {
		t.Errorf("bgRail = %q, want #0A0A0F through the snake_case alias", palette.BgRail)
	}
	update := receiveUpdate(t, channel)
	if update.Palette.AccentHoney != "#112233" {
		t.Errorf("update accentHoney = %q, want #112233", update.Palette.AccentHoney)
	}

	// Switching themes keeps the overrides in place.
	if err := registry.Apply(PresetDaylightHoneycombID); err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if got := registry.Current().AccentHoney; got != "#112233" {
		t.Errorf("accentHoney after theme switch = %q, want #112233", got)
	}
	receiveUpdate(t, channel)

	if err := registry.ApplyOverrides(nil); err != nil {
		t.Fatalf("clearing overrides returned error: %v", err)
	}
	if got := registry.Current().AccentHoney; got != DaylightHoneycomb().AccentHoney {
		t.Errorf("accentHoney after clearing = %q, want the preset value", got)
	}
	receiveUpdate(t, channel)
}

func TestRegistryScannedThemeAndAccentPinning(t *testing.T) {
	dir := t.TempDir()
	themePath := writeThemeFile(t, filepath.Join(dir, "honey-swap.json"), `{
  "name": "Honey Swap",
  "type": "dark",
  "colors": {
    "editor.background": "#12121A",
    "editor.foreground": "#EDEDF5",
    "honeycomb.amber": "#39D353"
  }
}`)
	entry := ThemeEntry{
		ID:     "custom:honey-swap",
		Name:   "Honey Swap",
		Kind:   KindDark,
		Source: SourceCustom,
		Path:   themePath,
		Root:   dir,
	}
	registry := newTestRegistry(t, RegistryOptions{Entries: []ThemeEntry{entry}})
	if got := len(registry.List()); got != len(BuiltinPresets())+1 {
		t.Fatalf("catalog = %d entries, want the presets plus one", got)
	}
	if err := registry.Apply(entry.ID); err != nil {
		t.Fatalf("Apply(%q) returned error: %v", entry.ID, err)
	}
	if got := registry.Current().AccentHoney; got != "#39D353" {
		t.Errorf("accentHoney = %q, want the theme value #39D353", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := registry.Subscribe(ctx)

	if err := registry.SetPreserveHoneyAccent(true); err != nil {
		t.Fatalf("SetPreserveHoneyAccent returned error: %v", err)
	}
	if got := registry.Current().AccentHoney; got != baselineHoney {
		t.Errorf("accentHoney with pinning = %q, want %q", got, baselineHoney)
	}
	if !registry.Current().PreserveHoneyAccent {
		t.Error("palette should record that the honey accent is pinned")
	}
	update := receiveUpdate(t, channel)
	if update.Palette.AccentHoney != baselineHoney {
		t.Errorf("update accentHoney = %q, want %q", update.Palette.AccentHoney, baselineHoney)
	}

	if err := registry.SetPreserveHoneyAccent(false); err != nil {
		t.Fatalf("SetPreserveHoneyAccent returned error: %v", err)
	}
	if got := registry.Current().AccentHoney; got != "#39D353" {
		t.Errorf("accentHoney after releasing the pin = %q, want #39D353", got)
	}
	receiveUpdate(t, channel)
}

func TestRegistryRegisterValidation(t *testing.T) {
	registry := newTestRegistry(t, RegistryOptions{})
	if err := registry.Register(ThemeEntry{ID: "", Name: "Nameless"}); err == nil {
		t.Error("Register should reject entries without an id")
	}
	if err := registry.Register(ThemeEntry{ID: PresetMidnightPlumDarkID}); err == nil {
		t.Error("Register should reject duplicate ids")
	}
	if err := registry.Register(ThemeEntry{ID: "custom:nameless"}); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if err := registry.Apply("custom:nameless"); err == nil {
		t.Error("applying an entry without a source path should fail")
	}
	if _, err := NewRegistry(RegistryOptions{Entries: []ThemeEntry{
		{ID: "custom:dupe", Source: SourceCustom, Path: "/tmp/does-not-matter.json"},
		{ID: "custom:dupe", Source: SourceCustom, Path: "/tmp/does-not-matter.json"},
	}}); err == nil {
		t.Error("NewRegistry should reject duplicate entry ids")
	}
}

func TestRegistryConcurrentReadsAndSwaps(t *testing.T) {
	dir := t.TempDir()
	themePath := writeThemeFile(t, filepath.Join(dir, "swap.json"), `{
  "name": "Swap",
  "type": "dark",
  "colors": {
    "editor.background": "#13131F",
    "editor.foreground": "#EFEFF9",
    "honeycomb.amber": "#39D353"
  }
}`)
	entry := ThemeEntry{
		ID:     "custom:swap",
		Name:   "Swap",
		Kind:   KindDark,
		Source: SourceCustom,
		Path:   themePath,
		Root:   dir,
	}
	registry := newTestRegistry(t, RegistryOptions{Entries: []ThemeEntry{entry}})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel := registry.Subscribe(ctx)

	themeIDs := []string{PresetMidnightPlumDarkID, PresetDaylightHoneycombID, entry.ID}
	var workGroup sync.WaitGroup
	var drainGroup sync.WaitGroup

	// Readers hammer the lock-free palette pointer.
	for reader := 0; reader < 8; reader++ {
		workGroup.Add(1)
		go func() {
			defer workGroup.Done()
			for i := 0; i < 150; i++ {
				palette := registry.Current()
				if palette == nil {
					t.Error("Current returned nil during concurrent swaps")
					return
				}
				if palette.BgCanvas == "" || palette.TextPrimary == "" {
					t.Error("observed a palette with empty tokens")
					return
				}
				active := registry.Active()
				if active.ID == "" {
					t.Error("Active returned an empty entry during concurrent swaps")
					return
				}
			}
		}()
	}

	// One goroutine drains the subscription until the context closes it.
	drainGroup.Add(1)
	go func() {
		defer drainGroup.Done()
		for range channel {
		}
	}()

	// Writers alternate theme switches, overrides and accent pinning.
	for writer := 0; writer < 3; writer++ {
		writer := writer
		workGroup.Add(1)
		go func() {
			defer workGroup.Done()
			for i := 0; i < 40; i++ {
				if err := registry.Apply(themeIDs[(i+writer)%len(themeIDs)]); err != nil {
					t.Errorf("Apply returned error: %v", err)
					return
				}
				if err := registry.ApplyOverrides(map[string]string{"accentBot": "#4455FF"}); err != nil {
					t.Errorf("ApplyOverrides returned error: %v", err)
					return
				}
				if err := registry.SetPreserveHoneyAccent(i%2 == 0); err != nil {
					t.Errorf("SetPreserveHoneyAccent returned error: %v", err)
					return
				}
				if err := registry.ApplyOverrides(nil); err != nil {
					t.Errorf("clearing overrides returned error: %v", err)
					return
				}
			}
		}()
	}

	workGroup.Wait()

	if got := registry.Generation(); got < 100 {
		t.Errorf("generation = %d, want every publication to be counted", got)
	}
	if got := registry.subscriberCount(); got != 1 {
		t.Errorf("subscriber count = %d, want 1 while the context is alive", got)
	}

	cancel()
	drainGroup.Wait()
	if got := registry.subscriberCount(); got != 0 {
		t.Errorf("subscriber count after cancel = %d, want 0", got)
	}
}
