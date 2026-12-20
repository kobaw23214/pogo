package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

func pluginMethods(t *testing.T, h *harness, query string) []agent.MCPInvocationMethod {
	t.Helper()
	res := h.do(http.MethodGet, "/api/tools?"+query, "")
	defer res.Body.Close()
	var data struct {
		Methods []agent.MCPInvocationMethod `json:"mcp_methods"`
	}
	if err := json.NewDecoder(res.Body).Decode(&data); err != nil || res.StatusCode != 200 {
		t.Fatalf("tool catalog: %d, %v", res.StatusCode, err)
	}
	return data.Methods
}

func TestPluginInvocationCatalogAndAttachment(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	a := createStudioAgent(t, h, "Video", "", "ready")
	invoked := grantTestLens(t, h.mgr, a.ID)
	p := h.mgr.plugins
	const id = "@team/video-lens"
	entry := p.entries["lens"]
	entry.ID = id
	entry.Tools[0].Name = "video_analyze"
	p.entries = map[string]pluginEntry{id: entry}
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)
	wire := tools.WireNameFor(pluginServerName(id), "video_analyze")
	for _, query := range []string{"agent_id=" + a.ID, "session_id=" + sid, "session_id=" + sid} {
		methods := pluginMethods(t, h, query)
		if len(methods) != 1 || methods[0].PluginID != id || methods[0].WireName != wire {
			t.Fatalf("wrong catalog for %s: %+v", query, methods)
		}
		if !strings.HasPrefix(methods[0].Description, "probe a video") || !strings.Contains(methods[0].Description, "path") {
			t.Fatalf("method summary or file instructions lost: %q", methods[0].Description)
		}
	}
	other := createStudioAgent(t, h, "Other", "", "ready")
	if got := pluginMethods(t, h, "agent_id="+other.ID); len(got) != 0 {
		t.Fatalf("plugin leaked to another draft: %+v", got)
	}
	cmd := "/plugin:%40team%2Fvideo-lens/video_analyze summarize"
	post := studioBody(map[string]any{"prompt": cmd})
	h.post("/api/sessions/"+startStudioConversation(t, h, other.ID)+"/messages", post, http.StatusBadRequest)
	if err := os.WriteFile(filepath.Join(s.cwd, "clip.mp4"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	s.policy.Set(ModeAuto, 0)
	stream := h.stream(sid, "")
	defer stream.close()
	stream.next(t)
	h.post("/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": cmd, "attachments": []string{"clip.mp4"}}), http.StatusAccepted)
	check := func(content []llm.Block) {
		t.Helper()
		if len(content) != 3 || content[0].FilePath != "clip.mp4" || content[1].InputMCP == nil || content[2].Text != " summarize" {
			t.Fatalf("command lost its attachment or trailing text: %+v", content)
		}
		ref := content[1].InputMCP
		if ref.Server != pluginServerName(id) || ref.PluginID != id || ref.Name != "video_analyze" || !strings.Contains(content[1].Text, wire) {
			t.Fatalf("method identity lost: %+v", ref)
		}
	}
	check(stream.wait(t, EvUserMessage).Content)
	first := model.next(t)
	modelSchema(t, first, wire)
	if len(invoked) != 0 {
		t.Fatal("a selector executed a plugin before the model called it")
	}
	first.reply <- toolTurn(wire, `{"path":"clip.mp4"}`)
	next := model.next(t)
	select {
	case call := <-invoked:
		if call.File == nil || call.File.Name != "clip.mp4" || string(call.File.Data) != "video" || call.Tool != "video_analyze" {
			t.Fatal("wrong method or file")
		}
	default:
		t.Fatal("the model's explicit tool call was not delivered")
	}
	// A run holds its catalog stable, but revoked methods must disappear
	// from completion and new queued input before the run finishes.
	p.mu.Lock()
	delete(p.entries, id)
	p.mu.Unlock()
	if len(pluginMethods(t, h, "session_id="+sid)) != 0 {
		t.Fatal("revoked plugin still offered during a run")
	}
	if _, err := s.ReceiveInput("revoked-plugin", cmd, "queued", ""); err == nil {
		t.Fatal("revoked plugin entered the queue")
	}
	finishCatalogRun(t, s, next)
	store, err := session.Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	check(store.Messages("")[0].Content)
	if len(pluginMethods(t, h, "session_id="+sid)) != 0 {
		t.Fatal("revoked plugin still offered after idle refresh")
	}
}

func TestPluginSourceCannotBeForgedByMCP(t *testing.T) {
	spec := &mcp.Tool{
		Name: "probe", Description: "inspect", InputSchema: map[string]any{"type": "object"},
		Meta: mcp.Meta{"pogo/plugin": "lens", "pogo/revision": 1},
	}
	caller := func(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) {
		t.Error("unexpected call")
		return &mcp.CallToolResult{}, nil
	}
	remote, err := tools.NewMCPTool("plugin-lens", spec, time.Second, caller)
	if err != nil {
		t.Fatal(err)
	}
	last := remote.DefinitionFingerprint()
	for _, revision := range []int{1, 2} {
		local, err := tools.NewPluginMCPTool("lens", revision, "plugin-lens", spec, time.Second, caller)
		if err != nil {
			t.Fatal(err)
		}
		got := agent.InvocationMethod(local.WithSpillDir(t.TempDir()))
		if got.PluginID != "lens" || got.PluginRevision != revision || got.Fingerprint == last {
			t.Fatalf("provenance or revision lost: %+v", got)
		}
		last = got.Fingerprint
	}
	h := newHarness(t, scriptedTurns(textTurn("done")))
	sid := h.createSession()
	s := h.session(sid)
	if err := s.agent.ReplaceMCP([]tools.Tool{remote}); err != nil {
		t.Fatal(err)
	}
	methods := pluginMethods(t, h, "session_id="+sid)
	if len(methods) != 1 || methods[0].PluginID != "" || strings.Contains(studioBody(methods), "plugin_id") {
		t.Fatalf("ordinary MCP claimed a package: %+v", methods)
	}
	for _, command := range []string{"/plugin:lens/probe", "/dsh:lens/probe", "/plugin:lens", "/dsh:lens"} {
		h.post("/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": command}), http.StatusBadRequest)
	}
	atom := MessageInputPart{Type: "mcp", Server: "plugin-lens", Name: "probe", PluginID: "lens"}
	h.post("/api/sessions/"+sid+"/messages", studioBody(map[string]any{"parts": []MessageInputPart{atom}}), http.StatusBadRequest)
	if kept, dropped := s.acceptReferences([]MessageInputPart{atom}); len(kept) != 0 || len(dropped) != 1 {
		t.Fatal("handoff silently downgraded plugin to ordinary MCP")
	}
	atom.Name = ""
	if kept, dropped := s.acceptReferences([]MessageInputPart{atom}); len(kept) != 0 || len(dropped) != 1 || !strings.Contains(dropped[0], "DSH 插件「lens」") {
		t.Fatalf("handoff accepted a fake package: %+v %+v", kept, dropped)
	}
	h.start(sid, "/mcp:plugin-lens/probe").wait(t, EvRunEnd)
}

func TestPluginSelectorAliases(t *testing.T) {
	const id = "@team/the-plugin"
	for _, selector := range []string{"/dsh:" + id + "/probe", "/plugin:%40team%2Fthe-plugin/probe", "/插件:" + id + "/probe"} {
		parts, err := canonicalMCPInput("", nil, []MessageInputPart{{Type: "file", Path: "a.mp4"}, {Type: "text", Text: " " + selector + "  next"}}, "inline")
		if err != nil || len(parts) != 4 || parts[2].PluginID != id || parts[2].Server != pluginServerName(id) || parts[3].Text != "  next" {
			t.Fatalf("selector: %+v %v", parts, err)
		}
		if got := skills.MCPPartText(parts[2]); got != "/plugin:%40team%2Fthe-plugin/probe" {
			t.Fatalf("fallback: %q", got)
		}
	}
	for _, selector := range []string{"/plugin:" + id, "/dsh:%40team%2Fthe-plugin", "/插件:" + id} {
		parts, err := canonicalMCPInput(selector+" next", []string{"clip.mp4"}, nil, "")
		if err != nil || len(parts) != 3 || parts[0].Path != "clip.mp4" || !parts[1].WholePlugin() || parts[1].PluginID != id || parts[1].Server != pluginServerName(id) || parts[2].Text != " next" {
			t.Fatalf("package selector: %+v %v", parts, err)
		}
		if got := skills.MCPPartText(parts[1]); got != "/plugin:%40team%2Fthe-plugin" {
			t.Fatalf("package fallback: %q", got)
		}
	}
	for _, bad := range []string{"/dsh:", "/plugin:lens/", "/mcp:plugin-lens/", "/plugin:@team", "/dsh:@team/the-plugin/", "/plugin:%2540team%252Fthe-plugin/probe", "/plugin:lens/a/b", "/dsh:lens/%00", "/plugin:lens/%ZZ"} {
		if _, err := canonicalMCPInput(bad, nil, nil, ""); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, text := range []string{"quoted /plugin:lens/probe", "/plugin", "/dshboard:foo/bar"} {
		if parts, err := canonicalMCPInput(text, nil, nil, ""); err != nil || parts != nil {
			t.Errorf("converted prose: %+v %v", parts, err)
		}
	}
}

func TestPluginInvocationRouter(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	h := newMultiuserHarness(t, scriptedTurns(textTurn("done")), pluginTestRoots(t))
	var a studioAgent
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("Video", "", "ready")), http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	grantTestLens(t, h.mgr, a.ID)
	var r struct {
		Router string `json:"router_session_id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/apps/"+a.ID+"/assistant", "", 200), &r); err != nil || r.Router == "" {
		t.Fatalf("assistant: %v", err)
	}
	var data struct {
		Methods []agent.MCPInvocationMethod `json:"mcp_methods"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/tools?session_id="+r.Router, "", 200), &data); err != nil || len(data.Methods) != 1 || data.Methods[0].PluginID != "lens" {
		t.Fatalf("router methods: %+v %v", data, err)
	}
	router := h.session(r.Router)
	if _, ok := router.agent.Tool(testPluginWire); ok {
		t.Fatal("router gained executable access")
	}
	for _, cmd := range []string{"/dsh:lens/probe", "/dsh:lens"} {
		parts, err := canonicalMCPInput(cmd, nil, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		blocks, _, _, err := router.prepareInputSkills(parts)
		if err != nil {
			t.Fatal(err)
		}
		got := referencePartsFromBlocks([]llm.Block{blocks[0]})
		if len(got) != 1 || got[0].PluginID != "lens" || got[0].Name != parts[0].Name || !strings.Contains(blocks[0].Text, "work_item") {
			t.Fatalf("lost selection on handoff: %+v", got)
		}
		parts[0].PluginID = "other"
		if _, _, _, err := router.prepareInputSkills(parts); err == nil {
			t.Fatal("router accepted a forged plugin reference")
		}
	}
}

func TestPluginInvocationWholePackageIsAChoiceNotACall(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	a := createStudioAgent(t, h, "Video", "", "ready")
	invoked := grantTestLens(t, h.mgr, a.ID)
	p := h.mgr.plugins
	entry := p.entries["lens"]
	analyze := entry.Tools[0]
	analyze.Name, analyze.Description = "analyze", "PLUGIN_PROSE_IS_NOT_USER_INSTRUCTIONS"
	entry.Tools = append(entry.Tools, analyze)
	p.entries["lens"] = entry
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)
	part := MessageInputPart{Type: "mcp", Server: "plugin-lens", PluginID: "lens"}
	payload := studioBody(map[string]any{"parts": []MessageInputPart{part}})
	other := createStudioAgent(t, h, "Other", "", "ready")
	h.post("/api/sessions/"+startStudioConversation(t, h, other.ID)+"/messages", payload, http.StatusBadRequest)
	if err := os.WriteFile(filepath.Join(s.cwd, "clip.mp4"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	s.policy.Set(ModeAuto, 0)
	stream := h.stream(sid, "")
	defer stream.close()
	stream.next(t)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"/plugin:lens summarize","attachments":["clip.mp4"]}`, http.StatusAccepted)
	wire := tools.WireNameFor(part.Server, analyze.Name)
	check := func(content []llm.Block) {
		t.Helper()
		if len(content) != 3 || content[0].FilePath != "clip.mp4" || content[1].InputMCP == nil || content[2].Text != " summarize" {
			t.Fatalf("package input lost its file or text: %+v", content)
		}
		b := content[1]
		if b.InputMCP.PluginID != part.PluginID || b.InputMCP.Server != part.Server || b.InputMCP.Name != "" ||
			!strings.Contains(b.Text, testPluginWire) || !strings.Contains(b.Text, wire) || strings.Contains(b.Text, analyze.Description) ||
			strings.Contains(b.Text, "Use this exact method") {
			t.Fatalf("unexpected package guide: %+v", b)
		}
	}
	check(stream.wait(t, EvUserMessage).Content)
	first := model.next(t)
	modelSchema(t, first, testPluginWire)
	modelSchema(t, first, wire)
	withoutModelTool(t, first, tools.WireNameFor(part.Server, ""))
	if len(invoked) != 0 {
		t.Fatal("selecting a package invoked a tool")
	}
	first.reply <- toolTurn(wire, `{"path":"clip.mp4"}`)
	next := model.next(t)
	select {
	case call := <-invoked:
		if call.Tool != analyze.Name || call.File == nil || call.File.Name != "clip.mp4" {
			t.Fatalf("wrong method or file: %s", call.Tool)
		}
	default:
		t.Fatal("model's chosen tool never ran")
	}
	finishCatalogRun(t, s, next)
	store, err := session.Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	msg := store.Messages("")[0]
	check(msg.Content)
	if title := session.UserInputTitle(msg); !strings.Contains(title, "DSH: lens") || strings.Contains(title, "User-selected") {
		t.Fatalf("unexpected title: %s", title)
	}
	// The package stays authorized while one method disappears. A stale
	// explicit method must be rejected even though the package still works.
	p.mu.Lock()
	entry.Revision++
	entry.Tools = entry.Tools[:1]
	p.entries["lens"] = entry
	p.mu.Unlock()
	stale := part
	stale.Name = analyze.Name
	if kept, dropped := s.acceptReferences([]MessageInputPart{stale, part}); len(dropped) != 1 || len(kept) != 1 || !kept[0].WholePlugin() {
		t.Fatalf("stale method broadened to a package: %+v %+v", kept, dropped)
	}
	for _, cmd := range []string{"/plugin:lens/analyze", "/dsh:lens/missing"} {
		h.post("/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": cmd}), http.StatusBadRequest)
	}
	h.post("/api/sessions/"+sid+"/messages", payload, http.StatusAccepted)
	second := model.next(t)
	modelSchema(t, second, testPluginWire)
	withoutModelTool(t, second, wire)
	p.mu.Lock()
	delete(p.entries, "lens")
	p.mu.Unlock()
	if _, err := s.ReceiveInput("revoked-package", "/plugin:lens", "queued", ""); err == nil {
		t.Fatal("revoked package entered the queue")
	}
	finishCatalogRun(t, s, second)
	h.post("/api/sessions/"+sid+"/messages", payload, http.StatusBadRequest)
}
