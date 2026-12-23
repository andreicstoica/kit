# Porting Kit to Blood

## Goal

Port Kit from Go to [Blood](https://blood-lang.org) to test the language on a real app, find its limits and report them upstream. Speed is not a goal. A native GUI is a later addition.

Status on 2026-12-22: feasibility checked with Blood 0.0.19 on macOS arm64, and this plan reviewed twice. The port has not started.

## Decisions

1. **UI library:** `pkg/tui` for the terminal, `pkg/ui` for the GUI. Rune and OpenTUI are not used.
2. **Side by side:** Blood code lives in `blood/` and builds a binary called `bkit`. Go `kit` was the released tool until `1.0.0`, which is called `kit` as well.
3. **Workspace of separate packages:** `kit.core` (no UI), `kit.cli` (builds `bkit`, CLI and TUI) and `kit.gui`. Only `kit.gui` depends on `ui`: in one shared package, the CLI binary linked AppKit and Metal. CI checks the linked libraries of `bkit`.
4. **Core reports typed events.** Both UIs show the same events and hold no business logic.
5. **Go is the reference:** a parity test runs both binaries on the same fixture and compares stdout, exit code and state. It normalizes times, PIDs, temporary paths and ANSI codes, and compares TOML by value, because Go drops comments when it saves.
6. **Pinned toolchain:** `toolchain: "0.0.19"` in `workspace.blood`. Upgrade between milestones, in its own commit.

## Safety rules

These hold from the first milestone.

- **No automatic cleanup before M7.** Go `play` and `wash` delete old run folders and drop old test databases in the background. `bkit` does neither until M7.
- **Isolated tests.** Tests override `HOME`, `KIT_STATE_DIR` and `KIT_RUN_DIR`, use disposable Git repos and put fake `launchctl`, `brew`, `gh`, `open`, `osascript`, `codesign`, `dropdb` and similar programs on `PATH`. The harness refuses to run if an override is missing.
- **Shared locks.** Same paths and key names as Go. Poll without blocking, with Go's limits: 5 seconds for config, 15 for workspaces. Create lock files with mode 0600.
- **Shared config.** Take the lock, read again, edit, then replace the file atomically. Keep keys that Blood does not know.
- **Stopping processes.** Set and check Go's `KIT_SERVICE` tag. Refuse to signal a recorded PID that is not proven to be ours.
- **`bkit update` only takes `bkit-v*` releases.** They hold finished programs. Go's `update` looks at `v*` tags, so neither tool ever replaces the other before M8.

## What the test programs showed

| Area | Result |
|---|---|
| Detached services, group signals, timeouts, exec, signals | Work. Group signals need the low-level `ProcSys` and `ffi` in the manifest. |
| File locks and TOML shared with Go | Work in both directions. |
| JSON, subcommands, completions | Work. No way was found to omit empty JSON fields. |
| Table, filter, resize, spinner, spring, inline mode, light/dark, headless tests | Work. |
| Select, multi-select, forms, filterable list, tree, styled table printed to stdout | Must be built. |
| Native window | Builds. Not yet opened. |

## Milestones

Each one ends with `blood check`, `blood test`, `blood lint`, a build of every binary, the Go tests and the parity tests passing, plus new entries in `blood/LIMITS.md`. Building matters: upstream has open bugs where `check` passes and `build` fails.

| # | Scope | Done when |
|---|---|---|
| M0 | Workspace, version pin, CI job, isolated parity harness, `bkit --version`. Throwaway probe: one background task streaming events into a terminal UI and a real window | CI passes and the probe works in both, or its limits are recorded |
| M1 | Read-only core: config, paths, slots, ports, process liveness. Commands: `slots`, `links`. Shell completions | Output matches Go Kit on named fixtures |
| M2 | Config writes, every lock type, process wrapper. Headless `play`, `pause`, `restart`, `log` for worktrees already in the config | Go and Blood respect each other's locks with no lost updates, and stop each other's test services. Tests cover reused PIDs, zombies and grandchildren |
| M3 | TUI base: theme, select, multi-select, filterable list. The form moves to M4b, with `design`. The five animations. Root menu built from the commands that exist | Headless frame tests pass and you approve the look |
| M4 | TUI log viewer, `play` and `pause`, without the adopt prompt | You use `bkit` for start, stop and logs for five working days with no orphaned process or damaged state file |
| M5 | GUI prototype: worktree list, status, links, start and stop | The window controls fixture worktrees, and you decide whether to continue it |
| M6 | Git, GitHub, Rex, Herdr (including the `kit-herdr` name), Ghostty and editors. `lineup`, `open`, `focus`, `swap`, `close`, `park`, `resume`, `remote`, `agent` with `install` and `launch`, `enter`, `diff`, `submit`, `rex`, `adopt` and its prompt in `play` | Fake-program tests pass, plus one opt-in live Rex run |
| M4b | `design`, moved up from M7: the form, and headless with `--db none` and `--db shared`. A failure deletes nothing and leaves a marked worktree for `kit wash` | It leaves the same files, branch and config record as Go Kit, and you approve before the first live run |
| M4c | `wash` for worktrees without a database of their own, moved up from M7. It needs a second enter when work would be lost, and scripts can only wash when none would | Real Graphite on throwaway repositories, the same leftovers as Go Kit, a review by Neon, and `login-fix` as the first live run. Done on Dec 22, 2026: the review's cases are in `parity/wash_review_test.go` |
| M7a | `wash --merged`, `reconcile`, `slots renumber`, `doctor`, moved up from M7 | Go's safety tests by name, a review by Neon. Built on Dec 22, 2026 |
| M7b | `sync`, `idle`, `log --wait`, `agent`, `enter`, `remote`, `rex`, `migrate rex`, `design --db empty` and `--db copy`, `db`, and dropping a worktree's database in `wash` and `reconcile` | Go's safety tests by name, and a review by Neon. Built on Dec 22, 2026. Still to do before the first live run: real Postgres and real Rex |
| M7 | `setup`, background cleanup, and what M7b still needs | Every Go safety test maps to a named Blood test, and you approve before the first live run |
| M8 | `update`, installer, release binaries, cutover of the `kit` name and the idle launch agent | Install, update and rollback each rehearsed, then you approve |

## When to stop

Pause and decide together if any of these happens:

- A compiler bug blocks a milestone with no safe workaround.
- Safe Blood code corrupts memory, or writes wrong data to a state file.
- A Blood upgrade needs more rework than the milestone it interrupts.

`wash` has to clean up at least as well as Go Kit, and better where Git and Graphite disagree:

- Work counts as merged by its content, as in Go Kit, because a merge queue rewrites the commits. Graphite's own idea of what is merged is never proof.
- Go Kit deletes the Git branch and leaves Graphite's record of it, which `gt` then cannot remove. `bkit` deletes through `gt delete`, which does both.
- `gt delete` moves branches stacked on the deleted one to its parent, and remembers where the old one ended. A later restack then leaves out commits that a merge queue landed under other IDs. Branches in a worktree keep their commits; Graphite restacks those in none, and the screen says so first.
- If Graphite is missing or fails, the Git cleanup still finishes, and `bkit` says what is left to do.
- The tests use the real `gt` on throwaway repositories, with squash, rebase and merge-queue merges, a stack merged from the bottom, and a branch with local work after the merge.

Neon reviews each milestone through `agy` before you do.

M7 was going to wait for M4's five days of use. On Dec 22, 2026 the owner asked to go on with parity, so the code is written and tested now. The approvals stay: before `wash --merged` first removes real worktrees, and before `bkit` first drops a real database.

## Contributing upstream

Blood does not take outside pull requests, so we contribute issues. For each problem: reduce it to a small example, retest on the latest release, search for duplicates, log it in `blood/LIMITS.md`, then ask before posting. Memory-safety problems go through GitHub's private advisory form.

## Open decisions

1. **Platform:** decided on Dec 22, 2026. Blood binaries need macOS 15+ on Apple Silicon, and Intel Macs are not supported.
2. **Distribution:** decided on Dec 23, 2026. `blood/release.sh` publishes finished Apple silicon programs, which install as `kit`. Their tags stay `bkit-v*`, because installed versions look for those.
   1. Go `v0.17.0` is the last Go release. Its `kit update` installs the newest Blood release and keeps Go as `kit-go`. Intel Macs and macOS 14 stay on Go.
   2. That release stays the highest `v*` tag for good and keeps building with `go build .`, because older versions of `kit update` build the highest `v*` tag.
   3. The main `install.sh` picks the version that the Mac can run.
