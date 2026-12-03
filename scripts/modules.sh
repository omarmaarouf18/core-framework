#!/usr/bin/env bash
# scripts/modules.sh — print the Go modules of the workspace (from go.work),
# one directory per line, without the leading "./".
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
sed -n '/^use (/,/^)/p' "$ROOT/go.work" | grep -E '^\s+\./' | sed -E 's#^\s+\./##'
