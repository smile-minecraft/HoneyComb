#!/usr/bin/env bash
# HoneyComb full verification entry point.
#
# Usage: scripts/verify.sh [stage ...]
#
#   check        scripts/check.sh (gofmt, go vet, module rules, hygiene, UI guard)
#   race         go test -race across all six modules
#   isolation    every module builds, vets and tests with GOWORK=off
#   cross-build  CGO_ENABLED=0 builds for darwin/arm64, linux/amd64, windows/amd64
#   wasm         GOOS=js GOARCH=wasm build of the companion and the client SDK
#   script-tests the packaging script tests and the release configuration tests
#   host-smoke   CGO_ENABLED=0 build and version smoke for all eight release CLIs
#
# With no stage arguments every stage runs in order.
#
# The race detector needs cgo while tests execute; shipped binaries are always
# built with CGO_ENABLED=0.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MODULE_PREFIX="github.com/smile-minecraft/HoneyComb"

ALL_PACKAGES=(
  ./pkg/protocol/...
  ./hivework/...
  ./workbee/...
  ./honeycomb/...
  ./apps/desktop/...
  ./apps/mobile/...
)

CROSS_TARGETS=(
  darwin/arm64
  linux/amd64
  windows/amd64
)

ISOLATION_TMP=""

cleanup() {
  if [ -n "$ISOLATION_TMP" ] && [ -d "$ISOLATION_TMP" ]; then
    rm -rf "$ISOLATION_TMP"
  fi
}
trap cleanup EXIT

usage() {
  printf 'usage: scripts/verify.sh [check|race|isolation|cross-build|wasm|script-tests|host-smoke ...]\n'
}

run_check() {
  printf '\n=== check: formatting, vet, module rules, hygiene, UI guard ===\n'
  bash "$REPO_ROOT/scripts/check.sh"
}

run_race() {
  printf '\n=== test: go test -race across all six modules ===\n'
  # The slowest packages (honeycombd, studio, worktree) need more than the
  # default 10 minute timeout once the race detector is on.
  CGO_ENABLED=1 go test -race -timeout 30m "${ALL_PACKAGES[@]}"
}

run_isolation() {
  printf '\n=== isolation: standalone build, vet and test with GOWORK=off ===\n'

  local protocol_dir mod modfile
  protocol_dir="$REPO_ROOT/pkg/protocol"

  printf '  pkg/protocol (no external modules)\n'
  (
    cd "$protocol_dir"
    GOWORK=off CGO_ENABLED=0 go build ./...
    GOWORK=off CGO_ENABLED=0 go vet ./...
    GOWORK=off CGO_ENABLED=0 go test -timeout 30m ./...
  )

  # Every other module requires at least one sibling module by module path
  # only, and none of those siblings carries a published version yet, so the
  # tracked go.mod of a module cannot name it and still resolve. Link each
  # sibling through a scratch modfile instead: the standalone check then never
  # depends on a version the proxy cannot serve, and no tracked go.mod gains a
  # replace directive (scripts/check.sh fails on one).
  ISOLATION_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-isolation.XXXXXX")"
  local replaces
  for mod in hivework workbee honeycomb apps/desktop apps/mobile; do
    replaces=("${MODULE_PREFIX}/pkg/protocol")
    case "$mod" in
      honeycomb) replaces+=("${MODULE_PREFIX}/hivework" "${MODULE_PREFIX}/workbee") ;;
      apps/*) replaces+=("${MODULE_PREFIX}/honeycomb" "${MODULE_PREFIX}/hivework" "${MODULE_PREFIX}/workbee") ;;
    esac
    printf '  %s (GOWORK=off, local replace for %d sibling module(s))\n' "$mod" "${#replaces[@]}"
    modfile="$ISOLATION_TMP/${mod//\//_}.mod"
    cp "$REPO_ROOT/$mod/go.mod" "$modfile"
    if [ -f "$REPO_ROOT/$mod/go.sum" ]; then
      cp "$REPO_ROOT/$mod/go.sum" "$ISOLATION_TMP/${mod//\//_}.sum"
    fi
    (
      cd "$REPO_ROOT/$mod"
      for sibling in "${replaces[@]}"; do
        GOWORK=off go mod edit -modfile="$modfile" -replace="$sibling=$REPO_ROOT/${sibling#${MODULE_PREFIX}/}"
      done
      GOWORK=off CGO_ENABLED=0 go build -modfile="$modfile" ./...
      GOWORK=off CGO_ENABLED=0 go vet -modfile="$modfile" ./...
      # Several end-to-end tests build a fixture of their own (honeycombd, hc,
      # workbee, the console size probe) with exec.Command("go", "build", ...).
      # Those nested builds inherit GOWORK=off but never see the scratch
      # modfile, because it only exists on this command line, so a sibling
      # module would be resolved at a version the proxy cannot serve. -exec
      # wraps the test binary alone: it drops GOWORK so the nested builds
      # resolve the siblings through the repository's go.work, while the
      # build, vet and test compile above stay fully isolated.
      GOWORK=off CGO_ENABLED=0 go test -modfile="$modfile" -exec 'env -u GOWORK' -timeout 30m ./...
    )
  done

  printf '  isolation verified\n'
}

run_cross_build() {
  printf '\n=== cross-build: CGO_ENABLED=0 for darwin/arm64, linux/amd64, windows/amd64 ===\n'

  local target goos goarch
  for target in "${CROSS_TARGETS[@]}"; do
    goos="${target%%/*}"
    goarch="${target##*/}"
    printf '  building %s/%s\n' "$goos" "$goarch"
    GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go build "${ALL_PACKAGES[@]}"
  done

  printf '  cross-build verified\n'
}

run_wasm() {
  printf '\n=== wasm: GOOS=js GOARCH=wasm CGO_ENABLED=0 build ===\n'

  # The companion is served to a phone as a web bundle, so its browser build
  # has to keep compiling: the app entry point and the client SDK under it.
  GOOS=js GOARCH=wasm CGO_ENABLED=0 go build \
    ./apps/mobile/cmd/honeycomb-companion \
    ./honeycomb/pkg/client

  printf '  wasm build verified\n'
}

run_script_tests() {
  printf '\n=== script-tests: packaging script and release configuration tests ===\n'
  bash "$REPO_ROOT/scripts/package-companion-ios_test.sh"
  bash "$REPO_ROOT/scripts/release-config_test.sh"
  printf '  script tests passed\n'
}

run_host_smoke() {
  printf '\n=== host-smoke: the eight release CLIs, CGO_ENABLED=0 ===\n'
  bash "$REPO_ROOT/scripts/release-smoke.sh"
}

stages=("$@")
if [ "${#stages[@]}" -eq 0 ]; then
  stages=(check race isolation cross-build wasm script-tests host-smoke)
fi

for stage in "${stages[@]}"; do
  case "$stage" in
    check) run_check ;;
    race) run_race ;;
    isolation) run_isolation ;;
    cross-build) run_cross_build ;;
    wasm) run_wasm ;;
    script-tests) run_script_tests ;;
    host-smoke) run_host_smoke ;;
    -h|--help|help) usage; exit 0 ;;
    *) printf 'scripts/verify.sh: unknown stage %s\n' "$stage" >&2; usage >&2; exit 2 ;;
  esac
done

printf '\nscripts/verify.sh: requested stages passed\n'
