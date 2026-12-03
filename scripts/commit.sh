#!/usr/bin/env bash
#
# scripts/commit.sh — `make commit FILES="<paths>" MSG="<message>"` (or MSG_FILE=<path>).
#
# - FILES is required: nothing is swept in with `git add -A`, so untracked
#   files (.env and friends) never land in a commit by accident.
# - Only FILES are committed; other staged paths stay staged.
# - Refuses unless a passing `make check` stamped the exact tree being
#   committed plus the untracked files left out of it (they were present
#   during the check). Nothing is staged when it refuses.
set -euo pipefail

die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
USAGE='make commit FILES="<paths>" MSG="<message>"  (or MSG_FILE=<path>)'

[ -n "${FILES:-}" ] || die "FILES is required: $USAGE"
if [ -n "${MSG:-}" ] && [ -n "${MSG_FILE:-}" ]; then die "pass MSG or MSG_FILE, not both"; fi
[ -n "${MSG:-}${MSG_FILE:-}" ] || die "MSG or MSG_FILE is required: $USAGE"
[ -z "${MSG_FILE:-}" ] || [ -r "$MSG_FILE" ] || die "MSG_FILE '$MSG_FILE' is not readable"

read -r -a paths <<<"$FILES"
has_head=0
git rev-parse --verify -q HEAD >/dev/null && has_head=1

to_add=()
for p in "${paths[@]}"; do
	if [ -e "$p" ] || [ -L "$p" ] || [ -n "$(git ls-files --cached -- "$p")" ]; then
		to_add+=("$p")
	elif [ "$has_head" -eq 1 ] && git cat-file -e "HEAD:$p" 2>/dev/null; then
		: # already-staged deletion
	else
		die "path '$p' does not exist on disk, in the index or in HEAD"
	fi
done

# Build the commit's tree in scratch indexes before touching the real one.
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
real_index="$(git rev-parse --path-format=absolute --git-path index)"
[ -f "$real_index" ] && cp "$real_index" "$work/index"
[ "${#to_add[@]}" -eq 0 ] || GIT_INDEX_FILE="$work/index" git add -- "${to_add[@]}"
if [ "$has_head" -eq 1 ]; then
	GIT_INDEX_FILE="$work/commit" git read-tree HEAD
else
	GIT_INDEX_FILE="$work/commit" git read-tree --empty
fi
GIT_INDEX_FILE="$work/commit" git rm -r -q --cached --ignore-unmatch -- "${paths[@]}"
GIT_INDEX_FILE="$work/index" git ls-files --stage -- "${paths[@]}" | GIT_INDEX_FILE="$work/commit" git update-index --index-info
commit_tree="$(GIT_INDEX_FILE="$work/commit" git write-tree)"
cp "$work/commit" "$work/view"
(cd "$(git rev-parse --show-toplevel)" && GIT_INDEX_FILE="$work/index" git ls-files -z --others --exclude-standard |
	GIT_INDEX_FILE="$work/view" xargs -0 -r git add --)
view_tree="$(GIT_INDEX_FILE="$work/view" git write-tree)"

if ! bash scripts/gate-stamp.sh covers "$view_tree" && ! bash scripts/gate-stamp.sh covers "$commit_tree"; then
	echo "ERROR: no passing gate stamp for this tree: run make check first" >&2
	others="$(comm -23 <({ git diff --name-only; git diff --name-only --cached; } | sort -u) <(printf '%s\n' "${paths[@]}" | sort -u))"
	if [ -n "$others" ]; then
		echo "  tracked changes NOT in FILES were part of the check; commit them too or stash them and re-run make check:" >&2
		printf '    %s\n' $others >&2
	fi
	exit 1
fi
# The pre-commit hook inspects the committed tree itself.
[ "$commit_tree" = "$view_tree" ] || bash scripts/gate-stamp.sh write "$commit_tree" >/dev/null

[ "${#to_add[@]}" -eq 0 ] || git add -- "${to_add[@]}"
if [ -n "${MSG:-}" ]; then
	git commit -m "$MSG" -- "${paths[@]}"
else
	git commit -F "$MSG_FILE" -- "${paths[@]}"
fi
