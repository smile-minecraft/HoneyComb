// Package app holds the headless state model of the HoneyComb mobile companion
// client: the four bottom tabs, their rendered rows, and the small state
// machines behind the coding agent, the plan hex map, usage meters, and the
// kill switch.
//
// The package has no UI toolkit binding, so the iOS and Android shells and the
// headless CLI inspection mode all drive the same model. Colours are resolved
// through semantic tokens of the active protocol.ThemePalette, so no view of
// the companion client holds a colour literal; the only colour values are the
// built-in theme presets of internal/mobileui.
package app
