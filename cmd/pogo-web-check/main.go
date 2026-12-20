// pogo-web-check is an isolated acceptance fixture, not a production Pogo
// server. It is the host of a throwaway runner and gateway: it binds QA owners
// and sessions of its own and never reads real accounts. What drives it is in
// scripts/web-services/acceptance.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/yosukeno/pogo/internal/webgateway"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "isolated website check:", err)
		os.Exit(1)
	}
}

func run() error {
	token := os.Getenv("POGO_WEB_RUNNER_TOKEN")
	qaToken := os.Getenv("POGO_WEB_QA_TOKEN")
	if len(qaToken) < 32 {
		return errors.New("explicit QA token is required")
	}
	root := os.Getenv("POGO_WEB_SERVICE_ROOT")
	workspace := os.Getenv("POGO_WEB_QA_WORKSPACE")
	if root == "" || workspace == "" {
		return errors.New("explicit private root/workspace are required")
	}
	runnerURL := os.Getenv("POGO_WEB_SERVICE_RUNNER_URL")
	runner, err := webservice.NewRunnerRPCClient(runnerURL, token)
	if err != nil {
		return err
	}
	gateway := webgateway.NewAdminClient(os.Getenv("POGO_WEB_SERVICE_GATEWAY_SOCKET"))
	defer gateway.Close()
	manager, err := webservice.NewManager(webservice.Options{Root: root, Installation: os.Getenv("POGO_WEB_SERVICE_INSTALLATION"), Runner: runner, Gateway: gateway})
	if err != nil {
		return err
	}
	defer manager.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	preflight, done := context.WithTimeout(ctx, 15*time.Second)
	err = manager.Preflight(preflight)
	done()
	if err != nil {
		return err
	}
	host := &qaHost{manager: manager, gateway: gateway, workspace: workspace, qaToken: qaToken, runnerURL: strings.TrimRight(runnerURL, "/"), runnerToken: token,
		// A build source may be hundreds of megabytes: no overall deadline here.
		client: &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	scope, err := host.scope(nil)
	if err != nil {
		return err
	}
	if err := writeDefaultProject(scope.Workspace); err != nil {
		return err
	}
	server := &http.Server{Addr: "0.0.0.0:7777", Handler: host, ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	fmt.Fprintln(os.Stdout, "QA_MANAGER_READY")
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	return server.Shutdown(shutdown)
}

func writeDefaultProject(workspace string) error {
	project := filepath.Join(workspace, "app")
	if err := os.MkdirAll(project, 0755); err != nil {
		return err
	}
	source := filepath.Join(project, "app.py")
	if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
		return os.WriteFile(source, []byte(pythonApp), 0644)
	}
	return nil
}

type qaHost struct {
	manager                *webservice.Manager
	gateway                webservice.Gateway
	workspace, qaToken     string
	runnerURL, runnerToken string
	client                 *http.Client
}

var qaName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// scope is the caller's QA identity: two headers, never a real account or
// conversation. Each scope has a workspace of its own.
func (h *qaHost) scope(r *http.Request) (webservice.Scope, error) {
	owner, session, unit := "isolated-qa-owner", "isolated-qa-session", ""
	if r != nil {
		if v := r.Header.Get("X-QA-Owner"); v != "" {
			owner = v
		}
		if v := r.Header.Get("X-QA-Session"); v != "" {
			session = v
		}
		unit = r.Header.Get("X-QA-Unit")
	}
	if !qaName.MatchString(owner) || !qaName.MatchString(session) || unit != "" && !qaName.MatchString(unit) {
		return webservice.Scope{}, errors.New("QA identities are lowercase letters, digits and hyphens")
	}
	workspace := filepath.Join(h.workspace, owner, session)
	if err := os.MkdirAll(workspace, 0755); err != nil {
		return webservice.Scope{}, err
	}
	scope := webservice.Scope{Owner: owner, Session: session, Workspace: workspace}
	if unit != "" {
		scope.Session, scope.Unit = "unit:"+unit, unit
	}
	return scope, nil
}

func (h *qaHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/health" {
		_, _ = io.WriteString(w, `{"ready":true,"fixture":true}`)
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), []byte(h.qaToken)) != 1 {
		http.Error(w, "QA authentication required", 401)
		return
	}
	if action, ok := strings.CutPrefix(r.URL.Path, "/qa/runner/"); ok {
		h.runnerCall(w, r, action)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	scope, err := h.scope(r)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid QA body", 400)
		return
	}
	if action, ok := strings.CutPrefix(r.URL.Path, "/qa/gateway/"); ok {
		h.gatewayCall(w, r, action, body)
		return
	}
	if action, ok := strings.CutPrefix(r.URL.Path, "/qa/host/"); ok {
		h.hostCall(w, r, scope, action, body)
		return
	}
	tool := &tools.WebService{Backend: h.manager.Bind(scope)}
	switch r.URL.Path {
	case "/qa/execute":
		result, err := tool.Execute(r.Context(), body)
		if err != nil {
			reply(w, nil, err)
			return
		}
		_, _ = io.WriteString(w, result.Text)
	case "/qa/tool":
		reply(w, map[string]any{"description": tool.Description(), "input_schema": tool.InputSchema(), "profiles": h.manager.Profiles(), "workspace": scope.Workspace}, nil)
	case "/qa/settings":
		if len(bytes.TrimSpace(body)) == 0 {
			reply(w, h.manager.Settings(), nil)
			return
		}
		var policy webservice.Policy
		if err := json.Unmarshal(body, &policy); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		update, err := h.manager.UpdateSettings(r.Context(), policy)
		reply(w, update, err)
	case "/qa/delete-service":
		var input struct {
			ServiceID string `json:"service_id"`
		}
		if err := json.Unmarshal(body, &input); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		reply(w, map[string]bool{"deleted": true}, h.manager.DeleteService(r.Context(), scope, input.ServiceID))
	case "/qa/delete-session":
		if err := h.manager.DeleteSession(r.Context(), scope.Owner, scope.Session); err != nil {
			http.Error(w, "cleanup was not confirmed", 500)
			return
		}
		_, _ = io.WriteString(w, `{"deleted":true}`)
	case "/qa/edit":
		source := filepath.Join(scope.Workspace, "app", "app.py")
		data, err := os.ReadFile(source)
		if err == nil {
			err = os.WriteFile(source, []byte(strings.ReplaceAll(string(data), "version-one", "version-two")), 0644)
		}
		if err != nil {
			http.Error(w, "edit failed", 500)
			return
		}
		_, _ = io.WriteString(w, `{"edited":true}`)
	default:
		http.NotFound(w, r)
	}
}

// runnerCall forwards one request to the runner's private control API unchanged,
// adding the token: the acceptance scripts speak the wire contract themselves
// (docs/design/web-services.md 4.2) without ever holding the runner's token.
func (h *qaHost) runnerCall(w http.ResponseWriter, r *http.Request, action string) {
	if u, err := url.Parse(action); err != nil || u.IsAbs() || strings.Contains(action, "..") {
		http.Error(w, "invalid runner action", 400)
		return
	}
	out, err := http.NewRequestWithContext(r.Context(), r.Method, h.runnerURL+"/v1/runner/"+action, r.Body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	out.ContentLength = r.ContentLength
	out.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	out.Header.Set("Authorization", "Bearer "+h.runnerToken)
	response, err := h.client.Do(out)
	if err != nil {
		http.Error(w, "the runner did not answer", 502)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

// gatewayCall reaches the gateway's management socket through this process, its
// only controller. It lets a record the Manager does not hold be published, so
// the runner and the gateway can be judged before the Manager can build.
func (h *qaHost) gatewayCall(w http.ResponseWriter, r *http.Request, action string, body []byte) {
	var input struct {
		Record  webservice.Record `json:"record"`
		GrantID string            `json:"grant_id"`
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &input); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	ctx := r.Context()
	switch action {
	case "capabilities":
		source, ok := h.gateway.(webservice.CapabilityGateway)
		if !ok {
			reply(w, nil, webservice.Fail("NOT_FOUND", "this build's gateway client has no capabilities action"))
			return
		}
		value, err := source.Capabilities(ctx)
		reply(w, value, err)
	case "apply":
		reply(w, map[string]bool{"applied": true}, h.gateway.Apply(ctx, input.Record))
	case "revoke":
		reply(w, map[string]bool{"revoked": true}, h.gateway.Revoke(ctx, input.Record))
	case "probe":
		value, err := h.gateway.Probe(ctx, input.Record)
		reply(w, value, err)
	case "open":
		value, err := h.gateway.Open(ctx, input.Record)
		reply(w, value, err)
	case "close-grant":
		reply(w, map[string]bool{"closed": true}, h.gateway.CloseGrant(ctx, input.Record, input.GrantID))
	default:
		http.NotFound(w, r)
	}
}

func reply(w http.ResponseWriter, value any, err error) {
	if err != nil {
		w.WriteHeader(400)
		var typed *webservice.Error
		if errors.As(err, &typed) {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": typed})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		}
		return
	}
	_ = json.NewEncoder(w).Encode(value)
}

const pythonApp = `import json, os, sqlite3
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

VERSION = "version-one"
DATA = os.path.join(os.environ.get("POGO_DATA_DIR", "/data"), "counter.sqlite")

def counter(increment=False):
    with sqlite3.connect(DATA) as db:
        db.execute("create table if not exists counter (id integer primary key, value integer)")
        db.execute("insert or ignore into counter values (1, 0)")
        if increment:
            db.execute("update counter set value=value+1 where id=1")
        return db.execute("select value from counter where id=1").fetchone()[0]

class Handler(BaseHTTPRequestHandler):
    def reply(self, data, kind="application/json"):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    def do_GET(self):
        if self.path == "/api/counter":
            self.reply(json.dumps({"version": VERSION, "count": counter()}).encode())
        else:
            self.reply(('''<!doctype html><html lang="zh"><meta charset="utf-8"><title>Pogo Python 服务验收</title>
<style>body{font:18px system-ui;max-width:760px;margin:60px auto;padding:24px;background:#f5f7fb;color:#203046}button{font:inherit;padding:12px 24px;border:0;border-radius:10px;background:#3665d6;color:white}pre{padding:20px;background:white;border:1px solid #ccd4e0;border-radius:12px}</style>
<h1>Pogo Python 服务验收</h1><p>独立容器 · 网关入口 · 持久计数</p><p id="version">'''+VERSION+'''</p><button id="increment">计数 +1</button><pre id="result">正在读取…</pre>
<script>async function load(method){try{const r=await fetch('/api/counter',{method:method||'GET'});document.querySelector('#result').textContent=JSON.stringify(await r.json(),null,2)}catch(e){document.querySelector('#result').textContent=String(e)}}document.querySelector('#increment').onclick=()=>load('POST');load();</script></html>''').encode(), "text/html; charset=utf-8")
    def do_POST(self):
        if self.path != "/api/counter":
            self.send_error(404)
        else:
            self.reply(json.dumps({"version": VERSION, "count": counter(True)}).encode())
    def log_message(self, fmt, *args):
        print("qa-http", self.command, self.path, flush=True)

ThreadingHTTPServer((os.environ.get("HOST", "0.0.0.0"), int(os.environ.get("PORT", "8080"))), Handler).serve_forever()
`
