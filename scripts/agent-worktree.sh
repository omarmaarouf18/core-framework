#!/usr/bin/env bash
#
# scripts/agent-worktree.sh — agent worktrees beside the repository.
#
#   new <TASK> <slug>   create ../core-framework-wt/<TASK> on agent/<TASK>-<slug> from dev
#   remove <TASK>       remove it (refuses when it has uncommitted changes)
#
# Pushing is disabled inside the worktree twice: remote.origin.pushurl points
# nowhere, and .githooks/pre-push refuses linked worktrees and agent/* branches.
set -euo pipefail
ROOT="$(git rev-parse --show-toplevel)"
WT_ROOT="$(dirname "$ROOT")/$(basename "$ROOT")-wt"

case "${1:-}" in
new)
	task="${2:?task id}" slug="${3:?slug}"
	[[ "$task" =~ ^[A-Z]+-[0-9]+$ ]] || { echo "task id must look like CF-12"; exit 1; }
	[[ "$slug" =~ ^[a-z0-9-]+$ ]] || { echo "slug: lowercase letters, digits and dashes"; exit 1; }
	dir="$WT_ROOT/$task"
	git worktree add -b "agent/$task-$slug" "$dir" dev
	git -C "$dir" config --worktree remote.origin.pushurl "no-push://agents-never-push" 2>/dev/null ||
		{ git config extensions.worktreeConfig true; git -C "$dir" config --worktree remote.origin.pushurl "no-push://agents-never-push"; }
	echo "worktree: $dir (branch agent/$task-$slug); write notes in docs/worklog/$task.md"
	;;
remove)
	task="${2:?task id}"
	git worktree remove "$WT_ROOT/$task"
	;;
*)
	echo "usage: scripts/agent-worktree.sh new <TASK> <slug> | remove <TASK>" >&2
	exit 2
	;;
esac
