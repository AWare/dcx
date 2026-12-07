package ui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// ExitCode is an error that ends the tool with that status and no message,
// e.g. a child process's own failure, already reported by the child.
type ExitCode int

func (e ExitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// ExitErr keeps a child's exit status as the tool's own.
func ExitErr(err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ExitCode(ee.ExitCode())
	}
	return err
}

// Main runs a tool's run function and exits: silently with an ExitCode's
// status, else with "name: message" and status 1.
func Main(run func(args []string) error) {
	err := run(os.Args[1:])
	if err == nil {
		os.Exit(0)
	}
	var code ExitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(os.Args[0]), err)
	os.Exit(1)
}
