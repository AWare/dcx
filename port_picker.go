package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/AWare/dcx/internal/ui"
)

type portPicker struct {
	available []string
	current   []string
	selected  []string
	pid       string
	cursor    int
	applied   bool
}

func (m *portPicker) Init() tea.Cmd { return nil }

func (m *portPicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
	case "down", "j":
		m.cursor = min(len(m.available), m.cursor+1)
	case " ", "space":
		value := "+"
		if m.cursor < len(m.available) {
			value = m.available[m.cursor]
		}
		if index := slices.Index(m.selected, value); index >= 0 {
			m.selected = slices.Delete(m.selected, index, index+1)
		} else {
			m.selected = append(m.selected, value)
		}
	case "enter":
		m.applied = true
		return m, tea.Quit
	case "esc", "ctrl+c":
		return m, tea.Quit
	}
	return m, nil
}

func (m *portPicker) View() string {
	var b strings.Builder
	b.WriteString("\n  Forward ports\n\n")
	for i, choice := range portOptions(m.available, m.current, m.selected, m.pid) {
		marker, checked := " ", " "
		if i == m.cursor {
			marker = ">"
		}
		if slices.Contains(m.selected, choice.Value) {
			checked = "x"
		}
		fmt.Fprintf(&b, "  %s [%s] %s\n", marker, checked, choice.Key)
	}
	marker, checked := " ", " "
	if m.cursor == len(m.available) {
		marker = ">"
	}
	if slices.Contains(m.selected, "+") {
		checked = "x"
	}
	fmt.Fprintf(&b, "  %s [%s] + add a port\n\n  space toggle · enter apply · esc cancel\n", marker, checked)
	return b.String()
}

func choosePorts(available, current []string, pid string) ([]string, error) {
	picker := &portPicker{
		available: available, current: current, selected: slices.Clone(current), pid: pid,
	}
	result, err := tea.NewProgram(picker, tea.WithOutput(os.Stderr)).Run()
	if err != nil {
		return nil, err
	}
	selection, ok := result.(*portPicker)
	if !ok {
		return nil, errors.New("port picker ended unexpectedly")
	}
	if !selection.applied {
		return nil, ui.ExitCode(130)
	}
	return selection.selected, nil
}
