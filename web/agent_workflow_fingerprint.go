package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
)

// The first model node refreshes the session's MCP tools. Settle that same
// owner's selection before sealing a new run or checking an old one. As in a
// normal session, a failed list keeps the last good catalog and is recorded
// in server status. Never call tools or poll on the execution check path.
func (m *Manager) refreshWorkflowCatalogs(ctx context.Context, owner *identity.Scope, a studioAgent) error {
	if ctx.Err() == nil && (a.MCPServers == nil || len(*a.MCPServers) > 0) {
		if pool := m.poolFor(owner); pool != nil {
			_ = pool.RefreshForWorkflow(ctx, mcpSelectionOnly(a.MCPServers))
		}
	}
	return ctx.Err()
}

func (m *Manager) checkPreviousWorkflow(ctx context.Context, owner *identity.Scope, a studioAgent, old *af.Run) error {
	if err := m.refreshWorkflowCatalogs(ctx, owner, a); err != nil {
		return err
	}
	if err := m.checkAgentWorkflowFingerprint(a, owner, old); err != nil {
		return err
	}
	return m.checkAgentWorkflowResources(ctx, owner, a, *old)
}

// Private diagnostics only. Names and hashes let us explain a mismatch
// without saving server instructions, descriptions, schemas or credentials.
// MCP keys are server or server/tool. Neither identifier can contain a slash.
type awCapabilityHashes struct {
	Skills  map[string]string `json:"skills"`
	MCP     map[string]string `json:"mcp"`
	Plugins map[string]string `json:"plugins,omitempty"`
}

func (in workflowFingerprintInputs) capabilities() *awCapabilityHashes {
	hashes := &awCapabilityHashes{Skills: in.Skills, MCP: map[string]string{}, Plugins: in.Plugins}
	for _, c := range in.MCP {
		for wire, hash := range c.Tools {
			hashes.MCP[c.Name+"/"+strings.TrimPrefix(wire, "mcp_"+c.Name+"_")] = hash
		}
		c.Tools = nil
		data, _ := json.Marshal(c)
		hashes.MCP[c.Name] = awResourceHash(data)
	}
	return hashes
}

func (in workflowFingerprintInputs) snapshot(a studioAgent, owner *identity.Scope) json.RawMessage {
	snap := awExecutionSnapshot{Agent: a, Owner: owner, Capabilities: in.capabilities()}
	data, _ := json.Marshal(snap)
	if len(data) > 1<<20 { // Optional details must not push a valid run over AWAdmit's limit.
		snap.Capabilities = nil
		data, _ = json.Marshal(snap)
	}
	return data
}

func awChangedHash(before, after map[string]string) string {
	var first string
	for _, hashes := range []map[string]string{before, after} {
		for key := range hashes {
			if before[key] != after[key] && (first == "" || key < first) {
				first = key
			}
		}
	}
	return first
}

func (m *Manager) checkAgentWorkflowFingerprint(a studioAgent, owner *identity.Scope, run *af.Run) error {
	current := m.workflowFingerprintInputs(a, owner)
	if m.workflowSealMatches(a, current, run.AgentFingerprint) {
		return nil
	}
	// Decode the optional details only on failure. The original digest and
	// compatibility check above remain authoritative, including for old runs.
	var old awExecutionSnapshot
	if json.Unmarshal(run.AgentSnapshot, &old) != nil || old.Agent.ID != a.ID {
		return errors.New("Agent 模型、指令或能力配置已变化，请重新校验并发起新运行")
	}
	return fmt.Errorf("%w，无法继续或重试本次运行。请重新试跑或运行已启用的版本", current.changeReason(a, old))
}

func (in workflowFingerprintInputs) changeReason(a studioAgent, old awExecutionSnapshot) error {
	switch {
	case a.Model != old.Agent.Model || !reflect.DeepEqual(a.Models, old.Agent.Models):
		return errors.New("Agent 模型配置已变化")
	case a.Instructions != old.Agent.Instructions:
		return errors.New("Agent 指令已变化")
	}
	if old.Capabilities != nil {
		if name := awChangedHash(old.Capabilities.Plugins, in.Plugins); name != "" {
			return fmt.Errorf("插件 %s 的版本、配置或授权已变化", name)
		}
		if name := awChangedHash(old.Capabilities.Skills, in.Skills); name != "" {
			return fmt.Errorf("技能 %s 已变化", name)
		}
		if key := awChangedHash(old.Capabilities.MCP, in.capabilities().MCP); key != "" {
			server, tool, ok := strings.Cut(key, "/")
			if ok {
				return fmt.Errorf("MCP 服务 %s 的工具 %s 已变化", server, tool)
			}
			return fmt.Errorf("MCP 服务 %s 已变化", server)
		}
	}
	return errors.New("Agent 能力配置已变化")
}
