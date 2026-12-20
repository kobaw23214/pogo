package tools

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestMissingShellDependency(t *testing.T) {
	const notFound = "bash: line 1: jq: command not found\n"
	const traceback = "Traceback (most recent call last):\n  File \"<string>\", line 1, in <module>\nModuleNotFoundError: No module named 'pandas'\n"
	const module = "/opt/venv/bin/python3: No module named pytest\n"
	for _, tc := range []struct {
		cmd, output string
		code        int
		want        string
	}{
		{"jq . input.json", notFound, 127, "jq"},
		{"redis-cli --help", "/bin/bash: redis-cli: command not found\n", 127, "redis-cli"},
		{"jq", notFound, 1, ""},
		{"jq", "bash: line 1: jq: Permission denied", 126, ""},
		{"jq", "another process\n" + notFound, 127, ""},
		{"exit 127", "", 127, ""},
		{"ssh server jq", notFound, 127, ""},
		{"ssh server false; jq", notFound, 127, ""},
		{"ssh server python3", traceback, 1, ""},
		{"bash -c 'jq .'", notFound, 127, ""},
		{"echo $(jq .)", notFound, 127, ""},
		{"jq | cat", notFound, 127, ""},
		{"PATH=/tmp jq", notFound, 127, ""},
		{"$cmd", notFound, 127, ""},
		{"'bad;cmd'", "bash: line 1: bad;cmd: command not found", 127, ""},
		{"python3 -c 'import pandas'", traceback, 1, "python:pandas"},
		{"python <<'PY'\nimport pandas\nPY", traceback, 1, "python:pandas"},
		{"/opt/venv/bin/python3.11 script.py", traceback, 1, "python:pandas"},
		{"python3 -m pytest", module, 1, "python:pytest"},
		{"python3 -m unittest", module, 1, ""},
		{"python3 script.py", traceback, 127, ""},
		{"python3 script.py", "ModuleNotFoundError: No module named 'pandas'", 1, ""},
		{"python3 script.py", strings.ReplaceAll(traceback, "pandas", "pandas.inner"), 1, ""},
		{"python3 script.py", strings.ReplaceAll(traceback, "pandas", "untrusted input"), 1, ""},
	} {
		if got := missingShellDependency(tc.cmd, tc.output, tc.code); got != tc.want {
			t.Errorf("command %q, status %d: got %q, want %q", tc.cmd, tc.code, got, tc.want)
		}
	}
}

func TestPythonMissingHintOnlyForInterpreterError(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("requires Python 3")
	}
	f := newHandoffFixture(t, 0)
	_, err := f.run(t, "python3 -S -c 'import pogo_missing_fixture_824e3d'", nil)
	if err == nil || !strings.Contains(err.Error(), "python:pogo_missing_fixture_824e3d") ||
		!strings.Contains(err.Error(), "shell_describe") || !strings.HasSuffix(err.Error(), "Command exited with code 1") {
		t.Fatalf("missing import hint or status: %v", err)
	}
	_, err = f.run(t, `printf 'bash: line 1: jq: command not found\n'; exit 127`, nil)
	if err == nil || strings.Contains(err.Error(), "shell_describe") {
		t.Fatalf("compound command unexpectedly suggested a local dependency: %v", err)
	}
}

func TestShellMissingHintReachesForegroundAndBackgroundWithoutChangingOutput(t *testing.T) {
	f := newHandoffFixture(t, 0)
	const command = "pogo_missing_fixture_824e3d"
	var partial strings.Builder
	res, err := f.run(t, command, func(p Partial) { partial.WriteString(p.Text) })
	if err == nil || res.Details.(BashDetails).ExitCode != 127 ||
		!strings.Contains(err.Error(), "command not found") || !strings.Contains(err.Error(), "shell_describe") ||
		!strings.HasSuffix(err.Error(), "Command exited with code 127") {
		t.Fatalf("missing foreground diagnostic or status: %v, %v", res.Details, err)
	}
	if !strings.Contains(partial.String(), command) || strings.Contains(partial.String(), "shell_describe") {
		t.Fatalf("changed raw stream: %q", partial.String())
	}
	raw, _ := json.Marshal(bashArgs{Command: command, RunInBackground: true})
	if _, err := f.bash.Execute(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	record := awaitRecord(t, f.completed, "missing command")
	if record.Status != "failed" || record.ExitCode == nil || *record.ExitCode != 127 || !strings.Contains(record.Error, "shell_describe") {
		t.Fatalf("missing background diagnostic or status: %+v", record)
	}
	log, err := f.runner.Output(record.TaskID, 0, 1024)
	if err != nil || log.Output != partial.String() || record.OutputTail != log.Output {
		t.Fatalf("changed raw task output: %q, %q, %v", log.Output, record.OutputTail, err)
	}
}
