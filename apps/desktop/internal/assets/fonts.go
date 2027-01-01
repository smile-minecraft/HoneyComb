package assets

import (
	_ "embed"
)

// Bundled Latin-subset variable TTF fonts (SIL OFL 1.1). Only apps/desktop
// embeds these; CJK and Emoji fall back to native operating system families.
//
//go:embed fonts/Inter-Latin.ttf
var interFontTTF []byte

//go:embed fonts/FiraCode-Latin.ttf
var firaCodeFontTTF []byte

// Bundled font family names registered into the desktop UI renderer.
const (
	BundledUIFontFamily   = "Inter"
	BundledMonoFontFamily = "Fira Code"
)

// InterFontTTF returns the embedded Latin-subset Inter variable TTF bytes.
func InterFontTTF() []byte { return interFontTTF }

// FiraCodeFontTTF returns the embedded Latin-subset Fira Code variable TTF bytes.
func FiraCodeFontTTF() []byte { return firaCodeFontTTF }

// BundledFontFamilies returns the family names of the desktop fonts shipped
// with Studio.
func BundledFontFamilies() []string {
	return []string{BundledUIFontFamily, BundledMonoFontFamily}
}
