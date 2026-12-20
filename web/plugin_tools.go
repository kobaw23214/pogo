package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/tools"
)

// A plugin is local to the Agent's Web sessions. It never enters the shared
// MCP pool, where it could be forwarded externally or inherited by every
// Agent. The registry and approval path still see ordinary MCP tools.
type sessionPlugins struct {
	agentID  string
	settings *dshAdminTool
	// Policy ties remembered approvals to tool identity. Keep wrappers only
	// while the same grant and definition remain projected, under Session.mu.
	cache map[string]*tools.MCPTool
}

func pluginServerName(id string) string {
	// Composer MCP references allow 32 ASCII alphanumerics, '_' and '-'.
	slug := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, id)
	if len(slug) > 25 || slug != id {
		slug = slug[:min(len(slug), 14)] + "-" + awResourceHash([]byte(id))[:10]
	}
	return "plugin-" + slug
}

func (p *sessionPlugins) project(store *pluginStore, projected, reserved []tools.Tool, trusted []string) []tools.Tool {
	if p == nil {
		return projected
	}
	entries := store.granted(p.agentID)
	if len(entries) == 0 {
		p.cache = nil
		return projected
	}
	// A plugin cannot shadow a configured server, an executable Skill,
	// another plugin, or claim a pre-approved wire name (including aliases
	// introduced by wire-name sanitization/truncation).
	taken, servers := map[string]bool{}, map[string]bool{}
	for _, list := range [][]tools.Tool{projected, reserved} {
		for _, t := range list {
			taken[t.Name()] = true
			if mt, ok := t.(*tools.MCPTool); ok {
				servers[mt.ServerName()] = true
			}
		}
	}
	for _, n := range trusted {
		taken[n] = true
	}
	next := map[string]*tools.MCPTool{}
	for _, entry := range entries {
		server := pluginServerName(entry.ID)
		if servers[server] {
			continue
		}
		servers[server] = true
		for _, method := range entry.Tools {
			wire := tools.WireNameFor(server, method.Name)
			if taken[wire] {
				continue
			}
			acceptsFile := method.acceptsFile()
			desc := method.Description
			if acceptsFile {
				desc += "\npath 仅可原样填写本条用户消息所附文件的相对路径或本次工作流的 inputs/ 资料路径，限 25 MiB。"
			}
			spec := &mcp.Tool{
				Name: method.Name, Description: desc, InputSchema: method.InputSchema,
			}
			t, err := tools.NewPluginMCPTool(entry.ID, entry.Revision, server, spec, 6*time.Minute, p.caller(store, entry, acceptsFile))
			if err != nil {
				continue
			}
			if old := p.cache[wire]; old != nil && old.DefinitionFingerprint() == t.DefinitionFingerprint() {
				t = old
			}
			next[wire], taken[wire] = t, true
			projected = append(projected, t)
		}
	}
	p.cache = next
	return projected
}

func (p *sessionPlugins) caller(store *pluginStore, entry pluginEntry, acceptsFile bool) tools.MCPCaller {
	return func(ctx context.Context, name string, raw json.RawMessage) (*mcp.CallToolResult, error) {
		run, _ := ctx.Value(pluginRunKey{}).(*pluginRun)
		if !run.current(p) || ctx.Err() != nil {
			return nil, errors.New("只能在已授权的 Agent 会话中调用插件")
		}
		args := map[string]any{}
		if json.Unmarshal(raw, &args) != nil || args == nil {
			return nil, errors.New("插件参数须为 JSON 对象")
		}
		var file *pluginFile
		if value, ok := args["path"]; ok {
			rel, _ := value.(string)
			if !entry.AllowFile || !acceptsFile {
				return nil, errors.New("此插件工具未获文件读取授权")
			}
			digest := run.files[rel]
			if digest == "" {
				return nil, fmt.Errorf("path 只能使用本次附件或工作流输入资料的原始相对路径，单文件不得超过 %d MiB", pluginFileLimit>>20)
			}
			data, err := run.session.readPluginFile(rel)
			if err != nil || awResourceHash(data) != digest {
				return nil, errors.New("插件输入文件已变化或无法读取，请重新附加文件")
			}
			delete(args, "path")
			file = &pluginFile{Name: path.Base(rel), Data: data}
		}
		text, err := store.call(ctx, p.agentID, entry, name, args, file)
		if err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	}
}
