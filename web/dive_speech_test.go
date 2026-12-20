package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDiveSpeechAssets(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "v2.0.4")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const model = "sherpa-onnx-wasm-main-vad-asr.data"
	for _, name := range []string{model, "unexpected.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("model-bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", diveSpeechPrefix + model, 206},
		{"HEAD", diveSpeechPrefix + model, 200},
		{"POST", diveSpeechPrefix + model, 404},
		{"GET", diveSpeechPrefix + "unexpected.js", 404},
		{"GET", diveSpeechPrefix + "../v2.0.4/" + model, 404},
		{"GET", diveSpeechPrefix + "NOTICE.txt", 404},
		{"GET", "/dive-asr/old/" + model, 404},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.method == "GET" {
			req.Header.Set("Range", "bytes=0-4")
		}
		w := httptest.NewRecorder()
		serveDiveSpeech(w, req, root)
		if w.Code != tc.status {
			t.Fatalf("%s %s: got %d", tc.method, tc.path, w.Code)
		}
		if tc.status == 206 && (w.Body.String() != "model" || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Cache-Control") == "") {
			t.Fatal("model range or headers")
		}
	}
}
