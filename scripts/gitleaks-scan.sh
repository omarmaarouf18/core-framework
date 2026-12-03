#!/usr/bin/env bash
#
# scripts/gitleaks-scan.sh — secret scan of a change (never all history).
#
#   GITLEAKS_BIN=<path> scripts/gitleaks-scan.sh range <from> <to>
#       commits <from>..<to>; an empty or all-zero <from> (new branch) scans
#       the commit <to> only.
#   GITLEAKS_BIN=<path> scripts/gitleaks-scan.sh worktree [<base>]
#       commits <base>..HEAD (when <base> exists), plus staged, unstaged and
#       untracked (not ignored) files.
#
# Always uses --redact and .gitleaks.toml. Only rule, file, line and commit
# are printed, never a secret value. Exit 0 = clean, 1 = BLOCKED.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
: "${GITLEAKS_BIN:?GITLEAKS_BIN must be set (scripts/install-tools.sh prints it)}"
CONFIG="$ROOT/.gitleaks.toml"
REPORT_DIR="$(mktemp -d)"
trap 'rm -rf "$REPORT_DIR"' EXIT
FOUND=0
N=0

run_gitleaks() { # run_gitleaks <label> <gitleaks args...>
	local label="$1" report rc=0
	shift
	N=$((N + 1))
	report="$REPORT_DIR/$N.json"
	"$GITLEAKS_BIN" "$@" --config "$CONFIG" --redact --no-banner --log-level error \
		--exit-code 1 --report-format json --report-path "$report" >/dev/null 2>"$REPORT_DIR/$N.err" || rc=$?
	[ "$rc" -eq 0 ] && return 0
	if [ -s "$report" ] && jq -e 'length > 0' "$report" >/dev/null 2>&1; then
		echo "BLOCKED: gitleaks found secrets in $label (values redacted):"
		jq -r '.[] | "  \(.RuleID)  \(.File):\(.StartLine)\(if .Commit != "" then "  commit \(.Commit[0:10])" else "" end)"' "$report"
	else
		echo "BLOCKED: gitleaks failed on $label (exit $rc):"
		sed 's/^/  /' "$REPORT_DIR/$N.err"
	fi
	FOUND=1
}

has_commit() { [ -n "$1" ] && [[ ! "$1" =~ ^0*$ ]] && git cat-file -e "$1^{commit}" 2>/dev/null; }

case "${1:-}" in
range)
	from="${2-}"
	to="${3:?usage: gitleaks-scan.sh range <from> <to>}"
	if has_commit "$from"; then
		if [ -n "$(git rev-list -1 "$from..$to")" ]; then
			run_gitleaks "$(git rev-parse --short "$from")..$(git rev-parse --short "$to")" git --log-opts="$from..$to" .
		fi
	else
		run_gitleaks "commit $(git rev-parse --short "$to")" git --log-opts="-1 $to" .
	fi
	;;
worktree)
	base="${2-}"
	if git rev-parse --verify -q HEAD >/dev/null; then
		if has_commit "$base"; then
			mb="$(git merge-base HEAD "$base")"
			[ -n "$(git rev-list -1 "$mb..HEAD")" ] && run_gitleaks "commits since $(git rev-parse --short "$mb")" git --log-opts="$mb..HEAD" .
		fi
		git diff --cached --quiet || run_gitleaks "staged changes" git --pre-commit --staged .
		git diff --quiet || run_gitleaks "unstaged changes" git --pre-commit .
	else
		# No commit yet: everything is new.
		run_gitleaks "working tree" dir .
	fi
	while IFS= read -r -d '' f; do
		[ -f "$f" ] && run_gitleaks "untracked file $f" dir "$f"
	done < <(git ls-files -z --others --exclude-standard)
	;;
*)
	echo "usage: scripts/gitleaks-scan.sh range <from> <to> | worktree [<base>]" >&2
	exit 2
	;;
esac
[ "$FOUND" -eq 0 ] && echo "gitleaks: no secrets found"
exit "$FOUND"
