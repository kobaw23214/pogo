package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/skills"
)

func TestWorkflowAdmissionSealsOwnersSettledMCPTools(t *testing.T) {
	f := newWebCatalogFixture(t, false, true)
	updated := newWebCatalogFixture(t, false, true)
	updated.put("echo", "PRIVATE-new-schema", "latest", true)
	h, _ := newCatalogHarness(t, f.url)
	waitCatalog(t, h.mgr.mcpPool, catalogHas("mcp_remote_echo", "original"))

	// A newly connected owner's initial list is still in flight, while the
	// shared pool has a usable but different catalog. Do not seal either the
	// shared catalog or the owner's empty one.
	f.put("echo", "PRIVATE-owner-schema", "value", true)
	hold := &catalogHold{entered: make(chan struct{}, 1), release: make(chan struct{})}
	f.hold.Store(hold)
	release := sync.OnceFunc(func() { close(hold.release) })
	defer release()
	owner := identity.LocalScope("alice")
	h.mgr.SetMCPUserTokens(func() map[identity.Scope]map[string]string {
		return map[identity.Scope]map[string]string{owner: {"remote": "PRIVATE-token"}}
	})
	select {
	case <-hold.entered:
	case <-time.After(4 * time.Second):
		t.Fatal("owner did not start its own catalog pull")
	}
	a := studioAgent{ID: "agent", studioInput: studioInput{MCPServers: bindingStrings("remote")}}
	s := &Server{mgr: h.mgr}
	var run af.Run
	done := make(chan error, 1)
	go func() {
		var err error
		run, err = s.prepareAgentWorkflowRun(t.Context(), &owner, a, af.Definition{}, "", nil, nil, true, "")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("admission did not wait for owner's catalog: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	pool := h.mgr.poolFor(&owner)
	if err := pool.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.mgr.checkAgentWorkflowFingerprint(a, &owner, &run); err != nil {
		t.Fatalf("first session refresh invalidated the seal: %v", err)
	}
	if run.AgentFingerprint == h.mgr.agentWorkflowFingerprint(a, nil) || bytes.Contains(run.AgentSnapshot, []byte("PRIVATE")) || awPublicRun(run).AgentSnapshot != nil {
		t.Fatal("wrong pool or private metadata exposed")
	}

	// Real later changes must stop execution and block both retry paths.
	h.mgr.ReconcileMCP(t.Context(), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"remote": {URL: updated.url}}})
	waitCatalog(t, pool, catalogHas("mcp_remote_echo", "PRIVATE-new-schema"))
	for _, err := range []error{
		h.mgr.checkAgentWorkflowFingerprint(a, &owner, &run),
		h.mgr.checkPreviousWorkflow(t.Context(), &owner, a, &run),
	} {
		if err == nil || !strings.Contains(err.Error(), "MCP 服务 remote 的工具 echo 已变化") || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("unexpected catalog diagnostic: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.mgr.refreshWorkflowCatalogs(ctx, &owner, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled admission: %v", err)
	}
}

func TestWorkflowFingerprintCompatibilityAndDiagnostics(t *testing.T) {
	h, _ := newStudioHarness(t, nil)
	m := h.mgr
	guide := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(guide, []byte("PRIVATE-first"), 0600); err != nil {
		t.Fatal(err)
	}
	m.SetSkills([]skills.Skill{{Name: "review", Path: guide, Source: "user"}})
	a := studioAgent{ID: "agent", studioInput: studioInput{Model: "k3", Instructions: "PRIVATE-instructions"}}
	before := m.workflowFingerprintInputs(a, nil)
	run := af.Run{AgentFingerprint: before.digest(), AgentSnapshot: before.snapshot(a, nil)}
	for _, tc := range []struct {
		want string
		edit func(*studioAgent)
	}{
		{"模型配置", func(a *studioAgent) { a.Model = "PRIVATE-model" }},
		{"模型配置", func(a *studioAgent) { a.Models = bindingStrings("PRIVATE-model") }},
		{"指令", func(a *studioAgent) { a.Instructions = "PRIVATE-new" }},
		{"能力配置", func(a *studioAgent) { a.Tools = bindingStrings("read") }},
	} {
		current := a
		tc.edit(&current)
		err := m.checkAgentWorkflowFingerprint(current, nil, &run)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("expected %s, got %v", tc.want, err)
		}
	}
	legacy := run
	legacy.AgentSnapshot, _ = json.Marshal(awExecutionSnapshot{Agent: a})
	if err := m.checkAgentWorkflowFingerprint(a, nil, &legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(guide, []byte("PRIVATE-second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.checkAgentWorkflowFingerprint(a, nil, &run); err == nil || !strings.Contains(err.Error(), "技能 review") || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("skill edit: %v", err)
	}
	if err := m.checkAgentWorkflowFingerprint(a, nil, &legacy); err == nil || !strings.Contains(err.Error(), "能力配置") {
		t.Fatalf("legacy run: %v", err)
	}
}

func TestWorkflowFingerprintLegacyCatalogEncoding(t *testing.T) {
	in := workflowFingerprintInputs{Agent: "a", Skills: map[string]string{}, MCP: []awFingerprintCatalog{{
		Name: "service", Protocol: "p", Server: "srv", Version: "v", Instructions: "i", Tools: map[string]string{"mcp_service_tool": "hash"},
	}}}
	const legacy = `{"Agent":"a","Skills":{},"MCP":[{"instructions":"i","name":"service","protocol":"p","server":"srv","tools":{"mcp_service_tool":"hash"},"version":"v"}]}`
	if in.digest() != awResourceHash([]byte(legacy)) {
		t.Fatal("catalog JSON changed the hash of a legacy run")
	}
}
