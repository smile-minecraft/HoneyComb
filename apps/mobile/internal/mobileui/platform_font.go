package mobileui

import "runtime"

// roundedFontFallback is the interface family every platform resolves without
// any font install: the system's own UI face.
const roundedFontFallback = "system-ui"

// roundedFontFamilies resolves the companion interface font stack for goos from
// the faces the operating system already ships. Third-party rounded families
// are absent on purpose, so the default interface draws on a fresh phone or
// desktop with nothing installed.
//
// Apple platforms ship SF Pro Rounded, which gives Latin copy and digits the
// rounded Jelly character. PingFang TC follows it as the Traditional Chinese
// face so Han characters keep their regional glyphs; no Japanese face such as
// Hiragino Maru Gothic is named ahead of it, because that would shape 繁中 text
// with Japanese forms. Android, Windows and Linux ship no reliable rounded face
// by family name and fall back to system-ui.
func roundedFontFamilies(goos string) string {
	switch goos {
	case "darwin", "ios":
		return "SF Pro Rounded, PingFang TC, " + roundedFontFallback
	default:
		return roundedFontFallback
	}
}

// mobileRoundedFontFamily is the stack the companion interface draws with,
// resolved once from the host platform.
var mobileRoundedFontFamily = roundedFontFamilies(runtime.GOOS)
