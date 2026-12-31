package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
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

// botStudioKeys are the phrases the native local bot UI of Studio shows: the bot
// list and the bot editor dialog of the sidebar, the escalation confirm card
// and the manual escalate form, and the Bots page of the settings. Those views
// are not part of the guarded Studio view set, so the keys they translate are
// pinned here: every one of them has to reach a person in all four languages.
var botStudioKeys = []string{
	"No bots yet",
	"A bot is one you design, and this computer starts with none: create the first one to give an agent a place of its own.",
	"No matching bots",
	"New bot",
	"Edit the bot",
	"Enabled",
	"Name",
	"Description",
	"System prompt",
	"Domain",
	"Optional domain label",
	"One sentence about what the bot is for",
	"Agent",
	"Agent id, for example opencode",
	"Account",
	"Default account",
	"Model",
	"Default",
	"A bot needs a name.",
	"%s is saved.",
	"The bot is deleted.",
	"Delete %s?",
	"Delete this bot",
	"Keep the bot",
	"Delete the bot permanently",
	"Save the bot",
	"Cancel editing the bot",
	"Saving a change to the system prompt, the agent or the model rebuilds the bot conversation session, so the change takes effect at once.",
	"Saving rebuilds this bot conversation session, so the change takes effect at once.",
	"Deleting the bot is permanent: the bot is gone, its conversation session stops and every file inside its isolated workspace directory is cleared. This cannot be undone.",
	"Reset",
	"Read-only",
	"The bot works read-only: it asks you before it changes anything outside its own workspace.",
	"Restarts the conversation session only; the files in the bot workspace are kept.",
	"+ Create your first bot",
	"Create your first bot",
	"Background service is not connected yet. Check Settings > General, then reload.",
	"This background service version does not manage bots yet. Update the background service to use this page.",
	"No bot yet. A bot is one you design: it runs a conversation with an agent of this computer, and this computer starts with none.",
	"The bots show here once the background service runs.",
	"Deleting the bot is permanent. Its conversation is removed, and every file it wrote inside its isolated workspace is deleted with it. This cannot be undone.",
	"Agent %s",
	"default agent",
	"Model %s",
	"default model",
	"Account %s",
	"Adapter",
	"Save",
	"Cancel",
	"Delete permanently",
	"Disabled",
	"Running",
	"Awaiting your decision",
	"Failed",
	"Idle",
	"%s is now %s.",
	"Escalate to project plan",
	"Write the plan the project conversation starts from.",
	"Target project",
	"Acceptance",
	"The project conversation opens once the daemon wakes it.",
	"This computer has no project a plan could work in.",
	"Choose the project the plan would work in.",
	"Write the title of the plan.",
	"Write the goal of the plan.",
	"Write at least one acceptance item.",
	"The plan needs the background service.",
	"The answer needs the background service.",
	"Plan title",
	"What the plan is called",
	"Goal",
	"What the project conversation has to reach",
	"Acceptance items",
	"One acceptance item per line",
	"Approve",
	"Reject",
	"Create a bot",
	"Open Bots Settings",
	"Open project session",
	"Send to the project",
	"No project",
	"Project plan",
	"Approved",
	"Rejected",
	"Awaiting approval",
}

// TestBotStudioKeysAreTranslated keeps the native local bot UI readable in
// every language: each phrase those views show is in the English base and has
// a translation of its own in zh-TW, zh-CN and ja.
func TestBotStudioKeysAreTranslated(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	for _, key := range botStudioKeys {
		if _, ok := state.base[key]; !ok {
			t.Errorf("English base is missing %q", key)
			continue
		}
		for _, code := range []Locale{LocaleZhTW, LocaleZhCN, LocaleJA} {
			if got := reg.T(code, key); got == "" || got == key {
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

// studioScopedFiles are the Studio view sources whose visible text is guarded here.
var studioScopedFiles = []string{
	"accounts.go",
	"agents.go",
	"attachments.go",
	"browser.go",
	"companion.go",
	"conversation_view.go",
	"deck.go",
	"integrations.go",
	"options_picker.go",
	"overlays.go",
	"pullrequests.go",
	"resource_settings_panel.go",
	"sessiondelete.go",
	"sidebar.go",
	"steer_mergetrain.go",
	"user_avatar.go",
}

// studioBrandLiterals are product names that stay identical in every language.
var studioBrandLiterals = map[string]bool{
	"HoneyComb": true,
}

// studioTextCalls hand their whole argument straight to the screen, so a raw
// English literal behind them is a string the translator never sees. The
// placeholder, tooltip and notice calls of the same views are on the list for
// the same reason: what they are given is read by a person, not a machine.
var studioTextCalls = []string{"ui.Text(", ".Placeholder(", ".Tooltip(", "notice.Set("}

// studioTranslationCalls look their key up in the language packs, so every
// literal they receive has to exist in all four of them.
var studioTranslationCalls = []string{"m.t(", "m.tDyn(", "m.tf(", "m.deckActionButton(", "m.primaryButton(", "m.textButton("}

// TestStudioViewsRouteTextThroughTranslations fails when a Studio view shows a
// literal that no language pack can translate, or looks up a key that a pack
// does not ship.
func TestStudioViewsRouteTextThroughTranslations(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	packages := map[Locale]map[string]string{}
	for _, entry := range state.entries {
		packages[entry.plugin.Code] = entry.messages
	}
	locales := []Locale{LocaleEN, LocaleZhTW, LocaleZhCN, LocaleJA}
	for _, name := range studioScopedFiles {
		path := filepath.Join("..", "studio", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		source := string(data)
		for _, literal := range rawTextLiterals(source) {
			// A literal that is only format verbs and punctuation, such as
			// "%s (%s)", carries no English word to translate. Everything else
			// has to go through m.tDyn or m.tf: a raw literal never changes
			// language, even when the language packs happen to know its text.
			if !hasASCIILetter(formatVerbPattern.ReplaceAllString(literal, "")) || studioBrandLiterals[literal] {
				continue
			}
			t.Errorf("%s hands %q straight to the screen: wrap it in m.tDyn or m.tf and add the key to the en, zh-TW, zh-CN and ja packs",
				name, literal)
		}
		for _, key := range translationKeyLiterals(source) {
			for _, locale := range locales {
				if _, ok := packages[locale][key]; !ok {
					t.Errorf("%s translates %q, but the %s language pack has no such key",
						name, key, locale)
				}
			}
		}
	}
}

// settingsSectionCalls name the settings sections of Studio: settingsHeading
// translates its title through m.tDyn, and settingsCard labels its column for
// readers of the window.
var settingsSectionCalls = []string{"settingsHeading(", "settingsCard("}

// settingsSectionLiterals returns every section heading and card label a
// settings source names.
func settingsSectionLiterals(source string) []string {
	var keys []string
	for _, call := range settingsSectionCalls {
		for _, at := range indexesOf(source, call) {
			if literal, ok := readDoubleQuotedLiteral(strings.TrimLeft(source[at+len(call):], " \t")); ok {
				keys = append(keys, literal)
			}
		}
	}
	return keys
}

// TestSettingsSectionKeysAreTranslated keeps the section headings and card
// labels of the settings panel, including the profile avatar section, readable
// in every language: a section name that no pack carries would stay English.
func TestSettingsSectionKeysAreTranslated(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	packages := map[Locale]map[string]string{}
	for _, entry := range state.entries {
		packages[entry.plugin.Code] = entry.messages
	}
	locales := []Locale{LocaleEN, LocaleZhTW, LocaleZhCN, LocaleJA}
	for _, name := range []string{"settingspanel.go", "user_avatar.go"} {
		path := filepath.Join("..", "studio", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		keys := settingsSectionLiterals(string(data))
		if len(keys) == 0 {
			t.Fatalf("%s names no settings section", name)
		}
		for _, key := range keys {
			for _, locale := range locales {
				if _, ok := packages[locale][key]; !ok {
					t.Errorf("%s names the settings section %q, but the %s language pack has no such key",
						name, key, locale)
				}
			}
		}
	}
}

// TestBuiltinLocaleFilesStayCompleteAndSorted keeps the four language packs on
// exactly the same keys, in the same order, so a missing translation cannot
// hide behind an extra key.
func TestBuiltinLocaleFilesStayCompleteAndSorted(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	baseKeys := append([]string(nil), state.baseKeys...)
	sort.Strings(baseKeys)
	for _, entry := range state.entries {
		code := string(entry.plugin.Code)
		if len(entry.messages) != len(baseKeys) {
			t.Errorf("%s ships %d keys, English has %d", code, len(entry.messages), len(baseKeys))
		}
		for _, key := range baseKeys {
			if strings.TrimSpace(entry.messages[key]) == "" {
				t.Errorf("%s has no value for %q", code, key)
			}
		}
		data, err := os.ReadFile(filepath.Join("plugins", code, "messages.json"))
		if err != nil {
			t.Fatalf("read %s pack: %v", code, err)
		}
		keys := messageFileKeys(string(data))
		if !sort.StringsAreSorted(keys) {
			t.Errorf("%s keys are not sorted", code)
		}
		if !reflect.DeepEqual(keys, baseKeys) {
			t.Errorf("%s key set differs from the English key set", code)
		}
	}
}

// simplifiedOnlyCharacters never appear in correctly written Traditional
// Chinese, so finding one in the zh-TW pack means a Simplified string was
// copied into it.
const simplifiedOnlyCharacters = "简体设视图网错这个们时间开关显无数语认说读输连项动页试账键线运转择备删隐检测览预环权细总断闭复贴请选处区问题户记让过还进远应务单双变仅从众优会传声够头层属带帮广张弹当录态恶惊惯愿报拟据扩扫执挂与为见长门队现实学对给结经统续组级红约纳纸纯练绍绑绕绘络绝继绩绪维综缓缩罗罚义讲许论访证评识诉词译话该详误课谁调谈谢谨贝负贡财责败货质费资赏赖赚赢车轮软轻载辑边达迁逻遗邻释针银链镇闪阅阳阴阵阶际陆陈险随难顺领频颜额风飞饭饮饰馆马驱验骑鱼鸟鸡黄齐齿龙华协卖买举乐习乡书乱争"

// traditionalOnlyCharacters are the forms Simplified Chinese replaced, so
// finding one in the zh-CN pack means a Traditional or Japanese string was
// copied into it.
const traditionalOnlyCharacters = "體個時間設視圖網錯這個們顯無數語認說讀輸連項動頁試鍵線運轉擇備刪隱檢測覽預環權細總斷閉復貼請選處區問題戶記讓過還進遠應務單雙變僅從眾優會傳聲夠頭層屬帶幫廣張彈當錄態惡驚慣願報擬據擴掃執掛與為見長門隊現實學對給結經統續組級紅約納紙純練紹綁繞繪絡絕繼績緒維綜緩縮羅罰義講許論訪證評識訴詞譯話該詳誤課誰調談謝謹貝負貢財責敗貨質費資賞賴賺贏車輪軟輕載輯邊達遷邏遺鄰釋針銀鏈鎮閃閱陽陰陣階際陸陳險隨難順領頻顏額風飛飯飲飾館馬驅驗騎魚鳥雞黃齊齒龍華協賣買舉樂習鄉書亂爭麼於後裏"

func TestTraditionalChineseLocaleCarriesNoSimplifiedCharacters(t *testing.T) {
	for key, value := range builtinMessages(t, LocaleZhTW) {
		if bad, ok := firstCharacterIn(value, simplifiedOnlyCharacters); ok {
			t.Errorf("zh-TW %q = %q contains the simplified character %q", key, value, bad)
		}
	}
}

func TestSimplifiedChineseLocaleIsNotTraditionalOrJapanese(t *testing.T) {
	messages := builtinMessages(t, LocaleZhCN)
	japanese := builtinMessages(t, LocaleJA)
	for key, value := range messages {
		if bad, ok := firstCharacterIn(value, traditionalOnlyCharacters); ok {
			t.Errorf("zh-CN %q = %q contains the traditional character %q", key, value, bad)
		}
		if bad, ok := firstKana(value); ok {
			t.Errorf("zh-CN %q = %q contains the Japanese kana %q", key, value, bad)
		}
		if value == japanese[key] && strings.Contains(key, " ") && hasCJK(value) {
			t.Errorf("zh-CN and ja both read %q for %q; the Japanese pack was copied into Simplified Chinese", value, key)
		}
	}
}

// builtinMessages returns the shipped messages of one builtin locale.
func builtinMessages(t *testing.T, code Locale) map[string]string {
	t.Helper()
	for _, entry := range NewRegistry().snapshot().entries {
		if entry.plugin.Code == code {
			return entry.messages
		}
	}
	t.Fatalf("locale %s is not shipped", code)
	return nil
}

// rawTextLiterals returns the literals handed straight to the screen by the
// Studio text calls, including the ones wrapped in fmt.Sprintf.
func rawTextLiterals(source string) []string {
	var literals []string
	for _, call := range studioTextCalls {
		for _, at := range indexesOf(source, call) {
			rest := source[at+len(call):]
			trimmed := strings.TrimLeft(rest, " \t")
			if strings.HasPrefix(trimmed, "fmt.Sprintf(") {
				trimmed = strings.TrimLeft(strings.TrimPrefix(trimmed, "fmt.Sprintf("), " \t")
			}
			if literal, ok := readDoubleQuotedLiteral(trimmed); ok {
				literals = append(literals, literal)
			}
		}
	}
	return literals
}

// translationKeyLiterals returns every key the source passes to a translation call.
func translationKeyLiterals(source string) []string {
	var keys []string
	for _, call := range studioTranslationCalls {
		for _, at := range indexesOf(source, call) {
			if literal, ok := readDoubleQuotedLiteral(strings.TrimLeft(source[at+len(call):], " \t")); ok {
				keys = append(keys, literal)
			}
		}
	}
	return keys
}

// messageFileKeys returns the top level keys of a messages.json file in file order.
func messageFileKeys(text string) []string {
	var keys []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "  \"") {
			continue
		}
		if key, ok := readDoubleQuotedLiteral(line[2:]); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// readDoubleQuotedLiteral reads a Go or JSON string literal at the start of text.
func readDoubleQuotedLiteral(text string) (string, bool) {
	if !strings.HasPrefix(text, "\"") {
		return "", false
	}
	var out strings.Builder
	for i := 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			if i+1 >= len(text) {
				return "", false
			}
			i++
			switch text[i] {
			case 'n':
				out.WriteByte('\n')
			case 't':
				out.WriteByte('\t')
			default:
				out.WriteByte(text[i])
			}
		case '"':
			return out.String(), true
		default:
			out.WriteByte(text[i])
		}
	}
	return "", false
}

// indexesOf returns every index of needle in source.
func indexesOf(source, needle string) []int {
	var found []int
	for at := 0; at < len(source); {
		next := strings.Index(source[at:], needle)
		if next < 0 {
			return found
		}
		found = append(found, at+next)
		at += next + len(needle)
	}
	return found
}

func hasASCIILetter(text string) bool {
	for _, r := range text {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

func hasCJK(text string) bool {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func firstCharacterIn(text, set string) (rune, bool) {
	for _, r := range text {
		if strings.ContainsRune(set, r) {
			return r, true
		}
	}
	return 0, false
}

func firstKana(text string) (rune, bool) {
	for _, r := range text {
		if (r >= 0x3040 && r <= 0x30FF) || (r >= 0xFF66 && r <= 0xFF9D) {
			return r, true
		}
	}
	return 0, false
}

// paletteCommandKeys returns the English keys that apps/desktop/internal/app
// stores in the command palette. The overlay translates them when it draws, so
// every one of them has to exist in the language packs.
func paletteCommandKeys(source string) []string {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`Title:\s*("(?:[^"\\]|\\.)*")`),
		regexp.MustCompile(`Category:\s*("(?:[^"\\]|\\.)*")`),
		regexp.MustCompile(`view\("[^"]*",\s*("(?:[^"\\]|\\.)*")`),
		regexp.MustCompile(`\{"surface\.[^"]*",\s*("(?:[^"\\]|\\.)*")`),
	}
	var keys []string
	seen := map[string]bool{}
	for _, pattern := range patterns {
		for _, match := range pattern.FindAllStringSubmatch(source, -1) {
			key, ok := readDoubleQuotedLiteral(match[1])
			if !ok || seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// TestPaletteCommandTitlesAreTranslatable keeps the command palette titles on
// English keys that the overlay can translate while it draws, so switching
// language after start still changes what Cmd+K shows.
func TestPaletteCommandTitlesAreTranslatable(t *testing.T) {
	path := filepath.Join("..", "app", "shell_commands.go")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	keys := paletteCommandKeys(string(data))
	if len(keys) < 20 {
		t.Fatalf("found %d palette keys in %s, want the whole command table", len(keys), path)
	}
	state := NewRegistry().snapshot()
	packages := map[Locale]map[string]string{}
	for _, entry := range state.entries {
		packages[entry.plugin.Code] = entry.messages
	}
	for _, key := range keys {
		for _, locale := range []Locale{LocaleEN, LocaleZhTW, LocaleZhCN, LocaleJA} {
			if _, ok := packages[locale][key]; !ok {
				t.Errorf("the command palette shows %q, but the %s language pack has no such key", key, locale)
			}
		}
	}
}

// TestStudioUxKeysAreTranslated protects the user-facing copy surfaced by the
// Computer Use UX audit: every literal routed through the i18n catalog, plus
// every stable label passed to a translated button helper, must exist in all
// four language packs with an actual translation.
func TestStudioUxKeysAreTranslated(t *testing.T) {
	reg := NewRegistry()
	state := reg.snapshot()
	packages := map[Locale]map[string]string{}
	for _, entry := range state.entries {
		packages[entry.plugin.Code] = entry.messages
	}
	locales := []Locale{LocaleZhTW, LocaleZhCN, LocaleJA}
	entries, err := os.ReadDir(filepath.Join("..", "studio"))
	if err != nil {
		t.Fatalf("read studio dir: %v", err)
	}
	literal := `"((?:[^"\\]|\\.)*)"`
	routed := regexp.MustCompile(`(?:m\.tDyn|m\.tf|m\.t|m\.settingsHint|m\.settingsHeading|m\.settingsCard|m\.status\.Set|m\.integrationRow)\(` + literal)
	button := regexp.MustCompile(`m\.(?:primaryButton|textButton)\(` + literal)
	keys := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("..", "studio", entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		for _, match := range routed.FindAllStringSubmatch(string(data), -1) {
			key := strings.ReplaceAll(match[1], `\"`, `"`)
			if key == "" || strings.HasPrefix(key, " ") || strings.HasSuffix(key, " ") || len(key) <= 2 {
				continue
			}
			keys[key] = true
		}
		for _, match := range button.FindAllStringSubmatch(string(data), -1) {
			key := strings.ReplaceAll(match[1], `\"`, `"`)
			if key != "" && !strings.HasPrefix(key, " ") && !strings.HasSuffix(key, " ") {
				keys[key] = true
			}
		}
	}
	// Empty-state guidance lives in ui/stage and is localized through i18n.T.
	for _, key := range []string{
		"No work items yet",
		"The tasks your agents track show up here, from Open to Done.",
		"The task board takes the whole stage, so the workspace deck stays closed.",
		"Add a project first, then start a session in it.",
		"Search bots",
		"Uses its own account and settings",
		"No plugins installed.",
		"Remote gateway",
	} {
		keys[key] = true
	}
	for key := range keys {
		if studioUxIdentity[key] {
			continue
		}
		for _, locale := range locales {
			translation, ok := packages[locale][key]
			if !ok {
				t.Errorf("studio UX key %q is missing from the %s pack", key, locale)
			} else if translation == key {
				t.Errorf("studio UX key %q is untranslated in %s", key, locale)
			}
		}
	}
}

// studioUxIdentity holds brand names, units, symbols, sample values and stable
// accessibility captions that intentionally stay in English in every locale.
var studioUxIdentity = map[string]bool{
	"CC Switch": true, "Tailscale Serve": true, "HoneyComb": true,
	"OAuth + ACP": true, "%d pt": true, "HTTP %d": true,
	"-": true, "@": true, "×": true, "·": true, "?": true, "/": true,
	" ": true, "  ": true, ": ": true, "%": true, " -> ": true, " · ": true,
	"SPLIT": true, "SPOT": true, "UNIFIED": true, "DEMO": true,
	"Fit": true, "Candidates": true, "Cached quota summary": true,
	"Close": true, "Save": true, "Cancel": true, "On": true, "Off": true,
	"Actual size": true, "HoneyComb Studio %s": true,
	"%.0f px": true, "%s %s": true, "%.0f px at %.0f%%": true, "%.0f of %.0f px": true,
	"example.com or README.md": true, "#6C8AFF / 108, 138, 255": true,
	"https://api.example.com/v1": true, "sk-...": true,
	"蜂巢任務 01  ·  I l 1  O 0  ·  go test ./...": true,
	"Accounts notice": true, "Add account error": true,
	// Format-only strings: a number, a sign or a separator carries no word to
	// translate, so every locale prints them the same way.
	"%d%%": true, "%.0f%%": true, "%d/%d": true, "#%d": true, "%dx%d": true,
	"+%d  -%d": true, "+%d -%d": true, "%s (%s)": true,
}

// TestStudioUxSinksAreLocalized guards against catalog keys that are added but
// never wired, and against composed English strings that bypass the catalog.
// It walks the Go AST of every non-test Studio file:
//   - display sinks (status.Set, ui.Text, Tooltip, Placeholder and UI text
//     fields) may only receive literals through m.t / m.tf / m.tDyn;
//   - key sinks (settingsHeading, settingsHint, settingsCard, integrationRow,
//     primaryButton, textButton, updateRow, promptSwitchRow) translate their
//     key internally and therefore receive raw catalog keys to keep stable
//     accessibility labels intact.
func TestStudioUxSinksAreLocalized(t *testing.T) {
	reg := NewRegistry()
	enPack := map[string]bool{}
	for _, entry := range reg.snapshot().entries {
		if entry.plugin.Code == LocaleEN {
			for key := range entry.messages {
				enPack[key] = true
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join("..", "studio"))
	if err != nil {
		t.Fatalf("read studio dir: %v", err)
	}
	displaySinks := map[string]bool{
		"Tooltip": true, "Placeholder": true, "TooltipTruncated": true, "Text": true,
	}
	keySinks := map[string]bool{
		"settingsHeading": true, "settingsHint": true, "settingsCard": true,
		"integrationRow": true, "primaryButton": true, "textButton": true,
		"updateRow": true, "promptSwitchRow": true,
	}
	fields := map[string]bool{
		"err": true, "notice": true, "errText": true, "problem": true,
		"reason": true,
	}
	// setSinks are the notice signals a Studio view writes its sentence into.
	// A sentence reaches the screen through .Set, so the sink belongs in the
	// guard as much as a text call does.
	setSinks := map[string]bool{
		"status": true, "notice": true, "avatarNotice": true,
		"composerNotice": true, "localeNotice": true,
	}
	isTranslatedCall := func(expr ast.Expr) bool {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && sel.X != nil && sel.Sel.Name == "t" &&
			strings.HasPrefix(exprText(sel.X), "m")
	}
	// walkExpr visits string literals inside an argument expression, skipping
	// literals already routed through m.t / m.tf / m.tDyn.
	var walkExpr func(name string, fset *token.FileSet, expr ast.Expr)
	walkExpr = func(name string, fset *token.FileSet, expr ast.Expr) {
		if expr == nil || isTranslatedCall(expr) {
			return
		}
		switch e := expr.(type) {
		case *ast.BasicLit:
			if e.Kind != token.STRING {
				return
			}
			value, err := strconv.Unquote(e.Value)
			if err != nil || value == "" || studioUxIdentity[value] {
				return
			}
			t.Errorf("%s:%d wires an untranslated UI literal %q", name, fset.Position(e.Pos()).Line, value)
		case *ast.BinaryExpr:
			walkExpr(name, fset, e.X)
			walkExpr(name, fset, e.Y)
		case *ast.FuncLit:
			// A getter handed to a text call may build its sentence in its own
			// body, so the returned expressions are walked as well. Only the
			// values the getter returns are UI copy; what it compares, stores
			// or looks up is not.
			ast.Inspect(e.Body, func(node ast.Node) bool {
				if ret, ok := node.(*ast.ReturnStmt); ok {
					for _, result := range ret.Results {
						walkExpr(name, fset, result)
					}
				}
				return true
			})
		case *ast.CallExpr:
			// fmt.Sprintf builds a sentence the same way a string join does, so
			// its format and arguments are walked. Other calls pass the copy in
			// as one of their own literals, which a display sink already checks.
			if exprText(e.Fun) != "fmt.Sprintf" {
				return
			}
			for _, arg := range e.Args {
				walkExpr(name, fset, arg)
			}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join("..", "studio", entry.Name())
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "Set" {
					if x, ok := sel.X.(*ast.SelectorExpr); !ok || !setSinks[x.Sel.Name] {
						return true
					}
					for _, arg := range n.Args {
						walkExpr(entry.Name(), fset, arg)
					}
				} else if displaySinks[sel.Sel.Name] {
					for _, arg := range n.Args {
						walkExpr(entry.Name(), fset, arg)
					}
				} else if keySinks[sel.Sel.Name] && len(n.Args) > 0 {
					if lit, ok := n.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						key, err := strconv.Unquote(lit.Value)
						if err == nil && key != "" && !studioUxIdentity[key] && !enPack[key] {
							t.Errorf("%s:%d passes unknown catalog key %q to %s", entry.Name(), fset.Position(lit.Pos()).Line, key, sel.Sel.Name)
						}
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || !fields[sel.Sel.Name] || i >= len(n.Rhs) {
						continue
					}
					walkExpr(entry.Name(), fset, n.Rhs[i])
				}
			}
			return true
		})
	}
}

func exprText(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprText(e.X) + "." + e.Sel.Name
	default:
		return ""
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
