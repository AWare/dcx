package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/AWare/dcx/internal/ui"
	"github.com/charmbracelet/huh"
)

type portTunnel struct {
	Container string
	Directory string
	RemoteDir string
	Ports     []string
}

var sshMasterPID = regexp.MustCompile(`\bpid=(\d+)\b`)

func portTunnelFile(workspace, config string) (string, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		state = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(state) {
		return "", errors.New("XDG_STATE_HOME must be an absolute path")
	}
	key := sha256.Sum256([]byte(workspace + "\x00" + config))
	return filepath.Join(state, "dcx", "ports", fmt.Sprintf("%x.json", key)), nil
}

func readPortTunnel(workspace, config string) (*portTunnel, string, error) {
	file, err := portTunnelFile(workspace, config)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, file, nil
	}
	if err != nil {
		return nil, file, err
	}
	var tunnel portTunnel
	if err := json.Unmarshal(data, &tunnel); err != nil {
		return nil, file, fmt.Errorf("reading port tunnel state: %w", err)
	}
	if filepath.Dir(tunnel.Directory) != filepath.Dir(file) ||
		!strings.HasPrefix(filepath.Base(tunnel.Directory), "tunnel-") ||
		tunnel.RemoteDir != "/tmp/dcf-ssh-"+filepath.Base(tunnel.Directory) ||
		tunnel.Container == "" {
		return nil, file, errors.New("invalid port tunnel state")
	}
	return &tunnel, file, nil
}

func portTunnelStatus(workspace, config string) (bool, []string, string) {
	tunnel, _, err := readPortTunnel(workspace, config)
	if err != nil || tunnel == nil {
		return false, nil, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	socket := filepath.Join(tunnel.Directory, "control")
	out, err := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-S", socket, "-O", "check",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=1", "dcf-ssh").CombinedOutput()
	if err != nil {
		return false, nil, ""
	}
	pid := ""
	if match := sshMasterPID.FindSubmatch(out); match != nil {
		pid = string(match[1])
	}
	if data, err := os.ReadFile(filepath.Join(tunnel.Directory, "ports")); err == nil {
		var labels []string
		for _, mapping := range strings.Fields(string(data)) {
			host, container, ok := strings.Cut(mapping, ":")
			if ok {
				labels = append(labels, "127.0.0.1:"+host+" -> "+container)
			}
		}
		if len(labels) > 0 {
			return true, labels, pid
		}
	}
	return true, tunnel.Ports, pid
}

func stopPortTunnel(u *ui.UI, workspace, config string) error {
	tunnel, file, err := readPortTunnel(workspace, config)
	if err != nil || tunnel == nil {
		return err
	}
	args := []string{"-F", "/dev/null", "-S", filepath.Join(tunnel.Directory, "control"), "-O", "exit", "dcf-ssh"}
	exec.Command("ssh", args...).Run()
	session := &sshSession{container: tunnel.Container, directory: tunnel.Directory, remoteDir: tunnel.RemoteDir}
	if err := session.cleanupRemote(); err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	if err := os.RemoveAll(tunnel.Directory); err != nil {
		return err
	}
	u.OK("stopped port forwarding")
	return nil
}

func startPortTunnel(u *ui.UI, p *project, container string, ports []string) error {
	if len(ports) == 0 {
		return nil
	}
	if active, _, _ := portTunnelStatus(p.workspace, p.config); active {
		return errors.New("port forwarding is already running (press p to stop it)")
	}
	if err := stopPortTunnel(u, p.workspace, p.config); err != nil {
		return err
	}
	file, err := portTunnelFile(p.workspace, p.config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(file), "tunnel-")
	if err != nil {
		return err
	}
	tunnel := portTunnel{Container: container, Directory: dir,
		RemoteDir: "/tmp/dcf-ssh-" + filepath.Base(dir), Ports: ports}
	data, err := json.Marshal(tunnel)
	if err != nil {
		os.Remove(dir)
		return err
	}
	state, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		os.Remove(dir)
		return err
	}
	if _, err := state.Write(data); err != nil {
		state.Close()
		os.Remove(file)
		os.Remove(dir)
		return err
	}
	if err := state.Close(); err != nil {
		os.Remove(file)
		os.Remove(dir)
		return err
	}
	mappings, err := forwardedPortsAfterStartup(ports)
	if err == nil {
		var session *sshSession
		session, err = newSSHSession(container, dir, tunnel.RemoteDir)
		if err == nil {
			args := session.args()
			for i, mapping := range mappings {
				host, remote, _ := strings.Cut(mapping, ":")
				requested, _, _ := strings.Cut(ports[i], ":")
				if host != requested {
					u.Warn(fmt.Sprintf("host port %s is busy; forwarding on 127.0.0.1:%s instead", requested, host))
				}
				args = append(args, "-L", "127.0.0.1:"+host+":127.0.0.1:"+remote)
				fmt.Printf("Forwarding 127.0.0.1:%s to container port %s\n", host, remote)
			}
			if writeErr := os.WriteFile(filepath.Join(dir, "ports"), []byte(strings.Join(mappings, " ")+"\n"), 0o600); writeErr != nil {
				err = writeErr
			} else {
				args = append(args, "-f", "-N", "-M", "-S", filepath.Join(dir, "control"))
				err = sshCommand(session, args, "")
			}
		}
	}
	if err != nil {
		_ = stopPortTunnel(u, p.workspace, p.config)
		return fmt.Errorf("starting port forwarding: %w", err)
	}
	if active, labels, _ := portTunnelStatus(p.workspace, p.config); active {
		u.OK("port forwarding in background: " + strings.Join(labels, ", ") + " (p to stop)")
		return nil
	}
	_ = stopPortTunnel(u, p.workspace, p.config)
	return errors.New("port forwarding exited before it became ready")
}

func forwardedPortsAfterStartup(ports []string) ([]string, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		mappings, err := forwardedPorts(ports)
		if err != nil {
			return nil, err
		}
		matched := true
		for i, mapping := range mappings {
			host, _, _ := strings.Cut(mapping, ":")
			requested, _, _ := strings.Cut(ports[i], ":")
			if host != requested {
				matched = false
				break
			}
		}
		if matched || time.Now().After(deadline) {
			return mappings, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func togglePortTunnel(u *ui.UI, p *project, o *options) error {
	active, labels, pid := portTunnelStatus(p.workspace, p.config)
	tunnel, _, err := readPortTunnel(p.workspace, p.config)
	if err != nil {
		return err
	}
	if p.state.err != nil {
		return p.state.err
	}
	if !active && tunnel != nil {
		if err := stopPortTunnel(u, p.workspace, p.config); err != nil {
			return err
		}
	}
	var current []string
	if active {
		current = slices.Clone(tunnel.Ports)
	}
	ports := slices.Clone(current)
	if len(o.extra) > 0 {
		for _, port := range o.extra {
			if index := slices.Index(ports, port); index >= 0 {
				ports = slices.Delete(ports, index, index+1)
			} else {
				ports = append(ports, port)
			}
		}
	} else if ui.Interactive() && !o.yes {
		available := configuredPorts(p.config)
		for _, port := range current {
			if !slices.Contains(available, port) {
				available = append(available, port)
			}
		}
		var custom string
		if len(available) > 0 {
			ports, err = choosePorts(available, current, pid)
			if err != nil {
				return err
			}
			if index := slices.Index(ports, "+"); index >= 0 {
				ports = slices.Delete(ports, index, index+1)
				if err := ui.Run(ui.Form(huh.NewGroup(huh.NewInput().
					Title("New port (or host:container)").Value(&custom)))); err != nil {
					return err
				}
			}
		} else if err := ui.Run(ui.Form(huh.NewGroup(huh.NewInput().
			Title("Port (or host:container)").Value(&custom)))); err != nil {
			return err
		}
		if custom != "" {
			ports = append(ports, custom)
		}
	} else if len(o.extra) == 0 {
		u.Line("  ports: " + portSummary(active, labels) + " (use dcx --ports 1234 to toggle one)")
		return nil
	}
	for _, port := range ports {
		host, container, mapped := strings.Cut(port, ":")
		if !mapped {
			container = host
		}
		if !validPort(host) || !validPort(container) {
			return fmt.Errorf("invalid port %q (use a number or host:container)", port)
		}
	}
	before, after := slices.Clone(current), slices.Clone(ports)
	slices.Sort(before)
	slices.Sort(after)
	if slices.Equal(before, after) {
		u.Line("  ports unchanged: " + portSummary(active, labels))
		return nil
	}
	if len(ports) > 0 && len(p.state.running) != 1 {
		return errors.New("starting port forwarding requires one running devcontainer")
	}
	if active {
		if err := stopPortTunnel(u, p.workspace, p.config); err != nil {
			return err
		}
	}
	if len(ports) == 0 {
		u.Line("  ports: none")
		return nil
	}
	if err := startPortTunnel(u, p, p.state.running[0], ports); err != nil {
		if active {
			if restoreErr := startPortTunnel(u, p, p.state.running[0], current); restoreErr != nil {
				return fmt.Errorf("updating port forwarding: %w; restoring old ports: %v", err, restoreErr)
			}
		}
		return fmt.Errorf("updating port forwarding: %w", err)
	}
	return nil
}

func portOptions(available, current, selected []string, pid string) []huh.Option[string] {
	choices := make([]huh.Option[string], 0, len(available))
	for _, port := range available {
		label := port
		switch {
		case slices.Contains(current, port):
			if pid == "" {
				label += " (pid unavailable)"
			} else {
				label += " (pid " + pid + ")"
			}
		case slices.Contains(selected, port):
			label += " (...)"
		}
		choices = append(choices, huh.NewOption(label, port).Selected(slices.Contains(selected, port)))
	}
	return choices
}

func portSummary(active bool, labels []string) string {
	if !active {
		return "none"
	}
	return strings.Join(labels, ", ")
}
