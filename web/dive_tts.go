package web

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	json "github.com/go-json-experiment/json"
)

type speechPreset struct {
	Text  string  `json:"text"`
	Voice string  `json:"voice"`
	Style string  `json:"style"`
	Rate  float64 `json:"rate"`
}

func (p speechPreset) valid() bool {
	if strings.TrimSpace(p.Text) == "" || utf8.RuneCountInString(p.Text) > 128 || strings.Contains(p.Text, "<|") ||
		strings.IndexFunc(p.Text, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 || p.Rate < .75 || p.Rate > 1.35 {
		return false
	}
	switch p.Voice {
	case "serena", "vivian", "uncle_fu", "dylan", "eric":
	default:
		return false
	}
	switch p.Style {
	case "natural", "warm", "bright", "calm":
		return true
	}
	return false
}

// Neither the endpoint nor the worker credential is supplied by the browser.
// The MLX process is on this host, outside the Linux container.
func diveSpeechHost() (string, string, bool) {
	addr := os.Getenv("POGO_DIVE_TTS_ADDRESS")
	host, port, err := net.SplitHostPort(addr)
	n, e := strconv.Atoi(port)
	if err != nil || e != nil || n < 1 || n > 65535 || (host != "127.0.0.1" && host != "host.docker.internal") {
		return "", "", false
	}
	raw, err := os.ReadFile(os.Getenv("POGO_DIVE_TTS_KEY_FILE"))
	key := strings.TrimSpace(string(raw))
	if _, e := hex.DecodeString(key); err != nil || len(key) != 64 || e != nil {
		return "", "", false
	}
	return "http://" + addr + "/v1/pcm", key, true
}

var speechClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		DisableCompression:    true,
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 30 * time.Second,
	},
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

// Preview and playback are independent of device selection. Closing a fetch
// cancels the upstream request and releases the speech generator.
func (s *Server) diveSpeech(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.computerOwner(w, r); !ok {
		return
	}
	endpoint, key, enabled := diveSpeechHost()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		writeJSON(w, 200, map[string]bool{"enabled": enabled})
		return
	}
	if !enabled {
		writeErr(w, 503, errors.New("speech unavailable"))
		return
	}
	var p speechPreset
	if json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 2048), &p, json.RejectUnknownMembers(true)) != nil || !p.valid() {
		writeErr(w, 400, errors.New("invalid speech request"))
		return
	}
	raw, err := json.Marshal(p)
	if err != nil {
		writeErr(w, 400, errors.New("invalid speech request"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		writeErr(w, 503, errors.New("speech unavailable"))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := speechClient.Do(req)
	if err != nil {
		writeErr(w, 503, errors.New("speech unavailable"))
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/octet-stream" || res.Header.Get("X-Pogo-Sample-Rate") != "24000" {
		writeErr(w, 502, errors.New("speech rendering failed"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Pogo-Sample-Rate", "24000")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	flush := http.NewResponseController(w)
	buf := make([]byte, 16<<10)
	written := 0
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			written += n
			if written > 24000*2*45 {
				panic(http.ErrAbortHandler)
			}
			if _, e := w.Write(buf[:n]); e != nil || flush.Flush() != nil {
				return
			}
		}
		if err != nil {
			if written == 0 {
				writeErr(w, 502, errors.New("empty speech result"))
				return
			}
			if err != io.EOF || written%2 != 0 {
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
}
