# 0004: Production is the default

- Status: accepted
- Date: 2026-12-03

## Context
A typo in APP_ENV (or forgetting to set it) must never silently disable TLS or secret checks.

## Decision
`config.Env.Dev()` is true only for `local` and `test`. Every relaxation in the kit and services is
gated on it.

## Consequences
A misconfigured deployment refuses to start and lists every problem, instead of running insecurely.
