package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
	"golang.org/x/time/rate"
)

type mcpEventRuntime struct {
	s        *Server
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	changed  chan struct{}
	keyMu    sync.Mutex
	key      []byte
	policyMu sync.Mutex
	sourceMu sync.Mutex
	catalogs map[*eventCatalogRequest]struct{}
	sources  map[string]*rate.Limiter
}

type eventCatalogRequest struct {
	grant, account string
	cancel         context.CancelFunc
}

func newMCPEventRuntime(s *Server) *mcpEventRuntime {
	ctx, cancel := context.WithCancel(s.mgr.taskRuns.ctx)
	return &mcpEventRuntime{s: s, ctx: ctx, cancel: cancel, done: make(chan struct{}), changed: make(chan struct{}, 1),
		catalogs: make(map[*eventCatalogRequest]struct{}), sources: make(map[string]*rate.Limiter)}
}
func (r *mcpEventRuntime) wake() {
	if r != nil {
		select {
		case r.changed <- struct{}{}:
		default:
		}
	}
}
func (r *mcpEventRuntime) close() {
	if r != nil {
		r.cancel()
		r.cancelCatalogs("", "")
		<-r.done
	}
}

func (r *mcpEventRuntime) cancelCatalogs(grant, account string) {
	r.policyMu.Lock()
	defer r.policyMu.Unlock()
	for op := range r.catalogs {
		if (grant == "" || op.grant == grant) && (account == "" || op.account == account) {
			op.cancel()
		}
	}
}

func (r *mcpEventRuntime) sourceCapacity(source string) *rate.Limiter {
	r.policyMu.Lock()
	defer r.policyMu.Unlock()
	if r.sources[source] == nil {
		r.sources[source] = rate.NewLimiter(8, 16)
	}
	return r.sources[source]
}

type eventWorker struct {
	revision, epoch int64
	cancel          context.CancelFunc
	done            chan struct{}
}

// The controller owns workers independently of browser requests and tool sessions.
func (r *mcpEventRuntime) loop() {
	defer close(r.done)
	active := make(map[string]*eventWorker)
	defer func() {
		for _, w := range active {
			w.cancel()
		}
		for _, w := range active {
			<-w.done
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	recovered := false
	for {
		db, err := r.s.mgr.taskRuns.database(false)
		if err == nil && db != nil {
			if !recovered {
				if r.cleanupStages(db) == nil {
					recovered = true
				}
			}
			settings, e := db.MCPEventSettings()
			if e == nil {
				e = r.reconcileSourcePolicies(db, false)
			}
			var subs []taskqueue.MCPEventSubscription
			if e == nil && settings.Enabled && recovered {
				subs, e = db.MCPEventRunnable()
			}
			desired := map[string]taskqueue.MCPEventSubscription{}
			if e == nil {
				for _, sub := range subs {
					desired[sub.ID] = sub
				}
			}
			for id, w := range active {
				select {
				case <-w.done:
					delete(active, id)
				default:
				}
				sub, ok := desired[id]
				if !ok || w.revision != sub.Revision || w.epoch != settings.Epoch {
					w.cancel()
					continue
				}
				// A quiet stream may not heartbeat for minutes. Persist policy
				// changes independently of the next remote notification.
				if f := r.changedBinding(db, sub); f != nil {
					if db.MCPEventReaderState(sub, f.state, f.reason, "", "", true) == nil {
						w.cancel()
					}
				}
			}
			// The enable transaction reserves the account and shared upstream
			// limits. Canceled workers can briefly overlap a configuration change.
			for _, sub := range subs {
				if _, ok := active[sub.ID]; ok || len(active) >= taskqueue.MCPEventMaxReaders {
					continue
				}
				ctx, cancel := context.WithCancel(r.ctx)
				w := &eventWorker{sub.Revision, settings.Epoch, cancel, make(chan struct{})}
				active[sub.ID] = w
				go func() { defer close(w.done); defer cancel(); r.serve(ctx, db, sub) }()
			}
		}
		select {
		case <-r.ctx.Done():
			return
		case <-r.changed:
		case <-tick.C:
		}
	}
}

func (r *mcpEventRuntime) changedBinding(db *taskqueue.Store, sub taskqueue.MCPEventSubscription) *eventFailure {
	g, e := db.MCPEventGrant(sub.GrantID)
	if e != nil {
		return nil
	}
	owner, e := r.s.grantOwner(g)
	if errors.Is(e, ErrNotFound) {
		return &eventFailure{state: "requires_auth", reason: "owner_changed"}
	}
	if e != nil {
		return nil
	}
	// Source lifecycle changes are persisted for the whole grant, including
	// idle subscriptions. A single worker must not discard its listening intent.
	_, _, e = r.s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID)
	if errors.Is(e, ErrNotFound) || errors.Is(e, taskqueue.ErrNotFound) || errors.Is(e, taskqueue.ErrConflict) {
		return &eventFailure{state: "paused_version", reason: "target_unavailable"}
	}
	return nil
}

type eventFailure struct {
	state, reason, eventID string
	// detail says what exactly failed, for the account and the container log.
	detail string
	pause  bool
	delay  time.Duration
}

func (e *eventFailure) Error() string { return e.reason }
func eventBlocked(state, reason, id string) error {
	return &eventFailure{state: state, reason: reason, eventID: id, pause: true}
}

// eventBlockedBecause pauses like eventBlocked and says what failed.
func eventBlockedBecause(state, reason, id string, err error) error {
	return &eventFailure{state: state, reason: reason, eventID: id, pause: true, detail: eventErrorDetail(err)}
}

// Pogo itself failed while taking in a frame: reading or writing its records,
// preparing the workflow run, or admitting it. Reconnecting cannot help, so it
// is never reported as a lost connection, and an occurrence that keeps failing
// pauses the binding on it rather than being fetched again and again.
type eventLocalError struct {
	reason   string
	eventID  string
	hasEvent bool
	err      error
}

func (e *eventLocalError) Error() string { return e.reason + ": " + e.err.Error() }
func (e *eventLocalError) Unwrap() error { return e.err }

func eventLocal(reason string, err error) error {
	var f *eventFailure
	var local *eventLocalError
	if err == nil || errors.As(err, &f) || errors.As(err, &local) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &eventLocalError{reason: reason, err: err}
}

func eventLocalAt(reason, eventID string, err error) error {
	e := eventLocal(reason, err)
	var local *eventLocalError
	if errors.As(e, &local) && !local.hasEvent {
		local.eventID, local.hasEvent = eventID, true
	}
	return e
}

const (
	maxConsecutiveMCPEventUnauthorized = 3
	// One occurrence that cannot be taken in this many times in a row pauses the
	// binding on it. The account sees why, and can skip it or resume to retry.
	maxConsecutiveMCPEventFailures = 5
	// A stream that stayed up this long was healthy even without a frame.
	eventHealthyStream = 30 * time.Second
	// Without Retry-After, a full upstream is not asked again sooner than this.
	eventRemoteQuotaWait = 5
)

// eventRetryBase is the backoff unit. Tests shorten it in their Pogo process.
var eventRetryBase = time.Second

func classifyEventError(err error, previousUnauthorized int) *eventFailure {
	f := classifyEventErrorKind(err, previousUnauthorized)
	if f.detail == "" {
		f.detail = eventErrorDetail(err)
	}
	return f
}

func classifyEventErrorKind(err error, previousUnauthorized int) *eventFailure {
	var f *eventFailure
	if errors.As(err, &f) {
		return f
	}
	var local *eventLocalError
	if errors.As(err, &local) {
		return &eventFailure{state: "reconnecting", reason: local.reason, eventID: local.eventID}
	}
	out := &eventFailure{state: "reconnecting", reason: "connection_lost"}
	var httpErr *mcpclient.EventHTTPError
	if errors.As(err, &httpErr) {
		out.delay = httpErr.RetryAfter
		switch {
		case httpErr.StatusCode >= 500 && httpErr.StatusCode < 600:
			out.reason = "upstream_unavailable"
		case httpErr.StatusCode == 404 || httpErr.StatusCode == 410:
			// The endpoint itself may be temporarily unregistered by a proxy.
			// Only a successful catalog listing proves that an event was removed.
			out.reason, out.delay = "upstream_not_found", max(out.delay, 30*time.Second)
		case httpErr.StatusCode == 401:
			out.reason = "unauthorized"
			if previousUnauthorized+1 >= maxConsecutiveMCPEventUnauthorized {
				out.state, out.pause = "requires_auth", true
			}
		case httpErr.StatusCode == 403:
			out.state, out.reason, out.pause = "requires_auth", "forbidden", true
		case httpErr.StatusCode == 429:
			out.state, out.reason = "backpressure", "remote_quota"
		case httpErr.StatusCode == 400:
			out.reason = "recheck_descriptor"
		}
		if httpErr.StatusCode != 400 || httpErr.RPC == nil {
			return out
		}
	}
	var rpc *mcpclient.EventRPCError
	switch {
	case errors.Is(err, errEventSource), errors.Is(err, ErrNotFound):
		out.state, out.reason, out.pause = "requires_auth", "source_or_owner_changed", true
	case errors.As(err, &rpc):
		switch rpc.Code {
		case -32024:
			out.state, out.reason, out.pause = "requires_auth", "forbidden", true
		case -32602:
			out.state, out.reason, out.pause = "invalid_binding", "invalid_arguments", true
		case -32025:
			out.state, out.reason = "backpressure", "remote_quota"
		case -32020:
			out.reason = "header_mismatch"
		case -32023, -32026, -32601:
			out.reason = "recheck_descriptor"
		case -32603:
			out.reason = "upstream_internal_error"
		default:
			if rpc.Code >= -32099 && rpc.Code <= -32000 {
				out.reason = "upstream_server_error"
			} else {
				out.reason = "remote_termination"
			}
		}
	case errors.Is(err, mcpclient.ErrEventsUnsupported):
		out.state, out.reason, out.pause = "unsupported", "push_unsupported", true
	case errors.Is(err, mcpclient.ErrEventContentType):
		out.reason = "unexpected_content_type"
	case errors.Is(err, mcpclient.ErrEventProtocol):
		out.reason = "invalid_protocol_frame"
	}
	return out
}

var (
	eventDetailURL  = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`)
	eventDetailPath = regexp.MustCompile(`(?:^|[\s"'(=])(/[^\s"'():]+(?:/[^\s"'():]+)+)`)
	eventDetailAddr = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
)

// eventErrorDetail is what the account and the container log are told about a
// failure. It never carries the upstream's own error text (that can hold
// arguments, addresses or credentials), nor local paths or network addresses.
func eventErrorDetail(err error) string {
	var f *eventFailure
	var local *eventLocalError
	var httpErr *mcpclient.EventHTTPError
	var rpc *mcpclient.EventRPCError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &local):
		return scrubEventDetail(strings.TrimPrefix(local.err.Error(), taskqueue.ErrConflict.Error()+": "))
	case errors.As(err, &f):
		return f.detail
	case errors.As(err, &httpErr):
		s := fmt.Sprintf("HTTP %d", httpErr.StatusCode)
		if httpErr.RPC != nil {
			s += fmt.Sprintf(" · RPC %d", httpErr.RPC.Code)
		}
		if httpErr.RetryAfter > 0 {
			s += " · Retry-After " + httpErr.RetryAfter.Round(time.Second).String()
		}
		return s
	case errors.As(err, &rpc):
		return fmt.Sprintf("RPC %d", rpc.Code)
	}
	if cause := mcpclient.TransportCause(err); cause != "" {
		return cause
	}
	return scrubEventDetail(err.Error())
}

func scrubEventDetail(s string) string {
	s = eventDetailURL.ReplaceAllString(s, "<url>")
	s = eventDetailPath.ReplaceAllStringFunc(s, func(m string) string {
		at := strings.IndexByte(m, '/')
		return m[:at] + "…/" + path.Base(m[at:])
	})
	s = eventDetailAddr.ReplaceAllString(s, "<addr>")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

// The backoff counts unsuccessful connections, and only a healthy stream ends
// it: one that delivered a heartbeat or took in an event, or stayed up a while.
// An accepted stream that fails at once must not be dialed again every second,
// because the upstream may hold each abandoned stream until its next write.
// Only consecutive HTTP 401s consume the credential retry allowance; any
// committed checkpoint proves the credentials and resets it.
type eventRetryState struct {
	attempt, unauthorized int
	failedEvent           string
	eventFailures         int
}

func (s *eventRetryState) failure(err error, committed, healthy, took bool) *eventFailure {
	if committed {
		s.unauthorized = 0
	}
	if healthy {
		s.attempt = 0
	}
	if took {
		s.failedEvent, s.eventFailures = "", 0
	}
	f := classifyEventError(err, s.unauthorized)
	if f.reason == "unauthorized" {
		s.unauthorized++
	} else {
		s.unauthorized = 0
	}
	var local *eventLocalError
	if !errors.As(err, &local) || !local.hasEvent {
		return f
	}
	if s.eventFailures > 0 && s.failedEvent == local.eventID {
		s.eventFailures++
	} else {
		s.failedEvent, s.eventFailures = local.eventID, 1
	}
	if s.eventFailures >= maxConsecutiveMCPEventFailures {
		f.state, f.eventID, f.pause = "blocked_mapping", local.eventID, true
	}
	return f
}

func (s *eventRetryState) delay(f *eventFailure) time.Duration {
	span := eventRetryBase << s.attempt
	d := max(eventRetryBase/4, time.Duration(rand.Int64N(int64(span))), f.delay)
	// The same occurrence is retried after at least 1, 2, 4, 8 units, so a
	// short local fault (a locked database, a full disk being cleared) passes
	// before the binding pauses on it.
	if s.eventFailures > 0 && strings.HasPrefix(f.reason, "local_") {
		d = max(d, eventRetryBase<<min(s.eventFailures-1, 5))
	}
	if f.state == "backpressure" {
		floor := eventRetryBase
		if f.reason == "remote_quota" {
			floor = eventRemoteQuotaWait * eventRetryBase
		}
		d = max(floor, d)
	}
	s.attempt = min(s.attempt+1, 5)
	return d
}

// One container log line per binding when what goes wrong changes, otherwise at
// most one a minute that says how often it repeated, so a loop cannot flood it.
type eventLogLimiter struct {
	last     string
	at       time.Time
	repeated int
}

func (l *eventLogLimiter) failure(sub taskqueue.MCPEventSubscription, f *eventFailure) {
	key := f.state + "\x00" + f.reason + "\x00" + f.detail
	if key == l.last && !f.pause && time.Since(l.at) < time.Minute {
		l.repeated++
		return
	}
	again := ""
	if key == l.last && l.repeated > 0 {
		again = fmt.Sprintf(" (also %d more times since the last line)", l.repeated)
	}
	paused := ""
	if f.pause {
		paused = ", paused"
	}
	log.Printf("mcp events: binding %s %q: %s/%s%s: %q%s", sub.ID, sub.EventName, f.state, f.reason, paused, f.detail, again)
	l.last, l.at, l.repeated = key, time.Now(), 0
}

// What a stream did before it ended. committed comes from the checkpoint.
type eventProgress struct {
	beat, took bool
}

func (r *mcpEventRuntime) serve(ctx context.Context, db *taskqueue.Store, desired taskqueue.MCPEventSubscription) {
	var retry eventRetryState
	var said eventLogLimiter
	for ctx.Err() == nil {
		sub, err := db.MCPBeginEventReader(desired.ID)
		if err != nil {
			return
		}
		checkpoint := sub.CheckpointRevision
		started := time.Now()
		var progress eventProgress
		err = r.read(ctx, db, &sub, &progress)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("stream ended")
		}
		// read only replaces sub with the result of a committed transaction.
		healthy := progress.beat || progress.took || time.Since(started) >= eventHealthyStream
		f := retry.failure(err, sub.CheckpointRevision > checkpoint, healthy, progress.took)
		said.failure(sub, f)
		if e := db.MCPEventReaderState(sub, f.state, f.reason, f.eventID, f.detail, f.pause); e != nil || f.pause {
			return
		}
		if f.reason == "local_queue_high_water" {
			for ctx.Err() == nil {
				n, e := db.MCPEventPending(sub.OwnerID, sub.AccountID)
				if e == nil && n < 32 {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
		timer := time.NewTimer(retry.delay(f))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (r *mcpEventRuntime) open(ctx context.Context, g taskqueue.MCPEventGrant) (*mcpclient.EventsClient, mcpEventOwner, error) {
	db, e := r.s.mgr.taskRuns.database(false)
	if e != nil || db == nil {
		return nil, mcpEventOwner{}, errEventSource
	}
	settings, e := db.MCPEventSettings()
	if e != nil {
		return nil, mcpEventOwner{}, e
	}
	if !settings.Enabled {
		return nil, mcpEventOwner{}, errEventSource
	}
	g, e = db.MCPEventGrant(g.ID)
	if e != nil || g.Revoked || g.SourceDisabled {
		return nil, mcpEventOwner{}, errEventSource
	}
	owner, e := r.s.grantOwner(g)
	if e != nil {
		return nil, owner, e
	}
	cfg, fp, e := r.s.resolveEventSource(owner, g)
	if e != nil {
		if errors.Is(e, errEventSource) {
			_ = r.reconcileSources()
		}
		return nil, owner, e
	}
	if fp != g.SourceFingerprint || !cfg.IsEnabled() {
		_ = r.reconcileSources()
		return nil, owner, errEventSource
	}
	if cfg.Command != "" {
		// Stdio inherits only an operator-controlled working directory; neither
		// session uploads nor account-authored executable files live under it.
		root, err := os.OpenRoot(r.s.mgr.cfg.SessionDir)
		if err != nil {
			return nil, owner, err
		}
		defer root.Close()
		rel, err := filepath.Rel(r.s.mgr.cfg.SessionDir, cfg.Cwd)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, owner, errEventSource
		}
		if err = root.MkdirAll(rel, 0700); err != nil {
			return nil, owner, err
		}
	}
	c, e := mcpclient.NewEventsClient(ctx, cfg)
	return c, owner, e
}
func (r *mcpEventRuntime) catalog(ctx context.Context, g taskqueue.MCPEventGrant) ([]mcpclient.EventDescriptor, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	op := &eventCatalogRequest{g.ID, g.AccountID, cancel}
	r.policyMu.Lock()
	if r.ctx.Err() != nil {
		r.policyMu.Unlock()
		return nil, r.ctx.Err()
	}
	r.catalogs[op] = struct{}{}
	r.policyMu.Unlock()
	defer func() {
		r.policyMu.Lock()
		delete(r.catalogs, op)
		r.policyMu.Unlock()
	}()
	c, _, e := r.open(ctx, g)
	if e != nil {
		return nil, e
	}
	defer c.Close()
	if e = c.Discover(ctx); e != nil {
		return nil, e
	}
	return c.List(ctx)
}
func eventArguments(raw json.RawMessage) (map[string]any, error) {
	v := map[string]any{}
	if len(raw) == 0 {
		return v, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if e := dec.Decode(&v); e != nil {
		return nil, e
	}
	if v == nil {
		return nil, errors.New("订阅参数必须为对象")
	}
	return v, nil
}
func (r *mcpEventRuntime) read(ctx context.Context, db *taskqueue.Store, sub *taskqueue.MCPEventSubscription, progress *eventProgress) error {
	g, e := db.MCPEventGrant(sub.GrantID)
	if e != nil {
		return e
	}
	c, owner, e := r.open(ctx, g)
	if e != nil {
		return e
	}
	defer c.Close()
	if _, _, e = r.s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID); e != nil {
		if !errors.Is(e, ErrNotFound) && !errors.Is(e, taskqueue.ErrNotFound) && !errors.Is(e, taskqueue.ErrConflict) {
			return e
		}
		if errors.Is(e, errEventVersionMoved) {
			return eventBlocked("paused_version", "workflow_version_changed", "")
		}
		return eventBlocked("paused_version", "target_unavailable", "")
	}
	args, e := eventArguments(sub.Arguments)
	if e != nil {
		return eventBlocked("invalid_binding", "invalid_arguments", "")
	}
	discover, cancel := context.WithTimeout(ctx, 30*time.Second)
	e = c.Discover(discover)
	var catalog []mcpclient.EventDescriptor
	if e == nil {
		catalog, e = c.List(discover)
	}
	cancel()
	if e != nil {
		return e
	}
	for _, desc := range catalog {
		if desc.Name != sub.EventName {
			continue
		}
		if !slices.Contains(desc.Delivery, "push") {
			return mcpclient.ErrEventsUnsupported
		}
		if err := desc.ValidateArguments(args); err != nil {
			return eventBlocked("invalid_binding", "arguments_changed", "")
		}
		capacity := r.sourceCapacity(g.SourceName)
		return c.Stream(ctx, desc, args, sub.Cursor, func(f mcpclient.EventFrame) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			owner, e = r.s.grantOwner(g)
			if e != nil {
				return errEventSource
			}
			cfg, fp, e := r.s.resolveEventSource(owner, g)
			if e != nil {
				if errors.Is(e, errEventSource) {
					_ = r.reconcileSources()
				}
				return e
			}
			if fp != g.SourceFingerprint || !cfg.IsEnabled() {
				_ = r.reconcileSources()
				return errEventSource
			}
			switch f.Kind {
			case "active", "heartbeat":
				next, e := db.MCPEventCheckpoint(*sub, f.Cursor, f.Kind, f.Truncated)
				if e != nil {
					return eventLocal("local_store_failed", e)
				}
				*sub = next
				if !sub.Enabled {
					return taskqueue.ErrConflict
				}
				if f.Kind == "heartbeat" {
					progress.beat = true
				}
			case "error":
				return db.MCPEventReaderState(*sub, "stream_error", "remote_event_error", "", eventErrorDetail(f.RPCError), false)
			case "terminated":
				return nil
			case "event":
				actual := desc
				if f.Descriptor != nil {
					actual = *f.Descriptor
				}
				took, e := r.accept(ctx, db, owner, sub, actual, f, capacity)
				if e != nil {
					return e
				}
				// Only a newly admitted occurrence shows that the binding
				// works. One it already holds a receipt for (admitted before,
				// or skipped, which leaves the cursor where it was) arrives
				// again after every reconnect, and must reset neither the
				// backoff nor the count of failures on the occurrence after it.
				progress.took = progress.took || took
			}
			return nil
		})
	}
	return eventBlocked("invalid_binding", "event_removed", "")
}
func (r *mcpEventRuntime) accept(ctx context.Context, db *taskqueue.Store, owner mcpEventOwner, sub *taskqueue.MCPEventSubscription, desc mcpclient.EventDescriptor, f mcpclient.EventFrame, capacity *rate.Limiter) (bool, error) {
	_, err := db.MCPEventReceipt(sub.ID, f.EventID)
	if err == nil {
		next, _, _, e := db.AWAdmitMCPEvent(*sub, f.EventID, f.Cursor, nil)
		if e != nil {
			return false, eventLocalAt("local_store_failed", f.EventID, e)
		}
		*sub = next
		if !sub.Enabled {
			return false, taskqueue.ErrConflict
		}
		return false, nil
	}
	if !errors.Is(err, taskqueue.ErrNotFound) {
		return false, eventLocalAt("local_store_failed", f.EventID, err)
	}
	if !capacity.Allow() {
		return false, &eventFailure{state: "backpressure", reason: "local_source_rate", delay: time.Second}
	}
	if err = desc.ValidatePayload(f.Data); err != nil {
		return false, eventBlocked("blocked_mapping", "payload_schema", f.EventID)
	}
	if active, _ := r.s.mgr.releaseMaintenance(); active {
		return false, &eventFailure{state: "backpressure", reason: "maintenance"}
	}
	n, e := db.MCPEventPending(owner.OwnerID, owner.AccountID)
	if e != nil {
		return false, eventLocalAt("local_store_failed", f.EventID, e)
	}
	if n >= 64 {
		return false, &eventFailure{state: "backpressure", reason: "local_queue_high_water", delay: 2 * time.Second}
	}
	a, d, e := r.s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID)
	if e != nil {
		if !errors.Is(e, ErrNotFound) && !errors.Is(e, taskqueue.ErrNotFound) && !errors.Is(e, taskqueue.ErrConflict) {
			return false, eventLocalAt("local_prepare_failed", f.EventID, e)
		}
		if errors.Is(e, errEventVersionMoved) {
			return false, eventBlocked("paused_version", "workflow_version_changed", f.EventID)
		}
		return false, eventBlocked("paused_version", "target_unavailable", f.EventID)
	}
	inputs, e := mapMCPEventInputs(d, sub.Mapping, f)
	if e != nil {
		return false, eventBlocked("blocked_mapping", eventMappingFailureReason(e), f.EventID)
	}
	run, e := r.prepare(ctx, db, *sub, owner, a, d, inputs)
	if e != nil {
		// A step resource the Agent cannot provide fails every occurrence
		// alike until the workflow or the Agent changes: pause the binding on
		// its version and say which step, instead of retrying this occurrence.
		var resource *awResourceError
		if errors.As(e, &resource) {
			return false, eventBlockedBecause("paused_version", "resources_unavailable", f.EventID, e)
		}
		return false, eventLocalAt("local_prepare_failed", f.EventID, e)
	}
	// Resource freezing may outlive a policy edit. The store fences the
	// binding and workflow version again inside the admission transaction.
	if e = ctx.Err(); e != nil {
		r.cleanStage(db, owner, *sub, run.ID, run.Workspace)
		return false, e
	}
	current, _, e := r.s.eventTarget(owner, sub.AgentID, sub.WorkflowID, sub.VersionID)
	if e != nil {
		r.cleanStage(db, owner, *sub, run.ID, run.Workspace)
		return false, eventLocalAt("local_prepare_failed", f.EventID, e)
	}
	if !r.s.mgr.matchesAgentWorkflowFingerprint(current, owner.Scope, run.AgentFingerprint) {
		r.cleanStage(db, owner, *sub, run.ID, run.Workspace)
		return false, eventBlocked("paused_version", "agent_changed", f.EventID)
	}
	next, _, reused, e := db.AWAdmitMCPEvent(*sub, f.EventID, f.Cursor, &run)
	if e != nil {
		// Commit outcomes can be ambiguous. Absence from the private staging
		// table is the atomic evidence that the run and its directory were adopted.
		r.cleanStage(db, owner, *sub, run.ID, run.Workspace)
		return false, eventLocalAt("local_admit_failed", f.EventID, e)
	}
	*sub = next
	if reused {
		r.cleanStage(db, owner, *sub, run.ID, run.Workspace)
	} else {
		_ = os.Remove(r.witness(run.ID))
		log.Printf("mcp events: binding %s %q took in an event as workflow run %s", sub.ID, sub.EventName, run.ID)
	}
	r.s.mgr.taskRuns.wake()
	if !sub.Enabled {
		return !reused, taskqueue.ErrConflict
	}
	return !reused, nil
}

func syncEventDir(path string) error {
	dir, e := os.Open(path)
	if e != nil {
		return e
	}
	defer dir.Close()
	return syncEventDirectoryHandle(dir)
}

// A removed or replaced configured source must not regain the previous grant
// merely because a later edit happens to reuse its name or URL.
func (r *mcpEventRuntime) reconcileSources() error {
	db, e := r.s.mgr.taskRuns.database(false)
	if e != nil || db == nil {
		return e
	}
	e = r.reconcileSourcePolicies(db, false)
	r.wake()
	return e
}

// Old seals included presentation headers. Verify them against the live
// pre-edit configuration before the operator replaces that evidence.
func (r *mcpEventRuntime) prepareSourceEdit() error {
	db, e := r.s.mgr.taskRuns.database(false)
	if e != nil || db == nil {
		return e
	}
	return r.reconcileSourcePolicies(db, true)
}

func (r *mcpEventRuntime) reconcileSourcePolicies(db *taskqueue.Store, upgradeOnly bool) error {
	r.sourceMu.Lock()
	defer r.sourceMu.Unlock()
	grants, e := db.MCPEventGrants("", "")
	if e != nil {
		return e
	}
	for _, g := range grants {
		if g.Revoked || (upgradeOnly && strings.HasPrefix(g.SourceFingerprint, "http-v2:")) {
			continue
		}
		o, err := r.s.grantOwner(g)
		if err != nil && upgradeOnly {
			continue
		}
		if errors.Is(err, ErrNotFound) {
			if err = db.MCPRevokeEventGrant(g.ID, "owner_changed"); err != nil {
				return err
			}
			r.cancelCatalogs(g.ID, "")
			continue
		}
		if err != nil {
			return err
		}
		cfg, fp, legacy, e := r.s.eventSourceIdentity(o, g)
		if legacy {
			if e = db.MCPUpgradeEventHTTPFingerprint(g.ID, g.SourceFingerprint, fp); e != nil {
				return e
			}
			g.SourceFingerprint = fp
		}
		if upgradeOnly {
			continue
		}
		if errors.Is(e, errEventSource) || e == nil && fp != g.SourceFingerprint {
			if err = db.MCPInvalidateEventSource(g.ID); err != nil {
				return err
			}
			r.cancelCatalogs(g.ID, "")
			continue
		}
		if e != nil {
			return e
		}
		if !cfg.IsEnabled() != g.SourceDisabled {
			if err = db.MCPSetEventSourceDisabled(g.ID, !cfg.IsEnabled()); err != nil {
				return err
			}
			if !cfg.IsEnabled() {
				r.cancelCatalogs(g.ID, "")
			}
		}
	}
	return nil
}
