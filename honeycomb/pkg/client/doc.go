// Package client is the public HoneyComb SDK. It is the one client surface the
// desktop shell, the mobile shell, the bots and the hc CLI speak to honeycombd
// through.
//
// Three implementations share it:
//
//   - InProcessClient, wired straight to a gateway.Server handler and event
//     source, for hosts that embed the daemon.
//   - LocalClient, over the daemon unix socket or a loopback address, which is
//     how the desktop shell and the hc CLI reach the local daemon.
//   - RemoteClient, over HTTPS and WSS with a device bearer token and last_seq
//     resume, which is how a phone reaches a honeycombd over Tailscale.
//
// Neither the local nor the remote client ever opens a plaintext connection to
// a public address: LocalClient accepts a unix socket or a loopback host only,
// and RemoteClient requires https or an explicit loopback opt-in.
package client
