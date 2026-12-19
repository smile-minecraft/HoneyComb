package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
)

// ErrThemeImport reports a VS Code theme file the shell could not import.
var ErrThemeImport = errors.New("app: theme import failed")

// importedThemePrefix namespaces the ids of imported themes, so an import
// never collides with a preset or a scanned extension theme.
const importedThemePrefix = "imported-"

// maxThemeFileBytes bounds the size of a theme file the shell parses.
const maxThemeFileBytes = 4 << 20

// ImportedTheme is one VS Code theme file the user imported into the shell.
type ImportedTheme struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// importedEntries turns the persisted imports into registry entries, skipping
// any file that no longer parses so a moved theme never blocks the start.
func importedEntries(imports []ImportedTheme) ([]theme.ThemeEntry, []ImportedTheme) {
	entries := make([]theme.ThemeEntry, 0, len(imports))
	kept := make([]ImportedTheme, 0, len(imports))
	seen := map[string]bool{}
	for _, imported := range imports {
		if imported.ID == "" || seen[imported.ID] {
			continue
		}
		result, err := parseThemeFile(imported.Path)
		if err != nil {
			continue
		}
		seen[imported.ID] = true
		entries = append(entries, importedEntry(imported.ID, imported.Path, result))
		kept = append(kept, imported)
	}
	return entries, kept
}

// importedEntry builds the registry entry of one parsed theme file.
func importedEntry(id, path string, result *theme.ParseResult) theme.ThemeEntry {
	name := strings.TrimSpace(result.Name)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return theme.ThemeEntry{
		ID:     id,
		Name:   name,
		Kind:   result.Kind,
		Source: theme.SourceCustom,
		Path:   path,
		Root:   filepath.Dir(path),
		Label:  "Imported",
	}
}

// parseThemeFile validates and parses one theme file.
func parseThemeFile(path string) (*theme.ParseResult, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrThemeImport, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %s is a directory", ErrThemeImport, path)
	}
	if info.Size() > maxThemeFileBytes {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrThemeImport, path, maxThemeFileBytes)
	}
	result, err := theme.ParseFile(path, theme.ParseOptions{Root: filepath.Dir(path)})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrThemeImport, err)
	}
	return result, nil
}

// importedID derives a stable id for an imported theme file from its name.
func importedID(name, path string) string {
	base := name
	if strings.TrimSpace(base) == "" {
		base = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	slug := b.String()
	if slug == "" {
		slug = "theme"
	}
	return importedThemePrefix + slug
}

// ImportedThemes lists the VS Code themes imported into the shell.
func (s *Shell) ImportedThemes() []ImportedTheme {
	return append([]ImportedTheme(nil), s.imported...)
}

// ImportTheme parses a VS Code *-color-theme.json or JSONC file, registers it
// and hot switches every pane and the syntax colours to it without a restart.
// Importing the same file again re-selects it instead of duplicating it.
func (s *Shell) ImportTheme(path string) (ThemeUpdate, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ThemeUpdate{}, fmt.Errorf("%w: a theme file path is required", ErrThemeImport)
	}
	if strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return ThemeUpdate{}, fmt.Errorf("%w: %v", ErrThemeImport, err)
	}
	for _, existing := range s.imported {
		if existing.Path == abs {
			return s.SelectTheme(existing.ID)
		}
	}
	result, err := parseThemeFile(abs)
	if err != nil {
		return ThemeUpdate{}, err
	}
	id := importedID(result.Name, abs)
	taken := map[string]bool{}
	for _, entry := range s.registry.List() {
		taken[entry.ID] = true
	}
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", importedID(result.Name, abs), n)
	}
	entry := importedEntry(id, abs, result)
	if err := s.registry.Register(entry); err != nil {
		return ThemeUpdate{}, fmt.Errorf("%w: %v", ErrThemeImport, err)
	}
	s.imported = append(s.imported, ImportedTheme{ID: id, Name: entry.Name, Path: abs})
	return s.SelectTheme(id)
}

// themeListed reports whether id names a preset or one of entries; an empty
// id is listed, since it selects the default preset.
func themeListed(id string, entries []theme.ThemeEntry) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return true
	}
	if _, ok := theme.BuiltinEntry(id); ok {
		return true
	}
	for _, entry := range entries {
		if entry.ID == id {
			return true
		}
	}
	return false
}
