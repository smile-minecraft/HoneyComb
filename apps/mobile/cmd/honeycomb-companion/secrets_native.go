//go:build !js

package main

// defaultSecretStore reports the credential store of a native companion: the
// platform secure store, which is the keychain of macOS and iOS and the
// keystore of Android.
func defaultSecretStore() secretStore { return mygoSecretStore{} }

// defaultEndpoint reports the broker address the companion prefills when the
// command line names none. A native app was not served by the daemon it talks
// to, so it has no origin of its own to offer and the operator pairs with an
// address they type.
func defaultEndpoint() string { return "" }
