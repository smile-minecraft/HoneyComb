// Package app holds the headless state model of the HoneyComb mobile companion
// client: the four bottom tabs, their rendered rows, and the small state
// machines behind approvals, the plan hex map, usage meters, and the kill
// switch.
//
// The package has no UI toolkit binding, so the iOS and Android shells and the
// headless CLI inspection mode all drive the same model. Colours are resolved
// through semantic tokens of the protocol.ThemePalette streamed by honeycombd,
// so no colour literal appears in the companion client.
package app
