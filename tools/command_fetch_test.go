package tools

import (
	"slices"
	"testing"
)

// A command that brings another machine's words into its output is a fetch,
// wherever in the line it runs.
func TestFetchFragmentsFindsWhatFetches(t *testing.T) {
	for _, c := range []struct {
		command string
		want    []string
	}{
		{`curl https://example.com/page`, []string{`curl https://example.com/page`}},
		{`curl -s "https://api.example.com/v1/items?limit=5" | jq .`, []string{`curl -s "https://api.example.com/v1/items?limit=5"`}},
		{`wget -qO- example.com`, []string{`wget -qO- example.com`}},
		{`http GET example.org/api`, []string{`http GET example.org/api`}},
		{`lynx -dump https://example.com`, []string{`lynx -dump https://example.com`}},
		{`gh issue view 12`, []string{`gh issue`}},
		{`gh api repos/o/r/issues`, []string{`gh api`}},
		{`glab mr view 3`, []string{`glab mr`}},
		// Behind a wrapper, in a substitution, in the script of a shell.
		{`sudo -u build timeout 20 curl https://example.com`, []string{`curl https://example.com`}},
		{`echo "$(curl -s https://example.com/a)"`, []string{`curl -s https://example.com/a`}},
		{`bash -c 'cd /tmp && wget https://example.com/x'`, []string{`wget https://example.com/x`}},
		{`/usr/bin/curl https://example.com`, []string{`/usr/bin/curl https://example.com`}},
		// An address the shell fills in could be anywhere; so could one that
		// is not written on the line at all.
		{`curl "$URL"`, []string{`curl "$URL"`}},
		{`curl -K request.conf`, []string{`curl -K request.conf`}},
		{`curl http://localhost:3000/x https://example.com/y`, []string{`curl http://localhost:3000/x https://example.com/y`}},
		// The private network is somewhere else too.
		{`curl http://192.168.1.10/status`, []string{`curl http://192.168.1.10/status`}},
		{`curl http://169.254.169.254/latest/meta-data/`, []string{`curl http://169.254.169.254/latest/meta-data/`}},
		// Unquoted brackets are a pattern to the shell: what it becomes is
		// not written on the line.
		{`curl http://[::1]:9000/`, []string{`curl http://[::1]:9000/`}},
	} {
		if got := FetchFragments(c.command); !slices.Equal(got, c.want) {
			t.Errorf("%s\n got %q\nwant %q", c.command, got, c.want)
		}
	}
}

// What stays on this machine, asks nothing, or only brings files is not one.
func TestFetchFragmentsLeavesTheRestAlone(t *testing.T) {
	for _, command := range []string{
		`ls -la`, `go test ./...`, `git status`,
		// This machine's own servers.
		`curl localhost:3000/health`, `curl -s http://127.0.0.1:8080/api | jq .`, `wget -qO- "http://[::1]:9000/"`,
		`curl http://app.localhost:5173/`, `curl localhost`, `curl -H "Accept: text/plain" http://0.0.0.0:4000/x`,
		// The client asked about itself.
		`curl --version`, `wget --help`, `curl`, `gh --version`, `gh help`, `gh auth status`, `gh config get editor`,
		// Files, not words: left to the conversation's own reading of them.
		`git clone https://example.com/o/r.git`, `git pull`, `git fetch origin`, `npm install`, `pip install requests`,
		// The name as an argument is not the program.
		`echo curl https://example.com`, `grep -r curl .`, `man wget`, `command -v curl`, `which gh`,
	} {
		if got := FetchFragments(command); len(got) > 0 {
			t.Errorf("%s: a fetch was found: %q", command, got)
		}
	}
}

// Text the parser cannot finish is read again the crude way, as the other
// tables do, rather than not at all.
func TestFetchFragmentsReadsAnUnfinishedLine(t *testing.T) {
	if got := FetchFragments(`curl https://example.com "unterminated`); len(got) == 0 {
		t.Error("an unfinished line with a fetch in it was passed over")
	}
	// Here the parser reads everything after the quote as one string, and
	// only the crude reading finds the program.
	if got := FetchFragments(`echo "unterminated; curl https://example.com`); !slices.Equal(got, []string{"curl https://example.com"}) {
		t.Errorf("a fetch after an unfinished quote: %q", got)
	}
	if got := FetchFragments(`ls "unterminated`); len(got) > 0 {
		t.Errorf("an unfinished line without one: %q", got)
	}
}

func TestLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "localhost.": true, "app.localhost": true,
		"127.0.0.1": true, "127.8.9.10": true, "::1": true, "0.0.0.0": true, "::": true,
		"example.com": false, "localhost.example.com": false, "10.0.0.1": false, "192.168.0.1": false,
		"169.254.169.254": false, "notlocalhost": false, "": false,
	} {
		if got := loopbackHost(host); got != want {
			t.Errorf("%q: loopback %v, want %v", host, got, want)
		}
	}
}
