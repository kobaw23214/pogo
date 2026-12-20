package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/inputref"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
)

// A scoped package may be typed as @team/name or %40team%2Fname. Test the
// whole package grammar first, then allow exactly one explicit method suffix.
// An empty suffix or a malformed method must never broaden the selection.
func parsePluginSelector(token string) (id, name string, ok bool) {
	if id, err := url.PathUnescape(token); err == nil && skills.ValidPluginID(id) {
		return id, "", true
	}
	i := strings.LastIndexByte(token, '/')
	if i < 0 {
		return "", "", false
	}
	id, idErr := url.PathUnescape(token[:i])
	name, nameErr := url.PathUnescape(token[i+1:])
	return id, name, idErr == nil && nameErr == nil && skills.ValidPluginID(id) && pluginMethodName.MatchString(name)
}

// canonicalMCPInput recognizes only the leading command in a top-level typed
// text part. A quoted command, a file/page observation or frozen shortcut text
// is never scanned. Completion uses explicit atoms and needs no text scanning.
func canonicalMCPInput(prompt string, attachments []string, parts []MessageInputPart, layout string) ([]MessageInputPart, error) {
	if parts != nil {
		if msg := skills.ValidateInputParts(parts, layout, "workspace"); msg != "" {
			return nil, fmt.Errorf("%w: %s", errMessageInputInvalid, msg)
		}
	}
	parse := func(text string) ([]MessageInputPart, bool, error) {
		trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
		command, _, hasColon := strings.Cut(trimmed, ":")
		if !hasColon || (command != "/mcp" && command != "/plugin" && command != "/dsh" && command != "/插件") {
			return nil, false, nil
		}
		end := strings.IndexFunc(trimmed, unicode.IsSpace)
		if end < 0 {
			end = len(trimmed)
		}
		token := trimmed[len(command)+1 : end]
		var server, name, pluginID string
		if command != "/mcp" {
			var ok bool
			pluginID, name, ok = parsePluginSelector(token)
			if !ok {
				return nil, true, fmt.Errorf("%w: 请选择 DSH 插件或工具，格式为 /plugin:插件名 或 /plugin:插件名/工具名", errMessageInputInvalid)
			}
			// This normalization only predicts the wire server. inputMCPMethods
			// checks the selection against the authorized live projection.
			server = pluginServerName(pluginID)
		} else {
			// Ordinary MCP method names can contain slashes.
			rawServer, rawName, found := strings.Cut(token, "/")
			var serverErr, nameErr error
			server, serverErr = url.PathUnescape(rawServer)
			name, nameErr = url.PathUnescape(rawName)
			if !found || serverErr != nil || nameErr != nil || !skills.ValidInputMCPReference(server, name) {
				return nil, true, fmt.Errorf("%w: 请选择 MCP 方法，格式为 /mcp:服务名/方法名", errMessageInputInvalid)
			}
		}
		out := []MessageInputPart{}
		if prefix := text[:len(text)-len(trimmed)]; prefix != "" {
			out = append(out, MessageInputPart{Type: "text", Text: prefix})
		}
		out = append(out, MessageInputPart{Type: "mcp", Server: server, Name: name, PluginID: pluginID})
		if end < len(trimmed) {
			out = append(out, MessageInputPart{Type: "text", Text: trimmed[end:]})
		}
		return out, true, nil
	}
	if parts == nil {
		expanded, found, err := parse(prompt)
		if err != nil || !found {
			return nil, err
		}
		// The legacy API displays attachments before prose. Keep those parts
		// after canonicalization instead of silently dropping its attachment list.
		out := make([]MessageInputPart, 0, len(attachments)+len(expanded))
		for _, p := range attachments {
			out = append(out, MessageInputPart{Type: "file", Path: p})
		}
		return append(out, expanded...), nil
	}
	var out []MessageInputPart
	changed := false
	for _, part := range parts {
		if part.Type == "text" {
			expanded, found, err := parse(part.Text)
			if err != nil {
				return nil, err
			}
			if found {
				changed = true
				out = append(out, expanded...)
				continue
			}
		}
		out = append(out, part)
	}
	if changed {
		return out, nil
	}
	return parts, nil
}

type mcpInputSelection struct {
	ref   inputref.MCPReference
	wires []string
}

func (s *Session) inputMCPMethods(parts []MessageInputPart) (map[int]mcpInputSelection, error) {
	refs := map[int]mcpInputSelection{}
	flat := flatInputParts(parts)
	// A router delegates ordinary MCP references for the target to validate.
	// Explicit plugin references must also match the router's eligible targets.
	router := s.isAssistantRouter()
	wanted := func(p MessageInputPart) bool { return p.Type == "mcp" && (!router || p.PluginID != "") }
	wants := false
	for _, p := range flat {
		wants = wants || wanted(p)
	}
	if !wants {
		return refs, nil
	}
	var methods []agent.MCPInvocationMethod
	if s.agent != nil {
		methods = s.availableMCPMethods()
	} else if s.studioID != "" {
		// Schedule validation uses an inert candidate Session. Resolve the
		// requested published Agent, never the wider deployment capabilities.
		if a, ok := s.mgr.studio.get(s.studioID); ok && !a.Deleted && a.Status == "ready" {
			methods = s.mgr.draftMCPInvocationMethods(s.owner, &a)
		}
	}
	for index, part := range flat {
		if !wanted(part) {
			continue
		}
		var selected mcpInputSelection
		for _, method := range methods {
			if method.Server != part.Server || (part.PluginID != "" && method.PluginID != part.PluginID) {
				continue
			}
			if !part.WholePlugin() && method.Name != part.Name {
				continue
			}
			selected.ref = inputref.MCPReference{Server: method.Server, Name: part.Name, PluginID: method.PluginID}
			selected.wires = append(selected.wires, method.WireName)
			if !part.WholePlugin() {
				break
			}
		}
		if len(selected.wires) == 0 {
			if part.WholePlugin() {
				return nil, fmt.Errorf("%w: 当前会话没有 DSH 插件 %q 的可用工具，请检查插件和 Agent 授权", errMessageInputInvalid, part.PluginID)
			}
			if part.PluginID != "" {
				return nil, fmt.Errorf("%w: 当前会话不可用的 DSH 插件工具 %q/%q，请检查插件和 Agent 授权", errMessageInputInvalid, part.PluginID, part.Name)
			}
			return nil, fmt.Errorf("%w: 当前会话不可用的 MCP 方法 %q/%q，请检查 Agent 的 MCP 选择或刷新方法列表", errMessageInputInvalid, part.Server, part.Name)
		}
		refs[index] = selected
	}
	return refs, nil
}

func mcpInputBlock(selected mcpInputSelection) llm.Block {
	ref := &selected.ref
	if ref.PluginID != "" && ref.Name == "" {
		// Include only trusted identifiers. Plugin descriptions belong in the
		// tool catalog, never in user instructions.
		identity, _ := json.Marshal(map[string]any{"plugin_id": ref.PluginID, "server": ref.Server, "wire_names": selected.wires})
		selector, _ := json.Marshal(map[string]string{"server": ref.Server})
		return llm.Block{Type: llm.BlockText, InputMCP: ref, Text: "[User-selected DSH plugin] " + string(identity) + "\nChoose the appropriate currently available method(s) of this plugin for the user's task. If needed, list its methods with mcp_describe " + string(selector) + " and inspect the chosen tool's schema before calling its exact wire name. Ask for missing required information. The plugin itself is not a callable method. This reference does not execute a call, grant new capability, or bypass the existing approval policy.\n"}
	}
	selector, _ := json.Marshal(map[string]string{"server": ref.Server, "tool": selected.wires[0]})
	identity, _ := json.Marshal(map[string]string{"server": ref.Server, "name": ref.Name, "wire_name": selected.wires[0]})
	return llm.Block{Type: llm.BlockText, InputMCP: ref, Text: "[User-selected MCP method] " + string(identity) + "\nUse this exact method for the user's task. If its executable input schema is not currently visible, inspect it with mcp_describe " + string(selector) + " before calling the exact wire_name. Derive arguments from the user's request and ask for missing required information; never invent values. This reference does not execute a call, grant new capability, or bypass the existing approval policy.\n"}
}
