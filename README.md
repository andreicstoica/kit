# Kit

**Run every branch at once.** Kit gives each Git worktree its own ports, services and terminal session, so you can build one feature while an agent works on another.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="vhs/hero-dark.gif">
  <img src="vhs/hero-light.gif" alt="Three branches all want port 3000. Kit moves them to 3010, 3020 and 3030, then sets up a branch, runs two side by side and lists every branch with its agent." width="100%">
</picture>

- **No port clashes.** Each worktree gets a numbered slot. Slot 1 runs the app on 3010, slot 2 on 3020.
- **One command to set up.** `kit design` creates the worktree, copies env files, handles dependencies and reserves ports.
- **Agents in view.** Each worktree opens in [Rex](https://www.superlogical.com/rex) with a shell and an agent. `kit lineup` shows which agents are working, done or blocked.

Kit is built for Liftoff's macOS dev environment. It expects the Liftoff repo, so it won't run other projects as is.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/main/install.sh | bash
```

The installer runs `kit setup`. Kit needs an Apple silicon Mac with macOS 15 or newer. Older Macs get the last version written in Go. Open a new terminal and run `kit doctor` to check your tools. For guided setup, [open onboarding in Claude Code](https://claude.ai/claude-code/onboard/adfUH5YojkA_).

## Work on a feature

```sh
kit design login-fix     # Create a worktree and choose its setup
kit play login-fix       # Start its services
kit links login-fix      # Show its local URLs
kit log login-fix        # Follow its logs
kit pause login-fix      # Stop its services
```

Run `kit` for the interactive menu. Use `kit lineup` to see your worktrees, or `kit lineup --tree` to inspect their stacks and services. Use `kit open login-fix` to return to its terminal workspace. Rex is the default terminal provider.

While `kit design` works, it plays one of five animations:

![Five terminal animations from the kit design wizard](vhs/anim.gif)

## Reference

`kit --help` lists every command, and `kit <command> --help` explains one. `kit doctor` checks your requirements. `kit agent` prints the agent kickoff guide.

## Development

Kit is written in [Blood](https://blood-lang.org), in `blood/`. Install Blood, then run `make blood` to build `blood/kit` and `make blood-check` to run every check. `blood/release.sh` publishes a release.

The folders `cmd/` and `internal/` hold the older Go version, which still serves Macs that cannot run the new one. `make test` and `make vet` check it, `make test-race` runs the race detector, and `make test-live` runs the opt-in Twig and Rex live tests, which create and remove disposable Rex sessions.

`kit update` moves the Go version to the new one. Versions before `v0.17.0` build the highest `v*` tag themselves, so the last Go release has to stay the highest `v*` tag. Run `make demo` with VHS installed to record the animation gallery.

## License

[PolyForm Internal Use 1.0.0](LICENSE). Third-party commercial use requires a separate agreement.
