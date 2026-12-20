package web

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/schedule"
)

const legacyFollowupReply = `{"follow_ups":[{"title":"Report","prompt":"Show the report"}]}`

func TestFollowupLegacyWorkerAfterReopen(t *testing.T) {
	for _, kind := range []string{"sentinel-first-wake", "sentinel-retained-wake", "schedule-result"} {
		t.Run(kind, func(t *testing.T) {
			scheduleDir := scheduleEnv(t)
			h, calls := newSentinelHarness(t, []llm.Response{textTurn("The report is ready."), textTurn(legacyFollowupReply)})
			h.mgr.cfg.Followups = true
			worker := sentinelTestSession(t, h)
			var watchID string
			switch kind {
			case "sentinel-first-wake":
				watch := sentinelSessionLegacy(t, h, worker)
				worker = sentinelSessionWorker(t, h.mgr, worker, watch, false)
				sentinelSessionBindWorker(t, h.mgr, watch, worker)
				watchID = watch.Spec.ID
			case "sentinel-retained-wake":
				// A removed watcher can leave its transcript and a pending child result.
				msg := llm.UserText("Inspect the observations")
				msg.WakeID = "old-host-wake"
				sentinelSessionAppend(t, worker, msg, textTurn("Earlier report").Message)
			case "schedule-result":
				// Only the per-job run history identifies this execution session.
				store := schedule.NewStore(scheduleDir)
				job := schedule.Job{
					ID: "retained-result", AgentID: worker.studioID, Owner: worker.owner, Workdir: worker.cwd,
					Prompt: "Write a report", Kind: schedule.KindEvery, EverySec: 3600,
				}
				if err := store.Add(job); err != nil {
					t.Fatal(err)
				}
				if err := store.AppendRun(job.ID, schedule.RunRecord{SessionID: worker.ID, Status: schedule.StatusOK}); err != nil {
					t.Fatal(err)
				}
				sentinelSessionAppend(t, worker, llm.UserText(job.Prompt), textTurn("Earlier report").Message)
			}
			h.mgr.evictAll()
			sess := h.session(worker.ID)
			if meta := sess.store.Meta(); sess == worker || meta.BackgroundTask != nil || meta.Sentinel != nil || meta.AgentWorkflow != nil {
				t.Fatal("expected a reopened legacy worker without a creation marker")
			}
			input := llm.UserText(bgNotificationMarker + " Result available.")
			run := &activeRun{id: "retained-run"}
			if kind == "sentinel-first-wake" {
				// Older workers can be reused for a first wake before any WakeID
				// reaches the transcript. The host's binding is present on the run.
				wake := sentinelTestWake("first-wake")
				wake.WatchID = watchID
				run.wake = &sentinelWakeBinding{s: sess, input: wake, run: run}
				input = llm.UserText(wake.Task)
				input.WakeID = wake.ID
			}
			finishFollowupTestRun(t, sess, input, run)
			systems, _, _, _ := calls.snapshot()
			if len(systems) == 0 || slices.Contains(systems, followupSystemPrompt) || sess.Hub().Snapshot().Followups != nil {
				t.Fatalf("legacy worker made %d model calls; follow-up requested=%t, published=%t", len(systems), slices.Contains(systems, followupSystemPrompt), sess.Hub().Snapshot().Followups != nil)
			}
		})
	}
	t.Run("native-wake-without-history", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			scheduleEnv(t)
			h, calls := newStudioHarness(t, []llm.Response{textTurn("The report is ready."), textTurn(legacyFollowupReply)}, func(c *Config) { c.Followups = true })
			a := createStudioAgent(t, h, "Reports", "Summarize the observations.", "ready")
			worker, err := h.mgr.createStudioBoundConversation(a, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			h.srv.Close() // All remaining operations are in-process.
			h.mgr.evictAll()
			h.mgr.assistant.legacy.Store(worker.ID, false)
			sess := h.session(worker.ID)
			sess.mu.Lock()
			meta := sess.store.Meta()
			empty := len(sess.store.Messages("")) == 0
			sess.mu.Unlock()
			if sess == worker || !sess.followupsOn || !empty || meta.Sentinel != nil || meta.BackgroundTask != nil || meta.AgentWorkflow != nil {
				t.Fatal("expected a reopened, empty worker with suggestions enabled and no creation marker")
			}
			wake, err := sess.startSentinelWake(sentinelTestWake("first-native-wake"))
			if err != nil {
				t.Fatal(err)
			}
			<-wake.run.done
			synctest.Wait()
			systems, _, _, _ := calls.snapshot()
			if len(systems) != 1 || systems[0] == followupSystemPrompt || sess.Hub().Snapshot().Followups != nil {
				t.Fatalf("native wake with no historical role made %d calls; follow-up requested=%t", len(systems), slices.Contains(systems, followupSystemPrompt))
			}
		})
	})

}

func TestFollowupExplicitScheduleContinuation(t *testing.T) {
	h := newContinueHarness(t, scriptedTurns(textTurn("Continued report"), textTurn(legacyFollowupReply)))
	h.mgr.cfg.Followups = true
	a := h.agent("Scheduled continuation")
	sid := h.source(aliceToken, a.ID)
	job := h.create(a.ID, sid, "continue-with-followups")
	sess, err := h.mgr.Get(sid)
	if err != nil {
		t.Fatal(err)
	}
	_, events, cancel := sess.Hub().Subscribe(0)
	defer cancel()
	done := h.run(context.Background(), job.ID)
	if done.LastRunStatus != schedule.StatusOK || done.SessionID != sid {
		t.Fatalf("schedule did not continue in the original conversation: %s, %s", done.LastRunStatus, done.SessionID)
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	var suggestion Event
	for suggestion.Type != EvFollowups {
		select {
		case e, open := <-events:
			if !open {
				t.Fatal("session subscription closed before the follow-up")
			}
			suggestion = e
		case <-timeout.C:
			t.Fatal("the ordinary conversation received no follow-up after its scheduled continuation")
		}
	}
	if len(suggestion.Chips) != 1 || suggestion.Chips[0].Prompt != "Show the report" {
		t.Fatalf("unexpected suggestions: %+v", suggestion.Chips)
	}

	cancel()
	h.mgr.evictAll()
	reopened, err := h.mgr.Get(sid)
	if err != nil {
		t.Fatal(err)
	}
	if reopened == sess || !h.mgr.scheduleContinuesConversation(sid) || !reopened.followupsOn {
		t.Fatal("reopening a scheduled continuation lost its ordinary conversation role")
	}
}
