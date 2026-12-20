package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// A run on a server has no person holding it open, so something has to decide
// that it is over when it will not decide so itself. Until 2026-11 that was one
// number: thirty minutes of wall clock, after which the run was cancelled
// whatever it was doing. It ended runs that were working — at the default turn
// limit a run would have needed to average six seconds a turn to finish — and it
// was no quicker on runs that were stuck, which sat for the same thirty minutes.
//
// The question is now asked the way it should be: is anything happening?
//
//   - RunIdleTimeout ends a run that has shown no sign of life for that long.
//     A sign of life is any event of the run itself — a token, a thinking
//     fragment, a tool starting, printing or finishing, a retry being
//     announced — or the model's stream delivering bytes, keep-alive lines
//     included, which is the one thing a run does that makes no event.
//     Time spent waiting on a person is not silence: while an approval, a
//     question or a lent result is pending, the clock does not run, and it
//     starts afresh when the wait ends.
//   - RunTimeout stays as a ceiling, four times higher than before. It is plain
//     wall clock and nothing pauses it, on purpose: it is what ends the cases
//     the idle rule cannot see, such as an approval card someone opened for
//     editing and walked away from.
const (
	// DefaultRunIdleTimeout is fifteen minutes: the longest a healthy run is
	// silent, plus half as much again. That longest silence is ten minutes — a
	// command the model gave the full tools.MaxBashTimeout that prints nothing,
	// or a delegated task at tools.DefaultSubagentTimeout — and everything on
	// the model side is shorter: a stream may go quiet for five minutes before
	// the client gives up on it, a provider may ask for a five-minute wait, and
	// each of those ends in a retry event that is itself a sign of life.
	// (Codex calls a turn stalled after five minutes without an event, but its
	// commands hand control back after ten seconds; pogo's may not.)
	// TestRunIdleTimeoutOutlastsEveryQuietStretch holds the constants to this.
	DefaultRunIdleTimeout = 15 * time.Minute

	// reviewBudgetCap keeps the approval budget of one batch where it was when
	// the run timeout was thirty minutes: see reviewBudget.
	reviewBudgetCap = 15 * time.Minute
)

// LongestQuietStretch is the longest a healthy run goes without an event: a
// command given the longest timeout a model may ask for, or a delegated task.
// A run idle timeout no longer than this stops runs that are working.
func LongestQuietStretch() time.Duration {
	return max(tools.MaxBashTimeout, tools.DefaultSubagentTimeout)
}

// reviewBudget is how long one batch of tool calls may spend waiting for
// approvals before the rest are refused unreviewed (agent.Config.ReviewBudget).
//
// It was half the run, which at thirty minutes meant fifteen: three unanswered
// approval cards in a row, and then the model is told the reviewer is not
// there. A longer run does not make a person who is not answering any more
// present, so the budget stops growing with it at that same quarter of an hour.
func reviewBudget(runTimeout time.Duration) time.Duration {
	return min(runTimeout/2, reviewBudgetCap)
}

// ceilingWatched reports a run whose time limit watchRun keeps, leaving out
// the time it waits for a person: a conversation someone is in, while the idle
// watch that does the counting is on.
func (s *Session) ceilingWatched() bool {
	return s.gate != nil && s.gate.attended && s.mgr.cfg.RunIdleTimeout > 0
}

// reviewBudget is this session's: none where a person is in the conversation,
// whose cards wait for them (WebGate.Attend).
func (s *Session) reviewBudget() time.Duration {
	if s.gate != nil && s.gate.attended {
		return 0
	}
	return reviewBudget(s.mgr.cfg.RunTimeout)
}

// Why this server stopped a run, as Event.AbortReason carries it.
const (
	abortIdle      = "idle"
	abortTimeLimit = "time_limit"
	// abortRestart: the server was stopping (a release replacing it). The run
	// did not fail and nobody stopped it; the person goes on from where it was.
	abortRestart = "restart"
)

var (
	errRunIdle      = errors.New("the run showed no activity for its idle timeout")
	errRunTimeLimit = errors.New("the run reached its time limit")
	// errServerStopping is the cause of a run stopped because the server is
	// stopping: what was waiting for a person is left waiting on disk, to be
	// taken up after the restart (WebGate.Review, Session.finish).
	errServerStopping = errors.New("the server is stopping")
)

// stoppingServer reports a context whose run was stopped because the server
// is stopping.
func stoppingServer(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errServerStopping)
}

// runStop is what the watchdog decided, kept for the run's closing event: the
// loop only knows its context was cancelled, and reports that as "aborted".
type runStop struct {
	reason  string
	message string
}

// runActivity reports whether an event shows a run moving.
//
// Written as the events that do not, because the two ways of getting this
// wrong are not equal. Counting chatter as activity keeps a stuck run until
// its ceiling; failing to count real progress stops a run that was working.
// So an event type nobody listed counts.
//
// What is listed is what happens around a run without being part of it: who
// is watching, what the room is saying, what a background command or a
// background delegation is printing — a job that prints a line a second must
// not keep alive the run that started it and then hung. A website or a service
// of the conversation is such a job: its record is told after every health
// round, and a build of its next version as it goes along, whoever asked for it.
func runActivity(t EventType) bool {
	switch t {
	case EvSnapshot, EvPresence, EvRoomMessage, EvRoomChanged, EvAssistantWork,
		EvInboxUpdated, EvFollowups, EvShortcutsChanged, EvAttachmentUploaded, EvBrowserDownloads,
		EvShellTaskStart, EvShellTaskOutput, EvShellTaskEnd,
		EvSubagentStart, EvSubagentFrame, EvSubagentEnd,
		EvWebServiceChanged, EvWebServiceBuildChanged:
		return false
	}
	return true
}

// alive records a sign of life that is not an event: the model's stream is
// delivering bytes (llm.Options.OnAlive). Without it the watchdog would
// contradict the client underneath it. The client keeps a stream that sends
// only keep-alive lines, because a model can think behind them for a long
// time; a run that shows no event for the same stretch is that model
// thinking, not a run that has stopped. The same goes for a reply the client
// buffers until it is complete, which reaches the page in one piece at the end.
func (h *Hub) alive() {
	h.mu.Lock()
	h.lastActivity = time.Now()
	h.mu.Unlock()
}

// runQuiet reports how long ago the run last showed a sign of life, and
// whether it is waiting on a person at this moment.
func (h *Hub) runQuiet(now time.Time) (quiet time.Duration, waiting bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	waiting = len(h.live.PendingGates) > 0 || len(h.lentWaits) > 0
	for _, input := range h.live.PendingUserInputs {
		// An asynchronous question does not hold the run: the model has moved on
		// and the answer arrives as a later message.
		if !input.Async {
			waiting = true
		}
	}
	return now.Sub(h.lastActivity), waiting
}

// watchRun stops a run that has gone quiet. It returns when the run's context
// ends, however that happens.
//
// The clock is read, not driven: the hub stamps every sign of life as it is
// published, and this looks at the stamp a few times per timeout. The cost of
// polling is a stop that comes up to one tick late, which at fifteen minutes is
// five seconds nobody will miss.
//
// ceiling, when positive, is the run's time limit for a conversation a person
// is in (ceilingWatched): the run's own time, not counting the time it spent
// waiting for that person at a card or a question.
func (s *Session) watchRun(ctx context.Context, run *activeRun, idle, ceiling time.Duration, stop context.CancelCauseFunc) {
	if idle <= 0 {
		return
	}
	started := time.Now()
	every := min(max(idle/20, 10*time.Millisecond), 5*time.Second)
	if ceiling > 0 {
		every = min(every, max(ceiling/20, 10*time.Millisecond))
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var waited time.Duration
	last := started
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			quiet, waiting := s.hub.runQuiet(now)
			if waiting {
				waited += now.Sub(last)
			}
			last = now
			if ceiling > 0 && now.Sub(started)-waited >= ceiling {
				run.halt(abortTimeLimit, ceiling, stop, errRunTimeLimit)
				return
			}
			if waiting {
				continue
			}
			// The run cannot have been quiet since before it began: whatever the
			// hub last saw then belonged to an earlier run.
			if sinceStart := now.Sub(started); quiet > sinceStart {
				quiet = sinceStart
			}
			if quiet >= idle {
				run.halt(abortIdle, idle, stop, errRunIdle)
				return
			}
		}
	}
}

// stoppedBy reports a run this server stopped for that reason.
func (r *activeRun) stoppedBy(reason string) bool {
	stop := r.stopped.Load()
	return stop != nil && stop.reason == reason
}

// halt records why the run is being stopped and cancels it. The first reason
// wins; a run is stopped once.
func (r *activeRun) halt(reason string, limit time.Duration, stop context.CancelCauseFunc, cause error) {
	r.stopped.CompareAndSwap(nil, &runStop{reason: reason, message: runStopMessage(reason, limit)})
	stop(cause)
}

// runStopMessage is the sentence a person reads. The interface strings of this
// package are Chinese; a page that wants another language has AbortReason.
func runStopMessage(reason string, limit time.Duration) string {
	switch reason {
	case abortIdle:
		return fmt.Sprintf("这次运行已连续 %s没有任何进展，已停止。发一条消息可以让它接着做。", spokenDuration(limit))
	case abortTimeLimit:
		return fmt.Sprintf("这次运行已达到 %s的时长上限，已停止。发一条消息可以让它接着做。", spokenDuration(limit))
	case abortRestart:
		return restartMessage
	}
	return ""
}

// restartMessage says why a run stopped when the server did: on the run's
// closing event, and again after the restart (keepRunState).
const restartMessage = "服务重启打断了这次运行。点“继续”可以接着做。"

// spokenDuration writes a limit the way the rest of the interface writes time:
// whole units, no decimals, the largest unit that divides it evenly.
func spokenDuration(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d 小时", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d 分钟", d/time.Minute)
	case d >= time.Second:
		return fmt.Sprintf("%d 秒", d.Round(time.Second)/time.Second)
	}
	return "不到 1 秒"
}

// stopReason decorates the closing event of a run this server stopped. The
// loop reported a cancelled context, which is all it could know; why it was
// cancelled is said here, once, where a page and a reload will both find it.
func (r *activeRun) stopReason(e *Event) {
	if r == nil || e.Type != EvRunEnd || e.EndReason != string(agent.EndAborted) {
		return
	}
	if stop := r.stopped.Load(); stop != nil {
		e.AbortReason = stop.reason
		if e.Error == "" {
			e.Error = stop.message
		}
	}
}
