# AI Context: core-framework

Current state for an agent starting work today. Keep it short; history goes to CHANGELOG.md.

## State (2026-12-03)

- **kit v0.1.0 candidate.** All packages in the README table exist and pass `go test -race`.
- **Ready services:** gateway, auth (email + SMS one-time codes, refresh rotation with reuse detection,
  per-address lockout), notification (inbox, live WebSocket push, bus input).
- **Generator:** `corectl new service` produces a service with routes, Mongo store, events and a
  passing test, and wires it into compose and the gateway.
- **Repo plumbing:** gate (`make check`), stamps, `make commit`, hooks, CI (gate + stack smoke test),
  images to GHCR, tag-driven releases, dependabot.

## Known gaps

| Gap | Why | Next step |
|---|---|---|
| No OTLP trace exporter | modules were not available offline when the kit was written | add `kit/obs/otlp` as its own module |
| No protobuf codegen in corectl | needs protoc/buf | add `corectl new proto` with buf |
| Flutter core package | deferred by the owner | extract auth/api client/theme from saas-core and elmetr frontends |
| Distroless base image not pinned by digest | dependabot will propose digests | accept the first docker PR |
| Stack smoke test not run locally | Docker not available on the build machine | first CI run on GitHub |

## Next task

Port one existing service onto the framework to measure stability and code size (owner's plan).
Candidates: saas-core chat-service (WebSockets, Redis, Mongo, ~3.5k lines).

## Workflow

Branches, commits, the gate and reports: `AGENTS.md` and `docs/WORKFLOW.md`.
