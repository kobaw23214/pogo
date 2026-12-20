package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
)

// The built front end is compiled into the binary, so `pogo -web` needs nothing
// on disk beside itself. That single-file property is the main reason this is
// written in Go, and giving it up for a static file directory would be a poor
// trade.
//
// Building requires web/ui/dist to exist:
//
//	cd web/ui && npm ci && npm run build
//
// The committed placeholder keeps `go build` working before the first npm build;
// serveIndex detects it and serves the API listing instead of a broken page.
//
//go:embed all:ui/dist
var uiFS embed.FS

// placeholderMarker appears in the committed stand-in index.html only.
const placeholderMarker = "pogo-ui-not-built"

// embeddedUI is the build as compiled into this binary, or nil when the tree
// holds only the placeholder. The embedded files cannot change while the
// process runs, so the answer is worked out once.
var embeddedUI = sync.OnceValue(func() *staticFiles {
	sub, err := fs.Sub(uiFS, "ui/dist")
	if err != nil {
		return nil
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil || strings.Contains(string(index), placeholderMarker) {
		return nil
	}
	return newStaticFiles(sub)
})

// Keep the optional workflow path in sync with studioRoutes.ts. Malformed
// paths, Studio management pages and the retired platform routes stay closed.
var publishedAgentPage = regexp.MustCompile(`^/a/[a-zA-Z0-9_-]+/?$`)
var publishedWorkflowPage = regexp.MustCompile(`^/a/[a-zA-Z0-9_-]{1,160}/workflows(/[a-zA-Z0-9_-]{1,160})?/?$`)

// Only explicit embeds of published Agent pages and the delegated mount
// may appear in a frame on another site.
func frameableAppPage(r *http.Request) bool {
	if r.URL.Path == "/embed/" {
		return true
	}
	return r.URL.Query().Get("embed") == "1" &&
		(publishedAgentPage.MatchString(r.URL.Path) || publishedWorkflowPage.MatchString(r.URL.Path))
}

// handleUI serves the built app, falling back to index.html for any path the
// bundle does not contain. There is no router in the app yet, but the fallback
// costs nothing and stops a stray URL from returning a bare 404.
func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, diveSpeechPrefix) {
		serveDiveSpeech(w, r, "/opt/pogo-dive-asr")
		return
	}
	// Retired platform routes must not fall through to the SPA or dev proxy.
	// Agent chat embedding and Agent-private workflow routes remain separate.
	for _, prefix := range []string{"/manage/workflows", "/embed/workflows", "/api/manage/workflows", "/api/workflows", "/api/workflow-embed"} {
		if r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/") {
			http.NotFound(w, r)
			return
		}
	}
	// Another site cannot put a page of the app, signed in, under its own and
	// steer clicks into it: the app frames its own pages (the browser pane,
	// previews), nothing else does. A published Agent's embed and the /embed/
	// mount are the exceptions, made for that.
	if !frameableAppPage(r) {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
	}
	// "/" is the home address: the client route table maps it to the manage
	// surface (我的 Agents), same view as /manage. Any ?token= query rides on
	// the URL untouched — the app reads it wherever it lands.
	if s.proxy != nil {
		// Development: vite owns everything that is not /api.
		s.proxy.ServeHTTP(w, r)
		return
	}

	ui := embeddedUI()
	if ui == nil {
		s.handleAPIListing(w, r)
		return
	}

	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if ui.isDir(name) {
		http.Error(w, "ui not available", http.StatusNotFound)
		return
	}
	if !ui.has(name) {
		// A missing bundle asset is not a route: answering index.html here
		// sends HTML where a module was asked for, and the browser reports
		// "failed to fetch dynamically imported module" for a request the
		// server answered 200. That is exactly what a tab left open across a
		// redeploy does — every hashed name it still references is gone.
		// 404 says the truth; the app reloads itself on that error.
		if strings.HasPrefix(name, "assets/") {
			http.Error(w, "no such asset: "+name, http.StatusNotFound)
			return
		}
		// Unknown path: hand back the app shell rather than a 404.
		name = "index.html"
	}
	ui.serve(w, r, name)
}
