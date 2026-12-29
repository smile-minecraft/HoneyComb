#!/usr/bin/env bash
# HoneyComb Companion iOS packaging script.
#
# Builds the companion for the iOS Simulator, or a signed .ipa for a device and
# the App Store, then checks what MyGo produced: the bundle's Info.plist, the
# compiled AppIcon, the embedded provisioning profile and, for the .ipa, its
# signature. With --upload the verified .ipa goes to App Store Connect
# (TestFlight) through `mygo publish -platform ios`.
#
# The tracked mygo.json carries no Apple team, build number or provisioning
# profile: the package is copied to a scratch directory, those settings are
# injected into the copy with plutil (or python3 where plutil is not installed),
# and the source tree is left alone.
#
# Usage:
#   bash scripts/package-companion-ios.sh --version <version> [options]
#
# Options:
#   --version <version>       release version, with or without a leading "v"
#                             (required)
#   --build <number>          CFBundleVersion of this build (default: 1); every
#                             upload of a version needs a bigger one
#   --team <id>               Apple team ID, ten upper-case letters and digits;
#                             also APPLE_TEAM_ID. Required unless --simulator
#   --profile <name|path>     provisioning profile name, UUID or the path of a
#                             .mobileprovision; also IOS_PROVISIONING_PROFILE.
#                             Without one MyGo picks the installed profile that
#                             fits tw.smile-lab.honeycomb.companion
#   --distribution <kind>     app-store (default), development or ad-hoc
#   --simulator               build the Simulator .app: no team, no signature.
#                             Cannot be combined with --upload
#   --out <dir>               output directory (default: <repo>/dist/companion-ios)
#   --upload                  send the .ipa to App Store Connect (TestFlight)
#                             once it is built and verified
#   --dry-run                 validate the arguments and the environment, print
#                             the configuration the build would use, and stop
#   -h, --help                print this help
#
# Environment:
#   APPLE_TEAM_ID             team ID, when --team is not passed
#   IOS_PROVISIONING_PROFILE  profile name or path, when --profile is not passed
#   MYGO_ASC_KEY_ID           App Store Connect API key ID (--upload)
#   MYGO_ASC_ISSUER_ID        the key's issuer ID (--upload)
#   MYGO_ASC_KEY              path of the key's .p8 file (--upload)
#
# Key values, team names and signing identities are never printed.
#
# Usage examples:
#   bash scripts/package-companion-ios.sh --version 0.2.0 --simulator
#   APPLE_TEAM_ID=ABCDE12345 bash scripts/package-companion-ios.sh \
#     --version 0.2.0 --build 7
#   MYGO_ASC_KEY_ID=... MYGO_ASC_ISSUER_ID=... MYGO_ASC_KEY=~/keys/AuthKey.p8 \
#     bash scripts/package-companion-ios.sh --version 0.2.0 --build 8 --upload
#
# Runs on macOS (bash 3.2 compatible). It never commits, tags or pushes; the
# artifacts land under --out and --upload hands the .ipa to Apple.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODULE_DIR="$REPO_ROOT/apps/mobile"
SOURCE_DIR="$MODULE_DIR/cmd/honeycomb-companion"
BUNDLE_ID="tw.smile-lab.honeycomb.companion"
APP_NAME="HoneyComb.app"

# usage prints the comment block at the top of this script, up to the first
# line that is not a comment: the help text has one home and no line numbers
# that have to be kept in step with it.
usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

die() {
  printf 'scripts/package-companion-ios.sh: %s\n' "$1" >&2
  exit 1
}

note() {
  printf '%s\n' "$1"
}

# MyGo is the CLI apps/mobile pins in its own go.mod, so the companion is
# packaged by the same MyGo as every other platform of the app.
MYGO_VERSION="$(sed -n 's/.*github\.com\/egoist\/mygo \(v[^ ]*\).*/\1/p' "$MODULE_DIR/go.mod" | head -1)"
[ -n "$MYGO_VERSION" ] || die "apps/mobile/go.mod does not pin github.com/egoist/mygo"
MYGO_TOOL="github.com/egoist/mygo/cmd/mygo@$MYGO_VERSION"

OUT_DIR="$REPO_ROOT/dist/companion-ios"
VERSION_ARG=""
BUILD="1"
TEAM_ARG=""
PROFILE_ARG=""
DISTRIBUTION="app-store"
SIMULATOR=0
UPLOAD=0
DRY_RUN=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || die "--version needs a value"
      VERSION_ARG="$2"; shift 2 ;;
    --version=*)
      VERSION_ARG="${1#*=}"; shift ;;
    --build)
      [ "$#" -ge 2 ] || die "--build needs a value"
      BUILD="$2"; shift 2 ;;
    --build=*)
      BUILD="${1#*=}"; shift ;;
    --team)
      [ "$#" -ge 2 ] || die "--team needs a value"
      TEAM_ARG="$2"; shift 2 ;;
    --team=*)
      TEAM_ARG="${1#*=}"; shift ;;
    --profile)
      [ "$#" -ge 2 ] || die "--profile needs a value"
      PROFILE_ARG="$2"; shift 2 ;;
    --profile=*)
      PROFILE_ARG="${1#*=}"; shift ;;
    --distribution)
      [ "$#" -ge 2 ] || die "--distribution needs a value"
      DISTRIBUTION="$2"; shift 2 ;;
    --distribution=*)
      DISTRIBUTION="${1#*=}"; shift ;;
    --simulator)
      SIMULATOR=1; shift ;;
    --out)
      [ "$#" -ge 2 ] || die "--out needs a value"
      OUT_DIR="$2"; shift 2 ;;
    --out=*)
      OUT_DIR="${1#*=}"; shift ;;
    --upload)
      UPLOAD=1; shift ;;
    --dry-run)
      DRY_RUN=1; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      die "unknown argument: $1 (run with --help for usage)" ;;
  esac
done

[ -n "$VERSION_ARG" ] || die "--version is required"
VERSION="${VERSION_ARG#v}"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$ ]]; then
  die "invalid version \"$VERSION_ARG\": expected a semantic version such as 0.2.0 or 0.2.0-rc.1"
fi
case "$VERSION" in
  *..*) die "invalid version \"$VERSION_ARG\": empty version component" ;;
esac

case "$BUILD" in
  ''|*[!0-9]*) die "--build must be a positive integer (got \"$BUILD\")" ;;
esac
[ "$BUILD" != "0" ] || die "--build must be a positive integer (got \"$BUILD\")"
case "$BUILD" in
  0*) die "--build must not have leading zeros (got \"$BUILD\")" ;;
esac

case "$DISTRIBUTION" in
  app-store|development|ad-hoc) ;;
  *) die "--distribution must be app-store, development or ad-hoc (got \"$DISTRIBUTION\")" ;;
esac

if [ "$SIMULATOR" -eq 1 ] && [ "$UPLOAD" -eq 1 ]; then
  die "--simulator and --upload are mutually exclusive: only a device .ipa goes to App Store Connect"
fi

TEAM="${TEAM_ARG:-${APPLE_TEAM_ID:-}}"
if [ -n "$TEAM" ] && ! [[ "$TEAM" =~ ^[A-Z0-9]{10}$ ]]; then
  die "--team must be the ten character Apple team ID"
fi
if [ "$SIMULATOR" -eq 1 ]; then
  # A Simulator build is ad-hoc signed: it carries no team.
  TEAM=""
else
  [ -n "$TEAM" ] || die "a device build needs an Apple team: pass --team or set APPLE_TEAM_ID, or pass --simulator"
fi

PROFILE="${PROFILE_ARG:-${IOS_PROVISIONING_PROFILE:-}}"
if [ -n "$PROFILE" ]; then
  case "$PROFILE" in
    */*|*.mobileprovision)
      [ -f "$PROFILE" ] || die "--profile does not name an existing .mobileprovision file" ;;
  esac
fi

if [ "$UPLOAD" -eq 1 ]; then
  missing=""
  [ -n "${MYGO_ASC_KEY_ID:-}" ] || missing="$missing MYGO_ASC_KEY_ID"
  [ -n "${MYGO_ASC_ISSUER_ID:-}" ] || missing="$missing MYGO_ASC_ISSUER_ID"
  [ -n "${MYGO_ASC_KEY:-}" ] || missing="$missing MYGO_ASC_KEY"
  if [ -n "$missing" ]; then
    die "--upload needs an App Store Connect API key: set$missing"
  fi
  [ -f "$MYGO_ASC_KEY" ] || die "MYGO_ASC_KEY does not name a readable .p8 file"
fi

case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$PWD/$OUT_DIR" ;;
esac
[ "$OUT_DIR" != "/" ] || die "--out must not be /"

missing_tools=""
for tool in go python3; do
  command -v "$tool" >/dev/null 2>&1 || missing_tools="$missing_tools $tool"
done
if [ "$SIMULATOR" -eq 1 ]; then
  build_tools="xcrun codesign"
else
  build_tools="xcrun codesign ditto shasum"
fi
for tool in $build_tools; do
  command -v "$tool" >/dev/null 2>&1 || missing_tools="$missing_tools $tool"
done
if [ -n "$missing_tools" ]; then
  if [ "$DRY_RUN" -eq 1 ]; then
    note "Note: a real build needs these tools, which are not in PATH:$missing_tools"
  else
    die "required tool not found in PATH:$missing_tools"
  fi
fi
HOST_OS="$(uname -s)"
if [ "$HOST_OS" != "Darwin" ]; then
  if [ "$DRY_RUN" -eq 1 ]; then
    note "Note: building for iOS needs macOS; this host is $HOST_OS"
  else
    die "building HoneyComb Companion for iOS needs macOS (Xcode, codesign and MyGo)"
  fi
fi

TMP_DIR=""
PACKAGE_DIR=""

cleanup() {
  if [ -n "$PACKAGE_DIR" ] && [ -d "$PACKAGE_DIR" ]; then
    rm -rf "$PACKAGE_DIR"
  fi
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT HUP INT TERM

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-companion-ios.XXXXXX")"
if [ "$DRY_RUN" -eq 1 ]; then
  # A dry run stages the package in the temporary directory alone: it writes
  # nothing to the repository.
  PACKAGE_DIR="$TMP_DIR/package"
else
  # MyGo reads the app from its package folder, and the build needs the Go
  # workspace of the repository: a copy beside the original keeps the scratch
  # configuration out of the source tree, and the underscore keeps it out of
  # every ./... pattern.
  PACKAGE_DIR="$MODULE_DIR/cmd/_package-$$"
  [ ! -e "$PACKAGE_DIR" ] || die "$PACKAGE_DIR is in the way"
fi
cp -R "$SOURCE_DIR" "$PACKAGE_DIR" || die "cannot copy the package to $PACKAGE_DIR"
rm -f "$PACKAGE_DIR"/*_test.go

CONFIG="$PACKAGE_DIR/mygo.json"
[ -f "$CONFIG" ] || die "the staged package has no mygo.json"

# HAVE_PLUTIL: plutil is the macOS way to write the staged configuration.
# A dry run on a host without it (Linux CI, for one) uses python3 instead, which
# the verification below needs anyway.
if command -v plutil >/dev/null 2>&1; then
  HAVE_PLUTIL=1
else
  HAVE_PLUTIL=0
fi

# set_config_string <key path> <value>: plutil or python3 writes the JSON, so
# the configuration of the build is never spliced together by hand. Both paths
# set the same nested string, and the python3 path reads it back before the
# build goes on.
set_config_string() {
  local key="$1"
  local value="$2"
  if [ "$HAVE_PLUTIL" -eq 1 ]; then
    if plutil -extract "$key" raw "$CONFIG" >/dev/null 2>&1; then
      plutil -replace "$key" -string "$value" "$CONFIG" >/dev/null ||
        die "failed to set $key in the staged mygo.json"
    else
      plutil -insert "$key" -string "$value" "$CONFIG" >/dev/null ||
        die "failed to set $key in the staged mygo.json"
    fi
    return 0
  fi
  python3 - "$CONFIG" "$key" "$value" <<'PY' || die "failed to set $key in the staged mygo.json"
import json, sys

path, key, value = sys.argv[1:4]
with open(path, "r", encoding="utf-8") as handle:
    config = json.load(handle)

parts = key.split(".")
node = config
for part in parts[:-1]:
    child = node.get(part)
    if not isinstance(child, dict):
        child = {}
        node[part] = child
    node = child
node[parts[-1]] = value

with open(path, "w", encoding="utf-8") as handle:
    json.dump(config, handle, indent=2, ensure_ascii=False)
    handle.write("\n")

# Read the file back: the build goes on only with the value it asked for.
with open(path, "r", encoding="utf-8") as handle:
    written = json.load(handle)
node = written
for part in parts[:-1]:
    node = node.get(part) if isinstance(node, dict) else None
    if not isinstance(node, dict):
        raise SystemExit("%s was not set in %s" % (key, path))
if not isinstance(node, dict) or node.get(parts[-1]) != value:
    raise SystemExit("%s was not set in %s" % (key, path))
PY
}

set_config_string "version" "$VERSION"
set_config_string "ios.buildNumber" "$BUILD"
set_config_string "ios.distribution" "$DISTRIBUTION"
if [ -n "$TEAM" ]; then
  set_config_string "ios.team" "$TEAM"
fi
if [ -n "$PROFILE" ] && [ "$SIMULATOR" -eq 0 ]; then
  set_config_string "ios.provisioningProfile" "$PROFILE"
fi

if [ "$DRY_RUN" -eq 1 ]; then
  note "Dry run: no build was started and the repository is untouched"
  note "  Version:      $VERSION"
  note "  Build:        $BUILD"
  if [ "$SIMULATOR" -eq 1 ]; then
    note "  Target:       iOS Simulator (.app, no team, no signature)"
  else
    note "  Target:       iOS device (.ipa)"
    note "  Distribution: $DISTRIBUTION"
    note "  Team:         $TEAM"
    if [ -n "$PROFILE" ]; then
      note "  Profile:      $PROFILE"
    else
      note "  Profile:      the installed profile MyGo finds for $BUNDLE_ID"
    fi
  fi
  note "  Output:       $OUT_DIR"
  if [ "$UPLOAD" -eq 1 ]; then
    note "  Upload:       App Store Connect (TestFlight) once the .ipa is verified"
  fi
  note "  Staged configuration: $CONFIG"
  note "MyGo $MYGO_VERSION would build apps/mobile/cmd/honeycomb-companion with it"
  exit 0
fi

mkdir -p "$OUT_DIR" || die "cannot create output directory: $OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
MYGO_OUT="$TMP_DIR/mygo-out"
mkdir -p "$MYGO_OUT"

# redact_secrets <text>: keeps key values and the team ID out of any output
# copied from MyGo's own log.
redact_secrets() {
  local text="$1"
  local secret
  for secret in "${MYGO_ASC_KEY_ID:-}" "${MYGO_ASC_ISSUER_ID:-}" "${MYGO_ASC_KEY:-}" "$TEAM"; do
    [ -n "$secret" ] || continue
    text="${text//$secret/[redacted]}"
  done
  printf '%s' "$text"
}

PLATFORM="ios"
if [ "$SIMULATOR" -eq 1 ]; then
  PLATFORM="ios/simulator"
fi

note "Building HoneyComb Companion (MyGo $MYGO_VERSION, $PLATFORM, version $VERSION build $BUILD)"
if ! ( cd "$MODULE_DIR" && \
    CGO_ENABLED=0 go run "$MYGO_TOOL" build \
      -platform "$PLATFORM" \
      -version "$VERSION" \
      -o "$MYGO_OUT" \
      "./cmd/$(basename "$PACKAGE_DIR")" ) >"$TMP_DIR/mygo.log" 2>&1; then
  redact_secrets "$(tail -40 "$TMP_DIR/mygo.log")" >&2
  printf '\n' >&2
  die "MyGo failed to build HoneyComb Companion"
fi

# verify_info_plist <path>: the bundle names this version, this build, this
# identifier and an AppIcon.
verify_info_plist() {
  local plist="$1"
  python3 - "$plist" "$VERSION" "$BUILD" "$BUNDLE_ID" <<'PY' || die "the Info.plist of the build does not match these arguments"
import plistlib, sys

path, version, build, bundle = sys.argv[1:5]
with open(path, "rb") as handle:
    info = plistlib.load(handle)

primary = None
icons = info.get("CFBundleIcons")
if isinstance(icons, dict):
    inner = icons.get("CFBundlePrimaryIcon")
    if isinstance(inner, dict):
        primary = inner.get("CFBundleIconName")

problems = []
if info.get("CFBundleShortVersionString") != version:
    problems.append("CFBundleShortVersionString is %r, not %r" % (info.get("CFBundleShortVersionString"), version))
if info.get("CFBundleVersion") != build:
    problems.append("CFBundleVersion is %r, not %r" % (info.get("CFBundleVersion"), build))
if info.get("CFBundleIdentifier") != bundle:
    problems.append("CFBundleIdentifier is %r, not %r" % (info.get("CFBundleIdentifier"), bundle))
if info.get("CFBundleIconName") != "AppIcon" and primary != "AppIcon":
    problems.append("no AppIcon: CFBundleIconName is %r" % (info.get("CFBundleIconName"),))

for problem in problems:
    print("  " + problem, file=sys.stderr)
sys.exit(1 if problems else 0)
PY
}

# verify_app_icon <app>: the compiled asset catalog that holds the AppIcon.
verify_app_icon() {
  local app="$1"
  [ -f "$app/Assets.car" ] || die "the app has no compiled AppIcon (Assets.car)"
}

if [ "$SIMULATOR" -eq 1 ]; then
  BUILT="$MYGO_OUT/ios-simulator"
  APP="$BUILT/$APP_NAME"
  [ -d "$APP" ] || die "MyGo did not produce $APP_NAME in $BUILT"
  verify_info_plist "$APP/Info.plist"
  verify_app_icon "$APP"
  note "Verified the Simulator app: version $VERSION, build $BUILD, $BUNDLE_ID, AppIcon"
  ditto "$APP" "$OUT_DIR/$APP_NAME" || die "cannot copy $APP_NAME to $OUT_DIR"
  note "Wrote $OUT_DIR/$APP_NAME"
  exit 0
fi

BUILT="$MYGO_OUT/ios-arm64"
IPA=""
for candidate in "$BUILT"/*.ipa; do
  [ -f "$candidate" ] || continue
  IPA="$candidate"
done
[ -n "$IPA" ] || die "MyGo did not produce an .ipa in $BUILT"
IPA_NAME="$(basename "$IPA")"

UNPACKED="$TMP_DIR/unpacked"
mkdir -p "$UNPACKED"
ditto -x -k "$IPA" "$UNPACKED" || die "cannot unpack $IPA_NAME"
APP=""
for candidate in "$UNPACKED/Payload"/*.app; do
  [ -d "$candidate" ] || continue
  APP="$candidate"
done
[ -n "$APP" ] || die "$IPA_NAME holds no Payload/*.app"
[ -f "$APP/embedded.mobileprovision" ] ||
  die "$IPA_NAME carries no embedded.mobileprovision: the build was not signed with a provisioning profile"
verify_info_plist "$APP/Info.plist"
verify_app_icon "$APP"
codesign --verify --deep --strict "$APP" >/dev/null 2>&1 ||
  die "codesign could not verify the signature of the app in $IPA_NAME"
note "Verified the .ipa: version $VERSION, build $BUILD, $BUNDLE_ID, AppIcon, embedded profile, signature"

ditto "$IPA" "$OUT_DIR/$IPA_NAME" || die "cannot copy $IPA_NAME to $OUT_DIR"
( cd "$OUT_DIR" && shasum -a 256 "$IPA_NAME" > SHA256SUMS ) ||
  die "cannot write SHA256SUMS to $OUT_DIR"
note "Wrote $OUT_DIR/$IPA_NAME and $OUT_DIR/SHA256SUMS"

if [ "$UPLOAD" -eq 1 ]; then
  note "Uploading $IPA_NAME to App Store Connect (TestFlight)"
  if ! ( cd "$MODULE_DIR" && \
      CGO_ENABLED=0 go run "$MYGO_TOOL" publish \
        -platform ios \
        -file "$OUT_DIR/$IPA_NAME" \
        "./cmd/$(basename "$PACKAGE_DIR")" ) >"$TMP_DIR/publish.log" 2>&1; then
    redact_secrets "$(tail -40 "$TMP_DIR/publish.log")" >&2
    printf '\n' >&2
    die "MyGo failed to upload $IPA_NAME to App Store Connect"
  fi
  note "Uploaded $IPA_NAME; the build shows in TestFlight once Apple has processed it"
fi

note "Done: $OUT_DIR/$IPA_NAME"
