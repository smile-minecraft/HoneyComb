package studio

import (
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
)

// locale returns the active display language, tracking shell mutations so any
// UI binding reading it re-renders immediately when the user switches language.
func (m *Model) locale() i18n.Locale {
	return i18n.Normalize(m.read().Settings().Locale())
}

// t translates a UI phrase or key into the active display language.
func (m *Model) t(key string) string {
	return i18n.T(m.locale(), key)
}

// tf formats a translated format string in the active display language.
func (m *Model) tf(key string, args ...any) string {
	return i18n.Tf(m.locale(), key, args...)
}

// tDyn returns a reactive getter that translates key whenever the locale changes.
func (m *Model) tDyn(key string) func() string {
	return func() string { return m.t(key) }
}

// setLocale switches the active UI language and refreshes every reactive view.
func (m *Model) setLocale(code i18n.Locale) {
	m.localeNotice.Set("")
	m.act(func() error {
		_, err := m.shell.SetLocale(string(code))
		if err == nil {
			m.registerStudioCommands()
		}
		return err
	})
}

// reloadLocales rescans the external language pack folders, re-registers the
// palette commands in the new active language and reports how many plugins are
// active.
func (m *Model) reloadLocales() {
	m.act(func() error {
		plugins, err := m.shell.ReloadLocales()
		if err != nil {
			return err
		}
		m.registerStudioCommands()
		m.localeNotice.Set(m.tf("Language packs reloaded (%d active).", len(plugins)))
		return nil
	})
}

// localePacksDir is the folder standalone language packs are dropped in: the
// locales directory beside the settings file, else one beside the data dir.
func (m *Model) localePacksDir() string {
	if cfg := strings.TrimSpace(m.shell.ConfigPath()); cfg != "" {
		if dir := strings.TrimSpace(app.LocaleScanOptions(cfg, "", "").LocalesDir); dir != "" {
			return dir
		}
	}
	if dir := strings.TrimSpace(m.DataDir()); dir != "" {
		return filepath.Join(dir, "locales")
	}
	return "~/.honeycomb/locales"
}
