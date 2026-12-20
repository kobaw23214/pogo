package agent

import (
	"strings"
	"testing"
)

func TestParseExperiments(t *testing.T) {
	if e, err := ParseExperiments(""); err != nil || e != (Experiments{}) || e.String() != "" {
		t.Fatalf("no experiments = %+v, %v", e, err)
	}
	e, err := ParseExperiments(" summary-prefix, clear-keep=10 ,recall-hint,tidy-hint,nested-instructions,memory-provenance,memory-outside,")
	want := Experiments{SummaryPrefix: true, ClearKeep: 10, RecallHint: true, TidyHint: true, NestedInstructions: true, MemoryProvenance: true, MemoryOutside: true}
	if err != nil || e != want {
		t.Fatalf("parsed %+v, %v; want %+v", e, err, want)
	}
	if again, err := ParseExperiments(e.String()); err != nil || again != e {
		t.Errorf("String() %q does not read back: %+v, %v", e.String(), again, err)
	}
	if e, err := ParseExperiments("clear-keep-tokens=40000"); err != nil || e.ClearKeepTokens != 40000 || e.ClearKeep != 0 {
		t.Errorf("clear-keep-tokens = %+v, %v", e, err)
	}
	for spec, reason := range map[string]string{
		"summary-prefx":                         "unknown experiment",
		"summary-prefix=1":                      "takes no value",
		"clear-keep":                            "needs a positive number",
		"clear-keep=0":                          "needs a positive number",
		"clear-keep=many":                       "needs a positive number",
		"clear-keep=3,clear-keep-tokens=40000":  "two ways to say the same thing",
		"recall-hint,definitely-not-a-real-one": "unknown experiment",
	} {
		if _, err := ParseExperiments(spec); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("ParseExperiments(%q) = %v, want an error saying %q", spec, err, reason)
		}
	}
	// Every name the help text lists is one the parser takes.
	for _, name := range ExperimentNames() {
		if _, err := ParseExperiments(strings.Replace(name, "=N", "=5", 1)); err != nil {
			t.Errorf("listed experiment %q does not parse: %v", name, err)
		}
	}
}
