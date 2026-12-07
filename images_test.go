package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

func TestImageAge(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		created string
		days    int
		old     bool
	}{
		{"2026-11-01T00:00:00Z", 31, true},
		{"2026-11-02T00:00:00Z", 30, true},
		{"2026-11-03T00:00:00Z", 0, false},
		{"bad", 0, false},
		{"2026-12-03T00:00:00Z", 0, false},
	} {
		days, old := imageAge(&localImage{Created: tc.created}, now)
		if days != tc.days || old != tc.old {
			t.Errorf("%s: got %d, %t", tc.created, days, old)
		}
	}
}

func TestWarnOldImages(t *testing.T) {
	dir := t.TempDir()
	docker := filepath.Join(dir, "docker")
	config := filepath.Join(dir, "devcontainer.json")
	if err := os.WriteFile(config, []byte(`{"image":"project:latest"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$*" in
  "ps -a -q --filter label=devcontainer.local_folder") echo running stopped ;;
  "inspect running") echo '[{"Name":"/current","Image":"sha256:old","Config":{"Image":"mcr.microsoft.com/devcontainers/base:latest"}}]' ;;
  "inspect stopped") echo '[{"Name":"/aged","Image":"sha256:aged","Config":{"Image":"custom:one"}}]' ;;
  "image ls --format {{.Repository}}:{{.Tag}}") echo "mcr.microsoft.com/devcontainers/base:latest mcr.microsoft.com/devcontainers/python:latest" ;;
  "image inspect mcr.microsoft.com/devcontainers/base:latest") echo '[{"ID":"sha256:new","Created":"2026-12-01T00:00:00Z"}]' ;;
  "image inspect sha256:old") echo '[{"ID":"sha256:old","Created":"2026-10-01T00:00:00Z"}]' ;;
  "image inspect mcr.microsoft.com/devcontainers/python:latest") echo '[{"ID":"sha256:unused","Created":"2026-10-01T00:00:00Z"}]' ;;
  "image inspect custom:one") echo '[{"ID":"sha256:aged","Created":"2026-10-01T00:00:00Z"}]' ;;
  "image inspect project:latest") echo '[{"ID":"sha256:project","Created":"2026-10-01T00:00:00Z"}]' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(docker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var output bytes.Buffer
	warnOldImages(ui.NewPlain(&output), config, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	for _, want := range []string{
		"current uses an older local image",
		"aged uses a 62-day-old image",
		"cached devcontainer image mcr.microsoft.com/devcontainers/python:latest is 62 days old",
		"cached devcontainer image project:latest is 62 days old",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in %s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "base:latest is") {
		t.Errorf("in-use image was reported as unused: %s", output.String())
	}
}

func TestNewerImageRequiresNewerCreation(t *testing.T) {
	older := &localImage{Created: "2026-10-01T00:00:00Z"}
	newer := &localImage{Created: "2026-11-01T00:00:00Z"}
	if !newerImage(newer, older) || newerImage(older, newer) ||
		newerImage(&localImage{Created: "bad"}, older) {
		t.Fatal("only a newer local image should supersede an in-use image")
	}
}
