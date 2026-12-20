package tools

import (
	"slices"
	"testing"
)

func TestRuleWord(t *testing.T) {
	cases := map[string]string{
		"git":             "git",
		"./build.sh":      "./build.sh",
		"--force-with=x":  "--force-with=x",
		"a@b:c/d,e%f+g=h": "a@b:c/d,e%f+g=h",
		"报告.md":           "报告.md",
		"$HOME/x":         "$HOME/x", // written as it was: an expansion is not a quoting matter
		"*.go":            "*.go",
		"":                "''",
		"fix bug":         "'fix bug'",
		"it's":            `'it'\''s'`,
		`say "hi"`:        `'say "hi"'`,
		`a\b`:             `'a\b'`,
		"tab\there":       `$'tab\there'`,
		"x\ngit push":     `$'x\ngit push'`,
		"\x1b[31m":        `$'\x1b[31m'`,
		"bad\xffbyte":     `$'bad\xffbyte'`,
	}
	for in, want := range cases {
		if got := RuleWord(in); got != want {
			t.Errorf("RuleWord(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestRuleTextOfACommand(t *testing.T) {
	cases := map[string]string{
		`git commit -m "fix bug"`:        `git commit -m 'fix bug'`,
		`  go   test   ./...  `:          `go test ./...`,
		`echo x > .git/config`:           `echo x > .git/config`,
		`go test ./... 2>&1`:             `go test ./... 2>&1`,
		`cat < in.txt >> "out file"`:     `cat < in.txt >> 'out file'`,
		`ls >&2`:                         `ls >&2`,
		`"git" 'push'`:                   `git push`,
		`printf '%s\n' "a b"`:            `printf '%s\n' 'a b'`,
		`echo 'line one` + "\n" + `two'`: `echo $'line one\ntwo'`,
	}
	for in, want := range cases {
		line := ParseCommandLine(in)
		if len(line.Commands) == 0 {
			t.Fatalf("%q: no command", in)
		}
		if got := CommandRuleText(line.Commands[0]); got != want {
			t.Errorf("%q reads %s, want %s", in, got, want)
		}
	}
}

func TestRulePieces(t *testing.T) {
	texts := func(command string) []string {
		var out []string
		for _, p := range RulePieces(command) {
			out = append(out, p.Text())
		}
		return out
	}
	cases := []struct {
		command string
		want    []string
	}{
		{"git push", []string{"git push"}},
		{"cd app && git push origin main", []string{"cd app", "git push origin main"}},
		{"sudo git push", []string{"sudo git push", "git push"}},
		{"env FOO=1 timeout 5 git push", []string{"env FOO=1 timeout 5 git push", "git push"}},
		{`bash -c 'git push && ls'`, []string{"bash -c 'git push && ls'", "git push", "ls"}},
		{"echo $(git push)", []string{"echo $(git push)", "git push"}},
		{`find . -name x -exec rm -rf {} \;`, []string{"find . -name x -exec rm -rf {} ;", "rm -rf {}"}},
		{"ssh host 'git push origin'", []string{"ssh host 'git push origin'", "git push origin"}},
		{"$GIT push", []string{"$GIT push"}}, // a program from a variable is kept as written
		{`echo "$HOME/my dir"`, []string{`echo "$HOME/my dir"`}},
		{"> .git/config", []string{"> .git/config"}}, // a redirection on its own
		{"git push > log 2>&1", []string{"git push > log 2>&1"}},
		{"git push; git push", []string{"git push"}},  // the same command once
		{"echo 'unclosed", []string{"echo unclosed"}}, // read again the crude way
	}
	for _, c := range cases {
		if got := texts(c.command); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.command, got, c.want)
		}
	}
}
