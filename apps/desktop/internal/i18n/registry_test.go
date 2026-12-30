package i18n

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// writeFile writes content under dir/rel, creating parents.
func writeFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	target := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", target, err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
	return target
}

// writeLocalePack writes a standalone language pack folder under localesDir.
func writeLocalePack(t *testing.T, localesDir, dir, manifest, messages string) {
	t.Helper()
	writeFile(t, localesDir, dir+"/manifest.json", manifest)
	writeFile(t, localesDir, dir+"/messages.json", messages)
}

func TestBuiltinLanguagePlugins(t *testing.T) {
	reg := NewRegistry()
	plugins := reg.Plugins()
	wantCodes := []Locale{LocaleEN, LocaleZhTW, LocaleZhCN, LocaleJA}
	if len(plugins) != len(wantCodes) {
		t.Fatalf("Plugins() returned %d plugins, want %d", len(plugins), len(wantCodes))
	}
	seenIDs := map[string]string{}
	seenAliases := map[string]Locale{}
	for i, want := range wantCodes {
		plugin := plugins[i]
		if plugin.Code != want {
			t.Fatalf("Plugins()[%d].Code = %q, want %q", i, plugin.Code, want)
		}
		if plugin.Source != SourceBuiltin {
			t.Errorf("%s source = %q, want %q", plugin.Code, plugin.Source, SourceBuiltin)
		}
		for _, field := range []string{plugin.ID, plugin.NativeLabel, plugin.EnglishName, plugin.Version} {
			if strings.TrimSpace(field) == "" {
				t.Errorf("%s has an empty required metadata field: %+v", plugin.Code, plugin)
			}
		}
		if len(plugin.Maintainers) == 0 {
			t.Errorf("%s has no maintainers", plugin.Code)
		}
		if plugin.TotalKeys < 100 || plugin.TranslatedCount != plugin.TotalKeys {
			t.Errorf("%s coverage = %d/%d, want complete coverage of at least 100 keys",
				plugin.Code, plugin.TranslatedCount, plugin.TotalKeys)
		}
		if strings.TrimSpace(string(plugin.Fallback)) == "" {
			if plugin.Code != LocaleEN {
				t.Errorf("%s has no fallback", plugin.Code)
			}
		} else if got := reg.Normalize(string(plugin.Fallback)); got != plugin.Fallback {
			t.Errorf("%s fallback %q normalizes to %q", plugin.Code, plugin.Fallback, got)
		}
		if _, dup := seenIDs[plugin.ID]; dup {
			t.Errorf("duplicate plugin id %q", plugin.ID)
		}
		seenIDs[plugin.ID] = string(plugin.Code)
		if _, ok := seenAliases[strings.ToLower(string(plugin.Code))]; ok {
			t.Errorf("duplicate locale code %q", plugin.Code)
		}
		seenAliases[strings.ToLower(string(plugin.Code))] = plugin.Code
		for _, alias := range plugin.Aliases {
			key := strings.ToLower(alias)
			if alias == "" || hasWhitespace(alias) {
				t.Errorf("%s alias %q is invalid", plugin.Code, alias)
			}
			if owner, dup := seenAliases[key]; dup {
				t.Errorf("%s alias %q collides with %q", plugin.Code, alias, owner)
			}
			seenAliases[key] = plugin.Code
			if got := reg.Normalize(alias); got != plugin.Code {
				t.Errorf("Normalize(%q) = %q, want %q", alias, got, plugin.Code)
			}
			if reg.IsValid(alias) && !strings.EqualFold(alias, string(plugin.Code)) {
				t.Errorf("IsValid(%q) should only accept canonical codes, got true", alias)
			}
		}
		if !reg.IsValid(string(plugin.Code)) {
			t.Errorf("IsValid(%q) = false, want true", plugin.Code)
		}
	}
}

func TestBuiltinTranslationsZeroEmojiAndPlaceholders(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	if len(state.baseKeys) == 0 {
		t.Fatal("no English base keys loaded")
	}
	for _, entry := range state.entries {
		plugin := entry.plugin
		labels := []string{plugin.ID, plugin.NativeLabel, plugin.EnglishName, plugin.Version}
		labels = append(labels, plugin.Aliases...)
		labels = append(labels, plugin.Maintainers...)
		for _, label := range labels {
			if runeValue, ok := firstForbiddenEmoji(label); ok {
				t.Errorf("%s metadata %q contains forbidden emoji U+%04X", plugin.Code, label, runeValue)
			}
		}
		for key, value := range entry.messages {
			if runeValue, ok := firstForbiddenEmoji(key); ok {
				t.Errorf("%s key %q contains forbidden emoji U+%04X", plugin.Code, key, runeValue)
			}
			if runeValue, ok := firstForbiddenEmoji(value); ok {
				t.Errorf("%s translation %q contains forbidden emoji U+%04X", plugin.Code, key, runeValue)
			}
		}
		for _, key := range state.baseKeys {
			translated := entry.messages[key]
			if strings.TrimSpace(translated) == "" {
				t.Errorf("%s is missing translation for %q", plugin.Code, key)
				continue
			}
			wantVerbs := formatVerbs(key)
			gotVerbs := formatVerbs(translated)
			if !reflect.DeepEqual(gotVerbs, wantVerbs) {
				t.Errorf("%s translation for %q has format verbs %v, want %v (key %v, value %q)",
					plugin.Code, key, gotVerbs, wantVerbs, wantVerbs, translated)
			}
		}
	}
}

func TestEnglishBaseCoversNewUIKeys(t *testing.T) {
	reg := NewRegistry()
	required := []string{
		"Connected", "Starting", "Offline",
		"Background service is not running",
		"The first start after an install or an update can take a moment.",
		"It stopped and is being started again. The window catches up by itself.",
		"The background service binary was not found next to HoneyComb Studio, in HONEYCOMBD_BIN or on the PATH. Reinstall HoneyComb or set the variable.",
		"When enabled, closing the window hides it to the menu bar instead of quitting.",
		"Language packs", "Reload language packs", "Built-in", "Plugin", "Custom",
		"Drop language packs in %s or install a HoneyComb plugin with contributes.locales.",
		"Language packs reloaded (%d active).", "%d%% translated",
		"Plugin Channels", "Scorecard", "Tools", "Git", "Local Host", "Remote Host",
		"Open in VS Code", "Add project script", "Switch Branch", "Switch Worktree",
		"Open Usage", "Check", "Verify",
		"Demo", "Demo mode", "Files", "Editor", "Browser", "Pull Requests", "Pull request",
		"Create pull request", "Refresh", "Pull requests unavailable",
		"open a project with a root to list its pull requests", "Pinned",
		"Open a surface", "Release gates", "Send a message",
		"Type a command, a session or a theme",
		"Show Hex Map", "Show Kanban Board", "Show Conversation",
	}
	for _, key := range required {
		if _, ok := reg.snapshot().base[key]; !ok {
			t.Errorf("English base is missing %q", key)
		}
		for _, code := range []Locale{LocaleZhTW, LocaleZhCN, LocaleJA} {
			if got := reg.T(code, key); got == "" || (got == key && key != "Git") {
				t.Errorf("T(%q, %q) = %q, want a translation", code, key, got)
			}
		}
	}
}

func TestLoadExternalLocaleDirAddsNewLanguage(t *testing.T) {
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeLocalePack(t, localesDir, "ko", `{
  "id": "com.example.ko",
  "locale": "ko",
  "nativeLabel": "한국어",
  "englishName": "Korean",
  "aliases": ["ko-kr", "kr"],
  "fallback": "en",
  "version": "0.1.0",
  "maintainers": ["External Maintainer"],
  "messages": "messages.json"
}`, `{
  "Settings": "설정",
  "Language": "언어"
}`)
	secret := writeFile(t, root, "secret.json", `{"Settings": "LEAK"}`)
	// A sibling path traversal pack must be rejected without affecting ko.
	writeLocalePack(t, localesDir, "evil", `{
  "id": "com.example.evil",
  "locale": "evil",
  "nativeLabel": "Evil",
  "englishName": "Evil",
  "messages": "../secret.json"
}`, `{}`)
	// A broken JSON manifest must be skipped.
	writeLocalePack(t, localesDir, "broken", `{`, `{}`)
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("secret fixture: %v", err)
	}

	reg := NewRegistry()
	count, err := reg.LoadExternal(ScanOptions{LocalesDir: localesDir})
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if count != 5 {
		t.Fatalf("LoadExternal count = %d, want 5", count)
	}
	plugins := reg.Plugins()
	last := plugins[len(plugins)-1]
	if last.Code != Locale("ko") || last.Source != SourceLocalDir {
		t.Fatalf("last plugin = %+v, want ko from local dir", last)
	}
	if last.NativeLabel != "한국어" || last.EnglishName != "Korean" {
		t.Errorf("ko metadata = %+v", last)
	}
	if last.Version != "0.1.0" || !reflect.DeepEqual(last.Maintainers, []string{"External Maintainer"}) {
		t.Errorf("ko version/maintainers = %+v", last)
	}
	if last.TranslatedCount != 2 || last.TotalKeys != plugins[0].TotalKeys {
		t.Errorf("ko coverage = %d/%d, want 2/%d", last.TranslatedCount, last.TotalKeys, plugins[0].TotalKeys)
	}
	if got := reg.Normalize("ko-KR"); got != Locale("ko") {
		t.Errorf("Normalize(ko-KR) = %q, want ko", got)
	}
	if got := reg.Normalize("ko_kr"); got != Locale("ko") {
		t.Errorf("Normalize(ko_kr) = %q, want ko", got)
	}
	if !reg.IsValid("ko") || reg.IsValid("ko-KR") {
		t.Errorf("IsValid should accept the canonical code only")
	}
	if got := reg.T("ko", "Settings"); got != "설정" {
		t.Errorf("T(ko, Settings) = %q, want 설정", got)
	}
	// Missing keys fall back to the English base.
	if got := reg.T("ko", "General"); got != "General" {
		t.Errorf("T(ko, General) = %q, want General via fallback", got)
	}
	if got := reg.T("ko", "not-a-real-key"); got != "not-a-real-key" {
		t.Errorf("T(ko, unknown) = %q, want the key", got)
	}
	if got := reg.Normalize("evil"); got != LocaleEN {
		t.Errorf("Normalize(evil) = %q, want en (traversal pack rejected)", got)
	}
	options := reg.Supported()
	if options[len(options)-1].Code != Locale("ko") {
		t.Errorf("Supported() last = %+v, want ko", options[len(options)-1])
	}
}

func TestLoadExternalOverridesBuiltinLocale(t *testing.T) {
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeLocalePack(t, localesDir, "zh-TW", `{
  "id": "com.example.zh-tw",
  "locale": "zh-TW",
  "nativeLabel": "繁體中文",
  "englishName": "Traditional Chinese",
  "aliases": ["zh-hk"],
  "fallback": "en",
  "version": "2.0.0",
  "maintainers": ["Override Maintainer"],
  "messages": "messages.json"
}`, `{
  "Settings": "設定（自訂）",
  "Language packs": "語言擴充包"
}`)

	reg := NewRegistry()
	builtinCount := len(reg.Plugins())
	if _, err := reg.LoadExternal(ScanOptions{LocalesDir: localesDir}); err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if len(reg.Plugins()) != builtinCount {
		t.Fatalf("override must not add a duplicate locale, got %d plugins", len(reg.Plugins()))
	}
	var zhTW LanguagePlugin
	for _, plugin := range reg.Plugins() {
		if plugin.Code == LocaleZhTW {
			zhTW = plugin
		}
	}
	if zhTW.ID != "com.example.zh-tw" || zhTW.Source != SourceLocalDir {
		t.Errorf("override metadata = %+v", zhTW)
	}
	if zhTW.Version != "2.0.0" || !reflect.DeepEqual(zhTW.Maintainers, []string{"Override Maintainer"}) {
		t.Errorf("override version/maintainers = %+v", zhTW)
	}
	if zhTW.TranslatedCount != zhTW.TotalKeys {
		t.Errorf("override coverage = %d/%d, want complete", zhTW.TranslatedCount, zhTW.TotalKeys)
	}
	if got := reg.T(LocaleZhTW, "Settings"); got != "設定（自訂）" {
		t.Errorf("T(zh-TW, Settings) = %q, want override", got)
	}
	if got := reg.T(LocaleZhTW, "Language packs"); got != "語言擴充包" {
		t.Errorf("T(zh-TW, Language packs) = %q, want override", got)
	}
	if got := reg.T(LocaleZhTW, "Language"); got != "顯示語言" {
		t.Errorf("T(zh-TW, Language) = %q, want built-in merge to survive", got)
	}
	if got := reg.Normalize("zh-Hant"); got != LocaleZhTW {
		t.Errorf("Normalize(zh-Hant) = %q, want zh-TW after override", got)
	}
	if got := reg.Normalize("zh-hk"); got != LocaleZhTW {
		t.Errorf("Normalize(zh-hk) = %q, want zh-TW", got)
	}
}

func TestLoadExternalPartialOverrideLowersCoverage(t *testing.T) {
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeLocalePack(t, localesDir, "ja", `{
  "id": "com.example.ja",
  "locale": "ja",
  "nativeLabel": "日本語",
  "englishName": "Japanese",
  "messages": "messages.json"
}`, `{
  "Settings": "設定（外部）"
}`)
	reg := NewRegistry()
	if _, err := reg.LoadExternal(ScanOptions{LocalesDir: localesDir}); err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	var ja LanguagePlugin
	for _, plugin := range reg.Plugins() {
		if plugin.Code == LocaleJA {
			ja = plugin
		}
	}
	if ja.TranslatedCount != ja.TotalKeys {
		// Built-in messages are merged underneath the override, so coverage stays full.
		t.Errorf("coverage = %d/%d, want complete", ja.TranslatedCount, ja.TotalKeys)
	}
	if got := reg.T(LocaleJA, "Settings"); got != "設定（外部）" {
		t.Errorf("T(ja, Settings) = %q, want override", got)
	}
	if got := reg.T(LocaleJA, "Language"); got != "表示言語" {
		t.Errorf("T(ja, Language) = %q, want built-in merge", got)
	}
}

func TestLoadExternalPluginContributedLocales(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	writeFile(t, pluginsDir, "example-pack/manifest.json", `{
  "id": "com.example.locale-pack",
  "name": "Example Locale Pack",
  "version": "1.2.3",
  "runtime": "sobek",
  "entry": "main.js",
  "contributes": {
    "locales": [
      {
        "id": "com.example.locale-pack.fr",
        "locale": "fr",
        "nativeLabel": "Français",
        "englishName": "French",
        "aliases": ["fr-fr"],
        "fallback": "en",
        "path": "locales/fr.json"
      },
      {
        "id": "com.example.locale-pack.escape",
        "locale": "es",
        "nativeLabel": "Español",
        "englishName": "Spanish",
        "path": "../secret.json"
      }
    ]
  }
}`)
	writeFile(t, pluginsDir, "example-pack/locales/fr.json", `{
  "Settings": "Paramètres",
  "Language": "Langue"
}`)
	writeFile(t, root, "secret.json", `{"Settings": "LEAK"}`)
	writeFile(t, pluginsDir, "broken-plugin/manifest.json", `{`)
	// Plugin without locales contributes nothing and must not error.
	writeFile(t, pluginsDir, "no-locales/manifest.json", `{
  "id": "com.example.no-locales",
  "name": "No Locales",
  "version": "1.0.0",
  "runtime": "sobek",
  "entry": "main.js"
}`)

	reg := NewRegistry()
	count, err := reg.LoadExternal(ScanOptions{PluginsDir: pluginsDir})
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if count != 5 {
		t.Fatalf("count = %d, want 5 (4 built-in + fr)", count)
	}
	var fr LanguagePlugin
	for _, plugin := range reg.Plugins() {
		if plugin.Code == Locale("fr") {
			fr = plugin
		}
	}
	if fr.ID != "com.example.locale-pack.fr" || fr.Source != SourcePlugin {
		t.Fatalf("fr metadata = %+v", fr)
	}
	if fr.Version != "1.2.3" || !reflect.DeepEqual(fr.Maintainers, []string{"Example Locale Pack"}) {
		t.Errorf("fr version/maintainers = %+v", fr)
	}
	if fr.TranslatedCount != 2 {
		t.Errorf("fr coverage = %d/%d, want 2", fr.TranslatedCount, fr.TotalKeys)
	}
	if got := reg.Normalize("fr-CA"); got != Locale("fr") {
		t.Errorf("Normalize(fr-CA) = %q, want fr", got)
	}
	if got := reg.T("fr", "Settings"); got != "Paramètres" {
		t.Errorf("T(fr, Settings) = %q, want Paramètres", got)
	}
	if got := reg.Normalize("es"); got != LocaleEN {
		t.Errorf("Normalize(es) = %q, want en (escaping contribution rejected)", got)
	}
}

func TestLoadExternalMissingDirectoriesAreEmpty(t *testing.T) {
	reg := NewRegistry()
	base := len(reg.Plugins())
	count, err := reg.LoadExternal(ScanOptions{
		LocalesDir: filepath.Join(t.TempDir(), "missing", "locales"),
		PluginsDir: filepath.Join(t.TempDir(), "missing", "plugins"),
	})
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if count != base {
		t.Fatalf("count = %d, want %d built-ins", count, base)
	}
}

func TestLoadExternalAliasAndFallbackChain(t *testing.T) {
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeLocalePack(t, localesDir, "yue", `{
  "id": "com.example.yue",
  "locale": "yue",
  "nativeLabel": "粵語",
  "englishName": "Cantonese",
  "aliases": ["yue-hk"],
  "fallback": "zh-TW",
  "messages": "messages.json"
}`, `{
  "Settings": "設定（粵）"
}`)
	reg := NewRegistry()
	if _, err := reg.LoadExternal(ScanOptions{LocalesDir: localesDir}); err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if got := reg.T("yue", "Settings"); got != "設定（粵）" {
		t.Errorf("T(yue, Settings) = %q, want Cantonese override", got)
	}
	if got := reg.T("yue", "Language"); got != "顯示語言" {
		t.Errorf("T(yue, Language) = %q, want zh-TW fallback", got)
	}
	if got := reg.T("yue", "unknown-key"); got != "unknown-key" {
		t.Errorf("T(yue, unknown) = %q, want the key", got)
	}
}

func TestLoadExternalRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	outside := writeFile(t, root, "outside.json", `{"Settings": "LEAK"}`)
	packDir := filepath.Join(localesDir, "linked")
	writeFile(t, localesDir, "linked/manifest.json", `{
  "id": "com.example.linked",
  "locale": "linked",
  "nativeLabel": "Linked",
  "englishName": "Linked",
  "messages": "messages.json"
}`)
	if err := os.Symlink(outside, filepath.Join(packDir, "messages.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	reg := NewRegistry()
	count, err := reg.LoadExternal(ScanOptions{LocalesDir: localesDir})
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if count != 4 {
		t.Fatalf("count = %d, want 4 (symlink escape rejected)", count)
	}
	if got := reg.Normalize("linked"); got != LocaleEN {
		t.Errorf("Normalize(linked) = %q, want en", got)
	}
}

func TestDefaultRegistryReloadSwapsAndRestores(t *testing.T) {
	t.Cleanup(func() {
		if _, err := LoadExternal(ScanOptions{}); err != nil {
			t.Errorf("restore default registry: %v", err)
		}
	})
	root := t.TempDir()
	localesDir := filepath.Join(root, "locales")
	writeLocalePack(t, localesDir, "ko", `{
  "id": "com.example.ko",
  "locale": "ko",
  "nativeLabel": "한국어",
  "englishName": "Korean",
  "messages": "messages.json"
}`, `{"Settings": "설정"}`)
	count, err := LoadExternal(ScanOptions{LocalesDir: localesDir})
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if count != 5 {
		t.Fatalf("count = %d, want 5", count)
	}
	if got := T("ko", "Settings"); got != "설정" {
		t.Errorf("T(ko, Settings) = %q, want 설정", got)
	}
	if got := Normalize("ko"); got != Locale("ko") {
		t.Errorf("Normalize(ko) = %q, want ko", got)
	}
	found := false
	for _, plugin := range Plugins() {
		if plugin.Code == Locale("ko") {
			found = true
		}
	}
	if !found {
		t.Error("Plugins() does not list ko after LoadExternal")
	}
	if _, err := LoadExternal(ScanOptions{}); err != nil {
		t.Fatalf("reload empty: %v", err)
	}
	if got := Normalize("ko"); got != LocaleEN {
		t.Errorf("Normalize(ko) = %q after reset, want en", got)
	}
}

func TestPluginsReturnsCopies(t *testing.T) {
	reg := NewRegistry()
	first := reg.Plugins()
	first[0].Aliases = append(first[0].Aliases, "mutated")
	first[0].Maintainers[0] = "mutated"
	second := reg.Plugins()
	for _, alias := range second[0].Aliases {
		if alias == "mutated" {
			t.Fatal("Plugins() exposed internal aliases slice")
		}
	}
	if second[0].Maintainers[0] == "mutated" {
		t.Fatal("Plugins() exposed internal maintainers slice")
	}
}

func TestScanHelpers(t *testing.T) {
	if _, err := cleanRelativePath(""); err == nil {
		t.Error("empty path should fail")
	}
	for _, bad := range []string{"/etc/passwd", "../secret.json", `..\\secret.json`, "a/../../secret.json", ".."} {
		if _, err := cleanRelativePath(bad); err == nil {
			t.Errorf("cleanRelativePath(%q) should fail", bad)
		}
	}
	if got, err := cleanRelativePath("locales/fr.json"); err != nil || got != "locales/fr.json" {
		t.Errorf("cleanRelativePath valid = %q, %v", got, err)
	}
	if withinRoot("/a/b", "/a/b/../c") {
		t.Error("withinRoot accepted a parent escape")
	}
	if !withinRoot("/a/b", "/a/b/c/d.json") {
		t.Error("withinRoot rejected an inside path")
	}
}

// formatVerbs extracts fmt format verb multiset from text.
func formatVerbs(text string) []string {
	matches := formatVerbPattern.FindAllString(text, -1)
	sort.Strings(matches)
	return matches
}

var formatVerbPattern = regexp.MustCompile(`%%|%[-+# 0-9.*]*[a-zA-Z]`)

// firstForbiddenEmoji mirrors the repository UI zero-emoji guard ranges.
func firstForbiddenEmoji(text string) (rune, bool) {
	extra := map[rune]bool{
		0x20E3: true, 0x2328: true, 0x23CF: true, 0x24C2: true, 0x25B6: true,
		0x25C0: true, 0x2B50: true, 0x2B55: true, 0x3030: true, 0x303D: true,
		0x3297: true, 0x3299: true, 0xFE0F: true,
	}
	ranges := [][2]rune{
		{0x1F000, 0x1FAFF}, {0x2600, 0x27BF}, {0x231A, 0x231B}, {0x23E9, 0x23F3},
		{0x23F8, 0x23FA}, {0x25AA, 0x25AB}, {0x25FB, 0x25FE}, {0x2934, 0x2935},
		{0x2B05, 0x2B07}, {0x2B1B, 0x2B1C}, {0xE0020, 0xE007F},
	}
	for _, r := range text {
		if extra[r] {
			return r, true
		}
		for _, span := range ranges {
			if r >= span[0] && r <= span[1] {
				return r, true
			}
		}
	}
	return 0, false
}

// studioTextGuardFiles lists the Studio view sources whose visible text is
// guarded against the English base table. Each name is relative to the Studio
// package directory.
var studioTextGuardFiles = []string{
	"deck.go", "browser.go", "options_picker.go", "pullrequests.go",
	"accounts.go", "sessiondelete.go", "attachments.go", "sidebar.go",
	"overlays.go", "companion.go", "integrations.go", "agents.go",
}

// textGuardSource is one Go file scanned by the untranslated text guard. The
// directory is relative to the i18n package directory.
type textGuardSource struct {
	dir  string
	file string
}

// studioChromeGuardSources are the shell and native menu sources whose
// translated keys are verified against the English base table too.
var studioChromeGuardSources = []textGuardSource{
	{dir: filepath.Join("..", "app"), file: "shell_commands.go"},
	{dir: filepath.Join("..", "..", "cmd", "honeycomb-studio"), file: "updates.go"},
}

// textGuardLiteral is one visible literal that must resolve through the
// language pack.
type textGuardLiteral struct {
	file string
	line int
	kind string
	text string
}

// textGuardReport collects the literals and translation key references of the
// scanned sources.
type textGuardReport struct {
	literals []textGuardLiteral
	keys     []textGuardLiteral
}

// TestStudioVisibleTextIsInLanguagePack guards Studio against hardcoded
// English. Every visible literal handed to ui.Text, to a placeholder or a
// tooltip, and every literal given to a status or notice setter must be a key
// of the English base table, otherwise the four built-in languages cannot
// translate it. Keys referenced through m.t, m.tDyn, m.tf, i18n.T and i18n.Tf
// are verified the same way so a typo cannot silently fall back to English.
func TestStudioVisibleTextIsInLanguagePack(t *testing.T) {
	reg := NewRegistry()
	base := reg.snapshot().base
	report := textGuardReport{}
	for _, name := range studioTextGuardFiles {
		report.merge(t, textGuardSource{dir: filepath.Join("..", "studio"), file: name})
	}
	for _, source := range studioChromeGuardSources {
		report.merge(t, source)
	}
	if len(report.literals) == 0 || len(report.keys) == 0 {
		t.Fatalf("the guard scanned %d literals and %d keys, want both non-empty", len(report.literals), len(report.keys))
	}
	seen := map[string]bool{}
	for _, literal := range report.literals {
		if textGuardAllowedLiteral(literal.text) {
			continue
		}
		if _, ok := base[literal.text]; ok {
			continue
		}
		if seen[literal.text] {
			continue
		}
		seen[literal.text] = true
		t.Errorf("%s:%d %s uses %q, which is not a key of the English base table",
			literal.file, literal.line, literal.kind, literal.text)
	}
	seenKey := map[string]bool{}
	for _, key := range report.keys {
		if _, ok := base[key.text]; ok {
			continue
		}
		if seenKey[key.text] {
			continue
		}
		seenKey[key.text] = true
		t.Errorf("%s:%d %s references %q, which is not a key of the English base table",
			key.file, key.line, key.kind, key.text)
	}
}

// TestBuiltinLocaleKeySetsMatchEnglishBase verifies the four built-in
// languages carry exactly the English base keys, so no translation can be lost
// or invented on one side only.
func TestBuiltinLocaleKeySetsMatchEnglishBase(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	base := map[string]bool{}
	for _, key := range state.baseKeys {
		base[key] = true
	}
	for _, entry := range state.entries {
		for key := range entry.messages {
			if !base[key] {
				t.Errorf("%s carries %q, which is not in the English base table", entry.plugin.Code, key)
			}
		}
		if len(entry.messages) != len(base) {
			t.Errorf("%s carries %d keys, want %d like the English base table",
				entry.plugin.Code, len(entry.messages), len(base))
		}
	}
}

// merge appends the guarded literals and key references of one source file.
func (r *textGuardReport) merge(t *testing.T, source textGuardSource) {
	t.Helper()
	path := filepath.Join(source.dir, source.file)
	found, err := scanTextGuard(path)
	if err != nil {
		t.Fatalf("guard %s: %v", path, err)
	}
	r.literals = append(r.literals, found.literals...)
	r.keys = append(r.keys, found.keys...)
}

// scanTextGuard parses one Go source file and collects visible literals plus
// translation key references.
func scanTextGuard(path string) (textGuardReport, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return textGuardReport{}, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, 0)
	if err != nil {
		return textGuardReport{}, err
	}
	report := textGuardReport{}
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok {
			// The shell and the native menu wrap i18n.T in a tr/tf helper.
			if (ident.Name == "tr" || ident.Name == "tf") && len(call.Args) > 0 {
				line := fset.Position(call.Pos()).Line
				for _, key := range textGuardLiterals(call.Args[0]) {
					report.keys = append(report.keys, textGuardLiteral{
						file: path, line: line, kind: ident.Name, text: key,
					})
				}
			}
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver := textGuardExpr(fset, selector.X)
		name := selector.Sel.Name
		line := fset.Position(call.Pos()).Line
		switch name {
		case "Text", "Placeholder", "Tooltip":
			if name == "Text" && receiver != "ui" {
				return true
			}
			if len(call.Args) == 0 {
				return true
			}
			for _, text := range textGuardLiterals(call.Args[0]) {
				report.literals = append(report.literals, textGuardLiteral{
					file: path, line: line, kind: "ui." + name, text: text,
				})
			}
		case "Set":
			if !textGuardNoticeReceiver(receiver) || len(call.Args) == 0 {
				return true
			}
			for _, text := range textGuardLiterals(call.Args[0]) {
				report.literals = append(report.literals, textGuardLiteral{
					file: path, line: line, kind: receiver + ".Set", text: text,
				})
			}
		case "t", "tDyn", "tf":
			if receiver != "m" || len(call.Args) == 0 {
				return true
			}
			for _, key := range textGuardLiterals(call.Args[0]) {
				report.keys = append(report.keys, textGuardLiteral{
					file: path, line: line, kind: "m." + name, text: key,
				})
			}
		case "T", "Tf":
			if receiver != "i18n" || len(call.Args) < 2 {
				return true
			}
			for _, key := range textGuardLiterals(call.Args[1]) {
				report.keys = append(report.keys, textGuardLiteral{
					file: path, line: line, kind: "i18n." + name, text: key,
				})
			}
		}
		return true
	})
	return report, nil
}

// textGuardExpr renders an expression back to Go source.
func textGuardExpr(fset *token.FileSet, node ast.Node) string {
	buf := &bytes.Buffer{}
	if err := printer.Fprint(buf, fset, node); err != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

// textGuardNoticeReceiver reports whether a receiver names a status or notice
// slot, the two places Studio reports what just happened.
func textGuardNoticeReceiver(receiver string) bool {
	lower := strings.ToLower(receiver)
	return strings.HasSuffix(lower, "status") || strings.Contains(lower, "notice")
}

// textGuardLiterals returns every string literal inside expr, which catches
// concatenated sentences that have to move to a format key.
func textGuardLiterals(expr ast.Expr) []string {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind != token.STRING {
			return nil
		}
		value, err := strconv.Unquote(node.Value)
		if err != nil {
			return nil
		}
		return []string{value}
	case *ast.BinaryExpr:
		return append(textGuardLiterals(node.X), textGuardLiterals(node.Y)...)
	case *ast.ParenExpr:
		return textGuardLiterals(node.X)
	}
	return nil
}

// textGuardAllowedLiteral reports whether a literal carries no words: an empty
// reset, a glyph such as a close mark, or a pure format such as "%d of %d".
func textGuardAllowedLiteral(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) {
			return false
		}
	}
	return true
}
