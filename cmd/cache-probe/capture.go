package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
)

// Reading what the provider said.
//
// The request goes out through pogo's own client, so its bytes are the ones a
// conversation sends. The client keeps one cache figure from the reply,
// prompt_tokens_details.cached_tokens, which is where OpenAI and most
// compatible endpoints put it. Not all of them do: DeepSeek reports
// prompt_cache_hit_tokens and prompt_cache_miss_tokens, Moonshot has used a
// top-level cached_tokens. A line whose figure the client does not read would
// look like one that never caches, which is the very thing this probe exists
// to tell apart. So the probe reads the reply itself, beside the client: a
// recorder in the HTTP transport keeps a copy of the response body, and the
// usage object is decoded from that copy with every known name for a hit.

// usageReport is what one reply said about its prompt.
type usageReport struct {
	// Prompt is prompt_tokens: the whole request as the provider counted it.
	Prompt int64 `json:"prompt_tokens"`
	// Cached is the part served from cache, and Field the name it came under.
	// Field is empty when the reply carried no cache figure at all, and then
	// Cached says nothing: "zero" and "not reported" are different answers.
	Cached int64  `json:"cached_tokens"`
	Field  string `json:"cache_field,omitempty"`
	// Miss is prompt_cache_miss_tokens where a provider reports it.
	Miss int64 `json:"miss_tokens,omitempty"`
	// Model is the model the provider says answered.
	Model string `json:"answered_model,omitempty"`
}

// cacheFields are the names a hit is reported under, in the order they are
// believed. A reply that carries more than one is read by the first.
var cacheFields = []string{
	"prompt_tokens_details.cached_tokens",
	"prompt_cache_hit_tokens",
	"cached_tokens",
	"input_tokens_details.cached_tokens",
}

// parseReply reads the usage and the answering model out of a reply body,
// streamed (data: lines) or not. The last usage object wins: a stream sends
// it once, at the end.
func parseReply(body []byte) usageReport {
	var out usageReport
	visit := func(raw []byte) {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil {
			return
		}
		if m, ok := obj["model"].(string); ok && m != "" {
			out.Model = m
		}
		usage, ok := obj["usage"].(map[string]any)
		if !ok {
			return
		}
		next := usageReport{Model: out.Model}
		next.Prompt = number(usage, "prompt_tokens")
		if next.Prompt == 0 {
			next.Prompt = number(usage, "input_tokens")
		}
		next.Miss = number(usage, "prompt_cache_miss_tokens")
		for _, field := range cacheFields {
			if v, ok := lookup(usage, field); ok {
				next.Cached, next.Field = toInt(v), field
				break
			}
		}
		out = next
	}
	trimmed := bytes.TrimSpace(body)
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		visit(trimmed)
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		visit([]byte(data))
	}
	return out
}

// lookup follows a dotted path through nested objects. A JSON null is not a
// value: a provider that writes "cached_tokens": null reports nothing.
func lookup(obj map[string]any, path string) (any, bool) {
	var cur any = obj
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[key]; !ok || cur == nil {
			return nil, false
		}
	}
	return cur, true
}

func number(obj map[string]any, key string) int64 {
	v, ok := lookup(obj, key)
	if !ok {
		return 0
	}
	return toInt(v)
}

func toInt(v any) int64 {
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return 0
}

// recorder is an HTTP transport that keeps the last chat-completions exchange:
// the size of the request and a copy of the response body as the client read
// it. The probe sends one request at a time, so one slot is enough.
type recorder struct {
	next http.RoundTripper

	mu   sync.Mutex
	last *exchange
}

type exchange struct {
	requestBytes int64
	status       int
	body         bytes.Buffer
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.next.RoundTrip(req)
	if err != nil || !strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return resp, err
	}
	ex := &exchange{requestBytes: req.ContentLength, status: resp.StatusCode}
	resp.Body = &teeBody{ReadCloser: resp.Body, copy: &ex.body}
	r.mu.Lock()
	r.last = ex
	r.mu.Unlock()
	return resp, nil
}

// take returns the exchange recorded since the last call, or nil.
func (r *recorder) take() *exchange {
	r.mu.Lock()
	defer r.mu.Unlock()
	ex := r.last
	r.last = nil
	return ex
}

type teeBody struct {
	io.ReadCloser
	copy *bytes.Buffer
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.copy.Write(p[:n])
	return n, err
}
