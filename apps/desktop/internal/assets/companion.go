package assets

import _ "embed"

//go:embed svg/companion.svg
var companion []byte

// CompanionSVG is the chat portrait, independent of provider branding.
func CompanionSVG() []byte { return companion }
