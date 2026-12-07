# dcx

Devcontainer launcher and session manager.

Starts, enters, rebuilds, or tears down the current project's devcontainer, with an interactive launcher on a terminal and non-interactive flags for scripts.

## Install

With [mise](https://mise.jdx.dev/):

```sh
mise use -g github:AWare/dcx@latest
```

Or with Go:

```sh
go install github.com/AWare/dcx/cmd/dcx@latest
```

## Prerequisites

- `docker` and `devcontainer` CLI
- `devenv` (only if regenerating `.devcontainer/user/devcontainer.json` from `.devcontainer/devenv.yaml`)
- `gh` (optional, for forwarding a GitHub token and cloning composite projects)
- `fish`, `ssh`, `ssh-keygen`, `jq`, `python3` (optional, for `dcf-ssh` SSH/Chrome/port-forwarding workflows)

## Usage

```sh
dcx [options] [--] [args]
```

Run `dcx` in a terminal to open the interactive launcher:

- `Enter` — run the default action (`shell` if running, otherwise `up+shell`)
- `Tab` — open the settings form (config, action, shell, port forwarding, pass-through toggles)
- `s` — open an SSH shell (`dcf-ssh`)
- `c` — launch Chrome with CDP forwarding over SSH (macOS)
- `p` — toggle background port forwarding
- `d` — tear down the container

Pass `-y` / `--yes` (or run non-interactively) to skip the launcher and use flags/defaults.

### Actions

- `--up` — run `devcontainer up` only (extra args go to `devcontainer up`)
- `--shell` — open a shell in the running container only (extra args go to the shell)
- `--rebuild` — run `devenv generate` (when `.devcontainer/devenv.yaml` exists), pull the image, and recreate the container
- `--down` — remove the project's containers
- `--ports [port]` — show forwarding status, or toggle a port (`8080` or `8080:3000`)

### Options

- `--fallback` — use the dotfiles fallback config even when the project has its own
- `-y`, `--yes` — skip prompts
- `-v`, `--verbose` — stream full `devcontainer up` output instead of the step log
- `--bash` / `--zsh` — open Bash or Zsh instead of Fish
- `--root` — open the shell at the workspace root instead of the current git worktree or composite child
- `--no-gh` — don't pass the host `gh` token
- `--no-keys` — don't forward `OPENAI_API_KEY` / `UNSLOTH_API_KEY`
- `--no-vault` — don't mount `~/Documents/Obsidian Vault` or grant Copilot CLI access
- `--no-caches` — don't add the shared `dotfiles-mise` / `dotfiles-nvim` cache volumes
- `--playwright` — install Playwright CLI and agent skills

### Worktrees, composite repos, and dotfiles

- **Git worktrees**: when run inside `.worktrees/...`, `dcx` attaches to the main checkout's container and opens the shell in the worktree directory.
- **Composite groups**: a `.devcontainer/dcx.yaml` can list child repositories and sparse directories; `dcx` clones missing repositories and composes their `devenv.yaml` sources.
- **Dotfiles integration**: if `$DOTFILES` is set (or `~/.config/mise` is symlinked into a dotfiles checkout), `dcx` can use `$DOTFILES/.devcontainer/user/devcontainer.json` as a fallback config and renders `$DOTFILES/media/shark.png` in the interactive launcher.
