# Worklogs

One file per agent task: `docs/worklog/<TASK-ID>.md`. Agents write here instead of editing
`AI_CONTEXT.md` or `CHANGELOG.md`; the owner folds it in at merge time.

```markdown
# WEFT-12: <title>

## Changed
- <file or package>: <what and why>

## Decisions
- <decision> (why; ADR link if one was written)

## Questions for the owner
- <question> (work stopped here? yes/no)

## Verification (literal output)
<make check tail>

## Not verified
- <item>: <reason>
```
