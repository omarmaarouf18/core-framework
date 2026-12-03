# 0003: HS256 shared-secret access tokens

- Status: accepted, revisit when the fleet grows
- Date: 2026-12-03

## Context
Every service verifies access tokens itself, with a shared `JWT_SECRET` and revocation markers in a
shared store.

## Decision
Keep HS256 with the algorithm pinned, short access tokens (15 min default), and revocation by token,
session and user checked in every service, failing closed.

## Consequences
Any service with the secret could mint tokens. Acceptable for a small trusted fleet under mTLS. The
upgrade path is asymmetric signing (Ed25519): auth holds the private key, services verify with the
public key; `jwt.Manager` is the only place that changes.
