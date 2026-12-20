package agent

import (
	"fmt"
	"math"

	"github.com/yosukeno/pogo/tools"
)

// ReplaceNativeSelection commits the host policy before changing the live
// registry. The session owner serializes idle/busy and background-child checks.
func (a *Agent) ReplaceNativeSelection(enabled *[]string, childBrowser tools.BrowserLink, persist func() error) error {
	return a.ReplaceNativeSelections(enabled, enabled, childBrowser, persist)
}

// Tool returns a registered tool by name, for the host's own checks of what
// a conversation was given.
func (a *Agent) Tool(name string) (tools.Tool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.registry.Get(name)
}

// ReplaceNativeSelections is ReplaceNativeSelection with a separate selection
// for the subagent's children (tools.Registry.WithNativeSelections).
func (a *Agent) ReplaceNativeSelections(enabled, childEnabled *[]string, childBrowser tools.BrowserLink, persist func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return fmt.Errorf("cannot replace tools during an active run")
	}
	next, apply, err := a.registry.WithNativeSelections(enabled, childEnabled, childBrowser)
	if err != nil {
		return err
	}
	if err := persist(); err != nil {
		return err
	}
	apply()
	a.registry = next
	a.resetMCPSelection()
	a.measuredThrough = math.MaxInt
	return nil
}

// NativeToolNames reports registered built-ins, rather than the global catalog.
func (a *Agent) NativeToolNames() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := []string{}
	for _, info := range tools.BuiltinRuntimeCatalog() {
		if t, ok := a.registry.Get(info.Name); ok {
			// DSH access is run-scoped. A registered placeholder alone is
			// not a capability to show in the session's tool list.
			if info.Name == tools.DSHPluginsName && !tools.Declared(t) {
				continue
			}
			names = append(names, info.Name)
		}
	}
	return names
}
