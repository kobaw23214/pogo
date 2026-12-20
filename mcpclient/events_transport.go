package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// TransportCause names what went wrong on the network in a few words, without
// the URL or addresses that the error itself carries. "" means unknown.
func TransportCause(err error) string {
	var dns *net.DNSError
	var certificate *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var record tls.RecordHeaderError
	var timeout interface{ Timeout() bool }
	switch {
	case err == nil:
		return ""
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset by peer"
	case errors.Is(err, syscall.EPIPE):
		return "broken pipe"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "host unreachable"
	case errors.As(err, &dns):
		return "name lookup failed"
	case errors.As(err, &certificate), errors.As(err, &authority), errors.As(err, &hostname):
		return "certificate not trusted"
	case errors.As(err, &record):
		return "TLS handshake failed"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "connection closed by the other side"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return ""
}

func (c *EventsClient) httpExchange(ctx context.Context, req eventRequest, headers http.Header, consume func(eventMessage) (bool, error)) error {
	body, err := json.Marshal(req)
	if err != nil {
		return invalidEvent("invalid request arguments")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid MCP Events endpoint")
	}
	for k, v := range headers {
		request.Header[k] = slices.Clone(v)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", eventCoreVersion)
	request.Header.Set("Mcp-Method", req.Method)
	resp, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cause := TransportCause(err); cause != "" {
			return fmt.Errorf("MCP Events HTTP request failed: %s", cause)
		}
		return errors.New("MCP Events HTTP request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		wireErr := &EventHTTPError{StatusCode: resp.StatusCode, RetryAfter: retryAfterDelay(resp.Header.Get("Retry-After"))}
		if resp.StatusCode != http.StatusBadRequest {
			// Status is authoritative. Do not wait for a proxy's error page,
			// or refresh a descriptor from an RPC-shaped 5xx response.
			return wireErr
		}
		if b, err := io.ReadAll(io.LimitReader(resp.Body, eventFrameLimit+1)); err == nil && len(b) <= eventFrameLimit {
			if m, err := readEventMessage(b); err == nil && m.responseTo(req.ID) {
				wireErr.RPC = m.Error
			}
		}
		return wireErr
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch media {
	case "application/json":
		raw, err := io.ReadAll(io.LimitReader(resp.Body, eventFrameLimit+1))
		if err != nil {
			return err
		}
		m, err := readEventMessage(raw)
		if err != nil {
			if isEventHTML(raw) {
				return ErrEventContentType
			}
			return err
		}
		if m.Method != "" {
			if !knownEventNotification(m.Method) {
				return io.ErrUnexpectedEOF
			}
			return invalidEvent("expected a result in JSON response")
		}
		done, err := consume(m)
		if err != nil {
			return err
		}
		if !done {
			return io.ErrUnexpectedEOF
		}
		return nil
	case "text/event-stream":
		return readEventSSE(resp.Body, consume)
	default:
		return ErrEventContentType
	}
}

func retryAfterDelay(s string) time.Duration {
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseUint(s, 10, 31); err == nil {
		return time.Duration(n) * time.Second
	}
	when, err := http.ParseTime(s)
	if err == nil {
		return max(0, time.Until(when))
	}
	return 0
}

// WHATWG event streams accept CR, LF, and CRLF line terminators. An unfinished
// data block at EOF is never delivered, even when it happens to contain JSON.
func splitSSELine(b []byte, eof bool) (int, []byte, error) {
	i := bytes.IndexAny(b, "\r\n")
	if i < 0 {
		if eof && len(b) > 0 {
			return len(b), b, nil
		}
		return 0, nil, nil
	}
	end := i + 1
	if b[i] == '\r' {
		if end == len(b) && !eof {
			return 0, nil, nil
		}
		if end < len(b) && b[end] == '\n' {
			end++
		}
	}
	return end, b[:i], nil
}

// Gateways may preserve an upstream JSON/SSE Content-Type on a login page.
func isEventHTML(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '<' && http.DetectContentType(b) == "text/html; charset=utf-8"
}

func readEventSSE(r io.Reader, consume func(eventMessage) (bool, error)) error {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), eventFrameLimit+1)
	scan.Split(splitSSELine)
	var data []byte
	firstLine, firstContent := true, true
	for scan.Scan() {
		line := scan.Bytes()
		if firstLine {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			firstLine = false
		}
		if firstContent && len(bytes.TrimSpace(line)) != 0 {
			if isEventHTML(line) {
				return ErrEventContentType
			}
			firstContent = false
		}
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			m, err := readEventMessage(data)
			if err != nil {
				return err
			}
			done, err := consume(m)
			if err != nil || done {
				return err
			}
			data = data[:0]
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		if len(data)+len(value)+1 > eventFrameLimit {
			return invalidEvent("SSE message too large")
		}
		data = append(data, value...)
		data = append(data, '\n')
	}
	if err := scan.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return invalidEvent("SSE line too large")
		}
		return err
	}
	return io.ErrUnexpectedEOF
}

type eventMailbox struct {
	frames   chan eventMessage
	overflow chan struct{}
	failed   bool
}

type eventsStdio struct {
	input    io.WriteCloser
	output   io.ReadCloser
	writeMu  sync.Mutex
	mu       sync.Mutex
	pending  map[string]*eventMailbox
	err      error
	done     chan struct{}
	reaped   chan struct{}
	kill     func() error
	shutdown sync.Once
	timeout  time.Duration
}

func startEventsStdio(ctx context.Context, cfg *ServerConfig) (*eventsStdio, error) {
	cmd := buildCommand(cfg, os.Getenv)
	// No provider output or secrets are copied into general product logs.
	cmd.Stderr = io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, errors.New("could not start MCP Events source")
	}
	s := &eventsStdio{input: in, output: out, pending: map[string]*eventMailbox{}, done: make(chan struct{}), reaped: make(chan struct{}), kill: cmd.Process.Kill, timeout: cfg.StartupTimeout()}
	go func() {
		err := s.read(out)
		s.stop(err)
		out.Close()
		_ = cmd.Wait()
		close(s.reaped)
	}()
	go func() {
		select {
		case <-ctx.Done():
			s.stop(ctx.Err())
		case <-s.done:
		}
	}()
	return s, nil
}

func (s *eventsStdio) stop(err error) {
	s.shutdown.Do(func() {
		s.mu.Lock()
		s.err = err
		close(s.done)
		s.mu.Unlock()
		_ = s.kill()
		_ = s.input.Close()
		_ = s.output.Close()
	})
}

func (s *eventsStdio) close() {
	s.stop(context.Canceled)
	<-s.reaped
}

func (s *eventsStdio) read(r io.Reader) error {
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), eventFrameLimit+1)
	for scan.Scan() {
		m, err := readEventMessage(scan.Bytes())
		if err != nil {
			return err
		}
		id := eventStringID(m.ID)
		if m.Method != "" {
			// Ignore extension notifications before applying Events' params shape
			// or using the per-request mailbox. They never reset a heartbeat.
			if !knownEventNotification(m.Method) {
				continue
			}
			var p struct {
				Meta map[string]json.RawMessage `json:"_meta"`
			}
			if json.Unmarshal(m.Params, &p) != nil {
				return invalidEvent("invalid stdio notification params")
			}
			id = eventStringID(p.Meta[eventSubscriptionKey])
		}
		s.mu.Lock()
		if m.Error != nil && bytes.Equal(m.ID, []byte("null")) {
			switch len(s.pending) {
			case 1:
				for key := range s.pending {
					id = key
				}
			case 0:
				// Late, orphaned error.
			default:
				// Do not assign one request's authorization or argument error
				// to another. Reopen from each caller's durable checkpoint.
				s.mu.Unlock()
				return errors.New("unattributed MCP Events stdio request error")
			}
		}
		mb := s.pending[id]
		if mb != nil && !mb.failed {
			select {
			case mb.frames <- m:
			default:
				// A slow consumer reopens from its durable checkpoint. Avoid
				// blocking other subscriptions behind this one's full inbox.
				mb.failed = true
				close(mb.overflow)
			}
		}
		s.mu.Unlock()
	}
	if err := scan.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return invalidEvent("stdio frame too large")
		}
		return err
	}
	return io.EOF
}

func (s *eventsStdio) write(ctx context.Context, r eventRequest) error {
	b, err := json.Marshal(r)
	if err != nil {
		return invalidEvent("invalid request")
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if f, ok := s.input.(*os.File); ok {
		due := time.Now().Add(s.timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(due) {
			due = d
		}
		_ = f.SetWriteDeadline(due)
	}
	_, err = s.input.Write(b)
	if err != nil {
		s.stop(err)
	}
	return err
}

func (s *eventsStdio) exchange(ctx context.Context, req eventRequest, consume func(eventMessage) (bool, error)) error {
	mb := &eventMailbox{frames: make(chan eventMessage, 8), overflow: make(chan struct{})}
	s.mu.Lock()
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return err
	}
	s.pending[req.ID] = mb
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, req.ID); s.mu.Unlock() }()
	if err := s.write(ctx, req); err != nil {
		return err
	}
	finished := false
	defer func() {
		if finished || req.Method != "events/stream" {
			return
		}
		cancelCtx, cancel := context.WithTimeout(context.Background(), min(s.timeout, time.Second))
		defer cancel()
		_ = s.write(cancelCtx, eventRequest{JSONRPC: "2.0", Method: "notifications/cancelled", Params: map[string]any{"requestId": req.ID}})
	}()
	// Drain the accepted prefix even on overflow or EOF, so a burst longer
	// than the mailbox still makes durable forward progress across retries.
	for {
		var m eventMessage
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m = <-mb.frames:
		default:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case m = <-mb.frames:
			case <-mb.overflow:
				select {
				case m = <-mb.frames:
				default:
					return errors.New("MCP Events stdio consumer is backpressured")
				}
			case <-s.done:
				select {
				case m = <-mb.frames:
				default:
					return s.err
				}
			}
		}
		finished = m.Method == ""
		done, err := consume(m)
		if done || err != nil {
			return err
		}
	}
}
