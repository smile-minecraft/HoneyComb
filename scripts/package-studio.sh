#!/usr/bin/env bash
# HoneyComb Studio macOS packaging script.
#
# Builds honeycombd, hc, hivework and workbee for darwin/<arch> and hands them
# to MyGo as resources of HoneyComb Studio. MyGo builds the .app with them in
# Contents/Resources/bin, signs it, makes the DMG and, when it has the key
# that signs updates, the update that installed copies download. With
# --notarize it notarizes and staples all of them.
# All intermediate files are removed on exit. Artifacts are written to --out
# (default: dist/studio, gitignored).
#
# Usage:
#   bash scripts/package-studio.sh --version <version> [options]
#
# Options:
#   --version <version>      release version, with or without a leading "v"
#                            (required)
#   --out <dir>              output directory (default: <repo>/dist/studio)
#   --arch <arm64|amd64>     target architecture (default: host architecture)
#   --sign-identity <id>     valid Developer ID Application identity (name or
#                            SHA-1 fingerprint) to sign with
#   --adhoc                  explicitly sign ad-hoc for local or CI smoke
#                            builds; marked not for distribution in output
#   --require-update         fail when the update cannot be signed; releases
#                            need it, or installed copies never see them
#   --notarize               submit the app and DMG to Apple's notary service
#   --notary-profile <name>  notarytool keychain profile name (with --notarize)
#   --notary-keychain <path> keychain that holds the profile (optional)
#   -h, --help               print this help
#
# Signing identity resolution:
#   - --sign-identity uses that valid Developer ID Application identity.
#   - Otherwise exactly one valid Developer ID Application identity in the
#     keychain is selected automatically.
#   - Zero or several identities fail unless --sign-identity names one or
#     --adhoc is passed. The script never silently produces an unsigned build.
#   Signer names are never printed.
#
# Notarization credentials come only from a notarytool keychain profile name
# (--notary-profile or NOTARY_PROFILE, optional --notary-keychain or
# NOTARY_KEYCHAIN) or CI environment secrets APPLE_ID, APPLE_TEAM_ID and
# APPLE_APP_PASSWORD. Credential values are never printed. With the APPLE_*
# variables the script creates and removes a temporary keychain profile.
#
# Updates are signed with the secret key in MYGO_UPDATER_PRIVATE_KEY, whose
# public half is in apps/desktop/cmd/honeycomb-studio/mygo.json. It is never
# printed. Without it everything but the update is built. CHANGELOG.md needs a
# section for the version then, which the update window shows.
#
# Environment:
#   MYGO_UPDATER_PRIVATE_KEY
#   NOTARY_PROFILE, NOTARY_KEYCHAIN
#   APPLE_ID, APPLE_TEAM_ID, APPLE_APP_PASSWORD
#
# Usage examples:
#   bash scripts/package-studio.sh --version 0.2.0
#   bash scripts/package-studio.sh --version 0.2.0 --sign-identity <sha1>
#   bash scripts/package-studio.sh --version 0.0.0-smoke --adhoc
#   NOTARY_PROFILE=honeycomb-notary bash scripts/package-studio.sh \
#     --version 0.2.0 --notarize
#
# Runs on macOS (bash 3.2 compatible). It never tags, pushes, publishes or
# uploads anything; it only writes the local artifacts under --out.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODULE_DIR="$REPO_ROOT/apps/desktop"

# usage prints the comment block at the top of this script, up to the first
# line that is not a comment: the help text has one home and no line numbers
# that have to be kept in step with it.
usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

die() {
  printf 'scripts/package-studio.sh: %s\n' "$1" >&2
  exit 1
}

note() {
  printf '%s\n' "$1"
}

# MyGo is the CLI apps/desktop pins in its own go.mod, so HoneyComb Studio is
# packaged by the same MyGo as every other platform of the app.
MYGO_VERSION="$(sed -n 's/.*github\.com\/egoist\/mygo \(v[^ ]*\).*/\1/p' "$MODULE_DIR/go.mod" | head -1)"
[ -n "$MYGO_VERSION" ] || die "apps/desktop/go.mod does not pin github.com/egoist/mygo"
MYGO_TOOL="github.com/egoist/mygo/cmd/mygo@$MYGO_VERSION"

OUT_DIR="$REPO_ROOT/dist/studio"
ARCH=""
ADHOC=0
NOTARIZE=0
REQUIRE_UPDATE=0
VERSION_ARG=""
SIGN_IDENTITY_ARG=""
NOTARY_PROFILE_FLAG=""
NOTARY_KEYCHAIN_FLAG=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || die "--version needs a value"
      VERSION_ARG="$2"; shift 2 ;;
    --version=*)
      VERSION_ARG="${1#*=}"; shift ;;
    --out)
      [ "$#" -ge 2 ] || die "--out needs a value"
      OUT_DIR="$2"; shift 2 ;;
    --out=*)
      OUT_DIR="${1#*=}"; shift ;;
    --arch)
      [ "$#" -ge 2 ] || die "--arch needs a value"
      ARCH="$2"; shift 2 ;;
    --arch=*)
      ARCH="${1#*=}"; shift ;;
    --sign-identity)
      [ "$#" -ge 2 ] || die "--sign-identity needs a value"
      SIGN_IDENTITY_ARG="$2"; shift 2 ;;
    --sign-identity=*)
      SIGN_IDENTITY_ARG="${1#*=}"; shift ;;
    --adhoc)
      ADHOC=1; shift ;;
    --require-update)
      REQUIRE_UPDATE=1; shift ;;
    --notarize)
      NOTARIZE=1; shift ;;
    --notary-profile)
      [ "$#" -ge 2 ] || die "--notary-profile needs a value"
      NOTARY_PROFILE_FLAG="$2"; shift 2 ;;
    --notary-profile=*)
      NOTARY_PROFILE_FLAG="${1#*=}"; shift ;;
    --notary-keychain)
      [ "$#" -ge 2 ] || die "--notary-keychain needs a value"
      NOTARY_KEYCHAIN_FLAG="$2"; shift 2 ;;
    --notary-keychain=*)
      NOTARY_KEYCHAIN_FLAG="${1#*=}"; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      die "unknown argument: $1 (run with --help for usage)" ;;
  esac
done

TMP_DIR=""
PACKAGE_DIR=""
NOTARY_TMP_KEYCHAIN=""

cleanup() {
  if [ -n "$NOTARY_TMP_KEYCHAIN" ]; then
    security delete-keychain "$NOTARY_TMP_KEYCHAIN" >/dev/null 2>&1 || true
    NOTARY_TMP_KEYCHAIN=""
  fi
  if [ -n "$PACKAGE_DIR" ] && [ -d "$PACKAGE_DIR" ]; then
    rm -rf "$PACKAGE_DIR"
  fi
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT HUP INT TERM

[ -n "$VERSION_ARG" ] || die "--version is required"
VERSION="${VERSION_ARG#v}"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$ ]]; then
  die "invalid version \"$VERSION_ARG\": expected a semantic version such as 0.2.0 or 0.2.0-rc.1"
fi
case "$VERSION" in
  *..*) die "invalid version \"$VERSION_ARG\": empty version component" ;;
esac

if [ "$ADHOC" -eq 1 ] && [ -n "$SIGN_IDENTITY_ARG" ]; then
  die "--adhoc and --sign-identity are mutually exclusive"
fi
if [ "$NOTARIZE" -eq 1 ] && [ "$ADHOC" -eq 1 ]; then
  die "--notarize needs a Developer ID signature; it cannot be combined with --adhoc"
fi
if [ "$NOTARIZE" -eq 0 ]; then
  if [ -n "$NOTARY_PROFILE_FLAG" ] || [ -n "$NOTARY_KEYCHAIN_FLAG" ]; then
    die "--notary-profile/--notary-keychain require --notarize"
  fi
fi

if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ] && [ "$REQUIRE_UPDATE" -eq 1 ]; then
  die "--require-update needs the key that signs updates in MYGO_UPDATER_PRIVATE_KEY"
fi

[ "$(uname -s)" = "Darwin" ] || die "packaging HoneyComb Studio needs macOS (codesign, hdiutil and MyGo disk images)"

for tool in go codesign hdiutil ditto security shasum plutil; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool not found in PATH: $tool"
done
if [ "$NOTARIZE" -eq 1 ]; then
  command -v xcrun >/dev/null 2>&1 || die "required tool not found in PATH: xcrun"
  xcrun --find notarytool >/dev/null 2>&1 || die "xcrun cannot find notarytool"
  xcrun --find stapler >/dev/null 2>&1 || die "xcrun cannot find stapler"
fi

HOST_ARCH="$(uname -m)"
case "$HOST_ARCH" in
  arm64|aarch64) HOST_ARCH="arm64" ;;
  x86_64|amd64) HOST_ARCH="amd64" ;;
  *) die "unsupported host architecture: $HOST_ARCH" ;;
esac
if [ -z "$ARCH" ]; then
  ARCH="$HOST_ARCH"
fi
case "$ARCH" in
  arm64|amd64) ;;
  *) die "--arch must be arm64 or amd64 (got \"$ARCH\")" ;;
esac

case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$PWD/$OUT_DIR" ;;
esac
[ "$OUT_DIR" != "/" ] || die "--out must not be /"
mkdir -p "$OUT_DIR" || die "cannot create output directory: $OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

# Resolve and validate signing mode before doing any expensive builds.
SIGN_MODE=""
SIGN_HASH=""
find_output=""
if [ "$ADHOC" -eq 1 ]; then
  SIGN_MODE="adhoc"
else
  find_output="$(security find-identity -v -p codesigning 2>/dev/null || true)"
  id_count=0
  id_hashes=()
  id_names=()
  while IFS= read -r line; do
    case "$line" in
      *'Developer ID Application: '*) ;;
      *) continue ;;
    esac
    hash="$(printf '%s\n' "$line" | sed -n 's/^[[:space:]]*[0-9][0-9]*) \([0-9A-Fa-f]\{40\}\) ".*$/\1/p')"
    name="$(printf '%s\n' "$line" | sed -n 's/^[[:space:]]*[0-9][0-9]*) [0-9A-Fa-f]\{40\} "\(.*\)"$/\1/p')"
    if [ -n "$hash" ] && [ -n "$name" ]; then
      id_hashes[$id_count]="$hash"
      id_names[$id_count]="$name"
      id_count=$((id_count + 1))
    fi
  done <<EOF
$find_output
EOF

  if [ -n "$SIGN_IDENTITY_ARG" ]; then
    matched=""
    matches=0
    i=0
    while [ "$i" -lt "$id_count" ]; do
      if [ "${id_hashes[$i]}" = "$SIGN_IDENTITY_ARG" ] || [ "${id_names[$i]}" = "$SIGN_IDENTITY_ARG" ]; then
        matched="${id_hashes[$i]}"
        matches=$((matches + 1))
      fi
      i=$((i + 1))
    done
    if [ "$matches" -eq 0 ]; then
      die "--sign-identity does not match a valid Developer ID Application identity in the keychain"
    fi
    if [ "$matches" -gt 1 ]; then
      die "--sign-identity matches several identities; pass the 40-hex SHA-1 fingerprint instead"
    fi
    SIGN_HASH="$matched"
    SIGN_MODE="explicit"
  else
    case "$id_count" in
      0)
        die "no valid Developer ID Application signing identity found in the keychain; pass --sign-identity or --adhoc" ;;
      1)
        SIGN_HASH="${id_hashes[0]}"
        SIGN_MODE="auto" ;;
      *)
        die "$id_count valid Developer ID Application signing identities found; pass --sign-identity or --adhoc" ;;
    esac
  fi
fi

NOTARY_PROFILE=""
NOTARY_KEYCHAIN=""
if [ "$NOTARIZE" -eq 1 ]; then
  NOTARY_PROFILE="${NOTARY_PROFILE_FLAG:-${NOTARY_PROFILE:-}}"
  NOTARY_KEYCHAIN="${NOTARY_KEYCHAIN_FLAG:-${NOTARY_KEYCHAIN:-}}"
  if [ -n "$NOTARY_PROFILE" ]; then
    if [ -n "$NOTARY_KEYCHAIN" ] && [ ! -f "$NOTARY_KEYCHAIN" ]; then
      die "--notary-keychain does not exist: $NOTARY_KEYCHAIN"
    fi
  else
    if [ -z "${APPLE_ID:-}" ] && [ -z "${APPLE_TEAM_ID:-}" ] && [ -z "${APPLE_APP_PASSWORD:-}" ]; then
      die "--notarize needs credentials: pass --notary-profile (notarytool keychain profile) or set APPLE_ID, APPLE_TEAM_ID and APPLE_APP_PASSWORD"
    fi
    if [ -z "${APPLE_ID:-}" ] || [ -z "${APPLE_TEAM_ID:-}" ] || [ -z "${APPLE_APP_PASSWORD:-}" ]; then
      die "incomplete notarization environment: set all of APPLE_ID, APPLE_TEAM_ID and APPLE_APP_PASSWORD, or pass --notary-profile"
    fi
  fi
fi

if [ "$ADHOC" -eq 1 ]; then
  note "Signing: AD-HOC (explicit --adhoc); artifacts are NOT Developer ID signed or notarized and are NOT for distribution"
else
  case "$SIGN_MODE" in
    explicit) note "Signing: Developer ID Application (explicit identity)" ;;
    auto) note "Signing: Developer ID Application (only valid identity in keychain)" ;;
  esac
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-studio-package.XXXXXX")"
MYGO_OUT="$TMP_DIR/mygo-out"
# MyGo reads the app from its package folder, helpers and configuration
# included. A copy beside the original keeps both out of the source tree, and
# the underscore keeps it out of every ./... pattern.
PACKAGE_DIR="$MODULE_DIR/cmd/_package-$$"
BIN_DIR="$PACKAGE_DIR/resources/darwin-$ARCH/bin"
[ ! -e "$PACKAGE_DIR" ] || die "$PACKAGE_DIR is in the way"
cp -R "$MODULE_DIR/cmd/honeycomb-studio" "$PACKAGE_DIR"
rm -f "$PACKAGE_DIR"/*_test.go
mkdir -p "$BIN_DIR" "$MYGO_OUT"

APP_NAME="HoneyComb Studio.app"
DMG_NAME="HoneyComb_Studio_${VERSION}_darwin_${ARCH}.dmg"
UPDATE_NAME="honeycomb-studio-${VERSION}-darwin-${ARCH}.tar.gz"
MANIFEST_NAME="update-darwin-${ARCH}.json"

# build_helper <name> <module-dir> <main-package>
build_helper() {
  local name="$1"
  local module_dir="$2"
  local main_pkg="$3"
  note "Building $name ($module_dir $main_pkg, darwin/$ARCH, CGO_ENABLED=0)"
  if ! ( cd "$REPO_ROOT/$module_dir" && \
      CGO_ENABLED=0 GOOS=darwin GOARCH="$ARCH" go build \
        -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=$VERSION" \
        -o "$BIN_DIR/$name" "$main_pkg" ); then
    die "failed to build $name"
  fi
  chmod 0755 "$BIN_DIR/$name"
}

build_helper honeycombd honeycomb ./cmd/honeycombd
build_helper hc honeycomb ./cmd/hc
build_helper hivework hivework ./cmd/hivework
build_helper workbee workbee ./cmd/workbee

if [ "$ARCH" = "$HOST_ARCH" ]; then
  for helper in honeycombd hc hivework workbee; do
    if [ "$helper" = "hc" ] || [ "$helper" = "workbee" ]; then
      helper_output="$("$BIN_DIR/$helper" version 2>&1)" || die "$helper failed its version check"
    else
      helper_output="$("$BIN_DIR/$helper" --version 2>&1)" || die "$helper failed its version check"
    fi
    if ! printf '%s\n' "$helper_output" | grep -Fq -- "$VERSION"; then
      die "$helper did not report the packaged version $VERSION"
    fi
  done
  note "Verified bundled helper versions match $VERSION"
fi

redact_secrets() {
  local text="$1"
  local secret
  for secret in "${APPLE_ID:-}" "${APPLE_TEAM_ID:-}" "${APPLE_APP_PASSWORD:-}" "${MYGO_UPDATER_PRIVATE_KEY:-}"; do
    if [ -n "$secret" ]; then
      text="${text//$secret/[redacted]}"
    fi
  done
  printf '%s' "$text"
}

prepare_notary_profile_from_env() {
  local keychain="$TMP_DIR/notary.keychain-db"
  local keychain_password
  keychain_password="$(uuidgen)"
  if ! security create-keychain -p "$keychain_password" "$keychain" >/dev/null 2>&1; then
    die "failed to create the temporary notary keychain"
  fi
  NOTARY_TMP_KEYCHAIN="$keychain"
  security set-keychain-settings -lut 21600 "$keychain" >/dev/null 2>&1 || die "failed to configure the temporary notary keychain"
  security unlock-keychain -p "$keychain_password" "$keychain" >/dev/null 2>&1 || die "failed to unlock the temporary notary keychain"
  local profile="honeycomb-notary"
  if ! xcrun notarytool store-credentials "$profile" \
      --keychain "$keychain" \
      --apple-id "$APPLE_ID" \
      --team-id "$APPLE_TEAM_ID" \
      --password "$APPLE_APP_PASSWORD" \
      --no-validate >/dev/null 2>"$TMP_DIR/notary-store.err"; then
    die "failed to store notarization credentials in the temporary keychain"
  fi
  NOTARY_PROFILE="$profile"
  NOTARY_KEYCHAIN="$keychain"
}

# json_string prints its argument as a JSON string.
json_string() {
  local text="$1"
  text="${text//\\/\\\\}"
  text="${text//\"/\\\"}"
  printf '"%s"' "$text"
}

if [ "$NOTARIZE" -eq 1 ]; then
  if [ -z "$NOTARY_PROFILE" ]; then
    prepare_notary_profile_from_env
  fi
  notarize_json="{\"keychainProfile\":$(json_string "$NOTARY_PROFILE")"
  if [ -n "$NOTARY_KEYCHAIN" ]; then
    notarize_json="$notarize_json,\"keychain\":$(json_string "$NOTARY_KEYCHAIN")"
  fi
  notarize_json="$notarize_json}"
  # The notary profile joins the app's own macOS keys: the web view's
  # transport settings live in macos.infoPlist and must survive.
  plutil -insert macos.notarize -json "$notarize_json" "$PACKAGE_DIR/mygo.json" >/dev/null 2>&1 ||
    plutil -replace macos.notarize -json "$notarize_json" "$PACKAGE_DIR/mygo.json" >/dev/null ||
    die "failed to add the notary profile to the configuration of the build"
fi

if [ "$SIGN_MODE" = "adhoc" ]; then
  mygo_sign="-"
else
  mygo_sign="$SIGN_HASH"
fi
note "Building HoneyComb Studio (MyGo $MYGO_VERSION, darwin/$ARCH, version $VERSION)"
if ! ( cd "$MODULE_DIR" && \
    CGO_ENABLED=0 go run "$MYGO_TOOL" build \
      -platform "darwin/$ARCH" \
      -version "$VERSION" \
      -o "$MYGO_OUT" \
      -sign "$mygo_sign" \
      "./cmd/$(basename "$PACKAGE_DIR")" ) >"$TMP_DIR/mygo.log" 2>&1; then
  redact_secrets "$(tail -40 "$TMP_DIR/mygo.log")" >&2
  printf '\n' >&2
  die "MyGo failed to build HoneyComb Studio"
fi

BUILT="$MYGO_OUT/darwin-$ARCH"
APP_SRC="$BUILT/$APP_NAME"
[ -d "$APP_SRC" ] || die "MyGo did not produce $APP_NAME"
for helper in honeycombd hc hivework workbee; do
  [ -x "$APP_SRC/Contents/Resources/bin/$helper" ] || die "the app lacks its $helper"
done
DMG_SRC=""
for path in "$BUILT"/*.dmg; do
  [ -f "$path" ] && DMG_SRC="$path"
done
[ -n "$DMG_SRC" ] || die "MyGo did not produce a disk image"
if [ "$SIGN_MODE" = "adhoc" ]; then
  codesign --force --sign - "$DMG_SRC" >/dev/null 2>&1 || die "ad-hoc codesign failed for the disk image"
fi

UPDATE=0
if [ -f "$BUILT/$UPDATE_NAME" ] && [ -f "$BUILT/$MANIFEST_NAME" ]; then
  UPDATE=1
elif [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  die "MyGo did not produce the signed update"
fi

# Publish the completed artifacts to the output directory, replacing earlier
# builds of the same version. The files of an update of another version go
# too: a manifest beside the wrong archive would be uploaded with it.
FINAL_APP="$OUT_DIR/$APP_NAME"
FINAL_DMG="$OUT_DIR/$DMG_NAME"
rm -rf "$FINAL_APP"
rm -f "$FINAL_DMG" "$OUT_DIR/$MANIFEST_NAME" "$OUT_DIR"/honeycomb-studio-*-darwin-"$ARCH".tar.gz \
  "$OUT_DIR"/honeycomb-studio-*-darwin-"$ARCH".delta
ditto "$APP_SRC" "$FINAL_APP"
cp "$DMG_SRC" "$FINAL_DMG"
chmod 0644 "$FINAL_DMG"
if [ "$UPDATE" -eq 1 ]; then
  cp "$BUILT/$UPDATE_NAME" "$BUILT/$MANIFEST_NAME" "$OUT_DIR/"
  for path in "$BUILT"/*.delta; do
    [ -f "$path" ] && cp "$path" "$OUT_DIR/"
  done
fi

# A package that fails a check leaves nothing behind that could be released.
discard() {
  rm -rf "$FINAL_APP" "$FINAL_DMG"
  rm -f "$OUT_DIR/$MANIFEST_NAME" "$OUT_DIR"/honeycomb-studio-*-darwin-"$ARCH".tar.gz "$OUT_DIR"/*.delta
  die "$1"
}

note "Verifying app signature"
if ! codesign --verify --deep --strict --verbose=2 "$FINAL_APP"; then
  discard "codesign --verify --deep --strict failed for $FINAL_APP"
fi
for helper in honeycombd hc hivework workbee; do
  if ! codesign --verify --strict "$FINAL_APP/Contents/Resources/bin/$helper"; then
    discard "the signature of $helper is not valid"
  fi
  # Not a pipe into grep -q: that ends codesign early, which pipefail reports.
  signature="$(codesign --display --verbose=2 "$FINAL_APP/Contents/Resources/bin/$helper" 2>&1)"
  if [ "$ADHOC" -eq 0 ] && [[ "$signature" != *"flags="*"(runtime)"* ]]; then
    discard "$helper is signed without the hardened runtime that notarization needs"
  fi
done
note "Verifying disk image signature"
if ! codesign --verify --deep --strict --verbose=2 "$FINAL_DMG"; then
  discard "codesign --verify --deep --strict failed for $FINAL_DMG"
fi
if [ "$NOTARIZE" -eq 1 ]; then
  xcrun stapler validate "$FINAL_APP" >/dev/null || discard "stapler validation failed for the app"
  xcrun stapler validate "$FINAL_DMG" >/dev/null || discard "stapler validation failed for the disk image"
  note "Notarization: tickets validated for app and dmg"
fi

SHA256="$(shasum -a 256 "$FINAL_DMG" | awk '{print $1}')"
printf '\nPackaged HoneyComb Studio %s (darwin/%s)\n' "$VERSION" "$ARCH"
printf '  app:     %s\n' "$FINAL_APP"
printf '  dmg:     %s\n' "$FINAL_DMG"
printf '  sha256:  %s\n' "$SHA256"
if [ "$UPDATE" -eq 1 ]; then
  printf '  update:  %s\n' "$OUT_DIR/$UPDATE_NAME"
  printf '           %s\n' "$OUT_DIR/$MANIFEST_NAME"
else
  printf '  update:  none (MYGO_UPDATER_PRIVATE_KEY is not set)\n'
fi
if [ "$ADHOC" -eq 1 ]; then
  printf '  signing: AD-HOC (not for distribution)\n'
else
  printf '  signing: Developer ID Application, hardened runtime\n'
fi
printf '  notarized: %s\n' "$([ "$NOTARIZE" -eq 1 ] && printf 'yes (stapled)' || printf 'no')"
if [ "$ADHOC" -eq 1 ]; then
  printf 'WARNING: ad-hoc signed build; it is not Developer ID signed, not notarized, and not for distribution.\n'
fi
