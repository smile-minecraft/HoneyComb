# HoneyComb CLI and Source Build Reference

This document covers building HoneyComb from source, running its eight binaries, and running the repository verification and release scripts.

## Building from Source

HoneyComb is a pure-Go multi-module workspace (`go.work`) requiring Go 1.27.5 or newer. Every module compiles with `CGO_ENABLED=0` and cross-compiles for `darwin/arm64`, `linux/amd64`, and `windows/amd64`.

Studio starts the `honeycombd` that lies beside it, or the one on your `PATH`, so build both into the same directory:

```sh
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
./honeycomb-studio
```

The demo workspace needs no `honeycombd`:

```sh
go run ./apps/desktop/cmd/honeycomb-studio -demo
```

Build every standalone binary into your current directory:

```sh
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-desktop
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc
CGO_ENABLED=0 go build ./hivework/cmd/hivework
CGO_ENABLED=0 go build ./workbee/cmd/workbee
CGO_ENABLED=0 go build ./apps/mobile/cmd/honeycomb-mobile
CGO_ENABLED=0 go build ./apps/mobile/cmd/honeycomb-companion
```

On macOS, package a signed `HoneyComb Studio.app` and `.dmg` containing `honeycombd`, `hc`, `hivework`, and `workbee` inside `Contents/Resources/bin`:

```sh
# Local smoke build (ad-hoc signed, not for distribution)
bash scripts/package-studio.sh --version 0.0.0-smoke --adhoc

# Developer ID signed and notarized build
bash scripts/package-studio.sh --version 0.3.1 --notarize --notary-profile honeycomb-notary
```

Every module also builds, vets, and tests with the workspace disabled; `bash scripts/verify.sh isolation` runs that check for all six. `hivework`, `workbee`, `honeycomb`, and both apps require a sibling module by module path, and no sibling carries a published version yet, so the isolation stage links those siblings through a scratch `-modfile` rather than a `replace` directive in a tracked `go.mod`. See [CONTRIBUTING.md](../CONTRIBUTING.md) for the standalone dependency rules and the order module-scoped tags can be published in.

## HoneyComb Studio (`honeycomb-studio` and `honeycomb-desktop`)

`honeycomb-studio` opens the native MyGo desktop window. When `-demo` is omitted, it probes `$HONEYCOMB_SOCKET`, `-data-dir` / `$HONEYCOMB_DATA_DIR`, `~/.honeycomb/honeycombd.sock`, and `$TMPDIR/honeycombd.sock`, starting `honeycombd` if none answers.

```sh
honeycomb-studio [flags]
```

Flags:

- `-config <path>`: path to the Studio JSON configuration file (defaults to `<data-dir>/studio.json`)
- `-data-dir <dir>`: data directory holding `honeycombd.sock`
- `-deck <surface>`: deck tab or surface to start on (`files`, `editor`, `diff`, `browser`, `terminal`, `pullRequest`)
- `-demo`: start in the built-in sample workspace without probing `honeycombd`
- `-height <int>`: window height in DIPs (default `982`)
- `-render <file>`: render one frame to a PNG file instead of opening a window
- `-root <dir>`: project root directory shown in the deck when no daemon project is active
- `-scale <float>`: device pixels per DIP for `-render`, in `(0, 4]` (default `2`)
- `-socket <path>`: Unix socket path of a running `honeycombd`
- `-theme <id>`: theme ID to start with (such as `midnight-plum-dark`, `daylight-honeycomb`, or `honeycomb-contrast`)
- `-version`: print the version and exit
- `-view <name>`: stage view to start on (`hex_map`, `kanban`, or `conversation`)
- `-width <int>`: window width in DIPs (default `1512`)

`honeycomb-desktop` validates the shell configuration, theme, plugins, icons, and daemon endpoint without opening a window:

```sh
honeycomb-desktop [--check] [--headless] [--socket <path>] [--daemon-bin <path>] [--config <path>] [--version]
```

## Daemon and Control Plane (`honeycombd` and `hc`)

`honeycombd` runs the local Unix domain socket JSON-RPC server (plus an optional authenticated loopback TCP listener via `-addr`), ACP agent sessions, MCP/Skill broker, plugin host, PTY manager, and optional Discord/Telegram bot gateway.

```sh
honeycombd [-data-dir <dir>] [-socket <path>] [-db <file>] [-addr <host:port>] [-web-dir <dir>] [-agent <auto|none|id>] [-credential-key <keychain|file>] [-managed] [-pairing-address <host:port>] [-version]
```

Flags:

- `-data-dir <dir>`: data directory for settings, SQLite database, logs, connectors, and socket (default `$HONEYCOMB_DATA_DIR` or `~/.honeycomb`)
- `-socket <path>`: Unix socket path (default `$HONEYCOMB_SOCKET` or `<data-dir>/honeycombd.sock`)
- `-db <file>`: HiveWork database file (default `<data-dir>/honeycomb.db`)
- `-addr <host:port>`: optional authenticated loopback TCP listener (for example `127.0.0.1:7727`)
- `-web-dir <dir>`: companion web bundle served on the authenticated listener (default `<data-dir>/web` when that folder holds an `index.html`)
- `-agent <id>`: default coding agent for sessions (`auto`, `none`, or an agent ID; default `auto`)
- `-credential-key <keychain|file>`: where the key of the stored credentials lives (default `keychain`; `file` suits a host without one)
- `-managed`: marks the daemon as managed by Studio so closing Studio shuts it down
- `-pairing-address <host:port>`: the external address a phone dials to reach this computer, for example `192.168.1.20:7727`. It is a hint shown beside a pairing code and nothing else: the listener stays on the loopback address `-addr` validated, the origin allow-list is unchanged, and no request is accepted because of this value. A wildcard or a URL is refused at startup
- `-version`: print the build version and exit

The daemon appends its own directory to `PATH` last, so a packaged app finds the tools it ships without taking precedence over the ones the user installed. `workbee` is the exception: when a `workbee` executable sits beside the daemon (`workbee.exe` on Windows), the daemon prefers that copy for agent detection (`acp.list`), agent options, and the session it launches, and launches it by its own path. A `workbee` installed elsewhere can be older and lack the `acp` subcommand. When the daemon carries no `workbee`, the one on `PATH` is used. Every other command, including the commands an agent runs itself, keeps resolving through `PATH`.

`honeycombd mcp-dispatch` is the stdio MCP server through which a coding agent hands work to another agent. It takes no flags. The daemon offers it, under the name `honeycomb-dispatch`, to every agent it starts that accepts MCP servers, and the agent then runs it; there is normally no reason to run it by hand. It serves `list_agents`, `start_task`, `start_swarm_batch`, `get_task`, `wait_tasks`, `send_message`, `steer_task`, and `stop_task`, and passes each call on to the daemon that started the agent.

The daemon sets its environment through the agent, and without both variables the command prints a message and exits with code `2`:

- `HONEYCOMB_DISPATCH_SOCKET`: Unix socket of the daemon to call
- `HONEYCOMB_DISPATCH_TOKEN`: secret that stands for one session; the daemon makes it when the agent starts and drops it when that agent ends

A session that was handed out itself is not offered the server, so work is handed on once. The user turns all of this off in Studio, under Settings, Agents & ACP; the daemon keeps the choice as `agentDispatchOff` in `settings.json`.

`honeycombd mcp-cap` is the stdio MCP bridge that gives one session its filtered view of the machine's shared capability pool. It takes no flags and there is normally no reason to run it by hand: the daemon offers it to every agent it starts under the name `honeycomb-cap`, and reaches for it when the loopback HTTP virtual endpoint is off, or when the agent's handshake accepts no MCP server over HTTP. It reads the daemon socket and the session token from the environment the daemon sets, and without both it prints a message and exits with code `2`:

- `HONEYCOMB_CAP_SOCKET`: Unix socket of the daemon to call
- `HONEYCOMB_CAP_TOKEN`: secret that stands for one session; a tool that writes is refused for a session that may not write

`hc` is the control-plane CLI for `honeycombd`. Commands that talk to the daemon accept `--socket <path>` (or read `$HONEYCOMB_SOCKET` / `$HONEYCOMB_DATA_DIR/honeycombd.sock`):

```sh
hc start [--check] [--data-dir <dir>] [--socket <path>] [--db <file>] [--addr <host:port>]
hc status [--json]
hc work list [--project <id>] [--parent <id>] [--owner <name>] [--status <name>] [--limit <n>] [--json]
hc notify [--json]
hc notify read [--id <id>] [--count <n>] [--domain <name>] [--project <id>] [--channel <id>] [--json]
hc events [--after <seq>] [--limit <n>] [--follow] [--json]
hc pair [--name <device>] [--json]
hc revoke <device-id>
hc plugin list|enable <id>|disable <id> [--json]
hc theme get|set <theme-id> [--json]
hc bot list [--kind native|adapter] [--domain <name>] [--enabled|--disabled] [--json]
hc bot get <bot-id> [--json]
hc bot create <name> [--description <text>] [--avatar <text>] [--system-prompt <text>] [--agent <name>] [--account <id>] [--domain <name>] [--option K=V] [--disabled] [--json]
hc bot update <bot-id> [--name <text>] [--description <text>] [--avatar <text>] [--system-prompt <text>] [--agent <name>] [--account <id>] [--domain <name>] [--option K=V] [--enabled|--disabled] [--json]
hc bot delete <bot-id> --yes [--json]
hc bot reset <bot-id> [--json]
hc bot send <bot-id> <text>... [--json]
hc bot escalate <bot-id> [--title <text>] [--question <text>] [--context <text>] [--option <text>] [--session <id>] [--json]
hc bot escalations [--bot <id>] [--status pending|approved|rejected] [--limit <n>] [--json]
hc bot decide <escalation-id> <decision> [--note <text>] [--json]
hc mcp list|add <id>|remove <id>|test <id> [flags] [--json]
hc skill list|add|remove|sync [flags] [--json]
hc capability bindings|bind|import [flags] [--json]
hc prompt show [--json]
hc prompt set [--enabled <bool>] [--inject-subagents <bool>] [--lang <code>] [--custom <text>] [--json]
hc prompt preview [--role <lead|worker>] [--project <id>] [--system-prompt <text>] [--json]
hc dispatch quota show [--json]
hc dispatch quota set [--workbee-per-session <n>] [--workbee-overall <n>] [--peer-per-session <n>] [--peer-overall <n>] [--json]
hc resource status [--json]
hc resource budget get|set|reset [flags] [--json]
hc storage status [--json]
hc storage gc [--dry-run|--apply] [--class <worktree|cache|logs|artifacts|temp>] [--target-bytes <n>] [--reason <text>] [--json]
hc checkpoint --dispatch <id> [--work <id>] [--phase <name>] [--percent <n>] [--sequence <n>] <activity>... [--json]
hc pr train status|enqueue <pull-request>...|cancel <pull-request>|policy get|policy set [flags] [--json]
hc pr watch <pull-request> --session <id> --repo <owner/name> --opt-in [--url <link>] [--head <sha>] [--poll-seconds <n>] [--max-polls <n>] [--max-tokens <n>] [--json]
hc pr watch status|stop [flags] [--json]
hc session steer <session-id> <text>... [--mode queued|in_flight|interrupt_and_resume] [--run <id>] [--json]
hc version [--json]
```

### ACP Connector Install (`acp.install`)

`acp.install` installs the npm connector that lets `honeycombd` drive an agent you already have. It answers at once and reports the outcome with `acp.changed`. Installing is opt-in: the call carries `optIn`, and a request without it is refused, so nothing is downloaded until a person asks for it. The install runs your local `npm` (so it needs Node.js) with `--prefix <data-dir>/tools/<agent-id>/<version>`, `--no-audit`, `--no-fund`, `--loglevel=error`, and `--ignore-scripts`; `--ignore-scripts` is dropped only when every package of the connector is on an allowlist, which is empty by default. A caller may name the `version`, a pinned `sha256`, and an `executable` path to use instead of a download. When a digest is known — pinned in the daemon or passed in the call — the installed executable is verified against it, and the whole version folder is removed when it does not match. Once the new version is recorded in `current.json`, the previous version folders of that agent are removed.

### Per-User Service (`honeycombd service`)

`honeycombd service install|uninstall|status [flags]` installs, removes, and reports the per-user service of the daemon — a launchd LaunchAgent on macOS and a systemd user unit on Linux — so the daemon starts at login without Studio. It runs beside the daemon rather than through it, because a service is installed before the daemon it starts exists and removed after it is gone. The verb comes first and the flags follow it: `--home <dir>` (default: the home directory of this user), `--data-dir <dir>` (default `<home>/.honeycomb`), `--binary <path>` (default: this executable), `--label <name>`, and `--json`. The exit code is `0` when the service reached the state you asked for, `1` when the service manager refused, and `2` on a usage error. One service manager call is bounded at 30 seconds, so a manager that hangs is reported instead of keeping the command waiting.

### Multiple Clients and Caller Scope

One daemon serves several clients at once: Studio windows, the `hc` CLI, a lead agent, and any paired phone. Each local client declares the caller scope it acts as — `local-studio`, `local-cli`, or `local-lead-agent` — and a paired device is `paired-mobile`; a client that declares nothing sends no scope header at all, which is what a local surface defaults to. The daemon resolves the scope once per connection, so every handler of one connection sees the same caller, and both the `ade_*` guard rails and the origin of a `config.changed` event are decided by that one value. `clients.list` reports every client the daemon serves right now together with the scope each was resolved to, and it is served on the trusted local socket alone: a paired device never enumerates the clients of the computer it paired with.

### Prompt Injection and Swarm Quota (`hc prompt` and `hc dispatch quota`)

`hc prompt` manages the first-turn Prelude injection policy stored in `<data-dir>/settings.json` and previews the rendered Prelude without starting an agent:

- `hc prompt show [--socket <path>] [--json]`: prints the normalized injection policy (`enabled`, `language`, `inject subagents`, `custom`), built-in language presets (`auto`, `en`, `zh-TW`, `zh-CN`, `ja`), and limits (`64` characters for language, `8192` bytes for custom instructions).
- `hc prompt set [--socket <path>] [--enabled <bool>] [--inject-subagents <bool>] [--lang <code>] [--custom <text>] [--json]`: reads the stored policy first and updates only the flags you pass (requiring at least one flag). Passing `--lang ""` resets the response language to `auto`; passing `--custom ""` clears custom instructions.
- `hc prompt preview [--socket <path>] [--role <lead|worker>] [--project <id>] [--system-prompt <text>] [--json]`: asks `honeycombd` to render the Prelude for `lead` or `worker` (default `worker`) together with its resolved response language and estimated token count. `--project` sets the session `projectId` used to score relevance in the `lead` skill index (currently `honeycombd` compiles the global skill `paths` configured in `capabilities.json` together with built-in skills).

`hc dispatch quota` inspects and updates the two-pool swarm concurrency limits enforced by `honeycombd` (WorkBee workers default to `16` per session / `24` overall with a ceiling of `32`; peer agents default to `4` per session / `8` overall with a ceiling of `16`):

- `hc dispatch quota show [--socket <path>] [--json]`: prints the active limits for both pools and their hard ceilings.
- `hc dispatch quota set [--socket <path>] [--workbee-per-session <n>] [--workbee-overall <n>] [--peer-per-session <n>] [--peer-overall <n>] [--json]`: reads the stored quota first and updates only the pools you pass (requiring at least one flag). Passing `0` restores that field's default; `per-session` cannot exceed `overall` within the same pool. Changes take effect immediately for subsequent dispatches without restarting `honeycombd`.

Examples:

```sh
# Inspect the active prompt injection policy and preview the Lead Prelude
hc prompt show
hc prompt preview --role lead --project my-project

# Pin responses to Traditional Chinese while keeping subagent injection enabled
hc prompt set --lang zh-TW --custom "Keep summaries under 5 bullet points."
hc prompt set --enabled=false

# Raise WorkBee swarm fan-out to 20 per session / 32 overall while keeping peer agents at 4/8
hc dispatch quota show
hc dispatch quota set --workbee-per-session 20 --workbee-overall 32
hc dispatch quota set --workbee-per-session 0 --json
```

### Resource Budget and Telemetry (`hc resource`)

`honeycombd` throttles every agent of this computer so a swarm cannot exhaust its memory, CPU, or disk, and `hc resource` reads and changes the budget it enforces. The six mechanisms behind that budget are described in [docs/resource-architecture.md](./resource-architecture.md).

```sh
hc resource status [--socket <path>] [--json]
hc resource budget get [--socket <path>] [--json]
hc resource budget set [--socket <path>] [--upstream-mcp-idle-seconds <n>] [--max-tool-result-bytes <n>]
      [--lead-idle-seconds <n>] [--subagent-idle-seconds <n>] [--ephemeral-idle-seconds <n>]
      [--global-heavy-exec-slots <n>] [--toolchain-jobs-per-agent <n>] [--min-free-memory-ratio <r>]
      [--clean-worktree-ttl-seconds <n>] [--share-toolchain-cache=<bool>]
      [--prefer-http-virtual-mcp=<bool>] [--in-process-workbee=<bool>] [--json]
hc resource budget reset [--socket <path>] [--json]
```

`hc resource status` reports what the daemon observes right now: live agent processes, embedded WorkBee sessions and whether WorkBee runs in the process, the loopback HTTP address of the virtual MCP, pooled and healthy MCP servers, heavy-exec gate occupancy and queue depth, free memory, whether the memory low-water mark is crossed, and how many worktrees have been reaped, followed by the budget the daemon throttles under. It takes no positional argument and only `--socket <path>` and `--json`:

```text
live agent processes       3
embedded workbee           yes, 2 sessions
virtual mcp http           127.0.0.1:8899
pooled mcp servers         4 pooled, 3 healthy
exec gate slots            1 in use, 4 capacity, 2 queued
free memory                3.00 GiB
memory low watermark       no
reaped worktrees           12

resource budget
upstream mcp idle seconds  300
max tool result bytes      32768
lead idle seconds          600
subagent idle seconds      30
ephemeral idle seconds     10
global heavy exec slots    4
toolchain jobs per agent   2
min free memory ratio      0.15
clean worktree ttl seconds 120
share toolchain cache      yes
prefer http virtual mcp    yes
in process workbee         yes
```

`hc resource budget get` prints the stored policy in its normalized form, so an unset field reads as the default the daemon applies, followed by the bounds every field is validated against. `hc resource budget reset` stores the defaults of `pkg/protocol`: every numeric budget back at its default and all three shared-resource switches back on. Both take no positional argument and only `--socket <path>` and `--json`:

```text
upstream mcp idle seconds  300
max tool result bytes      32768
lead idle seconds          600
subagent idle seconds      30
ephemeral idle seconds     10
global heavy exec slots    4
toolchain jobs per agent   2
min free memory ratio      0.15
clean worktree ttl seconds 120
share toolchain cache      yes
prefer http virtual mcp    yes
in process workbee         yes
limits                     seconds 1-86400, tool result bytes 1-1048576, heavy exec slots 1-32, toolchain jobs 1-16, free memory ratio 0.05-0.5
```

`hc resource budget set` reads the stored budget first and overwrites only the fields you name, so one flag never resets the others; the command line has to carry at least one budget flag, and the merged policy is validated before it reaches the daemon. Every numeric flag treats `0` as "use the default", and the three switches take `=true` or `=false`:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--upstream-mcp-idle-seconds <n>` | `300` | Seconds an idle upstream MCP connection may live before it sleeps; `0` restores the default |
| `--max-tool-result-bytes <n>` | `32768` | Largest tool result the broker forwards before truncating it; `0` restores the default |
| `--lead-idle-seconds <n>` | `600` | Idle timeout of a lead agent in seconds; `0` restores the default |
| `--subagent-idle-seconds <n>` | `30` | Idle timeout of a subagent in seconds; `0` restores the default |
| `--ephemeral-idle-seconds <n>` | `10` | Idle timeout of an ephemeral agent in seconds; `0` restores the default |
| `--global-heavy-exec-slots <n>` | `4` | Heavy build or test commands that may run at once across the machine; `0` restores the default |
| `--toolchain-jobs-per-agent <n>` | `2` | Parallel compiler jobs one agent may start; `0` restores the default |
| `--min-free-memory-ratio <r>` | `0.15` | Free memory ratio below which heavy work is deferred, between `0.05` and `0.50`; `0` restores the default |
| `--clean-worktree-ttl-seconds <n>` | `120` | Seconds a clean subagent worktree is kept before it is reclaimed; `0` restores the default |
| `--share-toolchain-cache=<bool>` | `true` | Share one build and package cache between agents |
| `--prefer-http-virtual-mcp=<bool>` | `true` | Keep upstream MCP servers behind one shared HTTP virtual server |
| `--in-process-workbee=<bool>` | `true` | Run WorkBee inside the host process instead of a child process per worker |

The five second-based flags accept `1` to `86400`; tool result bytes accept `1` to `1048576`, heavy exec slots `1` to `32`, toolchain jobs `1` to `16`, and the free memory ratio `0.05` to `0.50`. A change applies without restarting `honeycombd`: the daemon stores the accepted budget in `settings.json`, hands it to the connection pool, the capability firewall, the heavy-execution gate, and the loopback virtual MCP listener, and publishes `resource.budget.changed` to the shells that are open.

Examples:

```sh
# See what the daemon observes and the budget it throttles under
hc resource status

# Keep two heavy commands on this machine, and one compiler job per agent
hc resource budget set --global-heavy-exec-slots 2 --toolchain-jobs-per-agent 1

# Defer heavy work earlier and fall back to the stdio bridge
hc resource budget set --min-free-memory-ratio 0.25 --prefer-http-virtual-mcp=false

# Turn the shared toolchain cache off, and read the stored policy back as JSON
hc resource budget set --share-toolchain-cache=false --json
hc resource budget get --json

# Restore every default
hc resource budget reset
```

### Storage Governor (`hc storage`)

One storage governor per daemon keeps the reclaimable part of the data directory on one schedule: the walk of the resource governor ticks it, so no part of it runs a timer of its own. Every class has a soft limit (where collection starts), a hard limit (the ceiling held before more work is admitted), and a floor that is never taken; the database and the secret store are reported and never collected. `hc storage` is the surface:

- `hc storage status [--json]`: what the data directory holds right now — usage per class, the quotas in force, the protected paths, and the last collection.
- `hc storage gc [--dry-run|--apply] [--class <name>] [--target-bytes <n>] [--reason <text>] [--json]`: asks the governor to collect storage. The default is a dry run, which reports what would be collected without deleting anything; `--apply` is what deletes, and `--dry-run` and `--apply` cannot be given together. `--class` is repeatable and names one of the seven classes (`database`, `worktree`, `cache`, `logs`, `artifacts`, `temp`, `secrets`); the database and the secret store are reported and never collected.

A working copy is collected only when it is not the main checkout, no agent session is active in it, no terminal of this computer sits in it, it holds no change no commit stored, it is not protected and not on the sleep-safe list, it was not used more recently than the idle limit, and one of four conditions holds (`on-merge`, `on-delete`, `unchanged`, `after-days`). [docs/orchestration.md](./orchestration.md) lists all of them.

### Dispatch Checkpoints and Pull Request Watch (`hc checkpoint` and `hc pr watch`)

`hc checkpoint --dispatch <id> [--work <id>] [--phase <name>] [--percent <n>] [--sequence <n>] <activity>... [--json]` posts one line of progress for a dispatch and prints the line the daemon stored, so the caller and every other reader show the same text. `--phase` is an orchestration phase such as `working`, `--percent` is how far the run believes it is, and `--sequence` left open takes the next one.

`hc pr watch <pull-request> --session <id> --repo <owner/name> --opt-in` lets one session watch one pull request in the background; `--url`, `--head`, `--poll-seconds`, `--max-polls`, and `--max-tokens` bound the watch. Watching costs tokens, so the call is refused without `--opt-in`, and a subagent session may not open a watch. `hc pr watch status` lists every watch of the daemon, and `hc pr watch stop <watch-id> --session <id>` ends one at the request of the session that opted in.

### Config Control Plane and `ade_*` Guard Rails

The daemon exposes one config surface for the settings of this computer instead of one method per screen:

- `config.schema` reports the schema reflected from the settings struct of the daemon together with the current revision: every field with its type, bounds, enum values, and the caller scopes allowed to write it.
- `config.get` reads the unified config with the revision a patch has to name, the caller scope the daemon resolved for this connection, and whether the caller may patch at all.
- `config.patch` applies a patch built against a known revision, and `config.rollback` restores the values of an earlier revision. A patch is validated against the schema first, so a value outside its bounds, a read-only field, and a field the caller's scope may not write are refused before anything changes.
- `config.changed` is the event published for every change; it names the origin that made it, so every connected client learns who changed what. A hand-edited config file is folded in by a watcher, so the daemon picks it up without a restart.

The `ade_*` RPC methods are the RPC half of the broker-owned `ade_*` tools a lead agent sees, and both halves enforce the same rails, so neither path can reach around the other. Three tiers exist. `L1` takes effect at once and one emergency reset (`ade.appearance.reset`) undoes it, so a bad value can never lock the interface. `L2` is a decision of the person at this computer and needs a confirmation that only a local surface may record (`ade.confirm`); a plugin reload or enable is `L2`, and the confirmation names the plugin. `L3` is allowed for no caller, no scope, and no confirmation: reading a credential (`ade.credential.read`), trusting a workspace (`ade.workspace.trust`), and switching the loopback restriction off (`ade.loopback.set`) are all `L3`. A refusal by policy carries its own JSON-RPC error code (`-32010`), so a client can tell it from a malformed request.

### Bots, Resources, Merge Train, and Steering

`hc bot` manages the bots stored on this computer. The daemon ships none, so every bot is one you created:

- `hc bot create <name>` stores one bot with its own agent session, isolated workspace, and optional system prompt, agent, account, and domain; `hc bot update` merges the named fields and leaves the rest untouched; `hc bot delete <bot-id> --yes` removes the bot, its workspace, and any pending escalation it raised; `hc bot reset` reopens the conversation session while keeping its workspace files.
- `hc bot send <bot-id> <text>...` posts one message to the session the bot runs, and `hc bot escalate` raises a request a person has to answer (its note, title, question, and context are validated before they are stored).
- `hc bot escalations [--status pending|approved|rejected]` lists the escalations newest first and `hc bot decide <escalation-id> <decision> [--note <text>]` answers one.

`hc resource` reads and changes the resource budget of the daemon; every subcommand, flag, and output sample is documented under [Resource Budget and Telemetry](#resource-budget-and-telemetry-hc-resource).

`hc pr train` drives the cross-agent merge train of a base branch, the queue that rebases, tests, and lands pull requests one batch at a time: `pr train status` reports the queue with the policy it runs under, `pr train enqueue <pull-request>...` adds pull requests in the order they must land, `pr train cancel <pull-request> [--reason <text>]` withdraws one, and `pr train policy get|set` reports and changes the batch size, merge method, delete-branch-after-merge, and rebase timeout within the bounds `policy get` lists. Enqueuing, cancelling, and rewriting the policy stay on the local socket; a paired device may read the train and its policy only.

One train owns the queue of each base branch, and every Lead session on this computer enqueues into the same train (the `honeycomb_pr_train_enqueue` tool of the capability broker calls the same queue as `hc pr train enqueue`). Each pull request is expected to sit behind the current base branch and names its head SHA; the train batches pull requests whose changed files do not overlap into one worktree, verifies the required checks are green on the forge, merges them one by one, and pushes the batch to the base branch once. A pull request that is green and merges cleanly on the forge takes the fast path instead. A pull request whose head moved, whose base branch changed, that conflicts with the batch, touches files outside its declared scope, fails a required check, or was closed is rejected on its own (`head_moved`, `base_branch_mismatch`, `merge_conflict`, `scope_violation`, `checks_failed`, `pull_request_closed`) while the rest of the batch continues. When a batch lands, the train gives back the clean working copies of the tasks whose pull requests merged: an idle agent session is closed first so its directory is no longer held, a copy with uncommitted, untracked, ignored, or unpushed changes is kept, and every release publishes `session.worktree.released`. The batch size, merge method, branch cleanup, and rebase timeout are stored as the merge train policy (`--batch-size`, `--merge-method squash|merge|rebase`, `--delete-branch-after-merge`, `--rebase-timeout-seconds`).

`hc session steer <session-id> <text>... [--mode queued|in_flight|interrupt_and_resume] [--run <run-id>] [--json]` sends a message of the user into a running session without ending the conversation. `queued` (the default) holds the message until the next user turn, `in_flight` requests delivery into the running turn at the next step boundary when the agent accepts `session/steer`, and `interrupt_and_resume` cancels the current turn and resumes the same conversation with the message (which the daemon also falls back to if the agent does not report `in_flight` acceptance). `in_flight` and `interrupt_and_resume` require `--run`, the run the message must reach; a refused steer exits non-zero and prints the reason.

WorkBee also resumes after an error breakpoint. When a run fails because the model or provider returns an error (ACP `-32011`), the session records the failure and keeps its `ResumeID` and the last checkpoint written by a completed step. A Lead sends a resume message to the same task (`dispatch.send` / `send_message`), the session loads the checkpoint messages with `session/load`, and WorkBee continues in the same working copy from the step that failed instead of repeating the completed steps. `steer_task` (the steering tool of the dispatch MCP server) steers a dispatched subagent task (refusing if the user is actively working in that session) and reports the delivery mode it used in its `steer_mode` field.

## HiveWork (`hivework`)

`hivework` is the standalone pure-Go governance engine and stdio MCP server. Database resolution order is `--db`, then `$HIVEWORK_DB`, then `.hivework/hivework.db` in the working directory.

```sh
hivework status  [--db <path>] [--project <id>] [--list <n>] [--json]
hivework score   [--db <path>] [--role worker|reviewer|lead] [--model <name>] [--tags a,b] [--project <id>] [--json]
hivework search  [--db <path>] [--layer global|domain|project] [--domain <id>] [--project <id>] [--limit <n>] [--tag <t>] [--kind <k>] [--retired] [--json] <query>
hivework migrate --from-smilework <source.db> --db <target.db> [--domain <slug>] [--dry-run] [--json]
hivework mcp     [--db <path>]
hivework verify-contracts [--root <dir>] [--json]
hivework version
```

`hivework migrate` imports SmileWork databases idempotently (re-running skips already-migrated rows) and requires `--db` or `HIVEWORK_DB`.

`hivework verify-contracts` scans a worktree for project files and prints the verification contracts it suggests for them. It executes nothing and writes nothing; `--json` prints the document shape that can be saved directly:

```sh
hivework verify-contracts --root . --json > .hivework/verify-contracts.json
```

A suggested contract may carry an optional `dir` field naming the worktree relative directory its command runs in, which is what a repository holding several projects needs.

## WorkBee (`workbee`)

`workbee` runs single sandboxed worker or reviewer tasks, serves ACP or MCP over stdio, and checks sandbox and Git readiness.

```sh
workbee run    --prompt <text> [--role worker|reviewer] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--data-dir <dir>] [--work-id <id>] [--project-id <id>] [--max-steps <n>] [--time-limit <dur>] [--local-ipc] [--careful] [--json]
workbee acp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>] [--local-ipc] [--careful]
workbee mcp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>] [--local-ipc] [--careful]
workbee doctor [--json] [--data-dir <dir>]
workbee version
```

See [workbee/README.md](../workbee/README.md) for running `workbee` on its own, its environment variables, and how its commands differ from the Rust `0.6.0` CLI.

When `--data-dir` and `WORKBEE_DATA_DIR` are omitted, `workbee` derives its data layout under the user config directory (`<UserConfigDir>/workbee`). Sandbox toolchain caches live under `<data-dir>/cache/toolchains/<project>` rather than inside the project worktree (7-day TTL, 4 GiB total cap; `GOMODCACHE` and `CARGO_HOME` keep their existing locations).

`--local-ipc` is off by default and supported only in the macOS Seatbelt sandbox (Linux rejects it; Windows continues to refuse sandbox command execution). When enabled, it allows loopback TCP/UDP, Unix sockets in writable directories, and PTYs while keeping outbound network blocked; because Seatbelt's `localhost` matches all local interface addresses and inbound rules cannot be narrowed to loopback, enable `--local-ipc` only for local tests.

`--branch <name>` and `--scope <glob>` configure WorkBee's publish gate (`publishPr` and `syncBase`). `--branch` sets the head branch that `publishPr` pushes to and opens a pull request for, refusing protected branches (`main`, `master`, the remote default branch, or the PR base branch). `--scope` sets the repository-relative glob patterns enforced on all changed files (repeatable or comma-separated); `publishPr` refuses changes outside those patterns or when no `--scope` is set, and `syncBase` refuses merge conflicts outside them.

`--careful` enables careful mode on `workbee run`, `workbee acp`, and `workbee mcp`. It is off by default, and in `workbee acp` each conversation also exposes the `careful_mode` session option (`off` or `on`, category `_careful_mode`). When careful mode is on, the worker must submit a risk list (`submitRiskList`, up to 50 risks) before editing files or running non-read-only commands, prove each test-backed risk with actual fail-then-pass runner output, and pass an independent read-only review before `publishPr` commits or pushes (up to 3 rejection or failure rounds, 15 minutes and 60 steps per review). Limits: each test command must select one test in one package without cached or skipped results; binary, non-UTF-8, Git LFS, or submodule changes are refused; diffs larger than `min(256 KiB, 40% of context budget)` (256 KiB at the default 200K token window) are rejected without review; and `git` invoked indirectly by `make`, `just`, or `go run` is not seen by command-line inspection.

`workbee acp` answers `session/prompt` with the `cancelled` stop reason only for a run that was stopped. A run that fails is a JSON-RPC error (`-32011`): the message is one masked line naming the cause, and `data.reason` is `model_not_configured` (no model, no key, or a key the provider refused) or `run_failed` (anything else), with `data.runId` naming the run. A client that reads only the message can show it as it is; one that reads the reason can point at the setting to fix.

## Mobile Companion (`honeycomb-companion` and `honeycomb-mobile`)

`honeycomb-companion` runs the phone-sized (`390x844` DIP) development window on desktop or builds for iOS/Android via the `mygo` CLI:

```sh
HONEYCOMB_PAIRING_SECRET=<code> go run ./apps/mobile/cmd/honeycomb-companion [-endpoint <url>] [-device <name>] [-allow-insecure-loopback] [-render <file>] [-tab <name>] [-theme <id>] [-width <int>] [-height <int>] [-scale <float>] [-version]
```

The pairing code comes only from `HONEYCOMB_PAIRING_SECRET`, never from a flag. Leave it out to type the code in the app, or when you only render a frame.

`honeycomb-mobile` checks endpoint policies and prints headless status:

```sh
honeycomb-mobile -status [-endpoint <url>] [-allow-insecure-loopback]
```

The companion speaks to `honeycombd` over the authenticated gateway, so the daemon has to listen on a loopback address (`-addr 127.0.0.1:7727`) and the phone needs a one-time code from `hc pair [--name <device>]`. A paired device is held to the closed allow-list of `PairedDeviceMethods()` in `honeycomb/pkg/client`: it reads the read models, project files, and its own terminal, posts plain-text messages, answers permission questions and GenUI decision cards as `device:<id>`, and acknowledges notifications. Everything else stays on the local Unix socket, and `hc revoke <device-id>` ends the pairing immediately.

Package the companion for iOS or build it for the browser:

```sh
# Simulator .app: no team, no signature
bash scripts/package-companion-ios.sh --version 0.0.0-smoke --simulator

# Signed device .ipa, and an App Store Connect (TestFlight) upload
APPLE_TEAM_ID=ABCDE12345 bash scripts/package-companion-ios.sh --version 0.3.1 --build 7 --upload

# Verify the packaging script's arguments without Xcode
bash scripts/package-companion-ios_test.sh

# Static WebAssembly bundle served by honeycombd on its authenticated origin
bash scripts/build-companion-web.sh --out dist/companion-web
```

`scripts/package-companion-ios.sh` copies the package into a scratch directory and injects the version, build number, Apple team, distribution, and provisioning profile there, so the tracked `mygo.json` never carries a team ID or a profile name. `--upload` needs `MYGO_ASC_KEY_ID`, `MYGO_ASC_ISSUER_ID`, and `MYGO_ASC_KEY` (the path of the App Store Connect API key) and sends the verified `.ipa` to TestFlight.

`scripts/build-companion-web.sh` writes `index.html`, Go's `wasm_exec.js`, and the `.wasm` module to `--out` (default `dist/companion-web`). Drop the files into `<data-dir>/web` or point the daemon at them with `-web-dir <dir>`, and `honeycombd` serves them on the same origin as its authenticated API, so a phone pairs and talks to an agent at the daemon address without CORS or a second host.

See [apps/mobile/cmd/honeycomb-companion/README.md](../apps/mobile/cmd/honeycomb-companion/README.md) for iOS and Android build steps.

## Verification and Release Scripts

All standard repository checks run locally and in [`.github/workflows/ci.yml`](../.github/workflows/ci.yml):

```sh
bash scripts/check.sh                   # gofmt, go vet, 3-layer module dependency audit, hygiene, UI zero-emoji guard
bash scripts/test.sh                    # pure-Go (CGO_ENABLED=0) unit tests across all six modules
bash scripts/verify.sh                  # check + race (CGO_ENABLED=1 go test -race -timeout 30m) + isolation (GOWORK=off, all six modules) + cross-build + wasm + script-tests + host-smoke
bash scripts/release-config_test.sh     # release configuration, workflow and documentation contracts
bash scripts/release-smoke.sh           # CGO_ENABLED=0 build and version/status smoke checks for all eight release CLIs
bash scripts/release-snapshot.sh        # goreleaser check + 3-platform snapshot archives + checksums + host smoke
bash scripts/vulncheck.sh               # govulncheck across all six modules and three target platforms
bash scripts/package-companion-ios_test.sh  # companion iOS packaging script checks, no Xcode needed
bash scripts/package-studio.sh --help   # macOS Studio .app/.dmg packaging
bash scripts/build-companion-web.sh     # companion WebAssembly bundle for honeycombd -web-dir
```

Optional environment-gated real provider CLI ACP smoke tests (`honeycomb/internal/acp`):

```sh
HONEYCOMB_ACP_SMOKE=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_PROMPT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_STRICT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
```

- `HONEYCOMB_ACP_SMOKE=1`: enables `TestRealProviderCLISmoke` (`Initialize` and `NewSession`, 15-second timeout per installed provider CLI; missing binaries skip).
- `HONEYCOMB_ACP_SMOKE_PROMPT=1`: sends a short prompt after `NewSession`.
- `HONEYCOMB_ACP_SMOKE_STRICT=1`: fails instead of skipping when an installed CLI fails.

## Release Packaging and Tags

[`.goreleaser.yaml`](../.goreleaser.yaml) builds 8 `CGO_ENABLED=0` binaries (`hivework`, `workbee`, `honeycombd`, `hc`, `honeycomb-desktop`, `honeycomb-studio`, `honeycomb-mobile`, `honeycomb-companion`) across `darwin/arm64`, `linux/amd64`, and `windows/amd64` (24 `.tar.gz` archives and `honeycomb_<version>_checksums.txt`). `scripts/release-snapshot.sh` fails when the build ids in the configuration and the list it expects drift apart.

[`.github/workflows/release.yml`](../.github/workflows/release.yml) fires on a root `v*` tag push, and a maintainer can also start it by hand with `workflow_dispatch` (submodule tags `hivework/v*`, `workbee/v*`, and `honeycomb/v*` do not trigger it). A tag push runs `scripts/verify.sh` and `scripts/release-snapshot.sh`, checks that `CHANGELOG.md` carries a `## [<version>]` section, creates a draft GitHub Release via GoReleaser, and builds, signs, notarizes, and attaches the macOS `arm64` Studio `.dmg` and signed auto-update artifacts via `scripts/package-studio.sh`. The two jobs that write to the release hold `contents: write`, and each deletes the temporary keychain it created for signing when it finishes.

`workflow_dispatch` takes two inputs and uploads only the companion: `version` (required) is the companion version to send to TestFlight, for example `0.3.1`, and `build_number` (optional) is the `CFBundleVersion` of that upload, defaulting to the workflow run number. The release and Studio DMG jobs run on a tag push only, so a manual run never creates or edits a GitHub Release.
