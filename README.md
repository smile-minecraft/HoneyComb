English | [繁體中文](./README.zh-TW.md)

# HoneyComb

HoneyComb is a desktop coding workspace built in pure Go (`HoneyComb Studio`) backed by a local background service (`honeycombd`). It runs the coding agents you already have installed on your computer, using the Agent Client Protocol (ACP), alongside a task board, a hexagonal task map, a file viewer, diffs, a terminal, and GitHub pull requests.

Studio is a native desktop program rendered by MyGo without a WebView or cgo. Your agents keep their own accounts, subscriptions, and permission settings. HoneyComb does not add an approval layer of its own: whether an agent asks before editing files or running commands depends on that agent's configuration, and Studio notifies you when an agent asks a question.

HoneyComb is built for developers who use CLI coding agents such as Claude Code, Codex, OpenCode, Pi, or Gemini CLI and want one local window to run conversations, inspect file changes, use a terminal, and track project tasks.

![HoneyComb Studio conversation view with inline diff, file tree, and code preview](./docs/images/studio-conversation.png)

## Install

Version `0.1.0` was published on 2026-12-19, and `0.2.0` is currently in preparation (not yet released). Check [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) for available builds.

### macOS (Apple Silicon)

1. Download the macOS disk image (`.dmg`) from Releases.
2. Open the disk image and drag `HoneyComb Studio.app` to `Applications`.
3. Starting with `0.2.0`, the app bundles `honeycombd`, `hc`, `hivework`, and `workbee`, so you do not need to install separate backend binaries.

The `0.1.0` disk image is not notarized by Apple. macOS blocks it the first time; allow it under System Settings, Privacy & Security, Open Anyway. This page describes `0.2.0`, so until that release, [build from source](#build-from-source-clis-and-architecture) to get everything below.

### Windows and Linux

1. Download the CLI archives (`honeycombd`, `hc`, `hivework`, `workbee`, `honeycomb-desktop`, `honeycomb-mobile`) and the standalone `honeycomb-studio` archive for `windows/amd64` or `linux/amd64` from Releases, or build from source.
2. Place `honeycombd` next to `honeycomb-studio` or on your `PATH` (or set `HONEYCOMBD_BIN`).
3. There are no Windows or Linux installer packages yet; see [Known Limitations](#known-limitations) before relying on the GUI outside macOS.

### Coding Agents

Install and sign in to at least one supported coding agent CLI in your terminal before starting a session, or let the setup wizard guide you on first launch. If you plan to use an agent that connects through an npm ACP adapter (such as Claude Code, Codex, or Pi), install Node.js so `npm` is available.

## First Run

When you open HoneyComb Studio, it starts `honeycombd` automatically and opens a two-step setup wizard:

1. Agents: Shows which coding agents are installed and ready, and what is missing. If an installed agent needs an ACP connector (`Claude Code`, `Codex`, or `Pi`), click the setup button to install its npm connector package into `~/.honeycomb/connectors` using your local `npm` (Node.js required).
2. Project: Choose a project folder (no Git repository is required) or continue with an existing project. Studio then opens a new conversation in that folder with the cursor ready in the message box.

Each conversation runs its agent directly inside the project folder you selected. To preview the interface without starting a background service or creating data, launch the binary with `-demo`.

## What You Can Do

### Supported Coding Agents

`honeycombd` includes a built-in ACP catalog (`honeycomb/internal/acp/registry.go`):

- Core catalog: Claude Code (`claude-agent-acp`), Codex (`codex-acp`), OpenCode (`opencode acp`), Pi (`pi-acp`), Antigravity (`agy acp`), Amp (`amp-acp`), oh-my-pi (`omp acp`), OpenClaw (`openclaw acp`), and WorkBee (`workbee acp`).
- Community catalog: Cline, Cursor Agent, Gemini CLI, Goose, Kimi Code, Kiro, and Qwen Code.
- Custom agents: Register any executable that speaks ACP on stdio.

### Three Stage Views

Switch between three main views in the center stage:

- Conversation: Stream agent messages, tool calls, inline diffs, and interactive cards, and answer agent permission prompts when they appear.
- Hex Map: View project plans and tasks from HiveWork as a hexagonal graph with WorkBee worker indicators.
- Task Board: Track work items across status columns on a kanban board.

![HoneyComb Studio hexagonal task map showing task states and WorkBee workers](./docs/images/studio-hex-map.png)

![HoneyComb Studio kanban task board](./docs/images/studio-kanban.png)

### Right-Hand Workspace Deck

Open and collapse workspace panels on the right side of the window:

- Files: Project file tree with Git status markers and an inline preview pane.
- Editor and Diff: Read-only code viewer and split or unified Git diff viewer.
- Browser: Local preview for project Markdown/HTML files and loopback dev servers (`localhost`, `127.0.0.1`, `::1`).
- Terminal: Native pseudo-terminal shell inside your project folder.
- Pull Request: Lists open GitHub pull requests using your local `gh` CLI.
- Other surfaces: Linked items, device panel, side chat, and declarative panels from trusted workspace plugins (`plugin.toml`).

### Notifications, Themes, Accessibility, and Updates

- Notifications and Dock badge: Studio sends system notifications and updates the Dock unread count when an agent finishes, fails, or stops to ask a question (unless you are already looking at that conversation). Clicking a notification jumps to the conversation and marks it read.
- Keyboard and screen reader support: Controls across the window frame, sidebar, file tree, settings, notifications, and setup wizard carry accessibility labels, roles, and keyboard focus. Items inside the Hex Map and Task Board canvases are excluded; see [Known Limitations](#known-limitations).
- Themes: Includes three built-in themes (`midnight-plum-dark`, `daylight-honeycomb`, `honeycomb-contrast`) and imports VS Code `*-color-theme.json` or `.jsonc` theme files with immediate hot-switching.
- Service lifecycle: Closing Studio stops the `honeycombd` process that Studio started (prompting first if an agent is mid-turn); if you started `honeycombd` yourself, Studio leaves it running. Studio also restarts its managed background service automatically if it stops unexpectedly.
- Signed updates: Packaged macOS Studio builds check GitHub Releases for signed updates and verify the signature before installing. Automatic checks and installs can be turned off in Settings.

## Data and Privacy

HoneyComb stores all local state, SQLite databases (`honeycomb.db`), settings (`settings.json`, `studio.json`), session transcripts (`sessions.json`), notifications (`notifications.json`), logs (`logs/honeycombd.log`), and installed ACP connectors (`connectors/`) under `~/.honeycomb` by default. You can change this location with `-data-dir` or `HONEYCOMB_DATA_DIR`. Only your account can open the directory.

API keys, access tokens, and bot tokens you enter are encrypted in `credentials.enc`. The key that opens the file is kept in the system keychain, or in a file only your account can read when there is no keychain. Keys from an older `settings.json` move there on the first start. Agents other than WorkBee never receive them. When the saved keys can not be read, Settings says why and lets you enter them again.

HoneyComb sends no telemetry or usage analytics. Outbound network connections happen only in these cases:

- Coding agents, model providers, and bots: Agents you run use their own CLI accounts and endpoints. WorkBee models and optional Discord or Telegram bots connect to the providers you configure.
- One-click connector install: Clicking to install a missing ACP connector runs `npm install --prefix <data-dir>/connectors --ignore-scripts --no-audit --no-fund` via your local `npm`.
- Update checks: Packaged macOS Studio builds with an updater key query GitHub Releases (`smile-minecraft/HoneyComb`) daily when automatic update checks are enabled, sending no user data.
- GitHub Pull Request panel: Invokes your local `gh` CLI when you view pull requests.
- Browser preview: Only reads project files (`file://`) and loopback URLs (`localhost`, `127.0.0.1`, `::1`); external URLs are blocked.

## Known Limitations

- Platform verification: Interactive desktop testing has only been run on macOS Apple Silicon (`darwin/arm64`). Windows and Linux ship CLI archives and raw Studio binaries with no installers; automated tests exercise `honeycombd` and Studio live tests on Windows, but Windows and Linux GUIs have not been manually tested.
- WorkBee on Windows: WorkBee refuses to run commands there, because Windows offers it no way to keep a command inside the project folder or off the network. Other agents are not affected.
- Canvas accessibility: The Hex Map and Task Board are painted on canvases, so individual hexagons and cards inside them cannot be navigated one by one with a keyboard or screen reader.
- Discord and Telegram bots: Both adapters are tested against local HTTP and WebSocket protocol stand-ins rather than live Discord or Telegram cloud services.

## Mobile Companion (Source Preview)

`apps/mobile` (`honeycomb-companion`) is a source-only preview with no App Store release, Play Store release, or prebuilt mobile installer. It has been run on the iOS Simulator (iPhone 17, iOS 27.2) against a real `honeycombd`: pairing, reading a conversation, answering a question, stopping a turn, and reconnecting. It has not been tested on a physical phone or an Android Emulator.

The companion pairs with a one-time code to follow live conversations, answer the questions of an agent, and stop an active turn. It reconnects to the same computer when you open it again. To connect a mobile build to your computer:

1. Start the daemon with an authenticated loopback listener: `honeycombd -addr 127.0.0.1:7727`
2. Expose that port over HTTPS using a tunnel you control, such as `tailscale serve`.
3. Mint a one-time pairing code on the computer with `hc pair` and enter it in the companion app.

See [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md) for mobile build instructions and details.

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

Included binaries:

- `honeycomb-studio`: Native desktop GUI application.
- `honeycomb-desktop`: Headless shell diagnostics (`--check`, `--headless`).
- `honeycombd`: Background daemon serving local Unix socket JSON-RPC, ACP sessions, HiveWork, WorkBee, PTYs, plugins, and bot adapters.
- `hc`: Control-plane CLI (`start`, `status`, `work`, `notify`, `events`, `pair`, `revoke`, `plugin`, `theme`, `version`).
- `hivework`: Standalone task, verification gate, three-layer knowledge store, and scorecard CLI and stdio MCP server.
- `workbee`: Standalone sandboxed worker and reviewer CLI (`run`, `acp`, `mcp`, `doctor`).
- `honeycomb-mobile`: Headless mobile policy and status CLI.

More documentation:

- [CLI and Source Build Reference](./docs/cli.md): Full flags for all seven binaries, macOS `.dmg` packaging, verification scripts, and release automation.
- [Contributing and Architecture Standards](./CONTRIBUTING.md): Pure-Go multi-module dependency rules, UI standards, and contributor workflow.
- [Changelog](./CHANGELOG.md): Release notes for `0.1.0` and upcoming `0.2.0` changes.
- [License (MIT)](./LICENSE)
