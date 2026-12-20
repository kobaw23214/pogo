package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// A boundary's /etc/passwd and /etc/group name the user its commands run as
// and nobody else.
func TestScopePasswdGroupNamesOnlyTheUser(t *testing.T) {
	passwd, group := scopePasswdGroup(1000, 1000, "/srv/sandbox/ab12/home")
	if want := "pogo:x:1000:1000::/srv/sandbox/ab12/home:/bin/bash\n"; passwd != want {
		t.Errorf("passwd:\n%s", passwd)
	}
	if want := "pogo:x:1000:\n"; group != want {
		t.Errorf("group:\n%s", group)
	}
	// A server that runs as root is root inside too.
	passwd, group = scopePasswdGroup(0, 0, "/work")
	if passwd != "root:x:0:0::/work:/bin/bash\n" || group != "root:x:0:\n" {
		t.Errorf("as root:\n%s%s", passwd, group)
	}
}

// The list of /etc entries a boundary shows stays a list of public files:
// nothing about accounts, keys, or what a deployment configured for itself.
func TestScopeSystemFilesArePublic(t *testing.T) {
	for _, file := range scopeSystemFiles {
		if !strings.HasPrefix(file, "/etc/") {
			t.Errorf("%s is not under /etc", file)
		}
		for _, private := range []string{"passwd", "shadow", "group", "sudoers", "ssh", "private", "machine-id", "gitconfig",
			"npmrc", "pip", "environment", "security", "pam", "krb5", "wgetrc", "netrc", "docker", "kube", "systemd", "default"} {
			if strings.Contains(strings.TrimPrefix(file, "/etc/"), private) {
				t.Errorf("%s: %q does not belong in a boundary", file, private)
			}
		}
	}
}

// Looking must not write: the bash tool runs every command with
// GIT_OPTIONAL_LOCKS=0, so git status does not rewrite .git/index on the way
// — outside a boundary and inside one. The other variables a command gets
// are as before.
func TestCommandsRunWithGitOptionalLocksOff(t *testing.T) {
	res, err := (&Bash{Cwd: t.TempDir()}).Execute(context.Background(), args(t, map[string]any{
		"command": `echo "locks=$GIT_OPTIONAL_LOCKS home=${HOME:+set}"`,
	}))
	if err != nil {
		t.Skipf("commands do not run here: %v", err)
	}
	if !strings.Contains(res.Text, "locks=0") || !strings.Contains(res.Text, "home=set") {
		t.Errorf("the command's environment: %q", res.Text)
	}
	if got := scopedEnvironment(nil, "/w"); !slices.Contains(got, "GIT_OPTIONAL_LOCKS=0") {
		t.Errorf("inside a boundary: %q", got)
	}
	if got := sandboxEnv(nil, map[string]string{"HOME": "/h"}); !slices.Contains(got, "GIT_OPTIONAL_LOCKS=0") || !slices.Contains(got, "HOME=/h") {
		t.Errorf("inside the generic sandbox: %q", got)
	}
}
