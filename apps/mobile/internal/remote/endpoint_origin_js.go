//go:build js && wasm

package remote

import (
	"strings"
	"syscall/js"
)

// pageOrigin returns the origin of the page the companion runs in, or an empty
// string when it has none. A browser companion is served by the daemon it talks
// to, so the origin the browser reports is the one address the page reaches
// over the transport it was loaded from.
func pageOrigin() string {
	global := js.Global()
	if global.IsUndefined() || global.IsNull() {
		return ""
	}
	location := global.Get("location")
	if location.IsUndefined() || location.IsNull() {
		return ""
	}
	origin := location.Get("origin")
	if origin.Type() != js.TypeString {
		return ""
	}
	// An opaque origin reports the string "null", which is no origin at all.
	trimmed := strings.TrimSpace(origin.String())
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	return trimmed
}
