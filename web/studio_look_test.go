package web

import (
	"strings"
	"testing"
)

// Every look the editor offers is kept as it was chosen, on an Agent and on a
// template; anything else falls back to the spark in indigo, as before.
func TestStudioLookKeepsEveryOfferedIconAndColour(t *testing.T) {
	installTestCatalog(t)
	t.Setenv("KIMI_API_KEY", "synthetic-key")
	if len(studioAgentIcons) != 30 || len(studioAgentColors) != 10 {
		t.Fatalf("expected 30 icons and 10 colours, have %d and %d", len(studioAgentIcons), len(studioAgentColors))
	}
	// The six from before 2026-12-04 are still the first six of each.
	for i, old := range []string{"spark", "search", "pen", "code", "compass", "chart"} {
		if studioAgentIcons[i] != old {
			t.Fatalf("icon %d is %q, want %q", i, studioAgentIcons[i], old)
		}
	}
	for _, old := range []string{"#5965e8", "#e8734a", "#2fa37c", "#d9a036", "#c65d8f", "#4a90c2"} {
		if !strings.Contains(strings.Join(studioAgentColors, " "), old) {
			t.Fatalf("colour %s from before 2026-12-04 is gone", old)
		}
	}
	for i, icon := range studioAgentIcons {
		color := studioAgentColors[i%len(studioAgentColors)]
		agent := studioInput{Name: "Look", Instructions: "test", Model: "k3", Icon: icon, Color: strings.ToUpper(color), Status: "draft"}
		if err := validateStudioInput(&agent); err != nil || agent.Icon != icon || agent.Color != color {
			t.Fatalf("Agent look %s/%s became %s/%s (%v)", icon, color, agent.Icon, agent.Color, err)
		}
		template := studioTemplateInput{Name: "Look", Icon: icon, Color: color}
		if err := validateTemplateInput(&template); err != nil || template.Icon != icon || template.Color != color {
			t.Fatalf("template look %s/%s became %s/%s (%v)", icon, color, template.Icon, template.Color, err)
		}
	}
	for _, bad := range []struct{ icon, color string }{
		{"robot", "#000000"}, {"<svg/>", "red"}, {"", ""}, {"Spark", "#5965E"}, {"../file", "#5965e8;"},
	} {
		agent := studioInput{Name: "Look", Instructions: "test", Model: "k3", Icon: bad.icon, Color: bad.color, Status: "draft"}
		if err := validateStudioInput(&agent); err != nil || agent.Icon != studioDefaultIcon || agent.Color != studioDefaultColor {
			t.Fatalf("unknown look %q/%q kept as %q/%q (%v)", bad.icon, bad.color, agent.Icon, agent.Color, err)
		}
		template := studioTemplateInput{Name: "Look", Icon: bad.icon, Color: bad.color}
		if err := validateTemplateInput(&template); err != nil || template.Icon != studioDefaultIcon || template.Color != studioDefaultColor {
			t.Fatalf("unknown template look %q/%q kept as %q/%q (%v)", bad.icon, bad.color, template.Icon, template.Color, err)
		}
	}
}

// An admin may hide any of an Agent's thirty marks from the picker; the other
// modules still hide only the opening-card icons, and nothing else passes.
func TestUIIconLibraryHidesEveryAgentMark(t *testing.T) {
	view := emptyUIIconLibrary()
	view.HiddenBuiltin.Agents = append([]string{}, studioAgentIcons...)
	if _, err := validateUIIconLibrary(view); err != nil {
		t.Fatalf("hiding the thirty Agent marks refused: %v", err)
	}
	for _, mutate := range []func(*uiIconLibrary){
		func(v *uiIconLibrary) { v.HiddenBuiltin.Agents = []string{"calendar", "calendar"} },
		func(v *uiIconLibrary) { v.HiddenBuiltin.Agents = []string{"nonsense"} },
		func(v *uiIconLibrary) { v.HiddenBuiltin.Agents = []string{"<svg>"} },
		// An Agent's own mark is not an opening card's icon.
		func(v *uiIconLibrary) { v.HiddenBuiltin.Starters = []string{"calendar"} },
		func(v *uiIconLibrary) { v.HiddenBuiltin.Shortcuts = []string{"heart"} },
	} {
		next := emptyUIIconLibrary()
		mutate(&next)
		if _, err := validateUIIconLibrary(next); err == nil {
			t.Fatalf("invalid hidden icons accepted: %+v", next.HiddenBuiltin)
		}
	}
}
