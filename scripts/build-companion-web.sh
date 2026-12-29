#!/usr/bin/env bash
# HoneyComb Companion web bundle build script.
#
# Compiles the companion (apps/mobile/cmd/honeycomb-companion) to WebAssembly
# with `mygo build -platform web` and verifies the static bundle it produced:
# the index.html a browser opens, Go's wasm_exec.js loader and the app's
# *.wasm module. The bundle is a static site, so honeycombd serves it on the
# origin of its authenticated gateway and a phone opens the daemon address to
# pair and talk to an agent, with no CORS and no second host.
#
# Usage:
#   bash scripts/build-companion-web.sh [--out <dir>]
#
# Options:
#   --out <dir>   output directory of the bundle
#                 (default: <repo>/dist/companion-web)
#   -h, --help    print this help
#
# Serving the bundle:
#   honeycombd -web-dir <dir>       serve it on the authenticated listener
#   cp <dir>/* <data-dir>/web/      or drop it where the daemon looks by default
#
# Runs on macOS (bash 3.2 compatible). It never commits, tags or pushes; the
# artifacts land under --out.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODULE_DIR="$REPO_ROOT/apps/mobile"
PACKAGE="./cmd/honeycomb-companion"

# usage prints the comment block at the top of this script, up to the first
# line that is not a comment: the help text has one home and no line numbers
# that have to be kept in step with it.
usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

die() {
  printf 'scripts/build-companion-web.sh: %s\n' "$1" >&2
  exit 1
}

note() {
  printf '%s\n' "$1"
}

# MyGo is the CLI apps/mobile pins in its own go.mod, so the bundle is built by
# the same MyGo that compiled the app's other platforms.
MYGO_VERSION="$(sed -n 's/.*github\.com\/egoist\/mygo \(v[^ ]*\).*/\1/p' "$MODULE_DIR/go.mod" | head -1)"
[ -n "$MYGO_VERSION" ] || die "apps/mobile/go.mod does not pin github.com/egoist/mygo"
MYGO_TOOL="github.com/egoist/mygo/cmd/mygo@$MYGO_VERSION"

OUT_DIR="$REPO_ROOT/dist/companion-web"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out)
      [ "$#" -ge 2 ] || die "--out needs a value"
      OUT_DIR="$2"; shift 2 ;;
    --out=*)
      OUT_DIR="${1#*=}"; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      printf 'scripts/build-companion-web.sh: unknown option %s\n' "$1" >&2
      usage >&2
      exit 2 ;;
  esac
done

[ -n "$OUT_DIR" ] || die "--out needs a directory"
case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$PWD/$OUT_DIR" ;;
esac

WORK="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-companion-web.XXXXXX")"
cleanup() {
  if [ -n "$WORK" ] && [ -d "$WORK" ]; then
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT

MYGO_OUT="$WORK/out"
mkdir -p "$MYGO_OUT"

note "Building HoneyComb Companion for the web (MyGo $MYGO_VERSION, platform web)"
if ! ( cd "$MODULE_DIR" && CGO_ENABLED=0 go run "$MYGO_TOOL" build \
    -platform web \
    -o "$MYGO_OUT" \
    "$PACKAGE" ) >"$WORK/mygo.log" 2>&1; then
  tail -40 "$WORK/mygo.log" >&2
  printf '\n' >&2
  die "MyGo failed to build the companion web bundle"
fi

BUNDLE="$MYGO_OUT/web"
[ -d "$BUNDLE" ] || die "MyGo produced no web bundle under $MYGO_OUT"

# verify_bundle <dir>: the bundle carries the page, Go's loader and at least one
# WebAssembly module, and none of them is empty.
verify_bundle() {
  local dir="$1"
  local file modules=0
  [ -s "$dir/index.html" ] || die "$dir/index.html is missing or empty"
  [ -s "$dir/wasm_exec.js" ] || die "$dir/wasm_exec.js is missing or empty"
  for file in "$dir"/*.wasm; do
    [ -f "$file" ] || continue
    [ -s "$file" ] || die "$file is empty"
    modules=$((modules + 1))
  done
  [ "$modules" -ge 1 ] || die "$dir carries no *.wasm module"
  printf '%s' "$modules"
}

MODULES="$(verify_bundle "$BUNDLE")"

mkdir -p "$OUT_DIR" || die "cannot create output directory: $OUT_DIR"
# A module of an earlier build is named by its content, so the old one has to
# go: a page that still names it would keep loading the build before this one.
rm -f "$OUT_DIR"/*.wasm
cp -R "$BUNDLE"/. "$OUT_DIR"/ || die "cannot copy the bundle to $OUT_DIR"
verify_bundle "$OUT_DIR" >/dev/null

note "Companion web bundle written to $OUT_DIR"
note "  index.html, wasm_exec.js, $MODULES wasm module(s)"
note "Serve it on the authenticated gateway: honeycombd -web-dir \"$OUT_DIR\""
note "or copy it to <data-dir>/web, where honeycombd looks for it without a flag"
