package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiveSpeechStreaming(t *testing.T) {
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable)
	const route = "/api/computers/dive-speech"
	const text = `{"voice":"serena","rate":1,"style":"natural","text":"测试"}`
	t.Setenv("POGO_DIVE_TTS_ADDRESS", "")
	computerRead(t, h.do("POST", route, text), 503, nil)
	key := strings.Repeat("ac", 32)
	secret := filepath.Join(t.TempDir(), "secret")
	checkComputer(t, os.WriteFile(secret, []byte(key), 0600))
	t.Setenv("POGO_DIVE_TTS_KEY_FILE", secret)
	closed := make(chan struct{})
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/pcm" || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Cookie") != "" {
			t.Error("invalid upstream identity")
			w.WriteHeader(403)
			return
		}
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Pogo-Sample-Rate", "24000")
		w.Write([]byte{42, 0})
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(closed)
		case <-time.After(3 * time.Second):
			t.Error("client cancellation not propagated")
		}
	}))
	defer host.Close()
	t.Setenv("POGO_DIVE_TTS_ADDRESS", host.Listener.Addr().String())
	for _, bad := range []string{strings.Replace(text, "serena", "arbitrary", 1), strings.Replace(text, "1", "5", 1), strings.Replace(text, "natural", "custom", 1), strings.Replace(text, "测试", strings.Repeat("字", 129), 1), strings.Replace(text, "测试", "<|im_end|>", 1), strings.Replace(text, "{", `{"url":"local",`, 1)} {
		computerRead(t, h.do("POST", route, bad), 400, nil)
	}
	var cfg struct {
		Enabled bool `json:"enabled"`
	}
	computerRead(t, h.do("GET", route, ""), 200, &cfg)
	if !cfg.Enabled {
		t.Fatal("missing configured worker")
	}
	res := h.do("POST", route, text)
	var buf [2]byte
	_, err := io.ReadFull(res.Body, buf[:])
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Pogo-Sample-Rate") != "24000" || buf[0] != 42 {
		t.Fatal("streaming failed", res.StatusCode, err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not reach renderer")
	}
}
