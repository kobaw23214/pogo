package web

import (
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
)

// The distiller is asked for sources only when the trial is on, and then the
// rule comes before the output shape, which shows the field.
func TestDistillPromptAsksForSourcesOnlyOnTrial(t *testing.T) {
	if distillPrompt(false) != distillSystemPrompt {
		t.Fatal("the default distiller prompt changed")
	}
	on := distillPrompt(true)
	rule, shape := strings.Index(on, "每条记忆可以带 sources"), strings.Index(on, `"sources": [`)
	output := strings.Index(on, "输出：仅输出 JSON 对象")
	if rule < 0 || output < rule || shape < output {
		t.Fatalf("want the rule, then the output line, then a shape with the field:\n%s", on[len(on)-700:])
	}
	if strings.Count(on, `{"notes": [`) != 1 {
		t.Errorf("the prompt shows two output shapes")
	}
	if !strings.HasPrefix(on, distillSystemPrompt[:strings.Index(distillSystemPrompt, "\n输出：")]) {
		t.Error("the rules before the output line are not the default ones")
	}
}

// Sources are written at the end of the note under the fixed heading: one line
// each, a bounded number, shortened when long, nothing that looks like a
// credential. A note with none is left as it was.
func TestWithSources(t *testing.T) {
	note := "发布目录是 /srv/app2。\n"
	got := withSources(note, []string{
		"  deploy/release.sh：\n  TARGET=/srv/app2  ", "", "make build",
		"curl -H 'Authorization: Bearer sk-abcdefghijklmnopqrstuvwxyz0123456789' https://example.test",
		strings.Repeat("长", 200), "four", "five", "six",
	})
	want := note + "\n" + memorySourcesHeading + "\n- deploy/release.sh： TARGET=/srv/app2\n- make build\n- "
	if !strings.HasPrefix(got, want) {
		t.Fatalf("sources were not appended as expected:\n%s", got)
	}
	lines := strings.Split(strings.TrimSpace(got[len(note):]), "\n")
	if len(lines) != 1+memoryMaxSources {
		t.Errorf("%d lines under the heading, want %d sources", len(lines)-1, memoryMaxSources)
	}
	if strings.Contains(got, "Bearer") {
		t.Error("a source that carries a credential was written into the note")
	}
	if long := lines[3]; !strings.HasSuffix(long, "…") || len(long) > memoryMaxSourceBytes+8 {
		t.Errorf("a long source was not shortened: %d bytes", len(long))
	}
	if again := withSources(got, []string{"another"}); again != got {
		t.Error("a note that already lists its sources was given a second list")
	}
	for name, sources := range map[string][]string{"none": nil, "only blanks": {"", "  "}} {
		if withSources(note, sources) != note {
			t.Errorf("%s: the note changed", name)
		}
	}
	if big := strings.Repeat("x", distillMaxNoteBytes-10) + "\n"; withSources(big, []string{"make build"}) != big {
		t.Error("sources were added to a note they push over the size limit")
	}
}

// The distiller's answer carries the sources through parsing.
func TestDistilledNotesKeepTheirSources(t *testing.T) {
	notes, _ := parseDistillNotes(`{"notes":[{"path":"release.md","type":"project","description":"发布目录","content":"发布目录是 /srv/app2。","sources":["deploy/release.sh","make build"]}]}`, true)
	if len(notes) != 1 || len(notes[0].Sources) != 2 || notes[0].Sources[0] != "deploy/release.sh" {
		t.Fatalf("parsed %+v", notes)
	}
	if got := withSources(notes[0].Content, notes[0].Sources); !strings.Contains(got, "- deploy/release.sh\n- make build\n") {
		t.Errorf("content with sources:\n%s", got)
	}
}

// The memory section of the prompt says what the list is for only on trial,
// and in front of the section, so the line that calls the notes data stays
// the one nearest them.
func TestMemoryProvenanceLeadSaysWhatTheListIsFor(t *testing.T) {
	for _, want := range []string{memorySourcesHeading, "look at one of them", "go by the source and correct the note"} {
		if !strings.Contains(memoryProvenanceLead, want) {
			t.Errorf("the lead lacks %q", want)
		}
	}
}

// The whole trial in a session: with the switch on, the conversation's prompt
// says what the list of sources is for, the distiller is asked for sources, and
// the note it writes ends with them. Off, none of the three.
func TestMemoryProvenanceInASession(t *testing.T) {
	for _, on := range []bool{true, false} {
		armMemoryAuto(t, true)
		h, cap := newStudioHarness(t, []llm.Response{
			textTurn("发布目录是 /srv/app2，构建用 make build。"),
			distillTurn(`{"notes": [{"path": "release-dir.md", "type": "project", "description": "发布目录", "content": "发布目录是 /srv/app2。", "sources": ["deploy/release.sh：TARGET=/srv/app2", "make build"]}]}`),
		}, func(c *Config) {
			c.Cwd, c.SessionDir = realTempDir(t), realTempDir(t)
			c.Experiments = agent.Experiments{MemoryProvenance: on}
		})
		a := createStudioAgent(t, h, "记忆员", "记住结论", "ready")
		dir := h.mgr.agentMemoryDir(nil, a.ID)
		seedNote(t, dir, "build.md", memory.OriginSession, "", "构建用 make build。")

		sid := startStudioConversation(t, h, a.ID)
		h.start(sid, "发布目录在哪，以后都记住").wait(t, EvRunEnd)
		deadline := time.Now().Add(5 * time.Second)
		var systems []string
		for {
			systems, _, _, _ = cap.snapshot()
			if _, err := memory.ReadNote(dir, "release-dir.md"); (err == nil && len(systems) >= 2) || time.Now().After(deadline) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if len(systems) < 2 {
			t.Fatalf("on=%v: %d model calls, want the answer and the distillation", on, len(systems))
		}
		if told := strings.Contains(systems[0], memoryProvenanceLead+"You keep notes across sessions"); told != on {
			t.Errorf("on=%v: the conversation's prompt explains the sources list: %v", on, told)
		}
		if asked := strings.Contains(systems[1], "每条记忆可以带 sources"); asked != on {
			t.Errorf("on=%v: the distiller was asked for sources: %v", on, asked)
		}
		note, err := memory.ReadNote(dir, "release-dir.md")
		if err != nil {
			t.Fatalf("on=%v: the note was not written: %v", on, err)
		}
		if listed := strings.Contains(note.Content, memorySourcesHeading+"\n- deploy/release.sh：TARGET=/srv/app2\n- make build"); listed != on {
			t.Errorf("on=%v: the note lists its sources: %v\n%s", on, listed, note.Content)
		}
	}
}
