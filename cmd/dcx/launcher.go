package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type launchChoice string

const (
	launchRun      launchChoice = "run"
	launchSettings launchChoice = "settings"
	launchDown     launchChoice = "down"
	launchCancel   launchChoice = "cancel"
	launchSSH      launchChoice = "ssh"
	launchChrome   launchChoice = "chrome"
	launchPorts    launchChoice = "ports"
	launchInit     launchChoice = "init"
)

type launcherModel struct {
	action    string
	canDown   bool
	canSSH    bool
	canPorts  bool
	canChrome bool
	canInit   bool
	ports     string
	choice    launchChoice
}

func launchChoiceForKey(key string, canDown, canSSH, canPorts, canChrome, canInit bool) (launchChoice, bool) {
	switch key {
	case "enter", " ":
		return launchRun, true
	case "tab":
		return launchSettings, true
	case "s", "S":
		if canSSH {
			return launchSSH, true
		}
	case "c", "C":
		if canChrome {
			return launchChrome, true
		}
	case "p", "P":
		if canPorts {
			return launchPorts, true
		}
	case "i", "I":
		if canInit {
			return launchInit, true
		}
	case "d", "D":
		if canDown {
			return launchDown, true
		}
		return "", false
	case "esc", "ctrl+c":
		return launchCancel, true
	}
	return "", false
}

func (m *launcherModel) Init() tea.Cmd { return nil }

func (m *launcherModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if choice, done := launchChoiceForKey(key.String(), m.canDown, m.canSSH, m.canPorts, m.canChrome, m.canInit); done {
		m.choice = choice
		return m, tea.Quit
	}
	return m, nil
}

func (m *launcherModel) View() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n  %s\n  > Run (%s)    Settings\n\n", m.ports, m.action)
	b.WriteString("  enter run · tab settings")
	if m.canDown {
		b.WriteString(" · d down")
	}
	if m.canSSH {
		b.WriteString(" · s SSH")
	}
	if m.canChrome {
		b.WriteString(" · c Chrome")
	}
	if m.canPorts {
		b.WriteString(" · p edit ports")
	}
	if m.canInit {
		b.WriteString(" · i init")
	}
	b.WriteString(" · esc cancel\n")
	return b.String()
}

func askLaunch(action action, canDown, canSSH, canPorts, canInit bool, ports string) (launchChoice, error) {
	m := &launcherModel{
		action: actionLabel(action), canDown: canDown,
		canSSH: canSSH, canPorts: canPorts, canChrome: canSSH && runtime.GOOS == "darwin", canInit: canInit, ports: ports,
	}
	result, err := tea.NewProgram(m, tea.WithOutput(os.Stderr)).Run()
	if err != nil {
		return "", err
	}
	return result.(*launcherModel).choice, nil
}
