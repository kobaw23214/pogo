package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const privateMarker = "synthetic-window-data-3e79f2"

func assertPrivateError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected a rejected model request")
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), privateMarker) || strings.Contains(fmt.Sprintf("%#v", e), privateMarker) {
			t.Fatalf("unredacted provider text in %T", e)
		}
	}
}

func TestPrivateComputerDoesNotFollowRedirects(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), privateMarker) {
			t.Error("redirect replayed private input")
		}
		fmt.Fprint(w, okStream)
	}))
	defer target.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target.URL)
				w.WriteHeader(status)
				fmt.Fprint(w, privateMarker)
			}))
			defer origin.Close()
			c := New(Options{BaseURL: origin.URL, Model: "test", MaxRetries: -1})
			before := reached.Load()
			ctx := WithStreamGuard(WithPrivateComputer(t.Context()), &StreamGuard{})
			if !IsPrivateComputer(ctx) || IsPrivateComputer(t.Context()) {
				t.Fatal("privacy scope escaped its context")
			}
			_, err := c.Stream(ctx, "", []Message{UserText(privateMarker)}, nil, nil)
			assertPrivateError(t, err)
			if reached.Load() != before {
				t.Fatal("redirect destination contacted")
			}
			out, err := c.Stream(t.Context(), "", []Message{UserText("ordinary")}, nil, nil)
			if err != nil || out.Message.Text() != "hello" || reached.Load() != before+1 {
				t.Fatal("ordinary redirect behavior changed")
			}
		})
	}
}

func TestPrivateComputerHTTPErrorAndRetryMetadata(t *testing.T) {
	for _, test := range []struct {
		name         string
		status       int
		prefix, wait string
		overflow     bool
		limit        LimitKind
	}{
		{"temporary", 429, "overload", "0", false, ""},
		{"context", 400, "maximum context length", "", true, ""},
		{"balance", 402, "insufficient balance", "", false, LimitBalance},
		{"long-wait", 503, "wait", "600", false, LimitWait},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.wait != "" {
					w.Header().Set("Retry-After", test.wait)
				}
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"error":{"message":"%s %s","type":"%s","code":"%s"}}`, test.prefix, privateMarker, privateMarker, privateMarker)
			}))
			defer srv.Close()
			var retries []RetryInfo
			c := New(Options{BaseURL: srv.URL, Model: "test", MaxRetries: 1, OnRetry: func(r RetryInfo) { retries = append(retries, r) }})
			_, err := c.Stream(WithPrivateComputer(t.Context()), "", nil, nil, nil)
			assertPrivateError(t, err)
			var api *APIError
			if !errors.As(err, &api) || api.Status != test.status || IsContextOverflow(err) != test.overflow {
				t.Fatal("lost HTTP error classification")
			}
			if kind, _, _ := LimitOf(err); kind != test.limit {
				t.Fatalf("unexpected limit %q", kind)
			}
			if test.name == "temporary" {
				if !IsExhaustedRateLimit(err) || len(retries) != 1 || retries[0].Status != 429 || retries[0].Kind != RetryStatus ||
					strings.Contains(retries[0].Reason, privateMarker) {
					t.Fatal("invalid or unredacted retry event")
				}
			}
			_, err = c.Stream(t.Context(), "", nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), privateMarker) {
				t.Fatal("ordinary API errors changed")
			}
		})
	}
}

func TestPrivateComputerFailedStream(t *testing.T) {
	for _, input := range []struct {
		name, body  string
		interrupted bool
	}{
		{"sse", `data: {"error":{"type":"%s","message":"%[1]s"}}`, false},
		{"partial", "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"%s\"}}]}\n\ndata: {\"error\":{\"message\":\"%[1]s\"}}", true},
		{"verdict", `data: {"choices":[{"finish_reason":"%s"}]}`, false},
	} {
		t.Run(input.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, fmt.Sprintf(input.body, privateMarker), "\n\n")
			}))
			defer srv.Close()
			c := New(Options{BaseURL: srv.URL, Model: "test", MaxRetries: -1})
			out, err := c.Stream(WithPrivateComputer(t.Context()), "", nil, nil, nil)
			assertPrivateError(t, err)
			var interrupted *StreamInterruptedError
			if errors.As(err, &interrupted) != input.interrupted || len(out.Message.Content) != 0 || !out.Timing.HeadersReceived {
				t.Fatal("lost failure classification or kept a partial response")
			}
		})
	}
}

func TestPrivateComputerRemovesDiscardedOutput(t *testing.T) {
	cases := []struct{ name, body string }{
		{"guard", "done\n\nUser: " + privateMarker},
		{"protocol", "<tool_call>" + privateMarker + "</tool_call>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", tc.body)
			}))
			defer srv.Close()
			c := New(Options{BaseURL: srv.URL, Model: "test", MaxRetries: -1})
			ctx := WithStreamGuard(WithPrivateComputer(context.Background()), &StreamGuard{RoleLines: true})
			out, err := c.Stream(ctx, "", nil, []ToolSchema{{Name: "computer"}}, nil)
			if err != nil || strings.Contains(out.Message.Text(), privateMarker) {
				t.Fatal("discarded response leaked")
			}
			if tc.name == "guard" && (out.Cut == nil || out.Cut.Dropped != "" || out.Message.Text() != "done") {
				t.Fatal("guard metadata was not sanitized")
			}
			if tc.name == "protocol" && out.ProtocolIssue == nil {
				t.Fatal("missing protocol issue")
			}
		})
	}
}
