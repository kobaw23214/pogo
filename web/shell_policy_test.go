package web

import (
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

func TestShellDescribeChecksNoCommandGrants(t *testing.T) {
	for _, mode := range []Mode{ModePlan, ModeStandard, ModeStrict, ModeAuto} {
		p := NewPolicy()
		p.Set(mode, 0)
		if _, allowed, refusal := p.Check(agent.GateRequest{ToolName: tools.ShellDescribeName, Args: json.RawMessage(`{"query":"数据库"}`)}); !allowed || refusal != "" {
			t.Fatalf("inventory in %s mode: %v, %q", mode, allowed, refusal)
		}
		if mode == ModePlan || mode == ModeStrict {
			if _, allowed, _ := p.Check(agent.GateRequest{ToolName: "bash", Args: json.RawMessage(`{"command":"touch report"}`)}); allowed {
				t.Fatalf("inventory granted bash in %s mode", mode)
			}
		}
	}
}

func TestShellObservationDoesNotRequireMutationApproval(t *testing.T) {
	for _, mode := range []Mode{ModeStandard, ModeStrict} {
		policy := NewPolicy()
		policy.Set(mode, 0)
		for _, name := range []string{tools.ShellTasksName, tools.ShellOutputName} {
			if _, allowed := policy.Decide(agent.GateRequest{ToolName: name, Args: json.RawMessage(`{"task_id":"shell_fixture"}`)}); !allowed {
				t.Fatalf("%s should observe an existing task in %s mode", name, mode)
			}
		}
		policy.AllowCommand("approved command")
		if _, allowed := policy.Decide(agent.GateRequest{
			ToolName: tools.ShellStopName,
			Args:     json.RawMessage(`{"task_id":"shell_fixture","command":"approved command"}`),
		}); allowed {
			t.Fatal("an unrelated remembered shell command granted cancellation authority")
		}
		policy.Set(ModeAuto, 0)
		if _, allowed := policy.Decide(agent.GateRequest{ToolName: tools.ShellStopName}); !allowed {
			t.Fatal("explicit fully automatic policy did not apply to shell cancellation")
		}
	}
}

func TestShellStopGrantIsRevokedWithBash(t *testing.T) {
	policy := NewPolicy()
	policy.AllowTool(tools.ShellStopName)
	previous, current := []string{"bash"}, []string{}
	policy.replaceNativeGrants(&previous, &current)
	policy.replaceNativeGrants(&current, &previous)
	if _, allowed := policy.Decide(agent.GateRequest{ToolName: tools.ShellStopName}); allowed {
		t.Fatal("restoring Bash revived a cancelled shell_stop grant")
	}
}

// shell_task is shell_tasks, shell_output and shell_stop in one tool, so the
// policy answers by its action: listing and reading pass as the two read
// tools did, stopping is decided as shell_stop was, in every mode.
func TestShellTaskIsDecidedByItsAction(t *testing.T) {
	call := func(args string) agent.GateRequest {
		return agent.GateRequest{ToolName: tools.ShellTaskName, Args: json.RawMessage(args)}
	}
	for _, mode := range []Mode{ModeStandard, ModeStrict} {
		policy := NewPolicy()
		policy.Set(mode, 0)
		for _, args := range []string{`{"action":"list"}`, `{"action":"output","task_id":"shell_fixture"}`} {
			if _, allowed := policy.Decide(call(args)); !allowed {
				t.Fatalf("shell_task %s should observe without approval in %s mode", args, mode)
			}
		}
		policy.AllowCommand("approved command")
		if _, allowed := policy.Decide(call(`{"action":"stop","task_id":"shell_fixture","command":"approved command"}`)); allowed {
			t.Fatal("an unrelated remembered shell command granted cancellation authority")
		}
		policy.Set(ModeAuto, 0)
		if _, allowed := policy.Decide(call(`{"action":"stop","task_id":"shell_fixture"}`)); !allowed {
			t.Fatal("explicit fully automatic policy did not apply to shell cancellation")
		}
	}
	plan := NewPolicy()
	plan.Set(ModePlan, 0)
	for _, args := range []string{`{"action":"list"}`, `{"action":"output","task_id":"shell_fixture"}`} {
		if _, auto, refusal := plan.Check(call(args)); !auto || refusal != "" {
			t.Fatalf("plan mode: shell_task %s auto = %v, refusal = %q", args, auto, refusal)
		}
	}
	for _, args := range []string{`{"action":"stop","task_id":"shell_fixture"}`, `{}`} {
		if _, auto, refusal := plan.Check(call(args)); auto || refusal != PlanRefusal {
			t.Fatalf("plan mode: shell_task %s auto = %v, refusal = %q", args, auto, refusal)
		}
	}
}

func TestShellTaskGrantIsRevokedWithBash(t *testing.T) {
	policy := NewPolicy()
	policy.AllowTool(tools.ShellTaskName)
	previous, current := []string{"bash"}, []string{}
	policy.replaceNativeGrants(&previous, &current)
	policy.replaceNativeGrants(&current, &previous)
	if _, allowed := policy.Decide(agent.GateRequest{ToolName: tools.ShellTaskName, Args: json.RawMessage(`{"action":"stop","task_id":"shell_fixture"}`)}); allowed {
		t.Fatal("restoring Bash revived a cancelled shell_task grant")
	}
}
