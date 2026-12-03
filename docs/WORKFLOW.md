# Workflow

## Branches

| Branch | Who moves it | How |
|---|---|---|
| `dev` | owner | merges agent branches, then `make push` |
| `main` | owner | only `make release VERSION=vX.Y.Z` (fast-forward to a green `dev`, plus tags) |
| `agent/<TASK-ID>-<slug>` | one agent | commits in its own worktree; never pushed |

Pushes from linked worktrees and `agent/*` branches are refused twice: the worktree's
`remote.origin.pushurl` points nowhere, and `.githooks/pre-push` blocks them. A push that updates
`main` outside `make release` is refused by the hook.

## A task, start to finish

1. Owner: `make worktree-new TASK=WEFT-12 SLUG=bus-metrics` (creates `../weft-wt/WEFT-12`).
2. Agent, in that worktree:
   - read `AI_CONTEXT.md`, then the docs the change touches;
   - change code and tests;
   - `make check` → `make commit FILES="..." MSG="feat(WEFT-12): ..."` per logical change;
   - write `docs/worklog/WEFT-12.md` (template in `docs/worklog/README.md`): what changed, decisions,
     questions, literal gate output.
3. Owner: review, `git merge --no-ff agent/WEFT-12-bus-metrics` on `dev`, fold the worklog into
   `CHANGELOG.md` / `AI_CONTEXT.md`, `make check`, `make push`, `make worktree-remove TASK=WEFT-12`.

## The gate and stamps

`make check` runs `scripts/gate.sh`. On success it records a stamp for the exact tree it checked
(index + tracked changes + untracked files) under the common git dir. `make commit` and the
pre-commit hook refuse a commit whose tree has no stamp, so code that did not pass the gate cannot be
committed. There is no environment variable to bypass this, and `--no-verify` is forbidden.

## Releases

1. Move the "Unreleased" notes in `CHANGELOG.md` under `## vX.Y.Z`, run `make kit-version
   VERSION=vX.Y.Z` (every driver then requires that kit), `make check`, commit, `make push`.
2. Wait for CI on `dev`.
3. `make release VERSION=vX.Y.Z`. It checks: on `dev`, clean, equal to `origin/dev`, stamped,
   changelog section present, drivers requiring this kit version, `main` fast-forwardable. It tags
   `vX.Y.Z`, `kit/vX.Y.Z` and `drivers/<name>/vX.Y.Z` and pushes.
4. GitHub builds the images (`images.yml`) and the release (`release.yml`).

Projects then use `go get github.com/omarmaarouf18/weft/kit@vX.Y.Z` (plus the drivers they need) and the images
`ghcr.io/omarmaarouf18/weft-<service>:X.Y.Z`.

## Reports

Every task report contains `git log --oneline dev..HEAD`, `git diff --stat dev..HEAD`, each
verification command with its literal output, and a list of anything not verified with the reason.
Never write output that was not captured.
