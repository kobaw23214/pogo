package web

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// readMemoryLog sends memoryLog to a buffer for the test and returns a reader
// of what has been said so far.
func readMemoryLog(t *testing.T) func() string {
	t.Helper()
	var buf bytes.Buffer
	memoryLogSink.mu.Lock()
	memoryLogSink.w = &buf
	memoryLogSink.mu.Unlock()
	t.Cleanup(func() {
		memoryLogSink.mu.Lock()
		memoryLogSink.w = nil
		memoryLogSink.mu.Unlock()
	})
	return func() string {
		memoryLogSink.mu.Lock()
		defer memoryLogSink.mu.Unlock()
		return buf.String()
	}
}

// distillEnded is how a finished pass reads on the console. cmd/assistant-eval
// matches the same three openings (distill.go there).
var distillEnded = regexp.MustCompile(`(?m)^session (\S+): memory: (distill skipped|distill kept nothing|distilled \d+ note)`)

// A pass that ends says so, whatever it ended with: a note, nothing worth a
// note, or a call that failed. The pass publishes no event, so the line is the
// only way to tell from outside that it is over — and "nothing" used to be
// silent, which read exactly like a pass still running.
func TestEveryFinishedDistillationSaysSo(t *testing.T) {
	for _, c := range []struct {
		name, answer, want string
	}{
		{"a note", `{"notes": [{"path": "sample-db.md", "content": "样本库的筛选在检索页。"}]}`, "distilled 1 note"},
		{"an empty list", `{"notes": []}`, "distill kept nothing"},
		{"nothing that can be filed", `{"notes": [{"path": "../outside.md", "content": "x"}]}`, "distill kept nothing"},
		{"not an answer at all", `我没有什么要记的。`, "distill kept nothing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			armMemoryAuto(t, true)
			said := readMemoryLog(t)
			h, _ := newStudioHarness(t, []llm.Response{textTurn("查清了。"), distillTurn(c.answer)},
				func(cfg *Config) { cfg.Cwd = realTempDir(t); cfg.SessionDir = realTempDir(t) })
			agent := createStudioAgent(t, h, "记忆员", "记住结论", "ready")
			sid := startStudioConversation(t, h, agent.ID)
			h.start(sid, "帮我查一下样本库的筛选入口").wait(t, EvRunEnd)

			var ended [][]string
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if ended = distillEnded.FindAllStringSubmatch(said(), -1); len(ended) > 0 {
					break
				}
			}
			if len(ended) != 1 {
				t.Fatalf("the pass ended with %d closing lines, want exactly one; the console had:\n%s", len(ended), said())
			}
			if ended[0][1] != sid || !strings.HasPrefix(ended[0][2], c.want) {
				t.Errorf("the pass of %s ended with %q for session %s, want %q", sid, ended[0][2], ended[0][1], c.want)
			}
			// One line per pass: nothing more arrives after it.
			time.Sleep(100 * time.Millisecond)
			if again := distillEnded.FindAllStringSubmatch(said(), -1); len(again) != 1 {
				t.Errorf("the pass said it ended %d times:\n%s", len(again), said())
			}
		})
	}
}
