package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed browser.py
var browserAgent string

type browserBridge struct {
	bin  string
	stop func()
}

func startBrowserBridge(container string) (*browserBridge, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	cmd := exec.Command("docker", "exec", "-i", "--user", "vscode", container,
		"python3", "-u", "-c", browserAgent)
	return startBrowserAgent(cmd, func(rawURL string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "/usr/bin/open", "-a", "Firefox", rawURL).Run()
	})
}

func validBrowserURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		u.Hostname() != "" && u.User == nil && !strings.ContainsAny(raw, "\r\n\x00")
}

func startBrowserAgent(cmd *exec.Cmd, open func(string) error) (*browserBridge, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			// EOF stops the container helper too; killing docker exec alone does not.
			input.Close()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				cmd.Process.Kill()
				<-done
			}
		})
	}
	ready := make(chan string, 1)
	go func() {
		decoder := json.NewDecoder(output)
		var hello struct{ Bin string }
		if decoder.Decode(&hello) != nil {
			ready <- ""
			return
		}
		ready <- hello.Bin
		encoder := json.NewEncoder(input)
		for {
			var request struct{ URL string }
			if decoder.Decode(&request) != nil {
				return
			}
			ok := validBrowserURL(request.URL) && open(request.URL) == nil
			if encoder.Encode(struct {
				OK bool `json:"ok"`
			}{ok}) != nil {
				return
			}
		}
	}()
	select {
	case bin := <-ready:
		if !strings.HasPrefix(bin, "/tmp/dcx-browser-") || strings.ContainsAny(bin, " \r\n:") {
			stop()
			return nil, errors.New("browser helper did not start")
		}
		return &browserBridge{bin: bin, stop: stop}, nil
	case <-time.After(10 * time.Second):
		stop()
		return nil, errors.New("browser helper startup timed out")
	}
}

func (b *browserBridge) env() []string {
	if b == nil {
		return nil
	}
	return []string{
		"DCX_BROWSER_BIN=" + b.bin,
		"BROWSER=" + b.bin + "/host-open",
		"GH_BROWSER=" + b.bin + "/host-open",
	}
}

func browserWarning(err error) string {
	return fmt.Sprintf("Host Firefox bridge unavailable: %v", err)
}
