package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The ~255 MB offline recognizer is a separately installed, versioned asset.
// Keep it out of the web bundle and the Go executable. No recording endpoint.
const diveSpeechPrefix = "/dive-asr/v2.0.4/"

func serveDiveSpeech(w http.ResponseWriter, r *http.Request, root string) {
	name, ok := strings.CutPrefix(r.URL.Path, diveSpeechPrefix)
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	var mime string
	switch name {
	case "sherpa-onnx-asr.js", "sherpa-onnx-wasm-main-vad-asr.js":
		mime = "text/javascript; charset=utf-8"
	case "sherpa-onnx-wasm-main-vad-asr.wasm":
		mime = "application/wasm"
	case "sherpa-onnx-wasm-main-vad-asr.data":
		mime = "application/octet-stream"
	case "NOTICE.txt":
		mime = "text/plain; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(root, "v2.0.4", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, name, info.ModTime(), f)
}
