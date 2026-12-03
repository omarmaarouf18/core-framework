#!/usr/bin/env bash
#
# scripts/kit-version.sh <version> — make every driver module require kit at
# <version> before a release (owner; then make check and commit).
#
# Inside the repository the replace directives keep building against ../kit,
# so this changes nothing locally. Outside it, `go get` ignores replace
# directives: a driver tagged drivers/<name>/<version> must require the kit
# tagged kit/<version>, or it cannot be installed. scripts/release.sh refuses
# to release until this was done.
set -euo pipefail
v="${1:-}"
[[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "usage: make kit-version VERSION=vX.Y.Z"; exit 1; }
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
for mod in $(bash "$ROOT/scripts/modules.sh" | grep '^drivers/'); do
	(cd "$ROOT/$mod" && go mod edit -require="github.com/omarmaarouf18/weft/kit@$v")
	echo "$mod: requires kit $v"
done
