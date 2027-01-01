package configstore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// patchOf builds the single mutation patch one test applies.
func patchOf(t *testing.T, store *Store, path string, value any) protocol.ConfigPatch {
	t.Helper()
	return protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           studioOrigin(),
		Mutations:        []protocol.ConfigMutation{setMutationFor(t, path, value)},
	}
}

func writeStudioJSON(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, StudioConfigFileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write studio.json: %v", err)
	}
	return path
}

func TestMigrateStudioJSONFoldsAppearanceIn(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	path := writeStudioJSON(t, dir, `{"themeId":"light","uiScale":1.25,"uiFontSize":16,"windowWidth":1440}`)
	result, err := MigrateStudioJSON(store, path)
	if err != nil {
		t.Fatalf("MigrateStudioJSON: %v", err)
	}
	if !result.Applied || result.AlreadyMigrated {
		t.Fatalf("result = %+v, want a first migration", result)
	}
	if !slices.Equal(result.Paths, []string{"appearance.theme", "appearance.uiScale", "appearance.fontSize"}) {
		t.Fatalf("paths = %v", result.Paths)
	}
	appearance := store.Settings().Appearance
	if appearance.Theme != "light" || appearance.UIScale != 1.25 || appearance.FontSize != 16 {
		t.Fatalf("appearance = %+v, want the migrated values", appearance)
	}
	if result.Revision != 2 {
		t.Fatalf("revision = %d, want 2", result.Revision)
	}
}

func TestMigrateStudioJSONIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	path := writeStudioJSON(t, dir, `{"themeId":"light","uiScale":1.25,"uiFontSize":16}`)
	first, err := MigrateStudioJSON(store, path)
	if err != nil {
		t.Fatalf("first migration: %v", err)
	}
	second, err := MigrateStudioJSON(store, path)
	if err != nil {
		t.Fatalf("second migration: %v", err)
	}
	if !second.AlreadyMigrated || second.Applied {
		t.Fatalf("second result = %+v, want a no-op", second)
	}
	if second.Revision != first.Revision || store.Revision() != first.Revision {
		t.Fatalf("second migration moved the revision: %d, %d", second.Revision, store.Revision())
	}
	if store.MigrationDigest(StudioConfigFileName) == "" {
		t.Fatal("the migrated file digest was not recorded")
	}
}

func TestMigrateStudioJSONKeepsTheValueTheUserSet(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := store.Patch(patchOf(t, store, "appearance.theme", "light")); err != nil {
		t.Fatalf("patch: %v", err)
	}
	path := writeStudioJSON(t, dir, `{"themeId":"dark","uiScale":1.25}`)
	result, err := MigrateStudioJSON(store, path)
	if err != nil {
		t.Fatalf("MigrateStudioJSON: %v", err)
	}
	if !result.Applied {
		t.Fatalf("result = %+v, want the font scale to be migrated", result)
	}
	if store.Settings().Appearance.Theme != "light" {
		t.Fatalf("theme = %q, want the value the unified config already carried", store.Settings().Appearance.Theme)
	}
	if store.Settings().Appearance.UIScale != 1.25 {
		t.Fatalf("uiScale = %v, want 1.25", store.Settings().Appearance.UIScale)
	}
	if !slices.Contains(result.Skipped, "themeId: appearance.theme is already set") {
		t.Fatalf("skipped = %v, want the theme to be reported as skipped", result.Skipped)
	}
}

func TestMigrateStudioJSONSkipsOutOfRangeValues(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	path := writeStudioJSON(t, dir, `{"uiScale":4,"uiFontSize":3}`)
	result, err := MigrateStudioJSON(store, path)
	if err != nil {
		t.Fatalf("MigrateStudioJSON: %v", err)
	}
	if result.Applied {
		t.Fatalf("result = %+v, want no change: both values are outside the guard rails", result)
	}
	if len(result.Skipped) != 2 {
		t.Fatalf("skipped = %v, want both values reported", result.Skipped)
	}
	if store.Settings().Appearance.UIScale != 1 || store.Settings().Appearance.FontSize != 14 {
		t.Fatalf("appearance = %+v, want the defaults", store.Settings().Appearance)
	}
	if store.Revision() != 1 {
		t.Fatalf("revision = %d, want 1", store.Revision())
	}
}

func TestMigrateStudioJSONWithoutFileIsANoOp(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	result, err := MigrateStudioJSON(store, filepath.Join(dir, StudioConfigFileName))
	if err != nil {
		t.Fatalf("MigrateStudioJSON: %v", err)
	}
	if result.Applied || result.AlreadyMigrated || result.Revision != 1 {
		t.Fatalf("result = %+v, want a no-op at revision 1", result)
	}
}
