package configstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// StudioConfigFileName is the legacy settings file of the desktop studio. Its
// appearance settings used to live beside the daemon settings; the migration
// folds them into the unified config once and never again.
const StudioConfigFileName = "studio.json"

// StudioMigrationOrigin is the origin recorded on the revision the migration
// produces, so every client can tell a migrated setting from one it changed.
func StudioMigrationOrigin() protocol.ConfigOrigin {
	return protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalStudio,
		ClientID:  "studio-migration",
		SessionID: "local",
	}
}

// MigrationResult reports what one studio.json migration did.
type MigrationResult struct {
	// Applied reports that the migration produced a new config revision.
	Applied bool `json:"applied"`
	// AlreadyMigrated reports that this exact file was folded in before, which
	// is what makes running the migration again a no-op.
	AlreadyMigrated bool `json:"alreadyMigrated,omitempty"`
	// Paths names the config paths the migration wrote.
	Paths []string `json:"paths,omitempty"`
	// Skipped names the legacy keys the migration left alone, with the reason.
	Skipped []string `json:"skipped,omitempty"`
	// Revision is the config revision after the migration.
	Revision int64 `json:"revision"`
}

// MigrateStudioJSON folds the legacy studio.json of one data directory into the
// unified config. It is idempotent: the SHA-256 of the migrated file is recorded
// in the config, so running it on every start folds a file in once and never
// again, and a value the unified config already carries is left alone because
// the person who set it wins over the file they migrated away from.
func MigrateStudioJSON(store *Store, path string) (MigrationResult, error) {
	if store == nil {
		return MigrationResult{}, errors.New("configstore: a store is required to migrate studio.json")
	}
	if strings.TrimSpace(path) == "" {
		return MigrationResult{Revision: store.Revision()}, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return MigrationResult{Revision: store.Revision()}, nil
	}
	if err != nil {
		return MigrationResult{}, fmt.Errorf("configstore: reading %s: %w", path, err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	store.mu.Lock()
	previous, seen := store.migrations[StudioConfigFileName]
	store.mu.Unlock()
	if seen && previous == digest {
		return MigrationResult{AlreadyMigrated: true, Revision: store.Revision()}, nil
	}

	var legacy studioSettings
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return MigrationResult{}, fmt.Errorf("configstore: %s is not a studio settings file: %w", path, err)
	}
	settings := store.Settings()
	mutations, skipped := legacyMutations(legacy, settings)
	result := MigrationResult{Skipped: skipped}
	if len(mutations) == 0 {
		if err := store.recordMigration(StudioConfigFileName, digest); err != nil {
			return MigrationResult{}, err
		}
		result.Revision = store.Revision()
		return result, nil
	}
	applied, err := store.Patch(protocol.ConfigPatch{
		ExpectedRevision: store.Revision(),
		Origin:           StudioMigrationOrigin(),
		Mutations:        mutations,
		Reason:           "migrate studio.json into the unified config",
	})
	if err != nil {
		return MigrationResult{}, err
	}
	if err := store.recordMigration(StudioConfigFileName, digest); err != nil {
		return MigrationResult{}, err
	}
	result.Applied = true
	result.Paths = applied.Applied
	result.Revision = applied.Revision
	return result, nil
}

// studioSettings is the slice of the legacy studio.json the migration reads.
// Only the fields the unified config owns are decoded: a field the config does
// not carry is left in the file, where the studio still reads it.
type studioSettings struct {
	ThemeID    string  `json:"themeId"`
	UIScale    float64 `json:"uiScale"`
	UIFontSize int     `json:"uiFontSize"`
}

// legacyMutations turns one legacy settings file into the mutations the unified
// config accepts. A value the unified config already carries wins, an out of
// range value is skipped with a reason instead of being clamped silently, so a
// person can see why the migrated config differs from the file.
func legacyMutations(legacy studioSettings, current Settings) ([]protocol.ConfigMutation, []string) {
	defaults := DefaultSettings()
	var mutations []protocol.ConfigMutation
	var skipped []string
	if theme := strings.TrimSpace(legacy.ThemeID); theme != "" {
		switch {
		case current.Appearance.Theme != defaults.Appearance.Theme:
			skipped = append(skipped, "themeId: appearance.theme is already set")
		default:
			mutations = append(mutations, setMutation("appearance.theme", theme))
		}
	}
	if legacy.UIScale != 0 {
		switch {
		case current.Appearance.UIScale != defaults.Appearance.UIScale:
			skipped = append(skipped, "uiScale: appearance.uiScale is already set")
		case legacy.UIScale < MinUIScale || legacy.UIScale > MaxUIScale:
			skipped = append(skipped, fmt.Sprintf("uiScale: %g is outside %g..%g", legacy.UIScale, MinUIScale, MaxUIScale))
		default:
			mutations = append(mutations, setMutation("appearance.uiScale", legacy.UIScale))
		}
	}
	if legacy.UIFontSize != 0 {
		switch {
		case current.Appearance.FontSize != defaults.Appearance.FontSize:
			skipped = append(skipped, "uiFontSize: appearance.fontSize is already set")
		case legacy.UIFontSize < MinFontSize || legacy.UIFontSize > MaxFontSize:
			skipped = append(skipped, fmt.Sprintf("uiFontSize: %d is outside %d..%d", legacy.UIFontSize, MinFontSize, MaxFontSize))
		default:
			mutations = append(mutations, setMutation("appearance.fontSize", legacy.UIFontSize))
		}
	}
	return mutations, skipped
}

// setMutation builds one set mutation for a plain config field.
func setMutation(path string, value any) protocol.ConfigMutation {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = json.RawMessage("null")
	}
	return protocol.ConfigMutation{Path: path, Op: protocol.ConfigMutationSet, Value: raw}
}

// recordMigration remembers the digest of one migrated legacy file, so the
// migration is a no-op the next time it runs.
func (s *Store) recordMigration(name, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.migrations[name] == digest {
		return nil
	}
	s.migrations[name] = digest
	return s.persistLocked()
}

// MigrationDigest reports the digest recorded for one migrated legacy file, or
// an empty string when it was never migrated. It is what a test asserts on to
// prove the second migration changed nothing.
func (s *Store) MigrationDigest(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.migrations[name]
}
