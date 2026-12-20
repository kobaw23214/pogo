package web

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

// A session compacted while a command it started is still running in the
// background says so in what replaces the transcript: the command, its task
// id and the call that reads its output — by the tool the session declares,
// not one of the three it only keeps for older conversations. It is the
// session's own registry and its own job runner that answer, not a test double.
func TestSessionCompactionSaysWhichBackgroundCommandIsStillRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix shell")
	}
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"sleep 30","run_in_background":true}`),
		textTurn(strings.Repeat("开发服务器起来了，接着做别的。", 2000)),
		textTurn("SUMMARY: 开发服务器在后台跑着。"),
	), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)
	sess.SetPolicy(ModeAuto, 0)

	stream := h.start(sid, "把开发服务器起起来")
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	stream.close()
	sess.wait()
	if sess.shellJobs == nil {
		t.Fatal("the session has no job runner")
	}
	jobs := sess.shellJobs.List(true)
	if len(jobs) != 1 {
		t.Fatalf("running jobs = %+v, want the one background command", jobs)
	}
	defer sess.shellJobs.Stop(jobs[0].TaskID, "test over")

	if _, err := sess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	msgs := sess.agent.Messages()
	text := msgs[0].Content[0].Text
	if len(msgs) != 1 || !strings.Contains(text, "Still running in the background at ") ||
		!strings.Contains(text, "- command "+jobs[0].TaskID+` [shell_task, action "output"], running since `) || !strings.Contains(text, ": sleep 30") {
		t.Fatalf("the continuation does not say the command is still running:\n%s", text)
	}
}
