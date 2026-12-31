#!/usr/bin/env bash
# HoneyComb development watcher: rebuild on change against the shared build cache
# and run the daemon against an isolated scratch data directory.
#
# Usage: scripts/dev-watch.sh [options]
#
#   --once             build once, then exit (combine with --run to also start
#                      the daemon for that one cycle)
#   --dry-run          print the resolved cache, data directory, build and run
#                      command, then exit without building or watching
#   --no-run           build on change, never start the daemon
#   --run              start the daemon after a successful build
#   --interval N       seconds between two scans of the tree (default 2)
#   --data-dir DIR     scratch data directory; it must stay outside the home
#                      directory, and ~/.honeycomb is refused outright
#   --target PKG       package to build (default ./honeycomb/cmd/honeycombd)
#   --no-clean         keep the scratch data directory when the watcher exits
#
# The point of the script is the inner development loop:
#
#   - the Go build cache is the shared one of the machine (GOCACHE), never a
#     throwaway cache of the watcher, so a rebuild after a one line edit reuses
#     every package that did not change;
#   - the daemon runs with -data-dir pointing at a scratch directory below the
#     temporary directory of the machine, so a watched daemon never touches the
#     real ~/.honeycomb: no sessions, no credentials, no database of the person
#     at this computer is read or written by it. A data directory inside the
#     home directory is refused, not merely warned about.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

TARGET="./honeycomb/cmd/honeycombd"
INTERVAL=2
MODE="watch"
RUN_DAEMON=1
RUN_CHOSEN=0
DATA_DIR_FLAG=""
CLEAN_DATA=1

usage() {
  printf 'usage: scripts/dev-watch.sh [--once] [--dry-run] [--run|--no-run] [--interval N] [--data-dir DIR] [--target PKG] [--no-clean]\n'
  printf '\n'
  printf 'Rebuilds a package of this tree on every change against the shared Go build cache and\n'
  printf 'runs the daemon it built against an isolated scratch -data-dir, never ~/.honeycomb.\n'
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --once) MODE="once"; shift ;;
    --dry-run) MODE="dry-run"; shift ;;
    --no-run) RUN_DAEMON=0; RUN_CHOSEN=1; shift ;;
    --run) RUN_DAEMON=1; RUN_CHOSEN=1; shift ;;
    --no-clean) CLEAN_DATA=0; shift ;;
    --interval)
      [ "$#" -ge 2 ] || { printf 'dev-watch: --interval needs a value\n' >&2; exit 2; }
      INTERVAL="$2"; shift 2 ;;
    --data-dir)
      [ "$#" -ge 2 ] || { printf 'dev-watch: --data-dir needs a value\n' >&2; exit 2; }
      DATA_DIR_FLAG="$2"; shift 2 ;;
    --target)
      [ "$#" -ge 2 ] || { printf 'dev-watch: --target needs a value\n' >&2; exit 2; }
      TARGET="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) printf 'dev-watch: unknown argument %s\n' "$1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$INTERVAL" in
  ''|*[!0-9]*) printf 'dev-watch: --interval must be a whole number of seconds\n' >&2; exit 2 ;;
esac
if [ "$INTERVAL" -lt 1 ]; then
  printf 'dev-watch: --interval must be at least one second\n' >&2
  exit 2
fi

# The shared build cache of the machine. It is exported, never replaced by a
# directory of the watcher, so the daemon the watcher builds reuses the cache of
# every other build on this computer.
if [ -z "${GOCACHE:-}" ]; then
  GOCACHE="$(go env GOCACHE)"
fi
export GOCACHE
if [ -z "$GOCACHE" ]; then
  printf 'dev-watch: unable to resolve the Go build cache (GOCACHE)\n' >&2
  exit 1
fi

HOME_DIR="${HOME:-}"
if [ -z "$HOME_DIR" ]; then
  HOME_DIR="$(cd ~ 2>/dev/null && pwd || true)"
fi

# data_dir_inside_home reports whether a path lives in the home directory of the
# person at this computer, which is where the real ~/.honeycomb lives.
data_dir_inside_home() {
  local candidate="$1"
  if [ -z "$HOME_DIR" ]; then
    return 1
  fi
  case "$candidate" in
    "$HOME_DIR"|"$HOME_DIR"/*) return 0 ;;
    *) return 1 ;;
  esac
}

OWN_DATA_DIR=0
if [ -n "$DATA_DIR_FLAG" ]; then
  if data_dir_inside_home "$DATA_DIR_FLAG"; then
    printf 'dev-watch: refusing data directory %s: a watched daemon must not write inside the home directory, and ~/.honeycomb is the real data directory of this computer\n' "$DATA_DIR_FLAG" >&2
    exit 2
  fi
  DATA_DIR="$DATA_DIR_FLAG"
  mkdir -p "$DATA_DIR"
else
  DATA_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dev-watch.XXXXXX")"
  OWN_DATA_DIR=1
fi

if data_dir_inside_home "$DATA_DIR"; then
  printf 'dev-watch: refusing data directory %s: a watched daemon must not write inside the home directory\n' "$DATA_DIR" >&2
  exit 2
fi

BIN_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dev-watch-bin.XXXXXX")"
BIN_NAME="$(basename "$TARGET")"
BIN="$BIN_DIR/$BIN_NAME"
BUILD_CMD=(go build -o "$BIN" "$TARGET")
RUN_CMD=("$BIN" -data-dir "$DATA_DIR")

DAEMON_PID=""

stop_daemon() {
  if [ -n "$DAEMON_PID" ]; then
    kill "$DAEMON_PID" 2>/dev/null || true
    wait "$DAEMON_PID" 2>/dev/null || true
    DAEMON_PID=""
  fi
}

cleanup() {
  stop_daemon
  if [ -d "$BIN_DIR" ]; then
    rm -rf "$BIN_DIR"
  fi
  if [ "$OWN_DATA_DIR" -eq 1 ] && [ "$CLEAN_DATA" -eq 1 ] && [ -d "$DATA_DIR" ]; then
    rm -rf "$DATA_DIR"
  fi
}
trap cleanup EXIT

print_plan() {
  printf 'dev-watch: target     %s\n' "$TARGET"
  printf 'dev-watch: GOCACHE    %s\n' "$GOCACHE"
  printf 'dev-watch: data dir   %s\n' "$DATA_DIR"
  printf 'dev-watch: build      %s\n' "${BUILD_CMD[*]}"
  if [ "$RUN_DAEMON" -eq 1 ]; then
    printf 'dev-watch: run        %s\n' "${RUN_CMD[*]}"
  else
    printf 'dev-watch: run        (disabled: --no-run)\n'
  fi
}

if [ "$MODE" = "dry-run" ]; then
  print_plan
  exit 0
fi

# tree_signature fingerprints every Go file of the tree: the checksum notices a
# file that appeared or disappeared, the stamp file notices one that changed.
tree_signature() {
  find "$REPO_ROOT" -name .git -prune -o -type f -name '*.go' -print | LC_ALL=C sort | cksum
}

STAMP="$(mktemp "${TMPDIR:-/tmp}/honeycomb-dev-watch-stamp.XXXXXX")"
cleanup_stamp() {
  rm -f "$STAMP"
}
trap 'cleanup_stamp; cleanup' EXIT

build() {
  printf 'dev-watch: %s\n' "${BUILD_CMD[*]}"
  if ! "${BUILD_CMD[@]}"; then
    printf 'dev-watch: build failed, the previous daemon keeps running until the next change\n' >&2
    return 1
  fi
  printf 'dev-watch: built %s\n' "$BIN"
  return 0
}

start_daemon() {
  if [ "$RUN_DAEMON" -ne 1 ]; then
    return 0
  fi
  stop_daemon
  printf 'dev-watch: %s\n' "${RUN_CMD[*]}"
  "${RUN_CMD[@]}" &
  DAEMON_PID="$!"
}

cycle() {
  if ! build; then
    return 1
  fi
  start_daemon
  return 0
}

# A one shot build never leaves a daemon behind unless --run asked for one.
if [ "$MODE" = "once" ] && [ "$RUN_CHOSEN" -eq 0 ]; then
  RUN_DAEMON=0
fi

print_plan
if [ "$MODE" = "once" ]; then
  cycle
  exit $?
fi

printf 'dev-watch: watching %s every %ss, Ctrl-C to stop\n' "$REPO_ROOT" "$INTERVAL"
cycle || true
LAST_SIGNATURE="$(tree_signature)"
touch "$STAMP"

while true; do
  sleep "$INTERVAL"
  signature="$(tree_signature)"
  changed=0
  if [ "$signature" != "$LAST_SIGNATURE" ]; then
    changed=1
  elif [ -n "$(find "$REPO_ROOT" -name .git -prune -o -type f -name '*.go' -newer "$STAMP" -print -quit)" ]; then
    changed=1
  fi
  if [ "$changed" -eq 0 ]; then
    continue
  fi
  LAST_SIGNATURE="$signature"
  touch "$STAMP"
  cycle || true
done
