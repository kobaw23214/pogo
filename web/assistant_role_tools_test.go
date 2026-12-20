package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// toolNamesLog keeps the names of the tools every model call was given.
type toolNamesLog struct {
	mu    sync.Mutex
	calls [][]string
}

func (l *toolNamesLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.calls)
}

func (l *toolNamesLog) last() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.calls) == 0 {
		return nil
	}
	return slices.Clone(l.calls[len(l.calls)-1])
}

func (l *toolNamesLog) all() [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// modelGate holds one model call when armed: the call says it has begun, and
// waits to be let go.
type modelGate struct {
	mu               sync.Mutex
	entered, release chan struct{}
}

func (g *modelGate) arm() (entered, release chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.entered, g.release = make(chan struct{}), make(chan struct{})
	return g.entered, g.release
}

func (g *modelGate) take() (entered, release chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entered, release = g.entered, g.release
	g.entered, g.release = nil, nil
	return entered, release
}

type toolNamesClient struct {
	model string
	log   *toolNamesLog
	gate  *modelGate // optional
}

func (c *toolNamesClient) Model() string { return c.model }

func (c *toolNamesClient) Stream(ctx context.Context, _ string, _ []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	names := make([]string, 0, len(schemas))
	for _, s := range schemas {
		names = append(names, s.Name)
	}
	c.log.mu.Lock()
	c.log.calls = append(c.log.calls, names)
	c.log.mu.Unlock()
	if c.gate != nil {
		if entered, release := c.gate.take(); entered != nil {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return llm.Response{}, ctx.Err()
			}
		}
	}
	return textTurn("done"), nil
}

// executors are, of the tools a model call was given, the ones that run or
// change something, and anything from an MCP server: what a conversation with
// a role is not given.
func executors(names []string) []string {
	out := []string{}
	for _, n := range names {
		switch {
		case n == "bash", n == "write", n == "edit", n == "browser", n == "subagent", n == "web_service",
			strings.HasPrefix(n, "shell_"), strings.HasPrefix(n, "mcp_"):
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// A conversation with a role keeps the tools of its role, whatever the Agent
// it is bound to selects.
//
// The Router of assistant mode and an account's own assistant are built with
// a read-only core and their coordination tools; a member's own Agent in a
// room has write and edit besides (manager.go). None is given what its Agent
// selects: its tools, the tools its Skills declare, its MCP servers. That
// held where the conversation is built and at the idle boundaries
// (syncStudioCapabilities), and nowhere else the selection reaches a
// conversation:
//
//   - every run refreshed the MCP catalog into the conversation, so a Router
//     had its Agent's MCP tools from its first run;
//   - saving the Agent applied its tools, Skills and MCP servers to every
//     loaded conversation of it, the Router among them, and so did the
//     conversation's page each time it was opened (the three …-config/sync
//     routes): after an edit the Router had bash, write and edit.
//
// With an assistant's own definition changed, the same reached a room: a
// member's own Agent there was given a shell and MCP tools, in a room that is
// someone else's.
func TestAConversationWithARoleKeepsTheToolsOfItsRole(t *testing.T) {
	// As on a host that can confine a room's commands: without that a room
	// has no shell whatever is selected (room_shell.go).
	stubRoomShell(t, true)
	fixture := newWebCatalogFixture(t, false, true)
	store := filepath.Join(t.TempDir(), "mcp.json")
	if err := mcpclient.Save(store, mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"remote": {URL: fixture.url, Trust: true, StartupTimeoutMs: 5000}}}); err != nil {
		t.Fatal(err)
	}
	log := &toolNamesLog{}
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.MCPClientStore = store
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &toolNamesClient{model: rc.Model, log: log}
		}
	})
	// say sends a prompt to a conversation and returns the executors among the
	// tools its model call was given.
	say := func(bearer, sid string, body map[string]any) []string {
		t.Helper()
		before := log.count()
		h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(body), http.StatusAccepted)
		waitFor(t, 10*time.Second, func() bool { return log.count() > before && !h.session(sid).Active() })
		return executors(log.last())
	}
	hello := map[string]any{"prompt": "hello"}
	// open does what the conversation's page does each time it is opened:
	// it asks for each selection to be brought up to date.
	open := func(bearer, agentID, sid string) {
		t.Helper()
		for _, kind := range []string{"skill-config", "tools-config", "mcp-config"} {
			var got struct {
				Deferred bool     `json:"deferred"`
				Tools    []string `json:"tools"`
			}
			raw := h.expect(bearer, http.MethodPost, "/api/apps/"+agentID+"/sessions/"+sid+"/"+kind+"/sync", "{}", http.StatusOK)
			if err := json.Unmarshal(raw, &got); err != nil || got.Deferred {
				t.Fatalf("%s sync of %s: %v, deferred %v (%s)", kind, sid, err, got.Deferred, raw)
			}
			if x := executors(got.Tools); kind == "tools-config" && len(x) > 0 && !slices.Equal(x, []string{"edit", "write"}) {
				t.Errorf("the tools sync of a conversation with a role reports %v", x)
			}
		}
	}
	// redefine changes a definition and applies it as saving it does
	// (handleStudioUpdate), without going through the route.
	redefine := func(id string, tools, servers []string) {
		t.Helper()
		a, ok := h.mgr.studio.get(id)
		if !ok {
			t.Fatalf("no Agent %s", id)
		}
		in := a.studioInput
		in.Tools, in.MCPServers = &tools, &servers
		if _, err := h.mgr.studio.put(id, in, a.Revision); err != nil {
			t.Fatal(err)
		}
		h.mgr.syncStudioModels(id)
		h.mgr.syncStudioSkills(id)
		h.mgr.syncStudioTools(id)
		h.mgr.syncStudioMCPs(id)
	}

	// 1. Assistant mode on an Agent that selects executors and an MCP server.
	def := studioAgentBody("Worker", "does things.", "ready")
	def["tools"], def["mcp_servers"], def["skills"] = []string{"read", "bash", "write"}, []string{"remote"}, []string{}
	var a studioAgent
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	var ensured struct {
		Router string `json:"router_session_id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/apps/"+a.ID+"/assistant", "", http.StatusOK), &ensured); err != nil || ensured.Router == "" {
		t.Fatalf("the Router: %v", err)
	}
	if got := say(aliceToken, ensured.Router, hello); len(got) > 0 {
		t.Errorf("the Router's first run was given %v", got)
	}
	// Its owner saves the Agent with another selection, through the route.
	def["revision"], def["tools"] = a.Revision, []string{"read", "bash", "write", "edit"}
	h.expect(aliceToken, http.MethodPatch, "/api/manage/agents/"+a.ID, studioBody(def), http.StatusOK)
	if got := say(aliceToken, ensured.Router, hello); len(got) > 0 {
		t.Errorf("after its Agent was saved with other tools, the Router was given %v", got)
	}
	open(aliceToken, a.ID, ensured.Router)
	if got := say(aliceToken, ensured.Router, hello); len(got) > 0 {
		t.Errorf("after its page was opened, the Router was given %v", got)
	}
	// Nothing waits to be applied to it, as far as its page is told.
	var caps map[string]any
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/apps/"+a.ID+"/sessions/"+ensured.Router+"/capabilities", "", http.StatusOK), &caps); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"skills_pending", "mcp_pending", "tools_pending"} {
		if caps[key] != false {
			t.Errorf("the Router's page is told %s = %v", key, caps[key])
		}
	}
	// What the person may attach for it to pass on is still listed: the
	// methods a conversation of the Agent has, none of them the Router's own.
	var catalog struct {
		Methods []struct {
			Server string `json:"server"`
			Name   string `json:"name"`
		} `json:"mcp_methods"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/tools?session_id="+ensured.Router+"&agent_id="+a.ID, "", http.StatusOK), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Methods) != 1 || catalog.Methods[0].Server != "remote" || catalog.Methods[0].Name != "echo" {
		t.Errorf("the MCP methods to attach in the Router's composer: %+v, want remote/echo", catalog.Methods)
	}
	// An ordinary conversation of the same Agent has what the Agent selects.
	plain := h.studioConversationAs(aliceToken, a.ID)
	if got := say(aliceToken, plain, hello); !slices.Contains(got, "bash") || !slices.Contains(got, "edit") || !slices.Contains(got, "mcp_remote_echo") {
		t.Errorf("an ordinary conversation of the Agent was given %v, want its bash, edit and MCP tools", got)
	}

	// 2. An account's own assistant, with its definition changed under it.
	var assistant superEnsured
	if err := json.Unmarshal(h.expect(bobToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &assistant); err != nil || assistant.SessionID == "" {
		t.Fatalf("bob's assistant: %v", err)
	}
	// 3. And it as bob's own Agent in a room of alice's, made before the change.
	before, _ := h.createMyRoom(aliceToken, "before", "bob")
	inRoom := memberAgentsOf(before)["bob"]
	ask := map[string]any{"prompt": "@bob的Agent hello", "to_agent": true}
	if got := say(bobToken, assistant.SessionID, hello); len(got) > 0 {
		t.Errorf("bob's assistant, as made, was given %v", got)
	}
	roomTools := []string{"edit", "write"}
	if got := say(bobToken, inRoom.SessionID, ask); !slices.Equal(got, roomTools) {
		t.Errorf("bob's own Agent in the room, as made, was given %v, want %v", got, roomTools)
	}
	redefine(assistant.AgentID, []string{"bash", "write", "edit", "browser"}, []string{"remote"})
	open(bobToken, assistant.AgentID, assistant.SessionID)
	open(aliceToken, assistant.AgentID, inRoom.SessionID) // any member opens the room's pages
	if got := say(bobToken, assistant.SessionID, hello); len(got) > 0 {
		t.Errorf("bob's assistant, its definition changed, was given %v", got)
	}
	if got := say(bobToken, inRoom.SessionID, ask); !slices.Equal(got, roomTools) {
		t.Errorf("bob's own Agent in alice's room, its definition changed, was given %v, want %v", got, roomTools)
	}
	// A room made after the change builds it from the changed definition.
	after, _ := h.createMyRoom(aliceToken, "after", "bob")
	later := memberAgentsOf(after)["bob"]
	open(bobToken, assistant.AgentID, later.SessionID)
	if got := say(bobToken, later.SessionID, ask); !slices.Equal(got, roomTools) {
		t.Errorf("bob's own Agent in a room made after the change was given %v, want %v", got, roomTools)
	}
}

// What a conversation with a role offers to attach follows its Agent; its
// tools stay its role's.
//
// The Router of assistant mode runs no Skill and calls no MCP method: what the
// person attaches there goes with its next hand-off, to a conversation made
// from the Agent as it is then (assistant_refs.go). Its composer offers the
// Skills and the MCP methods of the Agent's selection, and its page lists
// them. Once a conversation with a role stopped being given what its Agent
// selects (keepsRoleTools), those lists stayed as they were when it was made:
// a Skill or a server added to the Agent could not be attached there, and one
// taken away still could. The syncs bring such a conversation its Agent's
// Skills and MCP servers again, as lists only, at the boundaries they apply
// anything at: at once when it is idle, at the end of its run when it is busy.
func TestTheListsOfAConversationWithARoleFollowItsAgent(t *testing.T) {
	dir := t.TempDir()
	alpha := writeTestSkill(t, dir, "alpha", "ALPHA skill", "# Alpha body")
	beta := writeManifestSkill(t, dir, "beta", "BETA skill", "beta.echo")
	fixture := newWebCatalogFixture(t, false, true)
	store := filepath.Join(t.TempDir(), "mcp.json")
	if err := mcpclient.Save(store, mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"remote": {URL: fixture.url, Trust: true, StartupTimeoutMs: 5000}}}); err != nil {
		t.Fatal(err)
	}
	log, gate := &toolNamesLog{}, &modelGate{}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.Skills = []skills.Skill{alpha, beta}
		c.MCPClientStore = store
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &toolNamesClient{model: rc.Model, log: log, gate: gate}
		}
	})
	waitCatalog(t, h.mgr.poolFor(nil), func(list []tools.Tool, _ []mcpclient.Status) bool { return len(list) > 0 })
	a := postStudioAgent(t, h, studioAgentCapsBody("Worker", "ready", map[string]any{"skills": []string{skillIDOf(alpha)}, "tools": []string{"read"}, "mcp_servers": []string{}}), 201)
	var ensured struct {
		Router string `json:"router_session_id"`
	}
	if err := decodeJSONBody(h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant", ""), &ensured); err != nil || ensured.Router == "" {
		t.Fatalf("the Router: %v %+v", err, ensured)
	}
	router := ensured.Router
	// expect checks what the Router's page offers and lists: the Skills and
	// the MCP methods its composer offers to attach, the servers it lists.
	expect := func(when string, wantSkills, wantMethods, wantServers []string) {
		t.Helper()
		if got := sessionSkillNamesHTTP(t, h, router); !slices.Equal(got, wantSkills) {
			t.Errorf("%s, the Skills the Router offers to attach: %v, want %v", when, got, wantSkills)
		}
		var catalog struct {
			Methods []struct {
				Server string `json:"server"`
				Name   string `json:"name"`
			} `json:"mcp_methods"`
		}
		if err := decodeJSONBody(h.do(http.MethodGet, "/api/tools?session_id="+router+"&agent_id="+a.ID, ""), &catalog); err != nil {
			t.Fatal(err)
		}
		methods := []string{}
		for _, m := range catalog.Methods {
			methods = append(methods, m.Server+"/"+m.Name)
		}
		if !slices.Equal(methods, wantMethods) {
			t.Errorf("%s, the MCP methods the Router offers to attach: %v, want %v", when, methods, wantMethods)
		}
		if got := stringField(t, sessionCapabilities(t, h, a.ID, router), "mcp_servers"); !slices.Equal(got, wantServers) {
			t.Errorf("%s, the MCP servers the Router's page lists: %v, want %v", when, got, wantServers)
		}
	}
	// given is what the Router's model was given on its last call that a run
	// of it may not have: anything that runs or changes something, a tool a
	// Skill declares, an MCP tool.
	given := func() []string {
		t.Helper()
		got := executors(log.last())
		if slices.Contains(log.last(), "beta_echo") {
			got = append(got, "beta_echo")
		}
		return got
	}

	expect("as made", []string{"alpha"}, []string{}, []string{})
	studioAsk(t, h, router, "hello")
	if got := given(); len(got) > 0 {
		t.Errorf("as made, the Router was given %v", got)
	}

	// Its Agent gains a Skill that declares a tool, an MCP server and a shell.
	a = patchStudioPolicy(t, h, a, map[string]any{"skills": []string{skillIDOf(alpha), skillIDOf(beta)}, "mcp_servers": []string{"remote"}, "tools": []string{"read", "bash"}})
	expect("once its Agent was saved", []string{"alpha", "beta"}, []string{"remote/echo"}, []string{"remote"})
	caps := sessionCapabilities(t, h, a.ID, router)
	for _, key := range []string{"skills_pending", "mcp_pending", "tools_pending"} {
		if caps[key] != false {
			t.Errorf("once its Agent was saved, the Router's page is told %s = %v", key, caps[key])
		}
	}
	studioAsk(t, h, router, "hello again")
	if got := given(); len(got) > 0 {
		t.Errorf("once its Agent was saved, the Router was given %v", got)
	}

	// Saved again while the Router is answering: the lists change when the
	// run is over, as they would for any conversation.
	entered, release := gate.arm()
	var once sync.Once
	defer once.Do(func() { close(release) })
	run := h.start(router, "busy")
	defer run.close()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the Router's model was not asked")
	}
	a = patchStudioPolicy(t, h, a, map[string]any{"skills": []string{skillIDOf(alpha)}, "mcp_servers": []string{}})
	if result := syncStudioSkillsHTTP(t, h, a.ID, router); !result.Deferred || result.Changed {
		t.Errorf("mid-run, the Skill sync of the Router: %+v, want it deferred", result)
	}
	expect("mid-run", []string{"alpha", "beta"}, []string{"remote/echo"}, []string{"remote"})
	if caps := sessionCapabilities(t, h, a.ID, router); caps["skills_pending"] != true || caps["mcp_pending"] != true {
		t.Errorf("mid-run, the Router's page is not told the lists are to change: skills_pending %v, mcp_pending %v", caps["skills_pending"], caps["mcp_pending"])
	}
	once.Do(func() { close(release) })
	run.wait(t, EvRunEnd)
	waitFor(t, 10*time.Second, func() bool { return slices.Equal(sessionSkillNamesHTTP(t, h, router), []string{"alpha"}) })
	expect("after the run", []string{"alpha"}, []string{}, []string{})

	// Through all of it the Router's model was given none of that.
	for i, call := range log.all() {
		if x := executors(call); len(x) > 0 || slices.Contains(call, "beta_echo") {
			t.Errorf("model call %d of the Router was given %v", i+1, call)
		}
	}
}

// The same for the Skills of a runtime package: the Router lists them as its
// Agent selects them and is given none of the package's tools.
func TestTheRuntimeSkillsAConversationWithARoleListsFollowItsAgent(t *testing.T) {
	h, _, conversation, runtimeID := runtimeSkillObserveFixture(t, []llm.Response{textTurn("done")})
	binding, _ := h.mgr.studio.binding(conversation.ID)
	agentID := binding.Agent.ID
	var ensured struct {
		Router string `json:"router_session_id"`
	}
	if err := decodeJSONBody(h.do(http.MethodPost, "/api/apps/"+agentID+"/assistant", ""), &ensured); err != nil || ensured.Router == "" {
		t.Fatalf("the Router: %v %+v", err, ensured)
	}
	router := h.session(ensured.Router)
	// The package's tools, as an ordinary conversation of the Agent has them.
	descriptors := h.session(conversation.ID).runtimeSkillSnapshot().Descriptors()
	if len(descriptors) == 0 {
		t.Fatal("the runtime package declares no tools")
	}
	noTools := func(when string) {
		t.Helper()
		for _, d := range descriptors {
			if _, ok := router.agent.Tool(d.Name); ok {
				t.Errorf("%s, the Router was given the package's tool %s", when, d.Name)
			}
		}
	}
	listed := func() bool { return slices.Contains(sessionSkillNamesHTTP(t, h, ensured.Router), "replace-fixture") }
	if !listed() {
		t.Fatalf("as made, the Router does not list the package's Skill: %v", sessionSkillNamesHTTP(t, h, ensured.Router))
	}
	noTools("as made")

	a, _ := h.mgr.studio.get(agentID)
	a = patchStudioPolicy(t, h, a, map[string]any{"skills": []string{}})
	if listed() {
		t.Errorf("with the package taken off its Agent, the Router still lists its Skill")
	}
	if router.runtimeSkillSnapshot() != nil {
		t.Errorf("with the package taken off its Agent, the Router still holds a session of it")
	}
	a = patchStudioPolicy(t, h, a, map[string]any{"skills": []string{runtimeID}})
	if !listed() {
		t.Errorf("with the package back on its Agent, the Router does not list its Skill: %v", sessionSkillNamesHTTP(t, h, ensured.Router))
	}
	noTools("with the package back on its Agent")
}

// Lists that cannot be brought up to date stay as they were, and the Router
// still answers.
//
// A run begins by bringing its conversation's selection up to date, and an
// ordinary conversation whose Skills cannot be applied does not start: its
// tools would not be what its Agent says. A conversation with a role takes
// its Agent's Skills and MCP servers as lists only, so for it the same failure
// is a list that stays as it was, said on its page, never its run refused.
func TestARoleConversationWhoseListsCannotBeUpdatedStillAnswers(t *testing.T) {
	dir := t.TempDir()
	alpha := writeTestSkill(t, dir, "alpha", "ALPHA skill", "# Alpha body")
	h, _ := newStudioHarness(t, []llm.Response{textTurn("done"), textTurn("done")}, func(c *Config) { c.Skills = []skills.Skill{alpha} })
	a := postStudioAgent(t, h, studioAgentCapsBody("Worker", "ready", map[string]any{"skills": []string{}}), 201)
	var ensured struct {
		Router string `json:"router_session_id"`
	}
	if err := decodeJSONBody(h.do(http.MethodPost, "/api/apps/"+a.ID+"/assistant", ""), &ensured); err != nil || ensured.Router == "" {
		t.Fatalf("the Router: %v %+v", err, ensured)
	}
	// The Agent gains a Skill without its conversations being brought along,
	// and then nothing can be written to the Agent registry.
	next := a.studioInput
	ids := []string{skillIDOf(alpha)}
	next.Skills = &ids
	if _, err := h.mgr.studio.put(a.ID, next, a.Revision); err != nil {
		t.Fatal(err)
	}
	// Its model policy, which every conversation also takes from the Agent
	// before a run and which writes the registry when the Agent's revision
	// moved, is brought up to date first: what is left behind is the list.
	if _, err := h.session(ensured.Router).SyncStudioModelPolicy(); err != nil {
		t.Fatal(err)
	}
	path := h.mgr.studio.path
	backup := path + ".fixture-backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path); _ = os.Rename(backup, path) }()
	stream := h.stream(ensured.Router, "")
	defer stream.close()
	if first := stream.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s", first.Type)
	}
	resp := h.do(http.MethodPost, "/api/sessions/"+ensured.Router+"/messages", `{"prompt":"hello"}`)
	refusal, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("the Router refused a message because its lists could not be brought up to date: %d (%s)", resp.StatusCode, refusal)
	}
	said := false
	for {
		ev := stream.next(t)
		if ev.Type == EvError && strings.Contains(ev.Error, "技能配置尚未同步") {
			said = true
		}
		if ev.Type == EvRunEnd {
			if ev.Error != "" {
				t.Errorf("the Router's run ended with %q", ev.Error)
			}
			break
		}
	}
	if !said {
		t.Error("the Router's page was not told its Skills could not be brought up to date")
	}
	if got := sessionSkillNamesHTTP(t, h, ensured.Router); len(got) != 0 {
		t.Errorf("the Router lists %v, though its lists could not be brought up to date", got)
	}
}
