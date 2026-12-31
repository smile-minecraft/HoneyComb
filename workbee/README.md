# WorkBee (`workbee`)

WorkBee is the sandboxed worker and reviewer agent of HoneyComb. It is written in
pure Go with `CGO_ENABLED=0`, runs one task at a time inside a Git worktree
under its sandbox, serves the Agent Client Protocol (ACP) and MCP over stdio,
and checks its own sandbox and Git readiness.

The module lives in `workbee/` of the HoneyComb repository. It is a peer of
`hivework`: neither module imports the other, and both depend on `pkg/protocol`
alone.

## Build from a checkout

```sh
CGO_ENABLED=0 go build -trimpath -buildvcs=false ./workbee/cmd/workbee
```

A release build names its version so `workbee version` reports it:

```sh
CGO_ENABLED=0 go build -trimpath -buildvcs=false \
  -ldflags "-X main.version=<version>" -o workbee ./workbee/cmd/workbee
```

## Build without the workspace

`workbee/go.mod` requires `github.com/smile-minecraft/HoneyComb/pkg/protocol v0.0.0` by module
path, and that module carries no published version yet. `workbee/go.mod`
deliberately holds no `replace` directive (`scripts/check.sh` fails on one), so
`GOWORK=off go build ./...` inside `workbee/` stops at the missing version with
`missing go.sum entry for module providing package`. Link the sibling module
through a scratch modfile instead:

```sh
tmp="$(mktemp -d)"
cp workbee/go.mod "$tmp/workbee.mod"
cp workbee/go.sum "$tmp/workbee.sum"
cd workbee
GOWORK=off go mod edit -modfile="$tmp/workbee.mod" \
  -replace=github.com/smile-minecraft/HoneyComb/pkg/protocol="$PWD/../pkg/protocol"
GOWORK=off CGO_ENABLED=0 go build -modfile="$tmp/workbee.mod" ./...
GOWORK=off CGO_ENABLED=0 go vet -modfile="$tmp/workbee.mod" ./...
GOWORK=off CGO_ENABLED=0 go test -modfile="$tmp/workbee.mod" -timeout 30m ./...
```

`bash scripts/verify.sh isolation` runs exactly this for `workbee` and for every
other module of the workspace. `go install` of the module from a proxy becomes
possible once `pkg/protocol` carries a published version; see
[CONTRIBUTING.md](../CONTRIBUTING.md) for the order in which module-scoped tags
can be published.

## Commands

```sh
workbee run    --prompt <text> [--role worker|reviewer] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--data-dir <dir>] [--work-id <id>] [--project-id <id>] [--max-steps <n>] [--time-limit <dur>] [--local-ipc] [--careful] [--json]
workbee acp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>] [--local-ipc] [--careful]
workbee mcp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>] [--local-ipc] [--careful]
workbee doctor [--json] [--data-dir <dir>]
workbee version
```

`workbee version` prints the build version and the protocol version, for example
`workbee 0.6.0 (protocol 0.1.0)`, and exits `0`. `workbee --version` is not a
flag of this CLI: an unknown command exits `2` and prints the usage on stderr.
`docs/cli.md` holds the flags of every command and the detail of each one.

### How this differs from the Rust `0.6.0` CLI

A `workbee` binary of the Rust line may also be on the same machine. Its
command set is smaller and its entry point is different:

| Invocation | Go `workbee` | Rust `workbee` `0.6.0` |
| --- | --- | --- |
| `workbee version` | Prints the version | Unrecognized subcommand, exit `2` |
| `workbee acp` | Serves ACP over stdio | Unrecognized subcommand, exit `2` |
| no arguments | Usage on stderr, exit `2` | Serves ACP over stdio |
| Subcommands | `run`, `acp`, `mcp`, `doctor`, `version` | `mcp`, `status`, `ps`, `run`, `cancel`, `logs`, `broker`, `config`, `worktrees`, `transcripts`, `inspect`, `usage`, `init`, `connect`, `doctor`, `gc`, `bench`, `completions` |

Both print `0.6.0` when no version is injected, so a version string on its own
does not tell the two apart; `workbee version` succeeding does. `honeycombd`
starts an agent with `workbee acp`, so it needs this Go build (or a Rust build
that accepts `acp`).

## Environment

| Variable | Meaning |
| --- | --- |
| `WORKBEE_DATA_DIR` | Data directory; `--data-dir` wins over it, and without both `workbee` uses `<UserConfigDir>/workbee` |
| `WORKBEE_MODEL` | Model to run when `--model` is absent |
| `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL` | Credential and optional endpoint of the `anthropic` provider |
| `OPENAI_API_KEY`, `OPENAI_BASE_URL` | Credential and optional endpoint of the `openai` provider |
| `GEMINI_API_KEY`, `GEMINI_BASE_URL` | Credential and optional endpoint of the `gemini` provider |

`workbee doctor` reports which of those it can see, together with the sandbox
and Git readiness of the machine, and exits `1` when one of them fails.

## Licence

MIT, the same as the rest of HoneyComb. See [LICENSE](../LICENSE).
