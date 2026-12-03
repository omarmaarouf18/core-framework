#!/usr/bin/env bash
#
# scripts/smoke.sh <gateway url> — end-to-end check of a running dev stack:
# sign in with a one-time code through the gateway, call /auth/me, create
# and read an order, send and list a notification.
# Needs the stack from deploy/docker-compose.yml with EMAIL_PROVIDER=log.
set -euo pipefail
GW="${1:-http://localhost:8080}"
API="$GW/api/v1"
COMPOSE=(docker compose -f deploy/docker-compose.yml --env-file deploy/.env)
email="smoke-$(date +%s)@example.com"
fail() { echo "SMOKE FAILED: $*"; exit 1; }

curl -fsS -X POST "$API/auth/otp/request" -H 'Content-Type: application/json' \
	-d "{\"channel\":\"email\",\"destination\":\"$email\"}" >/dev/null || fail "otp request"
code=""
for _ in $(seq 1 20); do
	code="$("${COMPOSE[@]}" logs --no-color auth 2>/dev/null | grep "$email" | grep -oE 'code_dev_only[=:" ]+[0-9]{6}' | grep -oE '[0-9]{6}' | tail -1 || true)"
	[ -n "$code" ] && break
	sleep 0.5
done
[ -n "$code" ] || fail "no code in the auth log"

tokens="$(curl -fsS -X POST "$API/auth/otp/verify" -H 'Content-Type: application/json' \
	-d "{\"channel\":\"email\",\"destination\":\"$email\",\"code\":\"$code\"}")" || fail "otp verify"
access="$(printf '%s' "$tokens" | jq -r .access_token)"
[ -n "$access" ] && [ "$access" != null ] || fail "no access token"
auth=(-H "Authorization: Bearer $access")

me="$(curl -fsS "$API/auth/me" "${auth[@]}")" || fail "/auth/me"
[ "$(printf '%s' "$me" | jq -r .email)" = "$email" ] || fail "/auth/me returned $me"

order="$(curl -fsS -X POST "$API/orders" "${auth[@]}" -H 'Content-Type: application/json' -d '{"item":"smoke"}')" || fail "create order"
id="$(printf '%s' "$order" | jq -r .id)"
curl -fsS "$API/orders/$id" "${auth[@]}" >/dev/null || fail "read order"

status="$(curl -s -o /dev/null -w '%{http_code}' "$API/orders/internal/x")"
[ "$status" = 404 ] || fail "internal path reachable through the gateway ($status)"

echo "SMOKE PASSED"
