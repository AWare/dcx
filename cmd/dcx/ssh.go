package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/AWare/dcx/internal/ui"
)

type sshSession struct {
	container string
	directory string
	remoteDir string
	port      int
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func shellCommand(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = shellQuote(word)
	}
	return strings.Join(quoted, " ")
}

func remoteSSHPort(container string) (int, error) {
	for range 20 {
		var number [2]byte
		if _, err := rand.Read(number[:]); err != nil {
			return 0, err
		}
		port := 49152 + int(number[0])<<6 + int(number[1])>>2
		if exec.Command("docker", "exec", "--user", "vscode", container,
			"nc", "-z", "127.0.0.1", strconv.Itoa(port)).Run() != nil {
			return port, nil
		}
	}
	return 0, errors.New("could not find a free loopback port in the devcontainer")
}

const sshdSetup = `set -eu
dir=$1
port=$2
mkdir -m 700 "$dir"
cat > "$dir/authorized_keys"
chmod 644 "$dir/authorized_keys"
getent shadow vscode | cut -d: -f2 > "$dir/vscode.password-state"
chmod 600 "$dir/vscode.password-state"
case "$(cat "$dir/vscode.password-state")" in
    '!'*|'*'*)
        password=$(openssl rand -hex 32)
        printf 'vscode:%s\n' "$password" | chpasswd
        unset password
        ;;
    *) rm "$dir/vscode.password-state" ;;
esac
ssh-keygen -q -t ed25519 -N '' -f "$dir/host_key"
mkdir -p /run/sshd
chmod 755 /run/sshd
cat > "$dir/sshd_config" <<EOF
Port $port
ListenAddress 127.0.0.1
HostKey $dir/host_key
PidFile $dir/sshd.pid
AuthorizedKeysFile $dir/authorized_keys
PubkeyAuthentication yes
PasswordAuthentication no
KbdInteractiveAuthentication no
AuthenticationMethods publickey
PermitRootLogin no
AllowUsers vscode
AllowTcpForwarding yes
GatewayPorts no
UsePAM no
StrictModes no
UseDNS no
LogLevel VERBOSE
EOF
chmod 711 "$dir"
/usr/sbin/sshd -t -f "$dir/sshd_config"
/usr/sbin/sshd -f "$dir/sshd_config" -E "$dir/sshd.log"
`

const sshdCleanup = `set -eu
dir=$1
if test -s "$dir/sshd.pid"; then
    kill "$(cat "$dir/sshd.pid")" 2>/dev/null || true
fi
if test -s "$dir/vscode.password-state"; then
    usermod --password "$(cat "$dir/vscode.password-state")" vscode
fi
rm -rf -- "$dir"
`

func newSSHSession(container, directory, remoteDir string) (*sshSession, error) {
	session := &sshSession{container: container, directory: directory, remoteDir: remoteDir}
	if out, err := exec.Command("docker", "exec", "--user", "root", container, "sh", "-c",
		"command -v sshd >/dev/null && command -v nc >/dev/null && command -v ssh-keygen >/dev/null").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("container needs openssh-server, openssh-client and netcat-openbsd: %s: %w", strings.TrimSpace(string(out)), err)
	}
	var err error
	session.port, err = remoteSSHPort(container)
	if err != nil {
		return nil, err
	}
	key := filepath.Join(directory, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("generating SSH key: %s: %w", strings.TrimSpace(string(out)), err)
	}
	public, err := os.Open(key + ".pub")
	if err != nil {
		return nil, err
	}
	defer public.Close()
	cmd := exec.Command("docker", "exec", "--user", "root", "-i", container,
		"sh", "-c", sshdSetup, "sh", remoteDir, strconv.Itoa(session.port))
	cmd.Stdin = public
	if out, err := cmd.CombinedOutput(); err != nil {
		session.cleanupRemote()
		return nil, fmt.Errorf("starting container SSH server: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return session, nil
}

func (s *sshSession) cleanupRemote() error {
	out, err := exec.Command("docker", "exec", "--user", "root", s.container,
		"sh", "-c", sshdCleanup, "sh", s.remoteDir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("restoring container SSH state: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (s *sshSession) args() []string {
	return []string{
		"-F", "/dev/null",
		"-i", filepath.Join(s.directory, "id_ed25519"),
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile=" + filepath.Join(s.directory, "known_hosts"),
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "LogLevel=ERROR",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ProxyCommand=" + shellCommand([]string{"docker", "exec", "-i", "--user", "vscode", s.container, "nc", "127.0.0.1", strconv.Itoa(s.port)}),
		"-p", strconv.Itoa(s.port),
	}
}

func (s *sshSession) log() string {
	out, _ := exec.Command("docker", "exec", "--user", "root", s.container,
		"cat", s.remoteDir+"/sshd.log").Output()
	return string(out)
}

func sshCommand(s *sshSession, args []string, command string) error {
	args = append(args, "vscode@dcf-ssh")
	if command != "" {
		args = append(args, command)
	}
	cmd := exec.Command("ssh", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(os.Interrupt)
	err := cmd.Run()
	signal.Reset(os.Interrupt)
	if err != nil {
		if log := s.log(); log != "" {
			fmt.Fprint(os.Stderr, log)
		}
	}
	return ui.ExitErr(err)
}

func runSSHWorkflow(p *project, o *options, mode launchChoice, shellArgs []string, ghToken string) (runErr error) {
	if mode != launchSSH && mode != launchChrome {
		return errors.New("unknown SSH workflow")
	}
	if len(p.state.running) != 1 {
		return errors.New("SSH workflows require exactly one running devcontainer")
	}
	container := p.state.running[0]
	info, err := inspect(container)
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
	if mode == launchChrome && runtime.GOOS != "darwin" {
		return errors.New("Chrome forwarding requires macOS")
	}
	directory, err := os.MkdirTemp("", "dcx-ssh-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	if err := os.Chmod(directory, 0o700); err != nil {
		return err
	}
	var bridge *browserBridge
	bridge, err = startBrowserBridge(container)
	if err != nil {
		fmt.Fprintln(os.Stderr, browserWarning(err))
	}
	if bridge != nil {
		defer bridge.stop()
	}
	var chrome *chromeSession
	if mode == launchChrome {
		chrome, err = startChrome(directory)
		if err != nil {
			return err
		}
		defer chrome.stop()
	}
	remoteDir := "/tmp/dcf-ssh-" + filepath.Base(directory)
	session, err := newSSHSession(container, directory, remoteDir)
	if err != nil {
		return err
	}
	defer func() {
		if err := session.cleanupRemote(); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}()
	if chrome != nil {
		if err := chrome.setRemotePort(container, session.port); err != nil {
			return err
		}
	}
	sh := o.shell
	if sh == "fish" || sh == "zsh" || sh == "copilot" {
		ok, err := hasShell(container, sh)
		if err != nil {
			return err
		}
		if !ok {
			sh = "bash"
		}
	}
	words := append([]string{"env"}, shellEnv(o, ghToken, false)...)
	words = append(words, bridge.env()...)
	if mode == launchChrome {
		words = append(words, "CHROME_CDP_URL=http://127.0.0.1:"+strconv.Itoa(chrome.remotePort),
			"CHROME_CDP_WS_URL="+chrome.forwardedURL())
	}
	if bridge != nil || sh == "copilot" {
		words = append(words, "sh", "-c", `export PATH="${DCX_BROWSER_BIN:+$DCX_BROWSER_BIN:}$HOME/.local/share/mise/shims:$HOME/.local/bin:$PATH"; exec "$@"`, "sh")
	}
	words = append(words, sh)
	if sh != "copilot" {
		words = append(words, "-l")
	}
	words = append(words, shellArgs...)
	args := append(session.args(), "-tt")
	if mode == launchChrome {
		args = append(args, "-R", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:9222", chrome.remotePort))
	}
	return sshCommand(session, args, "cd "+shellQuote(workdir)+" && exec "+shellCommand(words))
}

func forwardedPorts(ports []string) ([]string, error) {
	var listeners []net.Listener
	defer func() {
		for _, listener := range listeners {
			listener.Close()
		}
	}()
	var mappings []string
	for _, value := range ports {
		host, container, mapped := strings.Cut(value, ":")
		if !mapped {
			container = host
		}
		if !validPort(host) || !validPort(container) {
			return nil, fmt.Errorf("invalid port %q", value)
		}
		listener, err := net.Listen("tcp4", "127.0.0.1:"+host)
		if err != nil {
			listener, err = net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
		}
		listeners = append(listeners, listener)
		mappings = append(mappings, fmt.Sprintf("%d:%s", listener.Addr().(*net.TCPAddr).Port, container))
	}
	return mappings, nil
}
