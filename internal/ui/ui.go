// Package ui is the shell flavour shared by the dotfiles tools: the ==> / • / ✓
// / ! / ✗ step log the old shell scripts printed, a transient spinner under it,
// colours that switch off away from a terminal, and the one-shot huh form setup.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// UI prints step-log lines. While a step runs on a terminal it can also keep a
// spinner line under the log, redrawn in place and cleared before anything else
// is printed. It is safe to use from several goroutines.
type UI struct {
	out   io.Writer
	color bool
	tty   bool

	mu          sync.Mutex
	stepLabel   string
	stepStarted time.Time
	spinning    bool
	stop        chan struct{}
	done        chan struct{}
}

const (
	Blue   = "\033[34m"
	Green  = "\033[32m"
	Yellow = "\033[33m"
	Red    = "\033[31m"
	Dim    = "\033[2m"
	Bold   = "\033[1m"
	Off    = "\033[0m"
)

// New prints to f, with colour and the spinner only when f is a terminal (and
// $NO_COLOR is unset, for colour).
func New(f *os.File) *UI {
	tty := term.IsTerminal(int(f.Fd()))
	return &UI{out: f, color: tty && os.Getenv("NO_COLOR") == "", tty: tty, stepStarted: time.Now()}
}

// NewPlain prints to w without colour or spinner, e.g. into a buffer in tests.
func NewPlain(w io.Writer) *UI { return &UI{out: w, stepStarted: time.Now()} }

// C returns the escape code, or nothing when colour is off.
func (u *UI) C(code string) string {
	if u.color {
		return code
	}
	return ""
}

func (u *UI) Paint(code, s string) string { return u.C(code) + s + u.C(Off) }
func (u *UI) Dim(s string) string         { return u.Paint(Dim, s) }
func (u *UI) Bold(s string) string        { return u.Paint(Bold, s) }
func (u *UI) Green(s string) string       { return u.Paint(Green, s) }
func (u *UI) Red(s string) string         { return u.Paint(Red, s) }

// Line writes one log line. \r first and \r\n last, like the shell scripts, so
// lines stay aligned even if a child process has left the terminal in raw mode.
func (u *UI) Line(s string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.clearSpinnerLocked()
	fmt.Fprintf(u.out, "\r%s\r\n", s)
	u.drawSpinnerLocked()
}

func (u *UI) Linef(format string, args ...any) { u.Line(fmt.Sprintf(format, args...)) }

// Header is a top-level "==> ..." line.
func (u *UI) Header(s string) { u.Line(u.Paint(Bold+Blue, "==>") + " " + s) }

// Step starts a step: prints "• s" and makes s the spinner's label.
func (u *UI) Step(s string) {
	u.mu.Lock()
	u.stepLabel = s
	u.stepStarted = time.Now()
	u.mu.Unlock()
	u.Line("  " + u.Paint(Blue, "•") + " " + s)
}

func (u *UI) OK(s string)   { u.Line("  " + u.Paint(Green, "✓") + " " + s) }
func (u *UI) Warn(s string) { u.Line("  " + u.Paint(Yellow, "!") + " " + s) }
func (u *UI) Err(s string)  { u.Line("  " + u.Paint(Red, "✗") + " " + s) }
func (u *UI) Skip(s string) { u.Line("  " + u.Dim("-") + " " + s) }

// Sub and Note are indented detail lines under a step.
func (u *UI) Sub(s string)  { u.Line("    " + u.Dim("› "+s)) }
func (u *UI) Note(s string) { u.Line("    " + u.Dim("↳ "+s)) }

// Done ends the current step with a ✓ line that says how long it took.
func (u *UI) Done(s string) {
	msg := s + u.Elapsed()
	u.FinishStep()
	u.OK(msg)
}

// Fail ends the current step with a ✗ line.
func (u *UI) Fail(s string) {
	u.FinishStep()
	u.Err(s)
}

// StepSeconds is how long the current step has been running.
func (u *UI) StepSeconds() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return int(time.Since(u.stepStarted).Seconds())
}

// Elapsed is " (Ns)" for the current step, dimmed.
func (u *UI) Elapsed() string { return " " + u.Dim(fmt.Sprintf("(%ds)", u.StepSeconds())) }

// FinishStep ends the current step, so the spinner stops naming it.
func (u *UI) FinishStep() {
	u.mu.Lock()
	u.clearSpinnerLocked()
	u.stepLabel = ""
	u.mu.Unlock()
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// StartSpinner shows the current step under the log, with a timer, until
// StopSpinner. It does nothing away from a terminal.
func (u *UI) StartSpinner() {
	if !u.tty || u.stop != nil {
		return
	}
	u.stop = make(chan struct{})
	u.done = make(chan struct{})
	u.mu.Lock()
	u.spinning = true
	u.mu.Unlock()
	go func() {
		defer close(u.done)
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		frame := 0
		for {
			select {
			case <-u.stop:
				return
			case <-t.C:
				u.mu.Lock()
				frame++
				u.clearSpinnerLocked()
				u.drawFrameLocked(frame)
				u.mu.Unlock()
			}
		}
	}()
}

func (u *UI) StopSpinner() {
	if u.stop == nil {
		return
	}
	close(u.stop)
	<-u.done
	u.mu.Lock()
	u.clearSpinnerLocked()
	u.spinning = false
	u.mu.Unlock()
	u.stop = nil
}

// Spin runs fn as step label with the spinner going, and ends the step with ✓
// or ✗ by its result.
func (u *UI) Spin(label string, fn func() error) error {
	u.Step(label)
	u.StartSpinner()
	err := fn()
	u.StopSpinner()
	if err != nil {
		u.Fail(fmt.Sprintf("%s: %v", label, err))
		return err
	}
	u.Done(label)
	return nil
}

func (u *UI) clearSpinnerLocked() {
	if u.spinning && u.stepLabel != "" {
		fmt.Fprint(u.out, "\r\033[2K")
	}
}

func (u *UI) drawSpinnerLocked() { u.drawFrameLocked(int(time.Now().UnixMilli() / 100)) }

func (u *UI) drawFrameLocked(frame int) {
	if !u.spinning || u.stepLabel == "" {
		return
	}
	secs := int(time.Since(u.stepStarted).Seconds())
	fmt.Fprintf(u.out, "\r  %s %s %s", u.Paint(Blue, spinnerFrames[frame%len(spinnerFrames)]),
		u.stepLabel, u.Dim(fmt.Sprintf("%ds", secs)))
}

// TildePath shortens $HOME to ~ for display.
func TildePath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
