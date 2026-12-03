# 0002: Events on Redis Streams

- Status: accepted; the Redis Streams implementation is a driver since 0005
- Date: 2026-12-03

## Context
Events between services must survive a consumer being down or restarting. Plain pub/sub drops them,
and the first deployments already ran Redis.

## Decision
`kit/bus` defines the semantics and the first durable implementation uses Redis Streams consumer
groups (`drivers/redis` since ADR 0005): each group receives every message, instances of a group
share the work, failed messages are redelivered after `ClaimIdle`, messages of crashed instances are
claimed, and after `MaxDeliveries` (or a `bus.Permanent` error) messages move to `<topic>:dlq`. An
in-memory twin with the same semantics serves dev and tests.

## Consequences
Delivery is at least once: handlers must be idempotent. No new infrastructure. If throughput or
retention outgrow Redis, a NATS or Kafka driver implements `bus.Bus` and passes `bustest`.
