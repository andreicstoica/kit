# Kit

Kit runs Liftoff branches side by side on macOS. Each worktree gets its own port slot so you can run one feature while you review another.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/main/install.sh | bash
```

The installer runs `kit setup`. Open a new terminal and run `kit doctor` to check your tools. For guided setup, [open onboarding in Claude Code](https://claude.ai/claude-code/onboard/adfUH5YojkA_).

## Work on a feature

```sh
kit design login-fix     # Create a worktree and choose its setup
kit play login-fix       # Start its services
kit links login-fix      # Show its local URLs
kit log login-fix        # Follow its logs
kit pause login-fix      # Stop its services
```

Run `kit` for the interactive menu. Use `kit lineup` to see your worktrees, or `kit lineup --tree` to inspect their stacks and services. Use `kit open login-fix` to return to its terminal workspace. Rex is the default terminal provider.

![Five terminal animations from the kit design wizard](vhs/anim.gif)

## Reference

- [Installation and requirements](docs/reference.md#requirements)
- [Agent kickoff and headless worktree creation](docs/reference.md#agent-kickoff)
- [Workspace providers](docs/reference.md#workspace-providers) and [Rex setup](docs/rex.md)
- [Commands](docs/reference.md#subcommands), [configuration](docs/reference.md#configuration), and [idle auto-pause](docs/reference.md#idle-auto-pause)

## Development

Run `make test` and `make vet` to check the build. Run `make demo` with VHS installed to record the animation gallery.

## License

[PolyForm Internal Use 1.0.0](LICENSE). Third-party commercial use requires a separate agreement.
