package llm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type rateLimitWaitObserverKey struct{}

// WithRateLimitWaitObserver lets a workflow account for a provider's backoff
// separately from time spent sending a request or running tools.
func WithRateLimitWaitObserver(ctx context.Context, begin func(time.Duration) func()) context.Context {
	return context.WithValue(ctx, rateLimitWaitObserverKey{}, begin)
}

// ObserveRateLimitWait brackets an actual wait. The caller ends it even when
// cancellation or RetryNow wakes it before the advertised delay.
func ObserveRateLimitWait(ctx context.Context, delay time.Duration) func() {
	if delay > 0 && ctx.Err() == nil {
		if begin, _ := ctx.Value(rateLimitWaitObserverKey{}).(func(time.Duration) func()); begin != nil {
			return begin(delay)
		}
	}
	return func() {}
}

func waitBeforeRetry(ctx context.Context, retry RetryInfo) (string, error) {
	if retry.Status == http.StatusTooManyRequests {
		defer ObserveRateLimitWait(ctx, retry.Delay)()
	}
	return Wait(ctx, retry.Delay)
}

// The retry budget: prefer the server's own Retry-After over any local guess,
// and back off exponentially with jitter when there is no hint.
//
// The shape follows the Stainless-generated OpenAI and Anthropic SDKs, which
// are tuned against the real services. The size does not: their three retries
// capped at eight seconds add up to about 3.5 seconds, and a provider that is
// overloaded for a quarter of a minute — a 429 "engine overloaded", a burst of
// 529s — then costs an agent the whole run rather than a pause. An agent run is
// minutes of accumulated work; a chat completion is not.
//
// Seven retries doubling from half a second to a 30-second cap wait
// 0.5 + 1 + 2 + 4 + 8 + 16 + 30 = 61.5 seconds at most, and about 54 on average
// once jitter has taken its share: one minute, which is what a provider's bad
// moment usually lasts and about what a person will watch a "retrying" line
// for. The references sit either side: Claude Code retries up to ten times with
// a backoff from 0.5 to 32 seconds, Codex four times per request and five per
// stream. Six retries, the number first proposed, reach only 31.5 seconds from
// the same half-second start, so the count is seven. The start stays at half a
// second because the commonest failure is a single dropped connection, and that
// one should cost half a second, not two.
const (
	DefaultMaxRetries = 7
	baseRetryDelay    = 500 * time.Millisecond
	maxRetryDelay     = 30 * time.Second
)

// MaxUnanswered is how many attempts in a row of one call may end with no
// response headers (ErrNoResponse) before the call fails.
//
// It is counted apart from the retry budget, in both directions: an attempt
// that got no headers does not spend one of the retries, and no other failure
// counts toward this. The reason is what each costs. Every other failure is
// over in seconds, and seven retries of them add up to a minute of backoff. An
// attempt that got no headers has already waited the whole response header
// timeout, two minutes by default; under the shared budget a provider that had
// stopped answering held a run for eight of those, sixteen minutes of a
// "retrying" line, before anyone was told.
//
// Two in a row means one retry. That covers the request that fell into a hole,
// a load balancer that accepted it and a backend that never picked it up, and
// it tells the person within four minutes that the provider is not answering.
// Anything else in between, a refused connection or a 503, is an answer of a
// kind and starts the count again.
const MaxUnanswered = 2

// RetryKind says what a retry is recovering from, so an interface can word the
// wait without parsing Reason.
type RetryKind string

const (
	// RetryConnect: no response at all — DNS, dial, TLS, or a connection that
	// dropped before any headers.
	RetryConnect RetryKind = "connect"
	// RetryNoResponse: the request went out and no response headers came back
	// within the response header timeout (ErrNoResponse). It has a count of its
	// own (MaxUnanswered): RetryInfo.Attempt and Max are then that count and its
	// limit, not the shared budget's.
	RetryNoResponse RetryKind = "no_response"
	// RetryStatus: the provider answered with a retryable status, which
	// RetryInfo.Status carries: 429 when it is rate limiting or overloaded, 5xx
	// (529 included) when it is failing.
	RetryStatus RetryKind = "status"
	// RetryStream: the response started and its stream then failed, before any
	// output had been shown.
	RetryStream RetryKind = "stream"
	// RetryStalled: the response started and then went quiet for the stream idle
	// timeout (ErrStreamStalled), before any output had been shown.
	RetryStalled RetryKind = "stalled"

	// The remaining kinds are never reported by a client. They are the agent
	// loop's, for a reply it discarded after output had been shown and is asking
	// for again (agent/cutoff.go). They live here so that one vocabulary covers
	// every retry an interface can be told about.

	// RetryInterrupted: the stream broke mid-reply (StreamInterruptedError).
	RetryInterrupted RetryKind = "interrupted"
	// RetryProviderError: the provider's inference failed mid-reply.
	RetryProviderError RetryKind = "provider_error"
	// RetryRepetition: the provider stopped a reply that was repeating itself.
	RetryRepetition RetryKind = "repetition"
)

// RetryInfo is reported to the OnRetry hook so a UI can show that a turn is
// being retried rather than appearing to hang.
type RetryInfo struct {
	// Attempt is which failure this is, from 1, and Max how many retries the
	// call may make in all, both within the budget the failure draws on: the
	// shared one, or for RetryNoResponse the attempts in a row with no response
	// and the one retry those get (MaxUnanswered).
	Attempt int
	Max     int
	// Delay is the wait before the next attempt.
	Delay  time.Duration
	Reason string
	// Kind is what failed. Empty only from a caller that predates the field.
	Kind RetryKind
	// Status is the HTTP status for RetryStatus, zero otherwise.
	Status int
	// ServerDelay reports that Delay is the provider's own Retry-After rather
	// than this client's backoff: "the provider asked for 20 seconds" and "we
	// are backing off for 20 seconds" are different things to tell a person.
	ServerDelay bool
	// SkippedBy is set on the report that follows a wait cut short (RetryNow):
	// who asked for the next attempt now, "user". Everything else is the wait's
	// own, ServerDelay included, except Delay, which is 0. No retry is spent on
	// the skip: the next attempt is the one the wait was for.
	SkippedBy string
}

// retryableStatus lists the statuses worth a second attempt.
//
// 408 and 409 are included because a request timeout or a transient conflict is
// not the caller's fault. Everything else in 4xx is a permanent problem with the
// request itself (bad key, bad model, malformed body) and retrying only wastes
// the rate limit.
func retryableStatus(code int) bool {
	return code == http.StatusRequestTimeout ||
		code == http.StatusConflict ||
		code == http.StatusTooManyRequests ||
		code >= http.StatusInternalServerError
}

// shouldRetryResponse lets the server override the status-based decision, which
// is how providers signal "this 400 is actually transient" or "do not hammer me
// on this 500".
func shouldRetryResponse(resp *http.Response) bool {
	switch resp.Header.Get("x-should-retry") {
	case "true":
		return true
	case "false":
		return false
	}
	return retryableStatus(resp.StatusCode)
}

// MaxRetryAfter is the longest wait a provider can ask for and get. Asked to
// wait longer, the call fails at once with a RetryAfterError instead.
//
// A Retry-After of seconds is a rate-limit window, and waiting it out is the
// whole point of the header. One of many minutes is something else — a quota
// that has run out, a provider that is down for the hour — and a run that sits
// in it shows a person a "retrying" line with nothing they can do about it
// until the run's own limits kill it. Five minutes is where this client stops
// treating silence as patience everywhere else too (DefaultStreamIdleTimeout),
// and past it the useful thing is to say what the provider said and stop.
const MaxRetryAfter = 5 * time.Minute

// RetryAfterError is a retryable response whose Retry-After this client would
// not wait out (MaxRetryAfter). It wraps the provider's own error, so whatever
// classifies that still does.
type RetryAfterError struct {
	// Wait is what the provider asked for, and At when that wait ends.
	Wait time.Duration
	At   time.Time
	// Err is the provider's response, an *APIError.
	Err error
}

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("%v — the provider asked to wait %s before trying again, longer than the %s a call waits, so it was not retried",
		e.Err, e.Wait.Round(time.Second), MaxRetryAfter)
}

func (e *RetryAfterError) Unwrap() error { return e.Err }

// refusedWait reports whether a wait is one the provider asked for and longer
// than a call sits through. The client's own backoff never is: it is capped.
func refusedWait(delay time.Duration, fromServer bool) bool {
	return fromServer && delay > MaxRetryAfter
}

// retryDelay prefers the server's instruction, falling back to exponential
// backoff with jitter; the second result says which it was. Jitter is
// subtracted rather than added so the delay never exceeds the cap, and so a
// fleet of clients that hit a 429 together does not come back in lockstep.
//
// The server's instruction is taken as given, including one longer than this
// client's own cap: the cap bounds a guess, and Retry-After is not a guess. A
// provider that says to come back in 45 seconds is retried in 45, not in 30 to
// be told the same thing again. What happens to an instruction too long to
// follow is the caller's business: see MaxRetryAfter.
func retryDelay(resp *http.Response, attempt int) (time.Duration, bool) {
	if d, ok := retryAfter(resp); ok {
		return max(0, d), true
	}
	return backoffCeiling(attempt) - rand.N(backoffCeiling(attempt)/4), false
}

// backoffCeiling is the longest the client's own backoff before retry number
// attempt+1 can be; jitter only ever shortens it, by up to a quarter.
func backoffCeiling(attempt int) time.Duration {
	delay := time.Duration(float64(baseRetryDelay) * math.Pow(2, float64(attempt)))
	if delay > maxRetryDelay || delay <= 0 {
		return maxRetryDelay
	}
	return delay
}

// RetryDelay is the client's own backoff before retry number attempt+1 when the
// server gave no hint, for callers that retry at a level above the client (the
// agent loop asking again after a provider failure cut a reply off).
func RetryDelay(attempt int) time.Duration {
	d, _ := retryDelay(nil, attempt)
	return d
}

// retryAfter reads the wait hint. Retry-After-Ms is checked first because it is
// more precise; Retry-After itself is either a number of seconds or an HTTP-date.
func retryAfter(resp *http.Response) (time.Duration, bool) {
	if resp == nil {
		return 0, false
	}
	if v := resp.Header.Get("Retry-After-Ms"); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil {
			return time.Duration(ms * float64(time.Millisecond)), true
		}
	}
	v := resp.Header.Get("Retry-After")
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(secs * float64(time.Second)), true
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t), true
	}
	return 0, false
}

// APIError is a provider's non-2xx response, kept structured rather than flattened
// into a string so callers can act on the kind of failure rather than on its prose.
//
// The distinction that forced this type: a prompt that exceeds the context window
// and an invalid API key are both 400s on one of pogo's providers, and they need
// opposite responses. One is recoverable by making the prompt smaller and trying
// again; the other is recoverable only by a human.
type APIError struct {
	// Status is the HTTP status code, and StatusText the status line, kept because
	// some providers answer with a body this type cannot parse.
	Status     int
	StatusText string
	// Type is the provider's own error classification, e.g. "invalid_request_error".
	// Empty when the body was not the expected shape.
	Type string
	// Code is the provider's error code, when it gives one (Zhipu's "1308",
	// OpenAI's "insufficient_quota"). Not part of Error(): what the provider
	// said is Type and Message.
	Code string
	// Message is the provider's human-readable explanation.
	Message string
	// retryDenied records a non-retryable HTTP response, including a provider's
	// explicit x-should-retry override on a normally retryable status.
	retryDenied bool
	// Closed diagnostic assigned only to a private, pre-stream HTTP rejection.
	computerIssue string
}

// IsExhaustedRateLimit reports whether a model call ended on a transient 429
// after its available retries (possibly zero). A provider veto, an exhausted
// account allowance, or an explicitly longer wait follows its own policy.
func IsExhaustedRateLimit(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr == nil || apiErr.Status != http.StatusTooManyRequests || apiErr.retryDenied {
		return false
	}
	_, _, limited := LimitOf(err)
	return !limited
}

func (e *APIError) Error() string {
	status := e.StatusText
	if status == "" {
		status = fmt.Sprintf("%d", e.Status)
	}
	switch {
	case e.Type != "" && e.Message != "":
		return status + ": " + e.Type + ": " + e.Message
	case e.Message != "":
		return status + ": " + e.Message
	default:
		return status
	}
}

// overflowPhrases are the fragments that mean "the prompt did not fit".
//
// Matching on prose is unpleasant and it is what the providers leave available:
// on Kimi this failure arrives as type "invalid_request_error", which is the same
// type as a missing parameter and a malformed body, so the type alone cannot
// separate a recoverable overflow from a bug in the request. Verified against the
// live endpoint rather than taken from documentation:
//
//	400 invalid_request_error
//	"Invalid request: Your request exceeded model token limit: 262144 (requested: 400011)"
//
// Kimi's published table lists a second wording for the case where the prompt fits
// but prompt + max_tokens does not, and OpenAI-compatible gateways in front of
// other models commonly answer "context_length_exceeded" or "maximum context
// length", so those are here too. The list is deliberately about phrases that only
// ever mean this: a false positive would make pogo respond to a malformed request
// by throwing away context, which is worse than reporting the error.
var overflowPhrases = []string{
	"exceeded model token limit",
	"context_length_exceeded",
	"maximum context length",
	"exceeds the model specification",
	"input token length too long",
	"reduce the length of the messages",
	"prompt is too long",
	"too many tokens",
}

// ContextOverflow reports whether this failure was the prompt not fitting.
//
// Restricted to 4xx: a 500 whose body happens to mention token limits is a server
// fault, and answering it by discarding history would destroy context to work
// around an outage. 413 is included because a gateway may answer that way.
func (e *APIError) ContextOverflow() bool {
	if e == nil || e.Status < 400 || e.Status >= 500 {
		return false
	}
	hay := strings.ToLower(e.Type + " " + e.Message)
	for _, p := range overflowPhrases {
		if strings.Contains(hay, p) {
			return true
		}
	}
	return false
}

// IsContextOverflow reports whether err is, or wraps, a provider rejection caused
// by the prompt being too large. The wrapped form matters: the retry loop returns
// "after N attempts: %w" around the last error.
func IsContextOverflow(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.ContextOverflow()
	}
	return false
}
