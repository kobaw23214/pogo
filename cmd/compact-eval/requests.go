package main

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// requestLog sits in front of every call the evaluation makes to the
// provider. It counts them, refuses the ones past -budget so a run cannot go
// beyond the number of calls it was allowed, and keeps the name of the model
// that answered each one, read off the response: a provider line can answer
// with a model other than the one asked for, and a report has to say who
// answered.
type requestLog struct {
	mu     sync.Mutex
	budget int
	sent   int
	served []string
}

// servedModelField is the "model" field of a response, in a JSON body or in
// the first chunk of a stream.
var servedModelField = regexp.MustCompile(`"model"\s*:\s*"([^"]+)"`)

// install puts the log in front of http.DefaultTransport, which the model
// client uses, and returns what puts it back.
func (l *requestLog) install() (restore func()) {
	base := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		l.mu.Lock()
		if l.budget > 0 && l.sent >= l.budget {
			l.mu.Unlock()
			// Answered here, as a request the provider refused: a transport
			// error would be retried, a 400 is not.
			body := fmt.Sprintf(`{"error":{"message":"compact-eval: the budget of %d requests is spent; nothing was sent"}}`, l.budget)
			return &http.Response{StatusCode: http.StatusBadRequest, Status: "400 Bad Request", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
				Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}, nil
		}
		l.sent++
		call := len(l.served)
		l.served = append(l.served, "")
		l.mu.Unlock()
		resp, err := base.RoundTrip(req)
		if err == nil && resp.Body != nil {
			resp.Body = &modelSniffer{ReadCloser: resp.Body, log: l, call: call}
		}
		return resp, err
	})
	return func() { http.DefaultTransport = base }
}

// spent reports whether no further request will be let through.
func (l *requestLog) spent() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.budget > 0 && l.sent >= l.budget
}

// since returns the names of the models that answered the calls made after
// the first `from`, in order; "" for a call whose response named none (an
// error, a refused request).
func (l *requestLog) since(from int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if from >= len(l.served) {
		return nil
	}
	return append([]string(nil), l.served[from:]...)
}

// count is how many requests were sent.
func (l *requestLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.served)
}

// tally counts the calls by the model that answered them.
func (l *requestLog) tally() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]int{}
	for _, name := range l.served {
		if name == "" {
			name = "(none)"
		}
		out[name]++
	}
	return out
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// modelSniffer reads the model's name from the start of a response body as
// the client reads it.
type modelSniffer struct {
	io.ReadCloser
	log  *requestLog
	call int
	head []byte
	done bool
}

func (m *modelSniffer) Read(p []byte) (int, error) {
	n, err := m.ReadCloser.Read(p)
	if !m.done && n > 0 {
		m.head = append(m.head, p[:n]...)
		if match := servedModelField.FindSubmatch(m.head); match != nil {
			m.log.mu.Lock()
			m.log.served[m.call] = string(match[1])
			m.log.mu.Unlock()
			m.done, m.head = true, nil
		} else if len(m.head) > 16<<10 {
			m.done, m.head = true, nil
		}
	}
	return n, err
}
