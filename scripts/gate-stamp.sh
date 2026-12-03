#!/usr/bin/env bash
#
# scripts/gate-stamp.sh — pass stamps of the local gate.
#
#   scripts/gate-stamp.sh tree           tree hash of the working tree (index
#                                        + tracked changes + untracked files)
#   scripts/gate-stamp.sh write <tree>   record that the gate passed on <tree>
#   scripts/gate-stamp.sh covers <tree>  exit 0 if <tree> has a stamp
#
# Stamps live in <git-common-dir>/gate-stamps/, shared by every worktree.
# Writes prune stamps older than 14 days.
set -euo pipefail

STAMP_DIR="$(git rev-parse --path-format=absolute --git-common-dir)/gate-stamps"

case "${1:-}" in
tree)
	real_index="$(git rev-parse --path-format=absolute --git-path index)"
	tmp="$(mktemp)"
	trap 'rm -f "$tmp"' EXIT
	if [ -f "$real_index" ]; then cp "$real_index" "$tmp"; else rm -f "$tmp"; fi
	(cd "$(git rev-parse --show-toplevel)" && GIT_INDEX_FILE="$tmp" git add -A -- . >/dev/null 2>&1)
	GIT_INDEX_FILE="$tmp" git write-tree
	;;
write)
	tree="${2:?usage: gate-stamp.sh write <tree>}"
	mkdir -p "$STAMP_DIR"
	printf 'head=%s\ndate=%s\n' "$(git rev-parse -q --verify HEAD || echo none)" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$STAMP_DIR/$tree"
	find "$STAMP_DIR" -maxdepth 1 -type f -mtime +14 -delete 2>/dev/null || true
	echo "gate stamp written for tree ${tree:0:12}"
	;;
covers)
	[ -f "$STAMP_DIR/${2:?usage: gate-stamp.sh covers <tree>}" ]
	;;
*)
	echo "usage: scripts/gate-stamp.sh tree | write <tree> | covers <tree>" >&2
	exit 2
	;;
esac
