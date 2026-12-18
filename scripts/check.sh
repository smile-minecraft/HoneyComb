#!/usr/bin/env bash
# HoneyComb repository guard rails.
#
# Five independent checks, all of which must stay green:
#   1. gofmt formatting of every workspace Go file
#   2. go vet across all six workspace modules
#   3. strict module dependency direction (go list -test -deps plus every go.mod)
#   4. repository hygiene (forbidden tracked files, //nolint bypasses, leaked ids)
#   5. UI zero-emoji guard for the apps/* modules
#
# Runs on macOS (bash 3.2) and Linux with only bash, git, go, awk, sed, grep and
# python3 (required in CI) for the UI emoji scan.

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

# SQLite drivers forbidden from apps/* (both direct and transitive imports).
SQLITE_DRIVERS=(
  modernc.org/sqlite
  github.com/mattn/go-sqlite3
  github.com/ncruces/go-sqlite3
  zombiezen.com/go/sqlite
  crawshaw.io/sqlite
  github.com/glebarez/go-sqlite
)

FAILURES=0

phase() { printf '\n== %s %s\n' "$1" "$2"; }
pass() { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1"; FAILURES=$((FAILURES + 1)); }
note() { printf '  note  %s\n' "$1"; }
indent() { sed 's/^/        /'; }

# Fail-closed grep across NUL-delimited file arguments.
# Prints matching lines to stdout. Exits 0 on matches or no matches (grep 0/1)
# and exits non-zero if grep or xargs encounters an error (grep >= 2).
grep_files_safe() {
  local flags="$1"
  local pattern="$2"
  shift 2
  if [ "$#" -eq 0 ]; then
    return 0
  fi
  printf '%s\0' "$@" | xargs -0 sh -c '
    flags="$1"
    pat="$2"
    shift 2
    grep $flags -e "$pat" -- "$@"
    rc=$?
    if [ "$rc" -le 1 ]; then
      exit 0
    fi
    exit "$rc"
  ' _ "$flags" "$pattern"
}

IN_GIT_REPO=0
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  IN_GIT_REPO=1
fi

# ---------------------------------------------------------------------------
# 1. gofmt
# ---------------------------------------------------------------------------
phase "1/5" "gofmt formatting"

if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "unable to list workspace Go files (run this script inside a git checkout)"
else
  workspace_go=()
  while IFS= read -r -d '' f; do
    if [ -f "$f" ]; then
      workspace_go+=("$f")
    fi
  done < <(git ls-files -z --cached --others --exclude-standard -- '*.go')

  if [ "${#workspace_go[@]}" -eq 0 ]; then
    note "no Go files yet"
  elif ! unformatted="$(printf '%s\0' "${workspace_go[@]}" | xargs -0 gofmt -l)"; then
    fail "gofmt itself failed to run"
  elif [ -n "$unformatted" ]; then
    printf '%s\n' "$unformatted" | indent
    fail "files above are not gofmt-clean (run: gofmt -w <files>)"
  else
    pass "all workspace Go files are gofmt-clean"
  fi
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

# Transitive, non-standard dependencies of a package pattern, including test
# and external _test package dependencies.
deps_of() {
  CGO_ENABLED=0 go list -test -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' "$1" \
    | sed 's/ \[.*$//' \
    | sed '/^$/d' \
    | sort -u
}

# check_stdlib_only <label> <package-pattern> <self-module-prefix>
# Fails if any non-standard dependency (production or test) is outside self.
check_stdlib_only() {
  local label="$1"
  local pattern="$2"
  local self="$3"
  local deps bad

  if ! deps="$(deps_of "$pattern")"; then
    fail "$label: unable to load packages for $pattern"
    return 0
  fi

  bad="$(printf '%s\n' "$deps" | awk -v s="$self" '
    /^$/ { next }
    $0 == s || index($0, s "/") == 1 || $0 == s ".test" || $0 == s "_test" { next }
    { print $0 }
  ' | sort -u)"

  if [ -n "$bad" ]; then
    printf '%s\n' "$bad" | indent
    fail "$label must depend only on the Go standard library"
  else
    pass "$label depends only on the Go standard library"
  fi
}

# check_allowed_workspace_imports <label> <package-pattern> <allowed-prefix>...
# Enforces an allow-list for all HoneyComb workspace imports (prod and test).
check_allowed_workspace_imports() {
  local label="$1"
  local pattern="$2"
  shift 2
  local deps allowed_csv bad

  if ! deps="$(deps_of "$pattern")"; then
    fail "$label: unable to load packages for $pattern"
    return 0
  fi

  allowed_csv=""
  local p
  for p in "$@"; do
    if [ -n "$allowed_csv" ]; then
      allowed_csv="${allowed_csv}|${p}"
    else
      allowed_csv="$p"
    fi
  done

  bad="$(printf '%s\n' "$deps" | awk -v root="$MODULE_PREFIX" -v allow="$allowed_csv" '
    BEGIN { n = split(allow, allowed, "|") }
    /^$/ { next }
    !($0 == root || index($0, root "/") == 1) { next }
    {
      ok = 0
      for (i = 1; i <= n; i++) {
        a = allowed[i]
        if ($0 == a || index($0, a "/") == 1 || $0 == a ".test" || $0 == a "_test") {
          ok = 1
          break
        }
      }
      if (!ok) print $0
    }
  ' | sort -u)"

  if [ -n "$bad" ]; then
    printf '%s\n' "$bad" | indent
    fail "$label imports workspace packages outside its allow-list"
  else
    pass "$label workspace import direction is clean"
  fi
}

# forbid_external_imports <label> <package-pattern> <forbidden-prefix>...
# Blocks specific external dependency prefixes (production and test).
forbid_external_imports() {
  local label="$1"
  local pattern="$2"
  shift 2
  local deps prefix matches violation=0

  if ! deps="$(deps_of "$pattern")"; then
    fail "$label: unable to load packages for $pattern"
    return 0
  fi

  for prefix in "$@"; do
    matches="$(printf '%s\n' "$deps" | awk -v p="$prefix" '
      index($0, p) == 1 && ($0 == p || substr($0, length(p) + 1, 1) == "/") { print $0 }
    ' | sort -u)"

    if [ -n "$matches" ]; then
      printf '%s\n' "$matches" | indent
      fail "$label must not depend on $prefix"
      violation=1
    fi
  done

  if [ "$violation" -eq 0 ]; then
    pass "$label has no forbidden external dependencies"
  fi
}

# parse_gomod_directives <go.mod> prints "require <path>" and "replace <path>"
# lines using Go's own go.mod JSON parser.
parse_gomod_directives() {
  go mod edit -json "$1" | awk '
    /^\t"Require": \[/ && !/\[\]/ { sec = "require"; next }
    /^\t"Replace": \[/ && !/\[\]/ { sec = "replace"; next }
    /^\t\]/ { sec = ""; next }
    sec != "" && /"Path":/ {
      p = $0
      sub(/^.*"Path":[[:space:]]*"/, "", p)
      sub(/".*$/, "", p)
      print sec " " p
    }
  '
}

# check_gomod <label> <go.mod> <mode: stdlib-only|workspace|app> [allowed-workspace-require...]
check_gomod() {
  local label="$1"
  local gomod="$2"
  local mode="$3"
  shift 3
  local directives requires replaces bad_req bad_rep bad_sqlite violation=0

  if [ ! -f "$gomod" ]; then
    fail "$label: missing $gomod"
    return 0
  fi

  if ! directives="$(parse_gomod_directives "$gomod")"; then
    fail "$label: unable to parse $gomod via go mod edit -json"
    return 0
  fi

  requires="$(printf '%s\n' "$directives" | awk '$1 == "require" { print $2 }' | sort -u)"
  replaces="$(printf '%s\n' "$directives" | awk '$1 == "replace" { print $2 }' | sort -u)"

  if [ "$mode" = "stdlib-only" ]; then
    if [ -n "$requires" ]; then
      printf '%s\n' "$requires" | indent
      fail "$label: go.mod must not declare any require directives (standard library only)"
      violation=1
    fi
    if [ -n "$replaces" ]; then
      printf '%s\n' "$replaces" | indent
      fail "$label: go.mod must not declare any replace directives"
      violation=1
    fi
    if [ "$violation" -eq 0 ]; then
      pass "$label go.mod has zero external or workspace dependencies"
    fi
    return 0
  fi

  local allowed_csv="" p
  for p in "$@"; do
    if [ -n "$allowed_csv" ]; then
      allowed_csv="${allowed_csv}|${p}"
    else
      allowed_csv="$p"
    fi
  done

  bad_req="$(printf '%s\n' "$requires" | awk -v root="$MODULE_PREFIX" -v allow="$allowed_csv" '
    BEGIN { n = split(allow, allowed, "|") }
    /^$/ { next }
    !($0 == root || index($0, root "/") == 1) { next }
    {
      ok = 0
      for (i = 1; i <= n; i++) {
        if (allowed[i] != "" && $0 == allowed[i]) {
          ok = 1
          break
        }
      }
      if (!ok) print $0
    }
  ' | sort -u)"

  if [ -n "$bad_req" ]; then
    printf '%s\n' "$bad_req" | indent
    fail "$label: go.mod requires workspace modules outside its allow-list"
    violation=1
  fi

  bad_rep="$(printf '%s\n' "$replaces" | awk -v root="$MODULE_PREFIX" '
    /^$/ { next }
    $0 == root || index($0, root "/") == 1 || $0 ~ /^(\.\.?\/|\/)/ { print $0 }
  ' | sort -u)"

  if [ -n "$bad_rep" ]; then
    printf '%s\n' "$bad_rep" | indent
    fail "$label: go.mod must not contain permanent workspace or local-path replace directives"
    violation=1
  fi

  if [ "$mode" = "app" ]; then
    local sqlite_csv="" drv
    for drv in "${SQLITE_DRIVERS[@]}"; do
      if [ -n "$sqlite_csv" ]; then
        sqlite_csv="${sqlite_csv}|${drv}"
      else
        sqlite_csv="$drv"
      fi
    done
    bad_sqlite="$(printf '%s\n' "$requires" | awk -v list="$sqlite_csv" '
      BEGIN { n = split(list, blocked, "|") }
      /^$/ { next }
      {
        for (i = 1; i <= n; i++) {
          b = blocked[i]
          if ($0 == b || index($0, b "/") == 1) {
            print $0
            break
          }
        }
      }
    ' | sort -u)"
    if [ -n "$bad_sqlite" ]; then
      printf '%s\n' "$bad_sqlite" | indent
      fail "$label: go.mod must not require SQLite drivers"
      violation=1
    fi
  fi

  if [ "$violation" -eq 0 ]; then
    pass "$label go.mod dependencies are allowed"
  fi
}

P="$MODULE_PREFIX"

check_stdlib_only "pkg/protocol" ./pkg/protocol/... "$P/pkg/protocol"
check_allowed_workspace_imports "hivework" ./hivework/... \
  "$P/hivework" "$P/pkg/protocol"
check_allowed_workspace_imports "workbee" ./workbee/... \
  "$P/workbee" "$P/pkg/protocol"
check_allowed_workspace_imports "honeycomb" ./honeycomb/... \
  "$P/honeycomb" "$P/pkg/protocol" "$P/hivework" "$P/workbee"
check_allowed_workspace_imports "apps/desktop" ./apps/desktop/... \
  "$P/apps/desktop" "$P/pkg/protocol" "$P/honeycomb/pkg"
check_allowed_workspace_imports "apps/mobile" ./apps/mobile/... \
  "$P/apps/mobile" "$P/pkg/protocol" "$P/honeycomb/pkg"

forbid_external_imports "apps/desktop" ./apps/desktop/... "${SQLITE_DRIVERS[@]}"
forbid_external_imports "apps/mobile" ./apps/mobile/... "${SQLITE_DRIVERS[@]}"

check_gomod "pkg/protocol" pkg/protocol/go.mod stdlib-only
check_gomod "hivework" hivework/go.mod workspace "$P/pkg/protocol"
check_gomod "workbee" workbee/go.mod workspace "$P/pkg/protocol"
check_gomod "honeycomb" honeycomb/go.mod workspace "$P/pkg/protocol" "$P/hivework" "$P/workbee"
check_gomod "apps/desktop" apps/desktop/go.mod app "$P/pkg/protocol" "$P/honeycomb"
check_gomod "apps/mobile" apps/mobile/go.mod app "$P/pkg/protocol" "$P/honeycomb"

# ---------------------------------------------------------------------------
# 4. repository hygiene
# ---------------------------------------------------------------------------
phase "4/5" "repository hygiene"

if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "unable to list repository files (run this script inside a git checkout)"
else
  forbidden_files=()
  while IFS= read -r -d '' f; do
    if [ -z "$f" ]; then
      continue
    fi
    hit=0
    case "/$f/" in
      */.project-doc/*|*/.smilework/*|*/.ultrawork/*) hit=1 ;;
    esac
    base="${f##*/}"
    case "$base" in
      *.db|*.db-wal|*.db-shm|*.sqlite|*.sqlite-wal|*.sqlite-shm|*.sqlite3|*.sqlite3-wal|*.sqlite3-shm) hit=1 ;;
      .env) hit=1 ;;
      .env.*)
        if [ "$base" != ".env.example" ]; then
          hit=1
        fi
        ;;
    esac
    if [ "$hit" -eq 1 ]; then
      forbidden_files+=("$f")
    fi
  done < <(git ls-files -z)

  if [ "${#forbidden_files[@]}" -gt 0 ]; then
    printf '%s\n' "${forbidden_files[@]}" | indent
    fail "tracked files include local-only data or internal documents"
  else
    pass "no local-only or internal files are tracked"
  fi

  workspace_files=()
  non_test_go=()
  while IFS= read -r -d '' f; do
    if [ -f "$f" ]; then
      workspace_files+=("$f")
      case "$f" in
        *_test.go) ;;
        *.go) non_test_go+=("$f") ;;
      esac
    fi
  done < <(git ls-files -z --cached --others --exclude-standard)

  if [ "${#non_test_go[@]}" -eq 0 ]; then
    pass "no //nolint suppressions in non-test Go files"
  elif ! nolint_hits="$(grep_files_safe "-HnE" '//[[:space:]]*nolint' "${non_test_go[@]}")"; then
    fail "failed to scan non-test Go files for //nolint suppressions"
  elif [ -n "$nolint_hits" ]; then
    printf '%s\n' "$nolint_hits" | indent
    fail "unapproved //nolint suppressions in non-test Go files"
  else
    pass "no //nolint suppressions in non-test Go files"
  fi

  if [ "${#workspace_files[@]}" -eq 0 ]; then
    pass "no internal tracking identifiers in workspace files"
  elif ! leaked_ids="$(grep_files_safe "-HnEI" 'work-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|sess_[0-9A-Z]{26}' "${workspace_files[@]}")"; then
    fail "failed to scan workspace files for leaked tracking identifiers"
  elif [ -n "$leaked_ids" ]; then
    printf '%s\n' "$leaked_ids" | indent
    fail "internal tracking identifiers leaked into workspace files"
  else
    pass "no internal tracking identifiers in workspace files"
  fi
fi

# ---------------------------------------------------------------------------
# 5. UI zero-emoji guard
# ---------------------------------------------------------------------------
phase "5/5" "UI zero-emoji guard (apps/*)"

ui_files=()
if [ "$IN_GIT_REPO" -eq 1 ]; then
  while IFS= read -r -d '' ui_path; do
    if [ -f "$ui_path" ]; then
      ui_files+=("$ui_path")
    fi
  done < <(git ls-files -z --cached --others --exclude-standard -- \
    'apps/desktop/*.go' 'apps/mobile/*.go' \
    'apps/desktop/*.svg' 'apps/mobile/*.svg')
fi

if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "unable to list UI source files (run this script inside a git checkout)"
elif [ "${#ui_files[@]}" -eq 0 ]; then
  note "no Go or SVG UI sources under apps/* yet; emoji guard skipped"
elif ! command -v python3 >/dev/null 2>&1; then
  if [ "${CI:-}" = "true" ]; then
    fail "python3 is required in CI for the UI zero-emoji guard"
  else
    note "python3 not available; emoji guard skipped"
  fi
elif emoji_out="$(python3 - "${ui_files[@]}" <<'PY'
import sys
import unicodedata

# Covers all Unicode Emoji_Presentation=Yes code points, Regional Indicator
# flags (U+1F1E6..U+1F1FF), BMP symbol/control/shape/star emoji code points,
# emoji variation selector-16 (U+FE0F), keycap combiner (U+20E3), and flag tag
# characters (U+E0020..U+E007F).
FORBIDDEN_RANGES = (
    (0x1F000, 0x1FAFF),
    (0x2600, 0x27BF),
    (0x231A, 0x231B),
    (0x23E9, 0x23F3),
    (0x23F8, 0x23FA),
    (0x25AA, 0x25AB),
    (0x25FB, 0x25FE),
    (0x2934, 0x2935),
    (0x2B05, 0x2B07),
    (0x2B1B, 0x2B1C),
    (0xE0020, 0xE007F),
)

FORBIDDEN_CODEPOINTS = {
    0x20E3,
    0x2328,
    0x23CF,
    0x24C2,
    0x25B6,
    0x25C0,
    0x2B50,
    0x2B55,
    0x3030,
    0x303D,
    0x3297,
    0x3299,
    0xFE0F,
}

def is_forbidden_emoji(cp):
    if cp in FORBIDDEN_CODEPOINTS:
        return True
    for low, high in FORBIDDEN_RANGES:
        if low <= cp <= high:
            return True
    return False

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
            if is_forbidden_emoji(codepoint):
                print(
                    "%s:%d:%d: forbidden system emoji U+%04X (%s)"
                    % (path, lineno, col, codepoint, unicodedata.name(char, "unknown"))
                )
                hits += 1

sys.exit(1 if hits else 0)
PY
)"; then
  pass "apps/* UI sources contain no system emoji characters"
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
