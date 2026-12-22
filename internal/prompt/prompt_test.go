package prompt

import (
	"strings"
	"testing"
)

func TestSystem(t *testing.T) {
	got := System(Bot{Title: "Interview", Instructions: "L'IA incarne Dürer.", Rules: "- niveau A2", AIName: "Dürer", Language: "de"})
	for _, want := range []string{"L'IA incarne Dürer.", "- niveau A2", "learning German", "Write in German"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{"your_opening_message>", "school_year>", "%!"} {
		if strings.Contains(got, not) {
			t.Errorf("unexpected %q", not)
		}
	}
}

func TestSystemWithoutLanguage(t *testing.T) {
	if got := System(Bot{}); strings.Contains(got, "%!") || !strings.Contains(got, "the language named") {
		t.Error(got)
	}
}
