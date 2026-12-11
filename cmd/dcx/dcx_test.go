package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AWare/dcx/internal/ui"
	"gopkg.in/yaml.v3"
)

func TestPatchCacheMountsKeepsOrderAndIsIdempotent(t *testing.T) {
	src := []byte(`{"name":"x","mounts":["source=dotfiles-old,target=/a,type=volume","source=keep,target=/b,type=volume"],` +
		`"onCreateCommand":"sudo chown \"$(id -u):$(id -g)\" ~/.old; echo hi","image":"img"}`)
	once, err := patchCacheMounts(src)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := patchCacheMounts(once)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(once, twice) {
		t.Fatalf("not idempotent:\n%s\n%s", once, twice)
	}
	s := string(once)
	if strings.Index(s, `"name"`) > strings.Index(s, `"mounts"`) || strings.Index(s, `"onCreateCommand"`) > strings.Index(s, `"image"`) {
		t.Fatalf("key order changed:\n%s", s)
	}
	var cfg struct {
		Mounts          []string
		OnCreateCommand string
	}
	if err := json.Unmarshal(once, &cfg); err != nil {
		t.Fatal(err)
	}
	want := append([]string{"source=keep,target=/b,type=volume"}, cacheMounts...)
	if strings.Join(cfg.Mounts, "|") != strings.Join(want, "|") {
		t.Fatalf("mounts = %v", cfg.Mounts)
	}
	if cfg.OnCreateCommand != cacheChown+"; echo hi" {
		t.Fatalf("onCreateCommand = %q", cfg.OnCreateCommand)
	}
}

func TestPatchCacheMountsAddsMissingFields(t *testing.T) {
	out, err := patchCacheMounts([]byte(`{"image":"img"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"onCreateCommand": "sudo chown`) || !strings.Contains(string(out), "dotfiles-mise") {
		t.Fatalf("got %s", out)
	}
	if _, err := patchCacheMounts([]byte(`{"onCreateCommand":["a"]}`)); err == nil {
		t.Fatal("want error for array onCreateCommand")
	}
}

func TestAddCopilotAllowedDirectory(t *testing.T) {
	src := []byte(`{"keep":true,"locations":{"/workspaces/app":{"tool_approvals":[{"kind":"write"}]},"/other":{"allowed_directories":["/other"]}}}`)
	once, err := addCopilotAllowedDirectory(src, "/workspaces/app", "/home/vscode/Obsidian Vault")
	if err != nil {
		t.Fatal(err)
	}
	twice, err := addCopilotAllowedDirectory(once, "/workspaces/app", "/home/vscode/Obsidian Vault")
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Keep      bool `json:"keep"`
		Locations map[string]struct {
			AllowedDirectories []string `json:"allowed_directories"`
			ToolApprovals      []struct {
				Kind string `json:"kind"`
			} `json:"tool_approvals"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(twice, &got); err != nil {
		t.Fatal(err)
	}
	app := got.Locations["/workspaces/app"]
	if !got.Keep || len(app.ToolApprovals) != 1 || app.ToolApprovals[0].Kind != "write" {
		t.Fatalf("existing config not preserved: %s", twice)
	}
	if len(app.AllowedDirectories) != 1 || app.AllowedDirectories[0] != "/home/vscode/Obsidian Vault" {
		t.Fatalf("allowed directories = %v", app.AllowedDirectories)
	}
	if dirs := got.Locations["/other"].AllowedDirectories; len(dirs) != 1 || dirs[0] != "/other" {
		t.Fatalf("other location changed: %v", dirs)
	}
}

func TestAddCopilotAllowedDirectoryCreatesConfig(t *testing.T) {
	out, err := addCopilotAllowedDirectory(nil, "/workspaces/app", "/home/vscode/Obsidian Vault")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Locations map[string]struct {
			AllowedDirectories []string `json:"allowed_directories"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if dirs := got.Locations["/workspaces/app"].AllowedDirectories; len(dirs) != 1 || dirs[0] != "/home/vscode/Obsidian Vault" {
		t.Fatalf("allowed directories = %v", dirs)
	}
}

func TestShellEnvIncludesMountedVault(t *testing.T) {
	const vaultEnv = "OBSIDIAN_VAULT=" + containerVault
	if !slices.Contains(shellEnv(&options{}, "", true), vaultEnv) {
		t.Fatal("mounted vault was not passed into the shell")
	}
	if slices.Contains(shellEnv(&options{}, "", false), vaultEnv) {
		t.Fatal("unmounted vault was passed into the shell")
	}
}

func TestHasShell(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
for name do :; done
case "$name" in
  zsh) exit 0 ;;
  fish) exit 42 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if ok, err := hasShell("container", "zsh"); err != nil || !ok {
		t.Fatalf("zsh: available = %t, err = %v", ok, err)
	}
	if ok, err := hasShell("container", "fish"); err != nil || ok {
		t.Fatalf("fish: available = %t, err = %v", ok, err)
	}
	if _, err := hasShell("container", "broken"); err == nil {
		t.Fatal("unexpected probe failure was ignored")
	}
}

func TestFilterLogs(t *testing.T) {
	in := strings.Join([]string{
		"[1 ms] Start: Run: docker pull img",
		"[2 ms] Start: Run: docker run x",
		"\x1b[1m[setup] Starting misePostCreateCommand.sh\x1b[0m",
		"==> installing node",
		"==> done",
		"[setup] Finished misePostCreateCommand.sh",
		"[setup] Starting unknown",
		"some detail here",
		"[setup] Finished unknown",
		"[setup] Errored! clone",
	}, "\n")
	var out, log bytes.Buffer
	u := ui.NewPlain(&out)
	if !filterLogs(strings.NewReader(in), &log, u, "/tmp/x.log") {
		t.Fatal("want errored")
	}
	got := strings.ReplaceAll(out.String(), "\r", "")
	for _, want := range []string{"• pulling container image", "• creating container", "• mise setup", "› installing node",
		"✓ mise setup (0s)", "• additional setup", "↳ some detail here", "✓ additional setup", "✗ cloning dotfiles failed after"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "› done") {
		t.Error("printed ==> done")
	}
	if log.String() != in+"\n" {
		t.Error("log is not the raw input")
	}
}

func TestUpPullsImageOnRebuild(t *testing.T) {
	for _, tc := range []struct {
		name, config, wantCalls string
		rebuild, pullFails      bool
	}{
		{"rebuild image", `{"image":"example:latest"}`, "pull example:latest\nup\nps -aq --filter name=^/dc-", true, false},
		{"normal start", `{"image":"example:latest"}`, "up\nps -aq --filter name=^/dc-", false, false},
		{"rebuild Dockerfile", `{"build":{"dockerfile":"Dockerfile"}}`, "up\nps -aq --filter name=^/dc-", true, false},
		{"pull failure", `{"image":"example:latest"}`, "pull example:latest\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config := filepath.Join(dir, "devcontainer.json")
			calls := filepath.Join(dir, "calls")
			t.Setenv("DCX_TEST_CALLS", calls)
			if tc.pullFails {
				t.Setenv("DCX_TEST_PULL_FAILS", "1")
			}
			for name, script := range map[string]string{
				"docker": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$DCX_TEST_CALLS\"\n" +
					"if [ \"$1\" = pull ] && [ \"$DCX_TEST_PULL_FAILS\" = 1 ]; then exit 1; fi\n" +
					"if [ \"$1\" = inspect ]; then exit 1; fi\n",
				"devcontainer": "#!/bin/sh\nprintf 'up\\n' >> \"$DCX_TEST_CALLS\"\n" +
					"printf '{\"containerId\":\"abc\"}\\n'\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(config, []byte(tc.config), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			t.Cleanup(func() { _ = os.Remove(filepath.Join(os.TempDir(), "dcu-"+filepath.Base(dir)+".log")) })
			var output bytes.Buffer
			_, err := up(ui.NewPlain(&output), &project{workspace: dir, config: config}, &options{rebuild: tc.rebuild}, "")
			if tc.pullFails && (err == nil || !strings.Contains(err.Error(), "pulling example:latest")) {
				t.Fatalf("error = %v, want pull failure", err)
			}
			if !tc.pullFails && err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(got), tc.wantCalls) {
				t.Fatalf("calls = %q, want prefix %q", got, tc.wantCalls)
			}
		})
	}
}

var (
	runningProject = &project{state: containerState{running: []string{"a"}}}
	noneProject    = &project{}
)

func TestParseArgs(t *testing.T) {
	o, err := parseArgs([]string{"--up", "-y", "--build-no-cache", "-v"})
	if err != nil {
		t.Fatal(err)
	}
	o.applyDefaults(runningProject)
	o.finalize()
	if o.action != actUp || !o.yes || !o.verbose || strings.Join(o.upArgs, " ") != "--build-no-cache" || o.shellArgs != nil {
		t.Fatalf("%+v", o)
	}

	o, _ = parseArgs([]string{"--", "-c", "echo hi"})
	o.applyDefaults(runningProject)
	o.finalize()
	if o.action != actShell || strings.Join(o.shellArgs, " ") != "-c echo hi" {
		t.Fatalf("%+v", o)
	}

	o, _ = parseArgs(nil)
	o.applyDefaults(noneProject)
	if o.action != actUpShell {
		t.Fatalf("default without container = %s", o.action)
	}

	o, _ = parseArgs([]string{"--rebuild", "--up"})
	o.applyDefaults(runningProject)
	o.finalize()
	if o.action != actRebuildOnly || !o.rebuild {
		t.Fatalf("%+v", o)
	}

	o, _ = parseArgs([]string{"--fallback"})
	if !o.fallback {
		t.Fatal("--fallback not parsed")
	}
	o, _ = parseArgs([]string{"--init"})
	if !o.init {
		t.Fatal("--init not parsed")
	}
	o, _ = parseArgs([]string{"--zsh"})
	if o.shell != "zsh" {
		t.Fatal("--zsh did not select Zsh")
	}
	o, _ = parseArgs([]string{"--bash"})
	if o.shell != "bash" {
		t.Fatal("--bash did not select Bash")
	}
	o, _ = parseArgs([]string{"--fish"})
	if o.shell != "fish" {
		t.Fatal("--fish did not select Fish")
	}
	o, _ = parseArgs([]string{"--copilot"})
	if o.shell != "copilot" {
		t.Fatal("--copilot did not select Copilot")
	}
	t.Setenv("SHELL", "/opt/homebrew/bin/fish")
	if got := defaultShell(); got != "fish" {
		t.Fatalf("defaultShell() = %q, want fish", got)
	}
	t.Setenv("SHELL", "/bin/zsh")
	if got := defaultShell(); got != "zsh" {
		t.Fatalf("defaultShell() = %q, want zsh", got)
	}
	t.Setenv("SHELL", "")
	if got := defaultShell(); got != "bash" {
		t.Fatalf("defaultShell() = %q, want bash", got)
	}
	o, _ = parseArgs([]string{"--up", "--playwright", "--yes"})
	o.applyDefaults(noneProject)
	o.finalize()
	if !o.playwright || len(o.upArgs) != 0 {
		t.Fatalf("playwright flag was not consumed: %+v", o)
	}
	o, _ = parseArgs(nil)
	o.applyDefaults(noneProject)
	if o.playwright {
		t.Fatal("playwright enabled by default")
	}
	o, err = parseArgs([]string{"--ports", "1234:5678"})
	if err != nil || !o.portsOnly || !slices.Equal(o.extra, []string{"1234:5678"}) {
		t.Fatalf("port action = %+v, %v", o, err)
	}
	if _, err := parseArgs([]string{"--ports", "--rebuild"}); err == nil {
		t.Fatal("port forwarding and rebuilding must be separate actions")
	}

	if _, err := parseArgs([]string{"--up", "--down"}); err == nil {
		t.Fatal("want error")
	}
}

func TestRunRejectsHomeDirectory(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	child := filepath.Join(home, "project")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "home-link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name, home, cwd, want string
	}{
		{"home", home, home, "refusing to run in the home directory"},
		{"symlink cwd", home, link, "refusing to run in the home directory"},
		{"symlink home", link, home, "refusing to run in the home directory"},
		{"project under home", home, child, "docker CLI is not installed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", tc.home)
			t.Chdir(tc.cwd)
			err := run([]string{"--yes"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestApplyDefaultsEntersShell(t *testing.T) {
	cases := []struct {
		name string
		p    *project
		want action
	}{
		{"running", runningProject, actShell},
		{"stopped", &project{state: containerState{stopped: []string{"a"}}}, actUpShell},
		{"none", noneProject, actUpShell},
		{"state unavailable", &project{state: containerState{err: os.ErrNotExist}}, actUpShell},
	}
	for _, c := range cases {
		o, _ := parseArgs(nil)
		o.applyDefaults(c.p)
		if o.action != c.want {
			t.Errorf("%s: got %s, want %s", c.name, o.action, c.want)
		}
	}
}

func TestLaunchChoiceForKey(t *testing.T) {
	for _, tc := range []struct {
		key      string
		canDown  bool
		want     launchChoice
		accepted bool
	}{
		{"enter", false, launchRun, true},
		{"tab", false, launchSettings, true},
		{"d", true, launchDown, true},
		{"d", false, "", false},
		{"esc", false, launchCancel, true},
	} {
		got, accepted := launchChoiceForKey(tc.key, tc.canDown, false, false, false, false)
		if got != tc.want || accepted != tc.accepted {
			t.Errorf("%q: got %q, %t; want %q, %t", tc.key, got, accepted, tc.want, tc.accepted)
		}
	}
	for _, tc := range []struct {
		key       string
		canSSH    bool
		canChrome bool
		want      launchChoice
		accepted  bool
	}{
		{"s", true, false, launchSSH, true},
		{"c", true, true, launchChrome, true},
		{"c", true, false, "", false},
		{"p", true, false, launchPorts, true},
		{"s", false, false, "", false},
	} {
		got, accepted := launchChoiceForKey(tc.key, false, tc.canSSH, tc.canSSH, tc.canChrome, false)
		if got != tc.want || accepted != tc.accepted {
			t.Errorf("%q: got %q, %t; want %q, %t", tc.key, got, accepted, tc.want, tc.accepted)
		}
	}
	if got, ok := launchChoiceForKey("p", false, false, true, false, false); !ok || got != launchPorts {
		t.Fatal("port tunnel remains manageable without a running container")
	}
	if got, ok := launchChoiceForKey("i", false, false, false, false, true); !ok || got != launchInit {
		t.Fatal("i did not select init when canInit is true")
	}
	if _, ok := launchChoiceForKey("i", false, false, false, false, false); ok {
		t.Fatal("i accepted when canInit is false")
	}
	launcher := &launcherModel{action: "shell", canPorts: true, canInit: true, ports: "ports: 127.0.0.1:1234 -> 1234"}
	if view := launcher.View(); !strings.Contains(view, launcher.ports) || !strings.Contains(view, "p edit ports") || !strings.Contains(view, "i init") {
		t.Fatalf("launcher does not show active forwarding or init: %s", view)
	}
}

func TestInitFromFallback(t *testing.T) {
	root := t.TempDir()
	dotfiles := filepath.Join(root, "dotfiles")
	workspace := filepath.Join(root, "project")
	writeCompositeFixture(t, dotfiles, ".devcontainer/devenv.yaml", "name: fallback\n")
	writeCompositeFixture(t, dotfiles, ".devcontainer/user/devcontainer.json", `{"name":"fallback"}`)
	writeCompositeFixture(t, workspace, "README", "workspace\n")
	t.Setenv("DOTFILES", dotfiles)
	t.Chdir(workspace)

	p, err := resolveProject()
	if err != nil {
		t.Fatal(err)
	}
	if !p.canInit() {
		t.Fatal("canInit() = false, want true")
	}
	if err := p.initFromFallback(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(workspace, ".devcontainer/devenv.yaml"))
	if err != nil || string(data) != "name: fallback\n" {
		t.Fatalf("copied devenv.yaml = %q, err = %v", data, err)
	}
	p2, err := resolveProject()
	if err != nil {
		t.Fatal(err)
	}
	if p2.canInit() {
		t.Fatal("canInit() = true after init")
	}
	if err := p2.initFromFallback(); err == nil {
		t.Fatal("expected error when project already has config")
	}
}

func TestRuntimeDuration(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		started string
		want    string
	}{
		{"2026-10-29T10:30:00Z", "1h 30m"},
		{"2026-10-28T10:00:00Z", "1d 2h"},
		{"invalid", ""},
		{"2026-10-30T10:00:00Z", ""},
	} {
		if got := runtimeDuration(tc.started, now); got != tc.want {
			t.Errorf("runtimeDuration(%q) = %q, want %q", tc.started, got, tc.want)
		}
	}
}

func TestProjectSlug(t *testing.T) {
	if got := projectSlug("/x/my project!"); got != "my-project-" {
		t.Fatal(got)
	}
}

func TestPatchCacheMountsDropsOldObjectMounts(t *testing.T) {
	src := []byte(`{"mounts":[{"source":"dotfiles-old","target":"/a","type":"volume"},{"source":"keep","target":"/b","type":"volume"}]}`)
	out, err := patchCacheMounts(src)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct{ Mounts []any }
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Mounts) != 1+len(cacheMounts) || strings.Contains(string(out), "dotfiles-old") || !strings.Contains(string(out), `"keep"`) {
		t.Fatalf("got %s", out)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestFindWorkspace(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	main := filepath.Join(root, "repo")
	os.MkdirAll(filepath.Join(main, "src"), 0o755)
	git(t, main, "init", "-q")
	git(t, main, "commit", "-q", "--allow-empty", "-m", "init")
	nested := filepath.Join(main, ".worktrees", "feature", "x")
	git(t, main, "worktree", "add", "-q", "-b", "feature/x", nested)
	sibling := filepath.Join(root, "sibling")
	git(t, main, "worktree", "add", "-q", "-b", "sib", sibling)
	os.MkdirAll(filepath.Join(nested, "deep"), 0o755)

	check := func(dir, wantWS, wantWT string, wantWarn bool) {
		t.Helper()
		ws, wt, warn, err := findWorkspace(dir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if ws != wantWS || wt != wantWT || (warn != "") != wantWarn {
			t.Fatalf("%s: got %q %q warn=%q", dir, ws, wt, warn)
		}
	}
	check(main, main, "", false)
	check(filepath.Join(main, "src"), main, "", false)
	// git worktree add writes absolute metadata unless --relative-paths
	check(nested, main, ".worktrees/feature/x", true)
	check(filepath.Join(nested, "deep"), main, ".worktrees/feature/x", true)

	// what `wt` (git worktree add --relative-paths) writes
	os.WriteFile(filepath.Join(nested, ".git"), []byte("gitdir: ../../../.git/worktrees/x\n"), 0o644)
	check(nested, main, ".worktrees/feature/x", false)

	if _, _, _, err := findWorkspace(sibling); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("sibling worktree: want error, got %v", err)
	}

	plain := filepath.Join(root, "plain")
	os.MkdirAll(plain, 0o755)
	check(plain, plain, "", false)
}

func TestRunExitsBeforeProjectDiscoveryWithoutDocker(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := run([]string{"--yes"})
	if err == nil || err.Error() != "docker CLI is not installed" {
		t.Fatalf("run() error = %v", err)
	}
}

func TestAllowedActions(t *testing.T) {
	cases := []struct {
		name string
		p    *project
		want []action
	}{
		{"running", runningProject, []action{actShell, actRebuild, actRebuildOnly, actDown}},
		{"stopped", &project{state: containerState{stopped: []string{"a"}}}, []action{actUpShell, actUp, actRebuild, actRebuildOnly, actDown}},
		{"none", noneProject, []action{actUpShell, actUp}},
		{"none, devenv can regenerate", &project{canGen: true}, []action{actUpShell, actUp, actRebuild, actRebuildOnly}},
		{"none, not generated yet", &project{canGen: true, needsGen: true}, []action{actUpShell, actUp}},
	}
	for _, c := range cases {
		if got := allowedActions(c.p); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func writeCompositeFixture(t *testing.T, root, path, data string) {
	t.Helper()
	dest := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFallbackGeneration(t *testing.T) {
	for _, tc := range []struct {
		name      string
		source    bool
		missing   bool
		rebuild   bool
		composite bool
	}{
		{name: "rebuild", source: true, rebuild: true},
		{name: "missing", source: true, missing: true},
		{name: "existing", source: true},
		{name: "no source", rebuild: true},
		{name: "composite workspace", source: true, rebuild: true, composite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dotfiles := filepath.Join(root, "dotfiles")
			workspace := filepath.Join(root, "workspace")
			config := filepath.Join(dotfiles, ".devcontainer/user/devcontainer.json")
			writeCompositeFixture(t, dotfiles, ".devcontainer/user/devcontainer.json", "stale")
			if tc.missing {
				if err := os.Remove(config); err != nil {
					t.Fatal(err)
				}
			}
			if tc.source {
				writeCompositeFixture(t, dotfiles, ".devcontainer/devenv.yaml", "name: fallback\n")
			}
			writeCompositeFixture(t, workspace, "README", "workspace\n")
			if tc.composite {
				writeCompositeFixture(t, workspace, compositeFile, "name: group\nprojects:\n  - path: api\n")
			}
			bin := filepath.Join(root, "bin")
			writeCompositeFixture(t, bin, "docker", "#!/bin/sh\nexit 0\n")
			writeCompositeFixture(t, bin, "devenv", `#!/bin/sh
test "$1" = generate && test "$PWD" = "$DCX_TEST_ROOT" || exit 1
printf 'fresh' > "$DCX_TEST_CONFIG"
`)
			for _, name := range []string{"docker", "devenv"} {
				if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("DOTFILES", dotfiles)
			t.Setenv("DCX_TEST_ROOT", dotfiles)
			t.Setenv("DCX_TEST_CONFIG", config)
			t.Chdir(workspace)
			p, err := resolveProject()
			if err != nil {
				t.Fatal(err)
			}
			fallback := p.configByLabel("fallback")
			if fallback == nil {
				t.Fatal("fallback config missing")
			}
			p.use(fallback)
			if err := p.generate(tc.rebuild); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			want := "stale"
			if tc.source && (tc.rebuild || tc.missing) {
				want = "fresh"
			}
			if string(data) != want || p.workspace != workspace || p.needsGen {
				t.Fatalf("config = %q, workspace = %q, needsGen = %v", data, p.workspace, p.needsGen)
			}
			if tc.composite && fileExists(filepath.Join(workspace, ".devcontainer/devenv.yaml")) {
				t.Fatal("fallback generation composed the workspace")
			}
		})
	}
}

func TestCompositeWorkspaceDiscovery(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeCompositeFixture(t, root, compositeFile, "name: group\nprojects:\n  - path: api\n  - path: ignored\n    enabled: false\n")
	for _, name := range []string{"api", "ignored", "independent"} {
		os.MkdirAll(filepath.Join(root, name, "src"), 0o755)
		git(t, filepath.Join(root, name), "init", "-q")
	}
	for _, tc := range []struct{ dir, workspace, subdir string }{
		{root, root, ""},
		{filepath.Join(root, "api"), root, "api"},
		{filepath.Join(root, "api/src"), root, "api/src"},
		{filepath.Join(root, "ignored"), filepath.Join(root, "ignored"), ""},
		{filepath.Join(root, "independent"), filepath.Join(root, "independent"), ""},
	} {
		ws, sub, _, err := findWorkspace(tc.dir)
		if err != nil || ws != tc.workspace || sub != tc.subdir {
			t.Errorf("%s: got %q %q %v", tc.dir, ws, sub, err)
		}
	}
}

func TestCompositeManifestValidation(t *testing.T) {
	for _, manifest := range []string{
		"name: group\nprojects:\n  - path: ../outside\n",
		"name: group\nprojects:\n  - path: api\n    sparse: [../outside]\n",
		"name: group\nprojects:\n  - path: api\n  - path: api/src\n",
		"name: group\nprojects:\n  - path: api\n    enabld: false\n",
	} {
		root := t.TempDir()
		writeCompositeFixture(t, root, compositeFile, manifest)
		if _, err := loadComposite(root); err == nil {
			t.Fatalf("accepted invalid manifest:\n%s", manifest)
		}
	}
}

func TestComposeWorkspace(t *testing.T) {
	root := t.TempDir()
	writeCompositeFixture(t, root, "front end/.devcontainer/devenv.yaml", `name: frontend
modules: [mise, node]
forwardPorts: [3000]
remoteEnv:
  - name: TOKEN
    value: "${localEnv:TOKEN}"
plugins:
  vscode: [one]
postCreateCommand:
  - cmd: npm ci
    workingDirectory: .
`)
	writeCompositeFixture(t, root, "api/.devcontainer/devenv.yaml", `name: api
modules: [mise, scala]
forwardPorts: [3000, 8080]
remoteEnv:
  - name: TOKEN
    value: "${localEnv:TOKEN}"
plugins:
  vscode: [one, two]
postCreateCommand:
  - cmd: echo api
    workingDirectory: server
`)
	disabled := false
	writeCompositeFixture(t, root, "platform/README.md", "no devcontainer configuration\n")
	cfg := &compositeConfig{Name: "group", Projects: []compositeProject{
		{Path: "front end"}, {Path: "api"}, {Path: "platform"},
		{Path: "missing", Repo: "must-not-clone", Enabled: &disabled},
	}}
	data, err := composeWorkspace(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Name              string
		Modules           []string
		Ports             []int `yaml:"forwardPorts"`
		RemoteEnv         []any `yaml:"remoteEnv"`
		Plugins           map[string][]string
		PostCreateCommand []struct {
			Cmd string
			WD  string `yaml:"workingDirectory"`
		} `yaml:"postCreateCommand"`
	}
	if err := yaml.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "group" || !slices.Equal(got.Modules, []string{"mise", "node", "scala"}) ||
		!slices.Equal(got.Ports, []int{3000, 8080}) || len(got.RemoteEnv) != 1 ||
		!slices.Equal(got.Plugins["vscode"], []string{"one", "two"}) ||
		len(got.PostCreateCommand) != 2 || got.PostCreateCommand[0].WD != "'front end'" ||
		got.PostCreateCommand[1].WD != "'api/server'" {
		t.Fatalf("unexpected composite:\n%s", data)
	}
	again, err := composeWorkspace(root, cfg)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatalf("unstable composition: %v\n%s", err, again)
	}
}

func TestCompositeConflicts(t *testing.T) {
	for _, tc := range []struct{ first, second, want string }{
		{"remoteEnv: [{name: TOKEN, value: a}]", "remoteEnv: [{name: TOKEN, value: b}]", "remoteEnv"},
		{"features: {example: {version: one}}", "features: {example: {version: two}}", "features.example.version"},
		{"runArgs: [--shm-size=1g]", "runArgs: [--shm-size=2g]", "runArgs"},
	} {
		root := t.TempDir()
		writeCompositeFixture(t, root, "a/.devcontainer/devenv.yaml", "name: a\n"+tc.first+"\n")
		writeCompositeFixture(t, root, "b/.devcontainer/devenv.yaml", "name: b\n"+tc.second+"\n")
		_, err := composeWorkspace(root, &compositeConfig{Name: "group", Projects: []compositeProject{{Path: "a"}, {Path: "b"}}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want conflict in %s, got %v", tc.want, err)
		}
	}
}

func TestCompositeSparseCloneAndExistingCheckout(t *testing.T) {
	source := t.TempDir()
	writeCompositeFixture(t, source, ".devcontainer/devenv.yaml", "name: source\nmodules: [mise]\n")
	writeCompositeFixture(t, source, ".devcontainer/escapehatch.json", `{"remoteEnv":{"PATH":"/tools:${containerEnv:PATH}"}}`)
	writeCompositeFixture(t, source, "keep/file", "keep\n")
	writeCompositeFixture(t, source, "omit/file", "omit\n")
	git(t, source, "init", "-q")
	git(t, source, "add", ".")
	git(t, source, "commit", "-qm", "fixture")
	bin := t.TempDir()
	writeCompositeFixture(t, bin, "gh", `#!/bin/sh
test "$1" = repo && test "$2" = clone && test "$3" = example/grid || exit 1
test "$GH_PROMPT_DISABLED" = 1 && test "$GIT_TERMINAL_PROMPT" = 0 || exit 1
dest=$4
shift 4
if [ "$#" -gt 0 ]; then
  test "$1" = -- || exit 1
  shift
fi
exec git clone "$@" -- "$DCX_TEST_REPO" "$dest"
`)
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DCX_TEST_REPO", source)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	writeCompositeFixture(t, root, compositeFile, "name: group\nprojects:\n  - path: api\n    repo: example/grid\n    sparse: [keep]\n")
	p := compositeProject{Path: "api", Repo: "example/grid", Sparse: []string{"keep"}}
	workspace := &project{workspace: root}
	if err := workspace.compose(); err != nil {
		t.Fatal(err)
	}
	if env, ok := workspace.overrides["remoteEnv"].(map[string]any); !ok || env["PATH"] != "/tools:${containerEnv:PATH}" {
		t.Fatalf("new clone's overrides were lost: %v", workspace.overrides)
	}

	for _, path := range []string{"api/keep/file", "api/.devcontainer/devenv.yaml"} {
		if !fileExists(filepath.Join(root, path)) {
			t.Fatalf("missing sparse file %s", path)
		}
	}
	if fileExists(filepath.Join(root, "api/omit/file")) {
		t.Fatal("sparse clone included omitted directory")
	}
	full := p
	full.Path, full.Sparse = "full", nil
	if err := checkoutComposite(root, full); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(root, "full/omit/file")) {
		t.Fatal("full clone omitted a directory")
	}
	writeCompositeFixture(t, root, "api/keep/file", "local change\n")
	p.Repo, p.Sparse = "does-not-exist", []string{"omit"}
	if err := checkoutComposite(root, p); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "api/keep/file"))
	if string(data) != "local change\n" || fileExists(filepath.Join(root, "api/omit/file")) {
		t.Fatal("existing checkout changed")
	}
}

func TestCompositeRejectsUnsafeCheckoutAndOverrides(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "api")); err != nil {
		t.Fatal(err)
	}
	if err := checkoutComposite(root, compositeProject{Path: "api"}); err == nil {
		t.Fatal("accepted a checkout outside the workspace")
	}
	writeCompositeFixture(t, root, "other/.devcontainer/devenv.yaml", "name: other\n")
	writeCompositeFixture(t, root, "other/.devcontainer/escapehatch.json", `{"image":"different"}`)
	cfg := &compositeConfig{Projects: []compositeProject{{Path: "other"}}}
	if _, err := readCompositeOverrides(root, cfg); err == nil || !strings.Contains(err.Error(), `"image"`) {
		t.Fatalf("want an explicit unsupported image error, got %v", err)
	}
	if err := checkoutComposite(root, compositeProject{Path: "missing"}); err == nil {
		t.Fatal("silently ignored missing enabled project")
	}
}

func TestCompositeGenerationPreservesRootSource(t *testing.T) {
	root := t.TempDir()
	writeCompositeFixture(t, root, compositeFile, "name: group\nprojects:\n  - path: api\n")
	writeCompositeFixture(t, root, "api/.devcontainer/devenv.yaml", "name: api\nmodules: [mise]\n")
	writeCompositeFixture(t, root, ".devcontainer/devenv.yaml", "name: hand-written\n")
	p := &project{workspace: root, composite: true, canGen: true}
	if err := p.compose(); err == nil {
		t.Fatal("overwrote hand-written root config")
	}
	data, _ := os.ReadFile(filepath.Join(root, ".devcontainer/devenv.yaml"))
	if string(data) != "name: hand-written\n" {
		t.Fatal("root config changed")
	}
	if err := os.Remove(filepath.Join(root, ".devcontainer/devenv.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := p.compose(); err != nil || !p.needsGen {
		t.Fatalf("composition did not require generation: %v", err)
	}
	p.needsGen = false
	if err := p.compose(); err != nil || p.needsGen {
		t.Fatalf("unchanged composition required regeneration: %v", err)
	}
	writeCompositeFixture(t, root, "api/.devcontainer/devenv.yaml", "name: api\nmodules: [mise, scala]\n")
	if err := p.compose(); err != nil || !p.needsGen {
		t.Fatalf("changed child source did not require generation: %v", err)
	}
}

func TestSetupPlaywrightOptIn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		exit    string
	}{
		{"default", false, "0"},
		{"enabled", true, "0"},
		{"failure", true, "17"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeCompositeFixture(t, root, "docker", "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$DCX_TEST_ARGS\"\nexit \"$DCX_TEST_EXIT\"\n")
			if err := os.Chmod(filepath.Join(root, "docker"), 0o755); err != nil {
				t.Fatal(err)
			}
			capture := filepath.Join(root, "args")
			t.Setenv("PATH", root)
			t.Setenv("DCX_TEST_ARGS", capture)
			t.Setenv("DCX_TEST_EXIT", tc.exit)
			var output bytes.Buffer
			err := setupPlaywright(ui.NewPlain(&output), &project{workspace: "/host/group"},
				&options{playwright: tc.enabled}, "container-id")
			if (err != nil) != (tc.exit != "0") {
				t.Fatalf("unexpected setup result: %v", err)
			}
			data, readErr := os.ReadFile(capture)
			if !tc.enabled {
				if !os.IsNotExist(readErr) {
					t.Fatal("default setup invoked docker")
				}
				return
			}
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !strings.HasPrefix(string(data), "exec\n--user\nvscode\n--workdir\n/workspaces/group\ncontainer-id\nbash\n-lc\n") {
				t.Fatalf("setup ran in the wrong context:\n%s", data)
			}
		})
	}
}

func TestCompositeDevenvGeneration(t *testing.T) {
	if _, err := exec.LookPath("devenv"); err != nil {
		t.Skip("devenv CLI not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	writeCompositeFixture(t, root, compositeFile, "name: group\nprojects:\n  - path: api\n  - path: platform\n")
	writeCompositeFixture(t, root, "platform/README.md", "no devcontainer configuration\n")
	writeCompositeFixture(t, root, "api/.devcontainer/devenv.yaml", `name: api
modules: [mise]
forwardPorts: [8080]
postCreateCommand:
  - cmd: echo ready
    workingDirectory: .
`)
	writeCompositeFixture(t, root, "api/.devcontainer/escapehatch.json", `{
  "remoteEnv": {"PATH": "/home/vscode/.local/share/mise/shims:/home/vscode/.local/bin:${containerEnv:PATH}"},
  "customizations": {"vscode": {"settings": {
    "cucumber.features": ["e2e-tests/features/**/*.feature"],
    "cucumber.glue": ["e2e-tests/steps/**/*.ts"]
  }}}
}`)
	p := &project{
		workspace: root, composite: true, canGen: true,
		config: filepath.Join(root, ".devcontainer/user/devcontainer.json"),
	}
	if err := p.generate(false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p.config)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Name              string
		PostCreateCommand string
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "group" || !strings.Contains(cfg.PostCreateCommand, "cd 'api' && echo ready") {
		t.Fatalf("child command missing from generated config:\n%s", data)
	}
	for _, variant := range []string{"shared", "user"} {
		path := filepath.Join(root, ".devcontainer", variant, "devcontainer.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var generated struct {
			RemoteEnv      map[string]string
			Customizations struct {
				Vscode struct {
					Extensions []string
					Settings   map[string][]string
				}
			}
		}
		if err := json.Unmarshal(data, &generated); err != nil {
			t.Fatal(err)
		}
		if generated.RemoteEnv["PATH"] != "/home/vscode/.local/share/mise/shims:/home/vscode/.local/bin:${containerEnv:PATH}" ||
			!slices.Equal(generated.Customizations.Vscode.Settings["cucumber.glue"], []string{"e2e-tests/steps/**/*.ts"}) ||
			len(generated.Customizations.Vscode.Extensions) == 0 {
			t.Fatalf("%s lost escape hatch values or generated extensions:\n%s", variant, data)
		}
	}
}

func TestCompositeOverrideConflicts(t *testing.T) {
	root := t.TempDir()
	writeCompositeFixture(t, root, "a/.devcontainer/escapehatch.json", `{"remoteEnv":{"PATH":"/one"}}`)
	writeCompositeFixture(t, root, "b/.devcontainer/escapehatch.json", `{"remoteEnv":{"PATH":"/two"}}`)
	cfg := &compositeConfig{Projects: []compositeProject{{Path: "a"}, {Path: "b"}}}
	if _, err := readCompositeOverrides(root, cfg); err == nil || !strings.Contains(err.Error(), "remoteEnv.PATH") {
		t.Fatalf("want conflicting PATH error, got %v", err)
	}
	disabled := false
	cfg.Projects[1].Enabled = &disabled
	if _, err := readCompositeOverrides(root, cfg); err != nil {
		t.Fatalf("disabled child's override was not skipped: %v", err)
	}
}
