package web

import (
	"os"
	"testing"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// TestMain fixes, for the whole package, whether a conversation's commands
// run in a per-session boundary: they do not, on every operating system.
//
// On Linux the real builder (sessionShellScope) would give every ordinary
// conversation a boundary, and inside it the default mode runs commands
// without a card — so a test written to wait for a card would pass on macOS
// and fail on Linux. A test about the boundary installs its own builder
// (session_scope_test.go, policy_boundary_test.go), and
// TestRealBoundaryOnLinux runs the real one end to end where it exists.
func TestMain(m *testing.M) {
	sessionShellScopeFunc = noSessionBoundary
	os.Exit(m.Run())
}

func noSessionBoundary(*Manager, string, string, []string, *identity.Scope) (*tools.CommandScope, bool) {
	return nil, false
}
