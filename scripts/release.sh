#!/usr/bin/env bash
#
# scripts/release.sh <version> — cut a release (owner only).
#
# Preconditions: on dev, clean tree, dev equals origin/dev, the tree has a
# passing make check stamp, and CHANGELOG.md has a "## <version>" section.
# Every driver module must require kit at <version> (make kit-version).
# Then: fast-forward main to dev, tag <version> (whole repository) plus one
# Go module tag per library module (kit/<version>, drivers/<name>/<version>),
# push main and the tags. The release workflow builds the images and the
# GitHub release from the tag.
set -euo pipefail

v="${1:-}"
[[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "usage: make release VERSION=vX.Y.Z"; exit 1; }
[ "$(git rev-parse --abbrev-ref HEAD)" = "dev" ] || { echo "BLOCKED: release from dev"; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "BLOCKED: working tree is not clean"; exit 1; }
git fetch -q origin
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/dev)" ] || { echo "BLOCKED: dev differs from origin/dev (make push first)"; exit 1; }
bash scripts/gate-stamp.sh covers "$(git rev-parse HEAD^{tree})" || { echo "BLOCKED: run make check on this commit first"; exit 1; }
grep -q "^## $v\b" CHANGELOG.md || { echo "BLOCKED: CHANGELOG.md has no '## $v' section"; exit 1; }
git rev-parse -q --verify "refs/tags/$v" >/dev/null && { echo "BLOCKED: tag $v exists"; exit 1; }
libs=(kit)
for mod in $(bash scripts/modules.sh | grep '^drivers/'); do
	req="$(sed -n 's#^[[:space:]]*github.com/omarmaarouf18/weft/kit \(v[^ ]*\).*#\1#p' "$mod/go.mod" | head -1)"
	[ "$req" = "$v" ] || { echo "BLOCKED: $mod requires kit ${req:-?}, not $v (make kit-version VERSION=$v, make check, commit)"; exit 1; }
	libs+=("$mod")
done
if git rev-parse -q --verify origin/main >/dev/null; then
	git merge-base --is-ancestor origin/main HEAD || { echo "BLOCKED: main is not an ancestor of dev (cannot fast-forward)"; exit 1; }
fi

git tag -a "$v" -m "weft $v"
refs=("refs/tags/$v")
for lib in "${libs[@]}"; do
	git tag -a "$lib/$v" -m "$lib $v"
	refs+=("refs/tags/$lib/$v")
done
CORE_RELEASE=1 git push origin "HEAD:refs/heads/main" "${refs[@]}"
echo "RELEASED $v: main -> $(git rev-parse --short HEAD)"
for lib in "${libs[@]}"; do echo "  go get github.com/omarmaarouf18/weft/$lib@$v"; done
