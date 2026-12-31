#!/usr/bin/env bash
# Tests that the release configuration, the CI workflows and the documentation
# keep telling the truth about the tree they describe.
#
# Every case pins one contract that a static review can check without building
# or signing anything: the version a released binary reports, the list of
# binaries the snapshot smoke runs, the cleanup of temporary signing material,
# the test timeouts, and the standalone build instructions. Nothing here needs
# the network, a macOS host, Xcode or any release secret.
#
# Usage:
#   bash scripts/release-config_test.sh

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PASSED=0
FAILED=0

ok() {
  PASSED=$((PASSED + 1))
  printf '  ok    %s\n' "$1"
}

fail() {
  FAILED=$((FAILED + 1))
  printf '  FAIL  %s\n' "$1"
}

# expect_contains <relative path> <fixed string> <what it proves>
expect_contains() {
  local file="$1" needle="$2" what="$3"
  if [ ! -f "$REPO_ROOT/$file" ]; then
    fail "$what ($file is missing)"
    return 0
  fi
  if grep -Fq -- "$needle" "$REPO_ROOT/$file"; then
    ok "$what"
  else
    fail "$what ($file does not contain: $needle)"
  fi
}

# expect_absent <relative path> <fixed string> <what it proves>
expect_absent() {
  local file="$1" needle="$2" what="$3"
  if [ ! -f "$REPO_ROOT/$file" ]; then
    fail "$what ($file is missing)"
    return 0
  fi
  if grep -Fq -- "$needle" "$REPO_ROOT/$file"; then
    fail "$what ($file still contains: $needle)"
  else
    ok "$what"
  fi
}

# expect_count_at_least <relative path> <fixed string> <count> <what it proves>
expect_count_at_least() {
  local file="$1" needle="$2" want="$3" what="$4"
  local got=0
  if [ -f "$REPO_ROOT/$file" ]; then
    got="$(grep -Fc -- "$needle" "$REPO_ROOT/$file" || true)"
  fi
  if [ "$got" -ge "$want" ]; then
    ok "$what"
  else
    fail "$what ($file has $got occurrence(s) of '$needle', expected at least $want)"
  fi
}

# build_block <id> prints the GoReleaser build block of one build id.
build_block() {
  awk -v id="$1" '
    /^  - id: / { inside = ($0 == "  - id: " id) }
    /^archives:/ { inside = 0 }
    inside { print }
  ' "$REPO_ROOT/.goreleaser.yaml"
}

# release_job <name> prints one job of release.yml.
release_job() {
  awk -v name="$1" '
    /^  [a-z0-9-]+:$/ { inside = ($0 == "  " name ":") }
    /^[a-z]/ { if ($0 !~ /^  /) inside = 0 }
    inside { print }
  ' "$REPO_ROOT/.github/workflows/release.yml"
}

printf '== 1/6 released binaries report the tagged version\n'

for id in hivework workbee honeycombd hc honeycomb-desktop honeycomb-studio honeycomb-mobile honeycomb-companion; do
  block="$(build_block "$id")"
  if [ -z "$block" ]; then
    fail "GoReleaser build $id exists"
    continue
  fi
  if printf '%s\n' "$block" | grep -Eq -- '-X main\.(version|Version)=\{\{ \.Version \}\}'; then
    ok "GoReleaser build $id injects the release version"
  else
    fail "GoReleaser build $id does not inject the release version"
  fi
done

printf '\n== 2/6 the snapshot and host smoke runs cover all eight binaries\n'

expect_contains "scripts/release-snapshot.sh" '"honeycomb-companion": (["-version"], f"honeycomb-companion {version}")' \
  "the snapshot smoke runs honeycomb-companion"
expect_contains "scripts/release-snapshot.sh" 'for build_id, (args, expected_substr) in smoke_cmds.items():' \
  "the snapshot smoke walks every binary it built"
expect_contains "scripts/release-smoke.sh" 'run_smoke honeycomb-companion "honeycomb-companion $SMOKE_VERSION " -version' \
  "the host smoke asserts the version the companion was built with"

printf '\n== 3/6 a release job removes the signing material it created\n'

expect_count_at_least ".github/workflows/release.yml" 'security delete-keychain' 2 \
  "every macOS signing job deletes its temporary keychain"
studio_cleanup="$(release_job studio-dmg | grep -Fc 'Remove temporary signing material' || true)"
if [ "$studio_cleanup" -ge 1 ]; then
  ok "the Studio DMG job cleans up its signing material"
else
  fail "the Studio DMG job leaves its temporary keychain behind"
fi
expect_absent ".github/workflows/release.yml" 'only the release job is allowed to write' \
  "the workflow comment names every job that writes"

printf '\n== 4/6 the workflows document what they trigger on\n'

expect_contains ".github/workflows/release.yml" 'workflow_dispatch:' \
  "release.yml keeps its manual trigger"
expect_contains "docs/cli.md" 'workflow_dispatch' \
  "docs/cli.md documents the manual release trigger"
expect_contains "CONTRIBUTING.md" 'workflow_dispatch' \
  "CONTRIBUTING.md documents the manual release trigger"

printf '\n== 5/6 tests carry an explicit timeout\n'

expect_contains "scripts/test.sh" '-timeout 30m' "scripts/test.sh bounds the suite with a 30 minute timeout"
expect_count_at_least ".github/workflows/ci.yml" '-timeout 30m' 2 \
  "the CI test jobs bound their suites with a 30 minute timeout"

printf '\n== 6/6 the standalone build instructions match what works\n'

expect_absent "CONTRIBUTING.md" 'cd hivework && GOWORK=off go build' \
  "CONTRIBUTING.md no longer documents a GOWORK=off build that cannot resolve pkg/protocol"
expect_absent "docs/cli.md" 'build standalone outside the workspace' \
  "docs/cli.md no longer claims a bare GOWORK=off build"
expect_absent ".goreleaser.yaml" 'builds with GOWORK=off' \
  ".goreleaser.yaml no longer claims module tags build with GOWORK=off"
expect_contains "scripts/verify.sh" 'for mod in hivework workbee honeycomb apps/desktop apps/mobile' \
  "verify.sh isolation covers every module that depends on pkg/protocol"
expect_contains "scripts/verify.sh" 'GOWORK=off CGO_ENABLED=0 go vet' \
  "verify.sh isolation also vets the standalone build"
expect_contains "scripts/verify.sh" "-exec 'env -u GOWORK'" \
  "verify.sh isolation lets the nested fixture builds of the test binaries resolve the sibling modules"
expect_contains ".github/workflows/ci.yml" 'Verify all six modules build, vet and test with GOWORK=off' \
  "the CI isolation step names every module it covers"
expect_contains "docs/cli.md" 'honeycombd mcp-cap' \
  "docs/cli.md documents the honeycombd mcp-cap bridge"
expect_contains "docs/cli.md" 'steer_task' \
  "docs/cli.md lists steer_task among the dispatch tools"
expect_contains "workbee/README.md" 'workbee version' \
  "workbee/README.md documents the version subcommand"
expect_contains "README.md" '0.3.1' "README.md names the current release"
expect_contains "README.zh-TW.md" '0.3.1' "README.zh-TW.md names the current release"
expect_absent "README.md" 'up to 4 images per message' "README.md states the attachment limits the app enforces"
expect_absent "README.zh-TW.md" '每則訊息最多 4 張' "README.zh-TW.md states the attachment limits the app enforces"

for mod in hivework workbee honeycomb apps/desktop apps/mobile; do
  expect_absent "$mod/go.mod" 'replace ' "$mod/go.mod keeps no permanent replace directive"
done

if [ "$FAILED" -gt 0 ]; then
  printf '\nscripts/release-config_test.sh: %d case(s) failed\n' "$FAILED" >&2
  exit 1
fi

printf '\nscripts/release-config_test.sh: %d case(s) passed\n' "$PASSED"
