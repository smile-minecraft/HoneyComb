#!/usr/bin/env bash
# HoneyComb development verification loop: run the tests of the packages a change
# actually affects instead of the whole workspace.
#
# Usage: scripts/dev-verify.sh [options] [path ...]
#
#   --changed      verify the packages the changed files affect. Without paths
#                  the change set is the working tree: git diff against HEAD plus
#                  the untracked files. This is the default.
#   --all          verify every package of the six modules
#   --list         print the affected package import paths and exit without
#                  running a single test
#   --include-expensive
#                  also run the packages that carry the end-to-end suites of the
#                  release CLIs (*/cmd/*). They take minutes, so a change that
#                  reaches one of them reports it and leaves it to
#                  scripts/verify.sh unless this flag asks for it
#   --timeout D    go test timeout (default 10m, or DEV_VERIFY_GO_TEST_FLAGS)
#   -h, --help     print this text
#
# Paths are repository relative (an absolute path inside this checkout works
# too). Naming the paths explicitly is what makes the script usable from a test
# or from a post-commit hook: scripts/dev-verify.sh --changed workbee/pkg/swarm/heavy.go
#
# How the affected packages are found:
#
#   1. one go list call over the six modules of go.work yields every package and
#      the workspace packages it imports;
#   2. every changed file is mapped to its package. A file that no package
#      directory covers falls back to the nearest ancestor directory that holds
#      a package; go.mod and go.sum of a module affect that whole module, and
#      go.work affects the whole workspace;
#   3. the reverse dependency closure is expanded from those packages, so a
#      change in pkg/protocol reaches the honeycomb packages that import it,
#      across module boundaries. The test imports of a package count as its
#      imports, so a change in a package only a _test.go file imports still
#      reaches the package whose tests need it. A changed _test.go file itself
#      stops at its own package, because no package imports a test file;
#   4. go test -count=1 runs on exactly that closure, with the build cache of
#      the machine, so a one line change usually costs a few seconds.
#
# The package graph is recomputed on every run (about a second with a warm build
# cache) rather than cached: a stale graph would silently skip a dependent.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

MODULE_ROOTS=(pkg/protocol hivework workbee honeycomb apps/desktop apps/mobile)
MODULE_PATTERNS=(
  ./pkg/protocol/...
  ./hivework/...
  ./workbee/...
  ./honeycomb/...
  ./apps/desktop/...
  ./apps/mobile/...
)

MODE="changed"
LIST_ONLY=0
INCLUDE_EXPENSIVE=0
TIMEOUT="${DEV_VERIFY_TIMEOUT:-10m}"
CHANGED_ARGS=()
TEST_FLAGS=(${DEV_VERIFY_GO_TEST_FLAGS:-})

usage() {
  sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --changed) MODE="changed"; shift ;;
    --all) MODE="all"; shift ;;
    --list) LIST_ONLY=1; shift ;;
    --include-expensive) INCLUDE_EXPENSIVE=1; shift ;;
    --timeout)
      [ "$#" -ge 2 ] || { printf 'dev-verify: --timeout needs a value\n' >&2; exit 2; }
      TIMEOUT="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    -*) printf 'dev-verify: unknown option %s\n' "$1" >&2; usage >&2; exit 2 ;;
    *) CHANGED_ARGS+=("$1"); shift ;;
  esac
done

START_SECONDS=$SECONDS
tmp="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-dev-verify.XXXXXX")"
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT

changed_list="$tmp/changed.txt"
: > "$changed_list"

if [ "$MODE" = "changed" ]; then
  if [ "${#CHANGED_ARGS[@]}" -gt 0 ]; then
    for path in "${CHANGED_ARGS[@]}"; do
      case "$path" in
        "$REPO_ROOT"/*) path="${path#"$REPO_ROOT"/}" ;;
      esac
      while :; do
        case "$path" in
          ./*) path="${path#./}" ;;
          *) break ;;
        esac
      done
      if [ -n "$path" ]; then
        printf '%s\n' "$path" >> "$changed_list"
      fi
    done
  else
    if git rev-parse --verify -q HEAD >/dev/null 2>&1; then
      git diff --name-only -z HEAD -- | tr '\0' '\n' >> "$changed_list"
    else
      git diff --cached --name-only -z -- | tr '\0' '\n' >> "$changed_list"
      git diff --name-only -z -- | tr '\0' '\n' >> "$changed_list"
    fi
    git ls-files --others --exclude-standard -z | tr '\0' '\n' >> "$changed_list"
  fi
  LC_ALL=C sort -u "$changed_list" > "$tmp/changed.uniq"
  mv "$tmp/changed.uniq" "$changed_list"
  if [ ! -s "$changed_list" ]; then
    printf 'dev-verify: no file is changed, nothing to verify in %ss\n' "$((SECONDS - START_SECONDS))" >&2
    exit 0
  fi
fi

graph="$tmp/graph.txt"
# The five fields are ImportPath, Dir, Imports, TestImports and XTestImports.
# A package's test imports are dependencies of that package too: when only the
# tests of A need B, a change in B still has to be verified against A.
if ! go list -e -f '{{.ImportPath}}|{{.Dir}}|{{join .Imports ","}}|{{join .TestImports ","}}|{{join .XTestImports ","}}' "${MODULE_PATTERNS[@]}" > "$graph" 2> "$tmp/graph.err"; then
  printf 'dev-verify: go list of the workspace packages failed:\n' >&2
  cat "$tmp/graph.err" >&2
  exit 1
fi
if [ ! -s "$graph" ]; then
  printf 'dev-verify: go list reported no package of the six modules\n' >&2
  cat "$tmp/graph.err" >&2
  exit 1
fi

selection="$tmp/selection.txt"
if [ "$MODE" = "all" ]; then
  awk -F'|' 'NF >= 1 && $1 != "" { print "PKG " $1 }' "$graph" > "$selection"
else
cat > "$tmp/select.awk" <<'AWK'
BEGIN {
	FS = "|"
	nm = split(modules, moduleList, " ")
	while ((getline line < changedFile) > 0) {
		if (line != "") {
			changed[++nchanged] = line
		}
	}
	close(changedFile)
}
{
	path = $1
	if (path == "") {
		next
	}
	if (!(path in dirOf)) {
		pkgs[++np] = path
		importCount[path] = 0
	}
	dirOf[path] = $2
	if ($2 != "") {
		dirToPkg[$2] = path
	}
	# Fields 3, 4 and 5 are the imports, the test imports and the external
	# test imports. An empty field yields no entry; a repeated dependency is
	# recorded once so the reverse edges stay short.
	for (field = 3; field <= 5; field++) {
		n = split($field, list, ",")
		for (i = 1; i <= n; i++) {
			if (list[i] == "") {
				continue
			}
			if ((path, list[i]) in imported) {
				continue
			}
			imported[path, list[i]] = 1
			importCount[path]++
			imports[path, importCount[path]] = list[i]
		}
	}
}
END {
	# Reverse edges: for every workspace package, who imports it.
	for (i = 1; i <= np; i++) {
		p = pkgs[i]
		for (j = 1; j <= importCount[p]; j++) {
			dep = imports[p, j]
			if (dep in dirOf) {
				reverse[dep] = reverse[dep] " " p
			}
		}
	}

	wholeProcess = 0
	for (i = 1; i <= nchanged; i++) {
		file = changed[i]
		if (file == "go.work" || file == "go.work.sum") {
			wholeProcess = 1
			continue
		}
		handled = 0
		for (m = 1; m <= nm; m++) {
			root = moduleList[m]
			if (file == root "/go.mod" || file == root "/go.sum") {
				moduleSeed[root] = 1
				handled = 1
				break
			}
		}
		if (handled) {
			continue
		}
		# The package whose directory is the longest prefix of the file.
		abs = repoRoot "/" file
		best = ""
		bestLen = 0
		for (i2 = 1; i2 <= np; i2++) {
			p = pkgs[i2]
			d = dirOf[p]
			if (d == "") {
				continue
			}
			if (index(abs, d "/") == 1 && length(d) > bestLen) {
				best = p
				bestLen = length(d)
			}
		}
		if (best != "") {
			seed[best] = 1
			# A changed _test.go file is imported by nobody, so its own package
			# is the only one it can affect.
			if (file ~ /_test[.]go$/) {
				testOnly[best] = 1
			} else {
				sourceSeed[best] = 1
			}
			continue
		}
		# A file that lives below no package directory, such as an asset beside
		# a package: its nearest ancestor directory that holds one wins.
		ancestor = abs
		while (sub("/[^/]*$", "", ancestor)) {
			if (ancestor in dirToPkg) {
				seed[dirToPkg[ancestor]] = 1
				handled = 1
				break
			}
			if (ancestor == repoRoot || index(ancestor, "/") == 0) {
				break
			}
		}
		if (handled) {
			continue
		}
		# A file of a module that no package of it covers, such as the go.mod of
		# the module: the whole module runs.
		for (m = 1; m <= nm; m++) {
			root = moduleList[m]
			if (index(file, root "/") == 1) {
				moduleSeed[root] = 1
				handled = 1
				break
			}
		}
		if (!handled) {
			print "FILE " file
		}
	}

	if (wholeProcess) {
		for (i = 1; i <= np; i++) {
			seed[pkgs[i]] = 1
		}
	}
	for (root in moduleSeed) {
		prefix = repoRoot "/" root "/"
		for (i = 1; i <= np; i++) {
			p = pkgs[i]
			if (index(dirOf[p], prefix) == 1) {
				seed[p] = 1
			}
		}
	}

	# Transitive reverse dependency closure: everyone who imports an affected
	# package is affected as well.
	for (p in seed) {
		seen[p] = 1
		queue[++tail] = p
	}
	head = 1
	while (head <= tail) {
		cur = queue[head++]
		if ((cur in testOnly) && !(cur in sourceSeed)) {
			# A test file change stops here: no package imports a test file.
			continue
		}
		n = split(reverse[cur], list, " ")
		for (i = 1; i <= n; i++) {
			dep = list[i]
			if (dep != "" && !(dep in seen)) {
				seen[dep] = 1
				queue[++tail] = dep
			}
		}
	}
	for (p in seen) {
		print "PKG " p
	}
}
AWK

  awk -v repoRoot="$REPO_ROOT" \
    -v modules="${MODULE_ROOTS[*]}" \
    -v changedFile="$changed_list" \
    -f "$tmp/select.awk" "$graph" > "$selection"
fi

LC_ALL=C sort "$selection" > "$tmp/selection.sorted"

affected=()
skipped=()
unmapped=()
while IFS= read -r line; do
  [ -n "$line" ] || continue
  kind="${line%% *}"
  value="${line#* }"
  case "$kind" in
    PKG)
      case "$value" in
        */cmd/*)
          if [ "$INCLUDE_EXPENSIVE" -eq 1 ]; then
            affected+=("$value")
          else
            skipped+=("$value")
          fi
          ;;
        *) affected+=("$value") ;;
      esac
      ;;
    FILE) unmapped+=("$value") ;;
  esac
done < "$tmp/selection.sorted"

changed_count=0
if [ "$MODE" = "changed" ]; then
  changed_count="$(grep -c . "$changed_list" || true)"
  printf 'dev-verify: %s changed file(s) affect %d package(s)' "$changed_count" "${#affected[@]}" >&2
  if [ "${#skipped[@]}" -gt 0 ]; then
    printf ' (%d expensive package(s) left to scripts/verify.sh)' "${#skipped[@]}" >&2
  fi
  printf '\n' >&2
else
  printf 'dev-verify: --all covers %d package(s)' "${#affected[@]}" >&2
  if [ "${#skipped[@]}" -gt 0 ]; then
    printf ' (%d expensive package(s) left to scripts/verify.sh)' "${#skipped[@]}" >&2
  fi
  printf '\n' >&2
fi

if [ "${#unmapped[@]}" -gt 0 ]; then
  printf 'dev-verify: %d changed file(s) belong to no workspace package:\n' "${#unmapped[@]}" >&2
  for path in "${unmapped[@]}"; do
    printf '  %s\n' "$path" >&2
  done
fi
if [ "${#skipped[@]}" -gt 0 ]; then
  printf 'dev-verify: %d affected package(s) carry the end-to-end suites and are skipped (add --include-expensive to run them):\n' "${#skipped[@]}" >&2
  for path in "${skipped[@]}"; do
    printf '  %s\n' "$path" >&2
  done
fi

if [ "$LIST_ONLY" -eq 1 ]; then
  for path in ${affected[@]+"${affected[@]}"}; do
    printf '%s\n' "$path"
  done
  exit 0
fi

if [ "${#affected[@]}" -eq 0 ]; then
  printf 'dev-verify: no Go package is affected, nothing to test in %ss\n' "$((SECONDS - START_SECONDS))" >&2
  exit 0
fi

printf 'dev-verify: go test -count=1 -timeout %s' "$TIMEOUT" >&2
for flag in ${TEST_FLAGS[@]+"${TEST_FLAGS[@]}"}; do
  printf ' %s' "$flag" >&2
done
printf ' %d package(s)\n' "${#affected[@]}" >&2
for path in ${affected[@]+"${affected[@]}"}; do
  printf '  %s\n' "$path" >&2
done

status=0
go test -count=1 -timeout "$TIMEOUT" ${TEST_FLAGS[@]+"${TEST_FLAGS[@]}"} ${affected[@]+"${affected[@]}"} || status=$?
printf 'dev-verify: finished in %ss\n' "$((SECONDS - START_SECONDS))" >&2
exit "$status"
