package web

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/catalog"
)

// When one conversation's workspace cannot be given the boundary, on a host
// that can build one, the reason is said.
//
// The host-wide case is reported at start-up and on the settings page. This is
// the other one: bubblewrap works, and this workspace is one the boundary
// refuses — its path goes through a symlink (a data directory linked onto
// another disk), or it is the server's own home. Then a single-account host
// runs that conversation's commands in the shared sandbox, and a host with
// several accounts gives the conversation no commands at all. Either way the
// reason was dropped: nothing in the log, and the settings page went on saying
// that every conversation has its own boundary. An operator who upgraded saw
// conversations without a shell, or believed in a boundary that was not there,
// and had nothing to go on.
// A workspace root reached through a symbolic link keeps every conversation
// out of the boundary; the host's report names the link and the real path.
func TestWorkspaceRootThroughALinkIsNamed(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	link := filepath.Join(dir, "link")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	why := workspaceRootAlias(link)
	for _, want := range []string{link, data, "symbolic link"} {
		if !strings.Contains(why, want) {
			t.Errorf("the reason lacks %q: %q", want, why)
		}
	}
	for _, root := range []string{data, filepath.Join(dir, "missing"), ""} {
		if why := workspaceRootAlias(root); why != "" {
			t.Errorf("%q: %q, want nothing to say", root, why)
		}
	}
}

func TestAWorkspaceTheBoundaryRefusesIsSaidOnce(t *testing.T) {
	var log bytes.Buffer
	saved := scopeLog
	scopeLog = &log
	t.Cleanup(func() { scopeLog = saved })
	reason := errors.New("session command isolation: command scope directory must not traverse a symlink")

	single := &Manager{}
	scope, noShell := single.scopeUnavailable("/srv/pogo-link/work", reason)
	if scope != nil || noShell {
		t.Fatalf("a single-account host: scope %v, no commands %v; want the shared sandbox", scope, noShell)
	}
	line := log.String()
	for _, want := range []string{"/srv/pogo-link/work", "must not traverse a symlink", "shared sandbox"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line for a single-account host lacks %q: %q", want, line)
		}
	}
	if strings.Count(line, "\n") != 1 {
		t.Errorf("want one line, got %q", line)
	}
	// The same workspace again says nothing new: every command-running
	// conversation in it would otherwise repeat the line.
	single.scopeUnavailable("/srv/pogo-link/work", reason)
	if got := log.String(); got != line {
		t.Errorf("the same refusal was reported twice: %q", got)
	}
	// Another workspace is another line.
	single.scopeUnavailable("/srv/pogo-link/other", reason)
	if got := strings.Count(log.String(), "\n"); got != 2 {
		t.Errorf("a second workspace: %d lines, want 2: %q", got, log.String())
	}

	log.Reset()
	cat, err := catalog.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cat.Close() })
	several := &Manager{cfg: Config{Catalog: cat}}
	scope, noShell = several.scopeUnavailable("/srv/pogo-link/users/ab12/project", reason)
	if scope != nil || !noShell {
		t.Fatalf("a host with several accounts: scope %v, no commands %v; want no commands", scope, noShell)
	}
	line = log.String()
	for _, want := range []string{"/srv/pogo-link/users/ab12/project", "must not traverse a symlink", "no command tool"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line for a host with several accounts lacks %q: %q", want, line)
		}
	}
	if strings.Contains(line, "shared sandbox") {
		t.Errorf("a host with several accounts never falls back to the shared sandbox: %q", line)
	}
}
