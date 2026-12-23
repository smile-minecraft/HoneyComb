# Changelog

All notable changes to HoneyComb are documented in this file.

## [0.2.0] - 2026-12-24

### Added

- Live coding agent sessions let you run your installed ACP agents (including Claude Code, Codex, OpenCode, Pi, Antigravity, Amp, oh-my-pi, OpenClaw, WorkBee, and custom agents) directly inside your project folder.
- A two-step first-run wizard checks which agents are ready, installs missing npm ACP connectors into HoneyComb's data directory with one click, and drops you into a new conversation.
- You can rename and delete conversations from the Studio sidebar without modifying files in your project folder.
- System notifications and a Dock unread count alert you when an agent finishes, fails, or waits for an answer, and clicking a notification jumps straight to that conversation.
- Settings explain why saved keys can not be read, for example when the system keychain is locked, and take the key of a plan again in place. Key and token fields no longer show what you type.
- Keyboard navigation and screen reader support cover controls, lists, settings, notifications, and the setup wizard outside the Hex Map and Task Board canvases.
- Signed and notarized macOS Studio `.app` and `.dmg` builds bundle `honeycombd`, `hc`, `hivework`, and `workbee`, and check GitHub Releases for signed updates.
- Studio restarts its managed `honeycombd` service automatically if it stops unexpectedly and offers a restart button for user-started daemons.
- Conversations, deck panels, and overlays render interactive GenUI cards and degrade them into signed cards for Discord and Telegram adapters.
- Hex Map adds Status, Risk, Token Cost, and Critical Path lenses, while Studio adds a single-line suggestion strip with auto-follow and mute toggles.
- Settings separate Subscriptions and API Keys, look models up in the Models.dev catalog, support the OpenAI Responses API, and integrate with Magpie and CC Switch.
- Interface zoom (`Cmd+=`, `Cmd+-`, `Cmd+0`, 75% to 175%) scales the whole window - panes, buttons, icons, text, and web pages in the browser panel - as far as the window has room for. Custom UI/code/terminal font selectors and a WorkBee menu bar item are available in Studio.
- Model and thought level pickers below the composer query `agent.options`, add a search box when more than 8 choices exist, remember the last pick per agent/account, and apply changes on the next message via `session.configure`.
- Image attachments in the composer support clipboard paste, drag-and-drop, and file picking for PNG, JPEG, GIF, and WebP (up to 4 images, 3840 KiB each, 10 MB total; oversized PNG/JPEG screenshots auto-scale within 2576 px), with transcript thumbnails and full-size preview.
- In-app GitHub pull request workflows in the Pull Request deck panel let you create PRs (file selection, commit, branch, push, `gh pr create`, with step-level resume), inspect checks/comments/diffs, submit reviews (`Comment`, `Approve`, `Request changes`), and merge after confirming the method and head-commit SHA, using `git` and `gh` without shell interpolation. The panel refreshes in the background when you return to it after 30 seconds, and says plainly when `gh` is missing or not signed in, or when the project has no GitHub remote.
- Multiple isolated agent accounts can be added, renamed, signed into inside a Studio terminal, and removed under Settings (`Agents & ACP`) for Claude Code (`CLAUDE_CONFIG_DIR`), Codex (`CODEX_HOME`), and Pi (`PI_CODING_AGENT_DIR`), and picked per new conversation.
- Browser deck panel opens `http` and `https` web pages in an isolated untrusted system web view (`Back`, `Forward`, `Reload`/`Stop`, `Open in system browser`, `Clear data`, width presets of 390 px and 768 px that scale a page down when the panel is narrower), keeping local Markdown/HTML preview for project files under a `Docs` menu, with the project's own images, and falling back to local preview when no system web view is available.
- Syntax highlighting adds Blood (`.blood`) and 40 additional languages and config formats in Studio, paired with read-only toolchain rules in WorkBee (including `blood check`, `blood test`, `blood fmt --check`).
- `hivework verify-contracts` scans a worktree to suggest `.hivework/verify-contracts.json` entries (supporting per-subproject `dir` and Blood), alongside per-language bypass directive scanning.
- Opt-in `--local-ipc` flag on `workbee run`, `workbee acp`, and `workbee mcp` enables loopback TCP/UDP, writable-directory Unix sockets, and PTYs inside the macOS Seatbelt sandbox for local tests (rejected on Linux, unavailable on Windows).
- Per-conversation working copies (`Own working copy` toggle above the composer) create dedicated Git worktrees under `<data-dir>/worktrees/sessions/<sessionID>`, switch right-hand deck panels per conversation, and prompt before deleting working copies with uncommitted, untracked, or unpushed work.
- WorkBee `publishPr` guardrails and `syncBase` (`merge`, `finish`, `abort`) validate scope, protected branches, English non-placeholder commit/PR text without AI attribution or internal IDs, Conventional Commits when used on the base branch, and artifact/size/binary/nested-repo limits before committing, pushing, or syncing the base branch.
- Agent-to-agent dispatch lets an agent delegate tasks through `honeycombd`'s built-in MCP server (`list_agents`, `start_task`, `get_task`, `send_message`, `stop_task`), nests dispatched sessions under the parent conversation in the sidebar, enforces concurrency caps (4 per conversation, 8 overall) and single-hop delegation, leaves agents without dynamic MCP unaffected, and includes a toggle under Settings (`Agents & ACP`).
- Opt-in WorkBee careful mode (`--careful` flag on `workbee run`, `workbee acp`, and `workbee mcp`, or the `careful_mode` session option; off by default) requires a risk list before file edits, verifies fail-then-pass test evidence from actual runner output, and runs an independent read-only review before `publishPr` (refusing binary/unreadable changes and oversized diffs).
- Windows runtime support covers `honeycombd` socket handling, ConPTY terminals, data locks, and live Studio automated tests.
- The mobile companion source preview supports one-time code pairing, an Agent tab to follow live conversations, replying to agent questions, stopping active turns, and reconnecting to the same computer after a restart or a lost connection. The pairing sheet keeps its buttons above the on-screen keyboard.

### Changed

- Studio starts with a clean empty workspace on normal launch (reserving sample data for `-demo`), and quitting Studio stops the `honeycombd` process it started.
- Permission questions follow each coding agent's own permission settings and show line diffs or raw payloads directly inside the conversation.
- The built-in ACP catalog uses updated adapter commands (`claude-agent-acp`, `codex-acp`, `amp-acp`, `pi-acp`, `agy acp`, `kiro-cli acp`, `gemini --acp`, `qwen --acp`, and Kimi Code) while keeping older command names working.
- Task worktrees, ACP isolation temp folders, spill logs, and WorkBee sandbox toolchain caches (`<data-dir>/cache/toolchains/<project>`, 7-day TTL, 4 GiB cap, keeping `GOMODCACHE` and `CARGO_HOME` in place) live under the active data directory instead of inside project worktrees or scattered across system temp paths.
- `honeycombd` writes rotated owner-only logs to `logs/honeycombd.log` without prompts or credentials, and caps its event history while notifying clients when events are truncated.
- `honeycombd` prefers a sibling `workbee` binary when present, surfaces stderr excerpts and failed turn causes when an agent exits unexpectedly, and drains running supervisor/launcher work before closing the HiveWork store on shutdown.

### Fixed

- The environment variables of a custom agent reach the agent.
- Running a second `honeycombd` against an active socket or data directory is refused cleanly instead of hijacking the running daemon's socket.
- Failed message sends return the draft to the composer, agent rows no longer shift while a connector installs, and child processes exit when an agent session closes.
- Notification read states persist across daemon restarts, and stale usage responses no longer overwrite the active conversation.
- Fixed kanban board horizontal scrolling and daily cleanup of expired spill logs.
- Starting on a data directory that links to a missing place, such as a drive that is not connected, says which link is broken. `honeycombd version` prints the version, and other extra arguments are refused instead of starting the service.
- A terminal tells its shell the size of the panel when the panel is resized while the shell starts or several times in a row, so full-screen programs draw at the right width.
- Screen readers read switches in Settings, the pull request form, and the composer as switches with their on or off state, and read account names, agent names, and terminal status text instead of generic labels.
- A background service that is busy for a moment no longer looks lost to Studio.
- Code, diffs, and the terminal keep their columns when the chosen font is not installed, by falling back to the system's monospaced font, and Settings says so. Chinese, Japanese, Korean, and emoji characters fill their two cells in the terminal. A colour that starts exactly at the right edge no longer makes the next character replace the last one on the line.
- The model, plan, and credential selected in Settings are the ones WorkBee runs with.
- Upgraded Go and workspace dependencies to resolve reported vulnerabilities and added `govulncheck` scanning to CI.
- Closing the HiveWork database waits for active read and write connections to finish and close before returning, so the database file does not stay open on shutdown.

### Security

- Provider API keys, OAuth tokens, and bot credentials are encrypted with AES-256-GCM in `credentials.enc`, with the key in the OS keychain. Credentials in an older `settings.json` move there on the first start, and WorkBee does not pass them on to the commands it runs.
- Only the owner can open the data directory and connect to the local socket. The directory of an earlier version is tightened on the next start.
- The browser panel isolates web pages in an untrusted `honeycomb-studio-browser` session with no Go bridge, no app content access, top-level navigation limited to `http`, `https`, and `about:blank` (`window.open` kept inside the panel), all page permissions denied, all downloads blocked, and `Clear data` scoped strictly to that session; logs also drop cookies, passwords in URLs, and passphrases.
- Added agent accounts keep `0700` settings folders under `<data-dir>/accounts/<id>`, strip host credential environment variables that would override them, and never read, store, or log account credentials.
- WorkBee `--local-ipc` warns that macOS Seatbelt's `localhost` rule matches all local interface addresses and cannot exclude peers reaching a `0.0.0.0` listener, so it remains off by default for local test use only.
- Paired mobile devices are restricted to reading sessions, answering agent questions, and stopping turns, with hashed tokens persisted on disk, pairing lockouts after repeated wrong codes, and no PTY access.

### Removed

- Removed the in-app approval gate from Studio and the Approvals screen from the mobile companion so agents use their own permission settings and ask questions directly when needed.
- Removed unconfirmed community entries (Aider, Roo Code, Zed, and iFlow) from the built-in ACP agent catalog.

## [0.1.0] - 2026-12-19

Initial release of HoneyComb (`v0.1.0`).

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
  - Unified daemon (`honeycombd`) wiring HiveWork and WorkBee in-process with a local Unix domain socket JSON-RPC server and optional authenticated loopback TCP listener (`--addr`).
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
