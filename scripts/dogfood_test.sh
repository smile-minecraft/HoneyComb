#!/usr/bin/env bash
# Tests for scripts/dogfood.sh: the plan it prints, the safety rules of the data
# directory, the snapshot copy, the cleanup of a run and the file mode of both
# dogfood scripts.
#
# Usage:
#   bash scripts/dogfood_test.sh
#
# Nothing here compiles a real binary, opens a window or touches ~/.honeycomb:
# the planning and refusal cases only ever pass --dry-run or flags that are
# refused before anything is built, and the run case drives the launcher with a
# stand in toolchain that writes stubs instead of building and binds the unix
# socket itself.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$REPO_ROOT/scripts/dogfood.sh"
PASSED=0
FAILED=0
TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dogfood-test.XXXXXX")"

cleanup() {
  rm -rf "$TMP"
}
trap cleanup EXIT

ok() { PASSED=$((PASSED + 1)); printf '  ok    %s\n' "$1"; }
fail() { FAILED=$((FAILED + 1)); printf '  FAIL  %s\n' "$1"; }

# run_dogfood <out> <err> [args ...] runs scripts/dogfood.sh and prints its exit
# code.
run_dogfood() {
  local out="$1" err="$2"
  shift 2
  local rc=0
  bash "$SCRIPT" "$@" >"$out" 2>"$err" || rc=$?
  printf '%s' "$rc"
}

# file_mode prints the permission string of a file, the first ten characters of
# a long listing, on macOS and on Linux alike.
file_mode() {
  ls -l "$1" | awk '{print substr($1, 1, 10)}'
}

# plan_value <plan> <label> prints the first word of the value of the
# "dogfood: <label> ..." line of a dry-run plan.
plan_value() {
  local line
  line="$(grep -m 1 "^dogfood: $2" "$1" || true)"
  if [ -z "$line" ]; then
    return 0
  fi
  printf '%s' "$line" | sed -e "s/^dogfood: *$2 *//" -e 's/[[:space:]].*$//'
}

# socket_base prints the directory the launcher keeps its short socket directory
# in: /tmp where it is writable, the temporary directory of this test otherwise,
# so that the same cases run in a sandbox that forbids writing to /tmp.
socket_base() {
  local probe
  if probe="$(mktemp -d /tmp/hc-probe.XXXXXX 2>/dev/null)"; then
    rmdir "$probe"
    printf '/tmp'
    return 0
  fi
  printf '%s' "$TMP"
}

# snapshot_checklist prints everything that would change if a run rewrote the
# source directory of a snapshot: the entries, their kind and their content.
snapshot_checklist() {
  ( cd "$1" && find . | LC_ALL=C sort && find . -type f -exec cksum {} + | LC_ALL=C sort )
}

printf '== 1/6 both dogfood scripts are executable\n'
for name in dogfood.sh dogfood_test.sh; do
  mode="$(file_mode "$REPO_ROOT/scripts/$name")"
  if [ "$mode" = "-rwxr-xr-x" ]; then
    ok "scripts/$name is mode 0755"
  else
    fail "scripts/$name is $mode, want -rwxr-xr-x (0755)"
  fi
done

printf '\n== 2/6 --help prints the usage and every flag\n'
rc="$(run_dogfood "$TMP/help.out" "$TMP/help.err" --help)"
if [ "$rc" = "0" ]; then
  ok "--help exits 0"
else
  fail "--help exited $rc"
fi
for flag in --scratch --snapshot --data-dir --dry-run --no-launch --keep-data; do
  if grep -q -- "$flag" "$TMP/help.out"; then
    ok "--help documents $flag"
  else
    fail "--help does not document $flag"
  fi
done
rc="$(run_dogfood "$TMP/help-short.out" "$TMP/help-short.err" -h)"
if [ "$rc" = "0" ] && grep -q '^usage: scripts/dogfood.sh' "$TMP/help-short.out"; then
  ok "-h prints the same usage and exits 0"
else
  fail "-h exited $rc without printing the usage"
fi

printf '\n== 3/6 --dry-run plans a scratch run without building or starting anything\n'
SOCK_BASE="$(socket_base)"
if [ "$SOCK_BASE" != "/tmp" ]; then
  export DOGFOOD_SOCKET_BASE="$SOCK_BASE"
  printf '  note  /tmp is not writable here; the socket cases use %s instead\n' "$SOCK_BASE"
fi
rc="$(run_dogfood "$TMP/dry.out" "$TMP/dry.err" --dry-run)"
if [ "$rc" = "0" ]; then
  ok "--dry-run exits 0"
else
  fail "--dry-run exited $rc: $(cat "$TMP/dry.err")"
fi
for name in honeycombd workbee honeycomb-studio; do
  if grep -q "^dogfood: build $name " "$TMP/dry.out"; then
    ok "--dry-run plans the build of $name"
  else
    fail "--dry-run does not plan the build of $name"
  fi
done
if [ "$(grep -c 'CGO_ENABLED=0 go build' "$TMP/dry.out" || true)" = "3" ]; then
  ok "the three planned builds are CGO_ENABLED=0 builds"
else
  fail "the planned builds are not all CGO_ENABLED=0 builds"
fi

socket_path="$(plan_value "$TMP/dry.out" socket)"
case "$socket_path" in
  "$SOCK_BASE"/hc-df.*/d.sock)
    ok "the socket path is $socket_path" ;;
  *)
    fail "socket path is '$socket_path', want $SOCK_BASE/hc-df.XXXXXX/d.sock" ;;
esac
if [ "$SOCK_BASE" = "/tmp" ]; then
  if [ "${#socket_path}" -lt 103 ]; then
    ok "the socket path is ${#socket_path} bytes, well under the 103-byte limit of macOS"
  else
    fail "the socket path $socket_path is ${#socket_path} bytes, over the 103-byte limit of macOS"
  fi
fi

data_dir="$(plan_value "$TMP/dry.out" "data dir")"
case "$data_dir" in
  "")
    fail "--dry-run printed no data directory" ;;
  "$HOME"|"$HOME"/*)
    fail "the scratch data directory $data_dir is inside the home directory" ;;
  *)
    ok "the scratch data directory $data_dir stays outside the home directory" ;;
esac
if [ -n "$data_dir" ] && [ ! -e "$data_dir" ]; then
  ok "the scratch data directory is removed again when the run exits"
else
  fail "the scratch data directory $data_dir is still there after the run"
fi
socket_dir="$(dirname "$socket_path")"
if [ -n "$socket_path" ] && [ ! -e "$socket_dir" ]; then
  ok "the socket directory $socket_dir is removed again when the run exits"
else
  fail "the socket directory $socket_dir is still there after the run"
fi

if grep -q '^dogfood: daemon .*honeycombd -data-dir .* -socket ' "$TMP/dry.out"; then
  ok "the plan names the daemon with the data directory and the short socket"
else
  fail "the plan does not name the daemon command"
fi
if grep -q '^dogfood: launch .*honeycomb-studio -data-dir .* -socket ' "$TMP/dry.out"; then
  ok "the plan names the Studio with the data directory and the short socket"
else
  fail "the plan does not name the Studio command"
fi

printf '\n== 4/6 --dry-run --snapshot plans a read-only copy of a simulated source\n'
SRC="$TMP/fake-honeycomb"
mkdir -p "$SRC/attachments"
printf '{"theme":"midnight-plum-dark"}\n' > "$SRC/settings.json"
printf 'stand in for the hivework database\n' > "$SRC/honeycomb.db"
printf 'socket of a daemon that is gone\n' > "$SRC/honeycombd.sock"
printf 'lock of a daemon that runs elsewhere\n' > "$SRC/honeycombd.lock"
printf 'attachment\n' > "$SRC/attachments/one.txt"
ln -s "$SRC/settings.json" "$SRC/linked.json"
snapshot_checklist "$SRC" > "$TMP/src-before.txt"

rc="$(run_dogfood "$TMP/snap.out" "$TMP/snap.err" --dry-run --snapshot "$SRC")"
if [ "$rc" = "0" ]; then
  ok "--dry-run --snapshot <source> exits 0"
else
  fail "--dry-run --snapshot <source> exited $rc: $(cat "$TMP/snap.err")"
fi
SRC_REAL="$(cd "$SRC" && pwd -P)"
if grep -qF "read-only snapshot of $SRC_REAL" "$TMP/snap.out" || grep -qF "read-only snapshot of $SRC" "$TMP/snap.out"; then
  ok "the plan names the source it reads"
else
  fail "the plan does not name the snapshot source $SRC (resolved $SRC_REAL)"
fi
if grep -qF '*.sock and *.lock skipped' "$TMP/snap.out"; then
  ok "the plan names the socket and lock files it skips"
else
  fail "the plan does not name the files the snapshot skips"
fi
snap_data="$(plan_value "$TMP/snap.out" "data dir")"
if [ -n "$snap_data" ] && [ "$snap_data" != "$SRC" ] && [ ! -e "$snap_data" ]; then
  ok "the snapshot lands in $snap_data, a temporary directory of its own"
else
  fail "the snapshot copy of the plan is '$snap_data', not a temporary directory of its own"
fi
snapshot_checklist "$SRC" > "$TMP/src-after.txt"
if [ "$(cat "$TMP/src-before.txt")" = "$(cat "$TMP/src-after.txt")" ]; then
  ok "the snapshot source is untouched by the plan"
else
  fail "the snapshot source changed during the plan"
fi

printf '\n== 5/6 a data directory inside the home directory is refused\n'
ln -s "$HOME" "$TMP/home-link"
for bad in "$HOME/.honeycomb" "$HOME" "$HOME/honeycomb-dogfood-not-here" "$TMP/home-link"; do
  rc="$(run_dogfood "$TMP/refuse.out" "$TMP/refuse.err" --dry-run --data-dir "$bad")"
  if [ "$rc" = "2" ] && grep -q 'refusing data directory' "$TMP/refuse.err"; then
    ok "--data-dir $bad is refused"
  else
    fail "--data-dir $bad exited $rc without refusing: $(cat "$TMP/refuse.err")"
  fi
done
if [ ! -e "$HOME/honeycomb-dogfood-not-here" ]; then
  ok "the refused data directory below the home directory was never created"
else
  fail "a refused data directory below the home directory was created"
fi

rc="$(run_dogfood "$TMP/outside.out" "$TMP/outside.err" --dry-run --data-dir "$TMP/data-outside")"
if [ "$rc" = "0" ] && [ "$(plan_value "$TMP/outside.out" "data dir")" = "$TMP/data-outside" ]; then
  ok "--data-dir outside the home directory is planned as given"
else
  fail "--data-dir outside the home directory exited $rc with plan '$(plan_value "$TMP/outside.out" "data dir")'"
fi
if [ ! -e "$TMP/data-outside" ]; then
  ok "--dry-run does not create the data directory it only plans"
else
  fail "--dry-run created the data directory $TMP/data-outside"
fi

rc="$(run_dogfood "$TMP/unknown.out" "$TMP/unknown.err" --dry-run --not-a-flag)"
if [ "$rc" = "2" ] && grep -q 'unknown argument' "$TMP/unknown.err"; then
  ok "an unknown flag is refused"
else
  fail "an unknown flag exited $rc without being refused: $(cat "$TMP/unknown.err")"
fi
rc="$(run_dogfood "$TMP/novalue.out" "$TMP/novalue.err" --dry-run --data-dir)"
if [ "$rc" = "2" ] && grep -q 'needs a value' "$TMP/novalue.err"; then
  ok "--data-dir without a value is refused"
else
  fail "--data-dir without a value exited $rc: $(cat "$TMP/novalue.err")"
fi
rc="$(run_dogfood "$TMP/nosource.out" "$TMP/nosource.err" --dry-run --snapshot "$TMP/no-such-source")"
if [ "$rc" = "2" ] && grep -q 'not a directory' "$TMP/nosource.err"; then
  ok "--snapshot of a source that is not a directory is refused"
else
  fail "--snapshot of a missing source exited $rc: $(cat "$TMP/nosource.err")"
fi

printf '\n== 6/6 a full run against a stand in toolchain\n'
FAKE_BIN="$TMP/fakebin"
FAKE_GOCACHE="$TMP/fake-gocache"
mkdir -p "$FAKE_BIN" "$FAKE_GOCACHE"

# A stand in for the Go toolchain of scripts/dogfood.sh: it names the build
# cache when asked, and writes a stub for every binary it is asked to build. The
# stub of honeycombd lists the data directory it was given and binds the unix
# socket it was given, so the launcher waits for it and its cleanup is visible;
# every other stub records its arguments and ends, so no window is ever opened.
cat > "$FAKE_BIN/go" <<'FAKEGO'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  env)
    if [ "${2:-}" = "GOCACHE" ]; then
      printf '%s\n' "$FAKE_GOCACHE"
    fi
    exit 0 ;;
  build)
    shift
    out=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -o)
          out="${2:-}"
          shift 2 ;;
        *)
          shift ;;
      esac
    done
    if [ -z "$out" ]; then
      printf 'fake go: a build without -o\n' >&2
      exit 1
    fi
    name="$(basename "$out")"
    printf '%s\n' "$name" >> "$FAKE_BUILD_LOG"
    case "$name" in
      honeycombd)
        cat > "$out" <<'STUB'
#!/usr/bin/env python3
import os
import socket
import sys
import time

args = sys.argv[1:]
socket_path = ""
data_dir = ""
for index, arg in enumerate(args):
    if arg == "-socket" and index + 1 < len(args):
        socket_path = args[index + 1]
    if arg == "-data-dir" and index + 1 < len(args):
        data_dir = args[index + 1]
if not socket_path:
    sys.exit("fake honeycombd: no -socket")
log = os.environ.get("FAKE_DAEMON_LOG", "")
if log:
    with open(log, "a") as handle:
        for entry in sorted(os.listdir(data_dir) if data_dir else []):
            handle.write("data-dir %s\n" % entry)
        handle.write("socket %s\n" % socket_path)
if os.path.exists(socket_path):
    os.unlink(socket_path)
server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
server.bind(socket_path)
server.listen(1)
sys.stdout.write("fake honeycombd listening on %s\n" % socket_path)
sys.stdout.flush()
deadline = time.time() + 30
while time.time() < deadline:
    time.sleep(0.2)
STUB
        ;;
      *)
        cat > "$out" <<'STUB'
#!/usr/bin/env bash
printf '%s %s\n' "$(basename "$0")" "$*" >> "$FAKE_LAUNCH_LOG"
exit 0
STUB
        ;;
    esac
    chmod +x "$out"
    exit 0 ;;
esac
printf 'fake go: unsupported call %s\n' "$*" >&2
exit 1
FAKEGO
chmod +x "$FAKE_BIN/go"

export FAKE_GOCACHE
export FAKE_BUILD_LOG="$TMP/builds.log"
export FAKE_LAUNCH_LOG="$TMP/launches.log"
export FAKE_DAEMON_LOG="$TMP/daemons.log"

run_with_standin() {
  local out="$1" err="$2"
  shift 2
  local rc=0
  PATH="$FAKE_BIN:$PATH" bash "$SCRIPT" "$@" >"$out" 2>"$err" || rc=$?
  printf '%s' "$rc"
}

if ! command -v python3 >/dev/null 2>&1; then
  printf '  note  python3 is not available; the run case of the stand in toolchain is skipped\n'
else
  rc="$(run_with_standin "$TMP/run.out" "$TMP/run.err" --snapshot "$SRC")"
  if [ "$rc" = "0" ]; then
    ok "a run of the snapshot source exits 0"
  else
    fail "a run of the snapshot source exited $rc: $(cat "$TMP/run.err")"
  fi
  missing=""
  for name in honeycombd workbee honeycomb-studio; do
    if ! grep -qx "$name" "$FAKE_BUILD_LOG" 2>/dev/null; then
      missing="$missing $name"
    fi
  done
  if [ -z "$missing" ]; then
    ok "the run built honeycombd, workbee and honeycomb-studio"
  else
    fail "the run never built:$missing"
  fi

  run_data="$(plan_value "$TMP/run.out" "data dir")"
  run_socket="$(plan_value "$TMP/run.out" socket)"
  if grep -qF "honeycomb-studio -data-dir $run_data -socket $run_socket" "$FAKE_LAUNCH_LOG" 2>/dev/null; then
    ok "the Studio was started against the snapshot copy and its short socket"
  else
    fail "the Studio was not started against $run_data and $run_socket: $(cat "$FAKE_LAUNCH_LOG" 2>/dev/null || true)"
  fi

  if grep -qx 'data-dir settings.json' "$FAKE_DAEMON_LOG" 2>/dev/null \
    && grep -qx 'data-dir honeycomb.db' "$FAKE_DAEMON_LOG" 2>/dev/null \
    && grep -qx 'data-dir attachments' "$FAKE_DAEMON_LOG" 2>/dev/null; then
    ok "the daemon of the run reads the copied data of the source"
  else
    fail "the daemon of the run did not read the copied data: $(cat "$FAKE_DAEMON_LOG" 2>/dev/null || true)"
  fi
  for skipped in honeycombd.sock honeycombd.lock linked.json; do
    if grep -qx "data-dir $skipped" "$FAKE_DAEMON_LOG" 2>/dev/null; then
      fail "the snapshot copy kept $skipped"
    else
      ok "the snapshot copy leaves out $skipped"
    fi
  done

  if [ -n "$run_data" ] && [ ! -e "$run_data" ]; then
    ok "the snapshot copy is removed when the run ends"
  else
    fail "the snapshot copy $run_data is still there after the run"
  fi
  if [ -n "$run_socket" ] && [ ! -e "$(dirname "$run_socket")" ]; then
    ok "the socket directory is removed when the run ends"
  else
    fail "the socket directory of $run_socket is still there after the run"
  fi
  if grep -q '^dogfood: kept' "$TMP/run.out"; then
    fail "the run kept something it promised to remove"
  else
    ok "the run keeps nothing it promised to remove"
  fi
  snapshot_checklist "$SRC" > "$TMP/src-final.txt"
  if [ "$(cat "$TMP/src-before.txt")" = "$(cat "$TMP/src-final.txt")" ]; then
    ok "the snapshot source is untouched by the run"
  else
    fail "the snapshot source changed during the run"
  fi

  : > "$FAKE_LAUNCH_LOG"
  rc="$(run_with_standin "$TMP/nolaunch.out" "$TMP/nolaunch.err" --no-launch)"
  if [ "$rc" = "0" ]; then
    ok "--no-launch exits 0"
  else
    fail "--no-launch exited $rc: $(cat "$TMP/nolaunch.err")"
  fi
  if grep -q 'honeycomb-studio' "$FAKE_LAUNCH_LOG" 2>/dev/null; then
    fail "--no-launch started the Studio"
  else
    ok "--no-launch builds without starting the Studio"
  fi
  kept_bins="$(grep -m 1 '^dogfood: kept binaries in ' "$TMP/nolaunch.out" | sed 's/^dogfood: kept binaries in //' || true)"
  if [ -n "$kept_bins" ] && [ -x "$kept_bins/honeycombd" ] && [ -x "$kept_bins/workbee" ] && [ -x "$kept_bins/honeycomb-studio" ]; then
    ok "--no-launch keeps the three binaries in $kept_bins"
    rm -rf "$kept_bins"
  else
    fail "--no-launch did not keep the binaries (kept '$kept_bins')"
  fi
  nolaunch_data="$(plan_value "$TMP/nolaunch.out" "data dir")"
  if [ -n "$nolaunch_data" ] && [ ! -e "$nolaunch_data" ]; then
    ok "--no-launch removes the data directory it never used"
  else
    fail "--no-launch left the data directory $nolaunch_data behind"
  fi

  rc="$(run_with_standin "$TMP/keep.out" "$TMP/keep.err" --scratch --keep-data)"
  if [ "$rc" = "0" ]; then
    ok "a run with --keep-data exits 0"
  else
    fail "a run with --keep-data exited $rc: $(cat "$TMP/keep.err")"
  fi
  kept_data="$(grep -m 1 '^dogfood: kept data directory ' "$TMP/keep.out" | sed 's/^dogfood: kept data directory //' || true)"
  if [ -n "$kept_data" ] && [ -d "$kept_data" ]; then
    ok "--keep-data keeps the temporary data directory $kept_data"
    rm -rf "$kept_data"
  else
    fail "--keep-data did not keep the data directory (kept '$kept_data')"
  fi
fi

printf '\n'
if [ "$FAILED" -gt 0 ]; then
  printf 'scripts/dogfood_test.sh: %d case(s) failed\n' "$FAILED" >&2
  exit 1
fi
printf 'scripts/dogfood_test.sh: %d case(s) passed\n' "$PASSED"
