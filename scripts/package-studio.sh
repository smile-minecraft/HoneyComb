#!/usr/bin/env bash
# HoneyComb Studio macOS packaging script.
#
# Builds honeycombd, hc, hivework and workbee for darwin/<arch>, builds the
# HoneyComb Studio .app with MyGo, puts the helpers in Contents/MacOS beside
# Studio, signs the app and a DMG, and optionally notarizes and staples them.
# All intermediate files live in a temporary directory that is removed on
# exit. Artifacts are written to --out (default: dist/studio, gitignored).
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
# Environment:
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
# uploads anything; it only writes the local app and DMG under --out.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MYGO_VERSION="v1.0.0-beta.14"
MYGO_TOOL="github.com/egoist/mygo/cmd/mygo@$MYGO_VERSION"

usage() {
  sed -n '2,53p' "$0" | sed 's/^# \{0,1\}//'
}

die() {
  printf 'scripts/package-studio.sh: %s\n' "$1" >&2
  exit 1
}

note() {
  printf '%s\n' "$1"
}

OUT_DIR="$REPO_ROOT/dist/studio"
ARCH=""
ADHOC=0
NOTARIZE=0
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
NOTARY_TMP_KEYCHAIN=""

cleanup() {
  if [ -n "$NOTARY_TMP_KEYCHAIN" ]; then
    security delete-keychain "$NOTARY_TMP_KEYCHAIN" >/dev/null 2>&1 || true
    NOTARY_TMP_KEYCHAIN=""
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

[ "$(uname -s)" = "Darwin" ] || die "packaging HoneyComb Studio needs macOS (codesign, hdiutil and MyGo disk images)"

for tool in go codesign hdiutil ditto security shasum; do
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
BIN_DIR="$TMP_DIR/bin"
MYGO_OUT="$TMP_DIR/mygo-out"
FINAL_DIR="$TMP_DIR/final"
DMG_STAGE="$TMP_DIR/dmg-stage"
mkdir -p "$BIN_DIR" "$MYGO_OUT" "$FINAL_DIR" "$DMG_STAGE"

APP_NAME="HoneyComb Studio.app"
DMG_NAME="HoneyComb_Studio_${VERSION}_darwin_${ARCH}.dmg"
APP_TMP="$FINAL_DIR/$APP_NAME"
DMG_TMP="$FINAL_DIR/$DMG_NAME"
CODESIGN_ERR="$TMP_DIR/codesign.err"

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

note "Building HoneyComb Studio (MyGo $MYGO_VERSION, darwin/$ARCH, version $VERSION)"
if ! ( cd "$REPO_ROOT/apps/desktop" && \
    CGO_ENABLED=0 go run "$MYGO_TOOL" build \
      -platform "darwin/$ARCH" \
      -version "$VERSION" \
      -o "$MYGO_OUT" \
      -sign - \
      -skip-dmg \
      ./cmd/honeycomb-studio ); then
  die "MyGo failed to build HoneyComb Studio"
fi

APP_SRC="$MYGO_OUT/darwin-$ARCH/$APP_NAME"
[ -d "$APP_SRC" ] || die "MyGo did not produce $APP_SRC"
[ -d "$APP_SRC/Contents/MacOS" ] || die "MyGo app bundle has no Contents/MacOS directory"

# Assemble the bundle: Studio plus the four helper executables beside it.
ditto "$APP_SRC" "$APP_TMP"
for helper in honeycombd hc hivework workbee; do
  cp "$BIN_DIR/$helper" "$APP_TMP/Contents/MacOS/$helper"
  chmod 0755 "$APP_TMP/Contents/MacOS/$helper"
done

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

# Sign one code path (helper executable or app bundle) with the chosen mode.
sign_code() {
  local path="$1"
  local label="$2"
  if [ "$SIGN_MODE" = "adhoc" ]; then
    if ! codesign --force --sign - "$path" >/dev/null 2>"$CODESIGN_ERR"; then
      die "ad-hoc codesign failed for $label: $(tr '\n' ' ' <"$CODESIGN_ERR")"
    fi
  else
    if ! codesign --force --options runtime --timestamp --sign "$SIGN_HASH" "$path" >/dev/null 2>"$CODESIGN_ERR"; then
      die "codesign failed for $label"
    fi
  fi
}

sign_dmg() {
  local path="$1"
  if [ "$SIGN_MODE" = "adhoc" ]; then
    if ! codesign --force --sign - "$path" >/dev/null 2>"$CODESIGN_ERR"; then
      die "ad-hoc codesign failed for the disk image: $(tr '\n' ' ' <"$CODESIGN_ERR")"
    fi
  else
    if ! codesign --force --timestamp --sign "$SIGN_HASH" "$path" >/dev/null 2>"$CODESIGN_ERR"; then
      die "codesign failed for the disk image"
    fi
  fi
}

for helper in honeycombd hc hivework workbee; do
  sign_code "$APP_TMP/Contents/MacOS/$helper" "Contents/MacOS/$helper"
done
sign_code "$APP_TMP" "$APP_NAME"

create_dmg() {
  local app="$1"
  local dmg="$2"
  rm -rf "$DMG_STAGE"
  mkdir -p "$DMG_STAGE"
  ditto "$app" "$DMG_STAGE/$APP_NAME"
  ln -s /Applications "$DMG_STAGE/Applications"
  if ! hdiutil create -quiet -volname "HoneyComb Studio" -srcfolder "$DMG_STAGE" -ov -format UDZO "$dmg"; then
    die "hdiutil failed to create $DMG_NAME"
  fi
}

redact_secrets() {
  local text="$1"
  local secret
  for secret in "${APPLE_ID:-}" "${APPLE_TEAM_ID:-}" "${APPLE_APP_PASSWORD:-}"; do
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

notarize_archive() {
  local path="$1"
  local label="$2"
  local out="$TMP_DIR/notary-$label.json"
  local err="$TMP_DIR/notary-$label.err"
  local status id message detail
  local notary_args=(--keychain-profile "$NOTARY_PROFILE")
  if [ -n "$NOTARY_KEYCHAIN" ]; then
    notary_args+=(--keychain "$NOTARY_KEYCHAIN")
  fi
  if ! xcrun notarytool submit "$path" "${notary_args[@]}" \
      --wait --output-format json >"$out" 2>"$err"; then
    detail="$(redact_secrets "$(cat "$err" "$out" 2>/dev/null | tr '\n' ' ' | cut -c1-400)")"
    die "notary submission failed for $label: $detail"
  fi
  status="$(sed -n 's/.*"status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$out" | head -1)"
  id="$(sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$out" | head -1)"
  [ -n "$status" ] || status="unknown"
  [ -n "$id" ] || id="unknown"
  note "Notarization: $label submission $id -> $status"
  if [ "$status" != "Accepted" ]; then
    message="$(sed -n 's/.*"message"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$out" | head -1)"
    message="$(redact_secrets "$message")"
    [ -n "$message" ] || message="notary service returned no message"
    die "notarization rejected for $label: $message (id $id)"
  fi
}

if [ "$NOTARIZE" -eq 1 ]; then
  if [ -z "$NOTARY_PROFILE" ]; then
    prepare_notary_profile_from_env
  fi
  NOTE_ZIP="$TMP_DIR/notarize-app.zip"
  if ! ditto -c -k --keepParent "$APP_TMP" "$NOTE_ZIP"; then
    die "ditto failed to archive the app for notarization"
  fi
  notarize_archive "$NOTE_ZIP" "app"
  xcrun stapler staple "$APP_TMP" >/dev/null || die "stapler failed to staple the app"
  note "Notarization: app ticket stapled"
  create_dmg "$APP_TMP" "$DMG_TMP"
  sign_dmg "$DMG_TMP"
  notarize_archive "$DMG_TMP" "dmg"
  xcrun stapler staple "$DMG_TMP" >/dev/null || die "stapler failed to staple the disk image"
  note "Notarization: dmg ticket stapled"
else
  create_dmg "$APP_TMP" "$DMG_TMP"
  sign_dmg "$DMG_TMP"
fi

# Publish the completed artifacts to the output directory, replacing earlier
# builds of the same app and DMG name.
rm -rf "$OUT_DIR/$APP_NAME"
rm -f "$OUT_DIR/$DMG_NAME"
ditto "$APP_TMP" "$OUT_DIR/$APP_NAME"
cp "$DMG_TMP" "$OUT_DIR/$DMG_NAME"
chmod 0644 "$OUT_DIR/$DMG_NAME"
FINAL_APP="$OUT_DIR/$APP_NAME"
FINAL_DMG="$OUT_DIR/$DMG_NAME"

note "Verifying app signature"
if ! codesign --verify --deep --strict --verbose=2 "$FINAL_APP"; then
  rm -rf "$FINAL_APP" "$FINAL_DMG"
  die "codesign --verify --deep --strict failed for $FINAL_APP"
fi
note "Verifying disk image signature"
if ! codesign --verify --deep --strict --verbose=2 "$FINAL_DMG"; then
  rm -rf "$FINAL_APP" "$FINAL_DMG"
  die "codesign --verify --deep --strict failed for $FINAL_DMG"
fi
if [ "$NOTARIZE" -eq 1 ]; then
  xcrun stapler validate "$FINAL_APP" >/dev/null || die "stapler validation failed for the app"
  xcrun stapler validate "$FINAL_DMG" >/dev/null || die "stapler validation failed for the disk image"
  note "Notarization: tickets validated for app and dmg"
fi

SHA256="$(shasum -a 256 "$FINAL_DMG" | awk '{print $1}')"
printf '\nPackaged HoneyComb Studio %s (darwin/%s)\n' "$VERSION" "$ARCH"
printf '  app:     %s\n' "$FINAL_APP"
printf '  dmg:     %s\n' "$FINAL_DMG"
printf '  sha256:  %s\n' "$SHA256"
if [ "$ADHOC" -eq 1 ]; then
  printf '  signing: AD-HOC (not for distribution)\n'
else
  printf '  signing: Developer ID Application, hardened runtime\n'
fi
printf '  notarized: %s\n' "$([ "$NOTARIZE" -eq 1 ] && printf 'yes (stapled)' || printf 'no')"
if [ "$ADHOC" -eq 1 ]; then
  printf 'WARNING: ad-hoc signed build; it is not Developer ID signed, not notarized, and not for distribution.\n'
fi
