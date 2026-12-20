package tools

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// How many commands a model's runs may have going at once (the review's
// "same-time runs", alongside the limits on one command in
// command_limits.go). A conversation's runs, its parallel tool calls, other
// conversations of the same account, scheduled tasks and workflow steps all
// run commands, and until now nothing bounded how many at once: one account
// could have ten builds going side by side in a container that holds two.
//
// Each foreground command — the bash tool's, and a declared tool's — now
// takes a slot before it starts, from a scheduler the server shares: at most
// so many for one account, as many for one conversation, and so many for the
// whole server. A command that finds no slot waits, in arrival order, and
// says so in its live output; the wait does not count against its own time
// limit, and stopping the run stops the wait. Background commands keep their
// own scheduler (ShellScheduler in shell_jobs.go): one that is going for an
// hour must not hold a slot the foreground needs. A foreground command the
// runner takes over at its time limit (handoff.go) gives its slot back as it
// becomes a background job.

const (
	// EnvCommandAccountConcurrency and EnvCommandConcurrency set how many
	// foreground commands one account, and the whole server, may have going
	// at once. 0 is no limit; unset or unreadable keeps the default.
	EnvCommandAccountConcurrency = "POGO_COMMAND_ACCOUNT_CONCURRENCY"
	EnvCommandConcurrency        = "POGO_COMMAND_CONCURRENCY"

	defaultCommandAccountConcurrency = 4
	defaultCommandConcurrency        = 16
	// commandQueue is how many may wait at once, server-wide; past it a
	// command is refused rather than queued.
	commandQueue = 64
	// noCommandLimit stands for "no limit" in a ShellSchedulerConfig, which
	// reads zero as "the default".
	noCommandLimit = 1 << 30
)

// NewCommandScheduler is the server's scheduler for foreground commands,
// with the limits the two variables set over the defaults.
func NewCommandScheduler(getenv func(string) string) *ShellScheduler {
	account, server := defaultCommandAccountConcurrency, defaultCommandConcurrency
	if n, ok := limitValue(getenv(EnvCommandAccountConcurrency)); ok {
		account = n
	}
	if n, ok := limitValue(getenv(EnvCommandConcurrency)); ok {
		server = n
	}
	if account == 0 {
		account = noCommandLimit
	}
	if server == 0 {
		server = noCommandLimit
	}
	return NewShellScheduler(ShellSchedulerConfig{Global: server, User: account, Session: account, Queue: commandQueue})
}

// CommandSlots is where one conversation's commands take their slots.
type CommandSlots struct {
	Scheduler *ShellScheduler
	// Owner names the account, Session the conversation.
	Owner, Session string
}

// ErrCommandQueueFull is what a command gets when too many are waiting.
var ErrCommandQueueFull = errors.New("too many commands are waiting to run; wait for the running ones to finish before starting more")

// take waits for a slot, saying so through onPartial when it has to, and
// returns what gives it back. With no scheduler there is nothing to take.
func (c *CommandSlots) take(ctx context.Context, onPartial func(Partial)) (release func(), err error) {
	if c == nil || c.Scheduler == nil {
		return func() {}, nil
	}
	if release, ok := c.Scheduler.tryAcquire(c.Owner, c.Session); ok {
		return release, nil
	}
	if onPartial != nil {
		onPartial(Partial{Text: c.waitingLine()})
	}
	started := time.Now()
	release, err = c.Scheduler.acquire(ctx, c.Owner, c.Session)
	switch {
	case errors.Is(err, ErrShellQueueFull):
		return nil, ErrCommandQueueFull
	case err != nil:
		return nil, fmt.Errorf("stopped while waiting to run: %w", err)
	}
	if onPartial != nil {
		onPartial(Partial{Text: fmt.Sprintf("[started after waiting %s]\n", time.Since(started).Round(100*time.Millisecond))})
	}
	return release, nil
}

// waitingLine is the live output of a command that waits: which limit it is
// waiting on, and that it starts by itself.
func (c *CommandSlots) waitingLine() string {
	what := "other commands are ahead of it"
	switch c.Scheduler.full(c.Owner, c.Session) {
	case "session":
		what = fmt.Sprintf("this conversation already has %d commands running", c.Scheduler.cfg.Session)
	case "user":
		what = fmt.Sprintf("this account already has %d commands running", c.Scheduler.cfg.User)
	case "global":
		what = fmt.Sprintf("the server already has %d commands running", c.Scheduler.cfg.Global)
	}
	return "[waiting to start: " + what + "; it starts as soon as one of them finishes]\n"
}
