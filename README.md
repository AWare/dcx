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
- OpenSSH client (`ssh`, `ssh-keygen`) on the host for SSH shells and port forwarding
- `openssh-server`, `openssh-client` (for `ssh-keygen`), and `netcat-openbsd` in the container for SSH workflows; `python3` in the container for the optional macOS host-browser bridge

### SSH setup

With the usual Guardian Dev Env setup, provision the container's OpenSSH and netcat packages in the Dev Env configuration before creating the container. If using the dotfiles Dev Env configuration, these packages are already provisioned; run `dcx --rebuild` after updating an older container. For a custom Debian/Ubuntu-based image, include `openssh-server`, `openssh-client`, and `netcat-openbsd` in its package setup and rebuild.

Run `dcx` on the host and press `s` for an SSH shell, or use `p` / `dcx --ports 8080` for port forwarding. `dcx` creates temporary keys and starts a loopback-only SSH server in the container; no manual `sshd` configuration, `authorized_keys`, or exposed SSH port is needed. SSH setup no longer requires a host Fish function, Python, or `jq`.

The SSH workflow is the former `dcf-ssh` workflow implemented in Go rather than Fish/Python: it still generates a per-session Ed25519 key pair and container host key, runs `sshd` on container loopback, connects through `docker exec ... nc`, and uses a session-only `known_hosts` file. It still restricts SSH login to `vscode` with public-key authentication, forwards selected ports on host loopback, and restores the account's original password hash and removes temporary state on normal shutdown. `dcx` does **not** stop a pre-existing SSH service, and now changes the account password only when the account was locked. Neither version can guarantee cleanup after a crash or failed Docker command; background tunnels are stopped via `p`, `--ports`, rebuild, or down.

This equivalence is about the SSH transport, not credential isolation: SSH shells can still forward the host `gh` token and API keys into the container unless disabled with `--no-gh` / `--no-keys`. The separate container-side macOS browser bridge still needs Python. See the draft PR for the old-to-new behavior mapping and validation limits.

## Usage

```sh
dcx [options] [--] [args]
```

Run `dcx` in a terminal to open the interactive launcher:

- `Enter` — run the default action (`shell` if running, otherwise `up+shell`)
- `Tab` — open the settings form (config, action, shell, port forwarding, pass-through toggles)
- `s` — open an SSH shell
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
