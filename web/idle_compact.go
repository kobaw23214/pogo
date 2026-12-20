package web

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/yosukeno/pogo/agent"
)

// Compaction in the gap after a run.
//
// Automatic compaction used to have one moment: the next message. The check
// sits at the top of the run that message starts (startPreparedInput), so the
// message that crossed the threshold waited for a whole summarising call
// before anything happened. Nothing is wrong with that moment — no run is in
// flight, so the transcript's bookkeeping is the simple kind — except that it
// is the one moment a person is waiting.
//
// The moment before it is free. A run has just ended, the session is idle, the
// provider's cache for this conversation is still warm, and the person is
// reading the answer. Compacting then is the same operation at the same kind
// of boundary, and by the time they have typed the next message it is usually
// over.
//
// # When
//
// After a run that completed (not one that was stopped or failed), when
// nothing queued is about to start, the threshold is crossed, the breaker
// allows it — and someone is watching. A scheduled job or a conversation
// another Agent was handed has nobody waiting on its next message, so the
// summarising call would be spent for nothing; those keep the check before
// the run. Watching means a page's live stream was connected at some moment
// since the run began: observers over MCP and the HTML preview do not count,
// and neither does a page that left before the run started.
//
// # At most once
//
// Between two requests to the model there is at most one compaction. An
// attempt here, whether it replaced the context or not, is remembered by the
// length of the conversation it left; the check before the next run does not
// try again while the conversation is still that long. So a compaction that
// failed here does not make the next message wait for a second failure, and
// one that succeeded and left the conversation over the threshold anyway is
// not followed by another.
//
// # What arrives meanwhile
//
// A message sent while this runs waits for what is left of it, not for a
// compaction of its own: a queued message stays queued and is started when the
// compaction ends, and a message that starts a run directly waits in
// startPreparedInput instead of being refused. Only this compaction is waited
// out. A compaction a person asked for, and the reservation an MCP observer
// borrows, still refuse a new run as they always did.
//
// # Stopping it
//
// The stop button reaches it (Session.Cancel). A compaction someone stopped is
// not a failure of compaction and does not count toward the breaker; and, as
// when a run is stopped, what is queued goes back to waiting for a click.
// Every other failure counts with the failures of the check before a run:
// three in a row turn automatic compaction off for the session.
type idleCompaction struct {
	// streams is how many page streams are connected now.
	streams int
	// watched is whether one has been connected at any moment since the
	// current run began — or, between runs, since the last one began.
	watched bool
	// running is set while the compaction holding the session is this one.
	running bool
	// stopped is set by Cancel when it cancels a compaction, and cleared when
	// the next one takes the session. Whoever started the compaction reads it
	// once the compaction has returned: this one, and the check before a run
	// (startPreparedInput), where a stop is no more a failure than it is here.
	stopped bool
	// tried is the conversation's length, plus one, as the last attempt left
	// it. Zero is "no attempt".
	tried int
}

// compactKind is who asked for a compaction.
type compactKind int

const (
	// compactManual: a person, with the /compact command or its button.
	compactManual compactKind = iota
	// compactBeforeRun: the threshold, at the top of the run a message starts.
	compactBeforeRun
	// compactIdleGap: the threshold, in the gap after a run.
	compactIdleGap
)

// watchPage counts a page's live stream for as long as it is connected. The
// returned function ends it, and may be called more than once.
func (s *Session) watchPage() (leave func()) {
	s.mu.Lock()
	s.idle.streams++
	s.idle.watched = true
	s.recapPageCameLocked()
	s.mu.Unlock()
	left := false
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !left {
			left = true
			s.idle.streams--
			if s.idle.streams == 0 {
				// Nobody has the conversation open from here on (recap.go).
				s.recapPageLeftLocked()
			}
		}
	}
}

// runBeganLocked starts the watch over for the run that is beginning: it is
// watched if a page is connected now, or connects before it ends.
func (s *Session) runBeganLocked() {
	s.idle.watched = s.idle.streams > 0
	// What a recap said about where things stopped is over (recap.go).
	s.recapOutdatedLocked()
}

// compactedHereLocked reports whether an attempt in the gap after a run
// already ended with the conversation as long as it is now.
func (s *Session) compactedHereLocked() bool {
	return s.idle.tried == len(s.agent.Messages())+1
}

// compactWhenIdle starts a compaction in the gap after a run when one is due.
// Called on the run's goroutine once the run has finished and whatever was
// queued behind it has had its chance to start; the compaction gets a
// goroutine of its own, because this one has to end with the run.
func (s *Session) compactWhenIdle() {
	if s.mgr == nil || !s.mgr.cfg.CompactIdle {
		return
	}
	s.mu.Lock()
	due := s.idleCompactDueLocked()
	s.mu.Unlock()
	if due {
		go s.compactInIdleGap()
	}
}

func (s *Session) idleCompactDueLocked() bool {
	if s.closing || s.active != nil || s.compacting || s.inboxStarting != "" || s.inboxErr != nil {
		return false
	}
	if !s.idle.watched || s.compactFails >= compactCircuit {
		return false
	}
	for _, item := range s.inbox {
		// What startNextQueuedInput would start, or has started.
		if (item.Status == "queued" && item.Mode == "queued") || item.Status == "steering" {
			return false
		}
	}
	return s.agent.CompactThreshold() > 0 && !s.compactedHereLocked() && s.agent.ShouldCompact()
}

// compactInIdleGap is the compaction itself and what follows it.
func (s *Session) compactInIdleGap() {
	// The same ceiling the check before a run gives its summarising call.
	ctx, cancel := context.WithTimeout(context.Background(), s.mgr.cfg.RunTimeout)
	defer cancel()
	_, err := s.compact(ctx, agent.CompactKeepRecent, "", compactIdleGap)
	if errors.Is(err, ErrRunActive) {
		// A run or another compaction took the session first. Nothing was
		// attempted; that run's own check stands in.
		return
	}

	s.mu.Lock()
	if s.closing {
		// The session is going away; there is no account left to settle.
		s.mu.Unlock()
		return
	}
	stopped := s.idle.stopped
	s.idle.stopped = false
	s.idle.tried = len(s.agent.Messages()) + 1
	switch {
	case err == nil:
		s.compactFails = 0
	case stopped:
		// Someone pressed stop. Not a failure of compaction.
	default:
		s.compactFails++
		fmt.Fprintf(os.Stderr, "session %s: auto-compaction after the run failed (%v)\n", s.ID, err)
		if s.compactFails == compactCircuit {
			fmt.Fprintf(os.Stderr, "session %s: auto-compaction disabled after %d consecutive failures; the /compact button still works\n",
				s.ID, compactCircuit)
		}
	}
	s.mu.Unlock()
	// What was held off while the session was reserved gets its turn now, as
	// it does when a run ends.
	if stopped {
		s.holdQueuedInputs("整理上下文已停止，待处理消息需要点击发送。")
	} else {
		s.startNextQueuedInput()
	}
	s.resumeShellNotifications()
}

// awaitIdleCompaction returns once no compaction in the gap after a run holds
// the session: at once when there is none, and otherwise when it ends or ctx
// does. ctx may be nil.
func (s *Session) awaitIdleCompaction(ctx context.Context) {
	for {
		s.mu.Lock()
		done := s.compactDone
		wait := s.compacting && s.idle.running && !s.closing && done != nil
		s.mu.Unlock()
		if !wait {
			return
		}
		if ctx == nil {
			<-done
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
}
