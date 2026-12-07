package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/AWare/dcx/internal/ui"
)

func requireDocker(u *ui.UI, platform string, timeout time.Duration) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("docker CLI is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	probe := func() error {
		check, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(check, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
		if err == nil {
			return nil
		}
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("docker daemon is unavailable: %s", detail)
	}
	if err := probe(); err == nil {
		return nil
	}

	var args []string
	switch platform {
	case "darwin":
		args = []string{"open", "-g", "-a", "Docker"}
	case "linux":
		args = []string{"systemctl", "start", "docker"}
		if os.Geteuid() != 0 {
			args = append([]string{"sudo"}, args...)
		}
	default:
		return errors.New("docker daemon is unavailable; automatic startup is supported on macOS and Linux")
	}
	u.Step("starting docker")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = os.Stdin
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("starting docker: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for {
		err := probe()
		if err == nil {
			u.OK("docker ready" + u.Elapsed())
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for docker to start: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
