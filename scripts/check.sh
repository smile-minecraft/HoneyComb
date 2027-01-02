#!/usr/bin/env bash
# HoneyComb repository guard rails.
#
# Five independent checks, all of which must stay green:
#   1. gofmt formatting of every workspace Go file
#   2. go vet across all six workspace modules
#   3. strict module dependency direction:
#        a) build-tag-independent Go AST import audit (all .go files, incl. tests)
#        b) transitive dependency graph across darwin/arm64, linux/amd64, windows/amd64
#        c) go.mod require/replace directive audit via go mod edit -json
#   4. repository hygiene (forbidden tracked files, //nolint bypasses, leaked ids)
#   5. UI zero-emoji guard across all text sources under apps/desktop and apps/mobile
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

CROSS_TARGETS=(
  darwin/arm64
  linux/amd64
  windows/amd64
)

# SQLite drivers forbidden from apps/* (both direct and transitive imports).
SQLITE_DRIVERS=(
  modernc.org/sqlite
  github.com/mattn/go-sqlite3
  github.com/ncruces/go-sqlite3
  zombiezen.com/go/sqlite
  crawshaw.io/sqlite
  github.com/glebarez/go-sqlite
  github.com/glebarez/sqlite
)

CHECK_TMP=""
cleanup() {
  if [ -n "$CHECK_TMP" ] && [ -d "$CHECK_TMP" ]; then
    rm -rf "$CHECK_TMP"
  fi
}
trap cleanup EXIT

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

workspace_go=()
if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "unable to list workspace Go files (run this script inside a git checkout)"
else
  while IFS= read -r -d '' f; do
    if [ -f "$f" ]; then
      workspace_go+=("$f")
    fi
  done < <(git ls-files -z --cached --others --exclude-standard -- '*.go')

  if [ "${#workspace_go[@]}" -eq 0 ]; then
    note "no Go files yet"
  elif ! unformatted="$(printf '%s\0' "${workspace_go[@]}" | xargs -0 gofmt -l --)"; then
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

CHECK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-check.XXXXXX")"

# 3a. Build-tag-independent AST import audit across every workspace .go file.
# Catches forbidden imports behind //go:build windows, //go:build darwin,
# //go:build tools, //go:build ignore, custom tags, and *_test.go files, as
# well as any cgo import "C".
if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "AST import audit skipped: not inside a git checkout"
elif [ "${#workspace_go[@]}" -eq 0 ]; then
  note "no Go files for AST import audit"
else
  if ! CGO_ENABLED=0 go list std > "$CHECK_TMP/std-host.txt"; then
    fail "unable to list Go standard library packages"
  else
    cat <<'GOEOF' > "$CHECK_TMP/astcheck.go"
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func matchPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func moduleOf(rel string) string {
	rel = filepath.ToSlash(rel)
	for _, m := range []string{"pkg/protocol", "hivework", "workbee", "honeycomb", "apps/desktop", "apps/mobile"} {
		if strings.HasPrefix(rel, m+"/") {
			return m
		}
	}
	return ""
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: astcheck <module-prefix> <std-list-file> <sqlite-csv>")
		os.Exit(2)
	}
	root := os.Args[1]
	stdFile := os.Args[2]
	sqliteCSV := os.Args[3]

	stdSet := make(map[string]bool)
	sf, err := os.Open(stdFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot open std list: %v\n", err)
		os.Exit(2)
	}
	sc := bufio.NewScanner(sf)
	for sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			stdSet[t] = true
		}
	}
	sf.Close()

	var sqliteDrivers []string
	for _, s := range strings.Split(sqliteCSV, ",") {
		if s != "" {
			sqliteDrivers = append(sqliteDrivers, s)
		}
	}

	allowedWorkspace := map[string][]string{
		"hivework":     {root + "/hivework", root + "/pkg/protocol"},
		"workbee":      {root + "/workbee", root + "/pkg/protocol"},
		"honeycomb":    {root + "/honeycomb", root + "/pkg/protocol", root + "/hivework", root + "/workbee"},
		"apps/desktop": {root + "/apps/desktop", root + "/pkg/protocol", root + "/honeycomb/pkg"},
		"apps/mobile":  {root + "/apps/mobile", root + "/pkg/protocol", root + "/honeycomb/pkg"},
	}

	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot read file list: %v\n", err)
		os.Exit(2)
	}

	fset := token.NewFileSet()
	violations := 0
	for _, part := range bytes.Split(raw, []byte{0}) {
		if len(part) == 0 {
			continue
		}
		rel := string(part)
		mod := moduleOf(rel)
		if mod == "" {
			continue
		}
		f, err := parser.ParseFile(fset, rel, nil, parser.ImportsOnly)
		if err != nil {
			fmt.Printf("%s: failed to parse Go imports: %v\n", rel, err)
			violations++
			continue
		}
		for _, spec := range f.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				fmt.Printf("%s: invalid import literal %s\n", rel, spec.Path.Value)
				violations++
				continue
			}
			pos := fset.Position(spec.Pos())
			if imp == "C" {
				fmt.Printf("%s:%d: forbidden cgo import \"C\" (%s)\n", rel, pos.Line, mod)
				violations++
				continue
			}
			if mod == "pkg/protocol" {
				if !stdSet[imp] && !matchPrefix(imp, root+"/pkg/protocol") {
					fmt.Printf("%s:%d: pkg/protocol must depend only on Go stdlib (found %s)\n", rel, pos.Line, imp)
					violations++
				}
				continue
			}
			if matchPrefix(imp, root) {
				ok := false
				for _, a := range allowedWorkspace[mod] {
					if matchPrefix(imp, a) {
						ok = true
						break
					}
				}
				if !ok {
					fmt.Printf("%s:%d: %s imports workspace package outside allow-list: %s\n", rel, pos.Line, mod, imp)
					violations++
				}
			}
			if mod == "apps/desktop" || mod == "apps/mobile" {
				for _, drv := range sqliteDrivers {
					if matchPrefix(imp, drv) {
						fmt.Printf("%s:%d: %s must not import SQLite driver %s\n", rel, pos.Line, mod, imp)
						violations++
						break
					}
				}
			}
		}
	}

	if violations > 0 {
		os.Exit(1)
	}
}
GOEOF
    sqlite_csv=""
    for drv in "${SQLITE_DRIVERS[@]}"; do
      if [ -n "$sqlite_csv" ]; then
        sqlite_csv="${sqlite_csv},${drv}"
      else
        sqlite_csv="$drv"
      fi
    done

    if ast_out="$(printf '%s\0' "${workspace_go[@]}" | GOWORK=off CGO_ENABLED=0 go run "$CHECK_TMP/astcheck.go" "$MODULE_PREFIX" "$CHECK_TMP/std-host.txt" "$sqlite_csv" 2>&1)"; then
      pass "build-tag-independent AST import audit is clean across all Go files"
    else
      if [ -n "$ast_out" ]; then
        printf '%s\n' "$ast_out" | indent
      fi
      fail "build-tag-independent AST import audit found forbidden imports"
    fi
  fi
fi

# 3b. Transitive dependency graph across all three release platforms
# (darwin/arm64, linux/amd64, windows/amd64), including test dependencies.
check_transitive_platform() {
  local target="$1"
  local goos="${target%%/*}"
  local goarch="${target##*/}"
  local std_file="$CHECK_TMP/std-${goos}-${goarch}.txt"
  local deps_file="$CHECK_TMP/deps-${goos}-${goarch}.txt"
  local violations

  if ! GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go list std > "$std_file"; then
    fail "transitive audit ($target): unable to list stdlib packages"
    return 0
  fi

  if ! GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go list -test \
      -f '{{.ImportPath}}{{range .Deps}}{{"\t"}}{{.}}{{end}}' \
      "${ALL_PACKAGES[@]}" > "$deps_file"; then
    fail "transitive audit ($target): unable to load workspace packages"
    return 0
  fi

  local sqlite_pipe="" drv
  for drv in "${SQLITE_DRIVERS[@]}"; do
    if [ -n "$sqlite_pipe" ]; then
      sqlite_pipe="${sqlite_pipe}|${drv}"
    else
      sqlite_pipe="$drv"
    fi
  done

  violations="$(awk -F '\t' -v root="$MODULE_PREFIX" -v sqlite_list="$sqlite_pipe" -v target="$target" '
    function match_pkg(path, prefix) {
      return (path == prefix || index(path, prefix "/") == 1 || path == prefix ".test" || path == prefix "_test")
    }
    function owner_of(pkg) {
      if (match_pkg(pkg, root "/pkg/protocol")) return "pkg/protocol"
      if (match_pkg(pkg, root "/hivework")) return "hivework"
      if (match_pkg(pkg, root "/workbee")) return "workbee"
      if (match_pkg(pkg, root "/honeycomb")) return "honeycomb"
      if (match_pkg(pkg, root "/apps/desktop")) return "apps/desktop"
      if (match_pkg(pkg, root "/apps/mobile")) return "apps/mobile"
      return ""
    }
    function workspace_allowed(owner, dep) {
      if (owner == "pkg/protocol") return match_pkg(dep, root "/pkg/protocol")
      if (owner == "hivework") return (match_pkg(dep, root "/hivework") || match_pkg(dep, root "/pkg/protocol"))
      if (owner == "workbee") return (match_pkg(dep, root "/workbee") || match_pkg(dep, root "/pkg/protocol"))
      if (owner == "honeycomb") return (match_pkg(dep, root "/honeycomb") || match_pkg(dep, root "/pkg/protocol") || match_pkg(dep, root "/hivework") || match_pkg(dep, root "/workbee"))
      if (owner == "apps/desktop") return (match_pkg(dep, root "/apps/desktop") || match_pkg(dep, root "/pkg/protocol") || match_pkg(dep, root "/honeycomb/pkg"))
      if (owner == "apps/mobile") return (match_pkg(dep, root "/apps/mobile") || match_pkg(dep, root "/pkg/protocol") || match_pkg(dep, root "/honeycomb/pkg"))
      return 0
    }
    BEGIN {
      nsqlite = split(sqlite_list, sqlite_arr, "|")
    }
    NR == FNR {
      if ($0 != "") std[$0] = 1
      next
    }
    {
      pkg = $1
      sub(/ \[.*$/, "", pkg)
      owner = owner_of(pkg)
      if (owner == "") next
      for (i = 2; i <= NF; i++) {
        dep = $i
        sub(/ \[.*$/, "", dep)
        if (dep == "") continue
        if (dep == "C") {
          print "[" target "] " owner " (" pkg ") depends on cgo \"C\""
          continue
        }
        if (owner == "pkg/protocol") {
          if (!(dep in std) && !match_pkg(dep, root "/pkg/protocol")) {
            print "[" target "] pkg/protocol (" pkg ") must depend only on stdlib (found " dep ")"
          }
          continue
        }
        if (match_pkg(dep, root)) {
          if (!workspace_allowed(owner, dep)) {
            print "[" target "] " owner " (" pkg ") transitively depends on disallowed workspace package: " dep
          }
        }
        if (owner == "apps/desktop" || owner == "apps/mobile") {
          for (j = 1; j <= nsqlite; j++) {
            s = sqlite_arr[j]
            if (s != "" && (dep == s || index(dep, s "/") == 1)) {
              print "[" target "] " owner " (" pkg ") must not depend on SQLite driver: " dep
              break
            }
          }
        }
      }
    }
  ' "$std_file" "$deps_file" | sort -u)"

  if [ -n "$violations" ]; then
    printf '%s\n' "$violations" | indent
    fail "transitive dependency direction failed for $target"
  else
    pass "transitive dependency graph ($target, prod + test) is clean"
  fi
}

for target in "${CROSS_TARGETS[@]}"; do
  check_transitive_platform "$target"
done

# 3c. go.mod require/replace directive audit via Go's own parser.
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
    local sqlite_pipe="" drv
    for drv in "${SQLITE_DRIVERS[@]}"; do
      if [ -n "$sqlite_pipe" ]; then
        sqlite_pipe="${sqlite_pipe}|${drv}"
      else
        sqlite_pipe="$drv"
      fi
    done
    bad_sqlite="$(printf '%s\n' "$requires" | awk -v list="$sqlite_pipe" '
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
  elif ! leaked_ids="$(grep_files_safe "-HnEIi" 'work-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|sess_[0-9a-z]{26}' "${workspace_files[@]}")"; then
    fail "failed to scan workspace files for leaked tracking identifiers"
  elif [ -n "$leaked_ids" ]; then
    printf '%s\n' "$leaked_ids" | indent
    fail "internal tracking identifiers leaked into workspace files"
  else
    pass "no internal tracking identifiers in workspace files"
  fi

  if git rev-parse --verify -q HEAD >/dev/null 2>&1; then
    commit_range="-n 1 HEAD"
    base_ref="origin/${GITHUB_BASE_REF:-main}"
    if git rev-parse --verify -q "$base_ref" >/dev/null 2>&1; then
      branch_commits="$(git rev-list --count "$base_ref..HEAD" 2>/dev/null || echo 0)"
      if [ "${branch_commits:-0}" -gt 0 ]; then
        commit_range="$base_ref..HEAD"
      fi
    elif git rev-parse --verify -q HEAD^2 >/dev/null 2>&1; then
      commit_range="HEAD^1..HEAD^2"
    fi
    # shellcheck disable=SC2086
    ai_attr_hits="$(git log $commit_range --format='%h %s%n%b' | grep -niE '^[[:space:]]*Co-Authored-By:|noreply@anthropic\.com|Generated with \[Claude' || true)"
    if [ -n "$ai_attr_hits" ]; then
      printf '%s\n' "$ai_attr_hits" | indent
      fail "commit messages contain disallowed AI attribution or Co-Authored-By trailers"
    else
      pass "commit messages contain no AI attribution or Co-Authored-By trailers"
    fi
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
  done < <(git ls-files -z --cached --others --exclude-standard -- apps/desktop apps/mobile)
fi

if [ "$IN_GIT_REPO" -ne 1 ]; then
  fail "unable to list UI source files (run this script inside a git checkout)"
elif [ "${#ui_files[@]}" -eq 0 ]; then
  note "no UI sources under apps/* yet; emoji guard skipped"
elif ! command -v python3 >/dev/null 2>&1; then
  if [ "${CI:-}" = "true" ]; then
    fail "python3 is required in CI for the UI zero-emoji guard"
  else
    note "python3 not available; emoji guard skipped"
  fi
else
  if [ -z "$CHECK_TMP" ] || [ ! -d "$CHECK_TMP" ]; then
    CHECK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-check.XXXXXX")"
  fi
  cat <<'PY' > "$CHECK_TMP/emojicheck.py"
import os
import sys
import unicodedata

# Binary asset extensions skipped; all other non-NUL text/source files under
# apps/desktop and apps/mobile (.go, .svg, .html, .css, .ts, .tsx, .js,
# .swift, .kt, .json, .md, etc.) are scanned strictly.
BINARY_EXTS = {
    ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".icns",
    ".ttf", ".otf", ".woff", ".woff2", ".eot",
    ".pdf", ".zip", ".gz", ".tar", ".tgz", ".7z", ".wasm",
    ".o", ".a", ".so", ".dylib", ".dll", ".exe", ".bin",
}

# Covers all Unicode Emoji_Presentation=Yes code points, Regional Indicator
# flags (U+1F1E6..U+1FAFF), BMP symbol/control/shape/star emoji code points,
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

raw_paths = sys.stdin.buffer.read().split(b"\x00")
for raw_path in raw_paths:
    if not raw_path:
        continue
    path = raw_path.decode("utf-8", "surrogateescape")
    ext = os.path.splitext(path)[1].lower()
    if ext in BINARY_EXTS:
        continue
    try:
        with open(path, "rb") as handle:
            raw = handle.read()
    except OSError as exc:
        print("cannot read %s: %s" % (path, exc))
        hits += 1
        continue
    if b"\x00" in raw:
        continue
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        print("cannot decode UTF-8 text file %s: %s" % (path, exc))
        hits += 1
        continue
    for lineno, line in enumerate(text.splitlines(), 1):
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
  if emoji_out="$(printf '%s\0' "${ui_files[@]}" | python3 "$CHECK_TMP/emojicheck.py")"; then
    pass "apps/* UI text sources contain no system emoji characters"
  else
    if [ -n "$emoji_out" ]; then
      printf '%s\n' "$emoji_out" | indent
    fi
    fail "system emoji characters found in UI sources (use monochrome line-art SVG icons)"
  fi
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
