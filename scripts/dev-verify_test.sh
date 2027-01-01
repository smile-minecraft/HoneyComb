#!/usr/bin/env bash
# Tests for the development loop: scripts/dev-verify.sh, the parallel stages of
# scripts/verify.sh and the isolated data directory of scripts/dev-watch.sh.
#
# Usage:
#   bash scripts/dev-verify_test.sh
#
# The package selection cases read the package graph of the working tree, so they
# need a Go toolchain and the go.work workspace; nothing here needs the network.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PASSED=0
FAILED=0
TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dev-verify-test.XXXXXX")"

cleanup() {
  rm -rf "$TMP"
}
trap cleanup EXIT

ok() {
  PASSED=$((PASSED + 1))
  printf '  ok    %s\n' "$1"
}

fail() {
  FAILED=$((FAILED + 1))
  printf '  FAIL  %s\n' "$1"
}

# list_affected <path> [extra args ...] prints the selected package import paths.
list_affected() {
  local path="$1"
  shift
  bash "$REPO_ROOT/scripts/dev-verify.sh" --list --changed "$path" "$@" 2>/dev/null
}

# expect_affected <path> <pattern> <what it proves> [extra args ...]
expect_affected() {
  local path="$1" pattern="$2" what="$3"
  shift 3
  local selected
  selected="$(list_affected "$path" "$@" | sort)"
  if printf '%s\n' "$selected" | grep -Eq -- "$pattern"; then
    ok "$what"
  else
    fail "$what ($path selected: $(printf '%s' "$selected" | tr '\n' ' '))"
  fi
}

# expect_not_affected <path> <pattern> <what it proves> [extra args ...]
expect_not_affected() {
  local path="$1" pattern="$2" what="$3"
  shift 3
  local selected
  selected="$(list_affected "$path" "$@" | sort)"
  if printf '%s\n' "$selected" | grep -Eq -- "$pattern"; then
    fail "$what ($path selected: $(printf '%s' "$selected" | tr '\n' ' '))"
  else
    ok "$what"
  fi
}

printf '== 1/4 dev-verify.sh expands the reverse dependencies across the six modules\n'

PROTOCOL_SOURCE="$(cd "$REPO_ROOT" && ls pkg/protocol/*.go | grep -v '_test[.]go$' | head -n 1)"
expect_affected "$PROTOCOL_SOURCE" '/honeycomb/internal/' \
  "a change in pkg/protocol reaches the honeycomb packages that import it"
expect_affected "$PROTOCOL_SOURCE" '/workbee/' \
  "a change in pkg/protocol reaches the workbee packages that import it"
expect_affected "$PROTOCOL_SOURCE" '/apps/desktop/' \
  "a change in pkg/protocol reaches a package of another module (apps/desktop)"

expect_affected "workbee/pkg/swarm/heavy.go" '/honeycomb/internal/embeddedbee$' \
  "a change in workbee/pkg/swarm reaches the embedded bridge that imports it"
expect_not_affected "workbee/pkg/swarm/heavy.go" '/cmd/' \
  "the end-to-end command suites are left to scripts/verify.sh by default"
expect_affected "workbee/pkg/swarm/heavy.go" '/honeycomb/cmd/honeycombd$' \
  "--include-expensive runs the end-to-end command suite as well" --include-expensive

expect_affected "honeycomb/internal/execgate/gate.go" '/honeycomb/internal/capbroker$' \
  "a change in the execgate reaches the capbroker that shares the gate"
# A package only the tests of another package import is still a dependency of that
# package: the tests of A import B, so a change in B reaches A.
expect_affected "apps/desktop/internal/daemonlink/daemontest/daemontest.go" \
  '/apps/desktop/internal/daemonlink$' \
  "a change in a package only a test file imports reaches the package whose tests need it"
detail="$(list_affected honeycomb/internal/execgate/process_test.go | wc -l | tr -d ' ')"
if [ "$detail" = "1" ]; then
  ok "a _test.go change stops at its own package"
else
  fail "a _test.go change selected $detail packages, want only its own package"
fi

expect_affected "honeycomb/go.mod" '/honeycomb/' \
  "a module go.mod reaches the packages of that module"
expect_not_affected "honeycomb/go.mod" '/workbee/' \
  "a module go.mod stays inside the module it belongs to"
expect_affected "go.work" '/apps/mobile/' \
  "a go.work change reaches every module of the workspace"
nothing="$(list_affected README.md | wc -l | tr -d ' ')"
if [ "$nothing" = "0" ]; then
  ok "a file outside the modules selects no package"
else
  fail "README.md selected $nothing package(s), want none"
fi

printf '\n== 2/4 dev-verify.sh verifies a single file change inside the 15 second budget\n'

# The development loop budget: one changed file, one go test run. A test file
# change costs the package graph plus one package; a source change of a leaf
# package costs the graph plus that package and its dependents.
budget_seconds="${DEV_VERIFY_BUDGET_SECONDS:-15}"
started=$SECONDS
bash "$REPO_ROOT/scripts/dev-verify.sh" --changed honeycomb/internal/execgate/process_test.go \
  > "$TMP/test-change.out" 2> "$TMP/test-change.err"
elapsed=$((SECONDS - started))
if [ "$elapsed" -le "$budget_seconds" ]; then
  ok "one changed test file verified in ${elapsed}s (budget ${budget_seconds}s)"
else
  fail "one changed test file took ${elapsed}s, over the ${budget_seconds}s budget"
fi
if grep -q '^ok' "$TMP/test-change.out"; then
  ok "the changed package really ran its tests"
else
  fail "the changed package reported no passing test: $(cat "$TMP/test-change.out")"
fi

started=$SECONDS
bash "$REPO_ROOT/scripts/dev-verify.sh" --changed hivework/internal/migrate/migrate.go \
  > "$TMP/source-change.out" 2> "$TMP/source-change.err"
elapsed=$((SECONDS - started))
# A leaf source file: the package and its dependents, no end-to-end suite.
if [ "$elapsed" -le "$((budget_seconds * 2))" ]; then
  ok "one changed source file of a leaf package verified in ${elapsed}s"
else
  fail "one changed source file took ${elapsed}s, over the $((budget_seconds * 2))s budget"
fi
if grep -q 'hivework/internal/migrate' "$TMP/source-change.err"; then
  ok "the source change ran the package it changed"
else
  fail "the source change did not run the package it changed"
fi

printf '\n== 3/4 verify.sh runs isolation, cross-build and wasm together and keeps race alone\n'

fake="$TMP/fake-repo"
fakebin="$TMP/fake-bin"
mkdir -p "$fake/scripts" "$fakebin" "$TMP/logs"
cp "$REPO_ROOT/scripts/verify.sh" "$fake/scripts/verify.sh"
for mod in pkg/protocol hivework workbee honeycomb apps/desktop apps/mobile; do
  mkdir -p "$fake/$mod"
  printf 'module %s\n\ngo 1.24\n' "$mod" > "$fake/$mod/go.mod"
  printf '\n' > "$fake/$mod/go.sum"
done

# A stand in for the toolchain: it names the stage it was called for, announces
# when it starts and when it stops, and takes a moment so two stages that run at
# the same time really do overlap in the log.
cat > "$fakebin/go" <<'FAKEGO'
#!/usr/bin/env bash
kind="other"
case " $* " in
  *" -race "*) kind="race" ;;
esac
if [ "${GOOS:-}" = "js" ]; then
  kind="wasm"
elif [ -n "${GOOS:-}" ] && [ "$kind" = "other" ]; then
  kind="cross-build"
elif [ "$kind" = "other" ] && [ "${GOWORK:-}" = "off" ]; then
  kind="isolation"
fi
printf 'START %s\n' "$kind" >> "$FAKE_GO_LOG"
sleep 0.15
printf 'END %s\n' "$kind" >> "$FAKE_GO_LOG"
exit "${FAKE_GO_STATUS:-0}"
FAKEGO
chmod +x "$fakebin/go"

# overlaps <log> prints every pair of stage kinds that were running at the same
# time according to the log of the stand in toolchain.
overlaps() {
  awk '
    /^START/ {
      running++
      active[$2]++
      if (running > 1) {
        for (kind in active) {
          if (kind != $2) {
            print kind "-and-" $2
          }
        }
      }
    }
    /^END/ {
      running--
      active[$2]--
      if (active[$2] <= 0) {
        delete active[$2]
      }
    }
  ' "$1"
}

PATH="$fakebin:$PATH" FAKE_GO_LOG="$TMP/logs/parallel.log" \
  bash "$fake/scripts/verify.sh" isolation cross-build wasm \
  > "$TMP/parallel.out" 2>&1
if [ "$(overlaps "$TMP/logs/parallel.log" | grep -c .)" -gt 0 ]; then
  ok "isolation, cross-build and wasm run at the same time"
else
  fail "isolation, cross-build and wasm ran one after another"
fi

# The output still reads in the order the stages were requested.
order="$(grep -n '^=== \(isolation\|cross-build\|wasm\):' "$TMP/parallel.out" | head -n 3 | cut -d: -f2- | tr '\n' ' ')"
case "$order" in
  *"=== isolation"*"=== cross-build"*"=== wasm"*)
    ok "a parallel batch still prints its stages in the requested order" ;;
  *)
    fail "the parallel batch printed: $order" ;;
esac

PATH="$fakebin:$PATH" FAKE_GO_LOG="$TMP/logs/serial.log" VERIFY_PARALLEL=0 \
  bash "$fake/scripts/verify.sh" isolation cross-build wasm \
  > "$TMP/serial.out" 2>&1
if [ "$(overlaps "$TMP/logs/serial.log" | grep -c .)" -eq 0 ]; then
  ok "VERIFY_PARALLEL=0 runs every stage one after another"
else
  fail "VERIFY_PARALLEL=0 still overlapped: $(overlaps "$TMP/logs/serial.log" | tr '\n' ' ')"
fi

PATH="$fakebin:$PATH" FAKE_GO_LOG="$TMP/logs/race.log" \
  bash "$fake/scripts/verify.sh" isolation race wasm \
  > "$TMP/race.out" 2>&1
if [ "$(overlaps "$TMP/logs/race.log" | grep -c 'race' || true)" -eq 0 ]; then
  ok "the race stage never shares the machine with another stage"
else
  fail "the race stage overlapped with: $(overlaps "$TMP/logs/race.log" | tr '\n' ' ')"
fi
if [ "$(grep -c '^START race' "$TMP/logs/race.log" || true)" -ge 1 ]; then
  ok "the race stage still ran in that batch"
else
  fail "the race stage never ran"
fi

PATH="$fakebin:$PATH" FAKE_GO_LOG="$TMP/logs/single.log" \
  bash "$fake/scripts/verify.sh" wasm > "$TMP/single.out" 2>&1
if [ "$(grep -c . "$TMP/logs/single.log")" -eq 2 ] && [ "$(grep -c '^START wasm$' "$TMP/logs/single.log")" -eq 1 ]; then
  ok "a single stage name runs only that stage"
else
  fail "a single stage name ran: $(tr '\n' ' ' < "$TMP/logs/single.log")"
fi

if PATH="$fakebin:$PATH" FAKE_GO_LOG="$TMP/logs/unknown.log" \
  bash "$fake/scripts/verify.sh" wasmm > "$TMP/unknown.out" 2>&1; then
  fail "an unknown stage name was accepted"
else
  ran=0
  if [ -f "$TMP/logs/unknown.log" ]; then
    ran="$(grep -c . "$TMP/logs/unknown.log" || true)"
  fi
  if [ "$ran" -eq 0 ]; then
    ok "an unknown stage name fails before any stage runs"
  else
    fail "an unknown stage name still ran $ran stage command(s)"
  fi
fi

printf '\n== 4/4 dev-watch.sh keeps the shared build cache and an isolated data directory\n'

bash "$REPO_ROOT/scripts/dev-watch.sh" --dry-run --run > "$TMP/watch-dry.out" 2>&1
shared_cache="$(cd "$REPO_ROOT" && go env GOCACHE)"
if grep -q "GOCACHE    $shared_cache" "$TMP/watch-dry.out"; then
  ok "dev-watch uses the shared Go build cache"
else
  fail "dev-watch resolved GOCACHE to something else: $(grep GOCACHE "$TMP/watch-dry.out")"
fi
watched_data_dir="$(awk '/^dev-watch: data dir/ { print $4 }' "$TMP/watch-dry.out")"
if [ -z "$watched_data_dir" ]; then
  fail "dev-watch printed no data directory"
else
  case "$watched_data_dir" in
    "$HOME"/*)
      fail "dev-watch resolved its data directory inside the home directory: $watched_data_dir" ;;
    *)
      ok "dev-watch runs the daemon against a scratch data directory outside the home directory" ;;
  esac
  if [ "$watched_data_dir" = "$HOME/.honeycomb" ]; then
    fail "dev-watch resolved its data directory to ~/.honeycomb"
  else
    ok "dev-watch never points the daemon at ~/.honeycomb"
  fi
  if [ -e "$watched_data_dir" ]; then
    fail "dev-watch left its scratch data directory behind: $watched_data_dir"
  else
    ok "dev-watch removes its scratch data directory when it exits"
  fi
fi
if grep -q -- "-data-dir $watched_data_dir" "$TMP/watch-dry.out"; then
  ok "dev-watch passes -data-dir to the daemon it starts"
else
  fail "dev-watch never passed -data-dir: $(grep 'dev-watch: run' "$TMP/watch-dry.out")"
fi

if bash "$REPO_ROOT/scripts/dev-watch.sh" --dry-run --data-dir "$HOME/.honeycomb" \
  > "$TMP/watch-home.out" 2>&1; then
  fail "dev-watch accepted ~/.honeycomb as its data directory"
else
  ok "dev-watch refuses ~/.honeycomb as its data directory"
fi
if bash "$REPO_ROOT/scripts/dev-watch.sh" --dry-run --data-dir "$HOME/honeycomb-scratch" \
  > "$TMP/watch-home2.out" 2>&1; then
  fail "dev-watch accepted a data directory inside the home directory"
else
  ok "dev-watch refuses any data directory inside the home directory"
fi

if bash "$REPO_ROOT/scripts/dev-watch.sh" --once --target ./honeycomb/internal/execgate \
  > "$TMP/watch-once.out" 2>&1; then
  if grep -q 'dev-watch: built' "$TMP/watch-once.out"; then
    ok "a one shot build compiles the target with the shared cache"
  else
    fail "a one shot build printed no build result: $(tail -n 3 "$TMP/watch-once.out")"
  fi
else
  fail "a one shot build failed: $(tail -n 5 "$TMP/watch-once.out")"
fi
if grep -q 'dev-watch: run        (disabled' "$TMP/watch-once.out"; then
  ok "a one shot build starts no daemon unless --run asks for one"
else
  fail "a one shot build tried to start a daemon"
fi

if [ "$FAILED" -gt 0 ]; then
  printf '\nscripts/dev-verify_test.sh: %d case(s) failed\n' "$FAILED" >&2
  exit 1
fi

printf '\nscripts/dev-verify_test.sh: %d case(s) passed\n' "$PASSED"
