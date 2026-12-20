package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// DefaultBashTimeout caps runaway commands. pi leaves this open-ended, but an
// unattended server agent needs a ceiling more than it needs the flexibility.
const DefaultBashTimeout = 120 * time.Second

// MaxBashTimeout is the foreground ceiling and the default background ceiling. Ten minutes, chosen to
// match the longest thing a declared tool is allowed to ask for in practice
// (mal.decompile's manifest asks for 600s) while staying far below
// MaxSynthTimeout, which is the loader's outer bound rather than a working
// value.
//
// It exists because the default above was a ceiling the model could raise: the
// timeout argument was applied with no upper bound, so one call could park a
// command for as long as it liked.
const MaxBashTimeout = 600 * time.Second

const envBackgroundBashMaxTimeout = "POGO_BACKGROUND_BASH_MAX_TIMEOUT"

// A session runner reads its deployment limit when it opens. Invalid limits
// keep the normal ten-minute ceiling rather than granting a longer execution.
func configuredBackgroundBashMaxTimeout() time.Duration {
	limit, err := time.ParseDuration(strings.TrimSpace(os.Getenv(envBackgroundBashMaxTimeout)))
	if err != nil || limit <= 0 {
		return MaxBashTimeout
	}
	return min(limit, 24*time.Hour)
}

type Bash struct {
	// Jobs is a host-owned session runner; nil preserves the foreground-only tool.
	Jobs  *ShellJobRunner
	Cwd   string
	Scope *CommandScope
	// ProtectionManifest adds managed document mounts to the normal sandbox
	// without changing its network policy or its existing filesystem grants.
	ProtectionManifest string
	// Timeout overrides the mode's default when non-zero.
	Timeout time.Duration
	// Guard catches accidental directory escapes and Git operations in a child.
	// Main sessions leave it nil; OS sandboxing is a separate control.
	Guard *Guard
	// SpillDir holds output that did not fit in the result. Empty means
	// DefaultSpillDir; New sets it and adds it to the readable roots, which is
	// what makes the path in the note one the model can actually open.
	SpillDir string
	// Slots is where a foreground command waits for room to run
	// (command_slots.go); nil runs it at once.
	Slots *CommandSlots
}

type bashArgs struct {
	Command string `json:"command" required:"true" description:"Bash command to execute"`
	// Workdir is where to run, relative to the session's directory or absolute.
	// Optional; empty means the session's own directory, which is what every call
	// did before this existed.
	Workdir         string  `json:"workdir,omitempty" description:"Directory to run in, relative or absolute. Defaults to the working directory"`
	Timeout         float64 `json:"timeout,omitempty" description:"Timeout in seconds"`
	RunInBackground bool    `json:"run_in_background,omitempty" description:"Launch a managed background command and return a task ID immediately"`
	YieldAfter      float64 `json:"yield_after,omitempty" description:"Optional seconds to wait before returning a running task ID; does not change the hard timeout"`
	Description     string  `json:"description,omitempty" description:"Short description for a background command"`
	// Escalate is the reason a command needs more than the conversation's
	// boundary. Declared only where escalation exists (CommandScope.CanEscalate).
	Escalate string `json:"escalate,omitempty" description:"Why this command needs to run outside the conversation's boundary"`

	// ceiling, when set, is the process's hard deadline in place of the time
	// limit. Only the session's job runner sets it, for a foreground command it
	// may take over at that limit instead of stopping it (handoff.go).
	ceiling time.Duration
}

func (*Bash) Name() string { return "bash" }

// Description states that the shell does not persist, which is the one thing about
// this tool a model cannot discover and is likely to assume the opposite of: the
// bash tool most models have seen documented keeps one session alive across calls,
// so `cd` there carries over. Here every call is a new `bash -c`, and a model acting
// on the other assumption runs its next command in the wrong directory and gets a
// plausible wrong answer rather than an error.
//
// Chaining is mentioned in the same breath because it is the remedy, not because
// long chains are wanted: output is tail-truncated and one exit code is reported for
// the whole string, so a chain trades attribution for a round trip. Saying "chain
// what depends on the same directory" gets the fix without inviting `a && b && c &&
// d` where the first failure is the one that scrolls off.
//
// workdir is named before the chaining remedy, because for the "run it over there"
// case it is the better answer and the model will otherwise reach for `cd x && …`,
// which it has to get syntactically right, which the guard then has to parse back
// out of the command text, and which spends the exit code and the output budget on
// the `cd`. Codex's shell tool has the same parameter for the same reason. The
// chaining sentence stays because `cd` is still the only answer for the rest of what
// does not persist: environment variables, an activated virtualenv, a shell function.
func (t *Bash) Description() string {
	desc := fmt.Sprintf("Run bash in a fresh shell (foreground default %.0fs). Return the last %d lines or %dKB of combined stdout/stderr. Truncated output includes the full log path. "+
		"Use workdir to change directory. Chain setup with commands that need it (. venv/bin/activate && pytest).",
		t.timeLimit(bashArgs{}).Seconds(), MaxLines, MaxBytes/1024)
	if t.Jobs != nil {
		desc += fmt.Sprintf(" For delayed work, run one command such as {\"command\":\"sleep 60 && date\",\"run_in_background\":true}. "+
			"The default background timeout is %gs. Completion returns here. Use shell_task to list, read or stop tasks.",
			t.timeLimit(bashArgs{RunInBackground: true}).Seconds())
	}
	desc += " Keep generated searches and retry loops bounded."
	if t.Jobs != nil {
		desc += fmt.Sprintf(" A foreground command still running at its timeout is not stopped. You get a background task ID. "+
			"It can run for %.0f seconds total. Use shell_task action=stop to end it earlier. Explicit background tasks stop at their timeout.", MaxBashTimeout.Seconds())
	} else {
		desc += " A timeout terminates the process."
	}
	desc += " After timeout, inspect output and partial effects before retrying or changing the command."
	if !t.Scope.Refuses() {
		desc += currentShellInventory(t.Scope).summary()
	}
	if t.Scope != nil && !t.Scope.Refuses() {
		inside, beyond := "with the network", "the account's other projects"
		switch {
		case t.Scope.Egress != "" && !t.Scope.Network:
			inside, beyond = "with the network only to the hosts this instance allows (package registries and code hosting), through a proxy that answers any other host with 403",
				"the account's other projects, or another host"
		case !t.Scope.Network:
			inside, beyond = "without the network", "the account's other projects, or the network"
		}
		home := t.Scope.Home
		if home == "" {
			home = t.Scope.Cwd
		}
		desc += fmt.Sprintf(" Commands use bash and default to the working directory %q, with HOME=%q and TMPDIR=/tmp, %s. Host paths are accessible only when mounted into this conversation's boundary. Files in HOME survive between calls while its backing directory is retained. Check these current paths when reusing commands from earlier sessions.", t.Scope.Cwd, home, inside)
		desc += " For local project commits, use project_git when offered. It supplies the commit identity. A write to .git/config can report 'Device or resource busy' when the sandbox mounts it read-only; do not change global settings to work around that error."
		if t.Scope.Tmp != "" {
			desc += " Files in /tmp also survive between calls while its backing directory is retained."
		} else {
			desc += " Each call gets a fresh /tmp."
		}
		desc += " Each call has its own PID namespace. Local PIDs and /proc refer to that call's namespace, and detached local child processes share the call's sandbox lifetime. Processes reached over SSH belong to the remote host."
		if t.Scope.CanEscalate && !t.Scope.Network {
			// With the network the default mode asks as it does without a
			// boundary (web/policy.go, quietInsideLocked).
			desc += " Inside it they run without asking."
		}
		if t.Scope.CanEscalate {
			desc += " If a command needs more (" + beyond + "), set escalate to the reason; this conversation's approval rules decide whether confirmation is needed."
		}
	}
	return desc
}

// workdir resolves the requested directory to an absolute path, or returns an
// error the model can act on.
//
// Deliberately *not* run through resolve(): that is the path guard, and bash has
// never had one. Confining workdir while `cd /etc` in the command string still works
// would be a restriction that reads like a boundary without being one, and it would
// refuse the legitimate case this parameter is for — running a build in a checkout
// beside the session's directory. The real boundary for bash is the container, which
// is stated in the type comment and in the Guard's.
//
// What it does check is that the directory exists and is a directory, because the
// alternative is bash failing to start with "chdir: no such file or directory" and
// an exit code of -1: a message about the harness, not about the mistake. The error
// names the resolved path, not the argument, since a relative one is exactly the
// case where the model's mental model of the base directory is what went wrong.
func (t *Bash) workdir(requested string) (string, error) {
	if t.Scope != nil {
		spec, err := normalizedCommandScope(t.Scope, requested)
		return spec.workdir, err
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return t.Cwd, nil
	}
	dir := requested
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(t.Cwd, dir)
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("workdir %s does not exist (resolved from %q against %s): %w",
			dir, requested, t.Cwd, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %s is a file, not a directory", dir)
	}
	return dir, nil
}

// ExecutionMode is Sequential, which is a deliberate divergence from pi (whose
// bash runs in parallel like everything else).
//
// Three reasons. Commands that matter here are already internally parallel
// (`go build`, `go test`, `make -j`), so overlapping them contends on the build
// cache instead of saving time. Two commands writing one output file corrupt it
// and nothing here can detect that. And under the approval gate, N parallel bash
// calls mean N approval prompts at once.
//
// Because a sequential call overlaps nothing in its batch, this also stops a read
// from racing a command that rewrites the file being read. That still holds now that
// a sequential tool no longer serializes its whole batch (agent.segments): what the
// promise was ever about is this call running alone, not its siblings running one at
// a time. And it is load-bearing here rather than decorative — bash writes through
// arbitrary shell commands, which never pass the per-path lock the file tools share,
// so being alone is the only protection there is.
func (*Bash) ExecutionMode() ExecutionMode { return Sequential }

// InputSchema keeps command as the only required field. Codex declares its
// equivalent of workdir required — a consequence of the strict-schema rule that
// every property must be listed, not a judgement that a caller should always supply
// one — and requiring it here would mean every single call carrying a redundant "."
// and every existing transcript becoming invalid against the schema.
func (t *Bash) InputSchema() map[string]any {
	maxTimeout := MaxBashTimeout
	timeoutHelp := "Timeout in seconds; omit or use 0 for the default. Maximum 600 seconds."
	if t.Jobs != nil {
		backgroundLimit := t.timeoutCap(true)
		maxTimeout = max(MaxBashTimeout, backgroundLimit)
		// The two limits differ only where a deployment sets its own background
		// limit; otherwise naming both would repeat one number on every request.
		timeoutHelp = fmt.Sprintf("Total seconds, including waits. Omit for the default. Maximum %g.", MaxBashTimeout.Seconds())
		if backgroundLimit != MaxBashTimeout {
			timeoutHelp = fmt.Sprintf("Total seconds, including waits. Omit for the default. Maximum %g with run_in_background=true, otherwise %g.",
				backgroundLimit.Seconds(), MaxBashTimeout.Seconds())
		}
	}
	props := map[string]any{
		"command": prop("string", "Bash command to execute"),
		"workdir": prop("string", "Relative or absolute directory (default working directory)"),
		"timeout": map[string]any{"type": "number", "minimum": 0, "maximum": maxTimeout.Seconds(), "description": timeoutHelp},
	}
	if t.Jobs != nil {
		props["run_in_background"] = prop("boolean", "Return a managed task ID immediately; completion is reported automatically")
		props["yield_after"] = prop("number", "Seconds to wait before handing the same process to the background (greater than 0, at most 600); hard timeout is unchanged")
		props["description"] = prop("string", "Short description for the background task")
	}
	if t.Scope != nil && t.Scope.CanEscalate {
		props["escalate"] = prop("string", "Why the command needs access beyond this conversation's boundary. Confirmation follows this conversation's approval rules")
	}
	return object([]string{"command"}, props)
}

// Schema returns the JSON schema for bash tool using reflection.
func (t *Bash) Schema() map[string]any {
	schema := GenerateSchema(reflect.TypeOf(bashArgs{}))
	if props, ok := schema["properties"].(map[string]any); ok {
		props["timeout"] = t.InputSchema()["properties"].(map[string]any)["timeout"]
	}
	if t.Jobs == nil {
		if props, ok := schema["properties"].(map[string]any); ok {
			delete(props, "run_in_background")
			delete(props, "yield_after")
			delete(props, "description")
		}
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		if t.Scope != nil && t.Scope.CanEscalate {
			props["escalate"] = t.InputSchema()["properties"].(map[string]any)["escalate"]
		} else {
			delete(props, "escalate")
		}
	}
	return schema
}

// Execute runs the command without an observer. It delegates so that there is a
// single implementation to get right; see StreamingTool.
func (t *Bash) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	return t.ExecuteStreaming(ctx, raw, nil)
}

// ExecuteStreaming runs the command, reporting output as it appears.
//
// bash is the only built-in that implements this, and the reason is `go test`:
// a command that takes a minute used to show nothing at all until it finished, so
// there was no way to tell a slow test suite from a hung one.
func (t *Bash) ExecuteStreaming(ctx context.Context, raw json.RawMessage, onPartial func(Partial)) (Result, error) {
	var a bashArgs
	if err := unmarshal(raw, &a); err != nil {
		return Result{}, err
	}
	if a.YieldAfter < 0 || a.YieldAfter > MaxBashTimeout.Seconds() || math.IsNaN(a.YieldAfter) || math.IsInf(a.YieldAfter, 0) {
		return Result{}, errors.New("yield_after must be between 0 and 600 seconds")
	}
	if err := t.checkEscalate(a); err != nil {
		return Result{}, err
	}
	if a.RunInBackground || a.YieldAfter > 0 {
		if t.Jobs == nil {
			return Result{}, errors.New("background shell execution is unavailable in this session")
		}
		if strings.TrimSpace(a.Command) == "" {
			return Result{}, errors.New("command must not be empty")
		}
		if err := t.Guard.Check(a.Command); err != nil {
			return Result{}, err
		}
		dir, err := t.workdir(a.Workdir)
		if err != nil {
			return Result{}, err
		}
		if err := t.Guard.CheckDir(dir, a.Workdir); err != nil {
			return Result{}, err
		}
		a.Workdir = dir
		return t.Jobs.dispatch(ctx, t, a, onPartial)
	}
	// A slot first (command_slots.go): waiting for one comes before the
	// command's own time limit starts, and stopping the run stops the wait.
	// Given back when the command ends — or when the runner takes it over as
	// a background job, which counts against the background's own limits.
	release, err := t.Slots.take(ctx, onPartial)
	if err != nil {
		return Result{}, err
	}
	defer release()
	if t.Jobs != nil {
		// Still a foreground command, and it costs what one always did; the
		// runner is there for the moment it reaches its time limit.
		return t.Jobs.foreground(ctx, t, a, onPartial)
	}
	return t.executeCommand(ctx, a, onPartial, nil)
}

// Only commands deliberately launched as managed background work have the
// background budget. A later yield or timeout handoff keeps its original one.
func (t *Bash) timeoutCap(background bool) time.Duration {
	if background && t.Jobs != nil && t.Jobs.backgroundMaxTimeout > 0 {
		return t.Jobs.backgroundMaxTimeout
	}
	return MaxBashTimeout
}

func (t *Bash) timeLimit(a bashArgs) time.Duration {
	limit := t.timeoutCap(a.RunInBackground)
	if a.Timeout > 0 {
		// Clamp seconds before converting: a very large input overflows a duration.
		return max(time.Nanosecond, time.Duration(min(a.Timeout, limit.Seconds())*float64(time.Second)))
	}
	if a.RunInBackground {
		if t.Timeout > 0 {
			return min(t.Timeout, limit)
		}
		return min(MaxBashTimeout, limit)
	}
	if t.Timeout > 0 {
		return t.Timeout
	}
	return DefaultBashTimeout
}

func (t *Bash) executeCommand(ctx context.Context, a bashArgs, onPartial func(Partial), rawOutput io.Writer) (Result, error) {
	if strings.TrimSpace(a.Command) == "" {
		return Result{}, fmt.Errorf("command must not be empty")
	}
	if err := t.checkEscalate(a); err != nil {
		return Result{}, err
	}
	// Checked before anything runs, and before the timeout is even resolved: a
	// refused command must leave no trace at all.
	if err := t.Guard.Check(a.Command); err != nil {
		return Result{}, err
	}
	dir, err := t.workdir(a.Workdir)
	if err != nil {
		return Result{}, err
	}
	// The guard has to see workdir as well as the command, and this is the part of
	// adding the parameter that is not free. Its `cd` check works by parsing an
	// absolute target back out of the command text; a workdir field reaches the same
	// place without ever appearing there, so leaving it unchecked would turn a new
	// convenience into a hole in the one containment a subagent has.
	if err := t.Guard.CheckDir(dir, a.Workdir); err != nil {
		return Result{}, err
	}

	timeout := t.timeLimit(a)
	// The process's own deadline is the time limit, unless the runner has
	// taken that decision on itself and left only the ceiling here.
	deadline := timeout
	if a.ceiling > 0 {
		deadline = a.ceiling
	}

	// CommandContext ties the child process to the cancellation chain, so Ctrl-C
	// on the agent kills the command instead of orphaning it.
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	// The command string is passed as a single argv element to bash -c, never
	// interpolated into a larger shell string, so there is nothing to escape.
	cmd := exec.CommandContext(runCtx, "bash", "-c", a.Command)
	cmd.Dir = dir
	// Confine it, if this platform and deployment can. Placed after Dir because
	// the policy is built around it, and before everything below because those
	// all describe "the child process" — which, once this returns, is bubblewrap
	// rather than bash. Nothing below has to know that: signalling the group
	// still stops the work, because the group leader is bwrap and its PID
	// namespace dies with it.
	//
	// Isolation or host-protection failures must surface before execution. A
	// refused capability has no command exit code and never falls back unconfined.
	// Under the limits on what one command may take of the machine
	// (command_limits.go).
	limits := commandLimitsForModel()
	wrap := func(cmd *exec.Cmd) error { return wrapCommandLimited(cmd, inheritedCommandProtection(cmd), limits) }
	if t.ProtectionManifest != "" {
		wrap = func(cmd *exec.Cmd) error { return wrapCommandLimited(cmd, t.ProtectionManifest, limits) }
	}
	if t.Scope != nil {
		scope := *t.Scope
		scope.Limits = limits
		if scope.ProtectionManifest == "" {
			scope.ProtectionManifest = t.ProtectionManifest
		}
		if strings.TrimSpace(a.Escalate) != "" {
			// Authorized by the conversation's approval rules: the network,
			// and the account workspace writable. Still
			// the scope: other accounts and the server stay out of reach.
			scope.Network = true
			if scope.WideCwd != "" {
				scope.Wide = func() bool { return true }
			}
		}
		wrap = func(cmd *exec.Cmd) error { return WrapScopedCommand(cmd, &scope) }
	}
	if err := wrap(cmd); err != nil {
		return commandUnavailableResult(err)
	}
	// What makes looking not write (commandReadEnv). Both sandboxes clear the
	// environment and set their own, with it in; this is for no sandbox at
	// all, where the command inherits the server's.
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, commandReadEnv()...)
	// Kill the whole process group, not just bash.
	//
	// The default behaviour signals the direct child only, so `sleep 45` inside
	// `bash -c` survives, gets reparented to init, and keeps running after the
	// agent thinks it stopped. For a coding agent that is the common case, not an
	// edge one: cancelling a turn has to stop the `go test` it launched.
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return KillGroup(cmd) }
	// Give the group a moment to die on its own, then stop waiting on pipes a
	// stubborn grandchild might still hold open.
	cmd.WaitDelay = 2 * time.Second
	capture := newOutputCapture(t.SpillDir, "bash", cancel)
	if t.Scope != nil && !t.Scope.SpillToHost {
		capture, err = newScopedOutputCapture(t.Scope.Cwd, "bash", cancel)
		if err != nil {
			return Result{}, err
		}
	}
	sink := newPartialSink(capture, onPartial)
	var outputSink io.Writer = sink
	if rawOutput != nil {
		outputSink = io.MultiWriter(rawOutput, sink)
	}
	cmd.Stdout = outputSink
	cmd.Stderr = outputSink

	started := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(started)
	// Flush before rendering, so the last lines are not held back by coalescing.
	// Run has returned, so nothing else will write to the sink.
	k := sink.close()
	output, note := k.Content, k.Note
	details := BashDetails{TotalLines: k.TotalLines, Truncated: k.Truncated, FullOutputPath: k.Path}
	details.Command = a.Command
	// Recorded as the resolved absolute path rather than what the model typed, and
	// only when it differs from the session's directory: "." and "" describe the
	// default, and a card announcing the default on every call says nothing.
	if dir != t.Cwd {
		details.Workdir = dir
	}
	details.DurationMS = elapsed.Milliseconds()
	details.ExitCode = -1
	if cmd.ProcessState != nil {
		details.ExitCode = cmd.ProcessState.ExitCode()
	}
	// Recorded so the card can say the command ran confined rather than leaving
	// anyone to infer the boundary from the failure text. True even when the
	// command failed: a refusal by the sandbox is still the sandbox working.
	if t.Scope != nil {
		details.Sandboxed = true
	} else {
		details.Sandboxed = InitSandbox().Active()
	}

	// Details travel with the error too: a failed command's exit code and output
	// are exactly what the UI needs to show.
	fail := func(status string) (Result, error) {
		// Scoped execution is recorded in Details and described by the tool.
		// A process exit alone does not identify a sandbox denial, especially
		// when stderr came from a remote command such as ssh.
		if t.Scope == nil {
			if ann := annotateSandboxFailure(output); ann != "" {
				note += ann
			}
		}
		return Result{Details: details}, errors.New(withStatus(output, note, status))
	}
	switch {
	case sink.output.Err() != nil:
		return fail(sink.output.Err().Error())
	case errors.Is(context.Cause(ctx), errTimeLimit):
		// The runner stopped it at its time limit because it could not take it
		// over (handoff.go). To the caller that is the timeout it always was.
		details.TimedOut = true
		return fail(fmt.Sprintf("Command timed out after %.0f seconds", timeout.Seconds()))
	case ctx.Err() != nil:
		return fail("Command aborted")
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		details.TimedOut = true
		return fail(fmt.Sprintf("Command timed out after %.0f seconds", deadline.Seconds()))
	case runErr != nil:
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			// Annotate the host's error only. The session stream and the
			// background task's saved log remain the original process bytes.
			if !k.Truncated {
				if name := missingShellDependency(a.Command, output, exit.ExitCode()); name != "" {
					if hint := shellMissingHint(t.Scope, name); hint != "" {
						note += "\n" + hint
					}
				}
			}
			return fail(fmt.Sprintf("Command exited with code %d", exit.ExitCode()))
		}
		return fail(runErr.Error())
	}

	if output == "" {
		return Result{Text: "(no output)", Details: details}, nil
	}
	return Result{Text: output + note, Details: details}, nil
}

func withStatus(output, note, status string) string {
	if output == "" {
		return status
	}
	return output + note + "\n\n" + status
}

// checkEscalate refuses a request to leave a boundary that does not exist or
// does not allow it, before anything else is looked at.
func (t *Bash) checkEscalate(a bashArgs) error {
	if strings.TrimSpace(a.Escalate) != "" && (t.Scope == nil || !t.Scope.CanEscalate) {
		return errors.New("escalate is not available here: this conversation's commands have no boundary to step outside")
	}
	return nil
}
