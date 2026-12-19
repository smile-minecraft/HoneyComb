English | [繁體中文](./README.zh-TW.md)

# HoneyComb

**HoneyComb** is a pure-Go, cross-platform **Agentic Development Environment (ADE)** organized as a Go Multi-Module Workspace (`go.work`). It combines persistent domain assistant bots, multi-project Agent Client Protocol (ACP) orchestration, an embedded governance and memory engine (**HiveWork**), sandboxed worker bees (**WorkBee**), a native GPU desktop workbench (**HoneyComb Studio**), and a Go/MyGo mobile companion (**HoneyComb Companion**).

## Monorepo Modules and Dependency Direction

Dependencies strictly flow in one direction and every Go module compiles with `CGO_ENABLED=0` (enforced by [`scripts/check.sh`](./scripts/check.sh) via AST import audits, three-platform transitive `go list` graphs, and `go.mod` checks):

| Module | Standalone Binary / Output | Role in HoneyComb | Allowed Workspace Dependencies |
| --- | --- | --- | --- |
| [`pkg/protocol`](./pkg/protocol) | Go library (`stdlib` only) | Shared wire, domain, telemetry, plugin, and theme contracts | None (`stdlib` only) |
| [`hivework`](./hivework) | `hivework` CLI & stdio MCP server | Task/plan state machine, verification gates, three-layer hybrid memory, telemetry/transcript indexing, scorecard engine, and SmileWork migrator | `pkg/protocol` |
| [`workbee`](./workbee) | `workbee` CLI, ACP & MCP server | Sandboxed worker/reviewer engine (`bee_spawn`, `bee_status`, `bee_cancel`, `bee_broker_info`), worktree guards, and resource throttling | `pkg/protocol` |
| [`honeycomb`](./honeycomb) | `honeycombd` daemon & `hc` CLI | Unified control plane wiring HiveWork and WorkBee in-process with ACP host, MCP/Skill broker, plugin host, PTY manager, and Discord/Telegram bot gateway | `pkg/protocol`, `hivework`, `workbee` |
| [`apps/desktop`](./apps/desktop) | `honeycomb-studio` & `honeycomb-desktop` | Native MyGo GPU desktop workbench (`honeycomb-studio`) and headless shell/diagnostic CLI (`honeycomb-desktop`) | `pkg/protocol`, `honeycomb/pkg/...` |
| [`apps/mobile`](./apps/mobile) | `honeycomb-companion` & `honeycomb-mobile` | MyGo `ui/mobile` companion app for iOS/Android/desktop-dev (`honeycomb-companion`) and headless client/status binary (`honeycomb-mobile`) | `pkg/protocol`, `honeycomb/pkg/...` |

`hivework` and `workbee` are peers that never import each other. `apps/desktop` and `apps/mobile` are thin clients that talk to `honeycombd` over protocol contracts without importing SQLite drivers, `hivework`, or `workbee`.

---

## HoneyComb Studio (`apps/desktop`)

**HoneyComb Studio** is a native pure-Go desktop application rendered directly by the MyGo UI toolkit (no `cgo`, no WebView).

### Build and Launch

```sh
# Launch HoneyComb Studio (auto-probes a local honeycombd socket; falls back to demo mode)
go run ./apps/desktop/cmd/honeycomb-studio

# Or build the standalone binary
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio

# Useful flags
go run ./apps/desktop/cmd/honeycomb-studio -demo
go run ./apps/desktop/cmd/honeycomb-studio -socket /path/to/honeycombd.sock
go run ./apps/desktop/cmd/honeycomb-studio -root /path/to/project -view kanban -deck files
go run ./apps/desktop/cmd/honeycomb-studio -render studio.png -view hex_map -theme midnight-plum-dark

# Headless shell diagnostics & endpoint validation
go run ./apps/desktop/cmd/honeycomb-desktop --check
go run ./apps/desktop/cmd/honeycomb-desktop --headless
```

When `-demo` is not passed, `honeycomb-studio` probes `$HONEYCOMB_SOCKET`, `-data-dir` / `$HONEYCOMB_DATA_DIR`, `~/.honeycomb/honeycombd.sock`, and `$TMPDIR/honeycombd.sock` (override directly with `-socket`).

### Features

- **Live Daemon & Demo Fallback**: Connects to `honeycombd` over its local Unix domain socket to load project, session, bot, hex-map, work-item, notification, plugin, and theme snapshots and follow live daemon events. When no daemon is reachable (or `-demo` is set), Studio starts in its built-in **demo workspace** and displays the connection status in the banner.
- **Four-Column Workbench**:
  1. **Rail**: Project switcher and quick workspace slots.
  2. **Sidebar**: Lead/subagent sessions, domain bot DMs, and channels.
  3. **Stage**: Switchable `hex_map` (hexagonal plan/task graph), `kanban`, and `conversation` (collapsible turn work groups) views.
  4. **Workspace Deck** (collapsible): Project file tree with Git status, read-only code editor, split/unified Git diff viewer, Markdown/HTML preview, xterm-compatible PTY-backed terminal surface, GitHub pull request panel (via local `gh`), linked items, device, side chat, and plugin surfaces.
- **VS Code Theme Import & Hot-Switching**: Includes built-in presets (`midnight-plum-dark`, `daylight-honeycomb`, `honeycomb-contrast`) and parses VS Code `*-color-theme.json` / `.jsonc` files, hot-switching every pane and syntax token without restarting.
- **Plugin Manifest & Declarative UI**: Renders plugin-contributed deck surfaces declared in `plugin.toml` manifests through `pluginui` (`DeclarativeUINode` trees) under workspace trust and capability controls.

---

## Mobile Companion (`apps/mobile`)

The mobile companion uses MyGo `ui/mobile` around shared headless controllers (`apps/mobile/internal/app`) and an authenticated reconnecting stream client (`apps/mobile/internal/session` and `apps/mobile/internal/remote`).

### Current Scope

- **Four Bottom Tabs**: `bots`, `hive` (interactive hex map with WorkBee glyphs and task list), `approvals` (approval cards with approve/reject buttons, swipe actions, bottom-sheet diff viewer, and two-step kill switch), and `usage` (quota and context meters).
- **Transport Policy**: Accepts `https://` and `wss://` broker endpoints by default; plaintext `http://` and `ws://` require `127.0.0.1` / `::1` with `-allow-insecure-loopback`. The pairing secret is passed via `HONEYCOMB_PAIRING_SECRET` or the in-app pairing sheet and kept in memory only.
- **Headless CLI**: `honeycomb-mobile -status` reports protocol version, tabs, and endpoint policy.

### Desktop Dev, Phone Builds, and Tests

```sh
# Run the phone-sized (390x844 DIP) development window on desktop
go run ./apps/mobile/cmd/honeycomb-companion
go run ./apps/mobile/cmd/honeycomb-companion -tab approvals -theme daylight-honeycomb
go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab usage

# Pair from the command line against a broker stream
HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
  -endpoint wss://hive.example.ts.net/companion/events -session pair-1

# Headless status check and Go unit tests (including ui.NewTester headless renders)
go run ./apps/mobile/cmd/honeycomb-mobile -status
CGO_ENABLED=0 go test ./apps/mobile/...
```

For packaging iOS/Android shells via `mygo` (`mygo@v1.0.0-beta.14`, Xcode for iOS, Android SDK/NDK + JDK 17+ for Android), see [`apps/mobile/cmd/honeycomb-companion/README.md`](./apps/mobile/cmd/honeycomb-companion/README.md). Note that phone builds (`GOOS=ios` / `GOOS=android`) invoke cgo inside MyGo's native mobile toolchain, whereas all other workspace builds, shipped binaries, and CI build jobs stay on `CGO_ENABLED=0` (only the race-detector test stage runs `CGO_ENABLED=1 go test -race`).

---

## Backend & Standalone CLIs

### `hivework`

`hivework` is a zero-`cgo`, pure-Go governance engine (with pure-Go SQLite storage) and stdio MCP server (23 annotated MCP tools). It builds standalone with `GOWORK=off`.

```sh
# Database resolution order: --db, $HIVEWORK_DB, then .hivework/hivework.db
hivework status  [--db <path>] [--project <id>] [--list <n>] [--json]
hivework score   [--db <path>] [--role worker|reviewer|lead] [--model <name>] [--tags a,b] [--project <id>] [--json]
hivework search  [--db <path>] [--layer global|domain|project] [--domain <id>] [--project <id>] [--limit <n>] [--tag <t>] [--kind <k>] [--retired] [--json] <query>
hivework migrate --from-smilework <source.db> --db <target.db> [--domain <slug>] [--dry-run] [--json]
hivework mcp     [--db <path>]
hivework version
```

`hivework migrate` imports SmileWork databases idempotently (including work items, knowledge, signals, runs, and legacy events; re-running skips already-migrated rows) and explicitly requires `--db` or `HIVEWORK_DB`.

### `honeycombd` and `hc`

`honeycombd` runs the local Unix domain socket JSON-RPC server (plus an optional authenticated loopback TCP listener via `--addr`, e.g. `127.0.0.1:7727`), ACP host, MCP/Skill broker, plugin host, PTY manager, and Discord/Telegram bot gateway.

```sh
# Start the daemon directly or through hc
honeycombd [--data-dir <dir>] [--socket <path>] [--db <file>] [--addr <host:port>] [--version]
hc start [--check] [--data-dir <dir>] [--socket <path>] [--db <file>] [--addr <host:port>]

# Control-plane commands (respect --socket, $HONEYCOMB_SOCKET, or $HONEYCOMB_DATA_DIR/honeycombd.sock)
hc status [--json]
hc work list [--project <id>] [--parent <id>] [--owner <name>] [--status <name>] [--limit <n>] [--json]
hc notify [--json]
hc notify read [--id <id>] [--count <n>] [--domain <name>] [--project <id>] [--channel <id>] [--json]
hc events [--after <seq>] [--limit <n>] [--follow] [--json]
hc pair [--name <device>] [--json]
hc revoke <device-id>
hc plugin list|enable <id>|disable <id> [--json]
hc theme get|set <theme-id> [--json]
hc version [--json]
```

### `workbee`

`workbee` runs standalone workers, serves ACP or MCP over stdio, and verifies sandbox/git/provider readiness.

```sh
workbee run    --prompt <text> [--role worker|reviewer] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--data-dir <dir>] [--work-id <id>] [--project-id <id>] [--max-steps <n>] [--time-limit <dur>] [--json]
workbee acp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>]
workbee mcp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>]
workbee doctor [--json] [--data-dir <dir>]
workbee version
```

---

## Integration & Verification

All standard repository checks run locally and in [`.github/workflows/ci.yml`](./.github/workflows/ci.yml):

```sh
# 1. Static guard rails: gofmt, go vet, 3-layer module dependency audit, hygiene, UI zero-emoji guard
bash scripts/check.sh

# 2. Pure-Go unit tests across all 6 workspace modules (CGO_ENABLED=0)
bash scripts/test.sh

# 3. Full release gate (or pass individual stage names: check | race | isolation | cross-build)
bash scripts/verify.sh

# 4. Build and run version/status smoke checks for all 7 release CLIs on the current host (CGO_ENABLED=0)
bash scripts/release-smoke.sh
```

Stages in [`scripts/verify.sh`](./scripts/verify.sh):

| Stage | What it runs |
| --- | --- |
| `check` | [`scripts/check.sh`](./scripts/check.sh) |
| `race` | `CGO_ENABLED=1 go test -race` across all six modules |
| `isolation` | `GOWORK=off CGO_ENABLED=0` build and test for `pkg/protocol`, `hivework`, and `workbee` (linking local `pkg/protocol` via a temporary `-modfile` so tracked `go.mod` stays clean) |
| `cross-build` | `CGO_ENABLED=0 go build` across `darwin/arm64`, `linux/amd64`, and `windows/amd64` |

[`.github/workflows/ci.yml`](./.github/workflows/ci.yml) runs six CI jobs on pushes and pull requests to `main`: `check`, `test`, `standalone-isolation`, `cross-build`, `release-snapshot`, and `host-smoke` (a three-runner matrix across `ubuntu-latest`, `macos-latest`, and `windows-latest` executing `bash scripts/release-smoke.sh`).

### Environment-Gated Real Provider ACP Smoke Tests

`TestRealProviderCLISmoke` in `honeycomb/internal/acp` probes locally installed provider CLIs (`opencode`, `claude`, `pi`, `codex`, `antigravity`) against `Initialize` and `NewSession` (15-second timeout per provider subtest):

```sh
# Probe installed CLIs through ACP initialize + session/new (skips missing/unconfigured CLIs)
HONEYCOMB_ACP_SMOKE=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke

# Also send a short prompt ("Reply with the single word ok.")
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_PROMPT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke

# Fail instead of skipping when an installed CLI fails Start/Initialize/NewSession/Prompt
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_STRICT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
```

- `HONEYCOMB_ACP_SMOKE=1`: Enables `TestRealProviderCLISmoke` (otherwise skipped). Missing binaries on `PATH` still skip.
- `HONEYCOMB_ACP_SMOKE_PROMPT=1`: Runs `client.Prompt(...)` after `NewSession`.
- `HONEYCOMB_ACP_SMOKE_STRICT=1`: Turns failures on installed CLIs (`Start`, `Initialize`, `NewSession`, `Prompt`) from `t.Skipf` into `t.Fatalf`.

---

## Release Flow

[`.goreleaser.yaml`](./.goreleaser.yaml) defines `CGO_ENABLED=0` builds for 7 binaries (`hivework`, `workbee`, `honeycombd`, `hc`, `honeycomb-desktop`, `honeycomb-studio`, `honeycomb-mobile`) across 3 platforms (`darwin/arm64`, `linux/amd64`, `windows/amd64`), producing 21 `.tar.gz` archives and `honeycomb_<version>_checksums.txt` (`sha256`).

Validate the release build and host binaries locally without tagging or publishing:

```sh
# Validate .goreleaser.yaml, 21 snapshot archives, checksums, and host binaries
bash scripts/release-snapshot.sh

# Build all 7 release CLIs with CGO_ENABLED=0 on the current host and run version/status smoke checks
bash scripts/release-smoke.sh
```

[`scripts/release-snapshot.sh`](./scripts/release-snapshot.sh) runs `goreleaser check`, builds a snapshot via `goreleaser release --snapshot --clean --skip=publish` into an isolated temporary directory, verifies all 21 binaries/archives/SHA-256 checksums, and runs non-interactive smoke checks on the 7 host binaries when the host matches a release platform. `scripts/release-smoke.sh` builds all 7 release CLIs with `CGO_ENABLED=0` into a temporary directory and verifies their version/status commands on the current host. CI runs `release-snapshot` alongside the three-runner `host-smoke` matrix (`ubuntu-latest`, `macos-latest`, `windows-latest`).

**Draft release automation** (`.github/workflows/release.yml`):

1. Triggered **only** when a root `v*` tag is pushed (independent submodule tags `hivework/v*`, `workbee/v*`, and `honeycomb/v*` do **not** trigger this workflow).
2. Runs `bash scripts/verify.sh` and `bash scripts/release-snapshot.sh` as mandatory gates.
3. Runs `goreleaser release --clean` (with `contents: write` scoped strictly to the release job) to upload all 21 `.tar.gz` archives and `honeycomb_<version>_checksums.txt` to a **draft** GitHub Release.
4. Requires manual review of the draft release artifacts, checksums, and release notes before publishing.

**Tagging convention** (documented in [`.goreleaser.yaml`](./.goreleaser.yaml)):

- Root monorepo release tag: `v*` (triggers `.github/workflows/release.yml` to build all 7 binaries and create a draft GitHub Release).
- Independent Go submodule tags: `hivework/v*`, `workbee/v*`, and `honeycomb/v*` (do not trigger `.github/workflows/release.yml`).

> **Current Release Status**: Release automation (`.github/workflows/release.yml`), host smoke CI, and [v0.1.0 release notes](./CHANGELOG.md) are prepared, and snapshot/host-smoke verification covers the build pipeline. However, **no `v0.1.0` git tag has been pushed, no GitHub Release has been created or published, and no artifacts have been published or deployed.** See [`CHANGELOG.md`](./CHANGELOG.md) for the `v0.1.0` summary and limitations.

---

## Known Limitations

- **Verified host platform**: Interactive end-to-end desktop verification was performed on **macOS `arm64`** only. In CI, the `host-smoke` matrix runs `bash scripts/release-smoke.sh` across `ubuntu-latest`, `macos-latest`, and `windows-latest` to build and execute version/status checks for all 7 CLI binaries. However, **Linux and Windows GUI runtime behavior, as well as iOS and Android phone packaging**, have **not** been tested on physical devices, VMs, iOS Simulators, or Android Emulators; coverage for those GUI/mobile targets consists of `CGO_ENABLED=0` cross-compilation, unit tests, and MyGo headless `ui.NewTester` / `-render` checks.
- **Bot gateway testing**: Discord and Telegram adapters are tested against local HTTP/WebSocket protocol stand-ins (including message sends, forum topics, approval-card button callbacks, and configurable local Bot API URLs via `HONEYCOMB_TELEGRAM_API_URL`) rather than live Discord/Telegram cloud credentials.
- **Real provider ACP smoke coverage**: `TestRealProviderCLISmoke` is environment-gated; locally only `opencode` passed a single prompt probe, while running the full suite hit the 15-second per-provider timeout or skipped where the remaining CLIs (`claude`, `pi`, `codex`, `antigravity`) were absent or timed out.
- **Mobile companion write-back & credential storage**: Approve, reject, and kill-switch actions currently update the local controller and host hooks without a command write-back channel to `honeycombd`; pairing secrets stay in memory only (not stored in Keychain/Keystore); and the Bots tab relies on host-supplied bot state.

---

## Contributing & Documentation

- [Release Changelog (CHANGELOG.md)](./CHANGELOG.md)
- [Contributing Guide & Architecture Standards](./CONTRIBUTING.md)
- [Mobile Companion Host README](./apps/mobile/cmd/honeycomb-companion/README.md)
- [License (MIT)](./LICENSE)
