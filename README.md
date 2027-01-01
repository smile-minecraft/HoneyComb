English | [繁體中文](./README.zh-TW.md)

# HoneyComb

HoneyComb is a desktop coding workspace built in pure Go (`HoneyComb Studio`) backed by a local background service (`honeycombd`). It runs the coding agents you already have installed on your computer, using the Agent Client Protocol (ACP), alongside a task board, a hexagonal task map, a file viewer, diffs, a terminal, and GitHub pull requests.

Studio is a native desktop program rendered by MyGo without cgo. Your agents keep their own accounts, subscriptions, and permission settings. HoneyComb does not add an approval layer of its own: whether an agent asks before editing files or running commands depends on that agent's configuration, and Studio displays permission prompts and notifies you when an agent asks a question. When you open a web page in the Browser panel, Studio uses the operating system's web view (`WKWebView` on macOS, `WebView2` on Windows, `WebKitGTK` on Linux) in an isolated untrusted session.

HoneyComb is built for developers who use CLI coding agents such as Claude Code, Codex, OpenCode, Pi, or Gemini CLI and want one local window to run conversations, inspect file changes, use a terminal, and track project tasks.

## What HoneyComb Is Not

- Not a model provider: HoneyComb ships no model and no account. Every agent runs on the account, subscription, and endpoint you signed in to in its own CLI.
- Not a replacement for Git: HoneyComb drives your local `git` and `gh`. Commits, branches, and pull requests stay in your repository and on your forge.
- No approval layer of its own: the configuration of each agent decides what it may do and when it asks. Studio shows the permission prompts an agent raises and notifies you when it asks a question; it does not add a second permission system beside the agent's own.
- A working copy is not a sandbox: a session worktree is a Git worktree running as your user with access to your disk, and an agent following its own permission mode can still read and write outside it. Treat a working copy as a collaborative copy of the work and an isolated view of the files, not as a security boundary. (The macOS Seatbelt sandbox belongs to WorkBee and to `--local-ipc`; see [Data and Privacy](#data-and-privacy).)

![HoneyComb Studio conversation view with inline diff, file tree, and code preview](./docs/images/studio-conversation.png)

## Install

The latest version is `0.3.1`, released on 2026-12-31. Get it from [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases).

### macOS (Apple Silicon)

1. Download the macOS disk image (`.dmg`) from Releases.
2. Open the disk image and drag `HoneyComb Studio.app` to `Applications`.
3. The app bundles `honeycombd`, `hc`, `hivework`, and `workbee`, so you do not need to install separate backend binaries.

The disk image is signed and notarized by Apple. If you use `0.1.0`, download `0.3.1` by hand once: `0.1.0` cannot update itself. Later versions install from within the app.

### Windows and Linux

1. Download the release archives (`honeycombd`, `hc`, `hivework`, `workbee`, `honeycomb-desktop`, `honeycomb-studio`, `honeycomb-mobile`, and `honeycomb-companion`) for `windows/amd64` or `linux/amd64` from Releases, or build from source.
2. Place `honeycombd` next to `honeycomb-studio` or on your `PATH` (or set `HONEYCOMBD_BIN`).
3. There are no Windows or Linux installer packages yet; see [Known Limitations](#known-limitations) before relying on the GUI outside macOS.

### Coding Agents

Install and sign in to at least one supported coding agent CLI in your terminal before starting a session, or let the setup wizard guide you on first launch. If you plan to use an agent that connects through an npm ACP adapter (such as Claude Code, Codex, or Pi), install Node.js so `npm` is available.

## First Run

When you open HoneyComb Studio, it starts `honeycombd` automatically and opens a two-step setup wizard:

1. Agents: Shows which coding agents are installed and ready, and what is missing. If an installed agent needs an ACP connector (`Claude Code`, `Codex`, or `Pi`), the setup button asks `honeycombd` to install it. Installing a connector is opt-in: `acp.install` refuses a call that does not send `optIn: true`, so nothing is downloaded until you ask for it, and the install needs Node.js because it runs your local `npm`. A connector lands in `<data-dir>/tools/<agent-id>/<version>/`; the install keeps `--ignore-scripts` (a package that needs its install script has to be allowlisted together with a pinned SHA-256), verifies the pinned SHA-256 of the installed executable when one is known and throws the folder away when it does not match, accepts an explicit executable path instead of a download, and removes the previous version folder once the new one is recorded in `current.json`.
2. Project: Choose a project folder (no Git repository is required) or continue with an existing project. Studio then opens a new conversation in that folder with the cursor ready in the message box.

By default, a conversation runs its agent directly inside the project folder you selected. To preview the interface without starting a background service or creating data, launch the binary with `-demo`.

- Per-conversation working copies: Turn on `Own working copy` above the composer for a new conversation to give it an isolated Git worktree and branch under `<data-dir>/worktrees/sessions/<sessionID>`.
- Repository requirement: The project folder must be a non-bare Git repository with at least one commit; otherwise the switch stays off and explains why.
- Workspace panels per conversation: Switching conversations switches the right-hand deck panels (Files, Editor, Diff, Terminal, Pull Request) between each conversation's working copy and the project folder.
- Safe cleanup on delete: Deleting a conversation whose working copy has uncommitted, untracked, or unpushed changes prompts whether to keep or delete the working copy and branch.

## What You Can Do

### Supported Coding Agents

`honeycombd` includes a built-in ACP catalog (`honeycomb/internal/acp/registry.go`):

- Core catalog: Claude Code (`claude-agent-acp`), Codex (`codex-acp`), OpenCode (`opencode acp`), Pi (`pi-acp`), Antigravity (`agy acp`), Amp (`amp-acp`), oh-my-pi (`omp acp`), OpenClaw (`openclaw acp`), and WorkBee (`workbee acp`).
- Community catalog: Cline, Cursor Agent, Gemini CLI, Goose, Kimi Code, Kiro, and Qwen Code.
- Custom agents: Register any executable that speaks ACP on stdio.
- How a session starts: `honeycombd` starts every agent over ACP (`honeycomb/internal/acp`). A catalog entry, and a connector, may declare the ACP protocol version range it speaks (minimum, maximum, and preferred), and the host negotiates against that range instead of assuming the version it ships with. An environment override an entry declares passes a gate first: names that change how a loader or interpreter starts a process (`LD_PRELOAD`, `PATH`, `NODE_OPTIONS`, `PYTHONPATH`, `GIT_SSH_COMMAND`, and others) are refused outright, and a sensitive value needs an explicit confirmation. When an agent announces a terminal auth method, the client can run the command it names in a terminal to sign in.
- Native driver package: `honeycomb/internal/nativedriver` speaks to Claude Code over its stream-json mode and to Codex over the codex app-server protocol, and carries the provider runtime types of both (including a quota probe that turns the Codex rate limit snapshot into quota buckets). It is a package with its own tests and is not yet on the session path: `honeycombd` still starts every conversation over ACP, and nothing outside the package imports it.

### Three Stage Views

Switch between three main views in the center stage:

- Conversation: Stream agent messages, tool calls, inline diffs, and interactive cards, and answer agent permission prompts when they appear.
  - Model and thought level: Pick the agent's model and thought level from menus below the composer (with search when more than 8 choices exist). Your last pick is remembered per agent and account for the next conversation, and changes in an active conversation take effect on the next message.
  - Agent accounts: For agents whose CLI isolates settings via a documented environment variable (`Claude Code` via `CLAUDE_CONFIG_DIR`, `Codex` via `CODEX_HOME`, `Pi` via `PI_CODING_AGENT_DIR`), manage additional accounts in Settings under `Agents & ACP` (add, rename, sign in inside an isolated Studio terminal, or remove with optional settings-folder cleanup) and pick which account a new conversation uses below the composer.
  - Images: Attach PNG, JPEG, GIF, or WebP images by pasting from the clipboard, dragging and dropping onto the composer, or using the attach button (up to 8 attachments per message, 3840 KiB per image, 10 MiB for any other single file, and 20 MiB in total; oversized PNG/JPEG screenshots are automatically scaled to fit within 2576 px on the longest side). Sent images appear as thumbnails in the transcript and open at full size (`Esc` to close).
  - Lead prompt injection and built-in skills:
    - Each new agent session receives a concise English Prelude (`<honeycomb_context>`) before its first user message without writing it into the conversation transcript; resumed sessions that load existing history skip re-injection.
    - Top-level sessions run as `lead` (receiving swarm capacity, collaboration rules, and a token-bounded skill index), while dispatched child sessions receive concise `worker` scope boundaries. Code, shell commands, paths, identifiers, commit messages, and PR text stay in English, while explanation language follows `Response language` (`auto`, `en`, `zh-TW`, `zh-CN`, `ja`, or a custom language up to 64 characters) plus optional custom rules up to 8 KiB.
    - Out of the box, dynamic-MCP agents receive `honeycomb-cap` (`honeycombd mcp-cap`) even before external MCP servers are added: `lead` sessions get `hivework_work_create` and `hivework_work_ready` (`disjointBatch`), and `honeycomb_skill_load` serves five plain-ASCII built-in skills (`genui-authoring`, `honeycomb-lead-protocol`, `honeycomb-swarm-decompose`, `honeycomb-wave-merge-review`, `honeycomb-bugfix-repro`; disk skills of the same name still take precedence). Built-in skills are also materialized read-only under `<data-dir>/state/builtin-skills` and projected into isolated agent accounts' `skills/` folders without touching host home directories.
    - Configure injection toggles, response language, custom instructions, and live Prelude preview in Settings under `Agents & ACP` or via `hc prompt` (`show`, `set`, `preview`); paired remote devices can read and preview these settings but cannot change them.
  - Agent-to-agent dispatch and swarm orchestration:
    - An agent can hand tasks to another agent through `honeycombd`'s built-in `honeycomb-dispatch` MCP server (`list_agents`, `start_task`, `start_swarm_batch`, `get_task`, `wait_tasks`, `send_message`, `stop_task`), with dispatched conversations listed under the parent conversation in the sidebar.
    - Concurrency is split into two independent pools: `workbee` workers default to 16 per conversation and 24 overall (hard ceiling 32), while heavy peer agents default to 4 per conversation and 8 overall (hard ceiling 16). Adjust both pools live in Settings under `Agents & ACP` or via `hc dispatch quota` (`show`, `set`).
    - `start_swarm_batch` launches up to 20 tasks in one wave (defaulting to `workbee` and isolated working copies) and rejects the entire batch before starting if any declared `scope_paths` collide within the batch or with active tasks in the same project; `wait_tasks` (`any` or `all` mode) wakes on session state changes instead of polling. Dispatched child sessions cannot dispatch further, and an agent can inspect or stop only tasks it started.
    - Turn dispatch on or off in Settings under `Agents & ACP` (`Let agents hand work to other agents`); agents without dynamic MCP support run normally without dispatch tools.
    - Live steer and error-breakpoint resume: a Lead can steer a running task with `steer_task` (or a user with `hc session steer`), delivering `in_flight` when the agent accepts `session/steer` or falling back to controlled `interrupt_and_resume` while preserving completed step checkpoints and the working copy. When a WorkBee run fails on a model error (`-32011`), sending a resume message to the same task (`send_message` / `dispatch.send`) makes WorkBee load its last checkpoint and continue in the same working copy instead of repeating the completed steps.
    - Cross-agent merge train: `hc pr train enqueue <pr>...` (or the `honeycomb_pr_train_enqueue` tool) puts pull requests from any Lead session into one queue per base branch. The train batches mutually disjoint pull requests behind the base branch, lands them in one push, rejects a conflicting or out-of-scope pull request on its own, and releases the clean task working copies whose pull requests merged.
- Hex Map: View project plans and tasks from HiveWork as a hexagonal graph with WorkBee worker indicators.
- Task Board: Track work items across status columns on a kanban board.

![HoneyComb Studio hexagonal task map showing task states and WorkBee workers](./docs/images/studio-hex-map.png)

![HoneyComb Studio kanban task board](./docs/images/studio-kanban.png)

### Right-Hand Workspace Deck

Open and collapse workspace panels on the right side of the window:

- Files: Project file tree with Git status markers and an inline preview pane.
- Editor and Diff: Read-only code viewer and split or unified Git diff viewer with syntax highlighting for MyGo's built-in languages plus Blood (`.blood`) and 40 additional languages and config formats (including Elixir, Erlang, Haskell, OCaml, F#, Clojure, Julia, PowerShell, LaTeX, Solidity, Nim, Crystal, Odin, Gleam, Elm, D, Fortran, Pascal, Ada, Assembly, GLSL/HLSL/WGSL/Metal, Prisma, Starlark, Just, Nushell, CUE, VHDL, and Astro).
- Browser: Open `http` and `https` web pages in an isolated system web view with back, forward, reload/stop, an address bar, `Open in system browser`, `Clear data`, and responsive width presets (`Mobile` at 390 px, `Tablet` at 768 px, and `Desktop` at the width of the panel; a page wider than the panel is scaled down to fit, and the scale shows beside the page title). The `Docs` menu opens local Markdown and HTML preview for project files, including PNG, JPEG, GIF, and WebP images that belong to the project; remote images are named and never fetched. On machines or headless windows without a system web view (such as missing `WebView2` on Windows or `WebKitGTK` on Linux), the panel shows a notice with `Open in system browser` and keeps the project Markdown/HTML preview.
- Terminal: Native pseudo-terminal shell (`ConPTY` on Windows) running in your project folder via `honeycombd`, with `Restart`, xterm-compatible VT rendering, 256/truecolor output, wide CJK and emoji cell alignment, platform IME composition, scrollback (`Shift+PageUp` / `Shift+PageDown` or scroll), and automatic fallback to the system monospace font when a chosen font is unavailable. (Requires a live daemon; unavailable in `-demo` mode.)
- Pull Request: Create, inspect, review, and merge GitHub pull requests using your local `git` and `gh` CLI (without shell interpolation): choose changed files, commit message, branch, base branch, title, description, and draft status to commit, push, and open a PR (resuming from the failed step on retry); read PR descriptions, checks, conversations, files, and diffs; submit `Comment`, `Approve`, or `Request changes`; and merge with a repository-allowed method (`Squash`, `Merge`, or `Rebase`) after confirming the merge method and the reviewed head commit SHA. The list and the open pull request refresh in the background when you return to the panel or the window and they are more than 30 seconds old.
- Other surfaces: Linked items, device panel, side chat, and declarative panels from trusted workspace plugins (`plugin.toml`).

### HiveWork and WorkBee

- HiveWork verification contracts and hygiene: Run `hivework verify-contracts [--root <dir>] [--json]` to scan a worktree and print suggested `.hivework/verify-contracts.json` entries (including per-subproject `dir` fields and Blood `blood check`, `blood test`, `blood lint` presets) without executing commands or writing files. HiveWork also scans per-language bypass directives (such as `@ts-ignore`, `eslint-disable`, and `//nolint`) before allowing a work item into review.
- WorkBee sandbox caches and toolchains: WorkBee stores sandbox toolchain caches (`Go`, `npm`/`pnpm`/`yarn`/`bun`, `pip`/`uv`/`ruff`/`mypy`/`pytest`, Cargo target, Gradle, and temp directories) under `<data-dir>/cache/toolchains/<project>` instead of inside your project checkout, pruning caches unused for 7 days or exceeding a 4 GiB total cap (while keeping `GOMODCACHE` and `CARGO_HOME` in their existing locations). Read-only WorkBee sessions allow Blood (`blood check`, `blood test`, `blood fmt --check`) and read-only check/test verbs across 30+ toolchains while blocking install, publish, clear, and in-place format commands.
- WorkBee `--local-ipc`: Off by default; available on macOS Seatbelt sandboxes (`workbee run`, `workbee acp`, `workbee mcp`) to allow loopback TCP/UDP, Unix sockets inside writable directories, and PTYs for local tests while keeping outbound network blocked. See [Data and Privacy](#data-and-privacy) for the macOS Seatbelt boundary.
- WorkBee publish gate (`publishPr` and `syncBase`):
  - Before staging, committing, pushing, or opening or updating a PR, `publishPr` checks protected branches (refusing `main`, `master`, the remote default branch, or the PR base branch), declared `scopePaths`, forbidden and secret paths (`.env`, `.db`/`.sqlite`, `.log`, `.pem`/`.key`, and internal tool folders), English non-placeholder commit and PR text without AI attribution or internal IDs, and Conventional Commits when most recent commits on the base branch use them.
  - New files are checked against cache and editor artifact rules, nested Git repositories, executable binaries, a 1 MiB per-file limit, and a 300-file count limit, with `preview: true` dry-run and explicit `allowFiles` waivers (never waiving forbidden or out-of-scope paths).
  - `syncBase` (`merge`, `finish`, `abort`) fetches and merges the remote base branch into the worker branch and refuses conflicts outside `scopePaths`.
- WorkBee careful mode:
  - Off by default; enable it with `--careful` (`workbee run`, `workbee acp`, `workbee mcp`) or per conversation via the `careful_mode` (`off`/`on`) option (`Careful mode` below the composer in Studio).
  - The worker must submit a risk list (`submitRiskList`, up to 50 risks) before editing files or running non-read-only commands, and each test-backed risk counts only after the harness sees that exact command fail and then pass without test-file edits in between (passing again after the final edit).
  - Calling `publishPr` runs an independent read-only review (up to 3 rejection or failure rounds, 15 minutes and 60 steps per review); if the reviewer rejects or fails to reach a verdict, nothing is staged, committed, or pushed.
  - Limits: each test command must select one test in one package without cached or skipped results; binary, non-UTF-8, Git LFS, or submodule changes are refused; diffs larger than `min(256 KiB, 40% of context budget)` (256 KiB at the default 200K token window) are rejected without review; and `git` invoked indirectly by `make`, `just`, or `go run` is not seen by command-line inspection.

### Resource Governance and Shared Caches

`honeycombd` keeps a swarm of concurrent agents inside one machine's memory, cores, and disk by holding each shared resource once per computer instead of once per agent. One machine-wide budget, stored in `<data-dir>/settings.json` and read or changed with `hc resource budget`, bounds all of it and applies without a restart:

- One shared capability pool, reachable two ways: a single `capbroker.Pool` owns one connection per upstream MCP server and sleeps a connection that nobody used for five minutes by default, while every session reaches it through its own token-filtered virtual MCP endpoint. The daemon serves that endpoint on a loopback-only HTTP listener with a port the kernel picks (`prefer-http-virtual-mcp`, on by default), so an agent starts no bridge process, and falls back to the stdio bridge (`honeycombd mcp-cap` over the daemon socket) when the budget turns HTTP off or the agent's handshake says it takes no MCP server over HTTP. An isolated account whose own settings folder still names a server the pool already runs has that duplicate entry removed, so the agent does not start a second copy of the same server.
- One shared toolchain cache and copy-on-write dependencies: an agent working in a session worktree points `GOCACHE`, `CARGO_TARGET_DIR`, and the npm, pnpm, yarn, bun, pip, uv, ruff, mypy, and Gradle caches at one per-repository folder under `<data-dir>/toolcache`, and compiles with `toolchain-jobs-per-agent` parallel jobs instead of as many as the machine has cores. Nothing is written into your home directory or project folder, and `GOMODCACHE` and `CARGO_HOME` stay where you configured them. A new working copy receives `node_modules` and `.venv` by copy-on-write clone, so no byte of a dependency is copied.
- WorkBee inside the daemon, and resting agents let go: when no external `workbee` executable is installed, WorkBee conversations run in the daemon process over one shared broker with no child process per worker, and idle timeouts are tiered (ten minutes for a conversation you opened, thirty seconds for a subagent, ten seconds for a single-turn task). When free memory falls below `min-free-memory-ratio` (15% by default), the daemon lets the longest-quiet resting agent processes go, two per pass, and picks each conversation up again from its stored transcript on the next message.
- One global gate for heavy commands: `hivework_verify_run` and the heavy builds and test suites behind it take a slot of a daemon-wide gate (`global-heavy-exec-slots`, four by default), so a swarm of verifications queues instead of thrashing the same cores; while memory is low, only one baseline slot stays open.
- Read-only tasks cost no working copy: a swarm task planned for reading alone runs read-only in the project folder with no Git worktree or branch, and a clean subagent working copy is reclaimed after `clean-worktree-ttl-seconds` (two minutes by default) once it holds nothing uncommitted, untracked, ignored, or unpushed.
- Bounded tool output with spill files: a tool result larger than `max-tool-result-bytes` (32 KiB by default) is forwarded as a head and a tail with a truncation notice, and the complete text is written to a `0600` file under `<data-dir>/tmp/cap-spill` that the agent can read back.
- One storage governor for the whole data directory: a single `storagegov.Governor` owns every reclaimable class — worktrees, shared toolchain caches, the capability-broker spill folder, the daemon log (rotated at 8 MiB with three generations kept, and rotated generations dropped after 30 days), idle connector backups, and temp — with a soft limit, a hard limit, and a floor per class. `hc storage status` reports what each class holds and the last collection, and `hc storage gc` reports what a collection would free without deleting anything unless you pass `--apply`. No part of it runs a timer of its own: the walk of the resource governor ticks it, so the data directory has exactly one schedule.

`hc resource status` shows what the daemon observes right now — agent processes, embedded WorkBee sessions, pooled MCP servers, gate occupancy, free memory, and reclaimed worktrees — next to the budget in force. See [docs/resource-architecture.md](./docs/resource-architecture.md) for the full architecture.

### Notifications, Themes, Accessibility, and Updates

- Notifications and Dock badge: Studio sends system notifications and updates the Dock unread count when an agent finishes, fails, or stops to ask a question (unless you are already looking at that conversation). Clicking a notification jumps to the conversation and marks it read.
- Keyboard and screen reader support: Controls across the window frame, sidebar, file tree, settings, notifications, and setup wizard carry accessibility labels, roles, and keyboard focus. Items inside the Hex Map and Task Board canvases are excluded; see [Known Limitations](#known-limitations).
- Themes: Includes four built-in themes (`midnight-plum-dark`, `daylight-honeycomb`, `honeycomb-contrast`, `paper-hive-light`) and imports VS Code `*-color-theme.json` or `.jsonc` theme files with immediate hot-switching.
- Language packs: English, Traditional Chinese (`zh-TW`), Simplified Chinese (`zh-CN`), and Japanese (`ja`) ship as declarative JSON language plugins (`apps/desktop/internal/i18n/plugins/<locale>/`), and Settings lists every active pack so you can switch language without restarting. A key a pack does not translate falls back to English. An external pack needs only a `manifest.json` and a `messages.json`, never Go code: drop it in `<data-dir>/locales` (or let a plugin contribute it through `contributes.locales`) and press `Reload language packs` in Settings.
- Usage page and meters: The centered Usage page lists each provider's quota windows (session, weekly, monthly) under the provider's logo, while the bottom-left dock keeps the context meter with its prune and compact markers, one meter per provider quota bucket, tool shortcuts, and Git controls (`Cmd/Ctrl+J` expands the drawer).
- Service lifecycle: Closing Studio stops the `honeycombd` process that Studio started (prompting first if an agent is mid-turn); if you started `honeycombd` yourself, Studio leaves it running. Studio also restarts its managed background service automatically if it stops unexpectedly.
- Per-user service: `honeycombd service install`, `service status`, and `service uninstall` install, report, and remove the per-user service of the daemon — a launchd LaunchAgent on macOS and a systemd user unit on Linux — so the daemon starts at login without Studio. `-pairing-address <host:port>` is a hint shown beside a pairing code for the external address a phone dials; it never moves the listener off loopback.
- Signed updates: Packaged macOS Studio builds check GitHub Releases for signed updates and verify the signature before installing. Automatic checks and installs can be turned off in Settings.

## Data and Privacy

HoneyComb stores all local state under `~/.honeycomb` by default: the HiveWork database (`honeycomb.db`), the session index (`sessions.db`, a SQLite database whose FTS5 full-text index covers session titles and transcripts), one append-only `.jsonl` transcript per session (`sessions/`), settings (`settings.json`, `studio.json`), notifications (`notifications.json`), logs (`logs/honeycombd.log`), the ACP connectors you opted into (`tools/<agent-id>/<version>/`), isolated agent account settings folders (`accounts/<id>/`, `0700` permissions), session working copies (`worktrees/sessions/<sessionID>`), and WorkBee sandbox toolchain caches (`cache/toolchains/<project>/`). You can change this location with `-data-dir` or `HONEYCOMB_DATA_DIR`. Only your account can open the directory.

A data directory an older daemon wrote still holds `sessions.json`. `honeycombd` imports it once into the index and the transcripts, keeps it as `sessions.json.bak` so the directory can go back, and reports a corrupt file instead of replacing it. The transcripts are the source of truth for the messages and the index is the source of truth for the metadata, so the index entries of a session can always be rebuilt from its transcript.

For added agent accounts, HoneyComb only creates and isolates the settings folder of the agent and strips the host credential environment variables that would override it; it never reads, stores, or logs account sign-in credentials. Six agents can be run twice this way: Claude Code (`CLAUDE_CONFIG_DIR`), Codex (`CODEX_HOME`), Pi (`PI_CODING_AGENT_DIR`), Qwen Code (`QWEN_HOME`), Kimi Code (`KIMI_CODE_HOME`), and Cline (`CLINE_DIR`, with its task data under `CLINE_DATA_DIR`). Other agents offer no account isolation through environment variables — OpenCode among them. oh-my-pi (`omp`) keeps its configuration under `PI_CONFIG_DIR` (default `.omp`) and its agent folder under `PI_CODING_AGENT_DIR`.

API keys, access tokens, and bot tokens you enter are encrypted in `credentials.enc`. The key that opens the file is kept in the system keychain, or in a file only your account can read when there is no keychain. Keys from an older `settings.json` move there on the first start. Agents other than WorkBee never receive them. When the saved keys can not be read, Settings says why and lets you enter them again.

WorkBee's `--local-ipc` flag is off by default and supported only in the macOS Seatbelt sandbox (Linux rejects it; Windows continues to refuse sandbox command execution). Because macOS Seatbelt's `localhost` rule matches every local interface address and inbound rules cannot be narrowed to loopback, enabling `--local-ipc` allows processes inside the sandbox to connect to any local loopback service on your computer (and cannot exclude peers reaching a `0.0.0.0` listener). Enable it only for local tests.

Remote access is off by default. The gateway a phone talks to listens only when you switch it on in Studio Settings (`Mobile Companion`) or start the daemon with `-addr <host:port>`; it binds a loopback address and authenticates every call. `hc pair` mints a one-time code that lives five minutes; a wrong code is counted per network source (eight per window) and across every source (256 per window); and the exchange returns a high-entropy device token that the daemon stores only as a SHA-256 hash in `<data-dir>/devices.json`. Requests that name a foreign `Origin` are refused, `hc revoke <device-id>` ends a pairing at once and closes the event and terminal streams the device held, and a paired device is held to a closed allow-list: it reads projects, work, sessions, transcripts, notifications, usage, the hex map, bots, the prompt policy preview, the dispatch quota, and resource telemetry; it reads the files of a project registered on this computer; the daemon starts a terminal for it in such a project and lets it drive only that terminal; it opens a session, posts a plain-text message of its own, answers a question the agent asked, and stops the turn it started; it answers a bot escalation and a GenUI decision card as itself (`device:<id>`); and it acknowledges the notifications it showed. Everything else — renaming or deleting a session, picking the options of an agent, asking for a working copy, writing or deleting a file, running a command, creating or changing a bot, changing prompt settings, quotas, the resource budget, plugins, subscriptions, pairings, the theme, the accounts, or the remote listener switch — stays on the local Unix socket. The tunnel that puts that loopback port on the network is yours: HoneyComb opens no connection of its own for it.

When `honeycombd` serves the companion web bundle (`-web-dir <dir>`, or `<data-dir>/web` when that folder holds an `index.html`), the bundle is a static site on the same authenticated origin, served with a Content-Security-Policy that allows no inline or evaluated script (`script-src 'self' 'wasm-unsafe-eval'`), `Cache-Control: no-store`, and `X-Content-Type-Options: nosniff`.

HoneyComb sends no telemetry or usage analytics. Outbound network connections happen only in these cases:

- Coding agents, model providers, and bots: Agents you run use their own CLI accounts and endpoints. WorkBee models and optional Discord or Telegram bots connect to the providers you configure.
- Connector install: asking for a missing ACP connector runs `npm install --prefix <data-dir>/tools/<agent-id>/<version> --no-audit --no-fund --loglevel=error --ignore-scripts` via your local `npm`. Nothing is installed until you ask: `acp.install` refuses a call that does not send `optIn: true`, and `--ignore-scripts` stays on unless every package of the connector is allowlisted.
- Update checks: Packaged macOS Studio builds with an updater key query GitHub Releases (`smile-minecraft/HoneyComb`) daily when automatic update checks are enabled, sending no user data.
- GitHub Pull Request panel: Invokes your local `git` and `gh` CLI when you list, inspect, create, review, or merge pull requests.
- Browser panel: Opens `http` and `https` URLs (plus `about:blank` top-level navigation; `window.open` stays inside the panel) in an untrusted system web view (`honeycomb-studio-browser` session) with no Go bridge, no access to app content, all page permissions denied (camera, microphone, location, notifications), and all downloads blocked (offering `Open in system browser` instead). Other schemes such as `file:`, `javascript:`, and `data:` are blocked. Clicking `Clear data` deletes cookies, storage, and caches only for Studio's browser session without touching other apps or system browsers.

## Known Limitations

- Platform verification: Interactive desktop testing has only been run on macOS Apple Silicon (`darwin/arm64`). Windows and Linux ship CLI archives and raw Studio binaries with no installers; automated tests exercise `honeycombd` and Studio live tests on Windows, but Windows and Linux GUIs have not been manually tested.
- WorkBee on Windows and `--local-ipc`: WorkBee refuses to run commands on Windows, because Windows offers it no way to keep a command inside the project folder or off the network. `--local-ipc` is supported only on macOS Seatbelt and rejected on Linux. Other agents are not affected.
- Canvas accessibility: The Hex Map and Task Board are painted on canvases, so individual hexagons and cards inside them cannot be navigated one by one with a keyboard or screen reader.
- Discord and Telegram bots: Both adapters are tested against local HTTP and WebSocket protocol stand-ins rather than live Discord or Telegram cloud services.

## Mobile Companion (Source Preview)

`apps/mobile` (`honeycomb-companion`) is a source preview: there is no App Store release, Play Store release, or prebuilt mobile installer. It has been run on the iOS Simulator (iPhone 17, iOS 27.2) against a real `honeycombd`: pairing, reading a conversation, answering a question, stopping a turn, browsing project files, and reconnecting. It has not been tested on a physical phone or an Android Emulator.

The companion pairs with a one-time code to follow live conversations, answer the questions of an agent, and stop an active turn, and it reconnects to the same computer when you open it again. Beyond chat it has:

- Four tabs: `Bots` lists the bots of this computer with the escalations they raised, `Hive` follows the live plan hex map, `Agent` drives the conversations, and `Usage` shows the provider quota windows the daemon reports.
- Project workspace: read the files of a project registered on this computer in a read-only preview, and open a terminal in that project.
- Decision cards: a GenUI decision card is rendered on the phone and answered in the phone's own name, so the daemon records the device identity as the actor.
- Notifications: the phone acknowledges the notifications it has shown, which is what clears its unread badge.
- Layout and theme: a slide-out drawer on phones, a tablet layout that keeps the workspace beside the chat, and the themes the daemon's theme catalog reports.
- Browser build: `bash scripts/build-companion-web.sh` compiles the same companion to a static WebAssembly bundle that `honeycombd` serves on its authenticated gateway origin (`-web-dir <dir>`, or `<data-dir>/web` when that folder holds an `index.html`), so a phone can pair and talk to an agent at the daemon address with no second host.

To connect a mobile build to your computer:

1. Start the daemon with an authenticated loopback listener: `honeycombd -addr 127.0.0.1:7727`
2. Expose that port over HTTPS using a tunnel you control, such as `tailscale serve`.
3. Mint a one-time pairing code on the computer with `hc pair` and enter it in the companion app.

For iOS, `bash scripts/package-companion-ios.sh --version <version>` builds a Simulator `.app` or a signed device `.ipa`, verifies the bundle, icon, embedded provisioning profile, and signature, and with `--upload` sends the verified `.ipa` to App Store Connect for TestFlight. See [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md) for mobile build instructions and details.

## Build from Source, CLIs, and Architecture

HoneyComb requires Go 1.27.5 or newer and compiles with `CGO_ENABLED=0` across six Go workspace modules:

```sh
# Build Studio, the background service it starts, and the hc CLI
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc

# Launch Studio; it finds the honeycombd beside it
./honeycomb-studio

# Or look at the built-in demo workspace, which needs no service
go run ./apps/desktop/cmd/honeycomb-studio -demo
```

Every module also builds, vets, and tests with the workspace disabled: `bash scripts/verify.sh isolation` runs that check, and [workbee/README.md](./workbee/README.md) walks through building and running `workbee` on its own.

Included binaries:

- `honeycomb-studio`: Native desktop GUI application.
- `honeycomb-desktop`: Headless shell diagnostics (`--check`, `--headless`).
- `honeycombd`: Background daemon serving local Unix socket JSON-RPC, ACP sessions, HiveWork, WorkBee, PTYs, plugins, and bot adapters.
- `hc`: Control-plane CLI (`start`, `status`, `work`, `notify`, `events`, `pair`, `revoke`, `plugin`, `theme`, `bot`, `mcp`, `skill`, `capability`, `prompt`, `dispatch`, `resource`, `storage`, `checkpoint`, `pr`, `session`, `version`). `hc storage status` and `hc storage gc` are the storage governor surface, `hc checkpoint` posts one progress checkpoint for a dispatch, and `hc pr watch` opts a session in to watch one pull request in the background.
- `hivework`: Standalone task, verification gate, three-layer knowledge store, and scorecard CLI and stdio MCP server.
- `workbee`: Standalone sandboxed worker and reviewer CLI (`run`, `acp`, `mcp`, `doctor`, `version`); see [workbee/README.md](./workbee/README.md) for building and running it on its own.
- `honeycomb-mobile`: Headless mobile policy and status CLI.
- `honeycomb-companion`: Mobile companion app for phones, desktop development, and the browser web bundle.

More documentation:

- [CLI and Source Build Reference](./docs/cli.md): Full flags for all eight binaries, macOS `.dmg` packaging, companion web and iOS packaging, verification scripts, and release automation.
- [Orchestration](./docs/orchestration.md): Who places work and who decides concurrency, what `disjointBatch` and `start_swarm_batch` actually refuse, the dispatch quota, working copies, the merge train, and storage reclamation. HoneyComb runs no central scheduler.
- [Resource Architecture](./docs/resource-architecture.md): How `honeycombd` holds each shared resource once per machine, the throttling and shared-cache mechanisms, the storage governor, the unified config control plane and its `ade_*` guard rails, and the budget that bounds them.
- [Contributing and Architecture Standards](./CONTRIBUTING.md): Pure-Go multi-module dependency rules, UI standards, and contributor workflow.
- [Changelog](./CHANGELOG.md): Release notes for every version.
- [License (MIT)](./LICENSE)

## Third-Party Fonts

`HoneyComb Studio` (`apps/desktop` only) embeds Latin-subset variable TTF versions of **Inter** (UI) and **Fira Code** (code, diffs, and terminal), falling back to operating system CJK and Emoji fonts for Traditional Chinese, Simplified Chinese, Japanese, and emoji glyphs. Both fonts are licensed under the SIL Open Font License 1.1:

- [Inter (SIL OFL 1.1)](./THIRD_PARTY_LICENSES/Inter-OFL.txt)
- [Fira Code (SIL OFL 1.1)](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt)
