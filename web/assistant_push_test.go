package web

import (
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
)

// What changes the status of work the assistant handed out reaches the
// assistant conversation's stream as assistant_work, so its window reads the
// status at once instead of a poll later; a burst is one push.
func TestHandedOutWorkPushesToTheAssistantsStream(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := ensureRouter(t, h, a.ID)
	studioAsk(t, h, router, "帮我写 notes/a.md")
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].State == "done"
	})
	routerQuiet(t, h, router)

	stream := h.stream(router, "")
	defer stream.close()
	if first := stream.next(t); first.Type != EvSnapshot {
		t.Fatalf("first frame = %s", first.Type)
	}
	// A run of the work's conversation starts and ends.
	worker := assistantItems(t, h, a.ID)[0].WorkerSessionID
	workerTab := h.stream(worker, "")
	defer workerTab.close()
	if first := workerTab.next(t); first.Type != EvSnapshot {
		t.Fatalf("worker's first frame = %s", first.Type)
	}
	key := assistantKey(nil, a.ID)
	settlePushes(t, h, stream, key)
	settlePushes(t, h, workerTab, key)
	h.mgr.assistantWorkerObserver(nil, a.ID)(Event{Type: EvRunStart})
	h.mgr.assistantWorkerObserver(nil, a.ID)(Event{Type: EvRunEnd})
	h.mgr.assistantWorkerObserver(nil, a.ID)(Event{Type: EvToken}) // not a change of the work
	pushes := 0
	deadline := time.After(2 * time.Second)
	for pushes == 0 {
		select {
		case e, open := <-stream.frames:
			if !open {
				t.Fatal("stream closed")
			}
			if e.Type == EvAssistantWork {
				if e.AssistantAgentID != a.ID {
					t.Fatalf("push names %q", e.AssistantAgentID)
				}
				pushes++
			}
		case <-deadline:
			t.Fatalf("no push for %s's changes", worker)
		}
	}
	if e := workerTab.wait(t, EvAssistantWork); e.AssistantAgentID != a.ID {
		t.Fatalf("standalone worker received a push for %q", e.AssistantAgentID)
	}
	// The burst was one push.
	quiet := time.After(3 * assistantPushDelay)
	for {
		select {
		case e := <-stream.frames:
			if e.Type == EvAssistantWork {
				t.Fatal("a burst pushed twice")
			}
		case <-quiet:
			// A push is a signal, not history: a reconnecting client is not
			// replayed one.
			if logged(EvAssistantWork) {
				t.Fatal("assistant_work is replayed")
			}
			return
		}
	}
}

func TestAssistantPushTargetsOnlySubscribedLinkedSessionsInScope(t *testing.T) {
	alice := &identity.Scope{SubjectID: "alice"}
	bob := &identity.Scope{SubjectID: "bob"}
	m := &Manager{sessions: make(map[string]*Session)}
	const agent = "research"
	add := func(id, aid string, owner *identity.Scope) *Hub {
		h := NewHub()
		m.sessions[id] = &Session{ID: id, studioID: aid, owner: owner, hub: h}
		return h
	}
	watch := func(id, aid string, owner *identity.Scope) <-chan Event {
		_, events, cancel := add(id, aid, owner).Subscribe(0)
		t.Cleanup(cancel)
		return events
	}
	worker := watch("worker", agent, alice)
	unlinked := watch("unlinked", agent, alice)
	otherOwner := watch("other-owner", agent, bob)
	otherAgent := watch("other-agent", "writing", alice)
	unwatched := add("unwatched", agent, alice)
	// The same conversation can receive several handoffs. Even stale ledger
	// pointers from a previous binding must not reach another principal.
	m.noteLedger(alice, &assistantLedger{AgentID: agent, Items: []workItem{
		{WorkerSessionID: "worker"}, {WorkerSessionID: "worker"}, {WorkerSessionID: "other-owner"},
		{WorkerSessionID: "other-agent"}, {WorkerSessionID: "unwatched"}, {WorkerSessionID: "cold"},
	}})
	m.assistantPush(alice, agent, nil)
	select {
	case e := <-worker:
		if e.Type != EvAssistantWork || e.AssistantAgentID != agent {
			t.Fatalf("worker received %+v", e)
		}
	default:
		t.Fatal("no push reached the linked worker")
	}
	for id, events := range map[string]<-chan Event{"duplicate": worker, "unlinked": unlinked, "other owner": otherOwner, "other agent": otherAgent} {
		select {
		case e := <-events:
			t.Errorf("%s received %+v", id, e)
		default:
		}
	}
	if unwatched.seq != 0 || m.loadedSession("cold") != nil {
		t.Fatal("pushing touched a worker without viewers")
	}
}

// A waiting workflow can outlive its delegation in the live assistant ledger.
// One tab watches that source session alone, another confirms by workflow/run
// id. The caller does not have to know or supply the source to fan out to it.
func TestWorkflowConfirmationPushesToStandaloneSourceTab(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "确认工作流")
	worker := h.studioConversationAs(aliceToken, a.ID)
	d := awSecurityConfirmFlow(t, h, a.ID)
	run := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{
		"action": "trial", "workflow_id": d.ID, "request_id": "trial", "expected_revision": d.Revision,
		"expected_hash": d.DefinitionHash, "source_session_id": worker,
	}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, run.ID, af.WaitingConfirmation)

	browser := &harness{t: t, mgr: h.mgr, srv: h.srv, token: aliceToken}
	tab := browser.stream(worker, "")
	defer tab.close()
	tab.wait(t, EvSnapshot)
	owner := identity.LocalScope("alice")
	settlePushes(t, browser, tab, assistantKey(&owner, a.ID))
	awTestCall(t, h, aliceToken, a.ID, "confirm", map[string]any{
		"workflow_id": d.ID, "run_id": run.ID, "step_id": "review", "request_id": "confirm",
	}, 200)
	if e := tab.wait(t, EvAssistantWork); e.AssistantAgentID != a.ID {
		t.Fatalf("workflow confirmation in another tab signaled %q", e.AssistantAgentID)
	}
	awTestRun(t, h, aliceToken, a.ID, d.ID, run.ID, af.Completed)
}

// settlePushes lets a push already due for the Agent land before a test
// starts a burst of its own. The hand-off is a burst too, and with the scripted
// model all of it (the conversation's run, the ledger saves, the Router's
// notice) can fit in one assistantPushDelay: its push can still be due after
// the Router goes quiet, and arrive in a stream opened after that. It is that
// burst's one push, not a second push of the next.
func settlePushes(t *testing.T, h *harness, stream *sseStream, key string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		h.mgr.assistant.pushMu.Lock()
		_, due := h.mgr.assistant.pushes[key]
		h.mgr.assistant.pushMu.Unlock()
		select {
		case e, open := <-stream.frames:
			if !open {
				t.Fatal("stream closed")
			}
			if e.Type == EvAssistantWork {
				continue
			}
		case <-time.After(2 * assistantPushDelay):
			if !due {
				return
			}
		case <-deadline:
			t.Fatal("the pushes for the hand-off did not settle")
		}
	}
}
