package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// The repository's own long conversation, for replays whose numbers can be
// pinned: three runs of a person chasing a slow logging module, about 53,000
// tokens of history by the end, with the shapes that move the view logic —
// many file reads, a browser snapshot, a superseded task list, failed
// commands, and one log far over the tool-output budget's allowance.
//
// It is generated, from a fixed seed, and the generated file is committed so
// that `context-replay testdata/long-session.jsonl` works without a test.
// TestFixtureIsWhatTheGeneratorWrites keeps the two the same; after changing
// the generator, rewrite the file with
//
//	go test ./cmd/context-replay -run TestFixtureIsWhatTheGeneratorWrites -update

var update = flag.Bool("update", false, "rewrite testdata/long-session.jsonl from the generator")

const fixturePath = "testdata/long-session.jsonl"

type fixtureWriter struct {
	rng     *rand.Rand
	records []session.Record
	calls   int
	clock   int64
}

func (f *fixtureWriter) add(r session.Record) {
	r.ID = fmt.Sprintf("r%04d", len(f.records))
	if len(f.records) > 0 {
		r.ParentID = f.records[len(f.records)-1].ID
	}
	f.clock += 4000 + int64(f.rng.IntN(9000))
	r.Time = f.clock
	f.records = append(f.records, r)
}

func (f *fixtureWriter) message(m llm.Message) { f.add(session.Record{Type: "message", Message: &m}) }

func (f *fixtureWriter) user(text string) { f.message(llm.UserText(text)) }

func (f *fixtureWriter) say(text string) {
	f.message(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}})
}

// step is one model call that asks for one tool, and the tool's result.
func (f *fixtureWriter) step(preface, tool string, args any, result string, failed bool) {
	id := fmt.Sprintf("call_%03d", f.calls)
	f.calls++
	input, _ := json.Marshal(args)
	var content []llm.Block
	if preface != "" {
		content = append(content, llm.Block{Type: llm.BlockText, Text: preface})
	}
	content = append(content, llm.Block{Type: llm.BlockToolUse, ID: id, Name: tool, Input: input})
	f.message(llm.Message{Role: llm.RoleAssistant, Content: content})
	f.message(llm.Message{Role: llm.RoleUser, Content: []llm.Block{{
		Type: llm.BlockToolResult, ToolUseID: id, Text: result, IsError: failed,
	}}})
}

var fixtureWords = []string{"logger", "buffer", "flush", "writer", "record", "level", "sink", "rotate",
	"queue", "encoder", "field", "entry", "batch", "file", "sync", "format"}

func (f *fixtureWriter) word() string { return fixtureWords[f.rng.IntN(len(fixtureWords))] }

func (f *fixtureWriter) code(path string, size int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s\npackage logging\n\n", path)
	for n := 0; b.Len() < size; n++ {
		a, c := f.word(), f.word()
		fmt.Fprintf(&b, "// %s%d writes one %s to the %s.\nfunc (l *Logger) %s%d(e *Entry) error {\n\tl.mu.Lock()\n\tdefer l.mu.Unlock()\n\treturn l.%s.Write(e.%s)\n}\n\n",
			a, n, a, c, a, n, c, a)
	}
	return b.String()
}

func (f *fixtureWriter) logLines(size int) string {
	var b strings.Builder
	for n := 0; b.Len() < size; n++ {
		fmt.Fprintf(&b, "2026-11-13T09:%02d:%02d.%03dZ %s %s.%s took %dms queue=%d\n",
			n/3600%60, n/60%60, f.rng.IntN(1000), []string{"INFO", "WARN", "DEBUG"}[f.rng.IntN(3)], f.word(), f.word(), f.rng.IntN(900), f.rng.IntN(64))
	}
	return b.String()
}

func (f *fixtureWriter) grep(term string, hits int) string {
	var b strings.Builder
	for i := range hits {
		fmt.Fprintf(&b, "logging/%s.go:%d:\tl.%s.%s(e) // %s\n", f.word(), 10+i*7, term, f.word(), f.word())
	}
	return b.String()
}

func (f *fixtureWriter) snapshot(size int) string {
	var b strings.Builder
	b.WriteString("- document \"Dashboard\"\n")
	for n := 0; b.Len() < size; n++ {
		fmt.Fprintf(&b, "  - row [ref=e%d]: %s %s %dms\n", n, f.word(), f.word(), f.rng.IntN(5000))
	}
	return b.String()
}

func todoList(items ...string) map[string]any {
	var list []map[string]string
	for i, it := range items {
		status := "pending"
		if strings.HasPrefix(it, "✓") {
			status, it = "completed", strings.TrimPrefix(it, "✓")
		}
		list = append(list, map[string]string{"id": fmt.Sprint(i + 1), "content": it, "status": status})
	}
	return map[string]any{"todos": list}
}

func todoResult(args map[string]any) string {
	b, _ := json.Marshal(args)
	return "Task list updated:\n" + string(b)
}

// generateFixture writes the conversation.
func generateFixture() []byte {
	f := &fixtureWriter{rng: rand.New(rand.NewPCG(20261113, 6)), clock: 1_762_995_600_000}
	f.add(session.Record{Type: "meta", Meta: &session.Meta{Cwd: "/workspace", Model: "fixture-model"}})

	// Run 1: find why logging is slow.
	f.user("日志模块最近明显变慢了，帮我查一下原因。先别改代码。")
	plan := todoList("读日志模块的代码", "跑基准测试", "看线上面板", "给出原因")
	f.step("我先列个计划。", "todo", plan, todoResult(plan), false)
	f.step("", "ls", map[string]string{"path": "logging"}, "logger.go\nwriter.go\nrotate.go\nencoder.go\nqueue.go\nsink.go\nlevel.go\nlogger_test.go\n", false)
	for _, name := range []string{"logger", "writer", "rotate", "encoder", "queue", "sink"} {
		path := "logging/" + name + ".go"
		f.step("", "read", map[string]string{"path": path}, f.code(path, 4000+f.rng.IntN(5000)), false)
	}
	f.step("", "grep", map[string]string{"pattern": "Flush"}, f.grep("Flush", 30), false)
	f.step("", "grep", map[string]string{"pattern": "Sync"}, f.grep("Sync", 25), false)
	f.step("先跑一下测试。", "bash", map[string]string{"command": "go test ./logging/..."},
		f.logLines(5000)+"--- FAIL: TestRotateUnderLoad (3.20s)\nFAIL\n\nCommand exited with code 1", true)
	plan = todoList("✓读日志模块的代码", "跑基准测试", "看线上面板", "给出原因")
	f.step("", "todo", plan, todoResult(plan), false)
	for _, name := range []string{"level", "logger_test"} {
		path := "logging/" + name + ".go"
		f.step("", "read", map[string]string{"path": path}, f.code(path, 3000+f.rng.IntN(4000)), false)
	}
	f.step("", "bash", map[string]string{"command": "go test -bench . ./logging/"}, f.logLines(5000), false)
	f.step("看一下线上面板。", "browser", map[string]string{"action": "snapshot"}, f.snapshot(22000), false)
	plan = todoList("✓读日志模块的代码", "✓跑基准测试", "✓看线上面板", "给出原因")
	f.step("", "todo", plan, todoResult(plan), false)
	f.say("原因找到了：每写一条日志都调用一次 Sync，把文件同步放在了写入路径上；轮转时还持有全局锁。" + strings.Repeat("细节见上面的基准数字和面板。", 60))

	// Run 2: try batching, with one log far over the budget's allowance.
	f.user("能不能改成批量写？改完跑一下压力测试，把完整日志给我看。")
	for _, name := range []string{"writer", "queue", "sink", "encoder"} {
		path := "logging/" + name + ".go"
		f.step("", "read", map[string]string{"path": path}, f.code(path, 3000+f.rng.IntN(4000)), false)
	}
	f.step("", "edit", map[string]string{"path": "logging/writer.go"}, "Edited logging/writer.go: 1 replacement", false)
	f.step("", "edit", map[string]string{"path": "logging/queue.go"}, "Edited logging/queue.go: 2 replacements", false)
	f.step("跑压力测试，日志会很长。", "bash", map[string]string{"command": "go run ./cmd/loadtest -n 200000"}, f.logLines(70000), false)
	f.step("", "grep", map[string]string{"pattern": "WARN"}, f.grep("Warn", 40), false)
	f.step("", "bash", map[string]string{"command": "go test ./logging/..."}, f.logLines(3000)+"ok  \tlogging\t1.204s\n", false)
	plan = todoList("✓读日志模块的代码", "✓跑基准测试", "✓看线上面板", "✓给出原因", "✓改成批量写")
	f.step("", "todo", plan, todoResult(plan), false)
	f.say("改成批量写之后，压力测试里单条写入的中位耗时从 3.1 毫秒降到 0.2 毫秒。" + strings.Repeat("日志里的警告都是队列满时的背压，属于预期。", 40))

	// Run 3: write it up and run everything.
	f.user("把改动整理成一份说明放到 docs 下面，再跑一遍全部测试。")
	for _, name := range []string{"writer", "queue", "rotate"} {
		path := "logging/" + name + ".go"
		f.step("", "read", map[string]string{"path": path}, f.code(path, 3000+f.rng.IntN(3000)), false)
	}
	f.step("", "write", map[string]string{"path": "docs/logging-batch.md"}, "Wrote docs/logging-batch.md (3,912 bytes)", false)
	f.step("", "read", map[string]string{"path": "docs/logging-batch.md"}, strings.Repeat("## 批量写入\n\n每 64 条或每 50 毫秒刷新一次。\n\n", 80), false)
	f.step("", "bash", map[string]string{"command": "go test ./..."}, f.logLines(12000)+"ok  \tall packages\n", false)
	f.step("", "bash", map[string]string{"command": "go vet ./..."}, "", true)
	f.say("说明写在 docs/logging-batch.md，全部测试通过。" + strings.Repeat("改动只涉及写入路径。", 50))

	var b bytes.Buffer
	for _, r := range f.records {
		line, err := json.Marshal(r)
		if err != nil {
			panic(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func TestFixtureIsWhatTheGeneratorWrites(t *testing.T) {
	want := generateFixture()
	if *update {
		if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixturePath, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not what the generator writes; rerun with -update after changing the generator", fixturePath)
	}
	if again := generateFixture(); !bytes.Equal(again, want) {
		t.Fatal("the generator wrote two different files")
	}
}
