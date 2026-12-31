# Contributing to HoneyComb

HoneyComb is a pure-Go, cross-platform **Agentic Development Environment (ADE)** organized as a Go multi-module workspace (`go.work`). This document is the binding implementation standard for every module in this repository. Automated guard rails (`scripts/check.sh` and CI) enforce the mechanical rules, and reviewers reject any change that breaks the policy rules below.

## 1. Pure Go and Multi-Module Architecture

### Zero cgo

- Every module must build with `CGO_ENABLED=0`. No cgo packages, no C toolchain dependency, no platform-specific native linking in shipped binaries.
- Every module must cross-compile for `darwin/arm64`, `linux/amd64`, and `windows/amd64` from a single developer machine.
- The race detector is a test-time tool only: `go test -race` needs cgo while it runs, which never relaxes the `CGO_ENABLED=0` release requirement.

### Modules

| Module | Path | Responsibility |
| --- | --- | --- |
| Protocol | `pkg/protocol` | Shared wire and domain contracts used by every other module |
| HiveWork | `hivework` | Task, memory, and scoring governance engine; runs standalone or embedded |
| WorkBee | `workbee` | Worker and independent-reviewer execution engine; runs standalone or embedded |
| HoneyComb | `honeycomb` | `honeycombd` daemon and `hc` CLI that assemble HiveWork and WorkBee |
| Desktop app | `apps/desktop` | Native desktop ADE client |
| Mobile app | `apps/mobile` | Mobile companion client |

### Dependency direction (enforced)

Dependencies flow in one direction only. The table below is the complete allow-list; anything outside it is a defect.

| Module | May depend on | Must never depend on |
| --- | --- | --- |
| `pkg/protocol` | Go standard library only | `hivework`, `workbee`, `honeycomb`, `apps/*`, or any third-party module |
| `hivework` | `pkg/protocol` | `workbee`, `honeycomb`, `apps/*` |
| `workbee` | `pkg/protocol` | `hivework`, `honeycomb`, `apps/*` |
| `honeycomb` | `pkg/protocol`, `hivework`, `workbee` | `apps/*` |
| `apps/desktop` | `pkg/protocol`, `honeycomb/pkg/...` client contracts | `hivework`, `workbee`, `honeycomb/internal`, `honeycomb/cmd`, `apps/mobile`, SQLite drivers (`modernc.org/sqlite` or others), direct subagent execution |
| `apps/mobile` | `pkg/protocol`, `honeycomb/pkg/...` client contracts | `hivework`, `workbee`, `honeycomb/internal`, `honeycomb/cmd`, `apps/desktop`, SQLite drivers (`modernc.org/sqlite` or others), direct subagent execution |

Additional rules:

- `pkg/protocol` carries contracts only: no business logic, no storage, no orchestration, and no external or workspace module dependencies (`pkg/protocol/go.mod` must have zero `require` and `replace` directives).
- `hivework` and `workbee` are peers. Neither may import the other, directly or transitively, in production or test code. Embedding one inside the other is always an architecture bug.
- `honeycomb` is the only module allowed to wire `hivework` and `workbee` together in one process.
- `apps/*` are thin clients. They talk to `honeycombd` over the `pkg/protocol` and `honeycomb/pkg/...` client contracts and never import `hivework`, `workbee`, any `*/internal` package, or SQLite drivers, and never spawn worker subagents themselves.
- `scripts/check.sh` enforces these rules at three layers — build-tag-independent AST import inspection across every `.go` file (including `//go:build windows`, `//go:build darwin`, `//go:build tools`, `//go:build ignore`, and `*_test.go`), transitive `go list -test` graphs across `darwin/arm64`, `linux/amd64`, and `windows/amd64`, and every `require`/`replace` directive in each `go.mod` — locally and in CI. A change that slips past review still fails the build.

### Standalone submodule release guarantee

`hivework` and `workbee` are published as independent modules and are also embedded in `honeycomb`. They, and every other module of the workspace, must therefore keep building, vetting, and testing with the workspace disabled:

```sh
bash scripts/verify.sh isolation
```

- A module names a sibling module by module path, and no sibling carries a published version yet. The `isolation` stage (and the CI `standalone-isolation` job) therefore copies each `go.mod` to a scratch `-modfile`, links the siblings that module needs by local path there, and runs `go build`, `go vet`, and `go test -timeout 30m` with `GOWORK=off`. A bare `GOWORK=off go build ./...` inside a module directory stops at `missing go.sum entry for module providing package .../pkg/protocol` until `pkg/protocol` carries a published version.
- Do not add a permanent `replace` directive to a module's `go.mod` to make that command work: `scripts/check.sh` fails on one, and `go install` of a tagged module would break on it.
- The order that makes a module-scoped tag consumable from outside this repository is `pkg/protocol/v*` first, then `hivework/v*` and `workbee/v*`, then the `require` versions and `go.sum` entries of `honeycomb` and of both apps.
- A new dependency of `hivework` or `workbee` must still resolve when only `pkg/protocol` is available; anything else belongs in `honeycomb`.
- Never let a module reach into a sibling module's source tree by relative path.

## 2. Coding and Testing Standards

- **Formatting**: `gofmt` clean, no exceptions. `scripts/check.sh` fails on any unformatted file.
- **Static analysis**: `go vet` must be clean for every module. Do not silence findings; fix them.
- **Tests**: behavior changes ship with tests. Prefer table-driven tests with named subtests (`t.Run`) so failures identify the exact case.
- **Race safety**: concurrency-heavy packages must pass `go test -race`. Flaky timing tests are defects, not tolerated noise.
- **Test isolation**: every test writes only inside `t.TempDir()`. Tests must never read or write the real home directory, a developer's config directory, a shared database, another module's checkout, or the network. Shipped tests must pass on a clean CI runner with no fixtures on disk.
- **Determinism**: inject clocks, randomness, and environment lookups instead of reaching for globals; avoid `time.Sleep` as a synchronization primitive.
- **Errors**: wrap with context (`fmt.Errorf("doing x: %w", err)`), return errors upward, and never `panic` in library code.
- **No bypass markers**: linter suppression directives (`//nolint`) and skipped tests (`t.Skip`) are not allowed as a way to get a red check green. If an exception is genuinely unavoidable, explain it in the pull request description and get an explicit reviewer decision first. `scripts/check.sh` fails on any `//nolint` in non-test Go files.
- **Never weaken tests**: do not relax or delete an existing assertion to make new code pass. Fix the root cause.
- **Language**: source code, identifiers, comments, commit messages, and public documentation are written in English.
- **Scope discipline**: keep diffs minimal and on-topic. Do not reformat, rename, or delete unrelated files in the same change.

## 3. UI and Extension Standards

These apply to `apps/desktop` and `apps/mobile` and to anything they render.

- **Zero system emoji**: no system emoji characters anywhere in text/source files under `apps/desktop/**` and `apps/mobile/**` (Go, SVG, HTML, CSS, JS/TS, Swift, Kotlin, JSON, Markdown, etc.). `scripts/check.sh` blocks all Unicode emoji presentation code points, regional indicator flags (`U+1F000`–`U+1FAFF`), BMP symbol/dingbat/control/shape/star emoji code points (`U+2600`–`U+27BF`, `U+231A`–`U+23FA`, `U+25B6`/`U+25C0`, `U+2B50`/`U+2B55`, and related blocks), emoji variation selector-16 (`U+FE0F`), and keycap sequences (`U+20E3`). Use the embedded Jelly vector SVG icon set described below instead.
- **Icon set**: every glyph is an embedded Jelly vector SVG — `apps/desktop/internal/assets/svg/icons/` for Studio, `apps/mobile/internal/mobileui/assets/icons/` for the companion, both compiled in with `go:embed` — and UI packages name a semantic icon key that `apps/desktop/internal/app/icons.go` (`iconAliases`) resolves onto an asset name. No `icons.yaml` manifest is tracked in this repository: the tracked icon sources are the SVG files themselves, so adding an icon means adding the SVG, mapping its key, and letting `go test ./apps/desktop/internal/app/... ./apps/mobile/internal/mobileui/...` prove every emitted key resolves. The icon set is the full-colour Jelly vector set (geometry adapted from the MIT-licensed Made of Jelly set, with its licence text kept beside the SVGs), agent logos under `apps/desktop/internal/assets/svg/agents/` are the SVGs the official ACP Registry publishes, and neither a raster icon nor an emoji glyph stands in for one.
- **No hard-coded colors**: never write raw hex, rgb(), or named color literals in UI code. Use semantic tokens that map onto VS Code theme colors so light, dark, and high-contrast themes stay legible.
- **Extension and plugin safety**: the MCP/Skill plugin system runs with least privilege by default. Every capability (filesystem, network, process launch, agent spawn) is requested explicitly, granted per session, and revocable.
- **Workspace trust**: plugins and workspace-scoped configuration may only execute after the user has granted trust for that workspace. Untrusted workspaces must degrade gracefully rather than auto-run extensions.
- **No hidden side effects**: UI code never opens the SQLite store directly, never launches subagents itself, and never bypasses the `honeycombd` contract.

## 4. Security and Git Hygiene

- **Local-only listener**: `honeycombd` binds to a Unix domain socket (Windows serves the same unix domain sockets) or `127.0.0.1` by default. Binding any other interface requires explicit user opt-in, authentication, documentation, and security review.
- **Secrets**: never commit `.env`, tokens, private keys, cookies, or credentials. `.env.example` is the only credential-adjacent file that may be tracked.
- **Local data stays local**: databases (`*.db`, `*.sqlite*`), caches, logs, and build output are gitignored and additionally blocked by `scripts/check.sh`.
- **Internal documents stay out of Git**: design drafts, specifications, and internal notes live outside the tracked tree and are never pushed. `scripts/check.sh` rejects tracked internal-document directories and local-only files.
- **No internal identifiers**: work item IDs, session IDs, and planning numbers never appear in files, comments, branch names, commit messages, or pull request text.
- **Branching**: `main` is protected. Every change happens on a feature branch in its own isolated worktree, named with a `feat/`, `fix/`, `refactor/`, `docs/`, or `chore/` prefix, and lands through a pull request.
- **Commits and PRs**: English, Conventional Commits style, imperative and scoped (for example `feat(hivework): add task scorecard`). No AI attribution, tool signatures, or generated-by trailers.
- **Review**: a change requires an independent review from someone other than its author plus a fully green CI run before merge. Authors never review or merge their own work. Reviewers verify the dependency rules, test isolation, UI standards, and hygiene rules above rather than trusting the description.

## 5. Verification Commands

Run the same gates locally that CI runs:

```sh
bash scripts/check.sh                       # gofmt, go vet, module dependency direction, hygiene, UI zero-emoji guard
bash scripts/test.sh                        # CGO_ENABLED=0 unit tests across all six modules
bash scripts/verify.sh                      # check.sh + go test -race + GOWORK=off isolation + three-platform cross-build + wasm + script tests + host smoke
bash scripts/release-snapshot.sh            # goreleaser check + 3-platform snapshot build + checksum + host smoke check
bash scripts/release-smoke.sh               # CGO_ENABLED=0 build and version/status smoke check for all eight release CLIs
bash scripts/vulncheck.sh                   # govulncheck across all six modules and three shipped platforms
bash scripts/package-companion-ios_test.sh  # companion iOS packaging script checks (no Xcode needed)
bash scripts/release-config_test.sh         # release configuration, workflow and documentation contracts
```

Two scripts sit outside the gates above because they need a macOS host with Xcode (or the Android SDK and NDK) and never run in CI:

```sh
bash scripts/package-companion-ios.sh --version <version> [--build <n>] [--simulator] [--upload]  # Simulator .app, signed .ipa, TestFlight upload
bash scripts/build-companion-web.sh [--out <dir>]                                                # companion WebAssembly bundle for honeycombd -web-dir
```

`scripts/verify.sh` is the full release gate. Pass stage names when iterating on a single area:

| Stage | What it verifies |
| --- | --- |
| `check` | `scripts/check.sh` |
| `race` | `go test -race -timeout 30m` across all six modules |
| `isolation` | every module builds, vets, and tests with `GOWORK=off`, its siblings linked through a scratch `-modfile` |
| `cross-build` | `CGO_ENABLED=0` builds for `darwin/arm64`, `linux/amd64`, `windows/amd64` |
| `wasm` | `GOOS=js GOARCH=wasm` build of the companion and the client SDK |
| `script-tests` | `scripts/package-companion-ios_test.sh` and `scripts/release-config_test.sh` |
| `host-smoke` | `scripts/release-smoke.sh`: build and version smoke of all eight release CLIs |

`scripts/release-snapshot.sh` validates `.goreleaser.yaml`, builds a non-tagged snapshot into an isolated temporary directory (`goreleaser release --snapshot --clean --skip=publish`), verifies all 24 archives (eight binaries across three platforms) and SHA-256 checksums, and runs host smoke checks on the eight host binaries when the host matches a release platform, without creating tags or publishing a release.

`scripts/release-smoke.sh` builds all eight release CLIs (`hivework`, `workbee`, `honeycombd`, `hc`, `honeycomb-desktop`, `honeycomb-studio`, `honeycomb-mobile`, `honeycomb-companion`) with `CGO_ENABLED=0` in an isolated temporary directory and executes their version/status commands on the current host.

Optional environment-gated real provider CLI ACP smoke probes (`honeycomb/internal/acp`):

```sh
HONEYCOMB_ACP_SMOKE=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_PROMPT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_STRICT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
```

- `HONEYCOMB_ACP_SMOKE=1`: enables `TestRealProviderCLISmoke` (`Initialize` + `NewSession`, 15s timeout per installed provider CLI; missing binaries skip).
- `HONEYCOMB_ACP_SMOKE_PROMPT=1`: also sends a short `Prompt` turn.
- `HONEYCOMB_ACP_SMOKE_STRICT=1`: makes failures on installed CLIs fail (`t.Fatalf`) rather than skip.

For quick inner-loop feedback while developing a single module:

```sh
go vet ./pkg/protocol/... ./hivework/... ./workbee/... ./honeycomb/... ./apps/desktop/... ./apps/mobile/...
go test ./pkg/protocol/... ./hivework/... ./workbee/... ./honeycomb/... ./apps/desktop/... ./apps/mobile/...
```

CI (`.github/workflows/ci.yml`) runs eleven jobs on every push to `main` and every pull request targeting `main`: `check`, `test` (`-race`, all modules), `test-windows` (`windows-latest`, `CGO_ENABLED=0`), `script-tests` (`scripts/package-companion-ios_test.sh` and `scripts/test.sh`), `standalone-isolation`, `cross-build` (matrix across `darwin/arm64`, `linux/amd64`, and `windows/amd64`), `wasm` (`js/wasm` build of the companion and the client SDK), `vulnerabilities`, `release-snapshot`, `studio-package-smoke` (`macos-latest`, ad-hoc signed Studio package), and `host-smoke` (matrix across `ubuntu-latest`, `macos-latest`, and `windows-latest` running `bash scripts/release-smoke.sh`). `vulnerabilities` is the one job the weekly `schedule` run executes, because a known vulnerability can land in the database while the tree stands still. Four of those jobs have no stage of `scripts/verify.sh`: `test-windows` needs a Windows runner, `studio-package-smoke` needs a macOS runner with `scripts/package-studio.sh --adhoc`, `vulnerabilities` needs the vulnerability database over the network (`scripts/vulncheck.sh`), and `release-snapshot` needs GoReleaser installed (`scripts/release-snapshot.sh`). Every other job maps to a stage listed above. Merge only when every job is green. Branch protection on `main` requires a pull request review from someone other than the author plus every job of `.github/workflows/ci.yml` on the latest commit; that workflow file is the source of truth for the job list, so a job added there is expected to be green before merge.

## 6. Release Process

- **Tag-triggered draft workflow (`.github/workflows/release.yml`)**: a root `v*` tag push runs every job. A maintainer can also start the workflow by hand with `workflow_dispatch`, whose inputs are `version` (required, the companion version to send to TestFlight) and `build_number` (optional, the `CFBundleVersion`, defaulting to the run number); a manual run uploads the companion only, because the release and Studio DMG jobs run on a tag push alone. Module-scoped tags (`hivework/v*`, `workbee/v*`, `honeycomb/v*`) do not trigger this workflow.
- **Least-privilege permissions**: the workflow defaults to `contents: read`, granting `contents: write` only to the release and Studio DMG jobs. Each macOS job that creates a temporary keychain (`studio-dmg` and `companion-ios`) deletes it and restores the login keychain search list in a final `if: always()` step, so a finished job can no longer sign.
- **Mandatory release gates**: `.github/workflows/release.yml` runs `bash scripts/verify.sh` and `bash scripts/release-snapshot.sh` before executing `goreleaser release --clean`.
- **Draft-only creation & manual approval**: GoReleaser creates a **draft** GitHub Release containing the 24 `.tar.gz` archives (eight binaries across `darwin/arm64`, `linux/amd64`, and `windows/amd64`) and `honeycomb_<version>_checksums.txt`. On macOS `arm64`, the `studio-dmg` job runs `scripts/package-studio.sh --notarize --require-update` to attach the signed and notarized `.dmg`, signed update archive, and `update-darwin-arm64.json`, updating `honeycomb_<version>_checksums.txt`. Pushing release tags and publishing a draft release are external actions that require explicit authorization and manual review of the draft artifacts before publishing.

### Pre-Release Checklist

1. `main` CI is green across every job, including `studio-package-smoke` and the `host-smoke` matrix (`ubuntu-latest`, `macos-latest`, `windows-latest`).
2. `bash scripts/verify.sh` passes locally (`check`, `race`, `isolation`, `cross-build`).
3. `bash scripts/release-snapshot.sh` and `bash scripts/vulncheck.sh` pass locally.
4. `CHANGELOG.md`, `README.md`, `README.zh-TW.md`, and `docs/cli.md` are up to date and aligned with current verification scope and known limitations.
5. After pushing the approved root `v*` tag, inspect the generated **draft** GitHub Release to verify all 24 `.tar.gz` archives, the signed macOS Studio `.dmg` and update manifest, `honeycomb_<version>_checksums.txt`, and rendered release notes before publishing.

## 7. Changing This Document

These standards are part of the product contract. Changes go through the same feature-branch, review, and green-CI path as code, and must keep `scripts/check.sh` and `.github/workflows/ci.yml` aligned with the rules written here.
