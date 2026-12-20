package web

import (
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/memory"
)

// Memory notes that say where their facts can be checked. A trial
// (agent.Experiments.MemoryProvenance), off by default.
//
// A note is what an earlier session concluded, and the code it concluded it
// about keeps changing. A note that says "the release directory is /srv/app"
// is right until someone moves it, and nothing about the note says when that
// happened; the session that reads it has no reason to doubt it. The measured
// answer elsewhere (GitHub's agent memory: notes stored with citations, each
// checked against the current code before it is used) is to keep with the
// note the place its fact came from, so that using it starts with a look.
//
// The trial has two halves, both switched together:
//
//   - The distiller is asked for the sources of each note — files in the
//     workspace, with a few words of what they said, or a command that can be
//     run again — and they are written at the end of the note under a fixed
//     heading. Only what the conversation actually read or ran; nothing from
//     outside the workspace.
//   - The memory section of the system prompt says what that list is for:
//     look at a source before relying on the note for something the task
//     depends on, go by the source when the two disagree, and fix the note.
//
// What decides it is a set of stale-memory cases in the memory workloads —
// notes whose source has since changed — and how often the stale fact is
// carried into the work. Those cases are not written yet.

// memorySourcesHeading opens the list at the end of a note. Fixed and in one
// language, whatever the note is written in, so that the prompt can name it.
const memorySourcesHeading = "Sources (check before relying on this note):"

const (
	memoryMaxSources     = 5
	memoryMaxSourceBytes = 200
)

// memoryProvenanceLead is what the memory section of the prompt gains.
const memoryProvenanceLead = "A note may end with a list headed \"" + memorySourcesHeading + "\" — the files or commands its facts " +
	"came from. Before relying on such a note for something the task depends on, look at one of them: read the file, or " +
	"run the command if that is safe. If the source no longer says what the note says, go by the source and correct the " +
	"note. When you write or update a note yourself, end it with the same list if there is something to check it against.\n"

// memoryProvenanceRule is the rule the distiller's prompt gains, and
// memoryProvenanceShape the output it is then asked for.
const (
	memoryProvenanceRule = "- 每条记忆可以带 sources：这条记忆里的事实能在哪里核对。写工作区里的文件路径（可以带几个字说明那里写了什么），" +
		"或者一条可以重跑的命令。只写这次对话里实际读过、改过或跑过的，最多 5 条，每条一行。没有可核对的出处就不写这个字段。" +
		"网页、浏览器、外部服务里的内容不能当出处。\n"
	memoryProvenanceShape = `{"notes": [{"path": "topic-name.md", "type": "project", "description": "一句话说明", "content": "Markdown 内容", "sources": ["web/runner.go：compactCircuit = 3", "go test ./web/"]}]}`
)

// distillPrompt is the distiller's system prompt, with the trial's rule and
// output shape when provenance is on.
func distillPrompt(provenance bool) string {
	if !provenance {
		return distillSystemPrompt
	}
	const output = "\n输出：仅输出 JSON 对象，不要任何其他文字。\n"
	rules, _, ok := strings.Cut(distillSystemPrompt, output)
	if !ok {
		// The prompt changed shape; better the plain one than a mangled one.
		return distillSystemPrompt
	}
	return rules + "\n" + strings.TrimSuffix(memoryProvenanceRule, "\n") + "\n" + output + memoryProvenanceShape
}

// withSources returns a note's content with its sources listed at the end:
// one line each, bounded in number and length, without anything that looks
// like a credential, and not at all when the note already ends with a list of
// its own or the result would no longer fit a note.
func withSources(content string, sources []string) string {
	if strings.Contains(content, memorySourcesHeading) {
		return content
	}
	var lines []string
	for _, s := range sources {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || memory.ContainsSensitive(s) {
			continue
		}
		if len(s) > memoryMaxSourceBytes {
			cut := memoryMaxSourceBytes
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			s = s[:cut] + "…"
		}
		lines = append(lines, "- "+s)
		if len(lines) == memoryMaxSources {
			break
		}
	}
	if len(lines) == 0 {
		return content
	}
	out := strings.TrimRight(content, "\n") + "\n\n" + memorySourcesHeading + "\n" + strings.Join(lines, "\n") + "\n"
	if len(out) > distillMaxNoteBytes {
		return content
	}
	return out
}
