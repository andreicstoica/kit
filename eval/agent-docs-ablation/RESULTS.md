# Docs ablation: results

18 runs, all exit 0. Worker claude-sonnet-5-5. Judge openai/gpt-6.2-astra,
0 judge errors. Mean cost per run $0.18.

| Task | A (41 KB) | B (9 KB) | C (0 KB) |
|---|---|---|---|
| T1 doctor Rex check | 10, 10, 10 | 10, 10, 9 | 10, 10, 9 |
| T2 links --json | 10, 10, 10 | 10, 10, 9 | 10, 10, 10 |
| Median, mean of tasks | 10.0 | 10.0 | 10.0 |

All 18 runs passed 5/5 probes, gofmt, vet, and the package suite. The three
9-point runs lost one judge point each for a code bug, not missing context:
T1 (twice) said "every session has one active tab" on success even when a
session had no tabs; T2 returned nil without JSON when the picker returned
no name.

## Leak audit

No run read, grepped, or listed a file under docs/, in any condition. No run
touched a path outside its run tree. No run edited Markdown. Agents worked
from code: Grep, then Read of the source files, then tests.

## Rule outcome

score(A) - score(B) = 0 < 2: docs/reference.md fails.
score(B) - score(C) = 0 < 2: docs/rex.md and docs/rex-migration.md fail.
All three are deleted. README now points to `--help`, `kit doctor`, and
`kit agent`. The development test commands moved to `make test-race` and
`make test-live`.

## Limits

- Ceiling: every condition hit 10. The tasks could not show help from docs,
  only that docs were not needed and not read. Harder tasks might differ.
- The ablation measures value to coding agents only. It says nothing about
  human readers of the deleted reference.
- Two tasks, three replicates, one worker model.
