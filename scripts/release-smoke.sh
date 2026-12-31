#!/usr/bin/env bash
# HoneyComb release host smoke test.
#
# Builds the eight binaries that ship in a HoneyComb release on the host that
# runs this script, into a temporary directory that never touches the repository,
# and asserts that every binary starts and answers its version or status command
# with exit code 0 and its own name in the output.
#
# Every binary is built from the working tree with CGO_ENABLED=0 and a
# synthetic -ldflags version, so the release version injection path is
# exercised without tagging a release.
#
# Usage: bash scripts/release-smoke.sh
#
# Runs on macOS (bash 3.2), Linux and Git Bash on Windows. It never creates or
# pushes a tag and never publishes a release.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

if ! command -v go >/dev/null 2>&1; then
  printf 'scripts/release-smoke.sh: required tool not found in PATH: go\n' >&2
  exit 1
fi

SMOKE_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-release-smoke.XXXXXX")"

cleanup() {
  if [ -n "${SMOKE_TMP:-}" ] && [ -d "$SMOKE_TMP" ]; then
    rm -rf "$SMOKE_TMP"
  fi
}
trap cleanup EXIT

GOEXE="$(go env GOEXE)"
SMOKE_VERSION="0.0.0-smoke"

FAILURES=0

note() { printf '  note  %s\n' "$1"; }
pass() { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1" >&2; FAILURES=$((FAILURES + 1)); }
indent() { sed 's/^/        /'; }

# build_binary <name> <module-dir> <main-package>
build_binary() {
  local name="$1"
  local module_dir="$2"
  local main_pkg="$3"
  local target="$SMOKE_TMP/$name$GOEXE"
  printf '\n== build %s (%s %s, CGO_ENABLED=0, version %s)\n' "$name" "$module_dir" "$main_pkg" "$SMOKE_VERSION"
  if ! ( cd "$REPO_ROOT/$module_dir" && CGO_ENABLED=0 go build -trimpath -buildvcs=false \
      -ldflags "-X main.version=$SMOKE_VERSION -X main.Version=$SMOKE_VERSION" \
      -o "$target" "$main_pkg" ); then
    fail "$name failed to build"
    return 0
  fi
  if [ ! -f "$target" ]; then
    fail "$name build produced no binary in the temporary smoke directory"
    return 0
  fi
  pass "$name built into the temporary smoke directory"
}

# run_smoke <name> <marker> [args ...]
run_smoke() {
  local name="$1"
  local marker="$2"
  shift 2
  local target="$SMOKE_TMP/$name$GOEXE"
  if [ ! -f "$target" ]; then
    note "$name has no binary to run; skipping smoke for: $name $*"
    return 0
  fi
  local status=0
  local output=""
  output="$("$target" "$@" 2>&1)" || status=$?
  if [ "$status" -ne 0 ]; then
    fail "$name $* exited with status $status"
    if [ -n "$output" ]; then
      printf '%s\n' "$output" | indent >&2
    fi
    return 0
  fi
  if ! printf '%s\n' "$output" | grep -Fq -- "$marker"; then
    fail "$name $* output does not mention $marker"
    if [ -n "$output" ]; then
      printf '%s\n' "$output" | indent >&2
    fi
    return 0
  fi
  local summary=""
  summary="$(printf '%s' "$output" | tr '\n' ' ' | sed 's/  */ /g; s/^ //; s/ *$//')"
  pass "$name $* -> $summary"
}

printf '== 1/2 build the eight release CLIs (CGO_ENABLED=0, temporary directory)\n'
build_binary hivework hivework ./cmd/hivework
build_binary workbee workbee ./cmd/workbee
build_binary honeycombd honeycomb ./cmd/honeycombd
build_binary hc honeycomb ./cmd/hc
build_binary honeycomb-desktop apps/desktop ./cmd/honeycomb-desktop
build_binary honeycomb-studio apps/desktop ./cmd/honeycomb-studio
build_binary honeycomb-mobile apps/mobile ./cmd/honeycomb-mobile
build_binary honeycomb-companion apps/mobile ./cmd/honeycomb-companion

printf '\n== 2/2 version and status smoke for each binary (version %s)\n' "$SMOKE_VERSION"
run_smoke hivework "hivework $SMOKE_VERSION" --version
run_smoke workbee "workbee $SMOKE_VERSION " version
run_smoke honeycombd "honeycombd $SMOKE_VERSION" -version
run_smoke hc "hc $SMOKE_VERSION " version
run_smoke honeycomb-desktop "\"version\": \"$SMOKE_VERSION\"" --version
run_smoke honeycomb-studio "HoneyComb Studio $SMOKE_VERSION" -version
run_smoke honeycomb-mobile "honeycomb-mobile $SMOKE_VERSION " -status
# The companion reads its version from the main.Version variable the release
# build injects, so a build that names no version reports "dev" and fails here.
run_smoke honeycomb-companion "honeycomb-companion $SMOKE_VERSION " -version

printf '\n'
if [ "$FAILURES" -gt 0 ]; then
  printf 'scripts/release-smoke.sh: %d smoke check(s) failed\n' "$FAILURES" >&2
  exit 1
fi
printf 'scripts/release-smoke.sh: every release CLI built and answered its smoke command\n'
