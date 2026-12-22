# Blood limits found while porting Kit

Tested with Blood 0.0.19 on macOS arm64. Each entry says what happened, what we do instead and where it was reported.

## Compiler

| Limit | What we do | Upstream |
|---|---|---|
| `assert` after `defer f(move x)` in a function is refused as `linear_not_consumed` | Return early instead of asserting | [#380](https://github.com/anomalyco/blood/issues/380) |
| Non-ASCII character literals such as `'▲'` are refused as "malformed" | Use strings or numeric code points | [#381](https://github.com/anomalyco/blood/issues/381) |
| `if x == T { a: 1 } { ... }` needs parentheses around the comparison. The error says only "expected a newline or ';'" | Add the parentheses | Not reported |
| `blood test` passes while `blood check` refuses code that no test reaches | Always run `check` and `build` too | Documented behavior |

## Standard library and packages

| Limit | What we do | Upstream |
|---|---|---|
| Signalling a process group needs the low-level `ProcSys` and `ffi` in the manifest | Keep it inside `kitcore` | Not reported |
| No way found to leave out empty JSON fields | Not needed yet | Not reported |
| `std.cli` completions are static, so worktree names cannot complete from the generated script | A `names` command for a small shell function to call | Not reported |
| No public `getpid` | `Fs.temp_seed` returns it | Not reported |
| A detached child that exits stays a zombie while its parent lives, and signal 0 calls it alive. Documented | Read process states with `ps` | Not a bug |
| `Command.env` takes text, so a non-UTF-8 value from the parent cannot pass through unchanged | Accept replacement characters | Not reported |
| `hidden: true` on a subcommand still lists it in `--help`, although `std/cli/spec.blood` says it is omitted | Accept the extra line | Not reported |
| A child process gets no stdin unless asked, even when its output is inherited | Set stdin explicitly | Not reported |

## Architecture

| Limit | What we do |
|---|---|
| One package with a `ui` dependency links the GUI frameworks into every binary | Separate packages in a workspace |
| A symlink anywhere in a package stops it loading | Build test fixtures in temporary directories |
