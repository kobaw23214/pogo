package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// What a line's exit status of 0 is the status of. The lines are ones models
// wrote in real runs; a status that is only a filter's or a printer's says
// nothing about the check in front of it.
func TestMaskedCheck(t *testing.T) {
	tests := []struct {
		command string
		masker  string // "" when the status does say something about the line
	}{
		// The check's own status.
		{command: "python3 -m unittest"},
		{command: "go test ./..."},
		{command: "cd e6/amount && python3 -m unittest -v"},
		{command: "python3 -m unittest 2>&1"},
		{command: "make test"},
		{command: "./run_tests.sh"},
		{command: "pytest -q && echo ok"},
		{command: "mkdir -p out; python3 gen.py"},
		{command: "timeout 120 pytest -q"},
		{command: "npm run test:unit"},
		{command: "set -o pipefail; go test ./... | tail -5"},
		{command: "set -euo pipefail\npytest -q | tee out.txt"},
		// Hidden behind a filter: a pipeline's status is its last command's.
		{command: "python3 -m unittest 2>&1 | tail -5", masker: "tail"},
		{command: "cd e6/amount && python3 -m unittest -v 2>&1 | tail -8", masker: "tail"},
		{command: "cd e6/ledger && python3 -m unittest 2>&1 | grep -A 6 \"FAIL\\|ERROR\" | head -60", masker: "head"},
		{command: "npm test -- --run 2>&1 | grep -E 'Tests|passed|failed'", masker: "grep"},
		{command: "go test ./... 2>&1 | tee test.log", masker: "tee"},
		// Hidden behind what runs after it: a list's status is its last command's.
		{command: "python3 -m unittest discover -s tests -t . 2>&1; echo \"EXIT:$?\"", masker: "echo"},
		{command: "python3 -m unittest; echo ---", masker: "echo"},
		{command: "pytest -q\necho done", masker: "echo"},
		{command: "pytest -q; cat report.txt", masker: "cat"},
		{command: "pytest -q; exit 0", masker: "exit"},
		// A test run the status does not speak for hides its result even when
		// something else on the line is known to have succeeded.
		{command: "go build ./... && go test ./... | tail -20", masker: "tail"},
		{command: "python3 -m unittest -v; python3 -c \"from prices import display_price; print(display_price(3.5))\"", masker: "python3"},
		{command: "cp e6/workdays/test_workdays.py /tmp/ && cd /tmp && python3 -m unittest 2>&1 | tail -6", masker: "tail"},
		{command: "cd e6/prices && python3 -m unittest -v 2>&1 | tail -10 && python3 -c \"print(1)\"", masker: "python3"},
		{command: "timeout 60 npx vitest run 2>&1 | tail -15", masker: "tail"},
		{command: "make test; ./report.sh", masker: "./report.sh"},
		// The check's status kept on purpose and handed on: the line's status
		// is the check's after all (the review lane's cases).
		{command: "go test ./... | tail -5; exit ${PIPESTATUS[0]}"},
		{command: "go test ./... | tee log; test ${PIPESTATUS[0]} -eq 0"},
		{command: "go test ./... > out.txt; status=$?; tail out.txt; exit $status"},
		{command: "pytest -q; exit $?"},
		{command: "pytest -q | tail -3; [ \"${PIPESTATUS[0]}\" -eq 0 ]"},
		// Handing on something else is not that.
		{command: "go test ./... | tail -5; exit $other", masker: "exit"},
		// pipefail counts where it is switched on, and from where it is.
		{command: "set +o pipefail; go test ./... | tail -5", masker: "tail"},
		{command: "go test ./... | tail -5 && set -o pipefail", masker: "set"},
		{command: "set -o pipefail; set +o pipefail; go test ./... | tail -5", masker: "tail"},
		// Swallowed: either side of || makes the list succeed.
		{command: "pytest -q || true", masker: "true"},
		{command: "python3 -m unittest || echo failed", masker: "echo"},
		// A real alternative is a check either way.
		{command: "pytest -q || python3 -m unittest"},
		// Nothing but looking: no check to hide, and it counts as it always did.
		{command: "ls -la"},
		{command: "cat notes/plan.md"},
		{command: "grep -n timeout_seconds app/config.py"},
		{command: "ls -la | grep sum"},
		// Looking, through a filter: what the line ran is not known to be a
		// check, and its status is not known at all, so it settles nothing.
		{command: "git status --short | head -20", masker: "head"},
		// Not a plain chain: left alone rather than guessed at.
		{command: "for f in *.py; do python3 -m py_compile \"$f\"; done"},
		{command: "(cd pkg && go test ./...) | tail -5"},
		{command: "echo \"$(pytest -q | tail -1)\""},
		{command: "if ! pytest -q; then echo FAILED; fi"},
		{command: "pytest -q &"},
		{command: "echo 'unterminated"},
		{command: ""},
	}
	for _, tt := range tests {
		masker, masked := maskedCheck(tt.command)
		if masked != (tt.masker != "") || masker != tt.masker {
			t.Errorf("%q: masked by %q (%v), want %q", tt.command, masker, masked, tt.masker)
		}
	}
}

func auditBashLine(id, command string) llm.Response {
	return toolUseResp(id, "bash", `{"command":`+quoteJSON(command)+`}`)
}

func quoteJSON(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case '\n':
			sb.WriteString(`\n`)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// The audit's trigger is "nothing was run since the change". A test run whose
// result went into `tail` exits 0 whether the tests passed or not, and used to
// count as the check: on one model's real runs that happened sixty times and
// the audit was never sent. Such a command is no longer taken for a check that
// passed, and the audit says what the host saw.
func TestCompletionAuditIsNotSatisfiedByAStatusThatIsNotTheChecks(t *testing.T) {
	tests := []struct {
		name    string
		command string
		audited bool
		says    string
	}{
		{name: "the test run's own status", command: "python3 -m unittest"},
		{name: "piped into tail", command: "python3 -m unittest 2>&1 | tail -5", audited: true, says: "`tail`"},
		{name: "followed by echo", command: "python3 -m unittest; echo \"EXIT:$?\"", audited: true, says: "`echo`"},
		{name: "only looking, as before", command: "cat pkg/sum.go"},
	}
	for _, tt := range tests {
		c := &fakeClient{responses: []llm.Response{
			auditWrite("w1", "pkg/sum.go"), auditBashLine("b1", tt.command), final("改好了。"), final("改好了，测试的结果是通过。"),
		}}
		a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

		events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
		if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
			t.Fatalf("%s: EndReason = %q, err = %v", tt.name, end.EndReason, end.Err)
		}
		got := audits(events)
		if (len(got) == 1) != tt.audited {
			t.Errorf("%s: audits = %d, want audited = %v", tt.name, len(got), tt.audited)
			continue
		}
		if !tt.audited {
			continue
		}
		for _, want := range []string{
			"its exit status was that of " + tt.says,
			tt.command,
			"No command whose exit status is a check's own has completed successfully in this run.",
		} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: the audit lacks %q:\n%s", tt.name, want, got[0])
			}
		}
		if strings.Contains(got[0], "No command has completed successfully in this run.") {
			t.Errorf("%s: the audit says nothing was run, and something was:\n%s", tt.name, got[0])
		}
	}
}

// A check run plainly after the masked one settles it: the change has been
// run against, and there is no audit.
func TestCompletionAuditIsSatisfiedOnceTheCheckIsRunPlainly(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "pkg/sum.go"),
		auditBashLine("b1", "python3 -m unittest 2>&1 | tail -5"),
		auditBashLine("b2", "python3 -m unittest"),
		final("改好了，测试通过。"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q (err: %v)", end.EndReason, end.Err)
	}
	if n := len(audits(events)); n != 0 {
		t.Errorf("audits = %d, want none: the check was run and its own status was 0", n)
	}
}

// The reviewer is given every command with how it ended, and is told that an
// exit of 0 is evidence for what the command exercised. Where the 0 is a
// filter's, the status says so, or the reviewer reads a hidden test run as one
// that passed.
func TestFinishReviewIsToldWhoseStatusACommandHas(t *testing.T) {
	bash := &fakeTool{name: "bash", run: func(_ context.Context, raw json.RawMessage) (tools.Result, error) {
		var args struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(raw, &args)
		return tools.Result{Text: "ok", Details: tools.BashDetails{Command: args.Command, ExitCode: 0}}, nil
	}}
	r := &scriptedReviewer{verdicts: []FinishReviewVerdict{{Pass: true}}}
	c := &fakeClient{responses: []llm.Response{
		auditEdit("e1", "a.go"),
		auditBashLine("b1", "go test ./... 2>&1 | tail -5"),
		auditBashLine("b2", "go vet ./..."),
		final("done"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "edit"}, bash), FinishReview: r.review})

	drain(a.Run(context.Background(), "把 a.go 里的函数改个名"))
	if len(r.asked) != 1 || len(r.asked[0].Commands) != 2 {
		t.Fatalf("reviews = %d, commands = %+v", len(r.asked), r.asked)
	}
	hidden, plain := r.asked[0].Commands[0], r.asked[0].Commands[1]
	if want := "exit 0, which is the status of `tail` and not of what ran before it"; hidden.Status != want {
		t.Errorf("status of %q = %q, want %q", hidden.Command, hidden.Status, want)
	}
	if plain.Status != "exit 0" {
		t.Errorf("status of %q = %q, want a plain exit 0", plain.Command, plain.Status)
	}
}
