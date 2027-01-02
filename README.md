English | [繁體中文](./README.zh-TW.md) | [简体中文](./README.zh-CN.md) | [日本語](./README.ja.md)

# HoneyComb

HoneyComb is a local-first desktop coding workspace (**HoneyComb Studio**) backed by a local background service (`honeycombd`). It brings the CLI coding agents you already use — Claude Code, Codex, OpenCode, Pi, Antigravity, Gemini CLI, and more — into one native window with a task board, a hexagonal progress map, file and diff viewers, a terminal, GitHub pull requests, and a mobile companion on iOS TestFlight and the web.

Everything runs on your own machine in pure Go without cgo. Your agents keep their own accounts, subscriptions, and permission settings.

![HoneyComb Studio conversation view with inline diff, file tree, and code preview](./docs/images/studio-conversation.png)

## What HoneyComb Is (and Is Not)

- **Bring your own agents and subscriptions**: HoneyComb ships no model and no cloud account. Each agent runs under the login, plan, and endpoint configured in its own CLI.
- **No duplicate approval layer**: Each agent's own permission rules decide what it can do and when it asks. Studio surfaces permission prompts and sends a notification when an agent needs your input.
- **Local-first, no outbound telemetry**: Transcripts, settings, local diagnostics, and encrypted keys stay on your disk (under `~/.honeycomb` by default). HoneyComb sends no usage telemetry or analytics to external servers.
- **Working copies are not OS sandboxes**: Turning on *Own working copy* isolates a conversation in its own Git worktree and branch so work stays tidy, but it still runs as your user. Use the built-in **WorkBee** agent when you want OS-level sandbox boundaries (macOS Seatbelt / Linux sandbox).

## Install

Latest release: **`0.3.1`** (`2027-01-01`). Download installers and archives from [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases).

Install **Git** for branch, diff, and working-copy features. To run coding sessions, install and sign in to a [supported coding agent](#run-multiple-coding-agents--accounts), or configure a model for WorkBee. Some ACP connectors also require Node.js/npm. GitHub pull-request features require the GitHub CLI (`gh`) signed in to GitHub.

### macOS (Apple Silicon)

1. Download `HoneyComb_0.3.1_darwin_arm64.dmg` from [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases).
2. Open the disk image and drag **HoneyComb.app** into **Applications**.
3. The app is signed and notarized by Apple, bundles `honeycombd`, `hc`, `hivework`, and `workbee`, and supports signed in-app updates (if upgrading from `0.1.0`, download once by hand).

Install Git with `xcode-select --install` if it isn't available. The Browser panel uses the built-in WKWebView. No prebuilt Intel macOS release is provided.

### iOS Companion (TestFlight) & Web

**HoneyComb Companion** lets you pair your iPhone or iPad with your computer to follow live conversations, answer agent prompts and decision cards, stop active turns, inspect project files, use a terminal, and check bots and provider quotas.

- **iOS TestFlight**: Signed builds are automatically uploaded to App Store Connect (TestFlight) with every release (`v*` tag). Invited testers in the TestFlight beta group can install directly from TestFlight; if you do not have an invite yet, use the browser web bundle or build from source.
- **Browser Web Bundle**: Run `bash scripts/build-companion-web.sh` (which outputs to `dist/companion-web`), then either copy it to `<data-dir>/web` (read on daemon startup) and enable the remote gateway, or start `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web` so the authenticated gateway serves the app directly.
- **Build from Source (iOS / Android)**: See [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md) for `mygo` phone builds and local TestFlight uploads.

### Windows & Linux

Download and extract the separate `honeycomb-studio` and `honeycombd` archives for your platform from [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases). Put both executables in the same directory. Optionally add `hc` for CLI access and `workbee` for the bundled coding agent. Dedicated graphical installers are not shipped yet.

- **Windows x86-64:** Use Windows 11 or a supported Windows 10 release with ConPTY (version 1809 or later). Install [Git for Windows](https://git-scm.com/install/windows). The Browser panel requires the [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/).
- **Linux x86-64:** Use a graphical desktop with **GTK 4.14 or later**; Ubuntu 24.04 or newer provides it. Install **WebKitGTK 6.0** for the Browser panel. On Ubuntu 24.04+, run `sudo apt install git libgtk-4-1 libwebkitgtk-6.0-4`. Ubuntu 22.04's stock GTK is too old to launch Studio.

### First Launch

1. Open **HoneyComb.app** on macOS; run `./honeycomb-studio` on Linux or `.\honeycomb-studio.exe` in Windows PowerShell. Studio starts the local daemon automatically if one isn't already running.
2. Follow the wizard to check your agent, install an ACP connector if needed, and choose a project folder. To use WorkBee with your own provider, open **Settings → Models & Keys** to link the provider and select a **WorkBee model**.
3. Open the Task Board to create a task, or start a session, select an agent, and send a prompt. Use **Terminal**, **Files**, **Code**, and **Diff** to inspect the project or the session's working copy. Without an agent you can still use those project tools; `honeycomb-studio -demo` opens a sample workspace without a daemon.

`honeycombd` is the local daemon that stores tasks, runs agents, and serves Studio and the `hc` CLI. If you prefer a terminal-only start, run `honeycombd` in one terminal and `hc status` in another (prefix with `./` on Linux/macOS or `.\` on Windows when running from the extracted directory).

If the data folder is too deeply nested for the OS's local socket limit, set `HONEYCOMB_SOCKET` to a shorter absolute socket path in a directory only you can access. Use the same setting for Studio, `honeycombd`, and `hc`; the data folder need not move.

## What You Can Do

### Run Multiple Coding Agents & Accounts

- **Built-in agent catalog**: Works with Claude Code, Codex, OpenCode, Pi, Antigravity, Amp, oh-my-pi, OpenClaw, WorkBee, Cline, Cursor Agent, Gemini CLI, Goose, Kimi Code, Kiro, Qwen Code, and any custom stdio ACP agent.
- **Clean session setup**: Pick the project, agent, isolated account, model, and reasoning effort on a dedicated new-session page. Settings remember your last picks per agent and account.
- **Multiple accounts**: Manage separate isolated accounts in **Settings → Agents & ACP** for Claude Code, Codex, Pi, Qwen Code, Kimi Code, and Cline without touching your host home directory.
- **Own working copy**: Toggle a dedicated Git worktree and branch per conversation, with right-hand workspace panels following the active conversation and safe prompts before deleting uncommitted work.

### Conversations, Attachments & Local Bots

- **Interactive transcripts**: Stream agent replies, tool steps, inline diffs, and interactive GenUI cards; edit and retry messages, steer a running turn without aborting it, or resume a failed WorkBee run from its last checkpoint.
- **Multi-type attachments**: Paste, drag and drop, or pick up to 8 files per message (up to 3840 KiB per image, 10 MiB per other file, 20 MiB total; oversized PNG/JPEG screenshots auto-scale). Supports images, UTF-8 text, PDF, Office, and archive files locally.
- **Native local bots**: Create custom local bots with their own workspaces and prompts in **Settings → Bots**, chat with them in Studio or on your phone, and resolve their escalations directly.

### Visual Task Tracking: Hex Map & Task Board

Switch the center stage between **Conversation**, **Hex Map** (live plan graph with WorkBee worker states), and **Task Board** (kanban columns with centered task-detail cards).

![HoneyComb Studio hexagonal task map showing task states and WorkBee workers](./docs/images/studio-hex-map.png)

![HoneyComb Studio kanban task board](./docs/images/studio-kanban.png)

### Workspace Deck

Toggle panels on the right side of the window alongside any conversation:

- **Files, Editor & Diff**: Project tree with Git status markers, read-only code viewer, and split or unified diffs with syntax highlighting across 40+ languages and config formats.
- **Isolated Browser**: Open `http`/`https` pages in a sandboxed OS web view (`Mobile` / `Tablet` / `Desktop` responsive widths, `Clear data`, no downloads or page permissions), plus local Markdown/HTML preview under **Docs**.
- **Native Terminal**: Full xterm-compatible PTY shell (`ConPTY` on Windows) in your project or working copy, with wide CJK/emoji support and scrollback.
- **GitHub Pull Requests**: Create, inspect, review (`Comment`, `Approve`, `Request changes`), and merge PRs using your local `git` and `gh` CLI.

### Multi-Agent Dispatch & Machine-Wide Resource Control

- **Agent-to-agent dispatch & merge train**: Let a lead agent delegate parallel tasks (with scope-conflict checks and separate pools for WorkBee and peer agents) and queue clean pull requests onto one merge train per base branch.
- **One budget for the whole machine**: `honeycombd` shares one pooled MCP broker, one per-repo toolchain cache, copy-on-write dependencies, a heavy-command gate, and one storage governor across all active agents so swarms do not starve your laptop.

### Themes, Fonts, Languages & Notifications

- **Four built-in languages**: English, Traditional Chinese (`zh-TW`), Simplified Chinese (`zh-CN`), and Japanese (`ja`) switch live without restart, with drop-in JSON language pack support.
- **Themes & typography**: Four built-in themes plus VS Code theme import; searchable installed-font menus with live interface, diff, and terminal previews; bundled Inter and Fira Code defaults; window zoom (`Cmd/Ctrl` + `=` / `-` / `0`).
- **Usage meters & alerts**: Track provider quota windows (session, weekly, monthly) and context usage, with native system notifications and Dock unread badges when an agent finishes or asks a question.

## Pairing Your Phone

Remote access is off by default. To connect **HoneyComb Companion** (iOS TestFlight or browser bundle):

1. Enable **Mobile Companion** in **Settings** (or start `honeycombd -addr 127.0.0.1:7727`; for the browser web bundle, place the build in `<data-dir>/web` before startup or pass `-web-dir dist/companion-web`, e.g. `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web`).
2. Expose that loopback port over HTTPS using a private tunnel you control, such as `tailscale serve`.
3. Mint a 5-minute one-time pairing code in Studio or with `hc pair`, and enter it in the companion app.

Paired devices are limited to a strict allow-list: reading projects, sessions, transcripts, and files; starting sessions and posting plain-text messages; querying local bots and answering agent prompts, bot escalations, and decision cards; stopping turns; and using a scoped project terminal. Creating or editing bots, accounts, keys, and system settings stay local-only. Revoke any device immediately with `hc revoke <device-id>`.

## Privacy & Security

- **Local storage**: All state lives under `~/.honeycomb` (override with `-data-dir` or `HONEYCOMB_DATA_DIR`), readable only by your user account.
- **Encrypted secrets**: API keys and tokens are encrypted with AES-256-GCM (`credentials.enc`) using a key stored in your OS keychain (falling back to a user-only key file when no keychain is available or when `-credential-key file` is set) and are never passed to third-party coding agents.
- **Opt-in network actions**: Outbound traffic only occurs for the agents/providers you configure, connectors you explicitly choose to install, optional daily signed update checks on macOS, local `git`/`gh` commands, and URLs you open in the Browser panel.
- **Isolated browser session**: The Browser panel runs without a Go bridge or app-content access, blocks downloads and non-HTTP schemes, and denies camera, microphone, location, and notification permissions.

## Known Limitations

- **Desktop verification**: Studio has been exercised interactively on macOS Apple Silicon and Linux (Ubuntu 24.04 userspace). Windows ships a compiled binary; native GUI verification is separate from the build and CLI smoke checks.
- **WorkBee on Windows**: WorkBee refuses sandbox command execution on Windows because Windows lacks a matching filesystem/network sandbox; other coding agents work normally.
- **Canvas accessibility**: Individual nodes inside the Hex Map and Task Board canvases are not yet navigable one-by-one with a keyboard or screen reader (the rest of Studio supports keyboard navigation and screen readers).
- **Discord & Telegram bots**: Adapters are tested against local protocol stand-ins rather than live cloud services.

## Build from Source & Further Docs

Requires **Go 1.27.5+** (builds with `CGO_ENABLED=0`):

```sh
mkdir -p bin
CGO_ENABLED=0 go build -o bin ./apps/desktop/cmd/honeycomb-studio ./honeycomb/cmd/honeycombd ./honeycomb/cmd/hc ./workbee/cmd/workbee
./bin/honeycomb-studio
```

In Windows PowerShell:

```powershell
New-Item -ItemType Directory -Force bin
$env:CGO_ENABLED = '0'
go build -o bin ./apps/desktop/cmd/honeycomb-studio ./honeycomb/cmd/honeycombd ./honeycomb/cmd/hc ./workbee/cmd/workbee
.\bin\honeycomb-studio.exe
```

Looking for deeper reference docs?

- [CLI & Packaging Reference](./docs/cli.md) — Flags for all 8 binaries, per-user daemon service (`honeycombd service`), macOS DMG, and iOS TestFlight / Web packaging
- [Orchestration Guide](./docs/orchestration.md) — Disjoint swarm batches, dispatch quotas, working copies, and the PR merge train
- [Resource Architecture](./docs/resource-architecture.md) — Shared MCP pool, toolchain caches, storage governor, and config hot reload
- [Mobile Companion Guide](./apps/mobile/cmd/honeycomb-companion/README.md) — Phone builds, pairing, and iOS TestFlight setup
- [WorkBee Standalone Guide](./workbee/README.md) — Building and running `workbee` on its own
- [Contributing & Architecture](./CONTRIBUTING.md) — Module rules, verification scripts, and contributor workflow
- [Changelog](./CHANGELOG.md) | [Security Policy](./SECURITY.md) | [License (MIT)](./LICENSE)

## Third-Party Fonts

HoneyComb Studio embeds Latin-subset variable TTF builds of **Inter** and **Fira Code** (falling back to OS fonts for CJK and Emoji), licensed under the SIL Open Font License 1.1: [Inter](./THIRD_PARTY_LICENSES/Inter-OFL.txt) and [Fira Code](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt).
