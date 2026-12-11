package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSSHCommandQuoting(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "unexpected")
	values := []string{"simple", "space here", "it's quoted", "$(touch " + marker + ")", ""}
	command := "printf '%s\\n' " + shellCommand(values)
	out, err := exec.Command("sh", "-c", command).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); !slices.Equal(got, values) {
		t.Fatalf("quoted arguments = %q, want %q", got, values)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("shell evaluated quoted argument: %v", err)
	}
}

func TestSSHWorkflowWithoutHostPythonOrFish(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace's project")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_WORKSPACE", workspace)
	t.Setenv("SSH_ARGS", filepath.Join(dir, "ssh-args"))
	docker := `#!/bin/sh
if [ "$1" = inspect ]; then
  printf '[{"Mounts":[{"Source":"%s","Destination":"/workspaces/project"}]}]\n' "$TEST_WORKSPACE"
fi
case "$*" in
  *"nc -z 127.0.0.1 "*) exit 1 ;;
esac
exit 0
`
	keygen := `#!/bin/sh
while [ "$#" -gt 0 ]; do
  if [ "$1" = -f ]; then
    touch "$2" "$2.pub"
    exit 0
  fi
  shift
done
exit 1
`
	ssh := `#!/bin/sh
printf '%s\n' "$@" > "$SSH_ARGS"
`
	for name, script := range map[string]string{"docker": docker, "ssh-keygen": keygen, "ssh": ssh} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := &project{workspace: workspace, state: containerState{running: []string{"container"}}}
	o := &options{shell: "bash", forwardKey: map[string]bool{}}
	if err := runSSHWorkflow(p, o, launchSSH, []string{"-c", "printf 'hello world'"}, ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(os.Getenv("SSH_ARGS"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if !slices.Contains(args, "-tt") || !slices.Contains(args, "vscode@dcf-ssh") ||
		!strings.Contains(args[len(args)-1], "cd '/workspaces/project' && exec 'env'") ||
		!strings.Contains(args[len(args)-1], "'bash' '-l' '-c' 'printf '\\''hello world'\\'''") {
		t.Fatalf("unexpected SSH arguments: %q", args)
	}

	o.shell = "copilot"
	if err := runSSHWorkflow(p, o, launchSSH, nil, ""); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(os.Getenv("SSH_ARGS"))
	if err != nil {
		t.Fatal(err)
	}
	args = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if !strings.Contains(args[len(args)-1], "mise/shims") || !strings.HasSuffix(args[len(args)-1], "'sh' 'copilot'") {
		t.Fatalf("unexpected copilot SSH arguments: %q", args)
	}
}

func TestForwardedPortsFallbackAndValidation(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	busy := listener.Addr().(*net.TCPAddr).Port
	mappings, err := forwardedPorts([]string{strconv.Itoa(busy) + ":3000", "8080:3001"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(mappings[0], strconv.Itoa(busy)+":") ||
		!strings.HasSuffix(mappings[0], ":3000") || !strings.HasSuffix(mappings[1], ":3001") {
		t.Fatalf("unexpected port mappings: %v", mappings)
	}
	if _, err := forwardedPorts([]string{"8080:0"}); err == nil {
		t.Fatal("invalid container port accepted")
	}
}
