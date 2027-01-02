#!/usr/bin/env bash
# HoneyComb zero-mock golden-path end-to-end verification.
#
# Builds hc, honeycombd, workbee and hivework once with CGO_ENABLED=0 and
# exercises real subprocesses against an isolated data directory and short
# Unix domain socket:
#   - starts honeycombd (no network, no real LLM, no secrets, never touches ~/.honeycomb)
#   - verifies hc status --json
#   - creates and registers 3 temporary git repositories
#   - creates plan/task work items and a session, verifying hc work list --json
#   - reads daemon events via hc events --json and checks JSON outputs & exit codes
#   - cleanly shuts down honeycombd and verifies exit code 0
#
# Usage: bash scripts/e2e-golden.sh

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

for tool in go git python3; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'scripts/e2e-golden.sh: required tool not found in PATH: %s\n' "$tool" >&2
    exit 1
  fi
done

# Short socket directory under /tmp so macOS stays well below the 103-byte
# sockaddr_un.sun_path limit.
SOCK_DIR="$(mktemp -d /tmp/hg.XXXXXX)"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-e2e-golden.XXXXXX")"
BIN_DIR="$WORK_DIR/bin"
DATA_DIR="$WORK_DIR/data"
REPOS_DIR="$WORK_DIR/repos"
SOCK_PATH="$SOCK_DIR/d.sock"
DAEMON_LOG="$WORK_DIR/honeycombd.log"
DAEMON_PID=""

mkdir -p "$BIN_DIR" "$DATA_DIR" "$REPOS_DIR"

cleanup() {
  local rc=$?
  if [ -n "$DAEMON_PID" ] && kill -0 "$DAEMON_PID" 2>/dev/null; then
    kill -TERM "$DAEMON_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
        break
      fi
      sleep 0.2
    done
    if kill -0 "$DAEMON_PID" 2>/dev/null; then
      kill -KILL "$DAEMON_PID" 2>/dev/null || true
    fi
    wait "$DAEMON_PID" 2>/dev/null || true
  fi
  if [ "$rc" -ne 0 ] && [ -f "$DAEMON_LOG" ]; then
    printf '\n--- honeycombd log ---\n' >&2
    cat "$DAEMON_LOG" >&2
    printf -- '--- end honeycombd log ---\n' >&2
  fi
  rm -rf "$SOCK_DIR" "$WORK_DIR"
}
trap cleanup EXIT INT TERM

# Isolate all daemon/CLI state from the user's real ~/.honeycomb.
export HONEYCOMB_DATA_DIR="$DATA_DIR"
export HONEYCOMB_SOCKET="$SOCK_PATH"
export HONEYCOMBD_BIN="$BIN_DIR/honeycombd"

pass() { printf '  ok    %s\n' "$1"; }

rpc_call() {
  local method="$1"
  local params="${2:-null}"
  python3 - "$SOCK_PATH" "$method" "$params" <<'PY'
import http.client
import json
import socket
import sys

sock_path, method, params_raw = sys.argv[1], sys.argv[2], sys.argv[3]
params = json.loads(params_raw)

class UnixHTTPConnection(http.client.HTTPConnection):
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(10.0)
        s.connect(sock_path)
        self.sock = s

payload = {"jsonrpc": "2.0", "id": 1, "method": method}
if params is not None:
    payload["params"] = params

conn = UnixHTTPConnection("honeycomb.local")
try:
    conn.request(
        "POST",
        "/rpc",
        body=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json"},
    )
    resp = conn.getresponse()
    body = resp.read().decode("utf-8")
finally:
    conn.close()

if resp.status != 200:
    sys.stderr.write("RPC %s HTTP %d: %s\n" % (method, resp.status, body))
    sys.exit(1)

doc = json.loads(body)
if doc.get("error"):
    sys.stderr.write("RPC %s error: %s\n" % (method, json.dumps(doc["error"])))
    sys.exit(1)

sys.stdout.write(json.dumps(doc.get("result")))
PY
}

printf '== 1/6 build hc, honeycombd, workbee, hivework (CGO_ENABLED=0)\n'
(cd "$REPO_ROOT/hivework" && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$BIN_DIR/hivework" ./cmd/hivework)
(cd "$REPO_ROOT/workbee" && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$BIN_DIR/workbee" ./cmd/workbee)
(cd "$REPO_ROOT/honeycomb" && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$BIN_DIR/honeycombd" ./cmd/honeycombd)
(cd "$REPO_ROOT/honeycomb" && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$BIN_DIR/hc" ./cmd/hc)

"$BIN_DIR/workbee" version >/dev/null
"$BIN_DIR/hivework" --version >/dev/null
pass "built all four binaries and verified workbee + hivework CLIs"

printf '\n== 2/6 start honeycombd and verify hc status --json\n'
"$BIN_DIR/honeycombd" \
  -data-dir "$DATA_DIR" \
  -socket "$SOCK_PATH" \
  -agent none \
  -credential-key file \
  >"$DAEMON_LOG" 2>&1 &
DAEMON_PID=$!

status_json=""
ready=0
for _ in $(seq 1 50); do
  if ! kill -0 "$DAEMON_PID" 2>/dev/null; then
    printf 'scripts/e2e-golden.sh: honeycombd exited unexpectedly during startup\n' >&2
    exit 1
  fi
  if status_json="$("$BIN_DIR/hc" status --json 2>/dev/null)"; then
    ready=1
    break
  fi
  sleep 0.2
done

if [ "$ready" -ne 1 ]; then
  printf 'scripts/e2e-golden.sh: timed out waiting for honeycombd on %s\n' "$SOCK_PATH" >&2
  exit 1
fi

python3 - "$status_json" <<'PY'
import json
import sys

doc = json.loads(sys.argv[1])
health = doc.get("health", doc)
assert health.get("status") == "ok", f"unexpected status: {doc}"
assert health.get("ok") is True, f"unexpected ok flag: {doc}"
assert health.get("protocolVersion"), f"missing protocolVersion: {doc}"
PY
pass "honeycombd started on $SOCK_PATH and hc status --json returned healthy"

printf '\n== 3/6 create and register 3 temporary git repositories\n'
project_ids=()
for idx in 1 2 3; do
  repo_path="$REPOS_DIR/repo-$idx"
  mkdir -p "$repo_path"
  git -C "$repo_path" init -q
  git -C "$repo_path" config user.name "HoneyComb Golden E2E"
  git -C "$repo_path" config user.email "golden@example.invalid"
  printf '# golden-repo-%d\n' "$idx" > "$repo_path/README.md"
  git -C "$repo_path" add README.md
  git -C "$repo_path" commit -q -m "initial commit"

  reg_params="$(python3 -c 'import json,sys; print(json.dumps({"name": sys.argv[1], "rootPath": sys.argv[2]}))' "golden-repo-$idx" "$repo_path")"
  reg_out="$(rpc_call "project.register" "$reg_params")"
  pid="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d.get("id") and d.get("name")==sys.argv[2], d; print(d["id"])' "$reg_out" "golden-repo-$idx")"
  project_ids+=("$pid")
done

projects_out="$(rpc_call "project.list" "null")"
python3 - "$projects_out" "${project_ids[@]}" <<'PY'
import json
import sys

projects = json.loads(sys.argv[1])
want = set(sys.argv[2:])
got = {p.get("id") for p in projects}
assert len(projects) == 3, f"expected 3 projects, got {len(projects)}: {projects}"
assert want == got, f"project id mismatch: want={want} got={got}"
PY

contracts_json="$("$BIN_DIR/hivework" verify-contracts --root "$REPOS_DIR/repo-1" --json)"
python3 -c 'import json,sys; json.loads(sys.argv[1])' "$contracts_json"
pass "registered 3 temp git repos and verified project.list + hivework verify-contracts --json"

printf '\n== 4/6 create work items and session\n'
primary_project="${project_ids[0]}"

plan_params="$(python3 -c 'import json,sys; print(json.dumps({"projectId": sys.argv[1], "kind": "plan", "title": "Golden E2E plan"}))' "$primary_project")"
plan_out="$(rpc_call "work.create" "$plan_params")"
plan_id="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d.get("workId"), d; print(d["workId"])' "$plan_out")"

task_params="$(python3 -c 'import json,sys; print(json.dumps({"projectId": sys.argv[1], "kind": "task", "parentId": sys.argv[2], "title": "Golden E2E task", "acceptance": ["daemon and cli agree"]}))' "$primary_project" "$plan_id")"
task_out="$(rpc_call "work.create" "$task_params")"
task_id="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d.get("workId"), d; print(d["workId"])' "$task_out")"

work_list_json="$("$BIN_DIR/hc" work list --project "$primary_project" --json)"
python3 - "$work_list_json" "$plan_id" "$task_id" <<'PY'
import json
import sys

doc = json.loads(sys.argv[1])
items = doc if isinstance(doc, list) else doc.get("items", doc.get("work", []))
ids = {item.get("workId") for item in items}
assert sys.argv[2] in ids, f"missing plan {sys.argv[2]} in {doc}"
assert sys.argv[3] in ids, f"missing task {sys.argv[3]} in {doc}"
PY

session_params="$(python3 -c 'import json,sys; print(json.dumps({"projectId": sys.argv[1], "title": "Golden E2E session"}))' "$primary_project")"
session_out="$(rpc_call "session.create" "$session_params")"
session_id="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d.get("id") and d.get("projectId")==sys.argv[2], d; print(d["id"])' "$session_out" "$primary_project")"

sessions_out="$(rpc_call "session.list" "null")"
python3 - "$sessions_out" "$session_id" <<'PY'
import json
import sys

sessions = json.loads(sys.argv[1])
ids = {s.get("id") for s in sessions}
assert sys.argv[2] in ids, f"session {sys.argv[2]} not in session.list: {sessions}"
PY
pass "created plan, task and session; verified hc work list --json and session.list"

printf '\n== 5/6 read events via hc events --json\n'
events_json="$("$BIN_DIR/hc" events --after 0 --limit 50 --json)"
python3 - "$events_json" <<'PY'
import json
import sys

doc = json.loads(sys.argv[1])
events = doc if isinstance(doc, list) else doc.get("events", [])
assert len(events) >= 4, f"expected at least 4 events, got {len(events)}: {doc}"
types = {e.get("type") for e in events}
assert "project.registered" in types, f"missing project.registered event: {types}"
assert "work.changed" in types, f"missing work.changed event: {types}"
seqs = [e.get("seq", 0) for e in events]
assert seqs == sorted(seqs) and seqs[0] >= 1, f"non-monotonic event seqs: {seqs}"
PY
pass "hc events --json returned ordered project.registered and work.changed events"

printf '\n== 6/6 cleanly stop honeycombd\n'
rpc_call "system.shutdown" "null" >/dev/null
daemon_rc=0
wait "$DAEMON_PID" || daemon_rc=$?
DAEMON_PID=""
if [ "$daemon_rc" -ne 0 ]; then
  printf 'scripts/e2e-golden.sh: honeycombd exited with status %d after system.shutdown\n' "$daemon_rc" >&2
  exit 1
fi

if "$BIN_DIR/hc" status --json >/dev/null 2>&1; then
  printf 'scripts/e2e-golden.sh: hc status --json unexpectedly succeeded after shutdown\n' >&2
  exit 1
fi
pass "honeycombd stopped cleanly with exit code 0 and socket is closed"

printf '\nscripts/e2e-golden.sh: golden-path E2E verification passed\n'
