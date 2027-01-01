package studioparts

import "runtime"

// RoundedFontFallback is the interface family every platform resolves without
// any font install: the system's own UI face.
const RoundedFontFallback = "system-ui"

// RoundedFontFamilies resolves the default interface font stack for goos from
// the faces the operating system already ships. Third-party rounded families
// are absent on purpose, so the default interface draws on a fresh machine with
// nothing installed.
//
// Apple platforms ship SF Pro Rounded, which gives Latin copy and digits the
// rounded Jelly character. PingFang TC follows it as the Traditional Chinese
// face so Han characters keep their regional glyphs; no Japanese face such as
// Hiragino Maru Gothic is named ahead of it, because that would shape 繁中 text
// with Japanese forms. Every other platform ships no reliable rounded face and
// falls back to system-ui.
func RoundedFontFamilies(goos string) string {
	switch goos {
	case "darwin", "ios":
		return "SF Pro Rounded, PingFang TC, " + RoundedFontFallback
	default:
		return RoundedFontFallback
	}
}

// JellyRoundedFontFamily is the interface stack Studio draws with while the
// appearance settings keep the shipped system-ui family. An explicitly chosen
// custom family still wins; see Model.uiFontFamily.
var JellyRoundedFontFamily = RoundedFontFamilies(runtime.GOOS)
