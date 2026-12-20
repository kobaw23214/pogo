package agentworkflow

import (
	"encoding/json"
	"testing"
)

func TestWorkflowStartModeHashAndPatch(t *testing.T) {
	d := Definition{Name: "entry", Revision: 1, Steps: []Step{{ID: "step", Kind: "confirm", Prompt: "continue?"}}}
	legacy := Hash(d)
	d.LegacyDataflow = true
	if d.EffectiveStartMode() != StartDataflow || Hash(d) != legacy {
		t.Fatal("legacy classification changed the reviewed content")
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var copy Definition
	if err = json.Unmarshal(raw, &copy); err != nil {
		t.Fatal(err)
	}
	if copy.EffectiveStartMode() != StartManual {
		t.Fatal("migration trust leaked through workflow JSON")
	}
	if err = json.Unmarshal([]byte(`{"LegacyDataflow":true,"legacy_dataflow":true}`), &copy); err != nil {
		t.Fatal(err)
	}
	if copy.EffectiveStartMode() != StartManual {
		t.Fatal("external JSON forged a migration marker")
	}
	manual, dataflow, bad := StartManual, StartDataflow, "unknown"
	m, err := Patch(d, []Operation{{Op: "set_metadata", StartMode: &manual}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Patch(d, []Operation{{Op: "set_metadata", StartMode: &dataflow}})
	if err != nil {
		t.Fatal(err)
	}
	if m.EffectiveStartMode() != StartManual || f.EffectiveStartMode() != StartDataflow || Hash(m) == Hash(f) || Hash(m) == legacy {
		t.Fatal("explicit start mode was not versioned")
	}
	if _, err = Patch(d, []Operation{{Op: "set_metadata", StartMode: &bad}}); err == nil {
		t.Fatal("accepted unknown start_mode")
	}
	if _, err = Patch(d, []Operation{{Op: "set_graph", Graph: &Graph{Version: 1}, StartMode: &manual}}); err == nil {
		t.Fatal("set_graph accepted a start_mode edit")
	}
}
