#!/usr/bin/env bash
# Runs the pure-Go unit test suite for every module in the go.work workspace.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# The slowest packages (honeycombd, studio, worktree) run past the default
# 10 minute timeout on a slow runner, so the suite carries an explicit one.
CGO_ENABLED=0 go test -timeout 30m \
  ./pkg/protocol/... \
  ./hivework/... \
  ./workbee/... \
  ./honeycomb/... \
  ./apps/desktop/... \
  ./apps/mobile/...
