package ui

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/huh"
	"golang.org/x/term"
)

// Interactive reports whether a form can be shown: stdin and stderr are both
// terminals. Tools skip their form (and use flags and defaults) otherwise.
func Interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// Form is a one-shot form in the house style: every group stacked on one screen
// (groups with a hide func drop out as answers change), the terminal's own
// base16 colours, drawn on stderr so stdout stays clean for a tool's output.
// Tab/shift-tab move between fields, enter on the last one submits, esc or ^C
// cancels.
func Form(groups ...*huh.Group) *huh.Form {
	keys := huh.NewDefaultKeyMap()
	keys.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"), key.WithHelp("esc", "cancel"))
	return huh.NewForm(groups...).
		WithLayout(huh.LayoutStack).
		WithTheme(huh.ThemeBase16()).
		WithKeyMap(keys).
		WithOutput(os.Stderr).
		WithShowHelp(true)
}

// Run runs a form, turning a cancel into exit status 130 like a shell's ^C.
func Run(f *huh.Form) error {
	if err := f.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return ExitCode(130)
		}
		return err
	}
	return nil
}

// Toggle is one entry of a Toggles multi-select.
type Toggle struct {
	Key, Label string
	On         bool // selected to start with
	Hide       bool // not offered (e.g. the thing it toggles isn't available)
}

type toggleButtons struct {
	*huh.MultiSelect[string]
	title    string
	toggles  []Toggle
	selected *[]string
}

func (t *toggleButtons) View() string {
	var b strings.Builder
	if t.title != "" {
		fmt.Fprintf(&b, "%s\n", t.title)
	}

	hovered, hasFocus := t.Hovered()
	color := os.Getenv("NO_COLOR") == ""
	for i, toggle := range t.toggles {
		if i > 0 {
			b.WriteByte(' ')
		}
		on := false
		for _, key := range *t.selected {
			if key == toggle.Key {
				on = true
				break
			}
		}
		state, style := "-", "\033[97;100m"
		if on {
			state, style = "+", "\033[30;42m"
		}
		if !color {
			style = ""
		}
		if hasFocus && hovered == toggle.Key {
			style += "\033[1m"
		}
		if style != "" {
			b.WriteString(style)
		}
		fmt.Fprintf(&b, "[%s %s]", state, toggle.Label)
		if style != "" {
			b.WriteString("\033[0m")
		}
	}
	return b.String()
}

// Toggles is a row of on/off buttons. The returned function reports each
// button's state after the form has run.
func Toggles(title string, toggles ...Toggle) (huh.Field, func(key string) bool) {
	var opts []huh.Option[string]
	var visible []Toggle
	selected := new([]string)
	for _, t := range toggles {
		if t.Hide {
			continue
		}
		visible = append(visible, t)
		opts = append(opts, huh.NewOption(t.Label, t.Key).Selected(t.On))
		if t.On {
			*selected = append(*selected, t.Key)
		}
	}
	field := &toggleButtons{
		MultiSelect: huh.NewMultiSelect[string]().Title(title).Options(opts...).Value(selected),
		title:       title,
		toggles:     visible,
		selected:    selected,
	}
	return field, func(key string) bool {
		for _, k := range *selected {
			if k == key {
				return true
			}
		}
		return false
	}
}
