package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"

	"github.com/AWare/dcx/internal/ui"
)

func dcfSSHArgs(mode launchChoice, shellArgs []string) ([]string, error) {
	var args []string
	switch mode {
	case launchSSH:
	case launchChrome:
		args = append(args, "--chrome")
	case launchPorts:
		if len(shellArgs) > 0 {
			return nil, errors.New("shell arguments cannot be used with SSH port forwarding")
		}
		args = append(args, "--forward-ports")
	default:
		return nil, errors.New("unknown SSH workflow")
	}
	if mode != launchPorts && len(shellArgs) > 0 {
		args = append(args, "--")
		args = append(args, shellArgs...)
	}
	return args, nil
}

func fishSSHArgs(args []string) []string {
	return append([]string{"-c", "dcf-ssh $argv", "--"}, args...)
}

func runSSHWorkflow(p *project, o *options, mode launchChoice, shellArgs []string) error {
	args, err := dcfSSHArgs(mode, shellArgs)
	if err != nil {
		return err
	}
	if len(p.state.running) != 1 {
		return errors.New("SSH workflows require exactly one running devcontainer")
	}
	info, err := inspect(p.state.running[0])
	if err != nil {
		return err
	}
	workdir, err := info.workspaceFolder(p.workspace)
	if err != nil {
		return err
	}
	if p.worktree != "" && !o.root {
		workdir = path.Join(workdir, filepath.ToSlash(p.worktree))
	}
	fish, err := exec.LookPath("fish")
	if err != nil {
		return errors.New("fish is required to run the dcf-ssh workflow")
	}
	var bridge *browserBridge
	if mode != launchPorts {
		bridge, err = startBrowserBridge(p.state.running[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, browserWarning(err))
		}
		if bridge != nil {
			defer bridge.stop()
		}
	}
	cmd := exec.Command(fish, fishSSHArgs(args)...)
	cmd.Dir = p.workspace
	cmd.Env = append(os.Environ(),
		"DCX_WORKSPACE="+p.workspace,
		"DCX_CONFIG="+p.config,
		"DCX_WORKDIR="+workdir,
		"DCX_FORWARD_GH="+boolEnv(o.gh),
		"DCX_SHELL="+o.shell,
	)
	cmd.Env = append(cmd.Env, bridge.env()...)
	for _, key := range forwardedKeys {
		cmd.Env = append(cmd.Env, "DCX_FORWARD_"+key+"="+boolEnv(o.forwardKey[key]))
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return ui.ExitErr(cmd.Run())
}

func boolEnv(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
