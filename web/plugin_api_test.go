package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func testPluginEntry() pluginEntry {
	return pluginEntry{ID: "sample", Version: "1.0.0", Ref: strings.Repeat("a", 64),
		Fields: []pluginField{{Name: "key", Type: "secret"}, {Name: "limit", Type: "number", Default: float64(4)}},
		Tools:  []pluginMethod{{Name: "inspect", Description: "Inspect the file", InputSchema: map[string]any{"type": "object"}}}}
}

func testPluginSocket(t *testing.T, call http.HandlerFunc) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pogo-plugins-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runtime.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: call}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	t.Setenv("POGO_PLUGIN_SOCKET", socket)
	return socket
}

func TestPluginCenterLifecycle(t *testing.T) {
	socket := testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, 200, map[string]string{"version": "test"})
		case "/install":
			e := testPluginEntry()
			var q pluginInstall
			if json.NewDecoder(r.Body).Decode(&q) != nil {
				t.Error("bad install")
			}
			if q.Spec == "sample@2.0.0" {
				e.Ref = strings.Repeat("b", 64)
				e.Version = "2.0.0"
			}
			// Untrusted catalog metadata cannot enable itself.
			e.Enabled = true
			e.Hosts = []string{"unapproved.example"}
			e.AllowFile = true
			writeJSON(w, 200, e)
		case "/call":
			var c pluginInvocation
			if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
				t.Error(err)
			}
			if c.Args["path"] != nil || c.File == nil || string(c.File.Data) != "video" || c.Config["key"] != "secret-key" {
				t.Error("unexpected invocation")
			}
			writeJSON(w, 200, map[string]string{"text": "done secret-key"})
		case "/remove":
			writeJSON(w, 200, map[string]bool{"ok": true})
		default:
			http.NotFound(w, r)
		}
	})
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Plugins", "read", "ready")
	p := h.mgr.plugins
	h.post("/api/plugins/install", `{"source":"npm","spec":"sample"}`, 200)
	if e := p.entries["sample"]; e.Enabled || e.AllowFile || len(e.Hosts) > 0 || len(p.granted(a.ID)) != 0 {
		t.Fatal("package granted itself permissions")
	}
	h.post("/api/plugins/install", `{"source":"npm","spec":"sample"}`, 400)
	h.post("/api/plugins/configure", `{"id":"sample","revision":1,"hosts":["*.example"]}`, 400)
	h.post("/api/plugins/configure", `{"id":"sample","revision":1,"agent_ids":["unknown"]}`, 400)
	h.post("/api/plugins/configure", `{"id":"sample","revision":1,"config":{"limit":"bad"}}`, 400)
	save := fmt.Sprintf(`{"id":"sample","revision":1,"enabled":true,"allow_file":true,"hosts":["api.example:443"],"agent_ids":[%q],"config":{"key":"secret-key"}}`, a.ID)
	h.post("/api/plugins/configure", save, 200)
	h.post("/api/plugins/configure", save, 409)
	list := p.granted(a.ID)
	if len(list) != 1 || list[0].Config != nil || len(p.granted("another")) != 0 {
		t.Fatal("wrong plugin projection")
	}
	if _, err := p.call(t.Context(), "another", list[0], "inspect", nil, nil); !errors.Is(err, errPluginChanged) {
		t.Fatal("other Agent could call")
	}
	if _, err := p.call(t.Context(), a.ID, list[0], "inspect", map[string]any{"path": "/etc/passwd"}, nil); err == nil {
		t.Fatal("forwarded a raw path")
	}
	out, err := p.call(t.Context(), a.ID, list[0], "inspect", map[string]any{"path": "unused"}, &pluginFile{Name: "test.mp4", Data: []byte("video")})
	if err != nil || out != "done [已隐藏]" {
		t.Fatalf("unexpected response %q: %v", out, err)
	}
	res := h.do("GET", "/api/plugins", "")
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || strings.Contains(string(b), "secret-key") || !strings.Contains(string(b), `"secrets":["key"]`) || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("invalid listing: %s", b)
	}
	other := openPluginStore(h.mgr.cfg.SessionDir, socket)
	defer other.close()
	if len(other.calls) != 2 || len(other.granted(a.ID)) != 1 || other.entries["sample"].Config["key"] != "secret-key" {
		t.Fatal("restart lost state")
	}
	h.post("/api/plugins/install", `{"source":"npm","spec":"sample@2.0.0","replace":"sample","revision":2}`, 200)
	if e := p.entries["sample"]; e.Enabled || e.Config["key"] != "secret-key" || e.Version != "2.0.0" || len(e.AgentIDs) != 1 {
		t.Fatal("upgrade did not pause and retain settings")
	}
	if _, err := p.call(t.Context(), a.ID, list[0], "inspect", nil, nil); !errors.Is(err, errPluginChanged) {
		t.Fatal("stale tool still works")
	}
	h.post("/api/plugins/configure", `{"id":"sample","revision":3,"config":{"key":""}}`, 200)
	if _, ok := p.entries["sample"].Config["key"]; ok {
		t.Fatal("credential not cleared")
	}
	h.post("/api/plugins/remove", `{"id":"sample","revision":4}`, 200)
	if len(p.entries) != 0 || len(p.pending) != 0 {
		t.Fatal("package was not removed")
	}
}

func TestPluginCenterOnlyAdministrators(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	for _, endpoint := range []string{"", "/install", "/configure", "/remove", "/inspect", "/export", "/dependencies"} {
		method := "POST"
		if endpoint == "" || endpoint == "/dependencies" {
			method = "GET"
		}
		res := h.doAs(aliceToken, method, "/api/plugins"+endpoint, "")
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s returned %d", endpoint, res.StatusCode)
		}
	}
}

func TestPluginRevokeDuringCall(t *testing.T) {
	running := make(chan struct{})
	socket := testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(running)
		<-r.Context().Done()
	})
	p := openPluginStore(t.TempDir(), socket)
	defer p.close()
	e := testPluginEntry()
	e.AgentIDs = []string{"agent"}
	e.Enabled = true
	if err := p.commit(e.ID, &e); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func(v pluginEntry) { _, err := p.call(ctx, "agent", v, "inspect", nil, nil); done <- err }(e)
	select {
	case <-running:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	e.Enabled = false
	if err := p.commit(e.ID, &e); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errPluginChanged) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("running call not canceled")
	}
}

// Only run with a disposable plugin runtime and a synthetic, three-second
// 320x180 sample. Never direct this test at an operator's installation.
func videoFixture(t *testing.T) []byte {
	t.Helper()
	socket := os.Getenv("POGO_TEST_PLUGIN_SOCKET")
	sample := os.Getenv("POGO_TEST_PLUGIN_VIDEO")
	if socket == "" || sample == "" {
		t.Skip("needs disposable video runtime")
	}
	t.Setenv("POGO_PLUGIN_SOCKET", socket)
	data, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPluginRuntimeVideoChat(t *testing.T) {
	data := videoFixture(t)
	model := &catalogModel{requests: make(chan catalogModelCall, 16)}
	h := newHarness(t, nil, func(c *Config) { c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model } })
	a := postStudioAgent(t, h, studioAgentCapsBody("Video", "ready", map[string]any{"tools": []string{"read"}, "skills": []string{}, "mcp_servers": []string{}}), 201)
	h.post("/api/plugins/install", `{"source":"video"}`, 200)
	p := h.mgr.plugins
	e := p.entries["dsh-video-lens"]
	if len(e.Tools) != 3 {
		t.Fatal("missing video tools")
	}
	h.post("/api/plugins/configure", fmt.Sprintf(`{"id":%q,"revision":%d,"agent_ids":[%q],"enabled":true,"allow_file":true}`, e.ID, e.Revision, a.ID), 200)
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)
	s.Policy().Set(ModeStrict, 0)
	file := upload2(t, h, sid, data, "demo.mp4")
	stream := h.stream(sid, "")
	defer stream.close()
	stream.wait(t, EvSnapshot)
	h.post("/api/sessions/"+sid+"/messages", fmt.Sprintf(`{"prompt":"read video metadata","attachments":[%q]}`, file.Path), 202)
	first := model.next(t)
	wire := tools.WireNameFor(pluginServerName(e.ID), "video_probe")
	modelSchema(t, first, wire)
	first.reply <- toolTurn(wire, fmt.Sprintf(`{"path":%q}`, file.Path))
	gate := stream.wait(t, EvGateRequest)
	if err := s.Gate().Decide(gate.GateID, Verdict{Allow: true}); err != nil {
		t.Fatal(err)
	}
	next := model.next(t)
	transcript, _ := json.Marshal(next.messages)
	next.reply <- textTurn("ok")
	stream.wait(t, EvRunEnd)
	s.wait()
	if !strings.Contains(string(transcript), "durationSec") || !strings.Contains(string(transcript), "320") || len(p.calls) != 1 || !p.calls[0].OK {
		t.Fatalf("missing tool response: %.1400s, calls=%+v", transcript, p.calls)
	}
	h.post("/api/plugins/remove", fmt.Sprintf(`{"id":%q,"revision":%d}`, e.ID, p.entries[e.ID].Revision), 200)
}

func TestPluginOfflineRemovalAndRestart(t *testing.T) {
	dir := t.TempDir()
	socket := testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/remove" {
			t.Errorf("unexpected RPC %s", r.URL.Path)
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	p := openPluginStore(dir, socket)
	e := testPluginEntry()
	e.AgentIDs = []string{"agent"}
	e.Enabled = true
	if err := p.commit(e.ID, &e); err != nil {
		t.Fatal(err)
	}
	p.close()

	offline := openPluginStore(dir, "")
	defer offline.close()
	if len(offline.granted("agent")) != 0 {
		t.Fatal("runtime removed but still offering tools")
	}
	if err := offline.commit(e.ID, nil); err != nil {
		t.Fatal(err)
	}
	offline.cleanup(t.Context())
	if len(offline.pending) != 1 {
		t.Fatal("missing cleanup receipt")
	}
	fresh := openPluginStore(dir, socket)
	defer fresh.close()
	if len(fresh.entries) != 0 || len(fresh.pending) != 0 || fresh.revision <= e.Revision {
		t.Fatal("restart did not finish retirement")
	}
}

func TestPluginCorruptStateIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, ".plugins", "registry.json")
	if err := writePrivateFileAtomic(filename, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	p := openPluginStore(dir, "")
	defer p.close()
	if p.loadErr == nil || len(p.granted("agent")) != 0 {
		t.Fatal("invalid registry accepted")
	}
	if data, err := os.ReadFile(filename); err != nil || string(data) != "invalid" {
		t.Fatal("registry rewritten")
	}
}
