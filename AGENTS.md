# AGENTS.md — rules for AI coding agents

> **Canonical** instruction file for every AI model working in this repo (Claude, Gemini, Codex, Cursor...).
> `CLAUDE.md` and `GEMINI.md` only point here. Edit this file, never those. Any new agent file
> (`CODEX.md`, `.cursorrules`, ...) must be a short pointer to this file, never a copy.
> Humans: this is also the fastest onboarding read.

## 1. What this project is

**core-framework** is Omar's personal Go framework for microservices, extracted from `saas-core` and
`elmetr-academy` so that every project shares one tested core instead of copies that drift apart.

- `kit/` — the library (one Go module): service bootstrap, config, JWT, auth middleware, event bus,
  service client, gRPC, WebSockets, observability, rate limiting, resilience, TLS policy, storage.
- `services/` — ready services run as they are: `gateway`, `auth`, `notification` (one Go module).
- `examples/orders` — a complete example service.
- `tools/corectl` — the generator (`make new-service NAME=x`).
- Owner: Omar. Repository `omarmaarouf18/core-framework`.

## 2. Read before you code

| Doc | When |
|---|---|
| `AI_CONTEXT.md` | **First, every session.** Current state and next task |
| `docs/ARCHITECTURE.md` | Any change that crosses a package or a service |
| `docs/SECURITY.md` | Any change to auth, TLS, the gateway, secrets, or error handling |
| `docs/WORKFLOW.md` | Branches, commits, the gate, reports |
| `docs/CI_CD_AND_HOOKS.md` | Changing scripts, hooks, workflows or tool versions |
| `docs/adr/` | Before proposing a design change: check whether it is already decided |

If a doc and the code disagree, **stop and ask** rather than guessing which one is right.

## 3. Golden rules (non-negotiable)

### 3.1 Security
1. **Production is the default.** Only `APP_ENV=local|test` relaxes anything. Never add a relaxation
   that is not gated on `config.Env.Dev()`.
2. **Fail closed.** If Redis or another check cannot run, deny the request (token revocation, rate
   limits, lockouts). Never "skip the check when the store is down".
3. **mTLS between services outside dev** on every listener and outbound call (`tlsx.ServerConfig`,
   `tlsx.ClientConfig`). Only the gateway's public listener is exempt (`service.PublicListener`).
4. **Two trust headers, never mixed:** `X-Gateway-Secret` (added by the gateway) and
   `X-Internal-Token` (service to service, stripped by the gateway). `/internal/` routes are never
   reachable through the gateway.
5. **Errors to clients are sanitized** with `httpx.WriteSafeError`. No backend error text, stack, query
   or secret reaches a response or a log line unredacted.
6. **Secrets never appear** in errors, logs, tests' fixtures that look real, or commits. Test secrets are
   obviously fake (`0123456789abcdef...`).

### 3.2 Code
7. Library code in `kit/` is instance-based: no package-level mutable state, no `init()` side effects,
   no reading `os.Getenv` outside `config` and `service`.
8. Every exported identifier has a doc comment that says **why** and gives units, defaults and failure
   behaviour.
9. New dependencies need a sentence of justification in the commit message; prefer the standard library.
10. Every behaviour change has a test. Bugs get a regression test that fails before the fix.
11. Bus handlers are idempotent; HTTP handlers check ownership and answer 404 (not 403) for other
    users' resources.
12. `services/*` and `examples/*` use the kit; they never copy kit code.

### 3.3 Compatibility
13. `kit` is versioned (`kit/vX.Y.Z`). Breaking an exported API needs a minor bump before v1 and a
    CHANGELOG entry under "Breaking".

## 4. Repo map

```
kit/            library module (see README package table)
services/       gateway, auth, notification (one module, package main each)
examples/       orders: complete reference service
tools/corectl/  generator + templates
deploy/         docker-compose for the local stack, .env.example
scripts/        gate, stamps, commit, release, tool install, smoke test
tools/versions.env   pinned Go and gate tool versions
.githooks/      pre-commit (stamp), pre-push (branch rules + gate)
.github/        CI, images, release, dependabot
docs/           ARCHITECTURE, SECURITY, WORKFLOW, CI_CD_AND_HOOKS, OPERATIONS, adr/, worklog/
```

## 5. Build, run, gate

- Toolchain: Go per `tools/versions.env` (`GO_VERSION`).
- Iterate: `go test ./kit/<pkg>/...` on what you touched.
- **The gate, before every commit:** `make check` (versions, gofmt, tidy, build, vet, race tests,
  generator smoke, gosec, govulncheck, gitleaks, actionlint, compose). It stamps the exact tree.
- **Commit only with** `make commit FILES="..." MSG="..."`. Raw `git commit` is refused without a stamp.
- Local stack: `make up`, then `bash scripts/smoke.sh`.

## 6. How agents work here (details: `docs/WORKFLOW.md`)

- **Session start:** read `AI_CONTEXT.md`; `git status --short` must be clean or hold only your work.
- **Work only on your branch** `agent/<TASK-ID>-<slug>` in your worktree (`make worktree-new`). Never
  push, merge, rebase, force-push, or use `--no-verify`. The owner merges into `dev` and pushes.
- **Do not edit** `AI_CONTEXT.md` or `CHANGELOG.md` on an agent branch; write `docs/worklog/<TASK-ID>.md`.
- **Commits:** Conventional Commits with the task ID as scope: `feat(CF-12): bus metrics`. One logical
  change per commit.
- **Stop and ask when** a decision is not covered by the task or an ADR, a change would weaken a rule in
  section 3, a gate fails and you cannot fix it in scope, or you want to change an exported kit API.
- **Report** with literal command output, never reconstructed. Anything not run is listed as unverified.
- **Language:** English for code, comments, commits and docs.
