package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

func TestPortsAreNotForwardedByDefault(t *testing.T) {
	config := filepath.Join(t.TempDir(), "devcontainer.json")
	if err := os.WriteFile(config, []byte(`{"forwardPorts":[1234]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	o := &options{forwardKey: make(map[string]bool)}
	o.applyDefaults(&project{config: config})
	if len(o.ports) != 0 {
		t.Fatalf("default ports = %v, want none", o.ports)
	}
}

func TestForwardedPortsWaitForStartupPort(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	go func() {
		time.Sleep(150 * time.Millisecond)
		listener.Close()
	}()
	defer listener.Close()
	mappings, err := forwardedPortsAfterStartup([]string{port + ":3000"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mappings) != 1 || mappings[0] != port+":3000" {
		t.Fatalf("forwarded ports after startup = %v, want %s:3000", mappings, port)
	}
}

func TestManagedPortTunnel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	ssh := `#!/bin/sh
socket=
while [ "$#" -gt 0 ]; do
  if [ "$1" = -S ]; then socket=$2; fi
  if [ "$1" = -O ]; then action=$2; fi
  shift
done
case "$action" in
  check) test -e "$socket" || exit 1; echo 'Master running (pid=4567)' >&2 ;;
  exit) rm -f "$socket" ;;
  *) touch "$socket" ;;
esac
`
	docker := `#!/bin/sh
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
	for name, script := range map[string]string{"docker": docker, "ssh": ssh, "ssh-keygen": keygen} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := &project{workspace: dir, config: filepath.Join(dir, "devcontainer.json"),
		state: containerState{running: []string{"container"}}}
	var output bytes.Buffer
	u := ui.NewPlain(&output)
	if err := startPortTunnel(u, p, "container", []string{"1234"}); err != nil {
		t.Fatal(err)
	}
	if active, ports, pid := portTunnelStatus(p.workspace, p.config); !active || pid != "4567" ||
		len(ports) != 1 || ports[0] != "127.0.0.1:1234 -> 1234" {
		t.Fatalf("tunnel status = %t, %v, pid %s", active, ports, pid)
	}
	if err := togglePortTunnel(u, p, &options{extra: []string{"5678"}}); err != nil {
		t.Fatal(err)
	}
	if active, ports, _ := portTunnelStatus(p.workspace, p.config); !active ||
		len(ports) != 2 || ports[0] != "127.0.0.1:1234 -> 1234" ||
		ports[1] != "127.0.0.1:5678 -> 5678" {
		t.Fatalf("tunnel after toggling one port = %t, %v", active, ports)
	}
	if err := togglePortTunnel(u, p, &options{extra: []string{"1234"}}); err != nil {
		t.Fatal(err)
	}
	if active, ports, _ := portTunnelStatus(p.workspace, p.config); !active ||
		len(ports) != 1 || ports[0] != "127.0.0.1:5678 -> 5678" {
		t.Fatalf("tunnel after disabling one port = %t, %v", active, ports)
	}
	p.state = containerState{}
	if err := togglePortTunnel(u, p, &options{extra: []string{"5678"}}); err != nil {
		t.Fatal(err)
	}
	if active, _, _ := portTunnelStatus(p.workspace, p.config); active {
		t.Fatal("tunnel remained active after stopping it")
	}
	if !strings.Contains(output.String(), "port forwarding in background") ||
		!strings.Contains(output.String(), "stopped port forwarding") {
		t.Fatalf("missing tunnel status: %s", output.String())
	}
}

func TestPortOptionsShowLivePIDAndPendingSelection(t *testing.T) {
	available := []string{"1234", "5678", "9000"}
	current := []string{"1234"}
	selected := []string{"1234"}
	labels := portOptions(available, current, selected, "4567")
	if labels[0].Key != "1234 (pid 4567)" || labels[1].Key != "5678" {
		t.Fatalf("initial port labels = %v", labels)
	}
	selected = append(selected, "5678")
	labels = portOptions(available, current, selected, "4567")
	if labels[0].Key != "1234 (pid 4567)" || labels[1].Key != "5678 (...)" ||
		labels[2].Key != "9000" {
		t.Fatalf("pending port labels = %v", labels)
	}
	selected = []string{"5678"}
	labels = portOptions(available, current, selected, "4567")
	if labels[0].Key != "1234 (pid 4567)" || labels[1].Key != "5678 (...)" {
		t.Fatalf("unticked active port labels = %v", labels)
	}
}

func TestPortTunnelRejectsUnsafeState(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	file, err := portTunnelFile(dir, "config")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"Container":"container","Directory":"/","RemoteDir":"/tmp/dcf-ssh-.."}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stopPortTunnel(ui.NewPlain(&bytes.Buffer{}), dir, "config"); err == nil {
		t.Fatal("unsafe port tunnel state must not be used for cleanup")
	}
}
