package webgateway

import (
	"context"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

const workspacePrefix = "/_pogo/workspace/"
const viewerProofHeader = "X-Pogo-Preview-Resource"
const viewerRecheck = 2 * time.Second

//go:embed preview_viewer.html
var viewerHTML string

//go:embed preview_frame.js
var frameJS string

//go:embed preview_viewer.js
var viewerJS string

type publishedPreview struct {
	service string
	active  map[*activeRequest]struct{}
}

var _ webservice.PreviewGateway = (*Router)(nil)
var _ webservice.PreviewGateway = (*AdminClient)(nil)

func validPreviewID(id string) bool {
	if len(id) != 35 || !strings.HasPrefix(id, "wp_") || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id[3:])
	return err == nil
}

func (r *Router) previewReadyLocked(id string, view *publishedPreview, now time.Time) bool {
	current := r.routes[view.service]
	return current != nil && current.confirmed && !current.revoked && current.record.PreviewID == id &&
		current.record.State == "ready" && now.Before(current.record.LeaseExpiresAt)
}

func (r *Router) dropPreviewLocked(id string) {
	if old := r.previews[id]; old != nil {
		for request := range old.active {
			request.cancel()
		}
		delete(r.previews, id)
	}
}

func (r *Router) clearPreviewsLocked() {
	for id := range r.previews {
		r.dropPreviewLocked(id)
	}
}

func (r *Router) PublishPreview(ctx context.Context, id string, rec webservice.Record) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validPreviewID(id) || rec.PreviewID != id {
		return "", webservice.Fail("INVALID_ROUTE", "invalid workspace preview identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.routes[rec.ServiceID]
	view := &publishedPreview{service: rec.ServiceID, active: map[*activeRequest]struct{}{}}
	now := time.Now()
	if !r.controlAliveLocked(now) || !r.previewReadyLocked(id, view, now) || !routeIdentity(current.record, rec) ||
		rec.Generation != current.record.Generation || rec.Instance != current.record.Instance {
		return "", webservice.Fail("SERVICE_NOT_READY", "a workspace preview can publish only a current, healthy route")
	}
	if old := r.previews[id]; old == nil || old.service != rec.ServiceID {
		r.dropPreviewLocked(id)
		r.previews[id] = view
	}
	return workspacePrefix + id + "/", nil
}

func (r *Router) UnpublishPreview(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validPreviewID(id) {
		return webservice.Fail("INVALID_ROUTE", "invalid workspace preview identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropPreviewLocked(id)
	return nil
}

func (c *AdminClient) PublishPreview(ctx context.Context, id string, rec webservice.Record) (string, error) {
	if !validPreviewID(id) || rec.PreviewID != id {
		return "", webservice.Fail("INVALID_ROUTE", "invalid workspace preview identity")
	}
	var address string
	err := c.call(ctx, "publish_preview", rec, "", &address)
	return address, err
}
func (c *AdminClient) UnpublishPreview(ctx context.Context, id string) error {
	return c.call(ctx, "unpublish_preview", webservice.Record{PreviewID: id}, "", nil)
}

// The gateway asks the fixed Pogo upstream using only the viewer's actual
// credentials. The application being previewed sees none of these headers.
func (r *Router) checkViewer(ctx context.Context, id string, credentials http.Header, touch bool) bool {
	address := strings.TrimSuffix(r.opts.MainUpstream, "/") + "/api/web-service-previews/" + id + "/authorize"
	if touch {
		address += "?touch=1"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false
	}
	req.Header = credentials.Clone()
	resp, err := r.mainTransport.RoundTrip(req) // no redirects, cookies or proxy from the environment
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

func viewerCredentials(req *http.Request) http.Header {
	out := &http.Request{Header: make(http.Header)}
	for _, name := range []string{"pi_session", "pogo_workspace_preview"} {
		if cookie, err := req.Cookie(name); err == nil {
			out.AddCookie(&http.Cookie{Name: name, Value: cookie.Value})
		}
	}
	if bearer := req.Header.Get("Authorization"); strings.HasPrefix(bearer, "Bearer ") {
		out.Header.Set("Authorization", bearer)
	}
	return out.Header
}

func (r *Router) serveWorkspacePreview(w http.ResponseWriter, req *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'self'; sandbox")
	id, rest, ok := strings.Cut(strings.TrimPrefix(req.URL.EscapedPath(), workspacePrefix), "/")
	if !ok || !validPreviewID(id) || !validPreviewPath(req.URL) {
		http.NotFound(w, req)
		return
	}
	if rest == "frame" && (req.Method == "GET" || req.Method == "HEAD") {
		// The empty renderer is public. It contains no application bytes,
		// identity or grant; a signed-in parent supplies its private port.
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' blob:; style-src 'unsafe-inline' blob:; img-src blob: data:; font-src blob: data:; media-src blob: data:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
		if req.Method != "HEAD" {
			_, _ = io.WriteString(w, "<!doctype html><meta charset=utf-8><script>"+frameJS+"</script>")
		}
		return
	}
	resource := strings.HasPrefix(rest, "content/")
	socket := strings.HasPrefix(rest, "socket/")
	if socket {
		if req.Method != http.MethodGet || !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") ||
			req.Header.Get("Origin") != normalizedBrowserOrigin(r.origin.Scheme, req.Host, r.port) {
			http.NotFound(w, req)
			return
		}
	} else if resource {
		if req.Header.Get(viewerProofHeader) != "1" ||
			(req.Header.Get("Sec-Fetch-Site") != "" && req.Header.Get("Sec-Fetch-Site") != "same-origin") {
			http.NotFound(w, req)
			return
		}
		switch req.Method {
		case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		default:
			http.Error(w, "method not supported", http.StatusMethodNotAllowed)
			return
		}
	} else if (rest != "" && rest != "state") || (req.Method != "GET" && req.Method != "HEAD") {
		http.NotFound(w, req)
		return
	}

	credentials := viewerCredentials(req)
	touch := rest == "" || rest == "state" && req.URL.Query().Get("touch") == "1" || resource && req.Header.Get("X-Pogo-Preview-Active") == "1"
	if !r.checkViewer(req.Context(), id, credentials, touch) {
		http.NotFound(w, req)
		return
	}
	r.mu.Lock()
	view := r.previews[id]
	now := time.Now()
	if view == nil || !r.controlAliveLocked(now) || !r.previewReadyLocked(id, view, now) {
		r.mu.Unlock()
		http.NotFound(w, req)
		return
	}
	current := r.routes[view.service]
	target := *current.upstream
	h.Set("X-Pogo-Preview-Generation", view.service+"/"+strconv.Itoa(current.record.Generation))
	if !resource && !socket {
		r.mu.Unlock()
		if rest == "state" {
			w.WriteHeader(http.StatusNoContent)
		} else {
			r.writePreviewViewer(w, req)
		}
		return
	}
	ctx, cancel := context.WithCancel(req.Context())
	active := &activeRequest{cancel}
	view.active[active] = struct{}{}
	r.mu.Unlock()
	defer func() {
		cancel()
		r.mu.Lock()
		delete(view.active, active)
		r.mu.Unlock()
	}()
	// Open responses (e.g. SSE) are revoked even if the viewer never requests a
	// second resource. A pure ACL recheck cannot keep an idle preview alive.
	go func() {
		tick := time.NewTicker(viewerRecheck)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !r.checkViewer(ctx, id, credentials, false) {
					cancel()
					return
				}
			}
		}
	}()
	if socket {
		r.proxyPreviewSocket(ctx, w, req, target, strings.TrimPrefix(rest, "socket/"))
	} else {
		r.proxyPreviewResource(ctx, w, req, target, strings.TrimPrefix(rest, "content/"))
	}
}

func (r *Router) writePreviewViewer(w http.ResponseWriter, req *http.Request) {
	nonce, err := randomHex(20)
	if err != nil {
		http.Error(w, "viewer unavailable", http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; connect-src 'self' "+strings.Replace(normalizedBrowserOrigin(r.origin.Scheme, req.Host, r.port), "http", "ws", 1)+"; frame-src 'self' blob:; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	if req.Method != "HEAD" {
		page := strings.NewReplacer("__NONCE__", nonce, "__VIEWER_JS__", viewerJS).Replace(viewerHTML)
		_, _ = io.WriteString(w, page)
	}
}

func (r *Router) proxyPreviewResource(ctx context.Context, w http.ResponseWriter, req *http.Request, target url.URL, rawPath string) {
	target.Path, _ = url.PathUnescape("/" + rawPath)
	target.RawPath = "/" + rawPath
	target.RawQuery = req.URL.RawQuery
	up, err := http.NewRequestWithContext(ctx, req.Method, target.String(), req.Body)
	if err != nil {
		http.Error(w, "invalid application request", http.StatusBadRequest)
		return
	}
	up.ContentLength = req.ContentLength
	for _, key := range []string{"Accept", "Content-Type", "Range", "Last-Event-ID"} {
		if v := req.Header.Get(key); v != "" {
			up.Header.Set(key, v)
		}
	}
	resp, err := r.appTransport.RoundTrip(up)
	if err != nil {
		http.Error(w, "application unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 {
		http.Error(w, "unsupported application response", http.StatusBadGateway)
		return
	}
	h := w.Header()
	for _, key := range []string{"Content-Type", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(key); v != "" {
			h.Set("X-Pogo-App-"+key, v)
		}
	}
	if location := resp.Header.Get("Location"); location != "" {
		path, err := previewRedirect(&target, location)
		if err != nil {
			http.Error(w, "invalid application redirect", http.StatusBadGateway)
			return
		}
		h.Set("X-Pogo-App-Location", path)
	}
	// The bridge consumes these bytes after authorization. Even a direct
	// navigation can never treat upstream HTML/JS as Pogo-origin content.
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", "attachment")
	h.Set("X-Pogo-App-Status", strconv.Itoa(resp.StatusCode))
	w.WriteHeader(http.StatusOK)
	if req.Method != http.MethodHead {
		_ = http.NewResponseController(w).Flush()
		_, _ = io.Copy(flushingWriter{w}, resp.Body)
	}
}

type flushingWriter struct{ http.ResponseWriter }

func (w flushingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil {
		err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, err
}

func previewRedirect(current *url.URL, value string) (string, error) {
	to, err := url.Parse(value)
	if err != nil || to.User != nil || to.Opaque != "" || !validPreviewPath(to) {
		return "", errors.New("invalid redirect")
	}
	resolved := current.ResolveReference(to)
	if resolved.Host != current.Host || resolved.Scheme != current.Scheme {
		return "", errors.New("external redirect")
	}
	return resolved.RequestURI(), nil
}
