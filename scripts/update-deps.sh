#!/usr/bin/env bash
#
# scripts/update-deps.sh — upgrade every Go module of the workspace to the
# latest compatible dependency versions, then tidy. Needs network access.
#
# Pins that `go get -u` cannot find on its own are applied after it:
#   github.com/gorilla/websocket: the CSPRNG mask-key fix (GO-2026-6278) is
#   only in the d67f41855da4 pseudo-version; no tagged release has it yet.
#
# Afterwards: make check, then commit the go.mod/go.sum changes.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
export GOWORK=off
WEBSOCKET_FIX=github.com/gorilla/websocket@v1.5.4-0.20240701034025-d67f41855da4

for m in $(bash scripts/modules.sh); do
	echo "== $m"
	(
		cd "$m"
		go get -u -t ./...
		if grep -q 'github.com/gorilla/websocket' go.mod; then go get "$WEBSOCKET_FIX"; fi
		go mod tidy
	)
done
unset GOWORK
go work sync
bash scripts/check-versions.sh
git --no-pager diff --stat -- '*.mod' '*.sum' go.work
