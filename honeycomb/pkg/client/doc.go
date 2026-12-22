// Package client is the public HoneyComb SDK. It is the one client surface the
// desktop shell, the mobile shell, the bots and the hc CLI speak to honeycombd
// through.
//
// Two implementations share it:
//
//   - LocalClient, over the daemon unix socket or a loopback address, which is
//     how the desktop shell and the hc CLI reach the local daemon.
//   - RemoteClient, over HTTPS and WSS with a device bearer token and last_seq
//     resume, which is how a phone reaches a honeycombd over Tailscale.
//
// Neither client ever opens a plaintext connection to a public address:
// LocalClient accepts a unix socket or a loopback host only, and RemoteClient
// requires https or an explicit loopback opt-in.
//
// The package is wire only. It depends on the Go standard library, pkg/protocol
// and the websocket library, never on the daemon or on the HiveWork engine: a
// phone links this package and must not carry the daemon's SQLite store or its
// internal packages. The read models below therefore mirror the JSON the daemon
// serves (see wire.go).
package client
