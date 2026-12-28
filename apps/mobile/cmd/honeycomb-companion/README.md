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
| `mygo.json` | MyGo project file: name, identifier, version, copyright, iOS and Android settings |
| `resources/icon.png` | The 1024 x 1024 app icon MyGo compiles into the iOS and Android AppIcon |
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

- iOS: a Mac with Xcode. Signing for devices needs an Apple developer team and
  a provisioning profile for `tw.smile-lab.honeycomb.companion`, both of which
  `scripts/package-companion-ios.sh` injects into a scratch copy of `mygo.json`
  rather than into the tracked one.
- Android: Android Studio with the SDK and the NDK, and JDK 17 or newer.

The build outputs (`build/`, `dist/`) are ignored by git.

## Package and upload for iOS

`scripts/package-companion-ios.sh` wraps `mygo build` for the companion. It
checks the arguments, stages the package in a scratch copy of this directory,
injects the version, build number, Apple team, distribution and provisioning
profile into that copy's `mygo.json` with `plutil`, builds, verifies what MyGo
produced, and writes the artifact to `dist/companion-ios`. The tracked
`mygo.json` carries none of those values, so no team ID and no profile name is
ever committed.

```sh
# Simulator .app: no team, no signature
bash scripts/package-companion-ios.sh --version 0.2.0 --simulator

# Device .ipa for the App Store, signed with the team and the installed profile
APPLE_TEAM_ID=ABCDE12345 bash scripts/package-companion-ios.sh \
    --version 0.2.0 --build 7

# Build, verify and upload to App Store Connect (TestFlight)
MYGO_ASC_KEY_ID=... MYGO_ASC_ISSUER_ID=... MYGO_ASC_KEY=~/keys/AuthKey.p8 \
    bash scripts/package-companion-ios.sh --version 0.2.0 --build 8 --upload

# Everything but the build: check the arguments and print the plan
bash scripts/package-companion-ios.sh --version 0.2.0 --team ABCDE12345 --dry-run
```

Options: `--version` (required, with or without a leading `v`), `--build` (the
`CFBundleVersion` of the build, `1` by default; every upload of a version needs
a bigger one), `--team` (also `APPLE_TEAM_ID`, required unless `--simulator`),
`--profile` (a profile name, UUID or the path of a `.mobileprovision`, also
`IOS_PROVISIONING_PROFILE`; without one MyGo picks the installed profile that
fits `tw.smile-lab.honeycomb.companion`), `--distribution` (`app-store`,
`development` or `ad-hoc`; `app-store` by default), `--simulator`, `--out`,
`--upload` and `--dry-run`.

What the script checks before it reports success:

- The Simulator build: `HoneyComb.app` exists, its `Info.plist` carries this
  version, this build number and `tw.smile-lab.honeycomb.companion`, and the
  bundle holds the compiled `AppIcon` (`Assets.car` and `CFBundleIconName`).
- The device build: the `.ipa` unpacks to `Payload/HoneyComb.app` with the same
  `Info.plist` checks, an `AppIcon`, an `embedded.mobileprovision` and a
  signature that `codesign --verify --deep --strict` accepts. `SHA256SUMS` is
  written next to the `.ipa` under `--out`.

Before the first device build or upload, outside this repository:

- An Apple Developer Program membership, with the bundle ID
  `tw.smile-lab.honeycomb.companion` registered in the Developer portal.
- The team ID from the portal's membership page, and a Mac with Xcode whose
  account is signed in, so the signing certificate is in the login Keychain.
- A provisioning profile for that bundle ID and the distribution kind, either
  installed under `~/Library/Developer/Xcode/UserData/Provisioning Profiles` or
  passed with `--profile`.
- For `--upload`: an App Store Connect API key with the App Manager role, from
  App Store Connect > Users and Access > Integrations. Its key ID goes in
  `MYGO_ASC_KEY_ID`, its issuer ID in `MYGO_ASC_ISSUER_ID` and the path of its
  `.p8` file in `MYGO_ASC_KEY`. The app record itself has to exist in App Store
  Connect first; the build then shows in TestFlight once Apple has processed it.

The script prints no key value, no team name and no signing identity, and it
removes its scratch copy on every exit path. Its own test,
`scripts/package-companion-ios_test.sh`, covers the argument checks, `--help`
and `--dry-run` without Xcode, a Keychain or the network.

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
