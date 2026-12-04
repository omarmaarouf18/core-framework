# WEFT-5: pagination helpers in httpx

## Changed

- `kit/httpx/page.go`: new pagination helpers.
  - `Page` is a 1-based page request (`Page`, `Limit`, both in items).
  - `PageFrom(r, defLimit, maxLimit)` reads `?page=` and `?limit=` and never
    fails the request: a missing, non-numeric or `< 1` page becomes 1; a
    missing, non-numeric, `< 1` or `> maxLimit` limit becomes `defLimit`.
    The page number is capped at `maxPage` (2^31).
  - `Page.Offset()` returns `(Page-1)*Limit`, guarded against overflow.
  - `PageResult[T]` is the paginated JSON body: `items`, `total`, `page`,
    `limit`, `has_next`.
  - `WritePage(w, items, total, p)` writes HTTP 200 JSON through
    `WriteJSON`, encodes a nil slice as `[]` and sets
    `has_next = Offset()+len(items) < total`.
- `kit/httpx/page_test.go`: table tests for the query-string parsing
  (`page=0`, `page=-5`, `page=abc`, `page=99999999999999`, `limit=0`,
  `limit=500`, `limit=abc`, `limit=10`), the offset arithmetic, the
  overflow guards, the `has_next` boundary, the `[]` encoding of nil items
  and the exact JSON field names.

## Decisions

- An out-of-range limit falls back to `defLimit`, not to `maxLimit`, as the
  task requires: existing clients rely on that behaviour.
- The page number is capped at `math.MaxInt32` so a hostile query string
  cannot put an absurd page number into stores and logs. `math.MaxInt32`
  rather than `1 << 31`: the latter is an untyped constant that overflows
  `int` on 32-bit platforms (`GOARCH=386 go vet` failed on it).
- `Offset()` guards the multiplication itself (`skipped > maxInt/Limit`) and
  clamps to `maxInt` instead of wrapping, so a hand-built `Page` cannot
  produce a negative offset either. Capping the page alone would not be
  enough, because the limit may be as large as the platform's `int`.
- `WritePage` guards the `offset+len(items)` sum against an int64 overflow
  for the same reason and reports `has_next` from the collection size in
  that case.
- `defLimit < 1` becomes 1 and `maxLimit < 1` means "no cap"; both are
  documented on `PageFrom`.
- No new dependency: the standard library only.
- No ADR was needed: the helpers are additive and do not change any
  existing contract.

## Questions for the owner

- None.

## Verification (literal output)

`make check` (tail, final run on the committed tree; the `[timing]` lines
are per-run wall-clock numbers and are left out so that this file stays
identical between gate runs):

```
== versions
== gofmt
== tidy
== build-vet
== test
== weft-smoke
== tools
== gosec
== govulncheck
govulncheck drivers/mongo: OK
govulncheck drivers/otlp: OK
govulncheck drivers/redis: OK
govulncheck examples/orders: OK
govulncheck ports/saas-chat: OK
govulncheck kit: OK
govulncheck services: OK
govulncheck tools/weft: OK
== gitleaks
gitleaks: no secrets found
== actionlint
== compose-validate
compose: OK
GATE PASSED
```

`go test ./httpx/... -race` (in `kit/`):

```
ok  	github.com/omarmaarouf18/weft/kit/httpx	1.010s
```

Cross-architecture checks (in `kit/`, after the 32-bit fix):

```
$ GOARCH=386 go build ./... && echo "386 BUILD OK"
386 BUILD OK
$ GOARCH=386 go vet ./... && echo "386 VET OK (whole kit)"
386 VET OK (whole kit)
$ GOARCH=arm go vet ./httpx/... && echo "ARM VET OK"
ARM VET OK
$ GOARCH=386 go test ./httpx/...
ok  	github.com/omarmaarouf18/weft/kit/httpx	0.003s
```

## Not verified

- The compose stage ran `docker compose config` only; no stack was started
  (`make up`) and `scripts/smoke.sh` was not run, because Docker is not
  available on this build machine.
- The helpers are not wired into any service yet: the task scope is
  `kit/httpx` only, so no endpoint was migrated to them.
- Only `386` and `arm` were checked as 32-bit targets; other 32-bit
  architectures were not built.
