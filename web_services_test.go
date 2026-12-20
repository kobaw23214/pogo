package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webunit"
)

func TestManagedWebServicesDefaultOff(t *testing.T) {
	t.Setenv("POGO_WEB_SERVICE_ENABLED", "")
	t.Setenv("POGO_WEB_SERVICE_RUNNER_TOKEN", "must-not-enable-a-runtime")
	manager, dirs, cleanup, err := managedWebServicesFromEnv(nil, nil)
	if err != nil || manager != nil || len(dirs) != 0 || cleanup == nil {
		t.Fatalf("default enabled optional runtime: %v %v %v", manager, dirs, err)
	}
	cleanup()
}

func TestManagedWebServicesRejectPartialConfigurationWithoutLeakingToken(t *testing.T) {
	t.Setenv("POGO_WEB_SERVICE_ENABLED", "1")
	t.Setenv("POGO_WEB_SERVICE_ROOT", "")
	t.Setenv("POGO_WEB_SERVICE_RUNNER_TOKEN", "private-runner-token-must-not-appear")
	_, _, _, err := managedWebServicesFromEnv(nil, nil)
	if err == nil || strings.Contains(err.Error(), "private-runner-token") {
		t.Fatalf("invalid configuration error: %v", err)
	}
}

// A store of services that cannot be opened is known to be missing, and leaves
// everything else as it is.
func TestManagedWebServicesWithoutTheirStore(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POGO_WEB_SERVICE_ENABLED", "1")
	t.Setenv("POGO_WEB_SERVICE_INSTALLATION", "test")
	t.Setenv("POGO_WEB_SERVICE_RUNNER_URL", "http://127.0.0.1:1")
	t.Setenv("POGO_WEB_SERVICE_RUNNER_TOKEN", strings.Repeat("t", 40))
	t.Setenv("POGO_WEB_SERVICE_GATEWAY_SOCKET", filepath.Join(dir, "gateway.sock"))
	for name, units := range map[string]string{"there": filepath.Join(dir, "units"), "missing": filepath.Join(file, "units")} {
		t.Setenv("POGO_WEB_SERVICE_ROOT", filepath.Join(dir, "private-"+name))
		t.Setenv("POGO_WEB_UNITS_DIR", units)
		manager, _, cleanup, err := managedWebServicesFromEnv(nil, nil)
		if err != nil || manager == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if missing := name == "missing"; webunit.Missing(manager) != missing || (webunit.Of(manager) == nil) != missing {
			t.Errorf("%s: missing %v, %v", name, webunit.Missing(manager), webunit.Of(manager))
		}
		cleanup()
	}
}
