# WEFT-2: stack-neutral core with pluggable drivers

Branch `agent/WEFT-2-pluggable-drivers`, based on `agent/WEFT-1-chat-port` (it also converts the chat
port). **Merge WEFT-1 first, then WEFT-2.**

## Changed
- ADR 0005. The kit declares capabilities as interfaces with in-memory implementations: `bus.Bus`,
  new `kv.Store` (with atomic `Take` and lifetime-keeping `Replace`), new `pubsub.PubSub`, new
  `ratelimit.Store` (one `Policy` covers the three limiters). Exported conformance suites: `bustest`,
  `kvtest`, `pubsubtest`, `ratelimittest`; the memory implementations and the Redis driver run them.
- `service.Driver`, `service.With`, `Service.Provide`/`ProvidedBy`; `s.KV`, `s.PubSub`, `s.Limits`.
  Configure runs for every driver before anything connects (errors reported together); Open in order;
  close in reverse; two drivers providing one capability is a start-up error. In dev, missing
  kv/pubsub/ratelimit get in-memory stand-ins; outside dev they stay nil (users fail closed).
- `drivers/redis` (bus on Streams, kv, pubsub, rate-limit Lua script, Sentinel connect; options
  `Required`, `Provide`, `WithClient`) and `drivers/mongo` (`Database()`, `Client()`, `Connect`), each
  its own module. The `kit` module no longer depends on go-redis, the MongoDB driver or miniredis.
- `jwt` uses `kv.Store` + `pubsub.Publisher`; `ws` uses `pubsub.PubSub` (`NewHubContext` returns the
  subscription error); `ratelimit` limiters take a `Store`.
- Gateway, auth, notification, `examples/orders`, the generator templates and `ports/saas-chat` moved
  to drivers. Their tests no longer need a Redis double.
- `make kit-version`, and `make release` tags `drivers/<name>/vX.Y.Z` and refuses while a driver
  requires another kit version (`go get` ignores `replace`).
- Docs rewritten framework-style and without history: README, docs index, getting started (run end to
  end on the build machine), architecture, capabilities and drivers (incl. writing a driver),
  configuration reference; security, operations, workflow, ADRs 0001-0003 and AGENTS.md updated.

## For CHANGELOG.md (owner; agents do not edit it) — Breaking
- `service.RequireMongo`, `service.RequireRedis`, `Service.Mongo`, `Service.MongoClient`,
  `Service.Redis`, `Config.MongoURI`, `Config.MongoDatabase`, `Config.RedisURI` removed: use
  `service.With(redis.New(redis.Required()), mongo.New(mongo.Required()))` and `db.Database()`.
- `kit/mongox`, `kit/redisx`, `bus.NewRedis`/`bus.Redis` moved to `drivers/mongo` and `drivers/redis`
  (`redis.NewBus`).
- `jwt.Options.Redis` → `Store` (+ `Events` for revocation notices); `jwt.ErrNoRedis` → `ErrNoStore`.
- `ws.Options.Redis` → `PubSub`.
- `ratelimit.NewRateLimiter/NewAuthRateLimiter/NewReviewerRateLimiter` take a `ratelimit.Store`;
  `ErrNoRedisClient` → `ErrNoStore`; `NewRedisClient*` removed. Redis keys are now
  `ratelimit:{count,lockout}:<prefix>:<key>` (existing counters and lockouts reset on deploy).
- `bus` option structs are exported (`PublishConfig`, `SubscribeConfig`) for drivers.

## Decisions
- Separate modules per driver (not packages inside `kit`), so the core's go.mod stays free of
  infrastructure clients and a service compiles only what it uses.
- `kv.Store` got `Take` and `Replace` because the auth service needs one-time consumption and
  attempt counters that keep a code's lifetime; both are general (refresh rotation, one-time links).
- Dev stand-ins: chosen so a generated service runs with no infrastructure and revocation still works
  locally; production behaviour is unchanged (nil, fail closed).
- `docs/ports/saas-chat.md` is a port report, not framework documentation; it was left as it is and is
  no longer linked from the framework docs.

## Questions for the owner
- Approve the breaking kit API change (ADR 0005)? It is the point of the task, but AGENTS.md §6 asks.
- Merge order: WEFT-1, then WEFT-2.

## Not verified
- Drivers against a real Redis server: the suites ran on miniredis only. The driver needs Redis 6.2+
  (`GETDEL`, `SET KEEPTTL`).
- `drivers/mongo` against a real MongoDB: `TestConnectsToRealMongo` runs only with `TEST_MONGO_URI`
  (CI's gate job provides it).
- The chat port in the saas-core staging stack after this change (WEFT-1's staging script still
  applies: same environment variables).
- `go get` of a tagged driver from outside the repository: needs a real release.
