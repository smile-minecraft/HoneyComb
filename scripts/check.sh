#!/usr/bin/env bash
# HoneyComb repository guard rails.
#
# Five independent checks, all of which must stay green:
#   1. gofmt formatting of every tracked Go file
#   2. go vet across all six workspace modules
#   3. strict module dependency direction (go list -deps plus every go.mod)
#   4. repository hygiene (forbidden tracked files, //nolint bypasses, leaked ids)
#   5. UI zero-emoji guard for the apps/* modules
#
# Runs on macOS (bash 3.2) and Linux with only bash, git, go, awk, sed, grep and
# an optional python3 for the UI emoji scan.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MODULE_PREFIX="github.com/smile-minecraft/HoneyComb"

# Package patterns covering every module listed in go.work.
ALL_PACKAGES=(
  ./pkg/protocol/...
  ./hivework/...
  ./workbee/...
  ./honeycomb/...
  ./apps/desktop/...
  ./apps/mobile/...
)

FAILURES=0

phase() { printf '\n== %s %s\n' "$1" "$2"; }
pass() { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1"; FAILURES=$((FAILURES + 1)); }
note() { printf '  note  %s\n' "$1"; }
indent() { sed 's/^/        /'; }

# ---------------------------------------------------------------------------
# 1. gofmt
# ---------------------------------------------------------------------------
phase "1/5" "gofmt formatting"

if ! workspace_go="$(git ls-files --cached --others --exclude-standard -- '*.go' | while IFS= read -r f; do [ -f "$f" ] && printf '%s\n' "$f"; done | sort -u)"; then
  fail "unable to list workspace Go files (run this script inside a git checkout)"
elif [ -z "$workspace_go" ]; then
  note "no Go files yet"
elif ! unformatted="$(printf '%s\n' "$workspace_go" | xargs gofmt -l)"; then
  fail "gofmt itself failed to run"
elif [ -n "$unformatted" ]; then
  printf '%s\n' "$unformatted" | indent
  fail "files above are not gofmt-clean (run: gofmt -w <files>)"
else
  pass "all workspace Go files are gofmt-clean"
fi

# ---------------------------------------------------------------------------
# 2. go vet
# ---------------------------------------------------------------------------
phase "2/5" "go vet (all modules)"

if CGO_ENABLED=0 go vet "${ALL_PACKAGES[@]}"; then
  pass "go vet reported no findings across all six modules"
else
  fail "go vet reported findings"
fi

# ---------------------------------------------------------------------------
# 3. module dependency direction
# ---------------------------------------------------------------------------
phase "3/5" "module dependency direction"

# Transitive, non-standard dependencies of a package pattern.
deps_of() {
  CGO_ENABLED=0 go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' "$1"
}

# forbid_imports <label> <package-pattern> <forbidden-import-prefix>...
forbid_imports() {
  local label="$1"
  local pattern="$2"
  shift 2
  local deps prefix matches short violation=0

  if ! deps="$(deps_of "$pattern")"; then
    fail "$label: unable to load packages for $pattern"
    return 0
  fi

  for prefix in "$@"; do
    matches="$(printf '%s\n' "$deps" | awk -v p="$prefix" '
      index($0, p) == 1 && ($0 == p || substr($0, length(p) + 1, 1) == "/") { print $0 }
    ' | sort -u)"

    if [ -n "$matches" ]; then
      short="$prefix"
      case "$prefix" in
        "$MODULE_PREFIX"/*) short="${prefix#$MODULE_PREFIX/}" ;;
      esac
      printf '%s\n' "$matches" | indent
      fail "$label must not depend on $short"
      violation=1
    fi
  done

  if [ "$violation" -eq 0 ]; then
    pass "$label dependency direction is clean"
  fi
}

# cross_module_refs <go.mod> prints every HoneyComb module referenced by a
# require or replace directive in that go.mod.
cross_module_refs() {
  awk -v prefix="$MODULE_PREFIX" '
    {
      line = $0
      sub(/\/\/.*/, "", line)
      if (line ~ /^[[:space:]]*$/) next
      if (line ~ /^[[:space:]]*module[[:space:]]/) next
      if (line ~ /^[[:space:]]*(go|toolchain)[[:space:]]/) next
      if (line ~ /^[[:space:]]*(require|replace)[[:space:]]*\(/) next
      if (line ~ /^[[:space:]]*\)/) next
      sub(/^[[:space:]]*(require|replace)[[:space:]]+/, "", line)
      n = split(line, fields, /[[:space:]]+/)
      for (i = 1; i <= n; i++) {
        if (index(fields[i], prefix "/") == 1) print fields[i]
      }
    }
  ' "$1" | sort -u
}

# check_gomod_refs <label> <go.mod> <allowed-cross-module-path>...
check_gomod_refs() {
  local label="$1"
  local gomod="$2"
  shift 2
  local refs allowed bad

  if [ ! -f "$gomod" ]; then
    fail "$label: missing $gomod"
    return 0
  fi

  refs="$(cross_module_refs "$gomod")"
  allowed=""
  if [ "$#" -gt 0 ]; then
    allowed="$(printf '%s\n' "$@" | sed '/^$/d')"
  fi

  if [ -n "$allowed" ]; then
    bad="$(printf '%s\n' "$refs" | sed '/^$/d' | grep -vxF -f <(printf '%s\n' "$allowed") || true)"
  else
    bad="$(printf '%s\n' "$refs" | sed '/^$/d' || true)"
  fi

  if [ -n "$bad" ]; then
    printf '%s\n' "$bad" | indent
    fail "$label: go.mod declares module dependencies outside the allowed set"
  else
    pass "$label go.mod dependencies are allowed"
  fi
}

P="$MODULE_PREFIX"

forbid_imports "pkg/protocol" ./pkg/protocol/... \
  "$P/hivework" "$P/workbee" "$P/honeycomb" "$P/apps"
forbid_imports "hivework" ./hivework/... \
  "$P/workbee" "$P/honeycomb" "$P/apps"
forbid_imports "workbee" ./workbee/... \
  "$P/hivework" "$P/honeycomb" "$P/apps"
forbid_imports "honeycomb" ./honeycomb/... \
  "$P/apps"
forbid_imports "apps/desktop" ./apps/desktop/... \
  "$P/hivework/internal" "$P/workbee/internal" "$P/honeycomb/internal" "modernc.org/sqlite"
forbid_imports "apps/mobile" ./apps/mobile/... \
  "$P/hivework/internal" "$P/workbee/internal" "$P/honeycomb/internal" "modernc.org/sqlite"

check_gomod_refs "pkg/protocol" pkg/protocol/go.mod
check_gomod_refs "hivework" hivework/go.mod "$P/pkg/protocol"
check_gomod_refs "workbee" workbee/go.mod "$P/pkg/protocol"
check_gomod_refs "honeycomb" honeycomb/go.mod "$P/pkg/protocol" "$P/hivework" "$P/workbee"
check_gomod_refs "apps/desktop" apps/desktop/go.mod "$P/pkg/protocol" "$P/honeycomb"
check_gomod_refs "apps/mobile" apps/mobile/go.mod "$P/pkg/protocol" "$P/honeycomb"

# ---------------------------------------------------------------------------
# 4. repository hygiene
# ---------------------------------------------------------------------------
phase "4/5" "repository hygiene"

if ! tracked_files="$(git ls-files)"; then
  fail "unable to list tracked files (run this script inside a git checkout)"
  tracked_files=""
fi

forbidden_files="$(printf '%s\n' "$tracked_files" | awk '
  /^$/ { next }
  {
    n = split($0, segments, "/")
    name = segments[n]
    hit = 0
    for (i = 1; i <= n; i++) {
      if (segments[i] == ".project-doc" || segments[i] == ".smilework" || segments[i] == ".ultrawork") hit = 1
    }
    if (name ~ /\.(db|sqlite|sqlite3)$/) hit = 1
    if (name == ".env" || (name ~ /^\.env\./ && name != ".env.example")) hit = 1
    if (hit) print $0
  }
' | sort -u)"

if [ -n "$forbidden_files" ]; then
  printf '%s\n' "$forbidden_files" | indent
  fail "tracked files include local-only data or internal documents"
else
  pass "no local-only or internal files are tracked"
fi

workspace_files="$(git ls-files --cached --others --exclude-standard | while IFS= read -r f; do [ -f "$f" ] && printf '%s\n' "$f"; done | sort -u)"

non_test_go="$(printf '%s\n' "$workspace_files" | awk '/\.go$/ && !/_test\.go$/ { print }')"
if [ -n "$non_test_go" ]; then
  nolint_hits="$(printf '%s\n' "$non_test_go" | xargs grep -nE '//[[:space:]]*nolint' || true)"
else
  nolint_hits=""
fi
if [ -n "$nolint_hits" ]; then
  printf '%s\n' "$nolint_hits" | indent
  fail "unapproved //nolint suppressions in non-test Go files"
else
  pass "no //nolint suppressions in non-test Go files"
fi

if [ -n "$workspace_files" ]; then
  leaked_ids="$(printf '%s\n' "$workspace_files" | xargs grep -nEI 'work-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|sess_[0-9A-Z]{26}' || true)"
else
  leaked_ids=""
fi
if [ -n "$leaked_ids" ]; then
  printf '%s\n' "$leaked_ids" | indent
  fail "internal tracking identifiers leaked into workspace files"
else
  pass "no internal tracking identifiers in workspace files"
fi

# ---------------------------------------------------------------------------
# 5. UI zero-emoji guard
# ---------------------------------------------------------------------------
phase "5/5" "UI zero-emoji guard (apps/*)"

ui_files=()
ui_list="$(git ls-files --cached --others --exclude-standard -- 'apps/desktop/*.go' 'apps/mobile/*.go' | while IFS= read -r f; do [ -f "$f" ] && printf '%s\n' "$f"; done | sort -u || true)"
while IFS= read -r ui_path; do
  if [ -n "$ui_path" ]; then
    ui_files+=("$ui_path")
  fi
done <<EOF
$ui_list
EOF

if [ "${#ui_files[@]}" -eq 0 ]; then
  note "no Go UI sources under apps/* yet; emoji guard skipped"
elif ! command -v python3 >/dev/null 2>&1; then
  note "python3 not available; emoji guard skipped"
elif emoji_out="$(python3 - "${ui_files[@]}" <<'PY'
import sys
import unicodedata

FORBIDDEN_RANGES = ((0x1F300, 0x1FAFF), (0x2600, 0x27BF))
hits = 0

for path in sys.argv[1:]:
    try:
        with open(path, "r", encoding="utf-8") as handle:
            lines = handle.readlines()
    except OSError as exc:
        print("cannot read %s: %s" % (path, exc))
        hits += 1
        continue
    for lineno, line in enumerate(lines, 1):
        for col, char in enumerate(line, 1):
            codepoint = ord(char)
            for low, high in FORBIDDEN_RANGES:
                if low <= codepoint <= high:
                    print(
                        "%s:%d:%d: forbidden system emoji U+%04X (%s)"
                        % (path, lineno, col, codepoint, unicodedata.name(char, "unknown"))
                    )
                    hits += 1
                    break

sys.exit(1 if hits else 0)
PY
)"; then
  pass "apps/* Go sources contain no system emoji characters"
else
  if [ -n "$emoji_out" ]; then
    printf '%s\n' "$emoji_out" | indent
  fi
  fail "system emoji characters found in UI sources (use monochrome line-art SVG icons)"
fi

# ---------------------------------------------------------------------------
# summary
# ---------------------------------------------------------------------------
printf '\n'
if [ "$FAILURES" -gt 0 ]; then
  printf 'scripts/check.sh: %d check(s) failed\n' "$FAILURES"
  exit 1
fi
printf 'scripts/check.sh: all checks passed\n'
