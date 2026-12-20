package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// aliyunRefusal is what the provider answered for glm-5.3 when the request
// switched thinking off (r56, 2026-11-14), word for word.
const aliyunRefusal = `{"error":{"code":"invalid_parameter_error","message":"The value of the enable_thinking parameter is restricted to True.","type":"invalid_request_error"}}`

// refusingThinkingOff answers like that provider: a request that switches
// thinking off is refused, anything else is answered. It keeps every body.
func refusingThinkingOff(t *testing.T) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if thinking, ok := body["thinking"].(map[string]any); ok && thinking["type"] == "disabled" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, aliyunRefusal)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any { mu.Lock(); defer mu.Unlock(); return append([]map[string]any(nil), bodies...) }
}

// A field the caller added as an optimization (Optional) and the provider
// refuses as a parameter error is dropped and the same request sent again at
// once: no retry is spent and none is reported, even with retries off. The
// refusal is remembered for that address and model, so the next request,
// from any client, goes without it.
func TestARefusedOptionalFieldIsDroppedAndRemembered(t *testing.T) {
	srv, bodies := refusingThinkingOff(t)
	var retries []RetryInfo
	opts := Options{BaseURL: srv.URL, APIKey: "k", Model: "glm-5.3", MaxRetries: 0,
		ExtraBody: map[string]any{"thinking": map[string]any{"type": "disabled"}}, Optional: []string{"thinking"},
		OnRetry: func(r RetryInfo) { retries = append(retries, r) }}
	resp, err := New(opts).Stream(context.Background(), "sys", []Message{UserText("hi")}, nil, nil)
	if err != nil || resp.Message.Text() != "hello" {
		t.Fatalf("Stream = %q, %v; want the answer after dropping the refused field", resp.Message.Text(), err)
	}
	got := bodies()
	if len(got) != 2 || got[0]["thinking"] == nil || got[1]["thinking"] != nil {
		t.Fatalf("requests = %v; want one with thinking and the same one without", got)
	}
	if len(retries) != 0 {
		t.Errorf("the resend was reported as a retry: %+v", retries)
	}
	if !FieldRefused(srv.URL+"/", "glm-5.3", "thinking") || FieldRefused(srv.URL, "other-model", "thinking") {
		t.Error("the refusal is not remembered for this address and model alone")
	}
	if _, err := New(opts).Stream(context.Background(), "sys", []Message{UserText("hi")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := bodies(); len(got) != 3 || got[2]["thinking"] != nil {
		t.Errorf("a later request still sent the refused field: %v", got[2:])
	}
}

// A field the configuration asked for is not the client's to drop: the
// provider's refusal is the answer, as before.
func TestARefusedConfiguredFieldIsNotDropped(t *testing.T) {
	srv, bodies := refusingThinkingOff(t)
	_, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "glm-5.3", MaxRetries: 0,
		ExtraBody: map[string]any{"thinking": map[string]any{"type": "disabled"}}}).Stream(context.Background(), "sys", []Message{UserText("hi")}, nil, nil)
	var apiErr *APIError
	if !asAPIError(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
		t.Fatalf("err = %v; want the provider's 400", err)
	}
	if n := len(bodies()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
	if FieldRefused(srv.URL, "glm-5.3", "thinking") {
		t.Error("a configured field was recorded as refused")
	}
}

// A parameter error about something else is not taken for a refusal of the
// optional field.
func TestAnotherParameterErrorKeepsTheOptionalField(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":"invalid_parameter_error","message":"max_tokens is too large","type":"invalid_request_error"}}`)
	}))
	t.Cleanup(srv.Close)
	_, err := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "glm-5.3", MaxRetries: 0,
		ExtraBody: map[string]any{"thinking": map[string]any{"type": "disabled"}}, Optional: []string{"thinking"}}).Stream(context.Background(), "sys", []Message{UserText("hi")}, nil, nil)
	if err == nil || n != 1 || FieldRefused(srv.URL, "glm-5.3", "thinking") {
		t.Errorf("err = %v, requests = %d, refused = %v", err, n, FieldRefused(srv.URL, "glm-5.3", "thinking"))
	}
}

func asAPIError(err error, target **APIError) bool {
	for err != nil {
		if e, ok := err.(*APIError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// The first refusal for an address and a model is written to the server's
// log, once: the model, the address's host and the field, and nothing else.
// The resend itself is not reported anywhere else, so this line is how an
// operator can tell that it happened.
func TestTheFirstRefusalIsLoggedOnce(t *testing.T) {
	var lines []string
	prev := logRefusal
	logRefusal = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { logRefusal = prev })
	srv, bodies := refusingThinkingOff(t)
	opts := Options{BaseURL: srv.URL + "/compatible-mode/v1", APIKey: "secret-key", Model: "glm-5.3", MaxRetries: 0,
		ExtraBody: map[string]any{"thinking": map[string]any{"type": "disabled"}}, Optional: []string{"thinking"}}
	for i := 0; i < 2; i++ {
		if _, err := New(opts).Stream(context.Background(), "sys", []Message{UserText("hi")}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(bodies()); n != 3 {
		t.Fatalf("requests = %d, want the refused one, its resend, and one without the field", n)
	}
	if len(lines) != 1 {
		t.Fatalf("log lines = %q, want exactly one", lines)
	}
	for _, want := range []string{"glm-5.3", "127.0.0.1", `"thinking"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the log line lacks %q: %s", want, lines[0])
		}
	}
	for _, never := range []string{"secret-key", "compatible-mode", "http", "enable_thinking parameter"} {
		if strings.Contains(lines[0], never) {
			t.Errorf("the log line carries %q: %s", never, lines[0])
		}
	}
}
