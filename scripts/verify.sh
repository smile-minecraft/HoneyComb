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
#   script-tests the packaging script tests, the release configuration tests
#                and the development loop tests
#   host-smoke   CGO_ENABLED=0 build and version smoke for all eight release CLIs
#
# The dev loop itself lives in scripts/dev-verify.sh (packages a change affects),
# scripts/dev-verify_test.sh (its tests) and scripts/dev-watch.sh (rebuild on
# change against an isolated scratch data directory).
#
# With no stage arguments every stage runs in order.
#
# The race detector needs cgo while tests execute; shipped binaries are always
# built with CGO_ENABLED=0.
#
# Stages stay callable one by one: scripts/verify.sh wasm runs only the wasm
# build. isolation, cross-build and wasm are independent of each other and of
# the test runs, so a run that asks for several of them - including the full run
# - starts them at the same time and prints their output in the order they were
# asked for. The race stage never joins that group: the detector needs several
# times the memory of a plain test run, so it keeps the machine to itself and
# runs one stage at a time around it. Set VERIFY_PARALLEL=0 to run every stage
# one after another, which is what a small CI runner may want.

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

# Scratch space of this run. Every temporary file of every stage lives below it,
# including the scratch modfiles of the isolation stage and the per stage logs of
# a parallel batch, so one trap removes all of them however the run ends.
VERIFY_TMP=""

cleanup() {
  if [ -n "$VERIFY_TMP" ] && [ -d "$VERIFY_TMP" ]; then
    rm -rf "$VERIFY_TMP"
  fi
}
trap cleanup EXIT

usage() {
  printf 'usage: scripts/verify.sh [check|race|isolation|cross-build|wasm|script-tests|host-smoke ...]\n'
}

is_parallel_stage() {
  case "$1" in
    isolation|cross-build|wasm) return 0 ;;
    *) return 1 ;;
  esac
}

run_check() {
  printf '\n=== check: formatting, vet, module rules, hygiene, UI guard ===\n'
  bash "$REPO_ROOT/scripts/check.sh"
}

run_race() {
  # The race detector stands alone on purpose: it multiplies the memory of the
  # test binaries and the packages they load, so it never shares the machine
  # with another build or test stage.
  printf '\n=== test: go test -race across all six modules ===\n'
  # The slowest packages (honeycombd, studio, worktree) need more than the
  # default 10 minute timeout once the race detector is on.
  CGO_ENABLED=1 go test -race -timeout 30m "${ALL_PACKAGES[@]}"
}

run_isolation() {
  printf '\n=== isolation: standalone build, vet and test with GOWORK=off ===\n'

  local protocol_dir mod modfile scratch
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
  scratch="$VERIFY_TMP/isolation"
  mkdir -p "$scratch"
  local replaces
  for mod in hivework workbee honeycomb apps/desktop apps/mobile; do
    replaces=("${MODULE_PREFIX}/pkg/protocol")
    case "$mod" in
      honeycomb) replaces+=("${MODULE_PREFIX}/hivework" "${MODULE_PREFIX}/workbee") ;;
      apps/*) replaces+=("${MODULE_PREFIX}/honeycomb" "${MODULE_PREFIX}/hivework" "${MODULE_PREFIX}/workbee") ;;
    esac
    printf '  %s (GOWORK=off, local replace for %d sibling module(s))\n' "$mod" "${#replaces[@]}"
    modfile="$scratch/${mod//\//_}.mod"
    cp "$REPO_ROOT/$mod/go.mod" "$modfile"
    if [ -f "$REPO_ROOT/$mod/go.sum" ]; then
      cp "$REPO_ROOT/$mod/go.sum" "$scratch/${mod//\//_}.sum"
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
  printf '\n=== script-tests: packaging script, release configuration and dev loop tests ===\n'
  bash "$REPO_ROOT/scripts/package-companion-ios_test.sh"
  bash "$REPO_ROOT/scripts/release-config_test.sh"
  bash "$REPO_ROOT/scripts/dev-verify_test.sh"
  printf '  script tests passed\n'
}

run_host_smoke() {
  printf '\n=== host-smoke: the eight release CLIs, CGO_ENABLED=0 ===\n'
  bash "$REPO_ROOT/scripts/release-smoke.sh"
}

# run_stage dispatches one stage name.
run_stage() {
  case "$1" in
    check) run_check ;;
    race) run_race ;;
    isolation) run_isolation ;;
    cross-build) run_cross_build ;;
    wasm) run_wasm ;;
    script-tests) run_script_tests ;;
    host-smoke) run_host_smoke ;;
    *) return 3 ;;
  esac
}

# run_parallel_batch runs each stage of the batch in the background, keeps the
# output of each one in a log of its own and prints those logs in the order the
# stages were requested, so a parallel run reads like the sequential one. It
# returns non-zero when any stage of the batch failed, after every stage of the
# batch finished, so a failure never hides another stage's diagnostics.
run_parallel_batch() {
  local logs="$VERIFY_TMP/parallel"
  mkdir -p "$logs"
  local -a batch=("$@")
  local -a pids=()
  local stage index status failed
  for stage in "${batch[@]}"; do
    run_stage "$stage" >"$logs/$stage.log" 2>&1 &
    pids+=("$!")
  done
  index=0
  failed=""
  for stage in "${batch[@]}"; do
    status=0
    wait "${pids[$index]}" || status=$?
    index=$((index + 1))
    cat "$logs/$stage.log"
    if [ "$status" -ne 0 ]; then
      printf 'scripts/verify.sh: stage %s failed with status %d\n' "$stage" "$status" >&2
      failed="$failed $stage"
    fi
  done
  if [ -n "$failed" ]; then
    printf 'scripts/verify.sh: failed stages:%s\n' "$failed" >&2
    return 1
  fi
  return 0
}

stages=()
for requested in "$@"; do
  case "$requested" in
    -h|--help|help) usage; exit 0 ;;
  esac
  stages+=("$requested")
done
if [ "${#stages[@]}" -eq 0 ]; then
  stages=(check race isolation cross-build wasm script-tests host-smoke)
fi

# Validate every stage name before anything runs, so a typo never leaves half a
# verification behind.
for stage in "${stages[@]}"; do
  case "$stage" in
    check|race|isolation|cross-build|wasm|script-tests|host-smoke) ;;
    *)
      printf 'scripts/verify.sh: unknown stage %s\n' "$stage" >&2
      usage >&2
      exit 2
      ;;
  esac
done

VERIFY_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-verify.XXXXXX")"

parallel_stages=1
if [ "${VERIFY_PARALLEL:-1}" = "0" ] || [ "${VERIFY_PARALLEL:-1}" = "no" ]; then
  parallel_stages=0
fi

index=0
while [ "$index" -lt "${#stages[@]}" ]; do
  stage="${stages[$index]}"
  if [ "$parallel_stages" -eq 1 ] && is_parallel_stage "$stage"; then
    batch=()
    while [ "$index" -lt "${#stages[@]}" ] && is_parallel_stage "${stages[$index]}"; do
      batch+=("${stages[$index]}")
      index=$((index + 1))
    done
    if [ "${#batch[@]}" -eq 1 ]; then
      run_stage "${batch[0]}"
    else
      printf '\n=== running %s in parallel ===\n' "${batch[*]}"
      run_parallel_batch "${batch[@]}"
    fi
    continue
  fi
  run_stage "$stage"
  index=$((index + 1))
done

printf '\nscripts/verify.sh: requested stages passed\n'