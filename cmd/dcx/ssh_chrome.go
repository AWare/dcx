package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type chromeSession struct {
	cmd        *exec.Cmd
	url        string
	remotePort int
}

func startChrome(directory string) (*chromeSession, error) {
	binary := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(binary); err != nil {
		home, _ := os.UserHomeDir()
		binary = filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
		if _, err := os.Stat(binary); err != nil {
			return nil, errors.New("Google Chrome was not found")
		}
	}
	conn, err := net.DialTimeout("tcp", "127.0.0.1:9222", 200*time.Millisecond)
	if err == nil {
		conn.Close()
		return nil, errors.New("browser debugging port 9222 is already in use")
	}
	profile := filepath.Join(directory, "chrome-profile")
	if err := os.Mkdir(profile, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.Command(binary, "--remote-debugging-address=127.0.0.1",
		"--remote-debugging-port=9222", "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check")
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	chrome := &chromeSession{cmd: cmd}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		response, err := client.Get("http://127.0.0.1:9222/json/version")
		if err == nil {
			var version struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			err = json.NewDecoder(response.Body).Decode(&version)
			response.Body.Close()
			if err == nil && version.WebSocketDebuggerURL != "" {
				chrome.url = version.WebSocketDebuggerURL
				return chrome, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	chrome.stop()
	return nil, errors.New("Chrome did not publish its CDP endpoint on port 9222")
}

func (c *chromeSession) stop() {
	if c != nil {
		c.cmd.Process.Kill()
		c.cmd.Wait()
	}
}

func (c *chromeSession) forwardedURL() string {
	return strings.Replace(c.url, ":9222/", ":"+strconv.Itoa(c.remotePort)+"/", 1)
}

func (c *chromeSession) setRemotePort(container string, sshPort int) error {
	for range 20 {
		port, err := remoteSSHPort(container)
		if err != nil {
			return err
		}
		if port != sshPort {
			c.remotePort = port
			return nil
		}
	}
	return fmt.Errorf("could not find a separate Chrome forwarding port")
}
