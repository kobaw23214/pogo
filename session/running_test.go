package session

import (
	"os"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A run that was going when the process ended leaves its mark, and the next
// open reports the conversation as interrupted; a run that ended clears it.
// Deleting the conversation takes the marks with it.
func TestARunGoingWhenTheProcessEndedIsReportedAsInterrupted(t *testing.T) {
	dir := t.TempDir()
	s, err := Create(dir, "/work", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.UserText("整理一下 docs")); err != nil {
		t.Fatal(err)
	}
	if again, err := Open(s.Path()); err != nil || again.InterruptedByRestart() {
		t.Fatalf("before any run: interrupted = %v, %v", again != nil && again.InterruptedByRestart(), err)
	}
	if err := s.MarkRunning("run-1"); err != nil {
		t.Fatal(err)
	}
	for open := 1; open <= 2; open++ {
		again, err := Open(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		if !again.InterruptedByRestart() {
			t.Errorf("open %d: the run that was going is not reported", open)
		}
	}
	if err := s.MarkRunning(""); err != nil {
		t.Fatal(err)
	}
	if again, err := Open(s.Path()); err != nil || again.InterruptedByRestart() {
		t.Errorf("after the run ended: interrupted = %v, %v", again != nil && again.InterruptedByRestart(), err)
	}

	if err := s.MarkRunning("run-2"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkWaiting([]string{"c1"}); err != nil {
		t.Fatal(err)
	}
	RemoveRunState(s.Path())
	for _, path := range []string{runningPath(s.Path()), waitingPath(s.Path())} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the conversation went: %v", path, err)
		}
	}
}

// The tool calls a run had begun and whose results had not reached the
// transcript are reported after the process ends: what they did is unknown.
// Calls come off as their results are written, in whatever order that
// happens, and a new run starts with none.
func TestToolCallsGoingWhenTheProcessEndedAreReported(t *testing.T) {
	dir := t.TempDir()
	s, err := Create(dir, "/work", "k4")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.UserText("整理一下 docs")); err != nil {
		t.Fatal(err)
	}
	reopened := func() *Store {
		t.Helper()
		again, err := Open(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		return again
	}
	// Outside a run there is nothing to write down.
	if err := s.AddToolsRunning([]string{"c0"}); err != nil || reopened().ToolsWereRunning() {
		t.Fatalf("outside a run: %v", err)
	}
	if err := s.MarkRunning("run-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolsRunning([]string{"c1", "c2"}); err != nil {
		t.Fatal(err)
	}
	if again := reopened(); !again.InterruptedByRestart() || !again.ToolsWereRunning() {
		t.Errorf("a batch going: interrupted %v, tools %v", again.InterruptedByRestart(), again.ToolsWereRunning())
	}
	// The next batch began before this one was written down.
	if err := s.AddToolsRunning([]string{"c3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ToolsLanded([]string{"c1", "c2"}); err != nil {
		t.Fatal(err)
	}
	if !reopened().ToolsWereRunning() {
		t.Error("the batch still going was cleared with the one before it")
	}
	if err := s.ToolsLanded([]string{"c3"}); err != nil {
		t.Fatal(err)
	}
	if again := reopened(); !again.InterruptedByRestart() || again.ToolsWereRunning() {
		t.Errorf("between batches: interrupted %v, tools %v", again.InterruptedByRestart(), again.ToolsWereRunning())
	}
	if err := s.AddToolsRunning([]string{"c4"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRunning("run-2"); err != nil {
		t.Fatal(err)
	}
	if reopened().ToolsWereRunning() {
		t.Error("a new run started with the calls of the one before")
	}
}
