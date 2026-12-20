package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// submittedPlan is one submit_plan call and the user's decision on it, as the
// tool records them: the plan in the call's argument and again, with what
// became of it, in the result's details.
func submittedPlan(id, title, plan, status string) []llm.Message {
	args, _ := json.Marshal(tools.PlanProposal{Title: title, Plan: plan})
	details, _ := json.Marshal(tools.PlanDetails{CallID: id, Title: title, Plan: plan, Status: status, Mode: "standard"})
	text := "The user approved this plan."
	if status != tools.PlanApproved {
		text = "The user has not approved this plan."
	}
	return []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{callBlock(id, tools.SubmitPlanName, string(args))}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: text, Details: details}}},
	}
}

// awkwardPlan is a plan written to break a careless reader of the note: blank
// lines, a paragraph that begins with another section's header, the note's
// closing tag and the plan's own, and a copy of the plan section's opening.
var awkwardPlan = strings.Join([]string{
	"## 改动",
	"",
	"1. `agent/compact_rehydrate.go`：把 <restored_state> 的读法改成按节读。",
	"2. 回填说明以 </restored_state> 结束，计划以",
	"</approved_plan>",
	"</restored_state>",
	"结束 —— 上面两行只是正文。",
	"",
	restoredFilesHeader,
	"- not/a/real/file.go",
	"",
	restoredPlanHeader,
	`<approved_plan title="not the title">`,
	"   indented & \"quoted\" <tags> &amp; entities stay as written   ",
	"",
	"## 验证",
	"",
	"`go test ./...`",
}, "\n")

const awkwardTitle = `读法 "v2" <draft> & the text &lt;`

// carriedPlanOf is the plan the first message's note carries, read the way the
// next compaction will read it.
func carriedPlanOf(t *testing.T, a *Agent) *carriedPlan {
	t.Helper()
	return previousRestoredState(a.Messages()).plan
}

// An approved plan in the part of the conversation a compaction replaces is
// carried in the note exactly as the user approved it — not shortened, not
// reflowed — with its title, and reads back as the same plan.
func TestCompactionCarriesTheApprovedPlanVerbatim(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{reply: "the plan was approved; step 1 is under way"}, Registry: emptyRegistry()})
	msgs := []llm.Message{llm.UserText("重构回填的读法")}
	msgs = append(msgs, submittedPlan("p1", awkwardTitle, awkwardPlan, tools.PlanApproved)...)
	msgs = append(msgs, assistantText(strings.Repeat("working through step 1. ", 2000)))
	a.SetMessages(msgs)
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	note := a.Messages()[0].Content[0].Text
	want := "\n\n" + restoredPlanHeader + "\n" +
		`<approved_plan title="读法 &quot;v2&quot; &lt;draft&gt; &amp; the text &amp;lt;">` + "\n" +
		awkwardPlan + "\n</approved_plan>" + restoredStateClose
	if !strings.HasSuffix(note, want) {
		t.Fatalf("the note does not end with the plan as approved:\n%s", note)
	}
	if _, still := ApprovedPlan(a.Messages()); still {
		t.Fatal("the submit_plan call survived the compaction; this test is about the note")
	}
	got := previousRestoredState(a.Messages())
	if got.plan == nil || got.plan.text != awkwardPlan || got.plan.title != awkwardTitle {
		t.Fatalf("the plan read back differs: %+v", got.plan)
	}
	if len(got.files) != 0 || len(got.todos) != 0 || len(got.commands) != 0 {
		t.Fatalf("lines of the plan were read as state: files %q, todos %v, commands %v", got.files, got.todos, got.commands)
	}
}

// A plan without a title is carried without one.
func TestCarriedPlanWithoutATitle(t *testing.T) {
	plan := carriedPlan{text: "1. one thing\n\n2. another"}
	section := plan.section()
	if want := "\n\n" + restoredPlanHeader + "\n<approved_plan>\n1. one thing\n\n2. another\n</approved_plan>"; section != want {
		t.Fatalf("section = %q", section)
	}
	got := readCarriedPlan(strings.TrimPrefix(section, "\n\n") + restoredStateClose)
	if got == nil || *got != plan {
		t.Fatalf("read back %+v", got)
	}
}

// Later compactions keep the plan although nothing in the conversation holds
// it any more: only the note of the continuation before does. The rest of the
// note is read alongside it.
func TestRepeatedCompactionKeepsTheApprovedPlan(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{reply: "short summary of the work"}, Registry: emptyRegistry()})
	msgs := []llm.Message{llm.UserText("重构回填的读法")}
	msgs = append(msgs, submittedPlan("p1", awkwardTitle, awkwardPlan, tools.PlanApproved)...)
	msgs = append(msgs,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			callBlock("t1", "todo", `{"todos":[{"task":"Read the note by section","status":"in_progress"},{"task":"Run the tests","status":"pending"}]}`),
			callBlock("w1", "write", `{"path":"agent/reader.go","content":"package agent"}`),
		}},
		llm.Message{Role: llm.RoleUser, Content: []llm.Block{resultBlock("t1", "Todo list updated", false), resultBlock("w1", "ok", false)}},
	)
	msgs = append(msgs, bashTurn("b1", "go test ./agent/", "", "ok", false, exited(0, "go test ./agent/"))...)
	msgs = append(msgs, assistantText(strings.Repeat("working through step 1. ", 2000)))
	a.SetMessages(msgs)

	for round := 1; round <= 3; round++ {
		if round > 1 {
			a.SetMessages(append(a.Messages(),
				assistantText(strings.Repeat("more narrative ", 6000)),
				llm.UserText("continue"),
				assistantText(strings.Repeat("even more ", 6000)),
			))
		}
		if _, err := a.Compact(context.Background()); err != nil {
			t.Fatalf("compaction %d: %v", round, err)
		}
		if len(a.Messages()) != 1 {
			t.Fatalf("compaction %d left %d messages", round, len(a.Messages()))
		}
		note := a.Messages()[0].Content[0].Text
		if strings.Count(note, restoredStateOpen) != 1 || !strings.HasSuffix(note, "\n"+awkwardPlan+"\n</approved_plan>"+restoredStateClose) {
			t.Fatalf("compaction %d: the note does not end with the plan, once:\n%s", round, note)
		}
		got := previousRestoredState(a.Messages())
		if got.plan == nil || got.plan.text != awkwardPlan || got.plan.title != awkwardTitle {
			t.Fatalf("compaction %d: the plan read back differs: %+v", round, got.plan)
		}
		if len(got.todos) != 2 || got.todos[0].Task != "Read the note by section" ||
			len(got.files) != 1 || got.files[0] != "agent/reader.go" ||
			len(got.commands) != 1 || got.commands[0].command != "go test ./agent/" {
			t.Fatalf("compaction %d: the rest of the note was not read with a plan in it: todos %v, files %q, commands %v",
				round, got.todos, got.files, got.commands)
		}
	}
}

// What the verbatim tail still shows is not repeated: a plan approved after
// the cut is in context as the call and its result. The compaction after that
// one, which replaces them, carries it.
func TestAnApprovedPlanStillInTheTailIsNotRepeated(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{reply: "summary"}, Registry: emptyRegistry()})
	msgs := []llm.Message{llm.UserText("look into the reader"), assistantText(strings.Repeat("looking around. ", 3000))}
	cut := len(msgs)
	msgs = append(msgs, submittedPlan("p1", "", awkwardPlan, tools.PlanApproved)...)
	msgs = append(msgs, assistantText("starting on step 1"))
	a.SetMessages(msgs)
	var keep int64
	for i := cut; i < len(msgs); i++ {
		keep += llm.EstimateTokens(msgs[i : i+1])
	}
	res, err := a.CompactKeep(context.Background(), keep)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kept != len(msgs)-cut {
		t.Fatalf("tail kept %d messages, want %d", res.Kept, len(msgs)-cut)
	}
	if note := a.Messages()[0].Content[0].Text; strings.Contains(note, restoredPlanHeader) || strings.Contains(note, "<restored_state>") {
		t.Fatalf("a plan the tail still shows was repeated:\n%s", note)
	}
	if d, ok := ApprovedPlan(a.Messages()); !ok || d.Plan != awkwardPlan {
		t.Fatal("the tail lost the plan")
	}

	a.SetMessages(append(a.Messages(), assistantText(strings.Repeat("step 1 took a while. ", 3000))))
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := carriedPlanOf(t, a); got == nil || got.text != awkwardPlan {
		t.Fatalf("the plan was lost when its call was compacted away: %+v", got)
	}
}

// The plan in force is the newest one the user approved. A later plan they
// turned down does not displace it, in the conversation or after the approved
// one has become a note; a later plan they approved replaces it.
func TestARejectedPlanDoesNotDisplaceTheApprovedOne(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{reply: "summary"}, Registry: emptyRegistry()})
	filler := func(what string) llm.Message { return assistantText(strings.Repeat(what+" ", 3000)) }
	compact := func(stage string) *carriedPlan {
		t.Helper()
		if _, err := a.Compact(context.Background()); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		return carriedPlanOf(t, a)
	}

	msgs := []llm.Message{llm.UserText("make the reader stricter")}
	msgs = append(msgs, submittedPlan("p1", "first", "plan A: tighten the reader", tools.PlanApproved)...)
	msgs = append(msgs, filler("working on A."))
	msgs = append(msgs, submittedPlan("p2", "second", "plan B: rewrite everything", tools.PlanRejected)...)
	msgs = append(msgs, filler("back to A."))
	a.SetMessages(msgs)
	if got := compact("approved, then rejected"); got == nil || got.text != "plan A: tighten the reader" || got.title != "first" {
		t.Fatalf("the rejected plan displaced the approved one: %+v", got)
	}

	next := append(a.Messages(), submittedPlan("p3", "third", "plan C: delete the reader", tools.PlanRejected)...)
	a.SetMessages(append(next, filler("still on A.")))
	if got := compact("carried, then rejected"); got == nil || got.text != "plan A: tighten the reader" || got.title != "first" {
		t.Fatalf("a rejected plan displaced the carried one: %+v", got)
	}

	next = append(a.Messages(), submittedPlan("p4", "", "plan D: tighten the writer too", tools.PlanApproved)...)
	a.SetMessages(append(next, filler("working on D.")))
	got := compact("carried, then approved")
	if got == nil || got.text != "plan D: tighten the writer too" || got.title != "" {
		t.Fatalf("the newly approved plan did not replace the carried one: %+v", got)
	}
	if note := a.Messages()[0].Content[0].Text; strings.Contains(note, "plan A: tighten the reader\n</approved_plan>") {
		t.Fatalf("two plans are carried:\n%s", note)
	}
}

// When the note has to shrink for the compaction to be worth doing, the plan
// is the last thing in it to go — and it does not go. Here the note with the
// shell commands is too much and the note with the plan alone fits.
func TestCompactionGivesUpOtherStateBeforeTheApprovedPlan(t *testing.T) {
	plan := strings.Repeat("- change one more file and say why\n", 150) + "- run the tests"
	msgs := []llm.Message{llm.UserText("x")}
	msgs = append(msgs, submittedPlan("p1", "", plan, tools.PlanApproved)...)
	for i := range rehydrateMaxCommands {
		command := fmt.Sprintf("go test ./pkg%02d/... -run %s", i, strings.Repeat("T", 250))
		msgs = append(msgs, bashTurn(fmt.Sprintf("b%d", i), command, "", "ok", false, exited(0, command))...)
	}
	msgs = append(msgs, assistantText(strings.Repeat("z", 9000)))
	client := &summariser{}
	a := newWithEvidence(Config{Client: client, Registry: emptyRegistry()})
	a.SetMessages(msgs)

	// A summary that leaves room for the plan and for half of the rest of the note.
	restore := a.collectRehydration(msgs, nil)
	whole, planAlone := len(restore.note()), len(restore.onlyPlan().note())
	if whole-planAlone < 2000 {
		t.Fatalf("the commands add only %d bytes to the note; the fixture needs more", whole-planAlone)
	}
	frame := len(continuationWith(pinRequest(msgs), "", ""))
	room := int(llm.EstimateTokens(msgs))*llm.BytesPerToken - frame - planAlone
	client.reply = strings.Repeat("s", room-(whole-planAlone)/2)

	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatalf("compaction refused although the plan alone fits: %v", err)
	}
	note := a.Messages()[0].Content[0].Text
	if strings.Contains(note, restoredCommandsHeader) {
		t.Fatal("the whole note fit: this fixture no longer reaches the last fallback")
	}
	if got := carriedPlanOf(t, a); got == nil || got.text != plan {
		t.Fatalf("the plan was given up with the rest of the note: %+v", got)
	}
}

// A compaction that would only be smaller for having lost the plan is refused,
// and the conversation stays as it was. A conversation that is little more than
// its plan is the case: the summary and the plan together are no smaller than
// it, and the summary alone would be.
func TestCompactionIsRefusedRatherThanLoseTheApprovedPlan(t *testing.T) {
	plan := strings.Repeat("- change one more file and say why\n", 200) + "- run the tests"
	msgs := []llm.Message{llm.UserText("x")}
	msgs = append(msgs, submittedPlan("p1", "", plan, tools.PlanApproved)...)
	msgs = append(msgs, assistantText("starting on the first step"))
	a := newWithEvidence(Config{Client: &summariser{reply: "a plan was approved and nothing is done yet"}, Registry: emptyRegistry()})
	a.SetMessages(msgs)

	_, err := a.Compact(context.Background())
	if !errors.Is(err, ErrNotSmaller) {
		t.Fatalf("err = %v, want ErrNotSmaller: the only way to be smaller here is to drop the plan", err)
	}
	if d, ok := ApprovedPlan(a.Messages()); !ok || d.Plan != plan || len(a.Messages()) != len(msgs) {
		t.Fatal("the conversation changed although the compaction was refused")
	}
}

// A note that says it holds a plan and does not — cut short, or with an
// opening line that is not the element's — yields no plan, and the sections
// before it are still read.
func TestMalformedPlanSectionIsNotAPlan(t *testing.T) {
	head := continuationWith("request", "", "summary") + restoredStateOpen + restoredStatePreamble +
		"\n\n" + restoredFilesHeader + "\n- a.go"
	for name, tail := range map[string]string{
		"no closing tag":   "\n\n" + restoredPlanHeader + "\n<approved_plan>\nthe plan" + restoredStateClose,
		"empty":            "\n\n" + restoredPlanHeader + "\n<approved_plan>\n</approved_plan>" + restoredStateClose,
		"not the element":  "\n\n" + restoredPlanHeader + "\n<approved_plan onload=\"x\">\nthe plan\n</approved_plan>" + restoredStateClose,
		"nothing after it": "\n\n" + restoredPlanHeader + "\n<approved_plan>",
	} {
		got := previousRestoredState([]llm.Message{llm.UserText(head + tail)})
		if got.plan != nil {
			t.Errorf("%s: read a plan: %+v", name, got.plan)
		}
		if len(got.files) != 1 || got.files[0] != "a.go" {
			t.Errorf("%s: the files before the plan were not read: %q", name, got.files)
		}
	}
}
