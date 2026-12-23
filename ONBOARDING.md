# Onboarding: set up `kit`

You are helping a new Liftoff teammate install kit and create a first
workspace. kit runs each Liftoff branch in its own git worktree with its own
ports and services, so several branches can run side by side.

Take one step at a time. Run read-only checks yourself. Before you install
software, change their machine, or use their credentials, show the command and
let them run it or confirm it. Skip steps that are already done.

## 1. Check prerequisites

- macOS. kit does not run on Linux. An Apple silicon Mac with macOS 15 or newer
  gets the current version, and older Macs get the last version written in Go.
- `gh auth status` succeeds, and they can access `liftoff-inc/liftoff-app` and
  `andreicstoica/kit`. If not, they run `gh auth login`.
- `brew --version` works. If not, send them to <https://brew.sh>.

## 2. Install

```sh
curl -fsSL https://raw.githubusercontent.com/andreicstoica/kit/main/install.sh | bash
```

The installer installs kit and runs `kit setup`. Setup asks before each change. It adds kit to `PATH`, installs missing tools,
clones the Liftoff master repo to `~/liftoff/liftoff-app-master`, and installs
its frontend packages. Re-running it is safe.

## 3. Verify

Open a new terminal, then run:

```sh
kit --version
kit doctor
```

Every `kit doctor` line should pass. If one fails, run `kit setup` again or fix
that tool.

## 4. Create a first workspace

```sh
kit design my-first-kit    # create a worktree at ~/liftoff/my-first-kit
kit play my-first-kit      # start its services
kit links my-first-kit     # show its URLs
kit pause my-first-kit     # stop its services
kit wash my-first-kit      # delete it when done
```

## Everyday commands

| Command | What it does |
|---|---|
| `kit design <name>` | Create a workspace |
| `kit lineup` | List workspaces (`--tree` for stacks and services) |
| `kit play`, `kit pause`, `kit restart` | Start, stop, or restart services |
| `kit log <name>` | Follow service logs |
| `kit open <name>` | Open its terminal workspace |
| `kit submit` | Push the branch with `gt submit` |
| `kit wash --merged` | Delete workspaces whose branches merged |

For anything else, run `kit --help` or `kit <command> --help`. When something
breaks, run `kit doctor` first.
