package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/agent"
	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

const testPluginWire = "mcp_plugin-lens_probe"

type pluginTestTransport func(*http.Request) (*http.Response, error)

func (f pluginTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func grantTestLens(t *testing.T, m *Manager, id string) chan pluginInvocation {
	t.Helper()
	invoked := make(chan pluginInvocation, 10)
	entry := pluginEntry{
		ID: "lens", Version: "1", Ref: "fixture", Revision: 1, Enabled: true, AllowFile: true, AgentIDs: []string{id},
		Tools: []pluginMethod{{Name: "probe", Description: "probe a video", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}},
			"required": []string{"path"},
		}}},
	}
	client := &http.Client{Transport: pluginTestTransport(func(r *http.Request) (*http.Response, error) {
		var input pluginInvocation
		if r.URL.Path != "/call" || json.NewDecoder(r.Body).Decode(&input) != nil {
			t.Errorf("invalid request to plugin runtime")
		}
		invoked <- input
		w := httptest.NewRecorder()
		w.WriteString(`{"text":"analysis-ok"}`)
		return w.Result(), nil
	})}
	m.plugins = &pluginStore{client: client, entries: map[string]pluginEntry{entry.ID: entry}, revision: 1}
	return invoked
}

func pluginTestRoots(t *testing.T) func(*Config) {
	return func(c *Config) {
		t.Helper()
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentPluginApprovalProjectionAndInputScope(t *testing.T) {
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	a := createStudioAgent(t, h, "Video", "", "ready")
	invoked := grantTestLens(t, h.mgr, a.ID)
	s := h.session(startStudioConversation(t, h, a.ID))
	if refs := h.mgr.draftMCPInvocationMethods(nil, &a); len(refs) != 1 || refs[0].WireName != testPluginWire {
		t.Fatalf("draft must see plugin: %+v", refs)
	}
	s.refreshMCPInputCatalog()
	s.policy.Set(ModeStrict, 0)
	if rule, ok := s.policy.Decide(agent.GateRequest{ToolName: testPluginWire}); ok {
		t.Fatalf("plugin already trusted: %s", rule)
	}
	for _, bad := range []*Session{h.session(h.createSession()), h.session(startStudioConversation(t, h, createStudioAgent(t, h, "Other", "", "ready").ID))} {
		bad.refreshMCPInputCatalog()
		if _, ok := bad.agent.Tool(testPluginWire); ok {
			t.Fatal("plugin leaked to another session")
		}
	}
	exported, err := h.mgr.createStudioBoundConversation(a, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	exported.refreshMCP(context.Background())
	if _, ok := exported.agent.Tool(testPluginWire); ok {
		t.Fatal("plugin exposed by MCP export")
	}
	if err := os.WriteFile(filepath.Join(s.cwd, "demo.mp4"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	s.policy.Set(ModeAuto, 0)
	if _, err := s.Start("read", []string{"demo.mp4"}, ""); err != nil {
		t.Fatal(err)
	}
	first := model.next(t)
	if !strings.Contains(modelSchema(t, first, testPluginWire).Description, "path") {
		t.Fatal("missing file guidance")
	}
	first.reply <- toolTurn(testPluginWire, `{"path":"demo.mp4"}`)
	next := model.next(t)
	finishCatalogRun(t, s, next)
	select {
	case input := <-invoked:
		if input.File == nil || input.File.Name != "demo.mp4" || string(input.File.Data) != "video" || len(input.Args) != 0 {
			t.Fatalf("wrong file transfer: %+v", input)
		}
	default:
		t.Fatalf("plugin was not called: %+v", next.messages)
	}
	second := startCatalogRun(t, s, model)
	second.reply <- toolTurn(testPluginWire, `{"path":"demo.mp4"}`)
	finishCatalogRun(t, s, model.next(t))
	if len(invoked) != 0 {
		t.Fatal("a previous turn granted access to its file")
	}
	// The registry snapshot has already been given to the model. Revoking
	// the grant now must prevent dispatch before the next catalog refresh.
	if _, err := s.Start("read again", []string{"demo.mp4"}, ""); err != nil {
		t.Fatal(err)
	}
	inFlight := model.next(t)
	modelSchema(t, inFlight, testPluginWire)
	h.mgr.plugins.mu.Lock()
	delete(h.mgr.plugins.entries, "lens")
	h.mgr.plugins.mu.Unlock()
	inFlight.reply <- toolTurn(testPluginWire, `{"path":"demo.mp4"}`)
	finishCatalogRun(t, s, model.next(t))
	if len(invoked) != 0 {
		t.Fatal("revoked grant reached the runtime")
	}
	s.refreshMCPInputCatalog()
	if _, ok := s.agent.Tool(testPluginWire); ok {
		t.Fatal("revoked plugin still exposed")
	}
}

func TestAgentPluginWorkflowUsesFrozenInput(t *testing.T) {
	runPluginWorkflow(t, nil)
}

func TestPluginRuntimeVideoWorkflow(t *testing.T) {
	runPluginWorkflow(t, videoFixture(t))
}

func runPluginWorkflow(t *testing.T, data []byte) {
	model := &catalogModel{requests: make(chan catalogModelCall, 8)}
	h := newMultiuserHarness(t, nil, pluginTestRoots(t), func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
	})
	a := awTestAgent(t, h, "资料处理")
	wire := testPluginWire
	var invoked chan pluginInvocation
	if data == nil {
		data = []byte("original")
		invoked = grantTestLens(t, h.mgr, a.ID)
	} else {
		const id = "dsh-video-lens"
		p := h.mgr.plugins
		if err := p.install(t.Context(), pluginInstall{Source: "video"}); err != nil {
			t.Fatal(err)
		}
		change := func(action string, settings pluginSettings) {
			res := h.doAs(h.token, http.MethodPost, "/api/plugins/"+action, studioBody(settings))
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("plugin %s returned %s", action, res.Status)
			}
		}
		change("configure", pluginSettings{
			ID: id, Revision: p.entries[id].Revision, Enabled: true, AgentIDs: []string{a.ID}, AllowFile: true,
		})
		wire = tools.WireNameFor(pluginServerName(id), "video_probe")
		defer change("remove", pluginSettings{ID: id, Revision: p.entries[id].Revision})
	}
	source := h.studioConversationAs(aliceToken, a.ID)
	if err := os.WriteFile(filepath.Join(h.session(source).cwd, "source.mp4"), data, 0600); err != nil {
		t.Fatal(err)
	}
	create := map[string]any{"action": "create", "name": "读取视频", "request_id": "create-video", "tool_approval_mode": "auto", "steps": []af.Step{{ID: "inspect", Kind: "agent", Task: "查看视频"}}}
	d := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", create, 200), "workflow")
	trial := map[string]any{"action": "trial", "workflow_id": d.ID, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash, "request_id": "trial-video", "source_session_id": source, "files": []string{"source.mp4"}}
	start := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", trial, 200), "run")
	first := model.next(t)
	modelSchema(t, first, wire)
	if !strings.Contains(studioBody(first.messages), "inputs/01-source.mp4") {
		t.Fatal("model did not receive the frozen path")
	}
	first.reply <- toolTurn(wire, `{"path":"inputs/01-source.mp4"}`)
	result := model.next(t)
	result.reply <- textTurn("complete")
	awTestRun(t, h, aliceToken, a.ID, d.ID, start.ID, af.Completed)
	if invoked == nil {
		if !strings.Contains(studioBody(result.messages), "durationSec") || !strings.Contains(studioBody(result.messages), "320") {
			t.Fatalf("missing probe metadata: %s", studioBody(result.messages))
		}
		return
	}
	select {
	case input := <-invoked:
		if input.File == nil || input.File.Name != "01-source.mp4" || string(input.File.Data) != "original" {
			t.Fatalf("workflow input: %+v", input)
		}
	default:
		t.Fatalf("workflow plugin was not called: %s", studioBody(result.messages))
	}
}

func TestAgentPluginProjectionCollisionsAndSeal(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("ok")), pluginTestRoots(t))
	a := createStudioAgent(t, h, "Lens", "", "ready")
	before := h.mgr.agentWorkflowFingerprint(a, nil)
	grantTestLens(t, h.mgr, a.ID)
	after := h.mgr.workflowFingerprintInputs(a, nil)
	if after.digest() == before {
		t.Fatal("plugin grant was not sealed")
	}
	server := &sessionPlugins{agentID: a.ID}
	first := server.project(h.mgr.plugins, nil, nil, nil)
	if len(first) != 1 || first[0].Name() != testPluginWire {
		t.Fatalf("bad projection %+v", first)
	}
	if again := server.project(h.mgr.plugins, nil, nil, nil); again[0] != first[0] {
		t.Fatal("same revision lost approval binding")
	}
	external, err := tools.NewMCPTool("plugin-lens", &mcp.Tool{Name: "probe", InputSchema: map[string]any{"type": "object"}}, 0, func(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := server.project(h.mgr.plugins, []tools.Tool{external}, nil, []string{external.Name()}); len(got) != 1 || got[0] != external {
		t.Fatal("plugin shadowed trusted server")
	}
	if got := server.project(h.mgr.plugins, nil, []tools.Tool{external}, nil); len(got) != 0 {
		t.Fatal("plugin shadowed reserved tool")
	}
	if got := server.project(h.mgr.plugins, nil, nil, []string{testPluginWire}); len(got) != 0 {
		t.Fatal("plugin inherited an unrelated grant")
	}
	s := h.session(startStudioConversation(t, h, a.ID))
	s.policy.Set(ModeStrict, 0)
	s.policy.AllowTool(testPluginWire)
	s.refreshMCPInputCatalog()
	if _, ok := s.policy.Decide(agent.GateRequest{ToolName: testPluginWire}); !ok {
		t.Fatal("unchanged plugin lost explicit session approval")
	}
	h.mgr.plugins.mu.Lock()
	entry := h.mgr.plugins.entries["lens"]
	entry.Revision++
	h.mgr.plugins.entries[entry.ID] = entry
	h.mgr.plugins.mu.Unlock()
	s.refreshMCPInputCatalog()
	if _, ok := s.policy.Decide(agent.GateRequest{ToolName: testPluginWire}); ok {
		t.Fatal("changed plugin retained session approval")
	}
	old := af.Run{AgentSnapshot: after.snapshot(a, nil), AgentFingerprint: after.digest()}
	if err := h.mgr.checkAgentWorkflowFingerprint(a, nil, &old); err == nil || !strings.Contains(err.Error(), "插件 lens") {
		t.Fatalf("changed grant should be reported: %v", err)
	}
	entry.AgentIDs = []string{"other"}
	h.mgr.plugins.mu.Lock()
	h.mgr.plugins.entries[entry.ID] = entry
	h.mgr.plugins.mu.Unlock()
	if h.mgr.agentWorkflowFingerprint(a, nil) != before {
		t.Fatal("unrelated plugin changed fingerprint")
	}
}

func TestAgentPluginFileBoundary(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")), pluginTestRoots(t))
	a := awTestAgent(t, h, "视频工具")
	invoked := grantTestLens(t, h.mgr, a.ID)
	s := h.session(h.studioConversationAs(aliceToken, a.ID))
	other := h.session(h.studioConversationAs(bobToken, a.ID))
	for _, user := range []*Session{s, other} {
		if err := os.WriteFile(filepath.Join(user.cwd, "movie.mp4"), []byte(user.ID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("movie.mp4", filepath.Join(s.cwd, "alias.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other.cwd, filepath.Join(s.cwd, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(other.cwd, "movie.mp4"), filepath.Join(s.cwd, "linked.mp4")); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(s.cwd, "big.mp4")
	if err := os.WriteFile(big, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, pluginFileLimit+1); err != nil {
		t.Fatal(err)
	}
	bad := []string{"alias.mp4", "../movie.mp4", "./movie.mp4", "outside/movie.mp4", "linked.mp4", "big.mp4", filepath.Join(other.cwd, "movie.mp4")}
	files := s.pluginAttachments(append(bad, "movie.mp4"))
	if len(files) != 1 || files["movie.mp4"] != awResourceHash([]byte(s.ID)) {
		t.Fatalf("unexpected grants %+v", files)
	}
	// Even a valid grant cannot be used by a second account's projected tool,
	// after the input changed on disk, or after the granting run ended.
	run := &pluginRun{session: s, files: files}
	ctx := context.WithValue(t.Context(), pluginRunKey{}, run)
	s.mu.Lock()
	s.active = &activeRun{pluginInput: run}
	s.mu.Unlock()
	t.Cleanup(func() { s.mu.Lock(); s.active = nil; s.mu.Unlock() })
	try := func(target *Session, rel string) {
		t.Helper()
		method, ok := target.agent.Tool(testPluginWire)
		if !ok {
			t.Fatal("no tool")
		}
		raw, _ := json.Marshal(map[string]string{"path": rel})
		if _, err := method.Execute(ctx, raw); err == nil {
			t.Fatalf("accepted ungranted file %q", rel)
		}
	}
	for _, rel := range bad {
		try(s, rel)
	}
	try(other, "movie.mp4")
	if err := os.WriteFile(filepath.Join(s.cwd, "movie.mp4"), []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	try(s, "movie.mp4")
	s.mu.Lock()
	s.active = nil
	s.mu.Unlock()
	if err := os.WriteFile(filepath.Join(s.cwd, "movie.mp4"), []byte(s.ID), 0600); err != nil {
		t.Fatal(err)
	}
	try(s, "movie.mp4")
	if len(invoked) != 0 {
		t.Fatal("denied request reached plugin")
	}
}

// An operator can save from the management page while the model is thinking.
// No plugin had file permission when the user submitted the attachment.
func TestPluginFileGrantDuringMessage(t *testing.T) {
	for _, replace := range []bool{false, true} {
		name := "original"
		if replace {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			model := &catalogModel{requests: make(chan catalogModelCall, 4)}
			h := newHarness(t, nil, pluginTestRoots(t), func(c *Config) {
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
			})
			a := createStudioAgent(t, h, "Video", "", "ready")
			invoked := grantTestLens(t, h.mgr, a.ID)
			p := h.mgr.plugins
			p.dir = t.TempDir()
			lens := p.entries["lens"]
			lens.AllowFile = false
			p.entries["lens"] = lens
			sid := startStudioConversation(t, h, a.ID)
			s := h.session(sid)
			s.policy.Set(ModeAuto, 0)
			path := filepath.Join(s.cwd, "clip.mp4")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			h.post("/api/sessions/"+sid+"/messages", `{"prompt":"review the clip","attachments":["clip.mp4"]}`, http.StatusAccepted)
			call := model.next(t)
			modelSchema(t, call, testPluginWire)
			if replace {
				if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h.post("/api/plugins/configure", studioBody(pluginSettings{
				ID: lens.ID, Revision: 1, AgentIDs: []string{a.ID}, Enabled: true, AllowFile: true, Hosts: []string{"new.example"},
			}), http.StatusOK)
			call.reply <- toolTurn(testPluginWire, `{"path":"clip.mp4"}`)
			next := model.next(t)
			finishCatalogRun(t, s, next)
			if replace {
				if len(invoked) != 0 {
					t.Fatal("file replacement between input and grant reached the runtime")
				}
				return
			}
			if len(invoked) != 1 {
				t.Fatalf("expected exactly one invocation, got %d", len(invoked))
			}
			in := <-invoked
			if in.File == nil || string(in.File.Data) != "original" || len(in.Hosts) != 1 || in.Hosts[0] != "new.example" {
				t.Fatal("the first call after save did not use the original file and new settings")
			}
		})
	}
}
