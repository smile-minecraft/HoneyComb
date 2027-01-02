# Changelog

All notable changes to HoneyComb are documented in this file.

## [Unreleased]

User-visible changes on `main` after `0.3.1`.

### Changed

- The README now documents desktop prerequisites for macOS, Windows, and Linux, including Windows WebView2 and Ubuntu 24.04+ with GTK 4.14 and WebKitGTK 6.0, and walks through starting Studio, opening a project, and running a first coding session.

### Fixed

- When the data directory makes the default daemon socket path too long, Studio, `honeycombd`, and `hc` now explain the platform limit and how to set a shorter `HONEYCOMB_SOCKET` without moving the data directory.
- WorkBee sessions can start with HoneyComb's MCP tools and resume after a failed run using the current connection to those tools.

## [0.3.1] - 2027-01-01

### Added

- Settings typography and font picker: Studio groups interface, code/diff, and terminal typography into cards with searchable installed-font menus, numeric size steppers, and live interface, syntax-highlighted diff, and terminal previews. Studio bundles Latin-subset variable Inter and Fira Code as default interface and monospace fonts and lifts metadata text size; on Apple platforms, Mobile Companion defaults its interface font to SF Pro Text (followed by PingFang TC); agent selectors filter to available installed agents.
- Studio conversation scrollbar and keyboard navigation: the conversation view adds a visible scrollbar and `PageUp`, `PageDown`, `Home`, and `End` keyboard scrolling.
- Dedicated new-session page: starting a conversation in Studio or the Mobile Companion opens a clean setup page instead of an overlay sheet, with desktop project selection, mobile agent logos, and model and reasoning-effort pickers wired through `agent.options` and `session.create`.
- Task Board detail card: clicking a task on the Studio Task Board opens its details in a centered popup card and renders acceptance criteria cleanly as plain task content.
- Opt-in connector installs and ACP negotiation: npm ACP connector installation is now opt-in (`optIn: true`) and installs into `<data-dir>/tools/<agent-id>/<version>/` with `--ignore-scripts` kept on by default (unless every package is allowlisted with a pinned SHA-256), executable path overrides, SHA-256 verification, and pruning of old versions. ACP negotiates `v2 preview` against `v1` with fallback, enforces environment-override gates (refusing loader/interpreter overrides such as `DYLD_*` and `LD_PRELOAD`), honors terminal auth specs, exposes negotiated protocol ranges and redacted environment overrides, reports Codex rate limits as a quota source, and adds isolated account support for Qwen Code, Kimi Code, and Cline.
- Native agent driver foundation: added `honeycomb/internal/nativedriver` for speaking directly to Claude Code over stream-json and Codex over app-server (with reconnect, npm shim resolution, and full process-group cleanup). Sessions continue to run over ACP for now.
- Per-user daemon service and caller scopes: `honeycombd service install|uninstall|status` manages a launchd LaunchAgent on macOS and a systemd user unit on Linux; `-pairing-address` supplies a pairing hint (`pairing.hint`, `hc pair`) without changing the loopback listener; the gateway resolves per-request caller scopes (`local-studio`, `local-cli`, `local-lead-agent`, `paired-mobile`) and reports active clients via `clients.list`.
- Unified storage governor and orchestration: one `storagegov.Governor` owns data-directory usage, quotas, protected paths, and scheduled cleanup for worktrees, shared toolchain caches, capability spill files, rotated logs, and idle connectors (`hc storage status|gc`). Pull request watching shares state with the merge train (`hc pr watch`, explicit opt-in, budgets, TTL, no duplicate watching), dispatch progress and structured completion reports record server-issued HiveWork evidence (`hc checkpoint`, `honeycomb_checkpoint`), and protocol schemas cover orchestration state machines, decision gates, and provider runtimes.
- Data layer maintenance and session store: `honeycomb.db` adds 30-day `event_log` retention, PASSIVE WAL checkpoints, incremental vacuum, and Zstandard-compressed evidence spill files. Sessions move from a rewritten `sessions.json` to an SQLite FTS5 index (`sessions.db`) plus append-only per-session `.jsonl` transcripts with one-time migration (`sessions.json.bak`) and truncated-tail repair.
- Unified config and plugin hot reload: added a revisioned `config.*` control plane with `fsnotify` watching (and polling fallback), generation-based plugin reloads with approval for binding changes, `ade_*` guard rails, and an emergency appearance reset shortcut in Studio.
- Studio idle efficiency and diagnostics: hidden or minimized Studio windows paint zero frames per second, idle Browser web views release after 90 seconds and reopen on demand, and dev/e2e builds expose read-only Hex Map and Task Board `CanvasNodes` over a user-only automation socket.
- On-demand profiling, friction telemetry, and harness auditing: `honeycombd -debug-profile` exposes runtime pprof profiles over a user-only Unix socket read via `hc debug profile`; `hivework/internal/telemetry` records bounded numeric/enum-only friction telemetry with 7-day retention; `hivework/pkg/eval` provides a read-only held-out benchmark auditor (`workbee/testdata/harness-bench/v1`).
- Incremental dev loop: added `scripts/dev-verify.sh` for dependency-closure package testing, `scripts/dev-watch.sh` for isolated rebuilds, parallel stages plus `script-tests` and `host-smoke` in `scripts/verify.sh`, and heavy preset gating in WorkBee.
- Extracted `apps/desktop/internal/studioparts` as a leaf package for font stack, composer image preparation, and color helpers.

### Changed

- Studio and Companion action icons and browser toolbar: restored crisp monochrome outline controls with theme-aware strokes across Studio and Mobile Companion, a white circular rim on the browser badge, and original reload and external-link outlines on the transparent toolbar; removed the extra circular container around the composer attach icon.
- Studio settings and navigation: redesigned settings with searchable sections, an illustrated Appearance gallery, an account drawer, and settings drawers for bot, MCP, and skill forms.
- Studio portraits and affordances: unified agent portraits on the companion headshot across transcripts, plan cards, and task boards; clarified usage drawer handles, Intellect switches, and disabled Deck button tooltips.
- ACP connector catalog: updated official install commands for Antigravity, OpenClaw, and Kimi Code, login hints for OpenCode and Kimi Code, Cline isolation flags, and oh-my-pi config directories across all four language packs.
- Resource management: wired toolcache pruning into the resource walk, added optimistic expected-version checks to resource budget writes, and expanded default client timeouts to cover full-swarm dispatches.
- macOS app naming: the desktop bundle now builds as `HoneyComb.app` with a matching window title, app menu, and status bar item, and `scripts/package-studio.sh` publishes `HoneyComb_<version>_darwin_<arch>.dmg` plus the `honeycomb-<version>-darwin-<arch>.tar.gz` update archive. The bundle identifier stays `tw.smile-lab.honeycomb.studio`, and the `honeycomb-studio` CLI keeps its binary name and `-version` output.

### Fixed

- Agent sessions: pending stream events are now drained before publishing a permission prompt so output always appears before the question.
- Release archives: `honeycomb-companion` reported `dev` in every published archive, because the GoReleaser build for it injected no version. It now carries `-X main.Version={{ .Version }}`, the snapshot smoke runs all eight host binaries (the companion was missing from that list), and both smokes fail when the companion reports anything but the version it was built with.
- Studio DMG release job: the job imported a signing certificate and notary credentials into a temporary keychain and left it behind. It now deletes the keychain and restores the login keychain search list in a final `if: always()` step, as the Companion job already did, and passes `--repo "$GITHUB_REPOSITORY"` to `gh release download` and `gh release upload`.
- Test suites ran under the default 10 minute timeout on every release, so the slowest packages (`honeycombd`, `studio`, `worktree`) aborted the run instead of reporting a failure. `scripts/test.sh`, the CI test jobs, and `scripts/verify.sh` now pass `-timeout 30m`.
- Standalone builds: `honeycomb/go.mod` was missing indirect requirements for `modernc.org/sqlite`, and `apps/desktop/go.mod` did not require `honeycomb`. All six modules now build, vet, and test outside the workspace via `scripts/verify.sh isolation`.
- CLI and bots: `hc` now parses flags after positional arguments (such as trailing `--json`), `hc bot escalate` forwards `--project`, bot system prompts are preserved verbatim, `hc pr train enqueue --scope-path` forwards scope paths, bot option selections and open escalations are bounded, failed bot retunes roll back cleanly, and deleted sessions drop stale usage readings.
- Gateway, capabilities, and secrets: rejected caller scopes fail before every handler and client registry entry; MCP argument and URL credentials migrate from `capabilities.json` into the encrypted secret store and stay masked in client views; `--secret-env` keys stay encrypted; skill placement validates symlinks, journals, and receipts; and MCP HTTP clients enforce timeouts, header bounds, and `Host` checks.
- Dispatch and merge train: `start_task` retains `scope_paths` for later wave checks, read-only tasks consume no pool slot, batches wider than the per-session pool quota are refused, `waiting_for_user` stays unsettled in `get_task` and `wait_tasks`, base branches re-check before push without burning retries on a moved base, and `rebaseTimeoutSeconds` applies per rebase.
- WorkBee sandbox, steering, and worktrees: macOS Seatbelt read scope is tightened to the worktree, spill directory, toolcache, and host toolchains while denying sensitive home credential paths (SSH, cloud, registry, Cargo, Maven, Gradle, Git, agent config, keychains); `go -exec` and `go -toolexec` are refused; unenforceable memory limits fail closed on macOS; in-flight steer responses from WorkBee are now recognized as accepted steers so the active turn continues instead of falling back to interrupting the run; recycled worktrees drop ignored credentials while keeping ignored caches; existing branches resume at their tip; and ACP loaded sessions stream history and mark still-running sessions cancelled cleanly on shutdown.
- HiveWork engine and migration: verification distinguishes missing contracts from uncovered paths, handles empty diffs without deadlocking, binds review approvals to worktree fingerprints (`REVIEW_STALE`), validates full commit SHAs and unsatisfied dependencies, keeps plans unclaimable, restores legacy knowledge bodies and SHA-256-verified version snapshots, and normalizes nullable telemetry columns.
- Studio and PTY: the setup wizard now passes `optIn: true` when installing connectors; fixed deck panel opening beside the task board, deck tab context-menu closing, empty diff indicators, Hex Map popover hitboxes, `.git` filtering in the file tree, command palette scroll persistence, bot editor model loading, remaining untranslated strings across all four language packs, and PTY exit-code delivery when closing concurrently.
- Windows and test stability: `debugprof` accepts Windows drive-letter socket paths, POSIX-only service/permission tests skip cleanly on Windows, and flaky watcher, probe deadline, worktree reclaim, session index, and timing-sensitive Studio/daemon tests use bounded waits and file-lock retries.

### Documentation

- Rewrote `README.md` and `README.zh-TW.md` to be concise and user-focused, added `README.zh-CN.md` and `README.ja.md` to match Studio's four language packs, enabled iOS Companion TestFlight documentation across all four READMEs and `.goreleaser.yaml`, and updated `llms.txt`.
- Added `docs/orchestration.md` and `workbee/README.md`, and updated `docs/cli.md`, `docs/resource-architecture.md`, and `CONTRIBUTING.md` to document `scripts/verify.sh isolation`, `honeycombd mcp-cap`, `steer_task`, per-user services, caller scopes, storage governance, config hot reload, and the manual `workflow_dispatch` TestFlight trigger.

## [0.3.0] - 2026-12-30

### Added

- Language packs: English, Traditional Chinese (`zh-TW`), Simplified Chinese (`zh-CN`), and Japanese (`ja`) display languages ship as declarative JSON language plugins under `apps/desktop/internal/i18n/plugins/<locale>/`, Settings lists every active pack, and a key missing from a pack falls back to English. An external pack needs only a `manifest.json` and a `messages.json` in `<data-dir>/locales` (or a plugin that declares `contributes.locales`), and Settings has a `Reload language packs` action.
- Usage page and meters: a centered Usage dialog lists each provider's quota windows (session, weekly, monthly) under the provider's logo, and the bottom-left dock keeps the context meter with its prune and compact markers, one meter per provider quota bucket, tool shortcuts, and Git controls (`Cmd/Ctrl+J` expands the drawer).
- Native local bots: create a bot from Studio Settings (`Bots`) or with `hc bot create`, give it its own isolated workspace and agent session, chat with it in Studio and on the phone, and answer with `hc bot decide` the escalations it raises. A bot reaches the ledger only through the read-only L1 observation tools; anything beyond that waits on an escalation a person answers.
- Studio native local bot experience: the sidebar lists this computer's custom bots and opens a bot editor dialog for creating or editing a bot's name, description, system prompt, domain label, bound agent, account, model, and enabled state, with a second confirmation before permanently deleting a bot and its workspace; Command Palette entries open the bots, bot creation, and the Bots settings page, and all bot UI phrases ship in the English, Traditional Chinese, Simplified Chinese, and Japanese language packs.
- Custom user avatar: Appearance settings in Studio let you pick an avatar image, automatically orient, crop, and scale it, show it in conversations, and reset it to the default.
- Multi-type file attachments in Studio and the daemon: besides images, the composer and transcript accept UTF-8 text files and PDF, Office, and archive documents up to 8 files per message, 10 MiB per file, and 20 MiB in total, with drag-and-drop and composer previews; attachment handling stays local to the daemon.
- In-flight steer and PR merge train controls: Studio and the Mobile Companion let you steer a running agent session without ending its turn, and Studio adds a right-hand panel for the pull request merge train.
- Studio resource settings: Settings exposes the machine resource budget and live resource telemetry alongside the `hc resource` commands.
- Merge train: `hc pr train status|enqueue|cancel` and `hc pr train policy get|set` queue pull requests from several agents onto one base branch, land them in order with a stored batch and merge policy, and expose the queue to a lead session through built-in merge train tools.
- Session steering: `session/steer` (and `hc session steer <session-id> <text>`) sends a message into a running session without ending its turn, in `queued`, `in_flight`, or `interrupt_and_resume` mode, and checkpoints each step so a failed run can resume from its last good transcript.
- Resource governance: `hc resource status` reports live agent processes, embedded WorkBee sessions, pooled MCP servers, the heavy exec gate, and memory telemetry; `hc resource budget get|set|reset` reads and changes the resource budget (upstream MCP idle sleep, tool result byte cap, idle timeouts per session kind, heavy exec slots, toolchain jobs per agent, free memory floor, clean worktree TTL, shared toolchain cache, HTTP virtual MCP, in-process WorkBee).
- Remote gateway controls in Studio Settings (`Mobile Companion`) for the daemon's authenticated loopback listener and device pairing, alongside `hc pair` and `hc revoke`.
- Mobile companion: a project workspace with read-only project files and a terminal in a registered project, a slide-out drawer on phones and a tablet layout, theme sync from the daemon, GenUI diff, code, markdown, tab, and split nodes, decision cards answered in the device's own name, and notification acknowledgement that clears the phone's unread badge.
- Companion web bundle: `bash scripts/build-companion-web.sh` compiles the companion to WebAssembly and `honeycombd` serves that static site on its authenticated gateway origin (`-web-dir <dir>`, or `<data-dir>/web` when the folder holds an `index.html`).
- Companion iOS packaging: `bash scripts/package-companion-ios.sh --version <version>` builds a Simulator `.app` or a signed device `.ipa`, verifies the bundle, icon, embedded profile, and signature, and with `--upload` sends the verified `.ipa` to App Store Connect (TestFlight), together with the companion app icon and App Store metadata.
- Prompt policy: a deterministic English Prelude, a response language (`auto`, `en`, `zh-TW`, `zh-CN`, `ja`, or a custom language), custom rules, and a live preview through `hc prompt show|set|preview`.
- Swarm concurrency quota: two independent dispatch pools (`workbee` workers and heavy peer agents) with per-session and overall limits, adjustable live through `hc dispatch quota show|set`.
- Capability governance: a unified MCP and skill store, `hc mcp`, `hc skill`, and `hc capability` commands, and separate MCP and Skills pages in Settings with import wizards for foreign MCP and skill locations.
- Virtual MCP over a loopback-only HTTP listener, and an optional shared agent toolchain cache with a build job throttle.

### Changed

- Studio Settings moved to a centered two-column layout with a dedicated `Bots` page and separate `MCP` and `Skills` pages.
- Studio and the companion share one visual language: Jelly surfaces, pill controls, rounded typography, a full-color Jelly vector icon set, official ACP registry provider logos in place of hand-drawn SVGs, and bot mascot avatars.
- Sidebar and deck panes are draggable and remember their width; per-conversation `Auto-approve` answers permission prompts automatically; unsent drafts are kept per conversation; messages can be edited and retried; transcripts can be selected and code blocks copied; a jump-to-bottom button, a deck file tree context menu, and a unified image lightbox were added.
- The Hex Map projects live sessions and work items onto the graph, and the non-default lenses were removed.
- WorkBee shares its sandbox toolchain cache across linked Git worktrees.
- Studio's work group activity log groups long turns under a T3 Code style summary header with indented, bounded step rows, maps step kinds to stable icons and status tones, and cleans worktree paths and MCP tool names; the working banner is replaced by a compact Discord-style typing bar with a subtle stop control under the composer.
- Release assets and CI: `.goreleaser.yaml` builds eight binaries (adding `honeycomb-companion`) into 24 `.tar.gz` archives across `darwin/arm64`, `linux/amd64`, and `windows/amd64`; CI adds `script-tests` (companion packaging script and the pure-Go suite) and `wasm` (js/wasm build of the companion and the client SDK) jobs, and `host-smoke` exercises all eight release binaries; the release workflow builds, signs, and uploads the Companion `.ipa` to TestFlight on every `v*` tag and on a manual dispatch run.

### Fixed

- Gateway: requests carrying a foreign `Origin` are refused, JSON-RPC routes require a JSON content type, wrong pairing codes are throttled per network source and across all sources, the served web bundle answers with a Content-Security-Policy, `Cache-Control: no-store`, and `X-Content-Type-Options: nosniff`, and `/pty/{id}` WebSocket streams are bound to the device that owns the terminal.
- Steering instructions that were accepted are no longer dropped when a run ends, and in-flight steering and attachments are guarded while a turn stops.
- Merged pull requests: in-flight merge train items are counted, overflowing `float64` pull request numbers are rejected, stored merge train policy fields survive a zero or empty flag, and built-in policy denials are audited.
- Bots: deleting a bot closes its pending escalations, escalation notes and lists are validated, and bot metadata localises without re-subscribing the Bots page on every change.
- Missing project paths are no longer leaked to a client, and PTY reads no longer stall on window title bursts.
- A worktree is no longer leaked when a pool release fails, and a timed-out HiveWork verification reaps its child process group and reports the timeout.
- `honeycombd`: the MCP HTTP listener closes when `Close` races `Serve`, in-memory ACP sessions are bounded with LRU eviction, the daemon log rotate fallback is hardened, and slow secret store calls are tracked.
- Studio: zoom shortcuts work again and stage keys no longer fire inside text inputs, browser history buttons are gated, the device mirror no longer reports a false success, and collapsing the stage header clears the native window controls.
- Companion: an unsupported `theme.get` on an older broker is ignored, PTY `OnExit` handlers install eagerly with a liveness recheck, and duplicate bot sends are prevented.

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
