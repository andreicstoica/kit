# Kit

**Run every branch at once.** Kit gives each Git worktree its own ports, services and terminal session, so you can build one feature while an agent works on another.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="vhs/hero-dark.gif">
  <img src="vhs/hero-light.gif" alt="Three branches all want port 3000. Kit moves them to 3010, 3020 and 3030, then sets up a branch, runs two side by side and lists every branch with its agent." width="100%">
</picture>

- **No port clashes.** Each worktree gets a numbered slot. Slot 1 runs the app on 3010, slot 2 on 3020.
- **One command to set up.** `kit design` creates the worktree, copies env files, handles dependencies and reserves ports.
- **Agents in view.** Each worktree opens in [Rex](https://www.superlogical.com/rex) with a shell and an agent. `kit lineup` shows which agents are working, done or blocked.

Kit is built for Liftoff's macOS setup and expects the Liftoff repo, so it won't run other projects as is.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/main/install.sh | bash
```

**New to Kit?** [Set it up with Claude Code](https://claude.ai/claude-code/onboard/adfUH5YojkA_), which walks you through each step. If that link doesn't open for you, give [ONBOARDING.md](ONBOARDING.md) to any coding agent.

The command also runs `kit setup`. Open a new terminal afterwards and check your tools with `kit doctor`. You need an Apple silicon Mac with macOS 15 or newer. Older Macs get the last version written in Go.

## Use

```sh
kit design login-fix     # Create a worktree
kit play login-fix       # Start its services
kit links login-fix      # Show its local URLs
kit pause login-fix      # Stop its services
kit wash login-fix       # Remove it when you are done
```

Run `kit` for a menu, `kit lineup` to see every worktree and `kit --help` for the rest. `kit update` gets the newest version.

![Five terminal animations from the kit design wizard](vhs/anim.gif)

## Develop

Kit is written in [Blood](https://blood-lang.org). The code is in `blood/`: `make blood` builds it and `make blood-check` tests it. The Go version in `cmd/` and `internal/` stays for older Macs, with `make test` to test it.

## License

[PolyForm Internal Use 1.0.0](LICENSE). Third-party commercial use requires a separate agreement.
