// Package i18n provides multi-language localization for HoneyComb Studio.
//
// Built-in display languages ship as declarative JSON language plugins under
// plugins/<locale>/, embedded at build time and served through a Registry.
// Maintainers add a built-in language or override a translation without
// writing any Go. External language packs dropped into the data directory's
// locales/ and plugins/ folders are merged at runtime.
//
// Every string is plain text without system emoji so the desktop zero-emoji
// invariant always holds.
package i18n

import "fmt"

// Locale identifies a supported UI display language.
type Locale string

const (
	// LocaleEN is English (default).
	LocaleEN Locale = "en"
	// LocaleZhTW is Traditional Chinese (Taiwan).
	LocaleZhTW Locale = "zh-TW"
	// LocaleZhCN is Simplified Chinese.
	LocaleZhCN Locale = "zh-CN"
	// LocaleJA is Japanese.
	LocaleJA Locale = "ja"
)

// Option describes one selectable display language.
type Option struct {
	Code        Locale
	NativeLabel string
	EnglishName string
}

// Supported returns every supported locale option in display order. The
// built-in languages come first (en, zh-TW, zh-CN, ja), followed by any
// external language packs sorted by locale code.
func Supported() []Option {
	return defaultRegistry.Supported()
}

// Plugins returns the metadata of every active language plugin, including the
// built-in languages and any loaded external packs.
func Plugins() []LanguagePlugin {
	return defaultRegistry.Plugins()
}

// Normalize maps a raw locale code or alias onto a supported Locale, defaulting
// to English when empty or unknown.
func Normalize(raw string) Locale {
	return defaultRegistry.Normalize(raw)
}

// IsValid reports whether raw names a supported locale explicitly.
func IsValid(raw string) bool {
	return defaultRegistry.IsValid(raw)
}

// T translates an English UI phrase or key into locale. Unknown keys fall back
// to the input text so missing translations never render blank labels.
func T(locale Locale, key string) string {
	return defaultRegistry.T(locale, key)
}

// Tf formats a translated format string with args.
func Tf(locale Locale, key string, args ...any) string {
	return fmt.Sprintf(T(locale, key), args...)
}

// LoadExternal rescans the external language pack directories and replaces the
// active default registry with the built-in languages plus the discovered
// packs. It returns the number of active language plugins.
func LoadExternal(opts ScanOptions) (int, error) {
	return defaultRegistry.LoadExternal(opts)
}

// DefaultRegistry returns the process-wide registry backing the package-level
// helpers.
func DefaultRegistry() *Registry {
	return defaultRegistry
}
