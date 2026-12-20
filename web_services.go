package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/internal/webgateway"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// Explicit opt-in; the Pogo process only talks to private adapters and never
// receives the Docker socket used by the separate runner. dependencies is the
// dependency proxy of builds, nil without one.
func managedWebServicesFromEnv(change func(webservice.Record), dependencies *webdeps.Client) (*webservice.Manager, []string, func(), error) {
	if os.Getenv("POGO_WEB_SERVICE_ENABLED") != "1" {
		return nil, nil, func() {}, nil
	}
	root := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_ROOT"))
	installation := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_INSTALLATION"))
	endpoint := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_RUNNER_URL"))
	token := os.Getenv("POGO_WEB_SERVICE_RUNNER_TOKEN")
	socket := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_GATEWAY_SOCKET"))
	if !filepath.IsAbs(root) || installation == "" || endpoint == "" || token == "" || !filepath.IsAbs(socket) {
		return nil, nil, nil, errors.New("managed Web services require an absolute private root, installation ID, runner URL/token and absolute gateway socket")
	}
	runner, err := webservice.NewRunnerRPCClient(endpoint, token)
	if err != nil {
		return nil, nil, nil, err
	}
	gateway := webgateway.NewAdminClient(socket)
	units, secrets := openWebUnits(root)
	options := webservice.Options{Root: root, Installation: installation, Runner: runner, Gateway: gateway, OnChange: change, Secrets: secrets}
	if dependencies != nil {
		options.Dependencies = dependencies
	}
	manager, err := webservice.NewManager(options)
	if err != nil {
		if units != nil {
			_ = units.Close()
		}
		_ = gateway.Close()
		return nil, nil, nil, err
	}
	cleanup := func() { _ = manager.Close(); _ = gateway.Close() }
	if units != nil {
		host := webunit.Serve(manager, units)
		release := tools.RegisterHostPrivateDirs([]string{units.Dir()})
		cleanup = func() { _ = manager.Close(); _ = host.Close(); release(); _ = gateway.Close() }
	} else {
		webunit.Unserved(manager)
	}
	return manager, []string{root, filepath.Dir(socket)}, cleanup, nil
}

// openWebUnits opens the store of service units beside the conversations, and
// its key in the manager's private root, which is other storage. Without the
// store everything else works; a service that needs a secret is not started.
func openWebUnits(root string) (*webunit.Store, webservice.SecretSource) {
	dir := strings.TrimSpace(os.Getenv("POGO_WEB_UNITS_DIR"))
	if dir == "" {
		dir = filepath.Join(filepath.Dir(session.DefaultDir()), "web-units")
	}
	units, err := webunit.Open(webunit.Options{Dir: dir, KeyFile: filepath.Join(root, "unit-secrets.key"), Limits: webunit.LimitsFromEnv()})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Web service units unavailable: %v\n", err)
		return nil, webunit.Unavailable{Err: err}
	}
	return units, units
}
