# Changelog

All notable changes to HoneyComb are documented in this file.

## v0.1.0

Initial release baseline for HoneyComb. Pushing a root `v0.1.0` tag triggers `.github/workflows/release.yml` to build and attach artifacts to a **draft** GitHub Release for manual review; no `v0.1.0` tag has been pushed and no release has been published yet.

### Added

- **Monorepo & Protocol (`pkg/protocol`)**:
  - Pure-Go (`CGO_ENABLED=0`) Go multi-module workspace (`go.work`) with strict one-way dependency enforcement.
  - Standard-library-only shared contracts covering wire payloads, domain types, telemetry, plugins, and theme tokens.
- **HiveWork (`hivework`)**:
  - Pure-Go embedded and standalone governance engine backed by pure-Go SQLite (`modernc.org/sqlite`).
  - Task and plan state machine with verification gates (`requireRepro`, scope checks, diff hygiene enforcement, and loop-breaker protection).
  - Three-layer knowledge store (`global`, `domain`, `project`) with hybrid search (`hivework search`).
  - Stdio MCP server exposing 23 annotated MCP tools (`hivework mcp`).
  - Idempotent SmileWork database migrator (`hivework migrate --from-smilework`) and role/model scorecard engine (`hivework score`).
- **WorkBee (`workbee`)**:
  - Sandboxed worker and independent-reviewer execution engine (`workbee run`, `workbee doctor`, `workbee version`).
  - Three-platform sandbox support (`darwin`, `linux`, `windows`), Sobek CodeMode execution, worktree path guards, and command-preset allowlists.
  - Stdio ACP server (`workbee acp`) and MCP broker server (`workbee mcp`) exposing `bee_spawn`, `bee_status`, `bee_cancel`, and `bee_broker_info`.
- **Control Plane (`honeycombd` & `hc`)**:
  - Unified daemon (`honeycombd`) wiring HiveWork and WorkBee in-process with a local Unix domain socket / Windows named pipe JSON-RPC server and optional authenticated loopback TCP listener (`--addr`).
  - Integrated ACP host, MCP/Skill capability broker, plugin host, PTY manager, and Discord/Telegram bot gateway.
  - Control-plane CLI (`hc`) supporting `status`, `work`, `notify`, `events`, `pair`, `revoke`, `plugin`, `theme`, and `version`.
- **HoneyComb Studio (`apps/desktop`)**:
  - Native MyGo GPU desktop workbench (`honeycomb-studio`) and headless diagnostic CLI (`honeycomb-desktop`).
  - Live `honeycombd` socket connection with automatic demo workspace fallback (`-demo`).
  - Four-column layout (`rail`, `sidebar`, switchable `stage` with `hex_map` / `kanban` / `conversation`, and collapsible `deck`).
  - Deck panels for project file tree with Git status, read-only code editor, split/unified Git diff viewer, Markdown/HTML preview, xterm-compatible PTY terminal, GitHub PR panel (via local `gh`), linked items, device panel, side chat, and plugin UI.
  - Built-in themes plus VS Code `*-color-theme.json` / `.jsonc` import and live hot-switching, and declarative `plugin.toml` / `pluginui` rendering under workspace trust controls.
- **HoneyComb Companion (`apps/mobile`)**:
  - Go and MyGo `ui/mobile` mobile companion UI (`honeycomb-companion`) and headless diagnostic CLI (`honeycomb-mobile -status`).
  - Four bottom tabs (`bots`, `hive`, `approvals`, `usage`) with interactive hex map, diff bottom sheet, and two-step kill switch.
  - Authenticated reconnecting remote session stream and strict endpoint policy (`https://` and `wss://` by default; plaintext loopback `http://` / `ws://` only with `-allow-insecure-loopback`; pairing secret kept in memory only).

### Verification

- Repository guard rails (`scripts/check.sh`): `gofmt`, `go vet`, three-layer module dependency audit, repository hygiene, and UI zero-emoji check across `apps/desktop` and `apps/mobile`.
- Pure-Go unit test suite (`scripts/test.sh`) and multi-stage verification gate (`scripts/verify.sh`: `check`, `race`, `GOWORK=off` `isolation`, and three-platform `cross-build`).
- Release snapshot verifier (`scripts/release-snapshot.sh`) and host CLI smoke script (`scripts/release-smoke.sh`) that builds and runs version/status checks for all 7 release CLIs with `CGO_ENABLED=0`.
- CI workflow (`.github/workflows/ci.yml`) running `check`, `test`, `standalone-isolation`, `cross-build`, `release-snapshot`, and the three-platform `host-smoke` matrix (`ubuntu-latest`, `macos-latest`, `windows-latest`).

### Release

- GoReleaser configuration (`.goreleaser.yaml`) building 7 `CGO_ENABLED=0` binaries (`hivework`, `workbee`, `honeycombd`, `hc`, `honeycomb-desktop`, `honeycomb-studio`, `honeycomb-mobile`) across `darwin/arm64`, `linux/amd64`, and `windows/amd64` (21 `.tar.gz` archives and `honeycomb_<version>_checksums.txt`).
- Tag-triggered draft release workflow (`.github/workflows/release.yml`) firing only on root `v*` tags: runs `scripts/verify.sh` and `scripts/release-snapshot.sh`, then executes `goreleaser release --clean` to create a **draft** GitHub Release requiring manual review before publishing.

### Known Limitations

- **Verified host platforms**: Interactive desktop verification was performed on **macOS `arm64`** only. Linux and Windows GUI runtime behavior, as well as iOS and Android phone shell packaging, have **not** been tested on physical devices, VMs, iOS Simulators, or Android Emulators; coverage for those targets consists of `CGO_ENABLED=0` cross-compilation, CI CLI `host-smoke` checks across `ubuntu-latest`, `macos-latest`, and `windows-latest`, and MyGo headless `ui.NewTester` / `-render` checks.
- **Bot gateway testing**: Discord and Telegram adapters are tested only against local HTTP/WebSocket protocol stand-ins (including `HONEYCOMB_TELEGRAM_API_URL` for Telegram), not live Discord or Telegram cloud credentials.
- **Real provider ACP smoke coverage**: `TestRealProviderCLISmoke` is environment-gated; locally only `opencode` passed a single prompt probe, while the remaining CLIs (`claude`, `pi`, `codex`, `antigravity`) were either not installed or hit the 15-second per-provider timeout.
- **Mobile companion write-back & credential storage**: Approve, reject, and kill-switch actions currently update the local controller and host hooks without a command write-back channel to `honeycombd`; pairing secrets stay in memory only (not persisted to Keychain/Keystore); and the `bots` tab relies on host-supplied bot state.
- **Release status**: No `v0.1.0` git tag has been pushed and no GitHub Release has been published yet.
