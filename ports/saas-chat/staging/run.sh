#!/usr/bin/env bash
# Runs saas-core's staging stack and its full e2e suite twice: once with the
# original chat-service (baseline) and once with the weft port swapped in,
# then prints which tests changed result. Run it on a machine with Docker.
#
#   bash ports/saas-chat/staging/run.sh            # baseline + weft, compare
#   bash ports/saas-chat/staging/run.sh weft       # weft only
#   bash ports/saas-chat/staging/run.sh baseline   # original only
#   E2E_RUN='Chat|Ticket|CUJ_F' bash .../run.sh   # a subset (go test -run)
#   KEEP_UP=1 bash .../run.sh weft                 # leave the stack running
#
# Env: SAAS_CORE (default ~/Projects/saas-core/core), OUT (default ./staging-results).
set -euo pipefail

MODE="${1:-both}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WEFT_DIR="$(cd "$HERE/../../.." && pwd)"
SAAS_CORE="${SAAS_CORE:-$HOME/Projects/saas-core/core}"
STAGING_DIR="$SAAS_CORE/infrastructure/staging"
BASE="$STAGING_DIR/docker-compose.staging.yml"
OVERLAY="$HERE/docker-compose.weft.yml"
ENV_FILE="$STAGING_DIR/.env.staging"
OUT="${OUT:-$PWD/staging-results}"
E2E_RUN="${E2E_RUN:-.}"
export WEFT_DIR

die() { echo "run.sh: $*" >&2; exit 1; }
command -v docker >/dev/null || die "docker is required"
command -v go >/dev/null || die "go is required (for the e2e suite)"
[ -f "$BASE" ] || die "saas-core staging compose not found at $BASE (set SAAS_CORE)"
docker compose version --short | awk -F. '{ if ($1 < 2 || ($1 == 2 && $2 < 24)) exit 1 }' \
  || die "Docker Compose >= 2.24.4 is required for !override"
mkdir -p "$OUT"

# The env file and certificates come from saas-core's own script, so the
# secrets are generated exactly the way its CI does it.
bash "$SAAS_CORE/scripts/staging_up.sh" --env-only
if [ ! -f "$SAAS_CORE/infrastructure/certs/ca.crt" ]; then
  bash "$SAAS_CORE/infrastructure/certs/generate-certs.sh"
fi
chmod 644 "$SAAS_CORE"/infrastructure/certs/*.key "$SAAS_CORE"/infrastructure/certs/*.crt 2>/dev/null || true

compose() { # compose <mode> args...
  local m="$1"; shift
  if [ "$m" = weft ]; then
    docker compose -f "$BASE" -f "$OVERLAY" --env-file "$ENV_FILE" "$@"
  else
    docker compose -f "$BASE" --env-file "$ENV_FILE" "$@"
  fi
}

wait_http() { # wait_http <url> <name>
  for _ in $(seq 1 60); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "$1" || true)" = 200 ] && return 0
    sleep 2
  done
  echo "run.sh: $2 did not become ready at $1" >&2
  return 1
}

run_mode() { # run_mode baseline|weft
  local m="$1"
  echo "=== [$m] starting the stack"
  compose "$m" down -v --remove-orphans >/dev/null 2>&1 || true
  compose "$m" config --quiet
  compose "$m" up -d --build

  set -a; # shellcheck disable=SC1090
  source "$ENV_FILE"; set +a
  local http="${STAGING_CADDY_HTTP_PORT:-8088}" console="${STAGING_CADDY_CONSOLE_PORT:-8091}"
  if ! wait_http "http://localhost:$http/health" gateway || ! wait_http "http://localhost:$console/healthz" console; then
    compose "$m" ps; compose "$m" logs --tail 80 chat-service api-gateway || true
    return 1
  fi
  echo "=== [$m] chat-service image: $(compose "$m" images chat-service --format '{{.Repository}}:{{.Tag}}' 2>/dev/null | head -1)"

  export STAGING_GATEWAY_URL="http://localhost:$http" STAGING_CONSOLE_URL="http://localhost:$console"
  export STAGING_MONGO_URI="mongodb://${MONGO_INITDB_ROOT_USERNAME:-staging_root}:${MONGO_INITDB_ROOT_PASSWORD}@localhost:${STAGING_MONGO_PORT:-27018}/?authSource=admin"
  export STAGING_REDIS_URI="redis://:${REDIS_PASSWORD}@localhost:${STAGING_REDIS_PORT:-6381}/0"
  export STAGING_CERTS_DIR="$SAAS_CORE/infrastructure/certs"

  echo "=== [$m] e2e suite (-run '$E2E_RUN')"
  ( cd "$SAAS_CORE/tests/e2e" && go test -count=1 -p 1 -timeout 30m -json -run "$E2E_RUN" ./... ) \
    > "$OUT/$m.json" 2>"$OUT/$m.stderr" || true
  compose "$m" logs --no-color chat-service > "$OUT/$m.chat.log" 2>&1 || true

  # One line per top-level and sub test: "<Action> <Test>".
  python3 - "$OUT/$m.json" > "$OUT/$m.results" <<'PY'
import json, sys
seen = {}
for line in open(sys.argv[1]):
    try: e = json.loads(line)
    except ValueError: continue
    if e.get("Test") and e.get("Action") in ("pass", "fail", "skip"):
        seen[e["Test"]] = e["Action"]
for t in sorted(seen): print(seen[t], t)
PY
  echo "=== [$m] pass $(grep -c '^pass' "$OUT/$m.results" || true)  fail $(grep -c '^fail' "$OUT/$m.results" || true)  skip $(grep -c '^skip' "$OUT/$m.results" || true)"
  grep '^fail' "$OUT/$m.results" | sed 's/^/    /' || true

  if [ "${KEEP_UP:-0}" != 1 ] || [ "$MODE" = both ] && [ "$m" = baseline ]; then
    compose "$m" down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}

case "$MODE" in
  baseline|weft) run_mode "$MODE" ;;
  both) run_mode baseline; run_mode weft ;;
  *) die "mode must be baseline, weft or both" ;;
esac

if [ "$MODE" = both ]; then
  echo "=== tests whose result differs (baseline -> weft)"
  join -j 2 -a1 -a2 -e missing -o 0,1.1,2.1 \
    <(awk '{print $1, $2}' "$OUT/baseline.results" | sort -k2) \
    <(awk '{print $1, $2}' "$OUT/weft.results" | sort -k2) \
    | awk '$2 != $3 { printf "    %-70s %s -> %s\n", $1, $2, $3; n++ } END { if (!n) print "    none: same results with both chat services" }'
fi
echo "results and chat-service logs: $OUT"
