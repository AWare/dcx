package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AWare/dcx/internal/ui"
)

// forwardedKeys are host API keys the shell (and, for OPENAI_API_KEY, devcontainer
// up's remoteEnv) can pass into the container.
var forwardedKeys = []string{"OPENAI_API_KEY", "UNSLOTH_API_KEY"}

// shellEnv is the docker exec -e list for the container shell.
func shellEnv(o *options, ghToken string, vaultMounted bool) []string {
	var env []string
	if ghToken != "" {
		env = append(env, "GH_TOKEN="+ghToken)
		env = append(env, gitCredentialEnv...)
	}
	env = append(env, "UNSLOTH_BASE_URL=http://host.docker.internal:8888/v1")
	for _, k := range forwardedKeys {
		if o.forwardKey[k] {
			env = append(env, k+"="+os.Getenv(k))
		}
	}
	if vaultMounted {
		env = append(env, "OBSIDIAN_VAULT="+containerVault)
	}
	// docker exec hands the container TERM=xterm and nothing else, so say which terminal is on
	// the host. SNACKS_* tell snacks.image it may draw kitty-protocol graphics, and SNACKS_SSH
	// makes it send image bytes inline: the host terminal can't read container file paths.
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "SNACKS_SSH=1")
	if v, ok := os.LookupEnv("TERM_PROGRAM"); ok {
		env = append(env, "TERM_PROGRAM="+v)
	}
	if _, ok := os.LookupEnv("KITTY_WINDOW_ID"); ok {
		env = append(env, "SNACKS_KITTY=1")
	} else if _, ok := os.LookupEnv("GHOSTTY_RESOURCES_DIR"); ok {
		env = append(env, "SNACKS_GHOSTTY=1")
	}
	// inside host tmux, snacks wraps the graphics in tmux passthrough (see tmux.conf)
	if v, ok := os.LookupEnv("TMUX"); ok {
		env = append(env, "TMUX="+v, "SNACKS_TMUX=1")
	}
	return env
}

// keyReport is the credentials line under the shell step, each credential a
// coloured label: green passed in, red missing (not set on the host, or gh has
// no token), grey turned off. Never their values. Without colour the state is
// spelled out instead.
func keyReport(u *ui.UI, o *options, ghToken string) string {
	label := func(name string, on, off bool) string {
		code, word := "\033[30;42m", ""
		switch {
		case on:
		case off:
			code, word = "\033[37;100m", " (off)"
		default:
			code, word = "\033[97;41m", " (missing)"
		}
		if u.C(code) == "" {
			return name + word
		}
		return u.Paint(code, " "+name+" ")
	}
	parts := []string{label("gh", ghToken != "", !o.gh)}
	for _, k := range forwardedKeys {
		parts = append(parts, label(k, o.forwardKey[k], os.Getenv(k) != ""))
	}
	return "    " + u.Dim("keys") + " " + strings.Join(parts, " ")
}

func hasShell(container, shell string) (bool, error) {
	err := exec.Command("docker", "exec", "--user", "vscode", container,
		"sh", "-c", `export PATH="$HOME/.local/share/mise/shims:$HOME/.local/bin:$PATH"; command -v "$1" >/dev/null 2>&1 || exit 42`, "sh", shell).Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 42:
		return false, nil
	}
	return false, fmt.Errorf("probing for %s: %w", shell, err)
}

var ghosttyID = regexp.MustCompile(`^[0-9A-Fa-f-]+$`)

// ghosttyStateFile records which container the focused Ghostty terminal is in,
// for copilot-image-paste. It returns the file to remove afterwards, if any.
func ghosttyStateFile(container string) string {
	if _, ok := os.LookupEnv("GHOSTTY_RESOURCES_DIR"); !ok {
		return ""
	}
	if _, err := exec.LookPath("osascript"); err != nil {
		return ""
	}
	out, err := exec.Command("osascript", "-e",
		`tell application "Ghostty" to get id of focused terminal of selected tab of front window`).Output()
	id := strings.TrimSpace(string(out))
	if err != nil || !ghosttyID.MatchString(id) {
		return ""
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Library/Caches/com.aware.dotfiles/copilot-image-paste")
	if os.MkdirAll(dir, 0o755) != nil {
		return ""
	}
	file := filepath.Join(dir, id)
	tmp := fmt.Sprintf("%s.tmp.%d", file, os.Getpid())
	if os.WriteFile(tmp, []byte(container+"\n"), 0o644) != nil || os.Rename(tmp, file) != nil {
		os.Remove(tmp)
		return ""
	}
	return file
}

func shell(u *ui.UI, p *project, o *options, container, ghToken string) error {
	info, err := inspect(container)
	if err != nil {
		return err
	}
	vaultMounted := false
	if o.vault {
		if vaultMounted, err = containerDirectoryExists(container, containerVault); err != nil {
			return err
		}
	}
	folder, err := info.workspaceFolder(p.workspace)
	if err != nil {
		return err
	}
	if p.worktree != "" && !o.root {
		// container paths are always slash-separated
		folder = path.Join(folder, filepath.ToSlash(p.worktree))
	}

	sh := o.shell
	if sh == "fish" || sh == "zsh" || sh == "copilot" {
		ok, err := hasShell(container, sh)
		if err != nil {
			return err
		}
		if !ok {
			u.Warn(strings.ToUpper(sh[:1]) + sh[1:] + " is not installed in this container; opening Bash instead")
			sh = "bash"
		}
	}

	u.OK(fmt.Sprintf("%s in %s  %s", sh, info.Name, u.Dim(folder)))
	u.Line(keyReport(u, o, ghToken))

	stateFile := ghosttyStateFile(container)

	bridge, err := startBrowserBridge(container)
	if err != nil {
		u.Warn(browserWarning(err))
	}
	if bridge != nil {
		defer bridge.stop()
	}
	args := []string{"exec", "-it", "--workdir", folder, "--user", "vscode"}
	for _, kv := range append(shellEnv(o, ghToken, vaultMounted), bridge.env()...) {
		args = append(args, "-e", kv)
	}
	if bridge != nil || sh == "copilot" {
		args = append(args, container, "sh", "-c",
			`export PATH="${DCX_BROWSER_BIN:+$DCX_BROWSER_BIN:}$HOME/.local/share/mise/shims:$HOME/.local/bin:$PATH"; exec "$@"`, "sh", sh)
	} else {
		args = append(args, container, sh)
	}
	args = append(args, o.shellArgs...)
	cmd := exec.Command("docker", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// the shell owns ^C now; dcx only waits for it
	signal.Ignore(os.Interrupt)
	runErr := cmd.Run()
	signal.Reset(os.Interrupt)

	if stateFile != "" {
		if data, err := os.ReadFile(stateFile); err == nil && strings.TrimSpace(string(data)) == container {
			os.Remove(stateFile)
		}
	}
	return ui.ExitErr(runErr)
}
