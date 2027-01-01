package studio

import "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studioparts"

// The interface font stack of the window lives in studioparts, a leaf that
// imports nothing of Studio. These names keep the call sites and the tests of
// this package reading the same way they did.

// roundedFontFallback is the interface family every platform resolves without
// any font install: the system's own UI face.
const roundedFontFallback = studioparts.RoundedFontFallback

// roundedFontFamilies resolves the default interface font stack for goos; see
// studioparts.RoundedFontFamilies for why each platform names the faces it
// does.
func roundedFontFamilies(goos string) string { return studioparts.RoundedFontFamilies(goos) }

// jellyRoundedFontFamily is the interface stack Studio draws with while the
// appearance settings keep the shipped system-ui family.
var jellyRoundedFontFamily = studioparts.JellyRoundedFontFamily
