package ui

import (
	"strings"
	"testing"
)

func TestTogglesRenderStateButtons(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	field, on := Toggles("Pass through",
		Toggle{Key: "gh", Label: "gh", On: true},
		Toggle{Key: "vault", Label: "vault"},
		Toggle{Key: "hidden", Label: "hidden", On: true, Hide: true},
	)
	view := field.View()
	for _, want := range []string{"Pass through", "[+ gh]", "[- vault]"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	if on("gh") != true || on("vault") || on("hidden") {
		t.Fatal("toggle state did not match visible buttons")
	}
}
