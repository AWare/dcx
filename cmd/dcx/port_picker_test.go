package main

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestPortPickerWaitsForEnter(t *testing.T) {
	picker := &portPicker{
		available: []string{"1234", "5678"},
		current:   []string{"1234"},
		selected:  []string{"1234"},
		pid:       "4567",
	}
	if view := picker.View(); !strings.Contains(view, "[x] 1234 (pid 4567)") ||
		!strings.Contains(view, "[ ] 5678") {
		t.Fatalf("initial checklist: %s", view)
	}
	picker.Update(tea.KeyMsg{Type: tea.KeyDown})
	picker.Update(tea.KeyMsg{Type: tea.KeySpace})
	if view := picker.View(); !strings.Contains(view, "[x] 1234 (pid 4567)") ||
		!strings.Contains(view, "[x] 5678 (...)") || picker.applied {
		t.Fatalf("checklist before Enter: %s", view)
	}
	picker.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !picker.applied {
		t.Fatal("Enter did not apply the selection")
	}
}

func TestPortPickerProgramAppliesSelection(t *testing.T) {
	picker := &portPicker{
		available: []string{"1234", "5678"},
		current:   []string{"1234"},
		selected:  []string{"1234"},
		pid:       "4567",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	program := tea.NewProgram(picker, tea.WithInput(nil), tea.WithoutRenderer(), tea.WithContext(ctx))
	go func() {
		program.Send(tea.KeyMsg{Type: tea.KeyDown})
		program.Send(tea.KeyMsg{Type: tea.KeySpace})
		program.Send(tea.KeyMsg{Type: tea.KeyEnter})
	}()
	result, err := program.Run()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := result.(*portPicker)
	if !ok || !got.applied || len(got.selected) != 2 {
		t.Fatalf("picker result = %#v", result)
	}
}
