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

func TestRequireDocker(t *testing.T) {
	for _, tc := range []struct {
		name, platform, initial, start, want, command string
	}{
		{name: "already running", platform: "darwin", initial: "ready"},
		{name: "mac desktop", platform: "darwin", start: "ready", command: "-g -a Docker"},
		{name: "waits for daemon", platform: "darwin", start: "delayed", command: "-g -a Docker"},
		{name: "linux service", platform: "linux", start: "ready", command: "start docker"},
		{name: "startup fails", platform: "darwin", start: "fail", want: "starting docker:"},
		{name: "startup times out", platform: "darwin", want: "waiting for docker to start:"},
		{name: "unsupported", platform: "other", want: "automatic startup is supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			state := filepath.Join(dir, "state")
			called := filepath.Join(dir, "called")
			t.Setenv("DCX_TEST_STATE", state)
			t.Setenv("DCX_TEST_CALLED", called)
			t.Setenv("DCX_TEST_START", tc.start)
			if tc.initial != "" {
				if err := os.WriteFile(state, []byte(tc.initial), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			scripts := map[string]string{
				"docker": "#!/bin/sh\n[ \"$*\" = 'info --format {{.ServerVersion}}' ] || exit 2\n" +
					"if [ -f \"$DCX_TEST_STATE\" ]; then\n" +
					"read -r state < \"$DCX_TEST_STATE\"\n" +
					"[ \"$state\" = ready ] && exit 0\n" +
					"printf 'ready\\n' > \"$DCX_TEST_STATE\"\nfi\n" +
					"echo 'Cannot connect to the Docker daemon' >&2\nexit 1\n",
				"open": "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$DCX_TEST_CALLED\"\n" +
					"[ \"$DCX_TEST_START\" = fail ] && exit 1\n" +
					"if [ -n \"$DCX_TEST_START\" ]; then printf '%s\\n' \"$DCX_TEST_START\" > \"$DCX_TEST_STATE\"; fi\n",
				"systemctl": "#!/bin/sh\nexec open \"$@\"\n",
				"sudo":      "#!/bin/sh\nexec \"$@\"\n",
			}
			for name, script := range scripts {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			var output bytes.Buffer
			err := requireDocker(ui.NewPlain(&output), tc.platform, time.Second)
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			args, _ := os.ReadFile(called)
			if tc.command != "" && strings.TrimSpace(string(args)) != tc.command {
				t.Fatalf("startup arguments = %q, want %q", args, tc.command)
			}
			if tc.initial != "" && len(args) > 0 {
				t.Fatalf("started docker when already running: %s", args)
			}
		})
	}
}
