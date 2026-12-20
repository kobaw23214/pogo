package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"time"
)

// OpenAIClient speaks the OpenAI chat-completions protocol, which every provider
// worth targeting now implements. It is hand-written on net/http instead of
// wrapping an SDK: the two fields that matter most here, `reasoning_content` and
// `prompt_tokens_details.cached_tokens`, are outside the official schema, and
// fighting a generated client for them costs more than the 200 lines below.
type OpenAIClient struct {
	http          *http.Client
	baseURL       string
	apiKey        string
	model         string
	maxTokens     int64
	headers       map[string]string
	extraBody     map[string]any
	optional      []string
	maxRetries    int
	onRetry       func(RetryInfo)
	compatibility Compatibility
	// streamIdle is the watchdog on a response that has started; zero is off.
	streamIdle time.Duration
	// headerWait is the watchdog on a response that has not; zero is off.
	headerWait time.Duration
	// onAlive hears that a response body is delivering bytes; see Options.
	onAlive func()
}

// ErrIncompleteStream means no trustworthy protocol completion was received.
// Deltas may already have been shown, but no message or tool call is committed.
var ErrIncompleteStream = errors.New("model stream ended before completion")

// StreamInterruptedError is a reply whose stream failed after part of it had
// already reached the caller.
//
// It is the one transport failure this client cannot retry itself: replaying the
// request would print the opening of the reply a second time (see dirty in
// Stream). It is also one a caller that owns the conversation can recover from,
// because nothing of the reply was committed — no message, no tool call — so
// asking again from the same history repeats no effect. The agent loop does
// exactly that (agent/cutoff.go). Any other caller sees an ordinary error, which
// still unwraps to the failure underneath.
//
// Only failures of the stream itself are reported this way: a dropped
// connection, an end of stream with no completion, a frame cut in half, the
// provider's own error frame, a stream that went quiet (ErrStreamStalled). A
// reply the provider finished with a verdict this client refuses — filtered
// content, an unknown finish reason — is not an interruption: asking again
// would be arguing with the verdict, so it stays a plain error.
type StreamInterruptedError struct {
	// Err is what ended the stream.
	Err error
	// Thinking is the reasoning that had streamed before the failure. It is kept
	// for the record only, like the reasoning of any discarded reply: the text
	// and tool calls that had started are deliberately not carried, since a half
	// answer is not an answer and a half tool call must never run.
	Thinking string
}

func (e *StreamInterruptedError) Error() string {
	return "the reply was interrupted after it had started: " + e.Err.Error()
}

func (e *StreamInterruptedError) Unwrap() error { return e.Err }

// streamVerdict marks a stream the provider ended on purpose in a way readStream
// does not accept as a reply. It only exists so Stream can tell such a verdict
// from a broken stream; the message and what it unwraps to are the error's own.
type streamVerdict struct{ error }

func (v streamVerdict) Unwrap() error { return v.error }

type Options struct {
	Compatibility Compatibility
	BaseURL       string
	APIKey        string
	Model         string
	MaxTokens     int64
	// Headers are extra request headers applied to every call — a vendor
	// gateway's proprietary switch, DashScope's X-DashScope-SSE being the case
	// that created the field. Applied after the standard three, so a provider
	// that needs to override one of those can; config validates the grammar
	// (token names, no newlines) before it reaches here.
	Headers map[string]string
	// Optional names the ExtraBody fields that are an optimization rather than
	// a requirement: one the provider refuses with a parameter error is
	// dropped and the request sent again at once (optional.go).
	Optional []string
	// ExtraBody is merged over the request body's top level — the body-side
	// sibling of Headers, for gateways demanding a key standard OpenAI clients
	// never send. Shallow merge, custom key wins a collision.
	ExtraBody map[string]any
	// Timeout bounds a single request. Streaming a long agent turn is slow, so
	// this is generous; cancellation is the real stop mechanism. Zero uses 30 minutes.
	Timeout time.Duration
	// StreamIdleTimeout abandons an attempt whose response headers have arrived
	// and whose body then delivers no byte at all for this long — keep-alive
	// lines count as bytes, so a model that is thinking behind them is left
	// alone. Zero uses DefaultStreamIdleTimeout; negative disables the watchdog.
	StreamIdleTimeout time.Duration
	// ResponseHeaderTimeout abandons an attempt whose request has been written
	// and whose response headers have not arrived this long after. The attempt
	// is then retried like a request that got no response. Zero uses
	// DefaultResponseHeaderTimeout; negative disables it.
	ResponseHeaderTimeout time.Duration
	// MaxRetries counts retries, not attempts. Negative disables them.
	MaxRetries int
	// OnRetry, if set, is called before each backoff so a UI can say why it is
	// waiting instead of looking frozen.
	OnRetry func(RetryInfo)
	// OnAlive, if set, is called while a response is delivering bytes of any
	// kind, about once a second at most. It exists for whoever watches a whole
	// run for signs of life. Deltas are not enough for that: a model that
	// thinks for minutes behind keep-alive lines produces none, and neither
	// does a reply this client is buffering until it is complete, yet both are
	// as alive as a request can be. Called from the goroutine reading the
	// stream; it must not block.
	OnAlive func()
}

func New(o Options) *OpenAIClient {
	if o.MaxTokens == 0 {
		o.MaxTokens = 16384
	}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Minute
	}
	if o.MaxRetries == 0 {
		o.MaxRetries = DefaultMaxRetries
	}
	if o.MaxRetries < 0 {
		o.MaxRetries = 0
	}
	if o.StreamIdleTimeout == 0 {
		o.StreamIdleTimeout = DefaultStreamIdleTimeout
	}
	if o.StreamIdleTimeout < 0 {
		o.StreamIdleTimeout = 0
	}
	if o.ResponseHeaderTimeout == 0 {
		o.ResponseHeaderTimeout = DefaultResponseHeaderTimeout
	}
	if o.ResponseHeaderTimeout < 0 {
		o.ResponseHeaderTimeout = 0
	}
	return &OpenAIClient{
		compatibility: o.Compatibility,
		http:          &http.Client{Timeout: o.Timeout},
		baseURL:       strings.TrimSuffix(o.BaseURL, "/"),
		apiKey:        o.APIKey,
		model:         o.Model,
		maxTokens:     o.MaxTokens,
		headers:       o.Headers,
		extraBody:     o.ExtraBody,
		optional:      o.Optional,
		maxRetries:    o.MaxRetries,
		onRetry:       o.OnRetry,
		streamIdle:    o.StreamIdleTimeout,
		headerWait:    o.ResponseHeaderTimeout,
		onAlive:       o.OnAlive,
	}
}

func (c *OpenAIClient) Model() string { return c.model }

// Stream performs one chat-completions call and invokes onDelta as content
// arrives. A transport or API failure returns an error; a normal stop or an
// over-length response comes back as a Response with the matching StopReason.
//
// Retries happen here rather than in the agent loop because only this layer can
// tell a transient failure from a real answer, and only this layer knows whether
// any output has already escaped to the caller.
func (c *OpenAIClient) Stream(
	ctx context.Context,
	systemPrompt string,
	history []Message,
	tools []ToolSchema,
	onDelta func(Delta),
) (result Response, resultErr error) {
	private := IsPrivateComputer(ctx)
	if private {
		defer func() {
			resultErr = privateComputerError(resultErr)
			if result.Cut != nil {
				result.Cut.Dropped = ""
			}
			if resultErr != nil || result.ProtocolIssue != nil || result.StopReason == StopAborted ||
				result.StopReason == StopProviderError || result.StopReason == StopRepetition {
				result.Message = Message{Role: RoleAssistant}
			}
		}()
	}
	retryReason := func(err error) string {
		if private {
			return privateComputerError(err).Error()
		}
		return err.Error()
	}
	extraBody, profile := c.requestExtraBody(ctx)
	// Text compatibility waits for a complete envelope before displaying prose.
	// Tool arguments get a separate, safe preview instead of leaking the envelope.
	bufferText := c.compatibility.textCalls() && len(tools) > 0
	// A guard's stop words go out as the request's stop sequences, an optional
	// field (guard.go). Not where tool calls arrive as text: the words could
	// end an envelope.
	guard := StreamGuardFrom(ctx)
	optional := c.optional
	if guard != nil && len(guard.StopWords) > 0 && !bufferText {
		if _, set := extraBody["stop"]; !set {
			extra := make(map[string]any, len(extraBody)+1)
			for k, v := range extraBody {
				extra[k] = v
			}
			extra["stop"] = guard.StopWords
			extraBody = extra
			optional = append(append([]string(nil), c.optional...), "stop")
		}
	}
	extraBody = c.withoutRefused(extraBody, optional)
	defer func() { result.RequestProfile = profile }()
	if err := c.validateProtocolOverrides(); err != nil {
		return Response{}, err
	}
	messages, wireTools, err := c.protocolRequest(systemPrompt, history, tools)
	if err != nil {
		return Response{}, err
	}
	base, err := json.Marshal(requestEnvelope[any]{
		Model:         c.model,
		Messages:      requestMessages(messages, private),
		Tools:         wireTools,
		MaxTokens:     c.maxTokens,
		Stream:        true,
		StreamOptions: &streamOpts{IncludeUsage: true},
	})
	if err != nil {
		return Response{}, err
	}
	body := base
	if len(extraBody) > 0 {
		if body, err = mergeRequestOptions(base, extraBody, private); err != nil {
			return Response{}, err
		}
	}

	// dirty is the retry guard. Once a delta has reached the caller it has been
	// printed, so replaying the request would duplicate visible output. This is
	// the one thing an HTTP-level retry in a generic SDK cannot get right for a
	// streaming caller.
	dirty := false
	// shownThinking is the reasoning the caller has been handed so far. If the
	// stream breaks, it is all that is kept of the reply (StreamInterruptedError).
	var shownThinking strings.Builder
	var preview *textToolPreview
	if bufferText {
		preview = newTextToolPreview(c.compatibility.ToolCalls, tools)
	}
	guarded := func(d Delta) {
		dirty = true
		if d.Kind == DeltaThinking {
			shownThinking.WriteString(d.Text)
		}
		if bufferText && d.Kind == DeltaText {
			preview.Write(d.Text, func(fragment Delta) { emit(onDelta, fragment) })
			return
		}
		emit(onDelta, d)
	}

	// callStart covers the whole call including retries; attemptStart is reset per
	// attempt, because a TTFT that included a failed attempt plus its backoff
	// would describe the retry policy rather than the model.
	callStart := time.Now()
	var attemptStart, attemptEnd time.Time
	attempts := 0
	defer func() {
		now := time.Now()
		if attemptEnd.IsZero() {
			attemptEnd = now
		}
		result.Timing.Total = now.Sub(callStart)
		result.Timing.Attempts = attempts
		result.Timing.AttemptTotal = attemptEnd.Sub(attemptStart)
	}()

	var lastErr error
	var lastOut Response
	// Two counts (retry.go). spent is the retries drawn from the shared budget
	// and the exponent of its backoff. unanswered is the attempts in a row that
	// got no response headers, which have a limit of their own and spend nothing.
	spent, unanswered := 0, 0
	for attempt := 0; ; attempt++ {
		attemptStart, attemptEnd = time.Now(), time.Time{}
		attempts++
		// The attempt has a context of its own so the stream watchdog can abandon
		// it — a body read that has gone quiet is only interruptible by cancelling
		// its request — without that looking like the caller cancelling the call.
		// Every branch below releases it before it can return.
		attemptCtx, abandon := context.WithCancelCause(ctx)
		// Until the headers arrive the provider has said nothing, and a request
		// nobody picked up looks exactly like one being thought about. The clock
		// on that wait starts once the request is written.
		headers := &headerClock{wait: c.headerWait, expire: func() { abandon(ErrNoResponse) }}
		resp, err := c.post(attemptCtx, body, headers.requestWritten)
		headers.stop()
		if errors.Is(context.Cause(attemptCtx), ErrNoResponse) {
			// Whatever the round trip returned, the attempt is over: its context
			// is cancelled. Named for what happened, like a stall is.
			if resp != nil {
				resp.Body.Close()
			}
			resp, err = nil, fmt.Errorf("%w: no response headers %s after the request was sent", ErrNoResponse, c.headerWait)
		}
		ttfb := time.Since(attemptStart)

		// info is what the retry hook is told if this attempt is retried: which
		// attempt failed, what kind of failure it was, and how long the wait is.
		var retry bool
		info := RetryInfo{Attempt: spent + 1, Max: c.maxRetries}
		switch {
		case err != nil:
			abandon(nil)
			// No response at all: DNS, dial, TLS, or a dropped connection.
			lastOut = Response{Timing: Timing{Total: time.Since(callStart)}}
			if ctx.Err() != nil {
				lastOut.StopReason = StopAborted
				return lastOut, nil
			}
			lastErr, retry = err, true
			info.Kind, info.Reason = RetryConnect, retryReason(err)
			if errors.Is(err, ErrNoResponse) {
				info.Kind = RetryNoResponse
			}
			info.Delay, info.ServerDelay = retryDelay(nil, spent)

		case resp.StatusCode != http.StatusOK:
			lastOut = Response{Timing: Timing{HeadersReceived: true, HTTPStatus: resp.StatusCode, TTFB: ttfb, Total: time.Since(callStart)}}
			apiErr := apiError(resp)
			if private {
				apiErr.computerIssue = classifyComputerRequest(apiErr)
			}
			retry = shouldRetryResponse(resp)
			apiErr.retryDenied = !retry
			info.Kind, info.Status, info.Reason = RetryStatus, resp.StatusCode, retryReason(apiErr)
			info.Delay, info.ServerDelay = retryDelay(resp, spent)
			resp.Body.Close()
			abandon(nil)
			lastErr = apiErr
			serverWait := time.Duration(0)
			if info.ServerDelay {
				serverWait = info.Delay
			}
			if kind, at := classifyLimit(resp.StatusCode, apiErr, serverWait, time.Now()); kind != "" {
				// A limit a short wait will not lift (limit.go): fail with
				// which one it is and when it resets, instead of spending
				// the retries to be told the same thing again.
				lastErr, retry = &LimitError{Kind: kind, ResumeAt: at, Err: apiErr}, false
			}
			if retry && refusedWait(info.Delay, info.ServerDelay) {
				// Not a window to wait out. Fail with what the provider said and
				// how long it asked for, rather than hold the run in a retry.
				lastErr, retry = &RetryAfterError{Wait: info.Delay, At: time.Now().Add(info.Delay), Err: apiErr}, false
			}

		default:
			// From here the response is a stream that may go quiet without ending:
			// the connection stays up, the provider stops sending. The watchdog
			// starts now rather than at the request because the wait for headers is
			// the provider's queue, which has no keep-alive to tell a long wait from
			// a dead one; a body does.
			stream := io.ReadCloser(resp.Body)
			if c.streamIdle > 0 || c.onAlive != nil {
				stream = watchIdle(resp.Body, c.streamIdle, func() { abandon(ErrStreamStalled) }, c.onAlive)
			}
			out, streamErr := c.readStream(ctx, stream, guarded, attemptStart, newGuardWatch(guard, !bufferText))
			stream.Close()
			stalled := errors.Is(context.Cause(attemptCtx), ErrStreamStalled)
			abandon(nil)
			if stalled && streamErr != nil {
				// The read failed because the watchdog cancelled it. Named for what
				// happened rather than left as "context canceled", which would read
				// as someone having stopped the run. A stream that finished in the
				// same instant the clock ran out keeps its result: streamErr is nil.
				streamErr = fmt.Errorf("%w: no data for %s", ErrStreamStalled, c.streamIdle)
			}
			if streamErr == nil && out.StopReason == StopProviderError && !dirty {
				// The provider failed before anything reached the caller, so this
				// is replayed like a dropped connection, under the same retry
				// budget. Once output has been shown it cannot be (see dirty), and
				// the loop gets the cut-off reply to discard instead.
				out = Response{Usage: out.Usage, Timing: out.Timing}
				streamErr = fmt.Errorf("%w: the provider's inference failed (finish_reason network_error)", ErrIncompleteStream)
			}
			out.Timing.TTFB = ttfb
			out.Timing.HeadersReceived = true
			out.Timing.HTTPStatus = resp.StatusCode
			out.Timing.Total = time.Since(callStart)
			lastOut = out
			if streamErr == nil {
				out = normalizeToolResponse(out, tools, c.compatibility)
				if preview != nil {
					preview.bind(&out.Message)
				}
				// A cut-off reply is discarded by the loop, so its buffered text is
				// never shown either.
				if bufferText && out.ProtocolIssue == nil && out.StopReason != StopAborted &&
					out.StopReason != StopRepetition && out.StopReason != StopProviderError && out.Message.Text() != "" {
					emit(onDelta, Delta{Kind: DeltaText, Text: out.Message.Text()})
				}
				return out, nil
			}
			var issue *ToolProtocolIssue
			if errors.As(streamErr, &issue) {
				return out, streamErr // semantic/size failures are never transport retries
			}
			if ctx.Err() != nil {
				out.StopReason = StopAborted
				return out, nil
			}
			lastErr, retry = streamErr, !dirty
			info.Kind, info.Reason = RetryStream, retryReason(streamErr)
			if errors.Is(streamErr, ErrStreamStalled) {
				info.Kind = RetryStalled
			}
			info.Delay, info.ServerDelay = retryDelay(nil, spent)
			if dirty && !errors.As(streamErr, new(streamVerdict)) {
				// Not replayable here, but nothing was committed either: say so in
				// the error's type, so a caller that owns the conversation can ask
				// again instead of losing the run to one broken connection.
				lastErr = &StreamInterruptedError{Err: streamErr, Thinking: shownThinking.String()}
			}
		}

		if !retry {
			// An optional field the provider refused: the same request without
			// it, at once, spending and reporting nothing (optional.go).
			if field := c.refusedOptional(lastErr, extraBody, optional); field != "" {
				extraBody = c.withoutRefused(extraBody, optional)
				if body, err = mergeRequestOptions(base, extraBody, private); err != nil {
					return lastOut, err
				}
				continue
			}
			return lastOut, lastErr
		}
		switch {
		case c.maxRetries == 0:
			// Retries are off, for every kind of failure.
			return lastOut, fmt.Errorf("after %d attempts: %w", attempt+1, lastErr)
		case info.Kind == RetryNoResponse:
			// Counted on its own and against nothing else: see MaxUnanswered.
			unanswered++
			if unanswered >= MaxUnanswered {
				return lastOut, fmt.Errorf("%d attempts in a row went unanswered: %w", unanswered, lastErr)
			}
			info.Attempt, info.Max = unanswered, MaxUnanswered-1
			info.Delay, info.ServerDelay = retryDelay(nil, unanswered-1)
		default:
			unanswered = 0
			if spent >= c.maxRetries {
				return lastOut, fmt.Errorf("after %d attempts: %w", attempt+1, lastErr)
			}
			spent++
		}
		attemptEnd = time.Now()
		if c.onRetry != nil {
			c.onRetry(info)
		}
		by, err := waitBeforeRetry(ctx, info)
		if err != nil {
			lastOut.StopReason = StopAborted
			lastOut.Timing.Total = time.Since(callStart)
			return lastOut, nil
		}
		if by != "" && c.onRetry != nil {
			// Cut short (retrynow.go): said before the attempt it brought forward.
			skipped := info
			skipped.Delay, skipped.SkippedBy = 0, by
			c.onRetry(skipped)
		}
	}
}

// post issues one attempt. The body is a []byte so every retry can rebuild the
// reader; a stream-only body would make the request unrepeatable.
//
// written is called, from the transport's goroutine, each time the request has
// been written out in full: the moment the wait for a response begins.
func (c *OpenAIClient) post(ctx context.Context, body []byte, written func()) (*http.Response, error) {
	if written != nil {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) { written() },
		})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// A credential-less provider (a local server, say) gets no header at all
	// rather than a "Bearer " some endpoints would trip on.
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	req.Header.Set("Accept", "text/event-stream")
	// Provider headers last, so they win any collision with the standard three:
	// a gateway that insists on its own Accept, say, was configured knowingly.
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	if IsPrivateComputer(ctx) {
		// A 307/308 can otherwise replay the entire prompt to an unapproved
		// recipient, even when net/http removes the Authorization header.
		client := *c.http
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return client.Do(req)
	}
	return c.http.Do(req)
}

// base is the freshly marshalled wireRequest, not arbitrary JSON. A
// desktop prompt can contain several MiB of inline images. For independent
// reasoning options, encode only the extra object and join its fields.
// Keep base immutable for optional-field retries. Unknown or colliding
// options retain the usual shallow override semantics.
func mergeRequestOptions(base []byte, extra map[string]any, private bool) ([]byte, error) {
	if len(extra) == 0 {
		return base, nil
	}
	if !private {
		return mergeExtraBody(base, extra)
	}
	for name := range extra {
		switch name {
		case "thinking", "enable_thinking", "reasoning", "reasoning_effort", "thinking_budget":
		default:
			return mergeExtraBody(base, extra)
		}
	}
	suffix, err := json.Marshal(extra)
	if err != nil {
		return nil, fmt.Errorf("merging extra_body: %w", err)
	}
	out := make([]byte, len(base)+len(suffix)-1)
	copy(out, base)
	out[len(base)-1] = ','
	copy(out[len(base):], suffix[1:])
	return out, nil
}

// mergeExtraBody folds a provider's extra body keys over the wire request's
// top level — shallow, custom key winning a collision, the same rule the
// header pass-through follows. The round trip goes by RawMessage: the standard
// fields' bytes are re-emitted verbatim, so numbers inside tool schemas and
// stream options cannot drift through a float64 stage; only the extra values,
// which arrived as `any` from a JSON parse in the first place, are marshalled
// fresh.
func mergeExtraBody(body []byte, extra map[string]any) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("merging extra_body: %w", err)
	}
	for k, v := range extra {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("extra_body[%s]: %w", k, err)
		}
		m[k] = raw
	}
	return json.Marshal(m)
}

// apiError turns a non-200 into something a human can act on, preferring the
// provider's own error message over the bare status code.
//
// It returns an *APIError rather than a formatted string so a caller can ask what
// kind of failure this was. The string was all there used to be, which meant the
// only way to tell "the prompt is too long" from "the key is wrong" — two 400s
// needing opposite responses — was to match on prose.
func apiError(resp *http.Response) *APIError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024))
	e := &APIError{Status: resp.StatusCode, StatusText: resp.Status}
	var env struct {
		Error *wireAPIError `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Error != nil && env.Error.Message != "" {
		e.Type, e.Message, e.Code = env.Error.Type, env.Error.Message, wireCode(env.Error.Code)
		return e
	}
	e.Message = strings.TrimSpace(string(raw))
	return e
}

// readStream consumes the SSE body. Two things need accumulating: text and
// thinking are plain appends, but tool calls arrive as fragments keyed by index,
// with the name in the first fragment and the arguments spread across the rest.
func (c *OpenAIClient) readStream(
	ctx context.Context, body io.Reader, onDelta func(Delta), attemptStart time.Time, watch *guardWatch,
) (result Response, resultErr error) {
	var (
		text     strings.Builder
		thinking strings.Builder
		usage    Usage
		finish   string
		done     bool
		// calls is indexed by the provider's tool_call index, which is stable
		// within a response but not necessarily contiguous.
		calls = map[int]*toolCallAccum{}
		order []int
		// ttft is stamped by the first content of any kind. Providers routinely
		// open with a role-only delta and send keep-alives before that, so the
		// stamp has to come from content rather than from the first frame.
		ttft time.Duration
		// thinkStart/thinkDur bracket the thinking phase: opened by the first
		// thinking delta, closed by the first delta of any other kind or by the
		// stream ending. There is no "thinking done" event — the boundary is
		// inferred, which is the only semantics a continuous delta stream has.
		thinkStart                                     time.Time
		thinkDur                                       time.Duration
		firstText, firstTool, firstOutput, lastContent time.Duration
		usageReported                                  bool
		thinkingBytes, textBytes                       int64
		// shown is how much of the text the caller has been handed: a guard
		// holds back a line that may yet turn out to be another speaker's.
		shown int
	)
	// A failed stream must never expose a partial Message, but its measurements
	// and any provider usage already received remain real. In particular an HTTP
	// timeout after headers must not become an apparently silent zero-cost call.
	defer func() {
		result.Usage = usage
		result.Timing.UsageReported = usageReported
		result.Timing.TTFT = ttft
		result.Timing.FirstText = firstText
		result.Timing.FirstTool = firstTool
		result.Timing.FirstOutput = firstOutput
		if firstOutput != 0 {
			result.Timing.Thinking = firstOutput - ttft
			result.Timing.Generation = lastContent - firstOutput
		} else if thinkingBytes > 0 {
			result.Timing.Thinking = lastContent - ttft
		}
		result.Timing.LastContent = lastContent
		result.Timing.ThinkingBytes = thinkingBytes
		result.Timing.TextBytes = textBytes
	}()
	// Give every field of one SSE chunk a single arrival time. Adjacent
	// fields cannot measure the provider's generation speed within a chunk.
	markContent := func(at time.Duration, kind DeltaKind) {
		if ttft == 0 {
			ttft = at
		}
		lastContent = at
		if kind == DeltaThinking {
			return
		}
		if firstOutput == 0 {
			firstOutput = at
		}
		if kind == DeltaText {
			if firstText == 0 {
				firstText = at
			}
		} else if firstTool == 0 {
			firstTool = at
		}
	}
	closeThinking := func() {
		if !thinkStart.IsZero() && thinkDur == 0 {
			thinkDur = time.Since(thinkStart)
		}
	}
	// cutOff ends the reply where a guard cut it (guard.go): the reasoning,
	// the text it keeps, and no tool call. Reading stops here, and Stream
	// closes the body, which ends the provider's generation.
	cutOff := func(cut *Cut, keep int) (Response, error) {
		stop := StopEndTurn
		if cut.Kind == CutRepetition && (cut.Thinking || !watch.g.EndOnRepetition) {
			stop = StopRepetition
		}
		kept := strings.TrimRight(text.String()[:keep], " \t\r\n")
		if stop == StopEndTurn && len(kept) > shown {
			emit(onDelta, Delta{Kind: DeltaText, Text: kept[shown:]})
		}
		msg := Message{Role: RoleAssistant}
		if thinking.Len() > 0 {
			closeThinking()
			msg.Content = append(msg.Content, Block{Type: BlockThinking, Text: thinking.String(), DurationMS: thinkDur.Milliseconds()})
		}
		if kept != "" && stop == StopEndTurn {
			msg.Content = append(msg.Content, Block{Type: BlockText, Text: kept})
		}
		logCut("pogo: cut off a reply of model %s at %s: %s", c.model, hostOf(c.baseURL), cut.Kind)
		return Response{Message: msg, StopReason: stop, Usage: usage, Timing: Timing{TTFT: ttft}, Cut: cut}, nil
	}

	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return Response{StopReason: StopAborted, Timing: Timing{TTFT: ttft}}, nil
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue // comments, keep-alives, and the event: lines nobody sends
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			done = true
			break
		}

		var chunk wireChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			// Skipping a corrupt frame could change a tool argument or silently
			// remove part of an answer. Do not commit the partial response.
			return Response{Timing: Timing{TTFT: ttft}}, fmt.Errorf("invalid model stream frame: %w", err)
		}
		if chunk.Error != nil {
			return Response{}, chunk.Error
		}
		if chunk.Usage != nil {
			usageReported = true
			usage = Usage{
				Input:     chunk.Usage.PromptTokens,
				Output:    chunk.Usage.CompletionTokens,
				CacheRead: chunk.Usage.PromptTokensDetails.CachedTokens,
				Reasoning: chunk.Usage.CompletionTokensDetails.ReasoningTokens,
			}
		}
		if len(chunk.Choices) == 0 {
			continue // usage-only final chunk
		}
		at := time.Since(attemptStart)
		ch := chunk.Choices[0]
		if ch.FinishReason != "" {
			finish = ch.FinishReason
		}
		if ch.Delta.ReasoningContent != "" {
			markContent(at, DeltaThinking)
			thinkingBytes += int64(len(ch.Delta.ReasoningContent))
			if thinkStart.IsZero() {
				thinkStart = time.Now()
			}
			thinking.WriteString(ch.Delta.ReasoningContent)
			emit(onDelta, Delta{Kind: DeltaThinking, Text: ch.Delta.ReasoningContent})
			if cut := watch.onThinking(thinking.String()); cut != nil {
				return cutOff(cut, 0)
			}
		}
		if ch.Delta.Content != "" {
			markContent(at, DeltaText)
			textBytes += int64(len(ch.Delta.Content))
			closeThinking()
			if c.compatibility.textCalls() && text.Len()+len(ch.Delta.Content) > maxTextToolBytes {
				return Response{Usage: usage, Timing: Timing{TTFT: ttft}}, protocolIssue("response_limit", "Text compatibility responses must not exceed 256 KiB.")
			}
			text.WriteString(ch.Delta.Content)
			if watch == nil {
				emit(onDelta, Delta{Kind: DeltaText, Text: ch.Delta.Content})
			} else {
				v := watch.onText(text.String())
				if v.cut != nil {
					return cutOff(v.cut, v.keep)
				}
				if v.show > shown {
					emit(onDelta, Delta{Kind: DeltaText, Text: text.String()[shown:v.show]})
					shown = v.show
				}
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			idx := 0
			if tc.Index != nil {
				idx = *tc.Index
			}
			acc, ok := calls[idx]
			if !ok {
				acc = &toolCallAccum{}
				calls[idx] = acc
				order = append(order, idx)
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				// A turn that goes straight to a tool call with no preamble still
				// had a first token; not stamping it here would report zero for
				// exactly the turns that feel fastest.
				markContent(at, DeltaToolCallStart)
				closeThinking()
				acc.name = tc.Function.Name
				emit(onDelta, Delta{Kind: DeltaToolCallStart, ToolName: acc.name, ToolID: acc.id})
			}
			acc.args.WriteString(tc.Function.Arguments)
			if tc.Function.Arguments != "" {
				// Some providers send arguments before the name or ID. Count
				// the observed content without relaxing the ID check below.
				markContent(at, DeltaToolCallArgs)
			}
			if tc.Function.Arguments != "" && acc.id != "" {
				// Forwarded so a UI can preview a large argument as it streams in
				// rather than sitting silent until the call settles. The id guard is
				// belt and braces: OpenAI sends the id in the call's first chunk,
				// ahead of any arguments.
				emit(onDelta, Delta{Kind: DeltaToolCallArgs, ToolID: acc.id, Text: tc.Function.Arguments})
			}
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return Response{StopReason: StopAborted, Timing: Timing{TTFT: ttft}}, nil
		}
		// The timing rides along even on failure: Stream needs it to attribute a
		// mid-stream error to a slow start rather than a slow stream.
		return Response{Timing: Timing{TTFT: ttft}}, err
	}

	if ctx.Err() != nil {
		return Response{StopReason: StopAborted, Usage: usage, Timing: Timing{TTFT: ttft}}, nil
	}
	// Some compatible endpoints omit [DONE] after finish_reason; others send
	// [DONE] without a reason. Either explicit completion is sufficient, but an
	// ordinary HTTP EOF is not. Unknown reasons must not silently mean success.
	switch finish {
	case "":
		if !done {
			return Response{Usage: usage, Timing: Timing{TTFT: ttft}}, ErrIncompleteStream
		}
		finish = "stop"
		if len(calls) > 0 {
			finish = "tool_calls"
		}
	case "stop", "tool_calls", "function_call", "length":
	case "repeat", "network_error":
		// Two ways Zhipu stops a reply early with a verdict of its own. "repeat"
		// is the model falling into repeating itself: not in Zhipu's published
		// enum, but observed live on glm-5.3-flash (2026-11-10) after 6.8k
		// characters of a shell-quoting fragment in the reasoning. "network_error"
		// is documented as the model's inference failing (模型推理异常). Treated
		// as unsupported, either one ended the whole run as a transport error
		// over one bad reply. The partial reply is returned as it arrived; Stream
		// replays a provider error that showed nothing, and the agent loop
		// decides what survives of the rest (agent/cutoff.go).
	case "content_filter":
		return Response{Usage: usage, Timing: Timing{TTFT: ttft}}, streamVerdict{fmt.Errorf("%w: response was filtered", ErrIncompleteStream)}
	default:
		return Response{Usage: usage, Timing: Timing{TTFT: ttft}}, streamVerdict{fmt.Errorf("%w: unsupported finish reason %q", ErrIncompleteStream, finish)}
	}

	if watch != nil {
		// The last look: a loop in the last few bytes, then the line held back.
		if v := watch.finish(text.String()); v.cut != nil {
			return cutOff(v.cut, v.keep)
		}
		if text.Len() > shown {
			emit(onDelta, Delta{Kind: DeltaText, Text: text.String()[shown:]})
			shown = text.Len()
		}
	}
	msg := Message{Role: RoleAssistant}
	if thinking.Len() > 0 {
		closeThinking()
		msg.Content = append(msg.Content, Block{Type: BlockThinking, Text: thinking.String(), DurationMS: thinkDur.Milliseconds()})
	}
	if text.Len() > 0 {
		msg.Content = append(msg.Content, Block{Type: BlockText, Text: text.String()})
	}
	for _, idx := range order {
		acc := calls[idx]
		if acc.name == "" {
			continue
		}
		msg.Content = append(msg.Content, Block{
			Type:  BlockToolUse,
			ID:    acc.id,
			Name:  acc.name,
			Input: acc.arguments(),
		})
	}

	return Response{
		Message: msg, StopReason: stopReason(finish), Usage: usage,
		Timing: Timing{TTFT: ttft},
	}, nil
}

type toolCallAccum struct {
	id   string
	name string
	args strings.Builder
}

// arguments returns the accumulated JSON, substituting an empty object when the
// model sent no arguments at all. Malformed JSON is passed through untouched so
// the tool's own decoder produces the error the model gets to read — which is
// also where the surveyed agents land (Codex, Claude Code, Gemini CLI, the
// Vercel AI SDK): repaired arguments would be guesses that execute, so the
// parse error goes back for the model to re-issue, and the loop settles
// length-capped calls as a class before any of them runs. jsonfix covers the
// other half of the problem: answers that were only ever text.
func (a *toolCallAccum) arguments() json.RawMessage {
	s := strings.TrimSpace(a.args.String())
	if s == "" {
		return json.RawMessage("{}")
	}
	return json.RawMessage(s)
}

func emit(onDelta func(Delta), d Delta) {
	if onDelta != nil {
		onDelta(d)
	}
}

func stopReason(finish string) StopReason {
	switch finish {
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "repeat":
		return StopRepetition
	case "network_error":
		return StopProviderError
	default:
		// readStream has already validated completion and the known reasons.
		return StopEndTurn
	}
}
