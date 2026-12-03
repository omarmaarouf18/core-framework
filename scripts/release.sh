#!/usr/bin/env bash
#
# scripts/release.sh <version> — cut a release (owner only).
#
# Preconditions: on dev, clean tree, dev equals origin/dev, the tree has a
# passing make check stamp, and CHANGELOG.md has a "## <version>" section.
# Then: fast-forward main to dev, tag <version> (whole repository) and
# kit/<version> (Go module tag for the kit), push main and both tags. The
# release workflow builds the images and the GitHub release from the tag.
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
if git rev-parse -q --verify origin/main >/dev/null; then
	git merge-base --is-ancestor origin/main HEAD || { echo "BLOCKED: main is not an ancestor of dev (cannot fast-forward)"; exit 1; }
fi

git tag -a "$v" -m "core-framework $v"
git tag -a "kit/$v" -m "kit $v"
CORE_RELEASE=1 git push origin "HEAD:refs/heads/main" "refs/tags/$v" "refs/tags/kit/$v"
echo "RELEASED $v: main -> $(git rev-parse --short HEAD); go get github.com/omarmaarouf18/core-framework/kit@$v"
