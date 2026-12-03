# Security model

## Trust boundaries

```
internet ──TLS (Caddy or PUBLIC_TLS_*)──▶ gateway ──mTLS──▶ services ──mTLS──▶ services
                                            │                   │
                                     adds X-Gateway-Secret   X-Internal-Token on /internal/
                                     strips X-Internal-Token
```

| Boundary | Control | Where |
|---|---|---|
| Internet → gateway | TLS at the edge; per-IP rate limit; CORS allowlist; `/internal/` and encoded-slash paths refused; client `X-Forwarded-For` trusted only from `TRUSTED_PROXIES` | `services/gateway` |
| Gateway → service | mTLS outside dev; `X-Gateway-Secret` required on every non-internal route (`service.BehindGateway`) | `kit/service`, `kit/auth` |
| Service → service | mTLS outside dev; `X-Internal-Token` on `/internal/` routes, gRPC metadata `x-internal-token` | `kit/svcclient`, `kit/grpcx`, `kit/auth` |
| End user → data | JWT verified in each service (`auth.RequireUser`); ownership checked; other users' resources answer 404 | services |

## Production is the default

`APP_ENV=local` and `APP_ENV=test` are dev. Anything else, unset and typos included, is production,
where the kit refuses to start with: plain or server-only TLS between services, missing or weak
shared secrets (fewer than 32 bytes or placeholder values), a missing gateway secret or internal token
on a `BehindGateway` service, a `Required` driver without its settings, and log-only OTP senders. Every problem is reported at once and no secret value is printed.

## Fail closed

| Check | When its store is down |
|---|---|
| JWT revocation (token, session, user) | request rejected (one 500 ms retry for a blip) |
| Rate limits and lockouts | request rejected with 429 (also when no store is configured) |
| Readiness | `/readyz` fails, load balancer drains the instance |

## Tokens (services/auth)

- Access tokens: HS256, 15 minutes by default (5 min to 24 h allowed), algorithm pinned, issuer
  checked when configured. Carry `user_id`, `role`, optional `tenant_id`, `sid` (session), `amr`.
- Refresh tokens: 32 random bytes, stored only as a SHA-256 hash, rotated on every use. **Reuse of a
  consumed refresh token revokes the whole session** (theft detection).
- One-time codes: 6 digits, HMAC'd with a key derived from `JWT_SECRET`, 5 minutes, single use
  (atomic delete), burned after 5 wrong attempts. Wrong codes also feed a per-address lockout (5
  failures in 24 h lock 30 s, doubling to 5 min). Requests are limited per address (5 / 15 min) and per
  IP (30 / 15 min). The response never reveals whether an address has an account.
- Logout revokes the session; `/internal/users/{id}/revoke` signs a user out everywhere; role changes
  revoke existing tokens so the new role applies at once.
- Revocation markers live in the shared `kv.Store`; each session or user revocation is published on
  `account:events` (`pubsub`), and WebSocket hubs on every instance close the affected connections.

**Shared-secret note.** HS256 means every service holding `JWT_SECRET` could mint tokens. That is the
accepted trade-off for a small trusted fleet; moving to asymmetric signing (auth signs, services
verify) is recorded as a future option in ADR-0003.

## Transport

- `tlsx.ServerConfig` / `tlsx.ClientConfig` encode the policy: mutual TLS 1.2+ with a shared internal
  CA outside dev.
- The gateway is the only `PublicListener`: TLS with `PUBLIC_TLS_*` or plain behind a terminator.
  Its `/readyz` and `/metrics` are served only on the internal `ADMIN_PORT`.
- HTTP servers bound header time (5 s), request time (`HTTP_READ_TIMEOUT`, 60 s), header size (64 KiB),
  and bodies (1 MiB; 10 MiB under configured upload prefixes).

## Data handling

- Client errors carry a stable code and a request id only (`httpx.WriteSafeError`).
- Logs redact attributes whose key contains password, secret, token, authorization, cookie, otp or
  api key, and strip credentials from URIs.
- Security events (login success and failure, lockouts, revocations, refresh reuse) go through
  `httpx.Auditor` as structured log lines, optionally shipped to a sink.

## WebSockets

Origin allowlist (`WS_ORIGINS`), 64 KiB frames, ping/pong deadlines, a bounded send buffer (slow
clients are dropped), at most 10 connections per user per instance (oldest closed first).

## Supply chain

`go.sum` pins modules; `tools/versions.env` pins gate tools; Actions are pinned by SHA; images run as
non-root on distroless with a read-only root filesystem, no capabilities and `no-new-privileges` in
compose; release images carry build provenance attestations.
