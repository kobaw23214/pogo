package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A delayed command is already a session task once Bash returns its ID. The
// foreground turn can finish while the job is still waiting.
func TestDelayedBashCanFinishTurnWithOneToolCall(t *testing.T) {
	jobs, err := tools.NewShellJobRunner(t.Context(), t.TempDir(), tools.ShellJobHooks{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jobs.Close)
	response := toolCalls("bash")
	response.Message.Content[0].Input = json.RawMessage(`{"command":"sleep 180 && TZ=Asia/Shanghai date","run_in_background":true}`)
	client := &fakeClient{responses: []llm.Response{response}}
	a := newWithEvidence(Config{Client: client, Registry: tools.NewRegistry(
		&tools.Bash{Cwd: t.TempDir(), Jobs: jobs}, &tools.ShellTask{Jobs: jobs}, &tools.Todo{},
	)})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	end := endOf(t, drain(a.Run(ctx, "三分钟后在后台看上海时间")))
	if end.EndReason != EndCompleted || client.callCount() != 2 {
		t.Fatalf("end=%q model requests=%d, want the command and its acknowledgement", end.EndReason, client.callCount())
	}
	if active := jobs.List(true); len(active) != 1 || !active[0].Background {
		t.Fatalf("expected one live background shell job after turn end, got %+v", active)
	}
}
