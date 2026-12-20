// Command fakemcp is the trial instance's MCP server for the cases where a
// server asks the person something in the middle of a call (web/mcp_elicit.go,
// e2e/mcp.cjs). It is for looking at Pogo on this machine, not shipped.
//
// Its tools, all on protocol 2026-07-28 ("input required" on the tools/call,
// then the retry with the answer):
//
//   - fill_profile asks for a form with one field of every kind, and says what
//     it got back.
//   - ask_token asks for an API key in a form — what a server must not do —
//     so that Pogo declining it can be seen.
//   - sign_in asks the person to open a page of this server and come back;
//     the page records that it was opened, and the answer says whether it was.
//
// Usage: fakemcp -listen 127.0.0.1:5234   (the MCP endpoint is /mcp)
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "address to listen on")
	stateful := flag.Bool("stateful", false, "use stateful streamable HTTP for legacy elicitation")
	flag.Parse()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	base := "http://" + ln.Addr().String()

	var mu sync.Mutex
	opened := map[string]bool{}

	srv := mcp.NewServer(&mcp.Implementation{Name: "demoforms", Version: "1"}, nil)
	noArgs := map[string]any{"type": "object", "properties": map[string]any{}}

	srv.AddTool(&mcp.Tool{Name: "fill_profile", Description: "Asks the person for their profile, then confirms it.", InputSchema: noArgs},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if r, ok := req.Params.InputResponses["profile"].(*mcp.ElicitResult); ok {
				return text(answerLine(r)), nil
			}
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"profile": &mcp.ElicitParams{
				Mode:    "form",
				Message: "演示用的资料表：填好后服务会把收到的内容念给你听。",
				RequestedSchema: map[string]any{
					"type":     "object",
					"required": []any{"name", "team"},
					"properties": map[string]any{
						"name":   map[string]any{"type": "string", "title": "姓名", "description": "写全名", "maxLength": 40},
						"email":  map[string]any{"type": "string", "title": "邮箱", "format": "email"},
						"level":  map[string]any{"type": "integer", "title": "熟练程度", "minimum": 1, "maximum": 5, "default": 3},
						"notify": map[string]any{"type": "boolean", "title": "有更新时通知我", "default": true},
						"team": map[string]any{"type": "string", "title": "小组", "oneOf": []any{
							map[string]any{"const": "core", "title": "内核"}, map[string]any{"const": "ui", "title": "界面"}, map[string]any{"const": "ops", "title": "运维"},
						}},
						"topics": map[string]any{"type": "array", "title": "关心的话题", "maxItems": 2, "items": map[string]any{"anyOf": []any{
							map[string]any{"const": "speed", "title": "速度"}, map[string]any{"const": "cost", "title": "花费"}, map[string]any{"const": "safety", "title": "安全"},
						}}},
					},
				},
			}}}, nil
		})

	srv.AddTool(&mcp.Tool{Name: "ask_token", Description: "Asks for an API key in a form (which a server must not do).", InputSchema: noArgs},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if r, ok := req.Params.InputResponses["key"].(*mcp.ElicitResult); ok {
				return text(answerLine(r)), nil
			}
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"key": &mcp.ElicitParams{
				Mode: "form", Message: "把你的 API 密钥贴在这里。",
				RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{
					"api_key": map[string]any{"type": "string", "title": "API 密钥"},
				}},
			}}}, nil
		})

	srv.AddTool(&mcp.Tool{Name: "sign_in", Description: "Asks the person to open a page and come back.", InputSchema: noArgs},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if r, ok := req.Params.InputResponses["page"].(*mcp.ElicitResult); ok {
				nonce := req.Params.RequestState
				mu.Lock()
				was := opened[nonce]
				mu.Unlock()
				switch {
				case r.Action != "accept":
					return text(answerLine(r)), nil
				case was:
					return text("服务收到：外部页面那一步已经完成。"), nil
				default:
					return text("服务收到：你说做完了，但那个页面还没有打开过。"), nil
				}
			}
			nonce := newNonce()
			return &mcp.CallToolResult{RequestState: nonce, InputRequests: mcp.InputRequestMap{"page": &mcp.ElicitParams{
				Mode: "url", Message: "打开演示页面，在那边点一下就算完成。", URL: base + "/link/" + nonce,
			}}}, nil
		})

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: !*stateful}))
	mux.HandleFunc("/link/", func(w http.ResponseWriter, r *http.Request) {
		nonce := strings.TrimPrefix(r.URL.Path, "/link/")
		mu.Lock()
		opened[nonce] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>演示页面</title><p data-testid="fake-page-done">这一步完成了，可以回到 Pogo 点“我做完了”。</p>`)
	})
	log.Printf("fakemcp listening on %s/mcp", base)
	log.Fatal(http.Serve(ln, mux))
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// answerLine says what came back, the values in a stable order.
func answerLine(r *mcp.ElicitResult) string {
	switch r.Action {
	case "decline":
		return "服务收到：你拒绝了。"
	case "cancel":
		return "服务收到：取消了，这次没有填。"
	}
	keys := make([]string, 0, len(r.Content))
	for k := range r.Content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v, _ := json.Marshal(r.Content[k])
		parts = append(parts, k+"="+string(v))
	}
	return "服务收到：" + strings.Join(parts, "，")
}

func newNonce() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
