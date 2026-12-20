package webgateway

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
	"nhooyr.io/websocket"
)

const examplePreview = "wp_0123456789abcdef0123456789abcdef"

func TestPrivateWorkspacePreview(t *testing.T) {
	for _, mode := range []string{"subdomain", "path"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			var granted atomic.Bool
			granted.Store(true)
			main := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/api/web-service-previews/"+examplePreview+"/authorize" {
					http.NotFound(w, req)
					return
				}
				if strings.Contains(req.Header.Get("Cookie"), "unrelated") || req.Header.Get("X-Test") != "" {
					t.Error("unrelated headers escaped")
				}
				cookie, _ := req.Cookie("pi_session")
				if cookie == nil || cookie.Value != "fixture-owner" && !(cookie.Value == "fixture-editor" && granted.Load()) {
					http.NotFound(w, req)
					return
				}
				w.WriteHeader(204)
			})
			stream := make(chan struct{})
			app := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" || req.Header.Get(viewerProofHeader) != "" || req.Header.Get("X-Test") != "" {
					t.Error("credentials or caller headers reached the runtime")
				}
				if req.URL.Path == "/stream" {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					<-req.Context().Done()
					close(stream)
					return
				}
				if req.URL.Path == "/compressed" {
					w.Header().Set("Content-Encoding", "gzip")
					w.Header().Set("Content-Type", "text/plain")
					out := gzip.NewWriter(w)
					_, _ = io.WriteString(out, "decoded content")
					_ = out.Close()
					return
				}
				w.Header().Set("Set-Cookie", "evil=yes")
				w.Header().Set("Content-Type", "text/plain")
				fmt.Fprint(w, req.URL.RequestURI())
			})
			f := testRouter(t, app, main, func(o *RouterOptions) { o.PreviewMode = mode }, true)
			rec := f.record()
			rec.PreviewID = examplePreview
			rec.LeaseID = "private"
			if err := f.router.Apply(ctx, rec); err != nil {
				t.Fatal(err)
			}
			if _, err := f.router.Open(ctx, rec); errorCode(err) != "PERMISSION_DENIED" {
				t.Fatalf("bearer grant %v", err)
			}
			f.router.mu.Lock()
			publicGrants := len(f.router.grants)
			f.router.mu.Unlock()
			if publicGrants != 0 {
				t.Fatal("a bearer lease was installed")
			}
			url, err := f.router.PublishPreview(ctx, examplePreview, rec)
			if err != nil || url != workspacePrefix+examplePreview+"/" {
				t.Fatal(url, err)
			}
			url = f.public + url
			actor := map[string]string{"Cookie": "pi_session=fixture-editor; unrelated=value", "Authorization": "Bearer unused", "X-Test": "ignored", viewerProofHeader: "1"}
			for _, role := range []string{"fixture-owner", "fixture-editor", "stranger", ""} {
				status := 404
				if role == "fixture-owner" || role == "fixture-editor" {
					status = 200
				}
				resp, body := response(t, f.client, "GET", url, nil, map[string]string{"Cookie": "pi_session=" + role})
				if resp.StatusCode != status || status == 200 && !strings.Contains(body, "pogo-preview-connect") {
					t.Fatalf("%s: %d", role, resp.StatusCode)
				}
			}
			resp, body := response(t, f.client, "GET", url+"content/app.js?x=1", nil, actor)
			if resp.StatusCode != 200 || body != "/app.js?x=1" || resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("X-Pogo-App-Content-Type") != "text/plain" || resp.Header.Get("Content-Type") != "application/octet-stream" {
				t.Fatal(resp.StatusCode, body, resp.Header)
			}
			resp, _ = response(t, f.client, "GET", url+"content/app.js", nil, map[string]string{"Cookie": "pi_session=fixture-editor"})
			if resp.StatusCode != 404 {
				t.Fatal("direct navigation to active content")
			}
			resp, body = response(t, f.client, "GET", url+"content/compressed", nil, actor)
			if resp.StatusCode != 200 || body != "decoded content" || resp.Header.Get("Content-Encoding") != "" {
				t.Fatal("compressed resource", resp.StatusCode, body, resp.Header)
			}
			for _, site := range []string{"cross-site", "same-site"} {
				resp, _ = response(t, f.client, "GET", url+"content/app.js", nil, map[string]string{"Cookie": "pi_session=fixture-owner", viewerProofHeader: "1", "Sec-Fetch-Site": site})
				if resp.StatusCode != 404 {
					t.Fatal("cross-origin resource accepted", site)
				}
			}
			for _, origin := range []string{"null", "https://other.invalid"} {
				resp, _ = response(t, f.client, "GET", url+"socket/echo", nil, map[string]string{"Cookie": "pi_session=fixture-owner", "Upgrade": "websocket", "Origin": origin})
				if resp.StatusCode != 404 {
					t.Fatal("cross-origin socket accepted", origin)
				}
			}

			// A candidate which never became healthy must leave the previous route live.
			bad := rec
			bad.ServiceID = "candidate-bad"
			bad.State = "starting"
			if err := f.router.Apply(ctx, bad); err != nil {
				t.Fatal(err)
			}
			if _, err = f.router.PublishPreview(ctx, examplePreview, bad); errorCode(err) != "SERVICE_NOT_READY" {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("GET", url+"content/stream", nil)
			for k, v := range actor {
				req.Header.Set(k, v)
			}
			running, err := f.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer running.Body.Close()
			granted.Store(false)
			select {
			case <-stream:
			case <-time.After(5 * time.Second):
				t.Fatal("open response remained after revoke")
			}
			resp, _ = response(t, f.client, "GET", url, nil, actor)
			if resp.StatusCode != 404 {
				t.Fatal("revoked viewer opened")
			}
			if err := f.router.UnpublishPreview(ctx, examplePreview); err != nil {
				t.Fatal(err)
			}
			resp, _ = response(t, f.client, "GET", url, nil, map[string]string{"Cookie": "pi_session=fixture-owner"})
			if resp.StatusCode != 404 {
				t.Fatal("stopped preview opened")
			}
		})
	}
}

// The real browser matters here: a sandboxed opaque document drops the
// login cookie on subresources, even with credentials:include. Run with
// POGO_TEST_PREVIEW_BROWSER=1 when Playwright/Chromium is installed.
func TestWorkspacePreviewChromium(t *testing.T) {
	if os.Getenv("POGO_TEST_PREVIEW_BROWSER") != "1" {
		t.Skip("requires the trial Chromium")
	}
	var grant atomic.Bool
	grant.Store(true)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/web-service-previews/"+examplePreview+"/authorize", func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Cookie("pi_session")
		if grant.Load() && c != nil && c.Value == "fixture" {
			w.WriteHeader(204)
			return
		}
		http.NotFound(w, r)
	})
	up := httptest.NewServer(mux)
	defer up.Close()
	public := httptest.NewUnstartedServer(nil)
	host := public.Listener.Addr().String()
	router, err := NewRouter(RouterOptions{MainUpstream: up.URL, MainHosts: []string{host}, PublicOrigin: "http://" + host, PreviewMode: "path", AllowInsecureHTTP: true, AllowLoopbackUpstream: true, ControlTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer router.Close()
	public.Config.Handler = router.Handler()
	public.Start()
	defer public.Close()
	defer func() {
		if err := router.UnpublishPreview(context.Background(), examplePreview); err != nil {
			t.Error(err)
		}
	}()
	var events, sockets atomic.Int32
	project := func(version string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Error("browser credentials reached runtime")
			}
			switch r.URL.Path {
			case "/":
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<!doctype html><title>%s</title><link rel="stylesheet" href="/style.css"><h1>%s</h1><img id="logo" src="pic.svg"><strong id="out"></strong><form action="/posted" method="post"><input name="name" value="ok"><button>send</button></form><script type="module" src="./main.js"></script>`, version, version)
			case "/style.css":
				w.Header().Set("Content-Type", "text/css")
				io.WriteString(w, "h1{color:rgb(11,22,33)}")
			case "/pic.svg":
				w.Header().Set("Content-Type", "image/svg+xml")
				io.WriteString(w, `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="18"><rect width="20" height="18" fill="red"/></svg>`)
			case "/main.js":
				w.Header().Set("Content-Type", "text/javascript")
				io.WriteString(w, `import {data} from './dep.js'; document.querySelector('#out').textContent=(await data()).value;
const xhr = new XMLHttpRequest(); xhr.open('GET','/api'); xhr.responseType='json'; xhr.onload = () => { document.body.dataset.xhr = xhr.response.value; }; xhr.send();
const feed = new EventSource("/events"); feed.onmessage = e => document.body.dataset.sse = e.data;
const ws = new WebSocket("/echo","demo"); ws.onopen = () => ws.send("private socket"); ws.onmessage = e => document.body.dataset.ws = ws.protocol+":"+e.data;`)
			case "/dep.js":
				w.Header().Set("Content-Type", "text/javascript")
				io.WriteString(w, `export const data=async()=>(await fetch('/api')).json();`)
			case "/api":
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"value":"fetched"}`)
			case "/events":
				w.Header().Set("Content-Type", "text/event-stream")
				events.Add(1)
				defer events.Add(-1)
				fmt.Fprintf(w, "id: greeting\ndata: private event\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			case "/echo":
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"demo"}})
				if err != nil {
					return
				}
				defer conn.CloseNow()
				sockets.Add(1)
				defer sockets.Add(-1)
				for {
					kind, data, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					if conn.Write(r.Context(), kind, data) != nil {
						return
					}
				}
			case "/posted":
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, "<p>posted %s</p>", r.FormValue("name"))
			default:
				http.NotFound(w, r)
			}
		}))
	}
	one, two := project("one"), project("two")
	defer one.Close()
	defer two.Close()
	set := func(id, host string) error {
		rec := webservice.Record{ServiceID: id, PreviewID: examplePreview, Owner: "owner", Session: "workspace", Installation: "installed", Generation: 1, Revision: 1, State: "ready", LeaseExpiresAt: time.Now().Add(time.Hour), Instance: webservice.Instance{ID: id, NetworkID: "isolated", Upstream: strings.TrimPrefix(host, "http://")}}
		if err := router.Apply(context.Background(), rec); err != nil {
			return err
		}
		_, err := router.PublishPreview(context.Background(), examplePreview, rec)
		return err
	}
	if err := set("one", one.URL); err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("/control/swap", func(w http.ResponseWriter, r *http.Request) {
		if err := set("two", two.URL); err != nil {
			t.Error(err)
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/control/revoke", func(w http.ResponseWriter, r *http.Request) { grant.Store(false); w.WriteHeader(204) })
	mux.HandleFunc("/control/connections", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "%d %d", events.Load(), sockets.Load()) })
	cmd := exec.Command("node", "testdata/workspace_preview.cjs", public.URL+workspacePrefix+examplePreview+"/", up.URL)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, data)
	} else {
		t.Logf("%s", data)
	}
}
