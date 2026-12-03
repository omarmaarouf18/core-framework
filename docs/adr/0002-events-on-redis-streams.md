# 0002: Events on Redis Streams

- Status: accepted
- Date: 2026-12-03

## Context
Both projects already run Redis and used Pub/Sub, which drops messages when a consumer is down.

## Decision
`kit/bus` uses Redis Streams consumer groups: each group receives every message, instances of a group
share the work, failed messages are redelivered after `ClaimIdle`, messages of crashed instances are
claimed, and after `MaxDeliveries` (or a `bus.Permanent` error) messages move to `<topic>:dlq`. An
in-memory twin with the same semantics serves dev and tests.

## Consequences
Delivery is at least once: handlers must be idempotent. No new infrastructure. If throughput or
retention outgrow Redis, the `bus.Bus` interface allows a NATS or Kafka implementation.
