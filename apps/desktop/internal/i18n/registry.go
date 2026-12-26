package i18n

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// builtinPluginFS embeds every built-in language plugin directory: each holds
// a manifest.json and a messages.json.
//
//go:embed plugins/*/*.json
var builtinPluginFS embed.FS

// Source reports where a language plugin was loaded from.
type Source string

const (
	// SourceBuiltin is a language plugin embedded in the binary.
	SourceBuiltin Source = "builtin"
	// SourcePlugin is a language pack contributed by an installed plugin.
	SourcePlugin Source = "plugin"
	// SourceLocalDir is a standalone language pack from the locales directory.
	SourceLocalDir Source = "local"
)

// LanguagePlugin is the metadata of one active language plugin together with
// its translation coverage against the English base key set.
type LanguagePlugin struct {
	ID              string   `json:"id"`
	Code            Locale   `json:"locale"`
	NativeLabel     string   `json:"nativeLabel"`
	EnglishName     string   `json:"englishName"`
	Aliases         []string `json:"aliases,omitempty"`
	Fallback        Locale   `json:"fallback,omitempty"`
	Version         string   `json:"version,omitempty"`
	Maintainers     []string `json:"maintainers,omitempty"`
	Source          Source   `json:"source"`
	Path            string   `json:"path,omitempty"`
	TranslatedCount int      `json:"translatedCount"`
	TotalKeys       int      `json:"totalKeys"`
}

// ScanOptions selects the local directories the language pack scanner reads.
// Both are injected so tests never touch a real home directory.
type ScanOptions struct {
	// LocalesDir is a folder whose immediate subdirectories each hold a
	// standalone language pack: manifest.json and a messages file.
	LocalesDir string
	// PluginsDir is a folder whose immediate subdirectories each hold a
	// HoneyComb plugin manifest.json that may contribute locales.
	PluginsDir string
}

// localeManifest is the declarative manifest of a standalone language pack.
type localeManifest struct {
	ID          string   `json:"id"`
	Locale      string   `json:"locale"`
	NativeLabel string   `json:"nativeLabel"`
	EnglishName string   `json:"englishName"`
	Aliases     []string `json:"aliases,omitempty"`
	Fallback    string   `json:"fallback,omitempty"`
	Version     string   `json:"version,omitempty"`
	Maintainers []string `json:"maintainers,omitempty"`
	Messages    string   `json:"messages"`
}

// validate checks the required fields and rejects whitespace in codes.
func (m localeManifest) validate() error {
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("manifest: id is required")
	}
	if strings.TrimSpace(m.Locale) == "" {
		return errors.New("manifest: locale is required")
	}
	if hasWhitespace(m.Locale) {
		return fmt.Errorf("manifest: locale %q must not contain whitespace", m.Locale)
	}
	if strings.TrimSpace(m.NativeLabel) == "" {
		return errors.New("manifest: nativeLabel is required")
	}
	if strings.TrimSpace(m.EnglishName) == "" {
		return errors.New("manifest: englishName is required")
	}
	if strings.TrimSpace(m.Messages) == "" {
		return errors.New("manifest: messages is required")
	}
	if hasWhitespace(m.Fallback) {
		return fmt.Errorf("manifest: fallback %q must not contain whitespace", m.Fallback)
	}
	for _, alias := range m.Aliases {
		if strings.TrimSpace(alias) == "" || hasWhitespace(alias) {
			return fmt.Errorf("manifest: alias %q must be non-empty without whitespace", alias)
		}
	}
	return nil
}

// hasWhitespace reports whether value contains any whitespace character.
func hasWhitespace(value string) bool {
	return strings.ContainsAny(value, " \t\n\r")
}

// languageEntry is one active language plugin with its translation table.
type languageEntry struct {
	plugin   LanguagePlugin
	messages map[string]string
}

// registryState is an immutable snapshot of the registry. LoadExternal builds
// a fresh state and swaps it in under the registry mutex.
type registryState struct {
	entries   []*languageEntry
	byLower   map[string]*languageEntry
	aliases   map[string]Locale
	aliasKeys []string
	base      map[string]string
	baseKeys  []string
}

// Registry owns the active set of language plugins and serves lookups.
type Registry struct {
	mu    sync.RWMutex
	state *registryState
}

// defaultRegistry is the process-wide registry behind Supported, Normalize,
// IsValid, T and Tf.
var defaultRegistry = NewRegistry()

// NewRegistry builds a registry preloaded with the embedded built-in language
// plugins.
func NewRegistry() *Registry {
	return &Registry{state: newBuiltinState()}
}

// newRegistryState returns an empty state with its lookup maps initialized.
func newRegistryState() *registryState {
	return &registryState{
		entries: make([]*languageEntry, 0, 8),
		byLower: make(map[string]*languageEntry, 8),
		aliases: make(map[string]Locale, 24),
	}
}

// newBuiltinState loads the embedded built-in language plugins into a fresh
// state. Embedded assets are part of the binary, so a broken one is a build
// defect and panics loudly.
func newBuiltinState() *registryState {
	state := newRegistryState()
	if err := state.loadBuiltin(); err != nil {
		panic("i18n: embedded language plugins are invalid: " + err.Error())
	}
	state.finalize()
	return state
}

// Supported returns every supported locale option in display order.
func (r *Registry) Supported() []Option {
	state := r.snapshot()
	out := make([]Option, 0, len(state.entries))
	for _, entry := range state.entries {
		out = append(out, Option{
			Code:        entry.plugin.Code,
			NativeLabel: entry.plugin.NativeLabel,
			EnglishName: entry.plugin.EnglishName,
		})
	}
	return out
}

// Plugins returns the metadata of every active language plugin.
func (r *Registry) Plugins() []LanguagePlugin {
	state := r.snapshot()
	out := make([]LanguagePlugin, 0, len(state.entries))
	for _, entry := range state.entries {
		out = append(out, clonePlugin(entry.plugin))
	}
	return out
}

// clonePlugin returns a copy of plugin whose slices never alias the registry.
func clonePlugin(plugin LanguagePlugin) LanguagePlugin {
	out := plugin
	out.Aliases = append([]string(nil), plugin.Aliases...)
	out.Maintainers = append([]string(nil), plugin.Maintainers...)
	return out
}

// Normalize maps a raw locale code or alias onto a supported Locale, defaulting
// to English when empty or unknown.
func (r *Registry) Normalize(raw string) Locale {
	return r.snapshot().normalize(raw)
}

// IsValid reports whether raw names a supported locale code explicitly.
func (r *Registry) IsValid(raw string) bool {
	state := r.snapshot()
	clean := normalizeCode(raw)
	if clean == "" {
		return false
	}
	_, ok := state.byLower[clean]
	return ok
}

// T translates an English UI phrase or key into locale. Unknown keys fall back
// to the fallback chain and finally to the input text so missing translations
// never render blank labels.
func (r *Registry) T(locale Locale, key string) string {
	return r.snapshot().translate(locale, key)
}

// Tf formats a translated format string with args.
func (r *Registry) Tf(locale Locale, key string, args ...any) string {
	return fmt.Sprintf(r.T(locale, key), args...)
}

// LoadExternal rescans the external language pack directories together with the
// built-in plugins and swaps the result into the registry. Missing directories
// count as empty and broken packs are skipped so one bad pack never hides the
// rest. It returns the number of active language plugins after the scan.
func (r *Registry) LoadExternal(opts ScanOptions) (int, error) {
	state := newRegistryState()
	if err := state.loadBuiltin(); err != nil {
		return 0, fmt.Errorf("i18n: load built-in language plugins: %w", err)
	}
	if err := state.scanExternal(opts); err != nil {
		return 0, err
	}
	state.finalize()
	r.mu.Lock()
	r.state = state
	cnt := len(state.entries)
	r.mu.Unlock()
	return cnt, nil
}

// snapshot returns the current immutable state.
func (r *Registry) snapshot() *registryState {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state
}

// loadBuiltin reads every embedded plugin directory in a stable order.
func (s *registryState) loadBuiltin() error {
	dirs, err := fs.ReadDir(builtinPluginFS, "plugins")
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		base := path.Join("plugins", dir.Name())
		manifestData, err := fs.ReadFile(builtinPluginFS, path.Join(base, "manifest.json"))
		if err != nil {
			return fmt.Errorf("%s: read manifest: %w", base, err)
		}
		var manifest localeManifest
		if err := json.Unmarshal(manifestData, &manifest); err != nil {
			return fmt.Errorf("%s: decode manifest: %w", base, err)
		}
		if err := manifest.validate(); err != nil {
			return fmt.Errorf("%s: %w", base, err)
		}
		cleaned, err := cleanRelativePath(manifest.Messages)
		if err != nil {
			return fmt.Errorf("%s: messages path: %w", base, err)
		}
		joined := path.Join(base, cleaned)
		if !strings.HasPrefix(joined, base+"/") {
			return fmt.Errorf("%s: messages path %q escapes the plugin directory", base, manifest.Messages)
		}
		messagesData, err := fs.ReadFile(builtinPluginFS, joined)
		if err != nil {
			return fmt.Errorf("%s: read messages: %w", joined, err)
		}
		messages, err := decodeMessages(messagesData)
		if err != nil {
			return fmt.Errorf("%s: %w", joined, err)
		}
		s.add(LanguagePlugin{
			ID:          manifest.ID,
			Code:        Locale(manifest.Locale),
			NativeLabel: manifest.NativeLabel,
			EnglishName: manifest.EnglishName,
			Aliases:     manifest.Aliases,
			Fallback:    Locale(manifest.Fallback),
			Version:     manifest.Version,
			Maintainers: manifest.Maintainers,
			Source:      SourceBuiltin,
			Path:        base,
		}, messages)
	}
	return nil
}

// scanExternal loads standalone locale packs and plugin contributed locales.
func (s *registryState) scanExternal(opts ScanOptions) error {
	if dir := strings.TrimSpace(opts.LocalesDir); dir != "" {
		if err := s.scanLocaleDir(dir); err != nil {
			return err
		}
	}
	if dir := strings.TrimSpace(opts.PluginsDir); dir != "" {
		if err := s.scanPluginDir(dir); err != nil {
			return err
		}
	}
	return nil
}

// scanLocaleDir walks <dir>/<pack>/manifest.json standalone language packs.
func (s *registryState) scanLocaleDir(dir string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("i18n: resolve locales directory %q: %w", dir, err)
	}
	children, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("i18n: read locales directory %q: %w", absDir, err)
	}
	for _, child := range children {
		// Symlinked pack folders are skipped: containment stays lexical so no
		// pack can reach outside the injected locales directory.
		if !child.IsDir() {
			continue
		}
		packDir := filepath.Join(absDir, child.Name())
		manifestData, err := os.ReadFile(filepath.Join(packDir, "manifest.json"))
		if err != nil {
			continue
		}
		var manifest localeManifest
		if err := json.Unmarshal(manifestData, &manifest); err != nil {
			continue
		}
		if err := manifest.validate(); err != nil {
			continue
		}
		messages, err := readMessagesFile(packDir, manifest.Messages)
		if err != nil {
			continue
		}
		s.add(LanguagePlugin{
			ID:          manifest.ID,
			Code:        Locale(manifest.Locale),
			NativeLabel: manifest.NativeLabel,
			EnglishName: manifest.EnglishName,
			Aliases:     manifest.Aliases,
			Fallback:    Locale(manifest.Fallback),
			Version:     manifest.Version,
			Maintainers: manifest.Maintainers,
			Source:      SourceLocalDir,
			Path:        packDir,
		}, messages)
	}
	return nil
}

// scanPluginDir walks <dir>/<plugin>/manifest.json HoneyComb plugin manifests
// and loads the locales they contribute.
func (s *registryState) scanPluginDir(dir string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("i18n: resolve plugins directory %q: %w", dir, err)
	}
	children, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("i18n: read plugins directory %q: %w", absDir, err)
	}
	for _, child := range children {
		if !child.IsDir() {
			continue
		}
		pluginDir := filepath.Join(absDir, child.Name())
		manifestData, err := os.ReadFile(filepath.Join(pluginDir, "manifest.json"))
		if err != nil {
			continue
		}
		var manifest protocol.PluginManifest
		if err := json.Unmarshal(manifestData, &manifest); err != nil {
			continue
		}
		for _, locale := range manifest.Contributes.Locales {
			if err := locale.Validate(); err != nil {
				continue
			}
			messages, err := readMessagesFile(pluginDir, locale.Path)
			if err != nil {
				continue
			}
			s.add(LanguagePlugin{
				ID:          locale.ID,
				Code:        Locale(locale.Locale),
				NativeLabel: locale.NativeLabel,
				EnglishName: locale.EnglishName,
				Aliases:     locale.Aliases,
				Fallback:    Locale(locale.Fallback),
				Version:     manifest.Version,
				Maintainers: pluginMaintainers(manifest),
				Source:      SourcePlugin,
				Path:        pluginDir,
			}, messages)
		}
	}
	return nil
}

// pluginMaintainers names the plugin that ships a contributed locale pack.
func pluginMaintainers(manifest protocol.PluginManifest) []string {
	name := strings.TrimSpace(manifest.Name)
	if name == "" {
		name = strings.TrimSpace(manifest.ID)
	}
	if name == "" {
		return nil
	}
	return []string{name}
}

// readMessagesFile resolves rel under base, rejecting absolute paths, parent
// escapes and symlinked escapes, then decodes the flat JSON translation table.
func readMessagesFile(base, rel string) (map[string]string, error) {
	resolved, err := resolveWithin(base, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("i18n: messages file %q is missing", rel)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, err
	}
	return decodeMessages(data)
}

// decodeMessages parses a flat JSON object of string translations.
func decodeMessages(data []byte) (map[string]string, error) {
	var messages map[string]string
	if err := json.Unmarshal(data, &messages); err != nil {
		return nil, fmt.Errorf("decode messages: %w", err)
	}
	if messages == nil {
		return nil, errors.New("messages must be a JSON object")
	}
	return messages, nil
}

// add registers or merges one language plugin. External packs that reuse an
// active locale merge over its messages (external wins) and take over its
// metadata; a new locale is appended.
func (s *registryState) add(plugin LanguagePlugin, messages map[string]string) {
	plugin.ID = strings.TrimSpace(plugin.ID)
	plugin.Code = Locale(strings.TrimSpace(string(plugin.Code)))
	plugin.NativeLabel = strings.TrimSpace(plugin.NativeLabel)
	plugin.EnglishName = strings.TrimSpace(plugin.EnglishName)
	plugin.Fallback = Locale(strings.TrimSpace(string(plugin.Fallback)))
	plugin.Version = strings.TrimSpace(plugin.Version)
	plugin.Aliases = cleanAliases(plugin.Aliases)
	if plugin.ID == "" || plugin.Code == "" || plugin.NativeLabel == "" || plugin.EnglishName == "" {
		return
	}
	lower := strings.ToLower(string(plugin.Code))

	// Copy messages so callers never share a map with the registry.
	table := make(map[string]string, len(messages))
	for key, value := range messages {
		if strings.TrimSpace(key) == "" {
			continue
		}
		table[key] = value
	}

	if existing, ok := s.byLower[lower]; ok {
		if plugin.ID != existing.plugin.ID {
			if _, taken := s.byIDLookup(plugin.ID); taken {
				return
			}
			existing.plugin.ID = plugin.ID
		}
		for key, value := range table {
			existing.messages[key] = value
		}
		existing.plugin.Source = plugin.Source
		if plugin.Path != "" {
			existing.plugin.Path = plugin.Path
		}
		if plugin.Version != "" {
			existing.plugin.Version = plugin.Version
		}
		if len(plugin.Maintainers) > 0 {
			existing.plugin.Maintainers = plugin.Maintainers
		}
		if plugin.NativeLabel != "" {
			existing.plugin.NativeLabel = plugin.NativeLabel
		}
		if plugin.EnglishName != "" {
			existing.plugin.EnglishName = plugin.EnglishName
		}
		if plugin.Fallback != "" {
			existing.plugin.Fallback = plugin.Fallback
		}
		existing.plugin.Aliases = mergeAliases(existing.plugin.Aliases, plugin.Aliases)
		return
	}

	for _, entry := range s.entries {
		if strings.EqualFold(entry.plugin.ID, plugin.ID) {
			return
		}
	}
	entry := &languageEntry{plugin: plugin, messages: table}
	s.entries = append(s.entries, entry)
	s.byLower[lower] = entry
	return
}

// byIDLookup reports whether any active entry already uses id (case-insensitive).
func (s *registryState) byIDLookup(id string) (*languageEntry, bool) {
	for _, entry := range s.entries {
		if strings.EqualFold(entry.plugin.ID, id) {
			return entry, true
		}
	}
	return nil, false
}

// cleanAliases trims and drops empty aliases.
func cleanAliases(aliases []string) []string {
	if len(aliases) == 0 {
		return nil
	}
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		trimmed := strings.TrimSpace(alias)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// mergeAliases appends unseen aliases preserving order.
func mergeAliases(existing, added []string) []string {
	if len(added) == 0 {
		return existing
	}
	seen := make(map[string]bool, len(existing)+len(added))
	out := make([]string, 0, len(existing)+len(added))
	for _, alias := range existing {
		key := strings.ToLower(alias)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, alias)
	}
	for _, alias := range added {
		key := strings.ToLower(alias)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, alias)
	}
	return out
}

// finalize sorts the entries into display order, rebuilds the alias lookup and
// recomputes translation coverage against the English base key set.
func (s *registryState) finalize() {
	sort.SliceStable(s.entries, func(i, j int) bool {
		ri, rj := localeRank(s.entries[i].plugin.Code), localeRank(s.entries[j].plugin.Code)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(string(s.entries[i].plugin.Code)) < strings.ToLower(string(s.entries[j].plugin.Code))
	})
	s.byLower = make(map[string]*languageEntry, len(s.entries))
	for _, entry := range s.entries {
		s.byLower[strings.ToLower(string(entry.plugin.Code))] = entry
	}

	s.base = map[string]string{}
	s.baseKeys = nil
	if en, ok := s.byLower["en"]; ok {
		s.base = en.messages
		keys := make([]string, 0, len(en.messages))
		for key, value := range en.messages {
			if key != "" && value != "" {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		s.baseKeys = keys
	}
	total := len(s.baseKeys)
	for _, entry := range s.entries {
		translated := 0
		if strings.EqualFold(string(entry.plugin.Code), "en") {
			translated = total
		} else {
			for _, key := range s.baseKeys {
				if entry.messages[key] != "" {
					translated++
				}
			}
		}
		entry.plugin.TranslatedCount = translated
		entry.plugin.TotalKeys = total
	}

	s.aliases = make(map[string]Locale, len(s.entries)*3)
	addAlias := func(key string, code Locale) {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			return
		}
		if _, exists := s.aliases[key]; exists {
			return
		}
		s.aliases[key] = code
	}
	for _, entry := range s.entries {
		addAlias(string(entry.plugin.Code), entry.plugin.Code)
		for _, alias := range entry.plugin.Aliases {
			addAlias(alias, entry.plugin.Code)
		}
	}
	keys := make([]string, 0, len(s.aliases))
	for key := range s.aliases {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	s.aliasKeys = keys
}

// localeRank gives the built-in display order: en, zh-TW, zh-CN, ja, then
// external locales sorted by code.
func localeRank(code Locale) int {
	switch strings.ToLower(string(code)) {
	case "en":
		return 0
	case "zh-tw":
		return 1
	case "zh-cn":
		return 2
	case "ja":
		return 3
	default:
		return 4
	}
}

// normalizeCode folds a raw locale code to its lookup form.
func normalizeCode(raw string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
}

// normalize maps a raw locale code or alias onto a supported Locale.
func (s *registryState) normalize(raw string) Locale {
	clean := normalizeCode(raw)
	if clean == "" {
		return LocaleEN
	}
	if code, ok := s.aliases[clean]; ok {
		return code
	}
	for _, key := range s.aliasKeys {
		if strings.HasPrefix(clean, key+"-") {
			return s.aliases[key]
		}
	}
	return LocaleEN
}

// translate resolves key for locale through its fallback chain and finally the
// English base table.
func (s *registryState) translate(locale Locale, key string) string {
	current := s.normalize(string(locale))
	visited := make(map[string]bool, 4)
	for step := 0; step < 8; step++ {
		lower := strings.ToLower(string(current))
		if visited[lower] {
			break
		}
		visited[lower] = true
		entry, ok := s.byLower[lower]
		if !ok {
			break
		}
		if translated := entry.messages[key]; translated != "" {
			return translated
		}
		next := entry.plugin.Fallback
		if next == "" {
			next = LocaleEN
		}
		if strings.EqualFold(string(next), string(current)) {
			break
		}
		current = s.normalize(string(next))
	}
	if value := s.base[key]; value != "" {
		return value
	}
	return key
}

// cleanRelativePath validates a manifest relative path and returns it in slash
// form. Absolute paths and parent escapes are rejected.
func cleanRelativePath(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", errors.New("path is empty")
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if filepath.IsAbs(trimmed) || strings.HasPrefix(slashed, "/") || filepath.VolumeName(trimmed) != "" {
		return "", fmt.Errorf("path %q must be relative", ref)
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes its directory", ref)
	}
	return cleaned, nil
}

// resolveWithin resolves rel under base, rejecting absolute paths, parent
// escapes and symlinked escapes.
func resolveWithin(base, rel string) (string, error) {
	cleaned, err := cleanRelativePath(rel)
	if err != nil {
		return "", fmt.Errorf("i18n: %w", err)
	}
	cleanBase := filepath.Clean(base)
	resolved := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(cleaned)))
	if !withinRoot(cleanBase, resolved) {
		return "", fmt.Errorf("i18n: path %q escapes %s", rel, cleanBase)
	}
	if realBase, err := filepath.EvalSymlinks(cleanBase); err == nil {
		if realTarget, err := filepath.EvalSymlinks(resolved); err == nil && !withinRoot(realBase, realTarget) {
			return "", fmt.Errorf("i18n: path %q escapes %s through a symlink", rel, cleanBase)
		}
	}
	return resolved, nil
}

// withinRoot reports whether target stays inside root.
func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}
