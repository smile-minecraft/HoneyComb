package theme

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ScanOptions selects the local directories the scanner reads. Both are
// injected so tests never touch a real ~/.vscode or ~/.honeycomb directory.
type ScanOptions struct {
	// ExtensionsDir is a VS Code extensions folder; each immediate
	// subdirectory may hold a package.json that contributes themes.
	ExtensionsDir string
	// ThemesDir is a loose folder of *.json / *.jsonc theme files.
	ThemesDir string
}

// extensionManifest is the subset of a VS Code package.json the scanner reads.
type extensionManifest struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Contributes struct {
		Themes []extensionThemeContribution `json:"themes"`
	} `json:"contributes"`
}

// extensionThemeContribution is one entry of contributes.themes.
type extensionThemeContribution struct {
	Label   string `json:"label"`
	UITheme string `json:"uiTheme"`
	Path    string `json:"path"`
}

// themeHeader is the cheap metadata peek used while scanning.
type themeHeader struct {
	Name   string                     `json:"name"`
	Type   string                     `json:"type"`
	Colors map[string]json.RawMessage `json:"colors"`
}

// Scan discovers local themes. Missing directories are treated as empty;
// entries that escape their directory or cannot be parsed are skipped so one
// broken extension never hides the rest.
func Scan(opts ScanOptions) ([]ThemeEntry, error) {
	entries := make([]ThemeEntry, 0, 8)
	if dir := strings.TrimSpace(opts.ExtensionsDir); dir != "" {
		discovered, err := scanExtensions(dir)
		if err != nil {
			return nil, err
		}
		entries = append(entries, discovered...)
	}
	if dir := strings.TrimSpace(opts.ThemesDir); dir != "" {
		discovered, err := scanThemeDir(dir)
		if err != nil {
			return nil, err
		}
		entries = append(entries, discovered...)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].ID != entries[j].ID {
			return entries[i].ID < entries[j].ID
		}
		return entries[i].Path < entries[j].Path
	})
	return dedupeEntries(entries), nil
}

// scanExtensions walks <dir>/<extension>/package.json manifests.
func scanExtensions(dir string) ([]ThemeEntry, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("theme: resolve extensions directory %q: %w", dir, err)
	}
	children, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("theme: read extensions directory %q: %w", absDir, err)
	}
	entries := make([]ThemeEntry, 0, len(children))
	for _, child := range children {
		// Symlinked extension folders are skipped: containment stays lexical so
		// no manifest can reach outside the injected extensions directory.
		if !child.IsDir() {
			continue
		}
		extensionDir := filepath.Join(absDir, child.Name())
		manifestPath := filepath.Join(extensionDir, "package.json")
		manifestData, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var manifest extensionManifest
		if err := ParseJSONC(manifestData, &manifest); err != nil {
			continue
		}
		for _, contribution := range manifest.Contributes.Themes {
			entry, ok := entryFromContribution(extensionDir, child.Name(), contribution)
			if !ok {
				continue
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// entryFromContribution validates one contributes.themes entry.
func entryFromContribution(extensionDir, extensionName string, contribution extensionThemeContribution) (ThemeEntry, bool) {
	themePath, err := safeJoin(extensionDir, contribution.Path)
	if err != nil {
		return ThemeEntry{}, false
	}
	info, err := os.Stat(themePath)
	if err != nil || !info.Mode().IsRegular() {
		return ThemeEntry{}, false
	}
	sniffedName, sniffedKind, ok := sniffThemeMetadata(themePath)
	if !ok {
		return ThemeEntry{}, false
	}
	kind, ok := kindFromType(contribution.UITheme)
	if !ok {
		kind = sniffedKind
	}
	label := strings.TrimSpace(contribution.Label)
	name := firstNonEmpty(label, sniffedName, fileStem(themePath))
	return ThemeEntry{
		ID:        "extension:" + slugify(extensionName) + ":" + slugify(firstNonEmpty(label, fileStem(themePath))),
		Name:      name,
		Kind:      kind,
		Source:    SourceExtension,
		Path:      themePath,
		Extension: extensionName,
		Label:     label,
		Root:      extensionDir,
	}, true
}

// scanThemeDir walks the loose *.json / *.jsonc files of a theme folder.
func scanThemeDir(dir string) ([]ThemeEntry, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("theme: resolve themes directory %q: %w", dir, err)
	}
	children, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("theme: read themes directory %q: %w", absDir, err)
	}
	entries := make([]ThemeEntry, 0, len(children))
	for _, child := range children {
		if child.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(child.Name())) {
		case ".json", ".jsonc":
		default:
			continue
		}
		info, err := child.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		themePath := filepath.Join(absDir, child.Name())
		sniffedName, kind, ok := sniffThemeMetadata(themePath)
		if !ok {
			continue
		}
		stem := fileStem(themePath)
		entries = append(entries, ThemeEntry{
			ID:     "custom:" + slugify(stem),
			Name:   firstNonEmpty(sniffedName, stem),
			Kind:   kind,
			Source: SourceCustom,
			Path:   themePath,
			Root:   absDir,
		})
	}
	return entries, nil
}

// sniffThemeMetadata reads just enough of a theme file to list it.
func sniffThemeMetadata(path string) (string, Kind, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	var header themeHeader
	if err := ParseJSONC(data, &header); err != nil {
		return "", "", false
	}
	kind, ok := kindFromType(header.Type)
	if !ok {
		canvas := ""
		if raw, exists := header.Colors["editor.background"]; exists {
			if decoded, ok := decodeJSONString(raw); ok {
				canvas = decoded
			}
		}
		if inferred, ok := kindFromCanvas(canvas); ok {
			kind = inferred
		} else {
			kind = KindDark
		}
	}
	return strings.TrimSpace(header.Name), kind, true
}

// safeJoin resolves a relative manifest path under base and rejects absolute
// paths, parent escapes and symlinked escapes.
func safeJoin(base, rel string) (string, error) {
	reference := strings.TrimSpace(rel)
	if reference == "" {
		return "", fmt.Errorf("theme: empty theme path")
	}
	if filepath.IsAbs(reference) || strings.HasPrefix(reference, "/") || strings.HasPrefix(reference, "\\") {
		return "", fmt.Errorf("theme: theme path %q must be relative", rel)
	}
	base = filepath.Clean(base)
	resolved := filepath.Clean(filepath.Join(base, filepath.FromSlash(reference)))
	if !withinRoot(base, resolved) {
		return "", fmt.Errorf("theme: theme path %q escapes %s", rel, base)
	}
	if realBase, err := filepath.EvalSymlinks(base); err == nil {
		if realTarget, err := filepath.EvalSymlinks(resolved); err == nil && !withinRoot(realBase, realTarget) {
			return "", fmt.Errorf("theme: theme path %q escapes %s through a symlink", rel, base)
		}
	}
	return resolved, nil
}

// dedupeEntries keeps the first entry for each theme ID.
func dedupeEntries(entries []ThemeEntry) []ThemeEntry {
	seen := make(map[string]bool, len(entries))
	out := make([]ThemeEntry, 0, len(entries))
	for _, entry := range entries {
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		out = append(out, entry)
	}
	return out
}

func fileStem(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// slugify folds a display name into a stable identifier fragment.
func slugify(value string) string {
	var builder strings.Builder
	pendingSeparator := false
	for _, r := range strings.ToLower(strings.TrimSpace(value)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if pendingSeparator && builder.Len() > 0 {
				builder.WriteByte('-')
			}
			pendingSeparator = false
			builder.WriteRune(r)
		default:
			pendingSeparator = true
		}
	}
	slug := builder.String()
	if slug == "" {
		return "theme"
	}
	return slug
}
