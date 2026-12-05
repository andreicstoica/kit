---
name: kit-kickoff
description: Use when asked to implement, build, or fix a task in Liftoff, especially in a new workspace. Choose the right kit worktree and necessary resources, safely hand off an existing fx thread, or, when the user wants it, launch a fresh agent there.
---

# Kit kickoff

## Choose where to work

1. Run `pwd`, `git status --short`, `git branch --show-current`, `git worktree list`, and `kit lineup`. Read the repository instructions and the relevant code.
2. Answer read-only questions where you are. Do not create a worktree for them.
3. In a feature worktree, keep working there unless the user asks for another.
4. Never move, stash, reset, or copy uncommitted edits into another worktree.

## Create a worktree

Use the headless command. Never use the wizard or a command that opens an editor or terminal.

```sh
kit design NAME --non-interactive --json --db none --backend-deps=false
```

- Pick a short name for the task.
- Add `--dry-run` only when the user asks for a plan.
- Add `--symlink-frontend=false` when the task changes frontend packages, so installs cannot change master's `node_modules`.
- Add `--graphite=false` when the branch should not be tracked.
- Add `--backend-deps=true` only when the task needs backend packages.

Read the JSON result. Check the returned path and branch with read-only commands. Run every later command in that path, with an explicit working directory. A shell `cd` does not move your agent runtime.

## Add only what the task needs

- Database: keep `--db none` unless the task needs PostgreSQL. Use `--db empty` for fixture tests, then run migrations yourself inside the feature worktree. Use `--db copy` only when the task needs real data.
- Add a database later with `kit db NAME --mode empty` or `--mode copy`.
- Never pass `--allow-pg-dump` without the user's permission. Do not fall back to a full dump when a copy fails.
- Start only the services the task needs, for example `kit play NAME --only app,api`. Workers (`celery`, `beat`) and `mcp` are opt-in. Get URLs with `kit links NAME`.

## Hand off this thread

You may keep working in this thread with an explicit working directory. Say which worktree your commands target.

To move the thread into the worktree:

1. Use the client's native switch if it has one.
2. Otherwise get the exact fx session ID from runtime metadata. Never guess it.
3. Run `kit enter NAME --session FX_ID --print`. From an agent, use only the `--print` form.
4. End your turn with the handoff steps: the user quits this fx process, then runs the printed command in their terminal.

Never start a second writer for the same thread. Never claim the thread moved without evidence.

## Launch a new agent

Do this only when the user asks for a new agent or approves your offer. The new agent is a separate thread, and this thread keeps running. Do not edit the same worktree from both.

1. Create or choose the worktree with `kit design` above. `kit agent launch` does not create worktrees, databases, or services.
2. Write a brief of at most 32 KiB: the goal, the worktree path, its resources, constraints, and work already done. No secrets. It must not start with `-`.
3. Run `kit agent launch NAME --brief FILE` (`--brief -` reads stdin). Pass `--harness` (`claude`, `fx`, `codex`, `opencode`) or `--model` only when the user names one.
4. Read the result:
   - Exit 0: the agent window opened.
   - A warning that Rex did not select it: the window is open. Tell the user to select the `agent` window in Rex.
   - An error that Kit could not confirm the launch: a window may exist. Ask the user to check before any retry.
   - Any other error: no window opened.

Never launch twice for one brief without checking. Kit refuses `master`, unknown names, and parked or cleanup-pending worktrees. Fix the cause, for example `kit resume NAME`.

## When something is missing

- `kit agent install` installs this skill for fx. Use `--path DIR` for another client. Install only when the user asks.
- If kit or a flag is missing, run `kit --version`, `kit design --help`, and `kit doctor`, then report the blocker. Do not substitute the wizard, a raw `git worktree add`, a manual database clone, or a hand-built agent process.
