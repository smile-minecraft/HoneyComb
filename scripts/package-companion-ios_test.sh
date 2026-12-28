#!/usr/bin/env bash
# Tests of scripts/package-companion-ios.sh.
#
# Every case runs the packaging script with a clean environment, so a team ID,
# a provisioning profile or an App Store Connect key of the developer's own
# shell never reaches it. Nothing here builds, signs or uploads anything: the
# cases cover the argument checks, --help and --dry-run, which is everything
# the packaging script does before it needs Xcode. All scratch files live in a
# directory of mktemp -d, and no Keychain, home directory or network is
# touched.
#
# Usage:
#   bash scripts/package-companion-ios_test.sh

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$REPO_ROOT/scripts/package-companion-ios.sh"
PACKAGE_SOURCE="$REPO_ROOT/apps/mobile/cmd/honeycomb-companion"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-companion-ios-test.XXXXXX")"
PASSED=0
FAILED=0

cleanup() {
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT HUP INT TERM

ok() {
  PASSED=$((PASSED + 1))
  printf '  ok    %s\n' "$1"
}

fail() {
  FAILED=$((FAILED + 1))
  printf '  FAIL  %s\n' "$1"
}

# run_script <name> <expected exit code> <expected text or -> -- <arguments...>
# Runs the packaging script with a clean environment, and checks the exit code
# and the text it printed. The output is kept in $TMP_DIR/<name>.out.
run_script() {
  local name="$1"
  local want_code="$2"
  local want_text="$3"
  shift 4
  local out="$TMP_DIR/$name.out"
  local code=0
  env -u APPLE_TEAM_ID -u IOS_PROVISIONING_PROFILE \
      -u MYGO_ASC_KEY_ID -u MYGO_ASC_ISSUER_ID -u MYGO_ASC_KEY \
      bash "$SCRIPT" "$@" >"$out" 2>&1 || code=$?
  if [ "$code" -ne "$want_code" ]; then
    fail "$name: exit $code, want $want_code"
    sed 's/^/        /' "$out"
    return 0
  fi
  if [ "$want_text" != "-" ] && ! grep -Fq -- "$want_text" "$out"; then
    fail "$name: the output does not say \"$want_text\""
    sed 's/^/        /' "$out"
    return 0
  fi
  ok "$name"
}

printf 'scripts/package-companion-ios_test.sh: tests of %s\n' "$SCRIPT"

if bash -n "$SCRIPT" 2>"$TMP_DIR/syntax.err"; then
  ok "the packaging script parses"
else
  fail "the packaging script does not parse"
  sed 's/^/        /' "$TMP_DIR/syntax.err"
fi

run_script help 0 "Usage:" -- --help
run_script version-missing 1 "--version is required" -- --simulator --dry-run
run_script version-invalid 1 "invalid version" -- --version 1.2 --simulator --dry-run
run_script version-empty-part 1 "empty version component" -- --version 1.0.0-rc..1 --simulator --dry-run
run_script build-zero 1 "--build must be a positive integer" -- --version 0.2.0 --simulator --dry-run --build 0
run_script build-not-a-number 1 "--build must be a positive integer" -- --version 0.2.0 --simulator --dry-run --build abc
run_script distribution-unknown 1 "--distribution must be app-store, development or ad-hoc" -- \
  --version 0.2.0 --simulator --dry-run --distribution store
run_script simulator-with-upload 1 "--simulator and --upload are mutually exclusive" -- \
  --version 0.2.0 --simulator --upload
run_script team-missing 1 "a device build needs an Apple team" -- --version 0.2.0 --dry-run
run_script team-invalid 1 "--team must be the ten character Apple team ID" -- \
  --version 0.2.0 --dry-run --team abc
run_script upload-without-key 1 "needs an App Store Connect API key" -- \
  --version 0.2.0 --team ABCDE12345 --upload
run_script unknown-argument 1 "unknown argument" -- --version 0.2.0 --simulator --dry-run --nope

# A key ID and an issuer without the .p8 file itself name the missing variable.
code=0
MYGO_ASC_KEY_ID=KEY1234567 MYGO_ASC_ISSUER_ID=11111111-2222-3333-4444-555555555555 \
  env -u MYGO_ASC_KEY -u APPLE_TEAM_ID -u IOS_PROVISIONING_PROFILE \
  bash "$SCRIPT" --version 0.2.0 --team ABCDE12345 --upload \
  >"$TMP_DIR/upload-partial-key.out" 2>&1 || code=$?
if [ "$code" -eq 1 ] && grep -Fq "MYGO_ASC_KEY" "$TMP_DIR/upload-partial-key.out"; then
  ok "upload-partial-key names the missing key file"
else
  fail "upload-partial-key: exit $code"
  sed 's/^/        /' "$TMP_DIR/upload-partial-key.out"
fi

# A .p8 file that is not there is refused before anything is built.
code=0
MYGO_ASC_KEY_ID=KEY1234567 MYGO_ASC_ISSUER_ID=11111111-2222-3333-4444-555555555555 \
  MYGO_ASC_KEY="$TMP_DIR/no-such-key.p8" \
  env -u APPLE_TEAM_ID -u IOS_PROVISIONING_PROFILE \
  bash "$SCRIPT" --version 0.2.0 --team ABCDE12345 --upload \
  >"$TMP_DIR/upload-key-not-a-file.out" 2>&1 || code=$?
if [ "$code" -eq 1 ] && grep -Fq "does not name a readable .p8 file" "$TMP_DIR/upload-key-not-a-file.out"; then
  ok "upload-key-not-a-file refuses a missing .p8 file"
else
  fail "upload-key-not-a-file: exit $code"
  sed 's/^/        /' "$TMP_DIR/upload-key-not-a-file.out"
fi

# --dry-run: the Simulator build passes with no team, no signature and no
# change to the repository.
status_before="$(git -C "$REPO_ROOT" status --porcelain)"
run_script simulator-dry-run 0 "Dry run: no build was started and the repository is untouched" -- \
  --simulator --dry-run --version 0.2.0 --build 5
status_after="$(git -C "$REPO_ROOT" status --porcelain)"
if [ "$status_before" = "$status_after" ]; then
  ok "the Simulator dry run left the repository as it was"
else
  fail "the Simulator dry run changed the repository"
  printf '%s\n' "$status_after" | sed 's/^/        /'
fi
if grep -Eq 'Version:[[:space:]]+0\.2\.0$' "$TMP_DIR/simulator-dry-run.out"; then
  ok "the Simulator dry run reports the version"
else
  fail "the Simulator dry run does not report the version"
  sed 's/^/        /' "$TMP_DIR/simulator-dry-run.out"
fi
if grep -Eq 'Build:[[:space:]]+5$' "$TMP_DIR/simulator-dry-run.out"; then
  ok "the Simulator dry run reports the build number"
else
  fail "the Simulator dry run does not report the build number"
  sed 's/^/        /' "$TMP_DIR/simulator-dry-run.out"
fi

# A device dry run takes the team and the default distribution, and a leading
# v of the version is dropped.
run_script device-dry-run 0 "Distribution: app-store" -- \
  --dry-run --version v0.2.0 --build 3 --team ABCDE12345
if grep -Eq 'Version:[[:space:]]+0\.2\.0$' "$TMP_DIR/device-dry-run.out"; then
  ok "the device dry run drops the leading v of the version"
else
  fail "the device dry run kept the leading v of the version"
  sed 's/^/        /' "$TMP_DIR/device-dry-run.out"
fi

# The team ID of the environment stands in for --team.
code=0
APPLE_TEAM_ID=ABCDE12345 env -u IOS_PROVISIONING_PROFILE \
  -u MYGO_ASC_KEY_ID -u MYGO_ASC_ISSUER_ID -u MYGO_ASC_KEY \
  bash "$SCRIPT" --dry-run --version 0.2.0 \
  >"$TMP_DIR/team-from-environment.out" 2>&1 || code=$?
if [ "$code" -eq 0 ] && grep -Eq 'Team:[[:space:]]+ABCDE12345$' "$TMP_DIR/team-from-environment.out"; then
  ok "APPLE_TEAM_ID is used when --team is not passed"
else
  fail "team-from-environment: exit $code"
  sed 's/^/        /' "$TMP_DIR/team-from-environment.out"
fi

# --upload with a key of its own plans the upload, and still writes nothing.
printf 'not a key, only a stand-in for the test\n' > "$TMP_DIR/AuthKey.p8"
code=0
MYGO_ASC_KEY_ID=KEY1234567 MYGO_ASC_ISSUER_ID=11111111-2222-3333-4444-555555555555 \
  MYGO_ASC_KEY="$TMP_DIR/AuthKey.p8" \
  env -u APPLE_TEAM_ID -u IOS_PROVISIONING_PROFILE \
  bash "$SCRIPT" --dry-run --version 0.2.0 --team ABCDE12345 --upload \
  >"$TMP_DIR/upload-dry-run.out" 2>&1 || code=$?
if [ "$code" -eq 0 ] && grep -Fq "App Store Connect (TestFlight)" "$TMP_DIR/upload-dry-run.out"; then
  ok "the upload dry run plans the upload"
else
  fail "upload-dry-run: exit $code"
  sed 's/^/        /' "$TMP_DIR/upload-dry-run.out"
fi
if grep -Fq "KEY1234567" "$TMP_DIR/upload-dry-run.out" ||
   grep -Fq "11111111-2222-3333-4444-555555555555" "$TMP_DIR/upload-dry-run.out"; then
  fail "the upload dry run printed a key value"
else
  ok "the upload dry run prints no key value"
fi

# No scratch package of a run is left behind in the source tree.
leftover=0
for dir in "$REPO_ROOT/apps/mobile/cmd/_package-"*; do
  [ -e "$dir" ] || continue
  leftover=1
  fail "a scratch package was left behind: $dir"
done
if [ "$leftover" -eq 0 ]; then
  ok "no scratch package is left in apps/mobile/cmd"
fi

# The tracked mygo.json stays the one that carries no team and no profile.
if grep -Eq '"team"|"provisioningProfile"|"buildNumber"' "$PACKAGE_SOURCE/mygo.json"; then
  fail "mygo.json carries a team, a build number or a provisioning profile"
else
  ok "mygo.json carries no team, build number or provisioning profile"
fi
if grep -Fq '"distribution": "app-store"' "$PACKAGE_SOURCE/mygo.json"; then
  ok "mygo.json sets ios.distribution to app-store"
else
  fail "mygo.json does not set ios.distribution to app-store"
fi
if [ -f "$PACKAGE_SOURCE/resources/icon.png" ]; then
  ok "the app ships an icon"
else
  fail "the app ships no resources/icon.png"
fi

printf '\nscripts/package-companion-ios_test.sh: %d passed, %d failed\n' "$PASSED" "$FAILED"
if [ "$FAILED" -ne 0 ]; then
  exit 1
fi
