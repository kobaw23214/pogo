package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Compression and caching for the built front end.
//
// The files are compressed when the front end is built, not when they are
// requested: `vite build` writes file.br and file.gz next to every text file
// (see precompress in web/ui/vite.config.ts) and all three are embedded. The
// alternative, compressing on the way out and caching the result, loses on
// each count that matters here:
//
//   - Brotli is not in the Go standard library. Compressing at run time means
//     a new dependency for it, or gzip only. The build already runs on Node,
//     whose zlib has both.
//   - The files never change after the build, so the best setting (brotli 11,
//     gzip 9) costs nothing per request. At run time that setting is seconds of
//     CPU per megabyte, so a server compressing on demand settles for a faster,
//     larger one — and still pays it on the first request after every start.
//   - Nothing sits between the handler and the connection. A compressing
//     middleware wraps the ResponseWriter of every route, and the event
//     streams depend on each write reaching the client at once.
//
// The price is a larger binary: the compressed copies add roughly a third of
// the size of the files they shadow.
//
// A build without the siblings (an older dist, a hand-rolled one) still works;
// its files go out as they are.

// uiEncodings are the precompressed siblings a file may have, best first.
var uiEncodings = []struct{ coding, ext string }{
	{"br", ".br"},
	{"gzip", ".gz"},
}

// uiContentTypes lists the files that are served compressed, with the type to
// declare for them. A compressed response cannot leave its type to
// http.ServeContent: for an extension the platform's MIME table does not know
// it sniffs the body, and the body is brotli. Keep in step with precompress in
// web/ui/vite.config.ts.
var uiContentTypes = map[string]string{
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".html": "text/html; charset=utf-8",
	".svg":  "image/svg+xml",
	".json": "application/json",
	".map":  "application/json",
	".txt":  "text/plain; charset=utf-8",
	".wasm": "application/wasm",
}

// staticFiles serves a file tree that does not change while the process runs.
type staticFiles struct {
	root fs.FS
	// etags caches the validator of every file served so far, by the name of
	// the file actually sent (a compressed sibling has its own).
	etags sync.Map
}

func newStaticFiles(root fs.FS) *staticFiles { return &staticFiles{root: root} }

// has reports whether name is a file of the tree.
func (u *staticFiles) has(name string) bool {
	st, err := fs.Stat(u.root, name)
	return err == nil && !st.IsDir()
}

// isDir reports whether name is a directory of the tree.
func (u *staticFiles) isDir(name string) bool {
	st, err := fs.Stat(u.root, name)
	return err == nil && st.IsDir()
}

// serve answers a request for one file of the tree. The caller has already
// decided which file; name must exist.
func (u *staticFiles) serve(w http.ResponseWriter, r *http.Request, name string) {
	h := w.Header()
	// Hashed asset names make them safe to cache hard; index.html must not be,
	// or a redeploy would go unnoticed. "no-cache" still lets the browser keep
	// a copy — it has to ask first, and the ETag below turns the answer into a
	// 304 when nothing changed.
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}

	served := name
	if contentType, ok := uiContentTypes[path.Ext(name)]; ok {
		var offered []string
		for _, e := range uiEncodings {
			if u.has(name + e.ext) {
				offered = append(offered, e.coding)
			}
		}
		if len(offered) > 0 {
			// The answer depends on the request header whether or not this
			// particular response is compressed.
			h.Add("Vary", "Accept-Encoding")
			// A byte range is asked of the file as the client knows it; nothing
			// that loads these files sends one, so it gets the plain file
			// rather than a slice of a compressed stream.
			if r.Header.Get("Range") == "" {
				if coding := preferredEncoding(r.Header.Get("Accept-Encoding"), offered); coding != "" {
					for _, e := range uiEncodings {
						if e.coding == coding {
							served = name + e.ext
						}
					}
					h.Set("Content-Encoding", coding)
					h.Set("Content-Type", contentType)
				}
			}
		}
	}

	f, err := u.root.Open(served)
	if err != nil {
		http.Error(w, "ui not available", http.StatusNotFound)
		return
	}
	defer f.Close()
	// Files from an embed.FS are seekable, which is what lets ServeContent
	// handle range requests, conditional requests and Content-Length for us.
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "ui not available", http.StatusInternalServerError)
		return
	}
	if tag := u.etag(served, rs); tag != "" {
		h.Set("ETag", tag)
	}
	if served != name {
		if st, err := f.Stat(); err == nil {
			w = &sizedResponse{ResponseWriter: w, size: st.Size()}
		}
	}
	// The original name, not the sibling's: it is what the content type of an
	// uncompressed response is derived from.
	http.ServeContent(w, r, name, time.Time{}, rs)
}

// sizedResponse puts back the Content-Length that http.ServeContent leaves out
// whenever a Content-Encoding is set. ServeContent does that for handlers
// that compress on the fly underneath it, where the length it knows is the
// wrong one; here the bytes it sends are the compressed file, so the length
// is right — and without it every compressed response goes out chunked, with
// no size for the browser to show progress against. Only a full 200 gets it:
// a 304 or a failed precondition has no body.
type sizedResponse struct {
	http.ResponseWriter
	size int64
}

func (w *sizedResponse) WriteHeader(status int) {
	if status == http.StatusOK {
		w.Header().Set("Content-Length", strconv.FormatInt(w.size, 10))
	}
	w.ResponseWriter.WriteHeader(status)
}

// etag is a strong validator: a hash of the bytes that will be sent, so the
// plain file and each compressed sibling carry different ones, as they must.
func (u *staticFiles) etag(served string, rs io.ReadSeeker) string {
	if tag, ok := u.etags.Load(served); ok {
		return tag.(string)
	}
	sum := sha256.New()
	_, err := io.Copy(sum, rs)
	if _, seekErr := rs.Seek(0, io.SeekStart); err != nil || seekErr != nil {
		return ""
	}
	tag := `"` + hex.EncodeToString(sum.Sum(nil)[:12]) + `"`
	u.etags.Store(served, tag)
	return tag
}

// preferredEncoding picks the content coding to answer with: of those on
// offer, the one the Accept-Encoding header rates highest, the earlier offer
// winning a tie. It returns "" when the client accepts none of them, which
// includes the header being absent — a client that says nothing gets the file
// as it is.
func preferredEncoding(header string, offered []string) string {
	if strings.TrimSpace(header) == "" {
		return ""
	}
	named := map[string]float64{}
	wildcard := -1.0
	for _, part := range strings.Split(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding == "" {
			continue
		}
		q := 1.0
		for _, param := range strings.Split(params, ";") {
			key, value, found := strings.Cut(param, "=")
			if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || parsed < 0 || parsed > 1 {
				parsed = 0 // unreadable weight: do not guess that it means yes
			}
			q = parsed
		}
		switch coding {
		case "*":
			wildcard = q
		case "x-gzip":
			named["gzip"] = q
		default:
			named[coding] = q
		}
	}
	best, bestQ := "", 0.0
	for _, coding := range offered {
		q, ok := named[coding]
		if !ok {
			q = wildcard
		}
		if q > bestQ {
			best, bestQ = coding, q
		}
	}
	return best
}
