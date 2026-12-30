# HoneyComb Resource Architecture: Throttling and Shared Caches

HoneyComb is built to run many coding agents at the same time on one computer. A swarm of sixteen to thirty-two conversations is only affordable if a shared resource is held once per machine instead of once per agent, and if the work that is expensive (a compiler, a test suite, an upstream MCP server, an agent process) is throttled before the machine runs out of memory, cores, or disk.

This document describes the six mechanisms `honeycombd` implements for that, the machine-wide policy that bounds them, and the source of each. It is a map of the code as it stands, not a roadmap: every field, default, and file name below can be read in the packages it names.

## Design Rules

- One copy per computer: one upstream MCP connection pool, one loopback MCP endpoint, one toolchain cache, one heavy-execution gate, one WorkBee broker.
- Throttle, never fail: a busy machine makes work wait or makes a resting process let go; it does not cut a turn in half.
- Nothing of the user is rewritten: shared caches live below the data directory, and the home directory and project folder of the user are read only.
- One policy: every mechanism is retuned from a single budget that `hc resource budget` reads and writes, and a change applies to the running daemon without a restart.

## 1. One Machine-Wide Budget

The policy is `protocol.ResourceBudgetPolicy` (`pkg/protocol/resource_policy.go`). It is stored in `<data-dir>/settings.json`, validated by `ResourceBudgetPolicy.Validate`, and applied by the resource governor (`honeycomb/cmd/honeycombd/resource_governor.go`).

| Field | JSON key | Default | Bounds | Enforced by |
| --- | --- | --- | --- | --- |
| `upstream-mcp-idle-seconds` | `upstreamMcpIdleSeconds` | `300` | 1 to 86400 | `capbroker.Pool.SetIdleTTL` and the governor walk |
| `max-tool-result-bytes` | `maxToolResultBytes` | `32768` | 1 to 1048576 | `capbroker.Firewall.SetMaxToolResultBytes` with the spill directory |
| `lead-idle-seconds` | `leadIdleSeconds` | `600` | 1 to 86400 | the `IdleTimeout` of a lead session launch |
| `subagent-idle-seconds` | `subagentIdleSeconds` | `30` | 1 to 86400 | the `IdleTimeout` of a subagent session launch |
| `ephemeral-idle-seconds` | `ephemeralIdleSeconds` | `10` | 1 to 86400 | the `IdleTimeout` of a single-turn dispatched task |
| `global-heavy-exec-slots` | `globalHeavyExecSlots` | `4` | 1 to 32 | `execgate.Gate.SetLimit` |
| `toolchain-jobs-per-agent` | `toolchainJobsPerAgent` | `2` | 1 to 16 | the `toolcacheenv` job throttle overlay |
| `min-free-memory-ratio` | `minFreeMemoryRatio` | `0.15` | 0.05 to 0.50 | `execgate.Gate.SetMemoryCheck` and the LRU eviction of resting agents |
| `clean-worktree-ttl-seconds` | `cleanWorktreeTtlSeconds` | `120` | 1 to 86400 | the worktree reaper of the governor |
| `share-toolchain-cache` | `shareToolchainCache` | `true` | on or off | `toolcacheenv.Prepare` (`ShareBuildCaches`) |
| `prefer-http-virtual-mcp` | `preferHttpVirtualMcp` | `true` | on or off | the loopback HTTP virtual MCP listener |
| `in-process-workbee` | `inProcessWorkBee` | `true` | on or off | the embedded WorkBee bridge |

Every numeric field treats `0` as "use the default", so `hc resource budget set` can restore one field without restating the others. The three switches are optional booleans: an omitted key means the default (`true`), and an explicit `false` is stored as `false`.

`resource.budget.set` refuses a budget that `Validate` rejects, stores the accepted one in `settings.json`, hands it to the pieces that enforce it, and publishes `resource.budget.changed` so an open shell updates its view. `resourceGovernor.setPolicy` applies the new budget to the pool, the firewall, the heavy-execution gate, and the loopback HTTP listener at once; the launch-time settings (idle tiers, toolchain overlay) are read from the budget on every launch, so they follow without further wiring.

## 2. One Shared Capability Pool, and Two Ways to Reach It

### 2.1 The pool

`honeycomb/internal/capbroker` owns one shared connection pool (`capbroker.Pool`) to every configured upstream MCP server of the daemon. `Pool.Acquire` hands ten concurrent sessions the same live upstream instance; a session never launches an upstream of its own. Each session instead receives its own short-lived virtual MCP endpoint, authenticated by a session token and filtered by the capability firewall: a tool the session may not see is absent from `tools/list`, and a tool the session may not run is refused in `tools/call` whatever the prompt said.

### 2.2 Idle sleep

The pool sleeps an upstream that nobody used:

- `WithIdleTTL` / `Pool.SetIdleTTL` set the idle timeout from `upstream-mcp-idle-seconds`.
- `Pool.EvictIdle` closes the upstream of every server unused for at least the timeout and returns how many connections it closed. A connection with a request in flight (`ListTools`, `CallTool`, `Ping`) is never closed, so a call that outlives the timeout still completes on its original upstream.
- `knownTools` remembers the last tool list an upstream reported. A sleeping entry keeps answering `tools/list` from it without relaunching the upstream; the next `tools/call` wakes the server again through `Acquire`.
- `Pool.ActiveCount` reports how many pooled servers hold a live connection, so `Names()` minus `ActiveCount()` is how many upstreams are asleep.

The governor calls `EvictIdle` on every tick (see [4.3](#43-lru-eviction-under-low-memory)).

### 2.3 Two tracks for the virtual MCP endpoint

A session reaches the broker in one of two forms, and the daemon picks per launch:

**Track A: one loopback HTTP virtual MCP (preferred).** When `prefer-http-virtual-mcp` is on, `startVirtualMCPHTTP` serves the daemon's `capbroker.VirtualMCP` handler through `honeycomb/internal/mcphttp`:

- The listener is locked to a loopback IP (`127.0.0.1` or `::1`) on a port the kernel picks, so two daemons of one machine never collide and nothing is exposed to the network. A wildcard, LAN, or public address is refused before anything is bound (`mcphttp.ErrNonLoopbackAddr`).
- Every request that carries a browser `Origin` header is refused, so a page in a local browser cannot probe the random port cross-site. Header reads are bounded by `readHeaderTimeout`, and one JSON-RPC request body is capped at 1 MiB.
- The session's MCP server spec carries the URL and an empty command, which is what tells the agent to open the URL and start no bridge process at all.

**Track B: the stdio bridge (fallback).** `honeycomb-cap` is `honeycombd mcp-cap`, a stdio bridge that passes every call to the daemon over its Unix socket. The daemon gives it `HONEYCOMB_CAP_TOKEN` and `HONEYCOMB_CAP_SOCKET` through the agent's environment rather than its arguments, so the token is not readable in the process list, and no port is opened for it. This is what a session uses when `prefer-http-virtual-mcp` is off, and what an agent falls back to when its handshake says it takes no MCP server over HTTP: `acp.WithMCPStdioFallback` registers the stdio spec, and `Client.effectiveMCPServers` swaps it in only after the handshake reported `MCPCapabilities.HTTP` to be false. A provider that has not handshaken yet keeps the configuration as declared.

The HTTP endpoint is offered only to a launch whose environment already carries the session token, because a fallback registered once per daemon carries no token of its own. Every other launch keeps the stdio bridge spec, with its token, that it always had.

### 2.4 Removing the second copy of an upstream in an isolated account

An isolated agent account keeps its own MCP configuration, so an account of a machine whose servers were imported into the capability pool ends up naming each server twice: once in the pool, which runs it for every session, and once in the account's settings folder, which makes the agent start a second copy of the same server with a second copy of its memory. `accountcap.PruneDuplicateAccountMCPs` (`honeycomb/internal/accountcap/managed_mcp.go`) reads the configuration files of one isolated account (JSON and TOML alike), drops only the entries whose name is a server the pool already runs for that account, and writes the file back with everything else as it was. The names the daemon itself writes (`honeycomb`, `honeycomb-cap`, `honeycomb-dispatch`) are never pruned, a folder that holds no duplicate is not written to at all, and a file that cannot be pruned without guessing (`ErrAccountMCPMalformed`) is left alone so the account still runs.

## 3. One Shared Toolchain Cache and Copy-on-Write Dependency Warm-Up

### 3.1 The shared cache

A session that works in its own Git worktree has no build cache of its own, so every agent would download and compile the same dependency again. `honeycomb/internal/toolcacheenv` removes that:

- `toolcacheenv.Prepare` derives one cache layout per repository from the main checkout the worktree belongs to (found through `WorkingDir/.git` and its `commondir`), so the main checkout and every linked worktree of one repository share one cache. The cache root is `<data-dir>/toolcache`, and the per-repository folder name carries a hash of the repository path, so two repositories with the same folder name never share one cache.
- Each repository cache holds one leaf per toolchain family, and the returned overlay points the matching variable at it: `GOCACHE`, `CARGO_TARGET_DIR`, `XDG_CACHE_HOME`, `npm_config_cache`, `pnpm_config_store_dir`, `pnpm_config_cache_dir`, `YARN_CACHE_FOLDER`, `BUN_INSTALL_CACHE_DIR`, `PIP_CACHE_DIR`, `UV_CACHE_DIR`, `RUFF_CACHE_DIR`, `MYPY_CACHE_DIR`, and `GRADLE_USER_HOME`.
- `GOMODCACHE` and `CARGO_HOME` are deliberately absent: those hold downloaded dependencies and stay where the host configured them.
- Each per-repository cache directory is created with `0700` and carries a marker file; the cache root and every leaf directory must be real directories (not symlinks or files), or the cache path is refused.
- Nothing is written into the working directory, the project root, or the repository, and a cache root that overlaps any of them is skipped so the overlay carries the job throttle alone.
- `toolcacheenv.Apply` merges the overlay into a launch environment without overwriting a variable the caller, the user, or the agent already set to a non-empty value.
- `toolcacheenv.Prune` reclaims a shared cache by age and total size. It is available to a host that wants to schedule it; `honeycombd` does not schedule it.

The overlay is applied only to a launch whose folder is a working copy a swarm handed out (`Daemon.toolCacheOverlay`). An agent that works in the project folder of the user keeps the toolchain the user set up, and a folder that belongs to no repository is left alone.

### 3.2 Bounded parallelism per agent

`toolchain-jobs-per-agent` becomes an environment overlay of its own: `GOMAXPROCS`, `CARGO_BUILD_JOBS`, and `CMAKE_BUILD_PARALLEL_LEVEL` are all set to the budgeted job count. A swarm of agents therefore compiles with `N` jobs each instead of `N` jobs times the core count each. `ShareBuildCaches: false` returns this throttle alone and writes no cache.

### 3.3 Copy-on-write dependency warm-up

`sessionworktree.WarmDependencies` (`honeycomb/internal/sessionworktree/warm.go`) fills a new working copy with the dependency folders of the project folder, `node_modules` and `.venv` by default:

- The folder is cloned copy-on-write, never copied: APFS `clonefile` on macOS (`cow_darwin.go`) and a reflink per file on Linux (`cow_linux.go`). No byte of a dependency is read, written, or counted twice until something in either tree changes.
- A folder is cloned only when the project folder holds a folder of its own by that name, the working copy holds none yet, and Git ignores it in the working copy, so the copy stays as clean as Git left it. A link, a file, or a name that leaves the tree is skipped.
- A file system that cannot clone a file without writing every byte (`errCloneUnsupported`) stops the clone and takes back the part written so far; the folder is reported in `WarmReport.Skipped` instead of costing a second full copy of every dependency.
- The warm-up runs when a session receives its working copy (`honeycomb/cmd/honeycombd/sessionworktree.go`) and a failure is logged, never fatal: the copy is complete without it.

## 4. WorkBee Inside the Process, and Resting Agents Let Go

### 4.1 Zero-process WorkBee

`honeycomb/internal/embeddedbee` runs WorkBee ACP conversations inside `honeycombd`. Spawning one `workbee` child process per conversation gives every conversation its own pool of model connections, file cache, concurrency window, and exit gate, which is what makes sixteen to thirty-two conversations expensive. The bridge keeps the same ACP surface, the same session snapshots, and the same `session/load` resume, and serves every conversation from the one `swarm.Broker` the daemon already owns:

- `embeddedbee.Bridge` wraps one shared broker and one shared data directory; `OpenStream` starts one lightweight ACP server goroutine per conversation on an in-memory full-duplex pipe pair, so no OS process is spawned.
- Every conversation still carries its own working directory, model, MCP servers, and run policy, which travel as the run defaults of that stream.
- Session snapshots live under `<data-dir>/workbee/sessions`, so a conversation survives the stream that opened it.
- Closing a stream stops its server and releases every goroutine it started without touching the conversations on the same broker.

The daemon uses the bridge when `in-process-workbee` is on **and** no `workbee` executable is installed (`Daemon.workBeeRunsInProcess`). An installed WorkBee is what an operator put on the machine, so it is what runs; a WorkBee executable that appears after the daemon booted is started as the child process it is, with a three-second grace before it is killed.

### 4.2 Tiered idle timeouts

How long the agent process of a session may rest before it is let go follows from the place of that session in the dispatch tree (`Daemon.idleTimeoutFor`, handed to `agentsession.Launch.IdleTimeout`):

| Session | Tier | Default |
| --- | --- | --- |
| A conversation the user opened (no parent) | `lead-idle-seconds` | 600 s |
| A dispatched subagent that has taken a follow-up prompt | `subagent-idle-seconds` | 30 s |
| A single-turn dispatched task (at most one prompt and one reply) | `ephemeral-idle-seconds` | 10 s |

A task that was handed out for one answer therefore releases its process quickly, while the conversation the person is writing in keeps its process longest.

### 4.3 LRU eviction under low memory

The resource governor walks over what the daemon holds every 20 seconds (`governorTick`). One pass is:

1. `Pool.EvictIdle` puts unused upstream MCP connections to sleep.
2. If the machine is below its memory low-water mark, `agentsession.Manager.EvictIdleLRU` lets the agent processes of up to two resting sessions go (`governorEvictPerTick`), the one that has been quiet longest first.
3. Clean working copies of subagents are given back (see [6](#6-read-only-tasks-without-a-working-copy-and-clean-copies-taken-back)).

The memory low-water mark is `memoryLow()`: free memory divided by total memory below `min-free-memory-ratio`. Total memory is read once per boot without cgo, from `/proc/meminfo` `MemTotal` on Linux and `/usr/sbin/sysctl -n hw.memsize` on macOS. A platform that answers neither (`errTotalMemoryUnknown`, which is Windows) never reports low memory: heavy work is not deferred on a guess.

Eviction only asks a session with nothing to lose to let its process go: its agent rests, no message waits behind the turn, no question of the agent is open, no caller wants the conversation to start over, and a process is really there. Nothing of the conversation goes with it: the stored transcript and the session id the provider knows the conversation by stay, so the next message picks the conversation up again through `session/load` where the agent can, and by a briefing from the transcript where it cannot.

## 5. One Global Gate for Heavy Commands

`honeycomb/internal/execgate` bounds how many heavy commands may run at the same time across every agent and worker of one daemon. A compile, a test suite, or a server-side verification takes a slot before it starts:

- `execgate.Gate` admits at most `global-heavy-exec-slots` jobs at once and can be retuned at runtime with `SetLimit`. Waiters are served in arrival order through a ticket queue, so no caller starves, and a caller whose context ends stops waiting and gives up its place (`ErrCanceled`).
- `Snapshot` reports capacity, occupancy, peak, queue depth, slots handed out, total and longest queue wait, and how many acquisitions the memory guard held back, so a saturated host shows up as a rising queue wait instead of a silent slowdown.
- `SetMemoryCheck` installs the governor's `memoryLow` probe. While it reports a low-water state the gate keeps exactly one baseline slot open: the first heavy job still runs, and every additional concurrent job waits until the pressure clears. The baseline slot is what keeps a single verification from deadlocking on a host that is already short of memory.

`hivework_verify_run` is the tool that puts an agent's verification behind this gate. `capbroker.RegisterVerifyTool(firewall, engine, gate)` installs it on the capability firewall, and every call is wrapped by three guards: the tool is registered as a write tool, so a read-only role never reaches it; the work item must belong to the project of the calling session; and the run must hold a slot of the daemon-wide gate. A swarm of agents verifying at the same time queues instead of starting a compile and test run each.

The gate bounds the heavy commands that go through it. A command an agent runs in its own shell is bounded by the per-agent job throttle and the idle timeouts, not by the gate.

## 6. Read-Only Tasks Without a Working Copy, and Clean Copies Taken Back

### 6.1 A read-only task costs no working copy

A swarm task that was planned for reading alone is marked before its first message (`Daemon.markReadOnlySession`, called from the swarm dispatcher). Its agent then works where the conversation it belongs to works, with `agentsession.Launch.ReadOnly` set, and no Git worktree, branch, or disk copy is created for it. The session turns down every permission it would need to write without asking the person, so a read-only task changes nothing while costing nothing. The mark has to be there before the first message, because that message is what starts the agent of the task: a task that only reads starts read-only, and nothing of it can be changed afterwards.

### 6.2 Clean subagent copies are given back

The governor reaps the working copies of subagent sessions that are done with (`resourceGovernor.reapWorktrees`). A copy is taken back only when all of this holds:

- The session is a child of another conversation (`ParentID` is set), is not busy in the agent manager, and has no terminal of this computer sitting in it.
- It owns the copy itself; a copy shared with another conversation is left alone.
- The clean worktree time to live of the budget has passed since the session was last updated (`clean-worktree-ttl-seconds`).
- The recorded path is still the path of that session.
- The copy holds nothing: no change no commit holds, no file Git does not follow, no ignored file such as a `.env`, and no commit that no remote branch has. Ignored files count with the dirty ones, because a `.env` that no commit holds is work that deleting the copy would lose.

The branch of a copy that is given back is dropped only while it still points at the commit that was judged safe. The record of the session keeps naming its copy: a copy that is gone is a state the daemon already knows, and the agent of that session then refuses to start instead of falling back to the folder of the user, which is the one thing a conversation opened for a copy of its own must never do.

The count of copies given back since the daemon booted is reported as `reaped worktrees` by `hc resource status`.

## 7. Broker Output Truncation with Spill Files

A single tool result can be megabytes of text that then sits in the context window of an agent for the rest of its turn. The capability firewall bounds it (`honeycomb/internal/capbroker/spill.go`):

- `max-tool-result-bytes` (default 32 KiB, ceiling 1 MiB) is the largest text the broker forwards. A result that fits is returned unchanged.
- A larger result is rewritten as a UTF-8 safe head (60% of the budget), a truncation notice, and a UTF-8 safe tail (30% of the budget), so the agent still sees the beginning and the end of what it asked for.
- The complete text is written to a `0600` file in `<data-dir>/tmp/cap-spill` (the directory itself is `0700`), written to a temporary `.honeycomb-tool-output-*.tmp` file and renamed into place, and the truncation notice names the file so the agent can read the part that was left out with a file tool.
- Only the broker's own files are pruned, and only after 24 hours: the next spill into a directory removes the spill files and leftover temporary files older than that.
- `honeycomb_skill_load` is exempt: handing back a complete skill body is its whole point.

The spill directory lives inside the data directory of the boot, never in a folder of the user.

## 8. Observing and Tuning

`hc resource` is the surface for all of it (see [docs/cli.md](./cli.md) for every flag and output sample):

- `hc resource status` reports what the daemon observes right now — live agent processes, embedded WorkBee sessions, the loopback HTTP virtual MCP address, pooled and healthy MCP servers, exec gate occupancy and queue depth, free memory, whether the memory low-water mark is crossed, and how many worktrees have been reaped — together with the budget it throttles under.
- `hc resource budget get` prints the active policy with the bounds every field is validated against.
- `hc resource budget set` merges the named fields into the stored policy and applies it live; `hc resource budget reset` restores the defaults, so every optimization is back on and every numeric budget is back at its default.

The governor logs each pass that changed something: idle upstream connections that went to sleep, resting agents that were let go, and the working copy of a subagent that was taken back.

## Source Map

| File | Role |
| --- | --- |
| `pkg/protocol/resource_policy.go` | Budget fields, defaults, bounds, normalization, and validation |
| `honeycomb/cmd/honeycombd/resource_governor.go` | Governor walk, budget application, status telemetry, worktree reaping, idle tiers, embedded WorkBee wiring, loopback HTTP lifecycle |
| `honeycomb/internal/capbroker/pool.go`, `pool_idle.go` | Shared upstream connection pool and idle sleep |
| `honeycomb/internal/capbroker/virtual_mcp.go`, `firewall.go` | Per-session virtual MCP endpoint and capability firewall |
| `honeycomb/internal/capbroker/spill.go` | Tool result truncation and spill files |
| `honeycomb/internal/capbroker/verify_tool.go` | `hivework_verify_run` behind the heavy-execution gate |
| `honeycomb/internal/mcphttp/server.go` | Loopback-only HTTP listener for the virtual MCP |
| `honeycomb/internal/acp/mcp_negotiate.go` | HTTP to stdio fallback after the ACP handshake |
| `honeycomb/internal/accountcap/managed_mcp.go` | Removal of duplicate upstream entries in isolated accounts |
| `honeycomb/internal/toolcacheenv/toolcacheenv.go` | Shared per-repository toolchain cache and job throttle |
| `honeycomb/internal/sessionworktree/warm.go`, `cow_*.go` | Copy-on-write dependency warm-up of a new working copy |
| `honeycomb/internal/embeddedbee/bridge.go` | WorkBee ACP conversations inside the daemon process |
| `honeycomb/internal/agentsession/evict.go` | LRU eviction of resting agent processes |
| `honeycomb/internal/execgate/gate.go` | Daemon-wide heavy-execution gate with a memory guard |
| `honeycomb/cmd/hc/resource.go` | `hc resource status` and `hc resource budget` commands |

## What This Does Not Do

- It does not kill a session mid-turn. Memory pressure only lets resting processes go and holds heavy work back.
- It does not bound a command an agent starts in its own shell. Only `hivework_verify_run` takes a slot of the heavy-execution gate.
- It does not schedule the pruning of the shared toolchain cache. `toolcacheenv.Prune` exists for a host that wants to, and WorkBee prunes its own sandbox toolchain caches by age and size.
- It does not report a memory low-water state on a platform whose total memory it cannot read without cgo. There, the LRU eviction and the gate's memory guard stay idle, and every other mechanism is unchanged.
- It does not move a read-only dependency cache such as `GOMODCACHE` or `CARGO_HOME`, and it never writes into the home directory or the project folder of the user.
