//go:build !(js && wasm)

package remote

// pageOrigin reports no origin: a native companion is not served by the daemon
// it talks to, so no address is trusted for being the origin of a page.
func pageOrigin() string { return "" }
