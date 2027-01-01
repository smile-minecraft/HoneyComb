package studio

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
)

// systemUIFallback is the generic family every platform resolves without any
// font install: the operating system's own interface face.
const systemUIFallback = "system-ui"

var (
	registerFontsOnce sync.Once
	registerFontsErr  error
)

// registerBundledFonts registers the desktop-embedded Latin subsets of Inter
// and Fira Code into the MyGo renderer exactly once.
func registerBundledFonts() error {
	registerFontsOnce.Do(func() {
		if err := ui.RegisterFont(assets.InterFontTTF(), assets.BundledUIFontFamily); err != nil {
			registerFontsErr = err
			return
		}
		if err := ui.RegisterFont(assets.FiraCodeFontTTF(), assets.BundledMonoFontFamily); err != nil {
			registerFontsErr = err
		}
	})
	return registerFontsErr
}

func init() {
	_ = registerBundledFonts()
}

// nativeCJKAndEmojiFallback returns the OS-native CJK (Traditional Chinese,
// Simplified Chinese, Japanese) and Emoji font families ordered for locale so
// bundled Latin-only fonts render all four built-in locales cleanly.
func nativeCJKAndEmojiFallback(goos, locale string) []string {
	lang := strings.ToLower(strings.TrimSpace(locale))
	var tc, sc, ja, emoji string
	switch goos {
	case "darwin", "ios":
		tc, sc, ja, emoji = "PingFang TC", "PingFang SC", "Hiragino Sans", "Apple Color Emoji"
	case "windows":
		tc, sc, ja, emoji = "Microsoft JhengHei UI", "Microsoft YaHei UI", "Yu Gothic UI", "Segoe UI Emoji"
	default:
		tc, sc, ja, emoji = "Noto Sans CJK TC", "Noto Sans CJK SC", "Noto Sans CJK JP", "Noto Color Emoji"
	}
	switch {
	case strings.HasPrefix(lang, "zh-cn"), strings.HasPrefix(lang, "zh-hans"):
		return []string{sc, tc, ja, emoji}
	case strings.HasPrefix(lang, "ja"):
		return []string{ja, tc, sc, emoji}
	default:
		// zh-TW, zh-Hant, and en keep Traditional Chinese ahead of Japanese so
		// Han characters never pick Japanese glyph variants by accident.
		return []string{tc, sc, ja, emoji}
	}
}

// bundledFontStack builds the font family list for a bundled Latin font: the
// bundled face first, followed by OS-native CJK and Emoji faces ordered for
// locale, and ending in the generic fallback (system-ui or monospace).
func bundledFontStack(primary, generic, goos, locale string) string {
	parts := make([]string, 0, 6)
	parts = append(parts, primary)
	parts = append(parts, nativeCJKAndEmojiFallback(goos, locale)...)
	parts = append(parts, generic)
	return strings.Join(parts, ", ")
}

// isBundledFont reports whether family names one of Studio's embedded fonts.
func isBundledFont(family string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(family))
	for _, bundled := range assets.BundledFontFamilies() {
		if trimmed == strings.ToLower(bundled) {
			return true
		}
	}
	return false
}
