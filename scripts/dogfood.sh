#!/usr/bin/env bash
# HoneyComb Studio dogfood launcher: build honeycombd, workbee and the Studio of
# this checkout, then open that Studio against an isolated data directory, so a
# change can be tried by hand a few seconds after it was written.
#
# Usage: scripts/dogfood.sh [options]
#
#   --scratch          data directory: a fresh empty directory below the
#                      temporary directory of the machine (default)
#   --snapshot [DIR]   data directory: a read-only copy of DIR (default
#                      ~/.honeycomb) below the temporary directory; *.sock and
#                      *.lock files are skipped and DIR is never written to
#   --data-dir DIR     data directory: DIR itself; like scripts/dev-watch.sh it
#                      must stay outside the home directory, and ~/.honeycomb is
#                      refused outright
#   --dry-run          print the resolved build commands, data directory, short
#                      socket path and launch command, then exit without
#                      building or starting anything
#   --no-launch        build the three executables, keep them in their directory
#                      and print how to start them by hand, then exit
#   --keep-data        keep the temporary data directory when the script exits
#   -h, --help         print this help
#
# What the script promises:
#
#   - the Go build cache is the shared one of the machine (GOCACHE), never a
#     throwaway cache, and every binary is built with CGO_ENABLED=0, so a rebuild
#     after a one line edit reuses every package that did not change;
#   - the data directory lives below the temporary directory, so the Studio of
#     this run never reads or writes the real ~/.honeycomb: no sessions, no
#     credentials, no database of the person at this computer is touched. A data
#     directory inside the home directory is refused, not merely warned about,
#     and --snapshot only ever reads the directory it copies from;
#   - the unix socket lives in /tmp/hc-df.XXXXXX/d.sock, far below the 103-byte
#     sun_path limit of macOS (DOGFOOD_SOCKET_BASE moves that /tmp for a host
#     whose /tmp is not writable, such as a sandbox);
#   - the daemon, the socket directory, the temporary data directory and the
#     built binaries are removed on exit, whether the window was closed, the
#     build failed or the run was interrupted with Ctrl-C.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

DATA_MODE="scratch"
DATA_DIR_FLAG=""
SNAPSHOT_SRC=""
DRY_RUN=0
NO_LAUNCH=0
KEEP_DATA=0
KEEP_BINS=0
OWN_DATA_DIR=0
DAEMON_PID=""
CLEANED=0
SOCK_DIR=""
SOCK_PATH=""
DATA_DIR=""
BIN_DIR=""
DAEMON_LOG=""
DAEMON_BIN=""
WORKBEE_BIN=""
STUDIO_BIN=""
DATA_DESC=""

usage() {
  printf 'usage: scripts/dogfood.sh [--scratch|--snapshot [DIR]|--data-dir DIR] [--dry-run] [--no-launch] [--keep-data] [-h]\n'
  printf '\n'
  printf 'Builds honeycombd, workbee and honeycomb-studio of this tree with the shared Go build\n'
  printf 'cache and opens that Studio against an isolated data directory, never ~/.honeycomb.\n'
  printf '\n'
  printf '  --scratch         fresh empty data directory below the temporary directory (default)\n'
  printf '  --snapshot [DIR]  read-only copy of DIR (default ~/.honeycomb) below the temporary\n'
  printf '                    directory; *.sock and *.lock files are skipped, DIR is never written\n'
  printf '  --data-dir DIR    use DIR itself; it must stay outside the home directory\n'
  printf '  --dry-run         print the resolved build, data directory, socket and launch\n'
  printf '                    command, then exit without building or starting anything\n'
  printf '  --no-launch       build the executables, keep them and print how to start them\n'
  printf '  --keep-data       keep the temporary data directory when the script exits\n'
  printf '  -h, --help        print this help\n'
}

die() {
  printf 'dogfood: %s\n' "$1" >&2
  exit 2
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --scratch)
      DATA_MODE="scratch"
      DATA_DIR_FLAG=""
      SNAPSHOT_SRC=""
      shift ;;
    --snapshot)
      DATA_MODE="snapshot"
      DATA_DIR_FLAG=""
      SNAPSHOT_SRC=""
      if [ "$#" -ge 2 ] && [ "${2#-}" = "$2" ]; then
        SNAPSHOT_SRC="$2"
        shift 2
      else
        shift
      fi ;;
    --data-dir)
      if [ "$#" -lt 2 ] || [ -z "$2" ]; then
        die "--data-dir needs a value"
      fi
      DATA_MODE="data-dir"
      SNAPSHOT_SRC=""
      DATA_DIR_FLAG="$2"
      shift 2 ;;
    --dry-run)
      DRY_RUN=1
      shift ;;
    --no-launch)
      NO_LAUNCH=1
      KEEP_BINS=1
      shift ;;
    --keep-data)
      KEEP_DATA=1
      shift ;;
    -h|--help)
      usage
      exit 0 ;;
    *)
      printf 'dogfood: unknown argument %s\n' "$1" >&2
      usage >&2
      exit 2 ;;
  esac
done

HOME_DIR="${HOME:-}"
if [ -z "$HOME_DIR" ]; then
  HOME_DIR="$(cd ~ 2>/dev/null && pwd || true)"
fi
# The home directory can be reached under another spelling when it is a symbolic
# link of the system, so both spellings are refused.
HOME_REAL="$HOME_DIR"
if [ -n "$HOME_DIR" ] && [ -d "$HOME_DIR" ]; then
  HOME_REAL="$(cd "$HOME_DIR" && pwd -P)"
fi

# data_dir_inside_home reports whether a path lives in the home directory of the
# person at this computer, which is where the real ~/.honeycomb lives.
data_dir_inside_home() {
  local candidate="$1"
  if [ -z "$candidate" ]; then
    return 1
  fi
  if [ -n "$HOME_DIR" ]; then
    case "$candidate" in
      "$HOME_DIR"|"$HOME_DIR"/*) return 0 ;;
    esac
  fi
  if [ -n "$HOME_REAL" ]; then
    case "$candidate" in
      "$HOME_REAL"|"$HOME_REAL"/*) return 0 ;;
    esac
  fi
  return 1
}

# absolute_path prints an absolute spelling of a path, so that a relative or
# symlinked spelling of ~/.honeycomb is refused as well.
absolute_path() {
  local path="$1"
  if [ -d "$path" ]; then
    (cd "$path" 2>/dev/null && pwd -P) || printf '%s' "$path"
    return 0
  fi
  case "$path" in
    /*) printf '%s' "$path" ;;
    *) printf '%s/%s' "$PWD" "$path" ;;
  esac
}

if [ "$DATA_MODE" = "data-dir" ]; then
  DATA_DIR_ABS="$(absolute_path "$DATA_DIR_FLAG")"
  if data_dir_inside_home "$DATA_DIR_FLAG" || data_dir_inside_home "$DATA_DIR_ABS"; then
    printf 'dogfood: refusing data directory %s: the Studio of this run must not write inside the home directory, and ~/.honeycomb is the real data directory of this computer\n' "$DATA_DIR_FLAG" >&2
    exit 2
  fi
  DATA_DIR_FLAG="$DATA_DIR_ABS"
fi

if [ "$DATA_MODE" = "snapshot" ]; then
  if [ -z "$SNAPSHOT_SRC" ]; then
    if [ -z "$HOME_DIR" ]; then
      die "--snapshot needs a source directory: the home directory of this computer is unknown"
    fi
    SNAPSHOT_SRC="$HOME_DIR/.honeycomb"
  fi
  if [ ! -d "$SNAPSHOT_SRC" ]; then
    die "snapshot source $SNAPSHOT_SRC is not a directory"
  fi
  SNAPSHOT_SRC="$(absolute_path "$SNAPSHOT_SRC")"
  if data_dir_inside_home "$SNAPSHOT_SRC" && [ "$SNAPSHOT_SRC" != "$HOME_DIR/.honeycomb" ] && [ "$SNAPSHOT_SRC" != "$HOME_DIR" ]; then
    printf 'dogfood: note  the snapshot source %s is inside the home directory; it is only read, never written\n' "$SNAPSHOT_SRC" >&2
  fi
fi

stop_daemon() {
  if [ -z "$DAEMON_PID" ]; then
    return 0
  fi
  if kill -0 "$DAEMON_PID" 2>/dev/null; then
    kill -TERM "$DAEMON_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
      if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
        break
      fi
      sleep 0.2
    done
    if kill -0 "$DAEMON_PID" 2>/dev/null; then
      kill -KILL "$DAEMON_PID" 2>/dev/null || true
    fi
  fi
  wait "$DAEMON_PID" 2>/dev/null || true
  DAEMON_PID=""
}

cleanup() {
  if [ "$CLEANED" -eq 0 ]; then
    CLEANED=1
    stop_daemon
    if [ -n "$SOCK_DIR" ] && [ -d "$SOCK_DIR" ]; then
      rm -rf "$SOCK_DIR"
    fi
    if [ "$OWN_DATA_DIR" -eq 1 ] && [ -n "$DATA_DIR" ] && [ -d "$DATA_DIR" ]; then
      if [ "$KEEP_DATA" -eq 1 ]; then
        printf 'dogfood: kept data directory %s\n' "$DATA_DIR"
      else
        rm -rf "$DATA_DIR"
      fi
    fi
    if [ -n "$BIN_DIR" ] && [ -d "$BIN_DIR" ]; then
      if [ "$KEEP_BINS" -eq 1 ]; then
        printf 'dogfood: kept binaries in %s\n' "$BIN_DIR"
      else
        rm -rf "$BIN_DIR"
      fi
    fi
  fi
  return 0
}
trap cleanup EXIT INT TERM

# Short socket directory under /tmp so macOS stays well below the 103-byte
# sockaddr_un.sun_path limit. DOGFOOD_SOCKET_BASE moves the parent directory of
# that /tmp for a host whose /tmp is not writable, such as a sandbox; a normal
# run keeps /tmp.
SOCK_BASE="${DOGFOOD_SOCKET_BASE:-/tmp}"
SOCK_DIR="$(mktemp -d "$SOCK_BASE/hc-df.XXXXXX")"
SOCK_PATH="$SOCK_DIR/d.sock"
BIN_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dogfood-bin.XXXXXX")"
DAEMON_BIN="$BIN_DIR/honeycombd"
WORKBEE_BIN="$BIN_DIR/workbee"
STUDIO_BIN="$BIN_DIR/honeycomb-studio"

case "$DATA_MODE" in
  data-dir)
    DATA_DIR="$DATA_DIR_FLAG"
    if [ "$DRY_RUN" -ne 1 ]; then
      mkdir -p "$DATA_DIR"
    fi
    DATA_DESC="$DATA_DIR (--data-dir, outside the home directory)" ;;
  snapshot)
    DATA_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dogfood-snapshot.XXXXXX")"
    OWN_DATA_DIR=1
    DATA_DESC="$DATA_DIR (read-only snapshot of $SNAPSHOT_SRC, *.sock and *.lock skipped)" ;;
  *)
    DATA_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dogfood.XXXXXX")"
    OWN_DATA_DIR=1
    DATA_DESC="$DATA_DIR (scratch)" ;;
esac

if data_dir_inside_home "$DATA_DIR"; then
  printf 'dogfood: refusing data directory %s: the Studio of this run must not write inside the home directory\n' "$DATA_DIR" >&2
  exit 2
fi

DAEMON_LOG="$DATA_DIR/honeycombd.log"
DAEMON_CMD=("$DAEMON_BIN" -data-dir "$DATA_DIR" -socket "$SOCK_PATH")
STUDIO_CMD=("$STUDIO_BIN" -data-dir "$DATA_DIR" -socket "$SOCK_PATH")

# plan_build prints one build line of the plan, so a run can be read before it
# builds anything.
plan_build() {
  local module_dir="$1" pkg="$2" name="$3"
  printf 'dogfood: %-10s (cd %s && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o %s %s)\n' "build $name" "$module_dir" "$BIN_DIR/$name" "$pkg"
}

print_plan() {
  plan_build honeycomb ./cmd/honeycombd honeycombd
  plan_build workbee ./cmd/workbee workbee
  plan_build apps/desktop ./cmd/honeycomb-studio honeycomb-studio
  printf 'dogfood: %-10s %s\n' "GOCACHE" "${GOCACHE:-(resolved when the build starts)}"
  printf 'dogfood: %-10s %s\n' "data dir" "$DATA_DESC"
  printf 'dogfood: %-10s %s\n' "socket" "$SOCK_PATH"
  printf 'dogfood: %-10s %s\n' "daemon" "${DAEMON_CMD[*]}"
  printf 'dogfood: %-10s HONEYCOMB_SOCKET=%s HONEYCOMB_DATA_DIR=%s HONEYCOMBD_BIN=%s PATH=%s:$PATH %s\n' \
    "launch" "$SOCK_PATH" "$DATA_DIR" "$DAEMON_BIN" "$BIN_DIR" "${STUDIO_CMD[*]}"
  if [ "$NO_LAUNCH" -eq 1 ] && [ "$KEEP_DATA" -eq 0 ]; then
    printf 'dogfood: %-10s %s\n' "note" "the data and socket directories above are removed when this run exits; the built binaries stay"
  fi
}

print_manual_launch() {
  printf 'dogfood: %-10s %s\n' "built" "$DAEMON_BIN $WORKBEE_BIN $STUDIO_BIN"
  printf 'dogfood: %-10s run the binaries by hand against a data directory and a short socket of your own:\n' "next"
  printf 'dogfood:   S="$(mktemp -d %s/hc-df.XXXXXX)"; D="$(mktemp -d ${TMPDIR:-/tmp}/honeycomb-dogfood.XXXXXX)"\n' "$SOCK_BASE"
  printf 'dogfood:   PATH=%s:$PATH %s -data-dir "$D" -socket "$S/d.sock" &\n' "$BIN_DIR" "$DAEMON_BIN"
  printf 'dogfood:   HONEYCOMB_SOCKET="$S/d.sock" HONEYCOMB_DATA_DIR="$D" PATH=%s:$PATH %s -data-dir "$D" -socket "$S/d.sock"\n' "$BIN_DIR" "$STUDIO_BIN"
  printf 'dogfood: or run scripts/dogfood.sh without --no-launch to have an isolated data directory made for you\n'
}

# resolve_gocache uses the shared build cache of the machine. It is exported,
# never replaced by a directory of this script, so the binaries of this run
# reuse the cache of every other build on this computer.
resolve_gocache() {
  if [ -z "${GOCACHE:-}" ]; then
    GOCACHE="$(go env GOCACHE)"
  fi
  export GOCACHE
  if [ -z "$GOCACHE" ]; then
    printf 'dogfood: unable to resolve the Go build cache (GOCACHE)\n' >&2
    exit 1
  fi
}

# build_binary builds one package of one module of the workspace into BIN_DIR.
build_binary() {
  local module_dir="$1" pkg="$2" name="$3"
  local out="$BIN_DIR/$name"
  printf 'dogfood: %-10s (cd %s && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o %s %s)\n' "build $name" "$module_dir" "$out" "$pkg"
  if ! (cd "$REPO_ROOT/$module_dir" && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$out" "$pkg"); then
    printf 'dogfood: building %s failed\n' "$name" >&2
    exit 1
  fi
}

# copy_snapshot copies a data directory for this run. The source is only ever
# read: the copy is made in a fresh directory below the temporary directory, the
# socket and lock files a running daemon leaves behind are skipped, and symbolic
# links of the source are left out so that nothing of the copy can lead a write
# of this run back into the source.
copy_snapshot() {
  local src="$1" dest="$2"
  if ! command -v tar >/dev/null 2>&1; then
    printf 'dogfood: required tool not found in PATH: tar\n' >&2
    exit 1
  fi
  printf 'dogfood: %-10s %s -> %s (skipped: *.sock, *.lock)\n' "snapshot" "$src" "$dest"
  if ! tar -cf - -C "$src" --exclude '*.sock' --exclude '*.lock' . | tar -xf - -C "$dest"; then
    printf 'dogfood: copying the snapshot of %s into %s failed\n' "$src" "$dest" >&2
    exit 1
  fi
  if [ -n "$(find "$dest" -type l 2>/dev/null | head -n 1)" ]; then
    find "$dest" -type l -exec rm -f {} + 2>/dev/null || true
    printf 'dogfood: %-10s %s\n' "note" "symbolic links of $src were left out: a link could lead a write of this run back into the source"
  fi
}

start_daemon() {
  printf 'dogfood: %-10s %s\n' "daemon" "${DAEMON_CMD[*]}"
  "${DAEMON_CMD[@]}" >"$DAEMON_LOG" 2>&1 &
  DAEMON_PID=$!
}

wait_for_daemon() {
  local ready=0
  for _ in $(seq 1 100); do
    if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
      printf 'dogfood: honeycombd ended during startup; its log is %s\n' "$DAEMON_LOG" >&2
      tail -n 20 "$DAEMON_LOG" >&2 || true
      exit 1
    fi
    if [ -S "$SOCK_PATH" ]; then
      ready=1
      break
    fi
    sleep 0.1
  done
  if [ "$ready" -ne 1 ]; then
    printf 'dogfood: timed out waiting for honeycombd on %s\n' "$SOCK_PATH" >&2
    tail -n 20 "$DAEMON_LOG" >&2 || true
    exit 1
  fi
  printf 'dogfood: %-10s honeycombd answers on %s\n' "ready" "$SOCK_PATH"
}

if [ "$DRY_RUN" -eq 1 ]; then
  if [ -z "${GOCACHE:-}" ] && command -v go >/dev/null 2>&1; then
    GOCACHE="$(go env GOCACHE 2>/dev/null || true)"
  fi
  print_plan
  exit 0
fi

if ! command -v go >/dev/null 2>&1; then
  printf 'dogfood: required tool not found in PATH: go\n' >&2
  exit 1
fi

resolve_gocache

if [ "$DATA_MODE" = "snapshot" ]; then
  copy_snapshot "$SNAPSHOT_SRC" "$DATA_DIR"
fi

print_plan

build_binary honeycomb ./cmd/honeycombd honeycombd
build_binary workbee ./cmd/workbee workbee
build_binary apps/desktop ./cmd/honeycomb-studio honeycomb-studio

if [ "$NO_LAUNCH" -eq 1 ]; then
  print_manual_launch
  exit 0
fi

# The daemon and the Studio are told where to look, and so is every other
# process this run starts: the real ~/.honeycomb is never consulted.
export HONEYCOMB_DATA_DIR="$DATA_DIR"
export HONEYCOMB_SOCKET="$SOCK_PATH"
export HONEYCOMBD_BIN="$DAEMON_BIN"
export PATH="$BIN_DIR:$PATH"

start_daemon
wait_for_daemon

printf 'dogfood: opening HoneyComb Studio; close its window to end this run, Ctrl-C ends it and the daemon together\n'
"${STUDIO_CMD[@]}"
