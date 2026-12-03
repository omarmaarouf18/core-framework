# Configuration

Everything is read from the environment. A service reports every problem at start-up in one message,
never printing a secret; run it with `-check-env` to validate and exit.

`APP_ENV=local` or `APP_ENV=test` is **dev**. Any other value, including unset or a typo, is
**production**, where plain HTTP between services, missing mTLS, weak secrets and missing `Required`
drivers stop the service.

## Every service

| Variable | Default | Meaning |
|---|---|---|
| `APP_ENV` | production | `local` \| `test` \| anything else = production |
| `PORT` | `8080` | HTTP listener |
| `GRPC_PORT` | `9090` | gRPC listener, opened only when gRPC services are registered |
| `ADMIN_PORT` | `9100` | Probes and metrics of an internet-facing service (`PublicListener`); keep internal |
| `HTTP_READ_TIMEOUT` | `60s` | Bound on reading one request, body included |
| `TLS_CERT_PATH`, `TLS_KEY_PATH`, `TLS_CA_PATH` | | Mutual TLS files; required outside dev |
| `PUBLIC_TLS_CERT_PATH`, `PUBLIC_TLS_KEY_PATH` | | TLS of a `PublicListener` (else plain, behind a terminator) |
| `INTERNAL_SERVICE_TOKEN` | | Shared secret for service-to-service calls (`X-Internal-Token`) |
| `GATEWAY_SECRET` | | Secret the gateway adds to public traffic; required by `BehindGateway` services outside dev |
| `<SERVICE>_URL` | | Base URL of another service, read by `s.Client("<service>")` (`user-service` → `USER_SERVICE_URL`) |
| `<SERVICE>_GRPC` | | Address of another service, read by `s.Dial("<service>")` |
| `LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error` |
| `SHUTDOWN_TIMEOUT` | `20s` | Graceful shutdown bound |
| `DRAIN_DELAY` | `5s` (`0` in dev) | Wait after readiness fails before listeners close |

Secrets (`*_SECRET`, `*_TOKEN`, keys) must be at least 32 bytes and not a placeholder outside dev.
Service-specific settings are read in `setup` through `s.Env`, with the same rules.

## Drivers

Each driver reads its own variables; they apply only to services that use the driver.

| Driver | Variable | Default | Meaning |
|---|---|---|---|
| redis | `REDIS_URI` | | `redis://[:password@]host:port/db` |
| redis | `REDIS_SENTINEL_ADDRS` | | Comma-separated Sentinel addresses (failover mode) |
| redis | `REDIS_SENTINEL_MASTER_NAME` | `mymaster` | Sentinel master |
| redis | `REDIS_PASSWORD`, `REDIS_SENTINEL_PASSWORD` | URI password | Sentinel credentials |
| mongo | `MONGO_URI` | | Connection string |
| mongo | `MONGO_DATABASE` | service name, `-` → `_` | Database |

## Ready services

### gateway

| Variable | Default | Meaning |
|---|---|---|
| `ROUTES` | required | `"/auth/=http://auth:8080,/orders/=http://orders:8080"`; the longest prefix wins |
| `API_PREFIX` | | Public prefix removed before routing (for example `/api/v1`) |
| `CORS_ORIGINS` | | Allowed browser origins |
| `RATE_LIMIT_PER_MIN` | `300` | Requests per IP per minute (`0` disables) |
| `TRUSTED_PROXIES` | | Proxies whose `X-Forwarded-For` is believed |

### auth

| Variable | Default | Meaning |
|---|---|---|
| `JWT_SECRET` | required | Signs tokens; shared with every service that verifies them |
| `ACCESS_TTL` | `15m` | Access-token lifetime (5 min to 24 h) |
| `REFRESH_TTL` | `720h` | Refresh-token lifetime |
| `OTP_CHANNELS` | `email,phone` | Sign-in channels |
| `OTP_TTL` | `5m` | Code lifetime |
| `OTP_MAX_ATTEMPTS` | `5` | Wrong codes before a code is burned |
| `DEFAULT_ROLE` | `user` | Role of new users |
| `EMAIL_PROVIDER` | `log` | `log` (dev only) \| `resend` with `RESEND_API_KEY`, `EMAIL_FROM` |
| `SMS_PROVIDER` | `log` | `log` (dev only) \| `webhook` with `SMS_WEBHOOK_URL` (https), `SMS_WEBHOOK_TOKEN` |

### notification

| Variable | Default | Meaning |
|---|---|---|
| `JWT_SECRET` | required | Verifies user tokens |
| `WS_ORIGINS` | | Browser origins allowed to open the WebSocket |

The ready services use the redis driver (all of them; the gateway only for rate limits) and the mongo
driver (auth, notification), both `Required` outside dev.
