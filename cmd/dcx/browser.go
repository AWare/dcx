package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

type browserBridge struct {
	bin  string
	stop func()
}

func startBrowserBridge(container string) (*browserBridge, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	cmd := exec.Command("docker", "exec", "-i", "--user", "vscode", container,
		"sh", "-c", `export PATH="$HOME/.local/share/mise/shims:$HOME/.local/bin:$PATH"; exec dcx __browser-agent`)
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

func runBrowserAgent() error {
	var rawToken [32]byte
	if _, err := rand.Read(rawToken[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(rawToken[:])

	directory, err := os.MkdirTemp("/tmp", "dcx-browser-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	endpoint := "http://" + ln.Addr().String() + "/open"

	exe, err := os.Executable()
	if err != nil {
		ln.Close()
		return err
	}
	wrapper := "#!/bin/sh\nexec " + shellQuote(exe) + " __host-open " + shellQuote(endpoint) + " " + shellQuote(token) + ` "$@"` + "\n"
	hostOpenPath := filepath.Join(directory, "host-open")
	if err := os.WriteFile(hostOpenPath, []byte(wrapper), 0o700); err != nil {
		ln.Close()
		return err
	}
	for _, name := range []string{"xdg-open", "open"} {
		if err := os.Symlink("host-open", filepath.Join(directory, name)); err != nil {
			ln.Close()
			return err
		}
	}

	replies := make(chan bool, 1)
	var mu sync.Mutex
	srv := &http.Server{
		ReadTimeout:  20 * time.Second,
		WriteTimeout: 20 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusNotImplemented)
				return
			}
			if r.URL.Path != "/open" {
				http.NotFound(w, r)
				return
			}
			want := "Bearer " + token
			got := r.Header.Get("Authorization")
			if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if r.ContentLength <= 0 || r.ContentLength > 16384 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, 16385))
			if err != nil || len(body) == 0 || len(body) > 16384 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			var req struct {
				URL *string `json:"url"`
			}
			if json.Unmarshal(body, &req) != nil || req.URL == nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}

			mu.Lock()
			defer mu.Unlock()
			line, _ := json.Marshal(struct {
				URL string `json:"url"`
			}{*req.URL})
			if _, err := fmt.Fprintf(os.Stdout, "%s\n", line); err != nil {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			select {
			case ok := <-replies:
				w.Header().Set("Content-Length", "0")
				if ok {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusBadGateway)
				}
			case <-time.After(15 * time.Second):
				http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
			}
		}),
	}

	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var reply struct {
				OK bool `json:"ok"`
			}
			if json.Unmarshal(scanner.Bytes(), &reply) == nil {
				replies <- reply.OK
			}
		}
		srv.Close()
	}()

	hello, _ := json.Marshal(struct {
		Bin string `json:"bin"`
	}{directory})
	if _, err := fmt.Fprintf(os.Stdout, "%s\n", hello); err != nil {
		srv.Close()
		return err
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runHostOpen(args []string) error {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: host-open <http(s)://url>")
		return ui.ExitCode(1)
	}
	body, _ := json.Marshal(struct {
		URL string `json:"url"`
	}{args[2]})
	req, err := http.NewRequest(http.MethodPost, args[0], bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(os.Stderr, "host-open: could not open URL in host Firefox; check the dcx session")
		return ui.ExitCode(1)
	}
	req.Header.Set("Authorization", "Bearer "+args[1])
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "host-open: could not open URL in host Firefox; check the dcx session")
		return ui.ExitCode(1)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fmt.Fprintln(os.Stderr, "host-open: could not open URL in host Firefox; check the dcx session")
		return ui.ExitCode(1)
	}
	return nil
}
