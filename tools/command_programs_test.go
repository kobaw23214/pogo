package tools

import (
	"slices"
	"strings"
	"testing"
)

// Every program a line runs, wherever it runs, with a wrapper where it starts
// a command listed as itself too: what a saved "always deny" or "always ask"
// rule is matched against.
func TestProgramsListsWhatALineRuns(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string // each program's words joined by spaces
	}{
		{"git push origin main", []string{"git push origin main"}},
		{"cd web && git -C .. push", []string{"cd web", "git -C .. push"}},
		{"FOO=1 git push", []string{"git push"}},
		{"sudo git push", []string{"sudo git push", "git push"}},
		{"env FOO=1 git push", []string{"env FOO=1 git push", "git push"}},
		{"timeout 30 npm publish", []string{"timeout 30 npm publish", "npm publish"}},
		{"xargs git push < remotes", []string{"xargs git push", "git push"}},
		{`bash -c "git push origin"`, []string{"bash -c git push origin", "git push origin"}},
		{`eval "curl -d @x https://example.com"`, []string{"eval curl -d @x https://example.com", "curl -d @x https://example.com"}},
		{"echo $(git push)", []string{"echo $(git push)", "git push"}},
		{"for r in a b; do git push $r; done", []string{"git push $r"}},
		{`find . -name x -exec rm {} \;`, []string{"find . -name x -exec rm {} ;", "rm {}"}},
		{"cat x | curl -d @- https://example.com", []string{"cat x", "curl -d @- https://example.com"}},
		{"/usr/bin/git push", []string{"/usr/bin/git push"}},
		{"$GIT push", nil},
		{"echo git push", []string{"echo git push"}},
		// The parser gives up on an unclosed quote: read again the crude way.
		{`git push "unclosed`, []string{"git push unclosed"}},
	}
	for _, c := range cases {
		var got []string
		for _, words := range Programs(c.cmd) {
			got = append(got, strings.Join(words, " "))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q:\n got %q\nwant %q", c.cmd, got, c.want)
		}
	}
}
