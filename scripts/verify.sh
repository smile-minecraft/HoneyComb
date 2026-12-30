#!/usr/bin/env bash
# HoneyComb full verification entry point.
#
# Usage: scripts/verify.sh [stage ...]
#
#   check        scripts/check.sh (gofmt, go vet, module rules, hygiene, UI guard)
#   race         go test -race across all six modules
#   isolation    pkg/protocol, hivework and workbee build and test with GOWORK=off
#   cross-build  CGO_ENABLED=0 builds for darwin/arm64, linux/amd64, windows/amd64
#   wasm         GOOS=js GOARCH=wasm build of the companion and the client SDK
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
  printf 'usage: scripts/verify.sh [check|race|isolation|cross-build|wasm ...]\n'
}

run_check() {
  printf '\n=== check: formatting, vet, module rules, hygiene, UI guard ===\n'
  bash "$REPO_ROOT/scripts/check.sh"
}

run_race() {
  printf '\n=== test: go test -race across all six modules ===\n'
  CGO_ENABLED=1 go test -race "${ALL_PACKAGES[@]}"
}

run_isolation() {
  printf '\n=== isolation: standalone build and test with GOWORK=off ===\n'

  local protocol_dir mod modfile
  protocol_dir="$REPO_ROOT/pkg/protocol"

  printf '  pkg/protocol (no external modules)\n'
  (
    cd "$protocol_dir"
    GOWORK=off CGO_ENABLED=0 go build ./...
    GOWORK=off CGO_ENABLED=0 go test ./...
  )

  # hivework and workbee require pkg/protocol by module path only. Until those
  # modules are tagged, link the local package through a scratch modfile so the
  # standalone check never depends on a published version or a permanent
  # replace directive in the tracked go.mod.
  ISOLATION_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-isolation.XXXXXX")"
  for mod in hivework workbee; do
    printf '  %s (GOWORK=off, local pkg/protocol replace)\n' "$mod"
    modfile="$ISOLATION_TMP/$mod.mod"
    cp "$REPO_ROOT/$mod/go.mod" "$modfile"
    if [ -f "$REPO_ROOT/$mod/go.sum" ]; then
      cp "$REPO_ROOT/$mod/go.sum" "$ISOLATION_TMP/$mod.sum"
    fi
    (
      cd "$REPO_ROOT/$mod"
      GOWORK=off go mod edit -modfile="$modfile" -replace="${MODULE_PREFIX}/pkg/protocol=${protocol_dir}"
      GOWORK=off CGO_ENABLED=0 go build -modfile="$modfile" ./...
      GOWORK=off CGO_ENABLED=0 go test -modfile="$modfile" ./...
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

stages=("$@")
if [ "${#stages[@]}" -eq 0 ]; then
  stages=(check race isolation cross-build wasm)
fi

for stage in "${stages[@]}"; do
  case "$stage" in
    check) run_check ;;
    race) run_race ;;
    isolation) run_isolation ;;
    cross-build) run_cross_build ;;
    wasm) run_wasm ;;
    -h|--help|help) usage; exit 0 ;;
    *) printf 'scripts/verify.sh: unknown stage %s\n' "$stage" >&2; usage >&2; exit 2 ;;
  esac
done

printf '\nscripts/verify.sh: requested stages passed\n'
