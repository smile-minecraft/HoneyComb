//go:build js && wasm

package main

import (
	"errors"
	"fmt"
	"strings"
	"syscall/js"

	"github.com/egoist/mygo"
)

// storagePrefix namespaces every entry the companion keeps in the browser
// storage, so the page never reads or writes a key of another application on
// the same origin.
const storagePrefix = "honeycomb.companion."

// defaultSecretStore reports the credential store of a browser companion: the
// page keeps the pairing credential and the broker settings in its own
// localStorage. A browser has no keychain, and the alternative is losing the
// pairing on every reload.
func defaultSecretStore() secretStore { return browserSecretStore{} }

// defaultEndpoint reports the broker address the companion prefills when the
// command line names none: the origin the page itself was served from. The
// daemon that serves the page is the daemon the page talks to, so the operator
// has no address to type on a phone.
func defaultEndpoint() string {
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
	// An opaque origin reports the string "null", which is no address at all.
	trimmed := strings.TrimSpace(origin.String())
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	return trimmed
}

// browserSecretStore keeps one secret per key in the localStorage of the page.
// It never logs a value: the entries are the device credential and the broker
// settings, and neither belongs in a console.
type browserSecretStore struct{}

// Set stores value under key.
func (s browserSecretStore) Set(key string, value []byte) (err error) {
	storage, ok := browserStorage()
	if !ok {
		return errors.ErrUnsupported
	}
	defer func() {
		if rec := recover(); rec != nil {
			// A browser refuses a write when the quota is exhausted or when
			// storage is blocked for the page. The caller keeps the credential
			// in memory for this run and reports that it is not persistent.
			err = fmt.Errorf("browser storage refused the entry: %v", rec)
		}
	}()
	storage.Call("setItem", s.storageKey(key), string(value))
	return nil
}

// Get reads the secret under key. A key the page never stored is reported as
// mygo.ErrSecretNotFound, which is what the credential store reads as "pair
// again", while a browser without storage reports ErrUnsupported.
func (s browserSecretStore) Get(key string) (value []byte, err error) {
	storage, ok := browserStorage()
	if !ok {
		return nil, errors.ErrUnsupported
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("browser storage refused the read: %v", rec)
		}
	}()
	raw := storage.Call("getItem", s.storageKey(key))
	if raw.IsUndefined() || raw.IsNull() {
		return nil, mygo.ErrSecretNotFound
	}
	text := raw.String()
	if text == "" {
		return nil, mygo.ErrSecretNotFound
	}
	return []byte(text), nil
}

// Delete removes the secret under key. A key the page never stored is not an
// error: clearing a credential that is already gone is what a logout does.
func (s browserSecretStore) Delete(key string) (err error) {
	storage, ok := browserStorage()
	if !ok {
		return errors.ErrUnsupported
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("browser storage refused the delete: %v", rec)
		}
	}()
	storage.Call("removeItem", s.storageKey(key))
	return nil
}

// storageKey namespaces one key of the companion.
func (s browserSecretStore) storageKey(key string) string { return storagePrefix + key }

// browserStorage reports the localStorage of the page. A page in a private
// window or one with storage disabled has none, and reading it can throw, so
// both are reported as "no storage" instead of panicking.
func browserStorage() (storage js.Value, ok bool) {
	global := js.Global()
	if global.IsUndefined() || global.IsNull() {
		return js.Value{}, false
	}
	defer func() {
		if rec := recover(); rec != nil {
			storage, ok = js.Value{}, false
		}
	}()
	candidate := global.Get("localStorage")
	if candidate.IsUndefined() || candidate.IsNull() {
		return js.Value{}, false
	}
	return candidate, true
}
