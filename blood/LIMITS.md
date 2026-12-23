# Blood limits found while porting Kit

Tested with Blood 0.0.19 on macOS arm64. Each entry says what happened, what we do instead and where it was reported.

## Compiler

| Limit | What we do | Upstream |
|---|---|---|
| `assert` after `defer f(move x)` in a function is refused as `linear_not_consumed` | Return early instead of asserting | [#380](https://github.com/anomalyco/blood/issues/380) |
| Non-ASCII character literals such as `'▲'` are refused as "malformed" | Use strings or numeric code points | [#381](https://github.com/anomalyco/blood/issues/381) |
| `if x == T { a: 1 } { ... }` needs parentheses around the comparison. The error says only "expected a newline or ';'" | Add the parentheses | Not reported |
| There are no type aliases | Spell out types such as `Vec<Bit>` | Not reported |
| A `priv` method called as `x.f()` is not found from another file of the same package, although a plain `priv` function is | Make the method `pub` | Not reported |
| The value inside an `Option` or enum cannot be bound as mutable | Take it out, change it and put it back | Not reported |
| `blood lint` lists advice about Blood's own packages next to ours | Read past it | Not reported |
| Array lengths are part of inferred tuple types, so `[("a", ["x"]), ("b", ["x", "y"])]` is a type mismatch | Annotate the type | Not reported |
| `match try f(x) { ... }` is a syntax error | Bind the result first | Not reported |
| `let c = xs[i]; fork { c.run() }` passes `check` and is refused by `build` as `live_view` | Index inside the closure | Not reported |
| `for c in std.mem.take(mut children) { c.abort() }` is refused as `view_escapes` | Use `for c in move children` | Not reported |
| A vector of forked tasks needs `Vec.new_linear()` and both type arguments of `Task`; the error for one argument does not say which is missing | Spell out `Vec<std.tasks.Task<(), std.tasks.NoError>>` | Not reported |
| A subcommand enum in a tuple variant, `Agent(AgentCommand)`, breaks `@derive(cli.Command)` with "encode: malformed at 22418" | Name the field: `Agent { what: AgentCommand }` | Not reported |
| `try f()` gives a `Result` only when `f` has one failure type. With `fails { A, B }` it is refused | `try { f()? } catch { .. }` | Not reported |
| A `char` has no `Show`, so `"${c}"` is refused | `std.text.push_scalar` | Not reported |
| `move` is not allowed in an `is` pattern | `match move x { .Ok(w) => .. }` | Not reported |
| No way found to embed a file in a binary | A string constant (`core/skill.blood`) | Not reported |
| `blood test` passes while `blood check` refuses code that no test reaches | Always run `check` and `build` too | Documented behavior |

## Standard library and packages

| Limit | What we do | Upstream |
|---|---|---|
| A TUI started by a Go program leaves the terminal in raw mode when it is killed. macOS keeps the parent's `SA_SIGINFO` flag across exec, and `std.rt.te_scope` takes it for a custom handler | Clear the flags at startup (`cli/signals.blood`) | Not reported |
| A worker thread cannot use `SystemEnv` on macOS, because it includes a Windows binding that is not shareable | Use `std.sys.Env.Snapshot` | Not reported |
| Signalling a process group needs the low-level `ProcSys` and `ffi` in the manifest | Keep it inside `kitcore` | Not reported |
| No way found to leave out empty JSON fields: `Option.None` becomes `null` | Remove them from the text (`design --json`) | Not reported |
| `std.cli` completions are static, so worktree names cannot complete from the generated script, and `spec.cmds[0].aliases` is private | Read the generated script and add a call to `bkit names` (`cli/completion.blood`) | Not reported |
| A detached child that exits stays a zombie while its parent lives, and signal 0 calls it alive. Documented | Read process states with `ps` | Not a bug |
| `Command.env` takes text, so a non-UTF-8 value from the parent cannot pass through unchanged | Accept replacement characters | Not reported |
| `hidden: true` on a subcommand still lists it in `--help`, although `std/cli/spec.blood` says it is omitted | Accept the extra line | Not reported |
| A process cannot change its own working directory, and `std.sys.exec_replace` takes no directory and does not search `PATH` | Go through `/bin/sh` (`core/handoff.blood`) | Not reported |
| `std.cli` gives out its completion script only by parsing `["--completions", shell]` and catching the `Usage` error | Do that (`cli/completion.blood`) | Not reported |
| There is no `getuid` | Run `/usr/bin/id -u` | Not reported |
| A closure that uses `std.sys.Env` cannot go through a generic helper that forks, because `Env` is not shareable | Poll for signals | Not reported |
| A child process gets no stdin unless asked, even when its output is inherited | Set stdin explicitly | Not reported |

## Architecture

| Limit | What we do |
|---|---|
| One package with a `ui` dependency links the GUI frameworks into every binary | Separate packages in a workspace |
| A symlink anywhere in a package stops it loading | Build test fixtures in temporary directories |
| `blood check` accepts a closure parameter used again after another closure captured it, and `blood build` then refuses it | Build after every check; return the leftovers and let the caller handle them |
