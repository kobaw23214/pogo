package web

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestComputerRunRejectsSteeringAndHoldsOrdinaryQueue(t *testing.T) {
	armMemoryAuto(t, true)
	d := newComputerLab(t)
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	h := newHarness(t, func(turn int) (llm.Response, error) {
		if turn == 1 {
			close(started)
			select {
			case <-resume:
			case <-d.ctx.Done():
			}
		}
		return textTurn("finished"), nil
	}, d.enable, func(c *Config) { c.Cwd, c.SessionDir = realTempDir(t), realTempDir(t) })
	d.connect(h)
	_, sid := computerSession(t, h)
	s := h.session(sid)
	if !s.memoryDistill || s.memoryDir() == "" || !s.mgr.MemoryAutoEnabled() {
		t.Fatal("fixture must opt into automatic memory extraction")
	}
	s.mu.Lock()
	s.goal = &Goal{Condition: "prior ordinary task", State: goalActive, Budget: GoalBudget{Rounds: 4}}
	s.mu.Unlock()
	ticket := d.selectPC(h, sid, false)
	runID := computerMessage(t, h, sid, ticket, 202)
	select {
	case <-started:
	case <-d.ctx.Done():
		t.Fatal("model did not start")
	}
	s.mu.Lock()
	done := s.active.done
	s.mu.Unlock()
	if s.Steer("third-party notice") || s.steerText("another browser tab", true) || s.steerShellNotification("shell-job:fixture:1", "shell receipt") {
		t.Fatal("computer task accepted out-of-band steering")
	}
	if _, err := s.ReceiveInput("blocked", "third-party text", "steer", runID); !errors.Is(err, errInboxConflict) {
		t.Fatalf("steer = %v", err)
	}
	pending, err := s.ReceiveInput("next", "ordinary queued input", "queued", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.activateInput(pending.ID, pending.Revision, runID, false); !errors.Is(err, errInboxConflict) {
		t.Fatalf("activated queued input: %v", err)
	}
	release()
	select {
	case <-done:
	case <-d.ctx.Done():
		t.Fatal("computer task did not finish")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal.State != goalPaused || s.goal.Used.Rounds != 0 {
		t.Fatalf("computer task inherited the existing goal: %+v", s.goal)
	}
	if h.calls() != 1 || s.active != nil {
		t.Fatal("computer task triggered an ordinary run")
	}
	if _, started := s.mgr.consolidation.distillers.Load(cleanRoot(s.agentMemoryPath)); started {
		t.Fatal("computer task started a memory extraction job")
	}
	if len(s.inbox) != 1 || s.inbox[0].Status != "queued" || s.inbox[0].Mode != "steer" || s.inbox[0].Note == "" {
		t.Fatal("queued input must wait for explicit delivery")
	}
	for _, m := range s.agent.Messages() {
		if strings.Contains(m.Text(), "third-party") || strings.Contains(m.Text(), "queued input") {
			t.Fatal("unsolicited message reached computer task")
		}
	}
}

func TestComputerRunLimitDoesNotResumeOrFallBack(t *testing.T) {
	for _, fallback := range []string{"", "k3-backup"} {
		t.Run("fallback_"+fallback, func(t *testing.T) {
			d := newComputerLab(t)
			h := newHarness(t, func(turn int) (llm.Response, error) {
				if turn == 1 {
					return llm.Response{}, &llm.LimitError{Kind: llm.LimitUsage, ResumeAt: time.Now().Add(time.Minute), Err: errors.New("limit")}
				}
				return textTurn("unexpected continuation"), nil
			}, d.enable, func(c *Config) { c.Cwd, c.SessionDir = realTempDir(t), realTempDir(t) })
			d.connect(h)
			config.SetCatalogForTest([]config.Model{
				{ID: "k3", Provider: "kimi", ContextWindow: 200_000},
				{ID: "k3-backup", Provider: "kimi", ContextWindow: 200_000},
			})
			a := postStudioAgent(t, h, studioAgentCapsBody("Computer", "ready", map[string]any{
				"tools": []string{tools.ComputerName}, "models": []string{"k3", "k3-backup"}, "fallback_model": fallback,
			}), 201)
			sid := startStudioConversation(t, h, a.ID)
			s := h.session(sid)
			if actual := s.fallbackFor(&activeRun{}); actual != fallback {
				t.Fatalf("ordinary fallback = %q", actual)
			}
			computerMessage(t, h, sid, d.selectPC(h, sid, false), 202)
			waitIdle(t, h, sid)
			if s.Model().Model != "k3" || h.calls() != 1 || h.mgr.resumeAt(sid) != 0 {
				t.Fatal("private request leaked into an automatic continuation")
			}
			run := s.Hub().Snapshot().Run
			if run.Limit == nil || run.Limit.Fallback != "" || run.Resume != nil {
				t.Fatalf("wrong limit event: %+v", run.Limit)
			}
		})
	}
}

func TestComputerShellReceiptRemainsPendingThroughPreparation(t *testing.T) {
	s, task := shellNotificationFixture(t)
	s.active = &activeRun{id: "computer", preparing: true, computer: &computerTask{}}
	id := shellNotificationID(task)
	if s.steerShellNotification(id, shellJobNotification(task)) || len(s.active.steering) != 0 || !s.shellNotificationPendingLocked(id) {
		t.Fatal("shell notification crossed into a preparing computer task")
	}
	s.active = &activeRun{id: "ordinary", preparing: true}
	if !s.steerShellNotification(id, shellJobNotification(task)) || len(s.active.steering) != 1 {
		t.Fatal("ordinary session failed to receive the original shell notification")
	}
}
