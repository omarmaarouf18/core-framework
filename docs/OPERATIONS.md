# Operations

## Ports

| Port | What |
|---|---|
| `PORT` (8080) | HTTP API, plus `/healthz`; `/readyz` and `/metrics` too, except on the gateway |
| `GRPC_PORT` (9090) | gRPC, only when the service registers gRPC services |
| `ADMIN_PORT` (9100) | gateway only: `/healthz`, `/readyz`, `/metrics` (keep internal) |

## Probes

- Liveness: `GET /healthz` (or `/app -healthcheck` inside the container).
- Readiness: `GET /readyz` checks MongoDB and Redis with a 2 s bound each. During shutdown it fails
  first, then `DRAIN_DELAY` (5 s) passes, then listeners stop and in-flight requests finish within
  `SHUTDOWN_TIMEOUT` (20 s).

## Metrics (Prometheus text format)

| Metric | Labels |
|---|---|
| `http_requests_total` | service, route (ServeMux pattern), method, code (2xx...) |
| `http_request_duration_seconds` | service, route, method |
| `http_requests_in_flight` | service |
| `grpc_server_handled_total` | service, method, code |
| `grpc_server_handling_seconds` | service, method |

## Logs

JSON on stdout in production (text in dev), one line per event, tagged with `service`; request ids in
`X-Request-ID` link a request across services. Security events have `msg=security_event`.

## Production checklist

- [ ] `APP_ENV=production` (or anything but local/test)
- [ ] Internal CA, and per-service cert + key: `TLS_CERT_PATH`, `TLS_KEY_PATH`, `TLS_CA_PATH`
- [ ] Secrets of at least 32 random bytes: `JWT_SECRET`, `GATEWAY_SECRET`, `INTERNAL_SERVICE_TOKEN`
- [ ] MongoDB and Redis with authentication, not exposed outside the internal network
- [ ] Gateway behind a TLS terminator (set `TRUSTED_PROXIES`) or with `PUBLIC_TLS_*`; `ADMIN_PORT` internal
- [ ] auth: `EMAIL_PROVIDER=resend` (+ key, from) and/or `SMS_PROVIDER=webhook` (+ https URL)
- [ ] `CORS_ORIGINS` and `WS_ORIGINS` set to the real app origins
- [ ] Run every service once with `-check-env`
