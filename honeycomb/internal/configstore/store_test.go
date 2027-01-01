package configstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func studioOrigin() protocol.ConfigOrigin {
	return protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalStudio,
		ClientID:  "studio-1",
		SessionID: "local",
	}
}

func leadOrigin() protocol.ConfigOrigin {
	return protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalLeadAgent,
		ClientID:  "lead-1",
		SessionID: "sess-1",
	}
}

func setMutationFor(t *testing.T, path string, value any) protocol.ConfigMutation {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	return protocol.ConfigMutation{Path: path, Op: protocol.ConfigMutationSet, Value: raw}
}

func openStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return store
}

func TestSettingsSchemaBoundsAndReadOnlyTrustBoundary(t *testing.T) {
	schema, err := SettingsSchema()
	if err != nil {
		t.Fatalf("SettingsSchema: %v", err)
	}
	scale, ok := schema.Field("appearance.uiScale")
	if !ok {
		t.Fatal("appearance.uiScale is missing from the schema")
	}
	if scale.Minimum == nil || *scale.Minimum != MinUIScale {
		t.Fatalf("appearance.uiScale minimum = %v, want %v", scale.Minimum, MinUIScale)
	}
	if scale.Maximum == nil || *scale.Maximum != MaxUIScale {
		t.Fatalf("appearance.uiScale maximum = %v, want %v", scale.Maximum, MaxUIScale)
	}
	size, ok := schema.Field("appearance.fontSize")
	if !ok {
		t.Fatal("appearance.fontSize is missing from the schema")
	}
	if size.Minimum == nil || *size.Minimum != MinFontSize || size.Maximum == nil || *size.Maximum != MaxFontSize {
		t.Fatalf("appearance.fontSize bounds = %v..%v, want %v..%v", size.Minimum, size.Maximum, MinFontSize, MaxFontSize)
	}
	for _, path := range []string{"workspace.requireTrust", "workspace.loopbackOnly", "workspace.credentialsReadable"} {
		field, ok := schema.Field(path)
		if !ok {
			t.Fatalf("%s is missing from the schema", path)
		}
		if !field.ReadOnly {
			t.Fatalf("%s must be read only, so no scope can switch a boundary off", path)
		}
	}
}

func TestOpenCreatesRevisionOne(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if store.Revision() != 1 {
		t.Fatalf("revision = %d, want 1", store.Revision())
	}
	if _, err := os.Stat(filepath.Join(dir, ConfigFileName)); err != nil {
		t.Fatalf("config file: %v", err)
	}
	settings := store.Settings()
	if settings.Appearance.UIScale != 1 || settings.Appearance.FontSize != 14 {
		t.Fatalf("defaults = %+v, want scale 1 and font 14", settings.Appearance)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.Revision() != store.Revision() {
		t.Fatalf("reopened revision = %d, want %d", reopened.Revision(), store.Revision())
	}
}

func TestPatchAppliesAndPublishesOrigin(t *testing.T) {
	store := openStore(t)
	var events []protocol.ConfigChangedEvent
	cancel := store.Subscribe(func(event protocol.ConfigChangedEvent) { events = append(events, event) })
	defer cancel()

	result, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           leadOrigin(),
		Mutations: []protocol.ConfigMutation{
			setMutationFor(t, "appearance.uiScale", 1.5),
			setMutationFor(t, "appearance.theme", "light"),
		},
		Reason: "the lead agent scaled the interface",
	})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if result.Revision != 2 || result.PreviousRevision != 1 {
		t.Fatalf("result = %+v, want revision 2 from 1", result)
	}
	if !slices.Equal(result.Applied, []string{"appearance.uiScale", "appearance.theme"}) {
		t.Fatalf("applied = %v", result.Applied)
	}
	if got := store.Settings().Appearance.UIScale; got != 1.5 {
		t.Fatalf("uiScale = %v, want 1.5", got)
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].Origin != leadOrigin() {
		t.Fatalf("event origin = %+v, want %+v", events[0].Origin, leadOrigin())
	}
	if events[0].Revision != 2 || events[0].PreviousRevision != 1 {
		t.Fatalf("event revision = %d from %d", events[0].Revision, events[0].PreviousRevision)
	}
	if err := events[0].Validate(); err != nil {
		t.Fatalf("event is not valid: %v", err)
	}
}

func TestPatchRefusesStaleRevision(t *testing.T) {
	store := openStore(t)
	if _, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: 1,
		Origin:           studioOrigin(),
		Mutations:        []protocol.ConfigMutation{setMutationFor(t, "appearance.fontSize", 16)},
	}); err != nil {
		t.Fatalf("first patch: %v", err)
	}
	_, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: 1,
		Origin:           studioOrigin(),
		Mutations:        []protocol.ConfigMutation{setMutationFor(t, "appearance.fontSize", 18)},
	})
	if !IsRevisionConflict(err) {
		t.Fatalf("second patch error = %v, want a revision conflict", err)
	}
	var conflict *RevisionConflictError
	if !errors.As(err, &conflict) || conflict.Current != 2 {
		t.Fatalf("conflict = %+v, want current revision 2", conflict)
	}
	if got := store.Settings().Appearance.FontSize; got != 16 {
		t.Fatalf("fontSize = %d, want 16: a refused patch changes nothing", got)
	}
}

func TestPatchDryRunWritesNothing(t *testing.T) {
	store := openStore(t)
	result, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           studioOrigin(),
		Mutations:        []protocol.ConfigMutation{setMutationFor(t, "appearance.fontSize", 20)},
		DryRun:           true,
	})
	if err != nil {
		t.Fatalf("dry run patch: %v", err)
	}
	if !result.DryRun || result.Revision != 2 {
		t.Fatalf("result = %+v, want a dry run at revision 2", result)
	}
	if store.Revision() != 1 || store.Settings().Appearance.FontSize != 14 {
		t.Fatalf("dry run changed the store: revision %d, font %d", store.Revision(), store.Settings().Appearance.FontSize)
	}
}

func TestPatchRefusesOutOfRangeL1Values(t *testing.T) {
	store := openStore(t)
	cases := []struct {
		name  string
		path  string
		value any
	}{
		{"scale below minimum", "appearance.uiScale", 0.5},
		{"scale above maximum", "appearance.uiScale", 2.5},
		{"font below minimum", "appearance.fontSize", 8},
		{"font above maximum", "appearance.fontSize", 40},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.Patch(protocol.ConfigPatch{
				ExpectedRevision: store.Revision(),
				Origin:           leadOrigin(),
				Mutations:        []protocol.ConfigMutation{setMutationFor(t, tc.path, tc.value)},
			})
			if err == nil {
				t.Fatalf("patch of %s = %v was accepted", tc.path, tc.value)
			}
			if store.Revision() != 1 {
				t.Fatalf("revision = %d, want 1: a refused patch writes nothing", store.Revision())
			}
		})
	}
}

func TestPatchRefusesLowContrastCustomColours(t *testing.T) {
	store := openStore(t)
	mutation := protocol.ConfigMutation{
		Path:  "appearance.colors",
		Key:   "editor.foreground",
		Op:    protocol.ConfigMutationSet,
		Value: json.RawMessage(`{"foreground":"#777777","background":"#888888"}`),
	}
	_, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           leadOrigin(),
		Mutations:        []protocol.ConfigMutation{mutation},
	})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("low contrast patch error = %v, want ErrInvalidConfig", err)
	}
	readable := protocol.ConfigMutation{
		Path:  "appearance.colors",
		Key:   "editor.foreground",
		Op:    protocol.ConfigMutationSet,
		Value: json.RawMessage(`{"foreground":"#f5f5f5","background":"#101010"}`),
	}
	result, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           leadOrigin(),
		Mutations:        []protocol.ConfigMutation{readable},
	})
	if err != nil {
		t.Fatalf("readable patch: %v", err)
	}
	if !slices.Equal(result.Applied, []string{"appearance.colors.editor.foreground"}) {
		t.Fatalf("applied = %v, want the collection entry path", result.Applied)
	}
	if store.Settings().Appearance.Colors["editor.foreground"].Foreground != "#f5f5f5" {
		t.Fatalf("colour override was not stored: %+v", store.Settings().Appearance.Colors)
	}
}

func TestPatchRefusesWorkspaceTrustBoundary(t *testing.T) {
	store := openStore(t)
	for _, path := range []string{"workspace.requireTrust", "workspace.loopbackOnly", "workspace.credentialsReadable"} {
		_, err := store.Patch(protocol.ConfigPatch{
			ExpectedRevision: store.Revision(),
			Origin:           leadOrigin(),
			Mutations:        []protocol.ConfigMutation{setMutationFor(t, path, false)},
		})
		if err == nil {
			t.Fatalf("patch of %s was accepted", path)
		}
		if IsRevisionConflict(err) {
			t.Fatalf("patch of %s reported a revision conflict instead of a refusal: %v", path, err)
		}
	}
	if !store.Settings().Workspace.RequireTrust || !store.Settings().Workspace.LoopbackOnly {
		t.Fatal("the workspace trust boundary changed")
	}
}

func TestRollbackRestoresEarlierValues(t *testing.T) {
	store := openStore(t)
	if _, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: 1,
		Origin:           studioOrigin(),
		Mutations:        []protocol.ConfigMutation{setMutationFor(t, "appearance.fontSize", 18)},
	}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	var events []protocol.ConfigChangedEvent
	cancel := store.Subscribe(func(event protocol.ConfigChangedEvent) { events = append(events, event) })
	defer cancel()

	result, err := store.Rollback(protocol.ConfigRollback{
		ExpectedRevision: 2,
		TargetRevision:   1,
		Origin:           leadOrigin(),
		Reason:           "restore the default font size",
	})
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if result.Revision != 3 || result.TargetRevision != 1 {
		t.Fatalf("result = %+v, want revision 3 from target 1", result)
	}
	if got := store.Settings().Appearance.FontSize; got != 14 {
		t.Fatalf("fontSize after rollback = %d, want 14", got)
	}
	if len(events) != 1 || events[0].Revision != 3 {
		t.Fatalf("rollback events = %+v", events)
	}
	// A store keeps a bounded history, so a revision that fell out of it is
	// refused instead of being reported as a rollback that did nothing.
	store.mu.Lock()
	store.limit = 1
	store.mu.Unlock()
	for i := 0; i < 2; i++ {
		if _, err := store.Patch(protocol.ConfigPatch{
			ExpectedRevision: store.Revision(),
			Origin:           studioOrigin(),
			Mutations:        []protocol.ConfigMutation{setMutationFor(t, "appearance.fontSize", 16+i)},
		}); err != nil {
			t.Fatalf("patch %d: %v", i, err)
		}
	}
	if _, err := store.Rollback(protocol.ConfigRollback{
		ExpectedRevision: store.Revision(),
		TargetRevision:   1,
		Origin:           studioOrigin(),
	}); !errors.Is(err, ErrUnknownRevision) {
		t.Fatalf("rollback to a dropped revision error = %v, want ErrUnknownRevision", err)
	}
	if revs := store.KeptRevisions(); !slices.Equal(revs, []int64{store.Revision()}) {
		t.Fatalf("kept revisions = %v, want only the current revision %d", revs, store.Revision())
	}
}

func TestApplyFileChangeIsIdempotentAndOriginAware(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ConfigFileName))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if _, applied, err := store.ApplyFileChange(raw); err != nil || applied {
		t.Fatalf("unchanged document applied = %v, err = %v", applied, err)
	}
	var file persisted
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	file.Values["appearance"] = map[string]any{"theme": "light", "uiScale": 1.25, "fontSize": 15, "colors": map[string]any{}}
	hello, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("encode config: %v", err)
	}
	event, applied, err := store.ApplyFileChange(hello)
	if err != nil || !applied {
		t.Fatalf("changed document applied = %v, err = %v", applied, err)
	}
	if event.Origin.Kind != protocol.CallerScopeLocalStudio {
		t.Fatalf("file change origin = %+v, want the local studio", event.Origin)
	}
	if store.Settings().Appearance.Theme != "light" || store.Revision() != 2 {
		t.Fatalf("store after file change: theme %q revision %d", store.Settings().Appearance.Theme, store.Revision())
	}
	if _, applied, err := store.ApplyFileChange(hello); err != nil || applied {
		t.Fatalf("second apply = %v, err = %v: a file change is folded in once", applied, err)
	}
}

func TestContrastRatioMatchesWCAGReference(t *testing.T) {
	black, err := ContrastRatio("#000000", "#ffffff")
	if err != nil {
		t.Fatalf("ContrastRatio: %v", err)
	}
	if black < 20.9 || black > 21.1 {
		t.Fatalf("black on white = %v, want 21:1", black)
	}
	same, err := ContrastRatio("#123456", "#123456")
	if err != nil {
		t.Fatalf("ContrastRatio: %v", err)
	}
	if same < 0.99 || same > 1.01 {
		t.Fatalf("same colour = %v, want 1:1", same)
	}
	if _, err := ContrastRatio("red", "#ffffff"); err == nil {
		t.Fatal("a colour that is not #rrggbb was accepted")
	}
}
