#!/usr/bin/env bash
# Scans every module for known vulnerabilities that HoneyComb can reach.
#
# Usage: scripts/vulncheck.sh
#
# The scan covers each platform a release ships for, since a vulnerable call
# may exist behind only one build tag. It needs the network: the vulnerability
# database changes without the repository changing, so this is a separate step
# from scripts/verify.sh, which must answer the same way twice.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

GOVULNCHECK_VERSION="v1.11.0"

MODULES=(pkg/protocol hivework workbee honeycomb apps/desktop apps/mobile)
PLATFORMS=(darwin/arm64 linux/amd64 windows/amd64)

TOOL_DIR="$(mktemp -d "${TMPDIR:-/tmp}/honeycomb-vulncheck.XXXXXX")"
trap 'rm -rf -- "$TOOL_DIR"' EXIT

GOWORK=off GOBIN="$TOOL_DIR" go install "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION"

failed=0
for platform in "${PLATFORMS[@]}"; do
  for module in "${MODULES[@]}"; do
    printf '\n=== %s (%s)\n' "$module" "$platform"
    if ! (
      cd "$module"
      CGO_ENABLED=0 GOOS="${platform%/*}" GOARCH="${platform#*/}" "$TOOL_DIR/govulncheck" ./...
    ); then
      failed=1
    fi
  done
done

if [ "$failed" -ne 0 ]; then
  printf '\nscripts/vulncheck.sh: known vulnerabilities found, or a scan failed\n' >&2
  exit 1
fi
printf '\nscripts/vulncheck.sh: no reachable known vulnerabilities\n'
