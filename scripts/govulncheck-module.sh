#!/usr/bin/env bash
#
# scripts/govulncheck-module.sh — govulncheck for one module.
#
#   GOVULNCHECK_BIN=<path> scripts/govulncheck-module.sh <module dir>
#
# Only findings reachable from this repository's code count (the call trace
# contains a github.com/omarmaarouf18/core-framework/ package). Any such
# finding blocks, standard library included: bump GO_VERSION to the patched
# release. Tool errors (vuln DB unreachable, load failures) also block.
set -uo pipefail

mod="${1:?usage: GOVULNCHECK_BIN=<path> scripts/govulncheck-module.sh <module dir>}"
: "${GOVULNCHECK_BIN:?GOVULNCHECK_BIN must be set}"
PREFIX="github.com/omarmaarouf18/core-framework/"
err="$(mktemp)"
trap 'rm -f "$err"' EXIT

rc=0
out=$(cd "$mod" && "$GOVULNCHECK_BIN" -format json ./... 2>"$err") || rc=$?
# The vulnerability database is online (vuln.go.dev). Offline, locally, that
# one failure is a warning; CI (CI=true) always has the network and blocks.
if [ "$rc" -ne 0 ] && [ "${CI:-}" != "true" ] && grep -q 'fetching vulnerabilities' "$err"; then
	echo "WARNING $mod: vulnerability database unreachable (offline); CI checks it"
	exit 0
fi
if { [ "$rc" -ne 0 ] && [ "$rc" -ne 3 ]; } ||
	! printf '%s\n' "$out" | jq -e -s 'any(.[]; type == "object" and .config != null)' >/dev/null 2>&1; then
	echo "BLOCKED: govulncheck failed on $mod (exit $rc):"
	sed 's/^/  /' "$err"
	exit 1
fi
found=$(printf '%s\n' "$out" | jq -r --arg p "$PREFIX" \
	'select(.finding != null and (.finding.trace | any(.package != null and (.package | startswith($p))))) | .finding.osv' | sort -u)
if [ -n "$found" ]; then
	echo "BLOCKED: reachable vulnerabilities in $mod:"
	printf '  %s\n' $found
	echo "  details: (cd $mod && govulncheck ./...)"
	exit 1
fi
echo "govulncheck $mod: OK"
