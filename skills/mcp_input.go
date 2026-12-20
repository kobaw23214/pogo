package skills

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var inputMCPServer = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
var pluginPackageName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

// ValidPluginID checks the same package name in a catalog and an input atom.
// This is a shape check, never a grant.
func ValidPluginID(id string) bool {
	return len(id) <= 214 && pluginPackageName.MatchString(id)
}

// ValidInputMCPReference is a shape check only. Neither saved snapshots nor
// syntactically valid names can enable a method absent from the live registry.
func ValidInputMCPReference(server, name string) bool {
	if !inputMCPServer.MatchString(server) || name == "" || len(name) > 512 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("\"'`<>\\", r) {
			return false
		}
	}
	return true
}

// A whole package is a valid input selection, never a nameless catalog tool.
func validInputMCPSelection(part StarterInputPart) bool {
	if part.PluginID != "" && !ValidPluginID(part.PluginID) {
		return false
	}
	if part.WholePlugin() {
		return inputMCPServer.MatchString(part.Server)
	}
	return ValidInputMCPReference(part.Server, part.Name)
}

// MCPInputText is a readable, unambiguous fallback, never a call instruction.
func MCPInputText(server, name string) string {
	return mcpReferenceText("/mcp:", server, name)
}

// MCPPartText retains the package identity in a plain-text fallback.
func MCPPartText(part StarterInputPart) string {
	if part.PluginID != "" {
		return mcpReferenceText("/plugin:", part.PluginID, part.Name)
	}
	return MCPInputText(part.Server, part.Name)
}

func mcpReferenceText(prefix, server, name string) string {
	// PathEscape leaves +, : and @ unescaped, unlike encodeURIComponent.
	// QueryEscape with a literal-space fix produces the same identifiers for
	// the supported shape; the parser decodes exactly once using PathUnescape.
	encode := func(s string) string {
		return strings.NewReplacer("+", "%20", "%21", "!", "%7E", "~", "%2A", "*", "%28", "(", "%29", ")").Replace(url.QueryEscape(s))
	}
	if name == "" {
		return prefix + encode(server)
	}
	return prefix + encode(server) + "/" + encode(name)
}
