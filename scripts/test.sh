#!/usr/bin/env bash
# Runs the pure-Go unit test suite for every module in the go.work workspace.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

CGO_ENABLED=0 go test \
  ./pkg/protocol/... \
  ./hivework/... \
  ./workbee/... \
  ./honeycomb/... \
  ./apps/desktop/... \
  ./apps/mobile/...
