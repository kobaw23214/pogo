package web

import (
	"errors"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func TestSessionListDoesNotWaitForIndividualSession(t *testing.T) {
	h := newHarness(t, nil)
	s, err := h.mgr.Create("", "")
	if err != nil {
		t.Fatal(err)
	}
	s.hub.Seed([]session.Timed{{Message: llm.UserText("first title")}})
	s.hub.Publish(Event{Type: EvGateRequest, GateID: "g"})
	// Hold both locks just as a slow session operation and hub update might.
	s.mu.Lock()
	s.setInboxStartingLocked("queued")
	s.hub.mu.Lock()
	defer func() {
		s.hub.mu.Unlock()
		s.setInboxStartingLocked("")
		s.mu.Unlock()
	}()

	done := make(chan bool, 1)
	go func() {
		row := sessionSummary{Info: session.Info{ID: s.ID}}
		(&Server{mgr: h.mgr}).withRunState(&row, h.mgr.BusyIDs())
		loaded, err := h.mgr.Get(s.ID)
		done <- row.Busy && row.Waiting && h.mgr.LiveTitles()[s.ID] == "first title" && loaded == s && err == nil
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("session list lost the published activity or title")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a loaded session blocked its own list and lookup")
	}
}

func TestIdleSweepDoesNotBlockAnotherSessionDuringOfficeCheck(t *testing.T) {
	h := newHarness(t, nil)
	first, err := h.mgr.Create("", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.mgr.Create("", "")
	if err != nil {
		t.Fatal(err)
	}
	first.lastUsed.Store(time.Now().Add(-2 * time.Hour).UnixNano())
	entered, release := make(chan struct{}), make(chan struct{})
	h.mgr.officeSessionActive = func(id string) bool {
		if id == first.ID {
			close(entered)
			<-release
		}
		return true
	}
	finished := make(chan struct{})
	go func() { h.mgr.evictIdle(time.Hour); close(finished) }()
	defer func() { close(release); <-finished }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("sweep did not reach office check")
	}
	done := make(chan bool, 1)
	go func() {
		loaded, err := h.mgr.Get(second.ID)
		h.mgr.BusyIDs()
		done <- loaded == second && err == nil
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("unrelated session was unavailable")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("one Office check blocked unrelated session lookups")
	}
}

func TestBlockedDeletePreflightLeavesOtherSessionsAvailable(t *testing.T) {
	h := newHarness(t, nil)
	s, err := h.mgr.Create("", "")
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	rejected := errors.New("document still open")
	h.mgr.officeBeforeDelete = func(string) error {
		close(entered)
		<-release
		return rejected
	}
	result := make(chan error, 1)
	go func() { result <- h.mgr.Delete(s.ID) }()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("delete did not reach Office preflight")
	}
	done := make(chan struct{})
	go func() { h.mgr.BusyIDs(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("deletion preflight blocked the entire registry")
	}
	close(release)
	if !errors.Is(<-result, rejected) {
		t.Fatal("Office preflight refusal was lost")
	}
	loaded, err := h.mgr.Get(s.ID)
	if err != nil || loaded != s || s.closing {
		t.Fatal("refused deletion retired the existing conversation", err)
	}
}
