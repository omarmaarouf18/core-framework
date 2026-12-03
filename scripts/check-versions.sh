#!/usr/bin/env bash
#
# scripts/check-versions.sh — Go version drift guard.
#
# GO_VERSION in tools/versions.env is canonical. Every one of these must agree:
#   go.work and each module's go.mod: `go <x.y>.0` and `toolchain go<GO_VERSION>`
#   .github/workflows/*.yml: every `go-version:` line
#   Dockerfile: `FROM golang:<GO_VERSION>`
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
# shellcheck source=../tools/versions.env
. tools/versions.env
want_lang="${GO_VERSION%.*}.0"
want_tc="go$GO_VERSION"
fail=0

for f in go.work $(bash scripts/modules.sh | sed 's#$#/go.mod#'); do
	lang=$(awk '/^go [0-9]/ {print $2; exit}' "$f")
	tc=$(awk '/^toolchain / {print $2; exit}' "$f")
	[ "$lang" = "$want_lang" ] || { echo "BLOCKED: $f declares go '$lang', want $want_lang"; fail=1; }
	[ "$tc" = "$want_tc" ] || { echo "BLOCKED: $f declares toolchain '${tc:-NONE}', want $want_tc"; fail=1; }
done

found=0
for wf in .github/workflows/*.yml; do
	[ -f "$wf" ] || continue
	for v in $(grep -oE "go-version:[[:space:]]*['\"]?[0-9][0-9.]*" "$wf" | grep -oE "[0-9][0-9.]*$" || true); do
		found=1
		[ "$v" = "$GO_VERSION" ] || { echo "BLOCKED: $wf uses go-version $v, want $GO_VERSION"; fail=1; }
	done
done
[ "$found" -eq 1 ] || { echo "BLOCKED: no go-version line in .github/workflows"; fail=1; }

for v in $(grep -oE "FROM golang:[0-9][0-9.]*" Dockerfile | grep -oE "[0-9][0-9.]*$"); do
	[ "$v" = "$GO_VERSION" ] || { echo "BLOCKED: Dockerfile uses golang:$v, want $GO_VERSION"; fail=1; }
done

[ "$fail" -eq 0 ] && echo "versions: OK (Go $GO_VERSION)"
exit "$fail"
