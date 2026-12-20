package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// liveTool is a tool that keeps background work, as shell_tasks and
// subagent_tasks do.
type liveTool struct {
	fakeTool
	work func() []tools.LiveWork
}

func (l *liveTool) LiveWork() []tools.LiveWork { return l.work() }

func liveAgent(c llm.Client, at time.Time, work func() []tools.LiveWork) *Agent {
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&liveTool{fakeTool: fakeTool{name: "shell_tasks"}, work: work})})
	a.clock = func() time.Time { return at }
	return a
}

func longTalk(what string) llm.Message { return assistantText(strings.Repeat(what+" ", 3000)) }

// What was still running in the background when the conversation was
// compacted is listed in the note: what it is, since when, where, and the tool
// that looks at it — oldest first, one line each, with the time the list was
// true. The receipts that said so are gone with the transcript.
func TestCompactionSaysWhatIsStillRunningInTheBackground(t *testing.T) {
	at := time.Date(2026, 11, 13, 14, 52, 30, 0, time.Local)
	long := "python3 train.py " + strings.Repeat("--flag=value ", 40)
	work := []tools.LiveWork{
		{Kind: "command", ID: "sh_1", State: "running", What: "npm run dev", Workdir: "web/ui",
			StartedAt: time.Date(2026, 11, 13, 14, 38, 0, 0, time.Local), Look: "shell_output"},
		{Kind: "subagent", ID: "sa_2", State: "queued", What: "explore: find the retry budget\nand say where it is set",
			StartedAt: time.Date(2026, 11, 12, 23, 50, 0, 0, time.Local), Look: "subagent_tasks"},
		{Kind: "command", ID: "sh_3", State: "running", What: long,
			StartedAt: time.Date(2026, 11, 13, 14, 50, 0, 0, time.Local), Look: "shell_output"},
	}
	a := liveAgent(&summariser{reply: "summary"}, at, func() []tools.LiveWork { return work })
	a.SetMessages([]llm.Message{llm.UserText("start the dev server and look into retries"), longTalk("working.")})
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	note := a.Messages()[0].Content[0].Text
	header := "Still running in the background at 2026-11-13 14:52, started earlier in this session."
	want := header + " Each reports back by itself when it ends, as a message; do not start it again. To look at one before then, make the call in brackets with its id:\n" +
		"- subagent sa_2 [subagent_tasks], queued since 2026-11-12 23:50: explore: find the retry budget and say where it is set\n" +
		"- command sh_1 [shell_output], running since 14:38 in web/ui: npm run dev\n" +
		"- command sh_3 [shell_output], running since 14:50: python3 train.py "
	if !strings.Contains(note, want) {
		t.Fatalf("the note does not list the background work as expected:\n%s", note)
	}
	last := note[strings.LastIndex(note, "- command sh_3"):]
	line, _, _ := strings.Cut(last, "\n")
	if !strings.HasSuffix(line, "…") || len(line) > rehydrateCommandBytes+80 {
		t.Errorf("a long command was not shortened to one bounded line (%d bytes): %q", len(line), line)
	}
	if !strings.HasSuffix(note, restoredStateClose) {
		t.Errorf("the note is not closed:\n%s", note)
	}
}

// The list is what the runners say at each compaction, never what the note
// before said: a task that ended in between is not carried as running. The
// rest of the note is read past the list as before.
func TestWhatIsRunningIsAskedAgainAtEveryCompaction(t *testing.T) {
	at := time.Date(2026, 11, 13, 14, 52, 0, 0, time.Local)
	running := []tools.LiveWork{{Kind: "command", ID: "sh_1", State: "running", What: "npm run dev", StartedAt: at.Add(-time.Hour), Look: "shell_output"}}
	a := liveAgent(&summariser{reply: "summary"}, at, func() []tools.LiveWork { return running })
	msgs := []llm.Message{llm.UserText("start the dev server")}
	msgs = append(msgs,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			callBlock("t1", "todo", `{"todos":[{"task":"Watch the dev server","status":"in_progress"}]}`),
		}},
		llm.Message{Role: llm.RoleUser, Content: []llm.Block{resultBlock("t1", "Todo list updated", false)}},
		longTalk("working."),
	)
	a.SetMessages(msgs)
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := a.Messages()[0].Content[0].Text
	if !strings.Contains(first, "- command sh_1 [shell_output], running since 13:52: npm run dev") {
		t.Fatalf("the first note lacks the running command:\n%s", first)
	}
	if got := previousRestoredState(a.Messages()); len(got.todos) != 1 || got.todos[0].Task != "Watch the dev server" || len(got.live) != 0 {
		t.Fatalf("read back with the list in the note: todos %v, live %v; want the task list and no live work", got.todos, got.live)
	}

	running = nil // it ended
	a.SetMessages(append(a.Messages(), longTalk("the server stopped."), llm.UserText("go on"), longTalk("carrying on.")))
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := a.Messages()[0].Content[0].Text
	if strings.Contains(second, "Still running in the background") || strings.Contains(second, "sh_1") {
		t.Fatalf("a task that ended is still carried as running:\n%s", second)
	}
	if !strings.Contains(second, "1. [in_progress] Watch the dev server") {
		t.Fatalf("the task list was lost with the list of background work:\n%s", second)
	}
}

// retiredLister is a tool that is registered and never declared, as the three
// shell tools are that shell_task replaced.
type retiredLister struct{ liveTool }

func (*retiredLister) Undeclared() bool { return true }

// Only a tool the model is given is asked. One kept registered for older
// conversations would list the same work again, and name itself as the way
// to look at it.
func TestOnlyDeclaredToolsListBackgroundWork(t *testing.T) {
	at := time.Date(2026, 11, 13, 14, 52, 0, 0, time.Local)
	work := func(look string) func() []tools.LiveWork {
		return func() []tools.LiveWork {
			return []tools.LiveWork{{Kind: "command", ID: "sh_1", State: "running", What: "npm run dev", StartedAt: at.Add(-time.Minute), Look: look}}
		}
	}
	declared := &liveTool{fakeTool: fakeTool{name: "shell_task"}, work: work(`shell_task, action "output"`)}
	retired := &retiredLister{liveTool{fakeTool: fakeTool{name: "shell_tasks"}, work: work("shell_output")}}
	a := newWithEvidence(Config{Client: &summariser{reply: "summary"}, Registry: tools.NewRegistry(declared, retired)})
	a.clock = func() time.Time { return at }
	got, _ := a.liveWork()
	if len(got) != 1 || got[0].Look != `shell_task, action "output"` {
		t.Fatalf("live work = %+v, want the declared tool's list alone", got)
	}
	if line := liveWorkLine(got[0], at); line != `- command sh_1 [shell_task, action "output"], running since 14:51: npm run dev` {
		t.Errorf("line = %q", line)
	}
}

// The approved plan stays the last thing in the note, after the list, and
// reads back whole.
func TestBackgroundWorkIsListedBeforeTheApprovedPlan(t *testing.T) {
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.Local)
	a := liveAgent(&summariser{reply: "summary"}, at, func() []tools.LiveWork {
		return []tools.LiveWork{{Kind: "command", ID: "sh_1", State: "running", What: "make watch", StartedAt: at.Add(-time.Minute), Look: "shell_output"}}
	})
	msgs := []llm.Message{llm.UserText("重构回填的读法")}
	msgs = append(msgs, submittedPlan("p1", "", awkwardPlan, tools.PlanApproved)...)
	a.SetMessages(append(msgs, longTalk("working.")))
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	note := a.Messages()[0].Content[0].Text
	list, plan := strings.Index(note, "- command sh_1 [shell_output]"), strings.Index(note, restoredPlanSection)
	if list < 0 || plan < list || !strings.HasSuffix(note, "\n"+awkwardPlan+"\n</approved_plan>"+restoredStateClose) {
		t.Fatalf("want the list, then the plan, then the end of the note:\n%s", note)
	}
	if got := carriedPlanOf(t, a); got == nil || got.text != awkwardPlan {
		t.Fatalf("the plan did not read back past the list: %+v", got)
	}
}

// The list is state like the rest: given up with it when the note has to
// shrink, and not what keeps a compaction from being refused.
func TestBackgroundWorkIsDroppableState(t *testing.T) {
	r := rehydration{live: []tools.LiveWork{{Kind: "command", ID: "sh_1"}}, plan: &carriedPlan{text: "the plan"}}
	if r.noteEmpty() || !r.droppable() {
		t.Fatal("a rehydration with background work in it is treated as having nothing")
	}
	if only := r.onlyPlan(); len(only.live) != 0 || only.plan == nil {
		t.Fatalf("the last fallback kept %+v", only)
	}
	if kept := r.withoutSkillText(); len(kept.live) != 1 {
		t.Fatal("dropping Skill text dropped the list of background work")
	}
}

// A user message carried across a compaction names what was attached to it:
// the opening request and the later messages alike, an attachment-only message
// as its markers, and again after a second compaction. The blocks themselves do
// not survive, and the names are what the model needs to open them again.
func TestCarriedUserMessagesNameWhatWasAttached(t *testing.T) {
	a := newWithEvidence(Config{Client: &summariser{reply: "summary"}, Registry: emptyRegistry()})
	image := func(name, ref string) llm.Block {
		return llm.Block{Type: llm.BlockImage, ImageName: name, ImageRef: ref}
	}
	file := func(name, path string) llm.Block {
		return llm.Block{Type: llm.BlockFile, FileName: name, FilePath: path}
	}
	text := func(s string) llm.Block { return llm.Block{Type: llm.BlockText, Text: s} }
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Block{image("首页.png", "uploads/首页.png"), file("数据.xlsx", "uploads/数据.xlsx"), text("照这张图改首页")}},
		longTalk("working."),
		{Role: llm.RoleUser, Content: []llm.Block{image("报错.png", "uploads/报错.png")}},
		longTalk("looking at the error."),
		{Role: llm.RoleUser, Content: []llm.Block{file("a\nb.csv", "uploads/a b.csv"), text("再对一下这份数据\n")}},
		longTalk("checking."),
	}
	a.SetMessages(msgs)
	check := func(stage string) {
		t.Helper()
		if _, err := a.Compact(context.Background()); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		note := a.Messages()[0].Content[0].Text
		for _, want := range []string{
			"<original_request>\n照这张图改首页\n[attached image: 首页.png (uploads/首页.png)]\n[attached file: 数据.xlsx (uploads/数据.xlsx)]\n</original_request>",
			requestOpen + "[attached image: 报错.png (uploads/报错.png)]" + requestClose,
			requestOpen + "再对一下这份数据\n[attached file: a b.csv (uploads/a b.csv)]" + requestClose,
		} {
			if !strings.Contains(note, want) {
				t.Fatalf("%s: the continuation lacks %q:\n%s", stage, want, note)
			}
		}
	}
	check("first compaction")
	a.SetMessages(append(a.Messages(), longTalk("more work."), llm.UserText("继续"), longTalk("even more.")))
	check("second compaction")
}
