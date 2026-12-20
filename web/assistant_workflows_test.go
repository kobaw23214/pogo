package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestAssistantWorkflowListJoinsTheRouterPrompt(t *testing.T) {
	noCatalogCache(t)
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	other := createStudioAgent(t, h, "Other", "", "ready")
	router := ensureRouter(t, h, a.ID)
	prompt := func() string {
		return h.mgr.assistantRuntimePrompt(h.session(router), &studioAssistantRole{Role: assistantRoleRouter}, nil)()
	}
	if got := prompt(); strings.Contains(got, "# Workflows") {
		t.Fatalf("an Agent without workflows adds no list:\n%s", got)
	}

	db, err := h.mgr.taskRuns.database(true)
	if err != nil {
		t.Fatal(err)
	}
	key := sessionResultOwnerKey(nil)
	steps := []af.Step{{ID: "collect", Kind: "agent", Task: "整理资料", OutputFile: "notes.md"}}
	create := func(owner, agent, request, name, description string, inputs []af.Input) af.Definition {
		t.Helper()
		d, _, err := db.AWEdit(owner, agent, af.EditRequest{Action: "create", RequestID: request, Name: name, Description: description, Inputs: inputs, Steps: steps})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	draft := create(key, a.ID, "c1", "周报草稿", "", nil)
	daily := create(key, a.ID, "c2", "资料整理", "每天整理\n订阅的资料", []af.Input{{Key: "topic", Label: "主题", Required: true}, {Key: "date"}})
	if _, err := db.AWEnable(key, a.ID, daily.ID, daily.Revision, daily.DefinitionHash, true); err != nil {
		t.Fatal(err)
	}
	elsewhere := create(key, other.ID, "c3", "别的 Agent 的流程", "", nil)
	someoneElse := create(`"app"/"t"/"other"/"p"`, a.ID, "c4", "别的用户的流程", "", nil)

	got := prompt()
	for _, want := range []string{
		"# Workflows",
		"(2 in all; dates in " + assistantZone() + ")",
		`- "资料整理" · ` + daily.ID + ` · inputs: topic* "主题", date · never run — 每天整理 订阅的资料`,
		`- "周报草稿" · ` + draft.ID + " · never run",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("runtime prompt lacks %q:\n%s", want, got)
		}
	}
	for _, banned := range []string{elsewhere.ID, someoneElse.ID, "别的"} {
		if strings.Contains(got, banned) {
			t.Errorf("runtime prompt names %s:\n%s", banned, got)
		}
	}
	if !strings.Contains(assistantRouterPrompt, "You cannot run or change a workflow yourself") {
		t.Error("the Router prompt does not say how workflows are run")
	}
	if run, known := h.mgr.cachedRunWorkflows(a.ID); !known || run != !strings.Contains(got, "cannot run these workflows") {
		t.Errorf("the list and the capabilities disagree (run %v, known %v):\n%s", run, known, got)
	}

	// When the Agent's conversations cannot run workflows, the list says so
	// where the Router looks for them.
	h.mgr.assistant.caps.Store(a.ID, assistantCapsEntry{at: time.Now(), text: "caps", runWorkflows: false})
	if got := prompt(); !strings.Contains(got, "This Agent's conversations cannot run these workflows: the agent-workflows Skill is not selected") {
		t.Errorf("the list does not say runs are impossible:\n%s", got)
	}
	h.mgr.assistant.caps.Store(a.ID, assistantCapsEntry{at: time.Now(), text: "caps", runWorkflows: true})
	if got := prompt(); strings.Contains(got, "cannot run these workflows") {
		t.Errorf("the list says runs are impossible when they are not:\n%s", got)
	}
}

func TestAssistantWorkflowListIdentifiesDataflowStart(t *testing.T) {
	text := assistantWorkflowText([]assistantWorkflow{{ID: "aw_1", Name: "Inbound", StartMode: af.StartDataflow}})
	if !strings.Contains(text, "Inbound\" · aw_1 · dataflow") || !strings.Contains(text, "Bound events start dataflow workflows") {
		t.Fatalf("dataflow row lacks its start policy: %s", text)
	}
}

func TestAssistantWorkflowTextShowsUseAndPointsPastItsLastRow(t *testing.T) {
	ran := time.Date(2026, 11, 8, 9, 30, 0, 0, time.Local).UnixMilli()
	flows := []assistantWorkflow{
		{ID: "aw_1", Name: "资料整理", LastRun: ran, LastStatus: af.Completed, Updated: ran - 1000},
		{ID: "aw_2", Name: "试跑中的流程", LastRun: ran, LastStatus: af.Failed, LastTrial: true, Description: strings.Repeat("长", 200)},
	}
	text := assistantWorkflowText(flows)
	for _, want := range []string{
		`- "资料整理" · aw_1 · last run 2026-11-08 completed`,
		`- "试跑中的流程" · aw_2 · last run 2026-11-08 failed (trial) — ` + strings.Repeat("长", 120) + "…",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if assistantWorkflowText(nil) != "" {
		t.Error("no workflows, no section")
	}
	many := make([]assistantWorkflow, assistantWorkflowRows+3)
	for i := range many {
		many[i] = assistantWorkflow{ID: fmt.Sprintf("aw_%d", i), Name: fmt.Sprintf("流程 %d", i)}
	}
	text = assistantWorkflowText(many)
	if strings.Count(text, "\n- ") != assistantWorkflowRows || !strings.Contains(text, "3 more are not shown") {
		t.Errorf("long list:\n%s", text)
	}
}
