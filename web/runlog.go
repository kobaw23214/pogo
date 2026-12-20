package web

import "log/slog"

// What goes wrong around a conversation's runs, on the server's console, is
// written as records with fields (log/slog) rather than as lines with the
// conversation's id at the front: each carries the conversation, and the run
// where there is one, so that a collector, or a grep for run=…, finds the
// lines of one run. The handler is slog's default, so the records land where
// the console's other lines do, as text: the time, the level, the message,
// then key=value.
//
// The run's driver (runner.go), its gate and the restart bookkeeping are on
// it. The memory pass's lines keep their "session …: memory: …" form, which
// cmd/assistant-eval reads (memoryLog), and lines the server writes as it
// starts are not touched: the release scripts read some of them.

// sessionLog is the logger for one conversation, and for one run of it when
// run is not "".
func sessionLog(session, run string) *slog.Logger {
	l := slog.Default().With("session", session)
	if run != "" {
		l = l.With("run", run)
	}
	return l
}
