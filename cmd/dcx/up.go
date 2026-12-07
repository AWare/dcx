package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

// volumes shared by every devcontainer, so mise tools (including those devenv's
// own setup installs) and neovim plugins are downloaded once rather than per
// container. docker creates the mount points and their missing parents as root,
// so an onCreateCommand, which runs before devenv's postCreateCommand, hands them
// to the container user.
// coursier is left alone: devenv's scala module caches it with its own volume, and
// its onCreateCommand fails once ~/.cache/coursier/v1 already holds its symlink.
var cacheMounts = []string{
	"source=dotfiles-mise,target=/home/vscode/.local/share/mise,type=volume",
	"source=dotfiles-nvim,target=/home/vscode/.local/share/nvim,type=volume",
}

const cacheChown = `sudo chown "$(id -u):$(id -g)" ~/.local ~/.local/share ~/.local/share/mise ~/.local/share/nvim`

var oldChown = regexp.MustCompile(`^sudo chown "\$\(id -u\):\$\(id -g\)" [^;]*(; |$)`)

// credential helper that answers github.com with $GH_TOKEN, for both
// devcontainer up's remoteEnv and the shell's docker exec env
var gitCredentialEnv = []string{
	"GIT_CONFIG_COUNT=1",
	"GIT_CONFIG_KEY_0=credential.https://github.com.helper",
	`GIT_CONFIG_VALUE_0=!f() { [ "$1" = get ] || exit 0; printf "username=x-access-token\npassword=%s\n" "$GH_TOKEN"; }; f`,
}

// isDotfilesMount is a mount this added before, in either of the forms
// devcontainer.json allows: "source=dotfiles-...,..." or {"source": "dotfiles-..."}.
func isDotfilesMount(m any) bool {
	switch m := m.(type) {
	case string:
		return strings.HasPrefix(m, "source=dotfiles-")
	case map[string]any:
		src, _ := m["source"].(string)
		return strings.HasPrefix(src, "dotfiles-")
	}
	return false
}

type jsonField struct {
	key   string
	value json.RawMessage
}

// patchCacheMounts adds the shared cache volumes to a devcontainer.json,
// keeping its top-level key order. Idempotent, and replaces what older versions
// added (any dotfiles-* mount, any previous chown prefix); `devenv generate`
// drops it, and the next up adds it back.
func patchCacheMounts(src []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var fields []jsonField
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		fields = append(fields, jsonField{tok.(string), raw})
	}

	get := func(key string) (json.RawMessage, bool) {
		for _, f := range fields {
			if f.key == key {
				return f.value, true
			}
		}
		return nil, false
	}
	set := func(key string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		for i := range fields {
			if fields[i].key == key {
				fields[i].value = raw
				return nil
			}
		}
		fields = append(fields, jsonField{key, raw})
		return nil
	}

	var mounts []any
	if raw, ok := get("mounts"); ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &mounts); err != nil {
			return nil, fmt.Errorf("mounts: %w", err)
		}
	}
	kept := []any{}
	for _, m := range mounts {
		if isDotfilesMount(m) {
			continue
		}
		kept = append(kept, m)
	}
	for _, m := range cacheMounts {
		kept = append(kept, m)
	}
	if err := set("mounts", kept); err != nil {
		return nil, err
	}

	onCreate := ""
	if raw, ok := get("onCreateCommand"); ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &onCreate); err != nil {
			return nil, errors.New("onCreateCommand is not a string")
		}
	}
	onCreate = oldChown.ReplaceAllString(onCreate, "")
	if onCreate == "" {
		onCreate = cacheChown
	} else {
		onCreate = cacheChown + "; " + onCreate
	}
	if err := set("onCreateCommand", onCreate); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, f := range fields {
		var val bytes.Buffer
		if err := json.Indent(&val, f.value, "  ", "  "); err != nil {
			return nil, err
		}
		key, _ := json.Marshal(f.key)
		fmt.Fprintf(&buf, "  %s: %s", key, val.Bytes())
		if i < len(fields)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

// containerWorkspace is where the project will be inside the container, so
// install.sh can set up Metals there: the config's workspaceFolder if it is a
// plain path, else the devcontainer default.
func containerWorkspace(config, workspace string) string {
	var cfg struct {
		WorkspaceFolder string `json:"workspaceFolder"`
	}
	if data, err := os.ReadFile(config); err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if cfg.WorkspaceFolder == "" || strings.Contains(cfg.WorkspaceFolder, "${") {
		return "/workspaces/" + filepath.Base(workspace)
	}
	return cfg.WorkspaceFolder
}

var slugUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

func projectSlug(workspace string) string {
	return slugUnsafe.ReplaceAllString(filepath.Base(workspace), "-")
}

func formatStage(s string) string {
	switch s {
	case "misePostCreateCommand.sh":
		return "mise setup"
	case "githubCopilotPostCreate.sh":
		return "github copilot cli"
	case "scalaOnCreateCommand.sh":
		return "scala setup"
	case "clone":
		return "cloning dotfiles"
	case "dotfiles":
		return "installing dotfiles"
	case "unknown":
		return "additional setup"
	}
	return s
}

var ansi = regexp.MustCompile("\033\\[[0-9;]*[A-Za-z]")

// filterLogs turns devcontainer up's stderr into step lines, keeping all of it
// in the log file. It reports whether any setup stage errored.
func filterLogs(r io.Reader, log io.Writer, u *ui.UI, logFile string) (errored bool) {
	var seenPull, seenCreate, seenReuse, inUnknown bool
	unknownDetail := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		fmt.Fprintln(log, line)
		clean := strings.ReplaceAll(ansi.ReplaceAllString(line, ""), "\r", "")
		if inUnknown && unknownDetail == "" {
			if clean != "" && !strings.Contains(clean, "[setup] Starting ") && !strings.Contains(clean, "[setup] Finished ") &&
				!strings.Contains(clean, "==> ") && !strings.Contains(clean, "Start: Run: ") {
				unknownDetail = truncate(clean, 120)
			}
		}
		after := func(marker string) (string, bool) {
			i := strings.Index(clean, marker)
			if i < 0 {
				return "", false
			}
			return clean[i+len(marker):], true
		}
		switch {
		case strings.Contains(clean, "Start: Run: docker pull "):
			if !seenPull {
				seenPull = true
				u.Step("pulling container image")
			}
		case strings.Contains(clean, "Start: Run: docker run "):
			if !seenCreate {
				seenCreate = true
				u.Step("creating container")
			}
		case strings.Contains(clean, "Start: Inspecting container"), strings.Contains(clean, "Start: Starting container"):
			if !seenCreate && !seenReuse {
				seenReuse = true
				u.Step("starting existing container")
			}
		case strings.Contains(clean, "[setup] Starting "):
			stage, _ := after("[setup] Starting ")
			if stage == "unknown" {
				inUnknown, unknownDetail = true, ""
			}
			u.Step(formatStage(stage))
		case strings.Contains(clean, "==> "):
			if stage, _ := after("==> "); stage != "done" {
				u.Sub(stage)
			}
		case strings.Contains(clean, "[setup] Finished "):
			stage, _ := after("[setup] Finished ")
			if stage == "unknown" {
				if unknownDetail != "" {
					u.Note(unknownDetail)
				}
				inUnknown = false
			}
			u.Done(formatStage(stage))
		case strings.Contains(clean, "[setup] Errored! "):
			stage, _ := after("[setup] Errored! ")
			errored = true
			u.Fail(fmt.Sprintf("%s failed after %ds (see %s)", formatStage(stage), u.StepSeconds(), logFile))
		}
	}
	return errored
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// up runs devcontainer up and returns the container id.
func up(u *ui.UI, p *project, o *options, ghToken string) (string, error) {
	for _, tool := range []string{"devcontainer", "docker"} {
		if _, err := exec.LookPath(tool); err != nil {
			return "", fmt.Errorf("%s is required to start the devcontainer", tool)
		}
	}
	started := time.Now()

	if o.rebuild {
		var cfg struct {
			Image string `json:"image"`
		}
		data, err := os.ReadFile(p.config)
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return "", fmt.Errorf("reading image from %s: %w", p.config, err)
		}
		if cfg.Image != "" {
			u.Step("pulling container image")
			cmd := exec.Command("docker", "pull", cfg.Image)
			cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
			if err := cmd.Run(); err != nil {
				u.Fail("pulling container image")
				return "", fmt.Errorf("pulling %s: %w", cfg.Image, err)
			}
			u.Done("pulling container image")
		}
	}

	if o.caches {
		data, err := os.ReadFile(p.config)
		if err == nil {
			var patched []byte
			if patched, err = patchCacheMounts(data); err == nil {
				err = os.WriteFile(p.config, patched, 0o644)
			}
		}
		if err != nil {
			u.Warn(fmt.Sprintf("not sharing caches; could not add them to %s: %v", p.config, err))
		}
	}

	tempDir, err := os.MkdirTemp("", "dcx-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tempDir)

	args := []string{"up", "--workspace-folder", p.workspace, "--config", p.config}
	if ghToken != "" {
		secrets := filepath.Join(tempDir, "secrets.json")
		data, _ := json.Marshal(map[string]string{"GH_TOKEN": ghToken})
		if err := os.WriteFile(secrets, data, 0o600); err != nil {
			return "", err
		}
		args = append(args, "--secrets-file", secrets)
		for _, kv := range gitCredentialEnv {
			args = append(args, "--remote-env", kv)
		}
	}
	if o.vault {
		// OBSIDIAN_VAULT tells agents (see copilot/copilot-instructions.md) where
		// to keep their notes; fish/config.fish sets it for shells too
		args = append(args, "--mount", fmt.Sprintf("type=bind,source=%s,target=%s", vaultPath(), containerVault),
			"--remote-env", "OBSIDIAN_VAULT="+containerVault)
	}
	if o.forwardKey["OPENAI_API_KEY"] {
		args = append(args, "--remote-env", "OPENAI_API_KEY="+os.Getenv("OPENAI_API_KEY"))
	}
	args = append(args, "--remote-env", "DEVCONTAINER_WORKSPACE="+containerWorkspace(p.config, p.workspace))
	if o.rebuild {
		args = append(args, "--remove-existing-container")
	}
	args = append(args, o.upArgs...)

	slug := projectSlug(p.workspace)
	logFile := filepath.Join(os.TempDir(), "dcu-"+slug+".log")
	logF, err := os.Create(logFile)
	if err != nil {
		return "", err
	}
	defer logF.Close()

	// ^C reaches devcontainer up through the terminal; dcx stays to clear the
	// spinner and show the end of the log once it exits
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)

	var stdout bytes.Buffer
	cmd := exec.Command("devcontainer", args...)
	cmd.Stdin = nil
	errored := false
	if o.verbose {
		cmd.Stdout = io.MultiWriter(&stdout, os.Stdout)
		cmd.Stderr = io.MultiWriter(logF, os.Stderr)
		if err := cmd.Run(); err != nil {
			u.Err(fmt.Sprintf("devcontainer up failed (log: %s)", logFile))
			return "", ui.ExitErr(err)
		}
	} else {
		cmd.Stdout = &stdout
		pr, pw := io.Pipe()
		cmd.Stderr = pw
		filtered := make(chan bool)
		go func() { filtered <- filterLogs(pr, logF, u, logFile) }()
		u.StartSpinner()
		runErr := cmd.Run()
		pw.Close()
		errored = <-filtered
		u.StopSpinner()
		if runErr != nil || errored {
			u.Err(fmt.Sprintf("devcontainer up hit an error; last 30 lines of %s:", logFile))
			for _, l := range tailLines(logFile, 30) {
				u.Line("    " + l)
			}
			if runErr != nil {
				return "", ui.ExitErr(runErr)
			}
			return "", ui.ExitCode(1)
		}
	}

	var result struct {
		ContainerID string `json:"containerId"`
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &result)
	id := result.ContainerID
	if id == "" {
		return "", errors.New("devcontainer up did not report a container id")
	}
	if o.vault {
		if err := allowCopilotDirectory(id, containerWorkspace(p.config, p.workspace), containerVault); err != nil {
			return "", fmt.Errorf("granting Copilot access to Obsidian: %w", err)
		}
	}

	name := "dc-" + slug
	existing, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^/"+name+"$").Output()
	if ex := strings.TrimSpace(string(existing)); ex != "" && !strings.HasPrefix(ex, short(id, 12)) {
		// name taken by a different container (e.g. another worktree); disambiguate
		name += "-" + short(id, 8)
	}
	// a container dcx started before already has the name, and docker refuses
	// to rename a container to its own name
	if info, err := inspect(id); err != nil || info.Name != name {
		if exec.Command("docker", "rename", id, name).Run() != nil {
			name = short(id, 12)
		}
	}
	u.OK(fmt.Sprintf("ready: %s %s", name, u.Dim(fmt.Sprintf("(%s · %ds total · log: %s)",
		short(id, 12), int(time.Since(started).Seconds()), logFile))))
	return id, nil
}

func setupPlaywright(u *ui.UI, p *project, o *options, container string) error {
	if !o.playwright {
		return nil
	}
	u.Step("installing playwright cli and agent skills")
	cmd := exec.Command("docker", "exec", "--user", "vscode",
		"--workdir", containerWorkspace(p.config, p.workspace), container,
		"bash", "-lc", `export PATH="$HOME/.local/bin:$HOME/.local/share/mise/shims:$PATH"
export PLAYWRIGHT_DOWNLOAD_HOST=https://cdn.playwright.dev
mise use --global npm:@playwright/cli@latest &&
mise exec npm:@playwright/cli -- playwright-cli install --skills`)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		u.Fail("playwright setup failed")
		return ui.ExitErr(err)
	}
	u.OK("playwright ready" + u.Elapsed())
	return nil
}

func short(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func tailLines(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(data), "\r", ""), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// containerVault is where the Obsidian vault is mounted in the container.
const containerVault = "/home/vscode/Obsidian Vault"

func vaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents", "Obsidian Vault")
}
