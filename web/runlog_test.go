package web

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// A run's lines carry the conversation and the run as fields, so that the
// lines of one run can be found; a line outside a run carries the
// conversation alone.
func TestARunsLinesCarryTheConversationAndTheRun(t *testing.T) {
	var buf bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })

	sessionLog("s1", "r1").Warn("could not record the run as going", "err", errors.New("disk full"))
	sessionLog("s2", "").Warn("failed to persist while closing", "err", errors.New("gone"))
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines: %q", lines)
	}
	for _, want := range []string{"level=WARN", `msg="could not record the run as going"`, "session=s1", "run=r1", `err="disk full"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the run's line %q lacks %s", lines[0], want)
		}
	}
	if !strings.Contains(lines[1], "session=s2") || strings.Contains(lines[1], "run=") {
		t.Errorf("the line outside a run: %q", lines[1])
	}
}
