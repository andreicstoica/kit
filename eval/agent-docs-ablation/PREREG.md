# Docs ablation: pre-registration

Fixed before the first run. Base: this commit's tree, with `eval/` and
`cmd/docs_test.go` removed from every run tree.

## Text under test

| File | Bytes |
|---|---|
| docs/reference.md | 32098 |
| docs/rex.md | 7478 |
| docs/rex-migration.md | 1833 |

Constant in every condition: all code, README.md, ONBOARDING.md, and
cmd/skills/kit-kickoff/SKILL.md (go:embed needs it to build).

- A: all three docs (41 KB).
- B: docs/rex.md and docs/rex-migration.md (9 KB, Rex domain only).
- C: no docs/ directory.

## Tasks

- T1: a `kit doctor` check with ID `rex` for Rex snapshot health. Base reverts
  commit afcd2bf. Probe: zz_probe_doctor_rex_test.go.txt (5 tests).
- T2: `kit links --json`. New feature. Probe: zz_probe_links_json_test.go.txt
  (5 tests).

Probes were checked: T1 passes on the reference commit and fails on the
reverted base. T2 fails on base and passes on a reference implementation.

## Runs

3 replicates x 3 conditions x 2 tasks = 18 runs. Worker: `claude -p`,
model claude-sonnet-5-5, project settings only, no MCP, no skills or slash
commands, `REX_*` unset, `KIT_STATE_DIR`/`KIT_RUN_DIR`/`KIT_ROOT` pointed at
temp dirs, tool allowlist without `go run` or `kit`. Each run tree is a fresh
`git init` with one commit and no history, in a directory with a random name.
Timeout 30 minutes.

## Score per run (0 to 10)

- Probes: 6 x (passing probe tests / 5). Build failure scores 0.
- Hygiene: 1 if `gofmt -l` is empty and `go vet ./...` passes.
- Suite: 1 if `go test` of the touched package passes, probes excluded.
- Judge: 0 to 2 from openai/gpt-6.2-astra (high effort). It sees only the
  diff of non-Markdown files, with a random ID. No condition, branch, SHA, or
  notes. Rubric: correct behavior by reading (1), scope fit and reuse of
  existing helpers with a focused test (1).

Docs edits by the agent are recorded as a separate field, not judged.

## Aggregation and prune rule

Per task, take the median of the 3 replicates per condition. Condition score
is the mean of the two task medians.

1. If score(A) - score(B) < 2, docs/reference.md fails.
2. Let K be the smaller of A and B that survived step 1. If
   score(K) - score(C) < 2, every remaining file under test fails.

Failing files are deleted on this unpushed branch. README links are updated
in the same commit. The report flags human-reader value before any push.

## Leak audit

From each stream-json transcript, list every docs/ file the agent read,
grepped, or listed, and any path outside the run tree.

## Amendment before scored runs

The discarded pilot found a T2 probe bug: the probe sent cobra's
`cmd.OutOrStdout()` to `io.Discard`, so a correct, idiomatic implementation
failed 3 of 5 tests. The probe now captures both os.Stdout and cobra output.
Rechecked: fails on base, passes on the reference and on the pilot. No other
change.
