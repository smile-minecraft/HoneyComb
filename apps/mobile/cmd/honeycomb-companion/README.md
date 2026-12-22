# honeycomb-companion

The HoneyComb mobile companion app. It renders the four bottom tabs of the
companion (Bots, Hive, Agent, Usage) with the MyGo native UI toolkit and
`ui/mobile`, and pairs with a `honeycombd` broker through the gateway client of
`honeycomb/pkg/client` (`POST /rpc`, `GET /ws`, `GET /healthz`).

A pairing is one one-time code from the broker: the phone sends it once, keeps
the issued device credential in the platform secure store (Keychain, Keystore,
Credential Manager, Secret Service) and from then on reads the broker with it.
The app has no approval flow of its own: it lists the agent sessions, shows the
transcript and the questions an agent asks, answers with the options the agent
offered, and stops a running turn. What an agent may do is decided by its own
permission settings.

This directory is the iOS and Android host: the `mygo` CLI compiles the Swift
and Kotlin shells around this Go `main` package from `mygo.json`, so the
repository carries no Xcode or Gradle project of its own.

## Layout

| Path | Role |
| --- | --- |
| `main.go` | App entry: flags, pairing, desktop development window, headless `-render` |
| `mygo.json` | MyGo project file: name, identifier, version, iOS and Android settings |
| `../../internal/mobileui` | The MyGo views. Every row, card, meter and action is driven by `internal/app` |
| `../../internal/session` | Pairing, the event stream into the controller, answering and stopping an agent |
| `../../internal/app` | The headless controllers (tabs, bots, hive map, agent sessions, usage and kill switch) |
| `../../internal/remote` | Endpoint policy and the device credential store over the platform secure store |
| `../../internal/genui` | The GenUI artifacts and decision cards the broker serves |

## Develop on the desktop

```sh
go run ./apps/mobile/cmd/honeycomb-companion
go run ./apps/mobile/cmd/honeycomb-companion -tab agent -theme daylight-honeycomb
go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab usage
```

The desktop window is phone sized (390 x 844 DIPs). Pair from the header
button, or from the command line with the pairing code in the environment,
never as a flag, so the code never shows up in the process list:

```sh
HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
    -endpoint https://hive.example.ts.net -device "Smile's phone"
```

The endpoint is the broker origin: `https://` or `wss://`. A plaintext
`http://` or `ws://` endpoint is accepted on `127.0.0.1` or `::1` only, and only
with `-allow-insecure-loopback`, for local tests. Without a code on the command
line the stored device credential is used, so the second launch pairs nothing.
On a platform without a secure store the credential is kept in memory only and
the header says that the phone has to pair again after a restart.

## Build for phones

Phone builds go through the `mygo` CLI at the version `go.mod` pins:

```sh
go install github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.14
cd apps/mobile/cmd/honeycomb-companion
mygo doctor                          # checks Xcode, the Android SDK, NDK and JDK
mygo dev -platform ios               # booted iOS simulator
mygo dev -platform android           # device or emulator that adb reaches
mygo build -platform ios/simulator   # build/ios-simulator/HoneyComb.app
mygo build -platform ios             # signed .ipa (needs ios.team and a profile)
mygo build -platform android         # .apk and .aab (debug key unless android.keystore)
```

Requirements, per the MyGo phone documentation:

- iOS: a Mac with Xcode. Signing for devices needs an Apple developer team
  (`ios.team` in `mygo.json`) and a provisioning profile for
  `tw.smile-lab.honeycomb.companion`.
- Android: Android Studio with the SDK and the NDK, and JDK 17 or newer.

The build outputs (`build/`, `dist/`) are ignored by git.

## Toolchain boundary

The repository rule is pure Go: every package here builds and tests with
`CGO_ENABLED=0` for darwin, linux and windows, and none imports `"C"`.

Phone targets are the one place that rule cannot reach. `GOOS=ios` requires
external (cgo) linking, and MyGo's own phone backend
(`github.com/egoist/mygo/internal/mobile`) carries cgo files for
`GOOS=android`, so `CGO_ENABLED=0 go build` fails for both phone targets by
design of Go and of MyGo. The `mygo` CLI turns cgo on and links with Xcode's
clang or the NDK's clang when it builds for phones. That step lives in the
MyGo toolchain, not in HoneyComb's sources, and the desktop, headless and CI
builds never take it.

## What is verified, and what is not

Verified in this repository, on every run of `go test ./apps/mobile/...`:

- Every tab renders headlessly with `ui.NewTester` at phone size, in both
  built-in themes, and the command line `-render` path writes a PNG per tab.
- Tab switching, the four-tab bar and its badges (unread notifications on Bots,
  waiting questions of every session plus open decision cards on Agent), the
  two-step kill switch (confirm, cancel, release, and expiry of an unconfirmed
  arm), the usage meters and the hive map.
- The Agent tab against a fake broker: session list, transcript, the questions
  an agent asks answered with the options it offered, the stop button, and a
  conversation deleted on another surface leaving the phone with the event
  itself.
- The pairing path: one-time code exchange through the gateway, the credential
  stored in a fake platform store (never the real keychain), the stored
  credential reused on the next launch, a pairing on a platform without a
  secure store kept in memory with a notice, and a refused code that appears in
  no error line and no log.
- An end to end run against a real `honeycombd` binary built from this
  repository: a pairing code minted on the local socket, the phone pairing with
  it, listing its sessions, receiving an event on the stream, reconnecting, and
  the broker refusing a replayed code, a revoked device and every method that is
  not on the paired-device allow-list.

Verified by hand on the iOS Simulator (iPhone 17, iOS 27.2) against a real
`honeycombd` behind a local HTTPS proxy, with a scripted ACP agent:

- Pairing with a typed code, the credential kept in the simulator's Keychain
  and used again after the app was relaunched.
- Reading a session and its live draft, answering a question both ways, and
  stopping a turn.
- Reconnecting by itself after `honeycombd` was restarted.
- The header under the status bar and the camera cutout, the tab bar above the
  home indicator, and the pairing sheet with the on-screen keyboard up.

Not verified here:

- No run on a physical iPhone, an Android emulator or an Android phone. No CI
  check builds for a phone: that needs Xcode, or the Android SDK and NDK.
- The platform secure store itself (`mygo.Secrets`) is exercised through a fake
  in the tests. The Keychain was used in the simulator run above; the Android
  Keystore was not.
- A paired phone reads the GenUI decision cards but may not dispatch their
  actions; the broker refuses that method, so the app explains the refusal and
  rolls the card back.
