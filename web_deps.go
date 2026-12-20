package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/webdeps"
)

// webDependenciesFromEnv is the client of the dependency proxy of Web services,
// nil without one, and the directories that are hidden from commands: with what
// is in them a command could do what an administrator can.
func webDependenciesFromEnv() (*webdeps.Client, []string, error) {
	address := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_DEPS_URL"))
	if os.Getenv("POGO_WEB_SERVICE_ENABLED") != "1" || address == "" {
		return nil, nil, nil
	}
	tokenFile := strings.TrimSpace(os.Getenv("POGO_WEB_SERVICE_DEPS_TOKEN_FILE"))
	client, err := webdeps.NewClient(address, tokenFile)
	if err != nil {
		return nil, nil, err
	}
	dirs := []string{filepath.Dir(tokenFile)}
	if socket, ok := strings.CutPrefix(address, "unix:"); ok && filepath.Dir(socket) != dirs[0] {
		dirs = append(dirs, filepath.Dir(socket))
	}
	return client, dirs, nil
}
