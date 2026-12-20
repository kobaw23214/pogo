//go:build linux

package tools

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// In a real boundary behind the egress proxy: the command's proxy variables
// point at the bridge, an allowed host is reached through it, a host off the
// list is refused by it, and the host's own loopback is out of reach directly
// (the boundary has a network of its own). A command approved to escalate
// has the network directly and no proxy.
func TestCommandScopeLinuxEgressOnlyThroughTheProxy(t *testing.T) {
	requireCommandScopeIntegration(t)
	echo := startEgressEcho(t)
	socket := startEgressProxy(t, []string{"allowed.test:" + strconv.Itoa(echo)}, loopbackCountsAsPublic)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	connect := `exec 3<>/dev/tcp/127.0.0.1/3128 || { echo "%[1]s=no-bridge"; exit 0; }
printf 'CONNECT %[2]s HTTP/1.1\r\n\r\n' >&3; IFS= read -r line <&3; echo "%[1]s=${line%%$'\r'}"; exec 3>&-
`
	script := fmt.Sprintf(connect, "allowed", fmt.Sprintf("allowed.test:%d", echo)) +
		fmt.Sprintf(connect, "refused", "elsewhere.test:443") +
		fmt.Sprintf(`if (exec 4<>/dev/tcp/127.0.0.1/%d) 2>/dev/null; then echo direct=reached; else echo direct=unreachable; fi
echo "proxy=${HTTPS_PROXY:-none}"
`, echo)
	out, err := runScopedFixture(t, &CommandScope{Cwd: ws, Egress: socket}, ws, "/bin/bash", "-c", script)
	if err != nil {
		t.Fatalf("behind the proxy: %v\n%s", err, out)
	}
	for _, want := range []string{"allowed=HTTP/1.1 200 Connection established", "refused=HTTP/1.1 403 Forbidden by pogo egress proxy",
		"direct=unreachable", "proxy=http://127.0.0.1:3128"} {
		if !strings.Contains(out, want) {
			t.Errorf("behind the proxy, want %q in:\n%s", want, out)
		}
	}
	direct := fmt.Sprintf(`if (exec 4<>/dev/tcp/127.0.0.1/%d) 2>/dev/null; then echo direct=reached; else echo direct=unreachable; fi
echo "proxy=${HTTPS_PROXY:-none}"`, echo)
	out, err = runScopedFixture(t, &CommandScope{Cwd: ws, Egress: socket, Network: true}, ws, "/bin/bash", "-c", direct)
	if err != nil || !strings.Contains(out, "direct=reached") || !strings.Contains(out, "proxy=none") {
		t.Errorf("an escalated command: %v\n%s", err, out)
	}
}
