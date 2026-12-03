# weft

> In weaving, the weft is the thread that runs across and binds the lengthwise threads into one
> cloth. This framework does that for services.

A small, personal framework for building Go microservices, extracted from
`saas-core` and `elmetr-academy` and cleaned up so that every project shares
one tested core instead of copies that drift apart.

It has three layers:

| Layer | What it is | How you use it |
|---|---|---|
| **kit** | A Go library of building blocks (JWT, rate limiting, event bus, gRPC, websockets, observability, ...) | `import` the packages you need |
| **services** | Ready services that run as they are (gateway, auth, notification) | Add them to your compose file and configure them with env vars |
| **weft CLI** | A generator for new services | `go run ./tools/weft new service <name>` |

## A service in a few lines

```go
func main() {
    service.Main("orders", func(s *service.Service) error {
        s.HandleFunc("GET /orders/{id}", getOrder)
        return s.Subscribe("users.deleted", onUserDeleted)
    }, service.RequireMongo(), service.RequireRedis())
}
```

From the environment, the kit wires: structured logs, request ids, panic
recovery, body limits, `/healthz` `/readyz` `/metrics`, trace propagation,
MongoDB, Redis, the event bus, mTLS on every listener and outbound call
outside dev, a gRPC server when you register one, and graceful shutdown.

A complete example with auth, persistence and events in both directions is in
[`examples/orders`](examples/orders/main.go).

## kit packages

| Package | Purpose | Origin |
|---|---|---|
| `service` | One-call service bootstrap (`service.Main`) | new |
| `config` | Typed env reading that reports every problem at once; secret strength rules | new + `secretcheck` |
| `auth/jwt` | HS256 tokens, sessions, tenant id, revocation (token / session / user), fail-closed | merged saas-core + elmetr |
| `auth` | Middleware: gateway-only, internal-only, end-user JWT with roles | extracted from services |
| `bus` | Events on Redis Streams: consumer groups, retries, dead letters, crash recovery; in-memory for dev | new |
| `svcclient` | Service-to-service HTTP: mTLS, internal token, request id + trace, retries, circuit breaker | new on `resilience` |
| `grpcx` | gRPC server/client: mTLS, token, tracing, metrics, panic recovery, health, retries | new |
| `ws` | WebSocket hub: rooms, per-user delivery, cross-instance fan-out, auto-disconnect on revocation | generalized from chat-service |
| `obs` | Prometheus metrics, OpenTelemetry propagation, liveness/readiness | new |
| `httpx` | Middleware, safe errors, request ids, security-event auditor | saas-core `handlerutil` |
| `ratelimit` | Redis sliding-window limiter and login lockouts, fail-closed | saas-core |
| `resilience` | Retries with jitter, circuit breakers, response caps | elmetr + saas-core option |
| `tlsx` | TLS loading and the transport policy (mTLS required outside dev) | `tlsutil` + new policy |
| `storage` | Encrypted local file storage | elmetr |
| `mongox`, `redisx` | Connections with timeouts and readiness checks | new |
| `logx`, `redact` | Structured logging with secret redaction | new + `redact` |
| `passwordpolicy`, `textguard`, `secrets`, `testutil` | Small shared rules | saas-core / elmetr |

## Ready services

| Service | Routes (behind the gateway, `/api/v1` prefix) | Notes |
|---|---|---|
| `services/gateway` | everything | `ROUTES`, CORS, per-IP rate limit, strips internal headers, blocks `/internal/`, streams SSE and WebSockets |
| `services/auth` | `/auth/otp/request`, `/auth/otp/verify`, `/auth/refresh`, `/auth/logout`, `/auth/me` | One-time codes by email (Resend) or SMS (webhook), chosen with `OTP_CHANNELS`; refresh-token rotation; `users.created` event |
| `services/notification` | `/notifications`, `/notifications/{id}/read`, `/notifications/read-all`, `/notifications/ws` | Stores and pushes live; other services send through `/internal/notifications` or the `notifications.send` topic |

Each service documents its endpoints and variables at the top of its `main.go`.

## Run the whole stack

```sh
cp deploy/.env.example deploy/.env
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up --build
```

In dev, sign-in codes are printed in the auth service log (`code_dev_only`).

```sh
curl -X POST localhost:8080/api/v1/auth/otp/request -d '{"channel":"email","destination":"me@example.com"}'
curl -X POST localhost:8080/api/v1/auth/otp/verify  -d '{"channel":"email","destination":"me@example.com","code":"123456"}'
curl localhost:8080/api/v1/auth/me -H "Authorization: Bearer <access_token>"
```

## A new service

```sh
go run ./tools/weft new service billing
```

This creates `services/billing` (routes, MongoDB store, events, a passing
test), adds it to `deploy/docker-compose.yml`, and routes `/billing/` through
the gateway.

## Environment

`APP_ENV=local` or `APP_ENV=test` is dev. **Anything else, including unset or a
typo, is production**, where plain HTTP, missing mTLS, weak secrets and
in-memory stores are refused at startup.

| Variable | Meaning |
|---|---|
| `PORT`, `GRPC_PORT` | Listen ports (8080, 9090) |
| `TLS_CERT_PATH`, `TLS_KEY_PATH`, `TLS_CA_PATH` | mTLS files |
| `MONGO_URI`, `MONGO_DATABASE` | MongoDB |
| `REDIS_URI` (+ `REDIS_SENTINEL_*`) | Redis |
| `INTERNAL_SERVICE_TOKEN` | Service-to-service secret |
| `GATEWAY_SECRET` | Secret the gateway adds to public traffic |
| `<SERVICE>_URL`, `<SERVICE>_GRPC` | Address of another service, used by `s.Client()` / `s.Dial()` |
| `LOG_LEVEL`, `SHUTDOWN_TIMEOUT`, `DRAIN_DELAY` | Operations |

Run any service with `-check-env` to validate its configuration and exit.

## Development

```sh
make setup     # git hooks
make check     # the full gate (what CI runs)
make commit FILES="..." MSG="feat(kit): ..."
```

## Documentation

| Doc | For |
|---|---|
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | layers, rules, communication |
| [docs/SECURITY.md](docs/SECURITY.md) | trust boundaries, tokens, fail-closed rules |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) | ports, probes, metrics, production checklist |
| [docs/WORKFLOW.md](docs/WORKFLOW.md) | branches, the gate, commits, releases |
| [docs/CI_CD_AND_HOOKS.md](docs/CI_CD_AND_HOOKS.md) | CI stages, workflows, hooks |
| [docs/adr/](docs/adr/) | decisions |
| [AGENTS.md](AGENTS.md) | rules for AI agents (also the fastest onboarding) |
