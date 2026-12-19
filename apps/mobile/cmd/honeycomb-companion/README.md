# honeycomb-companion

The HoneyComb mobile companion app. It renders the four bottom tabs of the
companion (Bots, Hive, Approvals, Usage) with the MyGo native UI toolkit and
`ui/mobile`, and pairs with a `honeycombd` broker over the companion event
stream of `internal/remote`.

This directory is the iOS and Android host: the `mygo` CLI compiles the Swift
and Kotlin shells around this Go `main` package from `mygo.json`, so the
repository carries no Xcode or Gradle project of its own.

## Layout

| Path | Role |
| --- | --- |
| `main.go` | App entry: flags, pairing, desktop development window, headless `-render` |
| `mygo.json` | MyGo project file: name, identifier, version, iOS and Android settings |
| `../../internal/mobileui` | The MyGo views. Every row, card, meter and action is driven by `internal/app` |
| `../../internal/session` | Pairing validation, event stream into the controller, diff downloads |
| `../../internal/app` | The headless controllers (tabs, hive map, approvals, usage and kill switch) |
| `../../internal/remote` | Endpoint policy, in-memory pairing credential, reconnecting event stream |

## Develop on the desktop

```sh
go run ./apps/mobile/cmd/honeycomb-companion
go run ./apps/mobile/cmd/honeycomb-companion -tab usage -theme daylight-honeycomb
go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab approvals
```

The desktop window is phone sized (390 x 844 DIPs). Pair from the header
button, or from the command line with the pairing code in the environment,
never as a flag:

```sh
HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
    -endpoint wss://hive.example.ts.net/companion/events -session pair-1
```

Only `https://` and `wss://` endpoints are accepted. A plaintext `http://`
or `ws://` endpoint is accepted on `127.0.0.1` or `::1` only, and only with
`-allow-insecure-loopback`, for local tests.

## Build for phones

Phone builds go through the `mygo` CLI at the version `go.mod` pins:

```sh
go install github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.14
cd apps/mobile/cmd/honeycomb-companion
mygo doctor                          # checks Xcode, the Android SDK, NDK and JDK
mygo dev -platform ios               # booted iOS simulator
mygo dev -platform android           # device or emulator that adb reaches
mygo build -platform ios/simulator   # dist/ios-simulator/HoneyComb.app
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
- Tab switching, approve and reject (buttons and swipe actions), the diff
  sheet (download, display, failure, close), the two-step kill switch
  (confirm, cancel, release, and expiry of an unconfirmed arm), the usage
  meters and the hive map (tap on the map and on the task list).
- An end-to-end run against a local `httptest` broker: pairing credential,
  server-sent events into the controller, a dropped stream resumed with
  `last_seq`, duplicate suppression, and the diff download with the pairing
  credential sent only to the broker origin.

Not verified here:

- No build or run on an iOS simulator, an Android emulator or a physical
  device. `mygo build` and `mygo dev` for phones need Xcode or the Android
  SDK and NDK, which this repository's checks do not use. Safe areas, the
  software keyboard over the pairing sheet, gestures with real fingers and
  platform font rendering are therefore unverified on phones.
- Approve, reject and kill switch decisions are recorded in the controller
  and reported through `mobileui.Hooks`; the companion protocol has no
  command channel back to the broker yet, so the host only logs them.
- The pairing code lives in memory only, by design of `internal/remote`, so
  the app asks for it again after every restart. Keychain or Keystore
  storage is not implemented.
- The Bots tab lists bots only when a host calls `BotsState.ApplyBots`; the
  companion stream carries no bot list event yet.
