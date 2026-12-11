package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "__browser-agent":
			if err := runBrowserAgent(); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "__host-open":
			if err := runHostOpen(os.Args[2:]); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestBrowserURLValidation(t *testing.T) {
	for _, raw := range []string{
		"https://github.com/AWare/dotfiles/pull/21?x=a%26b#discussion",
		"http://localhost:8080/path",
		"https://example.com/?q=$(touch%20/tmp/nope)",
	} {
		if !validBrowserURL(raw) {
			t.Errorf("rejected %q", raw)
		}
	}
	for _, raw := range []string{
		"file:///etc/passwd", "javascript:alert(1)", "-a", "https://",
		"https://user:password@example.com", "https://example.com/\nheader",
	} {
		if validBrowserURL(raw) {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestBrowserBridge(t *testing.T) {
	opened := make(chan string, 10)
	bridge, err := startBrowserAgent(exec.Command(os.Args[0], "__browser-agent"), func(url string) error {
		opened <- url
		if strings.Contains(url, "/fail") {
			return errors.New("browser unavailable")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.stop)
	if !slices.Contains(bridge.env(), "GH_BROWSER="+bridge.bin+"/host-open") {
		t.Fatal("missing GitHub browser environment")
	}
	raw := "https://example.com/path?state=a%26b&code=x%2By#fragment"
	for _, name := range []string{"host-open", "xdg-open", "open"} {
		if out, err := exec.Command(filepath.Join(bridge.bin, name), raw).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		select {
		case got := <-opened:
			if got != raw {
				t.Fatalf("URL changed: %q", got)
			}
		case <-time.After(time.Second):
			t.Fatal("browser was not invoked")
		}
	}
	for _, args := range [][]string{
		nil, {"https://example.com", "extra"}, {"file:///etc/passwd"}, {"https://example.com/fail"},
	} {
		if err := exec.Command(filepath.Join(bridge.bin, "host-open"), args...).Run(); err == nil {
			t.Fatalf("expected failure for %v", args)
		}
	}
	select {
	case got := <-opened:
		if got != "https://example.com/fail" {
			t.Fatalf("invalid URL reached opener: %s", got)
		}
	case <-time.After(time.Second):
		t.Fatal("failing opener was not invoked")
	}
	select {
	case got := <-opened:
		t.Fatalf("unexpected browser invocation: %s", got)
	default:
	}

	data, err := os.ReadFile(filepath.Join(bridge.bin, "host-open"))
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`__host-open '([^']+)' '([^']+)'`).FindSubmatch(data)
	if len(match) != 3 {
		t.Fatalf("unexpected host-open wrapper: %s", data)
	}
	endpoint, token := match[1], match[2]
	client := &http.Client{Timeout: 2 * time.Second}
	for _, tc := range []struct {
		method, path, auth, body string
		status                   int
	}{
		{"POST", "", "", `{"url":"https://example.com"}`, 403},
		{"POST", "", "wrong", `{"url":"https://example.com"}`, 403},
		{"GET", "", string(token), "", 501},
		{"POST", "/missing", string(token), `{}`, 404},
		{"POST", "", string(token), `not json`, 400},
		{"POST", "", string(token), `{"url":42}`, 400},
		{"POST", "", string(token), strings.Repeat("a", 16385), 400},
	} {
		req, _ := http.NewRequest(tc.method, string(endpoint)+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tc.auth)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, response.StatusCode, tc.status)
		}
	}
	other, err := startBrowserAgent(exec.Command(os.Args[0], "__browser-agent"), func(string) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.stop)
	if bridge.bin == other.bin {
		t.Fatal("sessions share a directory")
	}
	bridge.stop()
	bridge.stop()
	if _, err := os.Stat(bridge.bin); !os.IsNotExist(err) {
		t.Fatalf("session directory survived shutdown: %v", err)
	}
	if response, err := client.Post(string(endpoint), "application/json", strings.NewReader("{}")); err == nil {
		response.Body.Close()
		t.Fatal("helper still responding after shutdown")
	}
	if out, err := exec.Command(filepath.Join(other.bin, "host-open"), raw).CombinedOutput(); err != nil {
		t.Fatalf("stopping one session broke another: %v: %s", err, out)
	}
}

func TestBrowserAgentStartupFailure(t *testing.T) {
	_, err := startBrowserAgent(exec.Command("sh", "-c", "exit 1"), func(string) error {
		t.Fatal("unexpected browser invocation")
		return nil
	})
	if err == nil {
		t.Fatal("expected startup failure")
	}
}
