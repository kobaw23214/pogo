package agent

import "github.com/yosukeno/pogo/tools"

// MCPInvocationMethod is the display projection of a method actually retained
// by this Agent's registry. It includes deferred methods; discovering a schema
// and executing it remain the existing separate, reviewed tool operations.
type MCPInvocationMethod struct {
	Server      string `json:"server"`
	Name        string `json:"name"`
	WireName    string `json:"wire_name"`
	Description string `json:"description"`
	PluginID    string `json:"plugin_id,omitempty"`
	// Internal comparison only; a display client cannot pin/approve a definition.
	Fingerprint    string `json:"-"`
	PluginRevision int    `json:"-"`
}

// InvocationMethod projects the same trusted source for drafts, live sessions and refresh comparisons.
func InvocationMethod(t *tools.MCPTool) MCPInvocationMethod {
	id, revision := t.PluginSource()
	return MCPInvocationMethod{
		Server: t.ServerName(), Name: t.ServerToolName(), WireName: t.Name(), Description: t.Description(),
		PluginID: id, PluginRevision: revision, Fingerprint: t.DefinitionFingerprint(),
	}
}

// MCPInvocationMethods never consults a broader deployment catalog. Registry
// selection, name collisions and read-only filtering have already happened.
func (a *Agent) MCPInvocationMethods() []MCPInvocationMethod {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []MCPInvocationMethod{}
	for _, t := range mcpToolsInOrder(a.registry) {
		out = append(out, InvocationMethod(t))
	}
	return out
}
