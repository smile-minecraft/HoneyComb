// Package mobileui is the MyGo native interface of the HoneyComb mobile
// companion: a header with the broker link, the Bots, Hive, Approvals and
// Usage screens, the bottom tab bar, the diff sheet and the pairing sheet,
// built with ui and ui/mobile.
//
// The package keeps no companion state of its own. Every screen reads the
// internal/app controller and every tap calls a controller method; Model only
// holds what the toolkit needs to redraw (a revision signal, the selected tab
// mirror, the open sheets). Colours come from the semantic tokens of the
// controller's theme, resolved once per theme into a Palette.
package mobileui
