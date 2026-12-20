package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// echoProvider is the model of a dry run: an OpenAI-compatible endpoint that
// answers every request with the whole text of its last user message. It is
// not a model. It exists so a dry run can show exactly what a model would
// have been sent (the room chat block, then the speaker tag, then the
// member's words) without spending tokens, and so the plumbing checks run
// in CI. Behaviour checks are skipped in a dry run: an echo has no behaviour.
type echoProvider struct {
	srv *http.Server
	ln  net.Listener

	mu    sync.Mutex
	tools map[string]bool // every tool name a request offered the model
}

const (
	echoKeyEnv = "ROOM_EVAL_ECHO_KEY"
	echoModel  = "echo-model"
	echoPrefix = "（dry-run）"
)

func startEchoProvider() (*echoProvider, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &echoProvider{ln: ln, tools: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", p.handle)
	p.srv = &http.Server{Handler: mux}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

func (p *echoProvider) baseURL() string { return "http://" + p.ln.Addr().String() + "/v1" }
func (p *echoProvider) close()          { _ = p.srv.Close() }

func (p *echoProvider) providersJSON() []byte {
	raw, _ := json.MarshalIndent(map[string]any{
		"providers": map[string]any{"echo": map[string]any{"base_url": p.baseURL(), "key_env": echoKeyEnv}},
		"models":    []map[string]any{{"id": echoModel, "provider": "echo", "context_window": 128000, "max_tokens": 4096}},
	}, "", "  ")
	return raw
}

type echoRequest struct {
	Stream   bool `json:"stream"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

// offered lists the tools the Agent's requests carried, sorted.
func (p *echoProvider) offered() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	names := make([]string, 0, len(p.tools))
	for name := range p.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// contentText flattens a chat message's content: a plain string, or the text
// parts of a multi-part message in order.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var texts []string
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// echoReply is the last user message of a request, whole.
func echoReply(req echoRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return echoPrefix + contentText(req.Messages[i].Content)
		}
	}
	return echoPrefix
}

func (p *echoProvider) handle(w http.ResponseWriter, r *http.Request) {
	var req echoRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	for _, tool := range req.Tools {
		p.tools[tool.Function.Name] = true
	}
	p.mu.Unlock()
	text := echoReply(req)
	promptTokens := r.ContentLength/4 + 1
	usage := map[string]any{"prompt_tokens": promptTokens, "completion_tokens": 20, "total_tokens": promptTokens + 20}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "echo", "object": "chat.completion", "model": echoModel,
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}},
			"usage":   usage,
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	frame := func(v any) {
		raw, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
	}
	frame(map[string]any{"id": "echo", "object": "chat.completion.chunk", "choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}}})
	frame(map[string]any{"id": "echo", "object": "chat.completion.chunk", "choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
	frame(map[string]any{"id": "echo", "object": "chat.completion.chunk", "choices": []map[string]any{}, "usage": usage})
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}
