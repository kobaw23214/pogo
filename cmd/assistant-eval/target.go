package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// target is the system under test. The baseline is one Studio session that
// receives every message through the inbox — today's product. Assistant mode
// will be a second implementation over the same workload, so the two can be
// compared on identical streams.
type target interface {
	name() string
	// setup creates the Agent, or uses agentID when a history phase already
	// created it, and the conversation(s) the workload talks to.
	setup(ctx context.Context, w *Workload, model, agentID string) error
	send(ctx context.Context, m Msg) error
	// poll observes the target, unblocks it the way an attentive user would
	// (approve gates, dismiss questions, resume held messages) and reports.
	poll(ctx context.Context) (observation, error)
	workspace() string
	sessionIDs() []string
	// consolidate runs a memory consolidation of the target's Agent and
	// accepts what it proposes; the text says what changed.
	consolidate(ctx context.Context) (string, error)
	// stop pauses any goal and stops the run that is going, for a run that
	// reached -max-calls.
	stop(ctx context.Context) error
}

type observation struct {
	idle          bool
	answers       map[string]string // workload message id -> reply text so far
	firstReply    map[string]int64  // workload message id -> epoch ms of the first reply text
	delivered     map[string]int64  // workload message id -> epoch ms it entered the conversation
	workItems     []workItemObs     // assistant mode only
	usage         usage             // all sessions of the target
	frontUsage    usage             // the conversation the user talks to (the Router in assistant mode)
	contextTokens int64
	runs          map[string]string // run id -> end reason ("" while running)
	reviews       []reviewRound     // the optional reviewer's rounds, from the feed (review.go)
	gatesApproved int
	inputsDropped int
	heldResumed   int
	// Under -plan-first (plan.go): what the harness answered in the person's
	// place, and the conversation itself for the checks that read it.
	planFirst         bool
	planEntries       int
	plansApproved     int
	questionsAnswered int
	transcript        transcript
	// compactions is what the feed has said about compaction (compaction.go).
	compactions compactionStats
	// goal is the conversation's goal as the snapshot has it, and goals what
	// the feed showed of every goal the workload set (goals.go).
	goal  *goalState
	goals goalObs
	// modelCalls counts the requests to the model as far as the harness can
	// see them: one per turn (the feed's turn_start, or the snapshot's
	// assistant messages when those are more), one per round handed to the
	// goal's judge (one more when the judge gave nothing readable: it asks
	// twice) and one per retry the feed announced. Requests the feed does not
	// show (a compaction's summary) are not in it.
	modelCalls int
}

func inboxID(m Msg) string { return "eval-" + m.ID }

type studioTarget struct {
	c       *client
	root    string // the server's working directory
	agentID string
	sid     string
	ws      string

	byInbox  map[string]string // inbox id -> workload message id
	decided  map[string]bool   // gate ids already answered
	dropped  map[string]bool   // user-input requests already cancelled
	resumed  map[string]int    // inbox id -> resume count
	counters observation
	// planFirst starts the conversation in plan mode and answers plans and
	// questions instead of dismissing them (plan.go). lastIdle is whether the
	// last poll found the conversation idle, for replans.
	planFirst bool
	lastIdle  bool

	mu          sync.Mutex
	runs        map[string]string // run id -> end reason, from the SSE feed and the transcript
	compactions compactionStats   // from the SSE feed (compaction.go)
	reviews     []reviewRound     // the reviewer's rounds that came to an end, from the feed
	reviewSeen  map[int64]bool    // feed sequence numbers of the review frames already counted
	hostPending bool              // any inbox item not sent by the eval is still queued
	watchCtx    context.Context   // the run's lifetime, for the feed of a conversation opened later
	// turns and retries count the turn_start and retry frames on the feed:
	// each is one request to the model.
	turns, retries int

	// goals follows the goals the workload sets on this conversation
	// (goals.go). Its dir is set before the run when round copies are kept.
	goals *goalWatch
	// maxCalls is -max-calls: once the feed has shown this many requests to
	// the model, the conversation is stopped from the feed itself, without
	// waiting for the next poll (stopOnce).
	maxCalls int
	stopOnce sync.Once
}

// standIn is the answer the harness gives in the person's place, or nil to
// dismiss the question as it always has. A plan is always approved: dismissing
// one fails the call that submitted it. Under -plan-first the approval names
// auto mode, which is the mode every other run of the harness works in, and a
// question gets its first option, the one the tool asks the model to recommend.
func (t *studioTarget) standIn(q pendingUserInput) (answers map[string][]string, plan bool) {
	if q.Plan != nil {
		if t.planFirst {
			return map[string][]string{planDecisionID: {planApproveAuto}}, true
		}
		return map[string][]string{planDecisionID: {planApprove}}, true
	}
	if !t.planFirst || len(q.Questions) == 0 {
		return nil, false
	}
	answers = map[string][]string{}
	for _, question := range q.Questions {
		if len(question.Options) == 0 {
			return nil, false
		}
		answers[question.ID] = []string{question.Options[0].Label}
	}
	return answers, false
}

func newStudioTarget(c *client, root string) *studioTarget {
	return &studioTarget{c: c, root: root, byInbox: map[string]string{}, decided: map[string]bool{}, dropped: map[string]bool{}, resumed: map[string]int{}, runs: map[string]string{}, goals: newGoalWatch()}
}

func (t *studioTarget) name() string         { return "studio-session" }
func (t *studioTarget) workspace() string    { return t.ws }
func (t *studioTarget) sessionIDs() []string { return []string{t.sid} }

func (t *studioTarget) setup(ctx context.Context, w *Workload, model, agentID string) error {
	if agentID == "" {
		var err error
		if agentID, err = createAgent(ctx, t.c, w, model); err != nil {
			return err
		}
	}
	t.agentID = agentID
	// Default Studio workspace: agents/<id> under the server's working
	// directory (single-user mode), see Manager.createStudioExecutionConversation.
	t.ws = filepath.Join(t.root, "agents", agentID)
	t.goals.ws = t.ws
	// The conversation opens with the first message, so a step before it (a
	// memory consolidation) shapes it as it would a conversation the user
	// opens afterwards: memory is listed when a conversation is built.
	t.watchCtx = ctx
	return nil
}

func (t *studioTarget) ensureConversation(ctx context.Context) error {
	if t.sid != "" {
		return nil
	}
	var conv struct {
		ID string `json:"id"`
	}
	if err := t.c.do(ctx, http.MethodPost, "/api/apps/"+t.agentID+"/sessions", map[string]any{"approval_mode": "auto"}, &conv); err != nil {
		return fmt.Errorf("create conversation: %w", err)
	}
	if t.planFirst {
		// Plan mode is chosen in a conversation, the way a person chooses it:
		// nothing is changed until a plan is approved. It is entered from auto
		// mode, so the approval below goes back to the mode every other run
		// of the harness works in.
		if err := t.enterPlan(ctx, conv.ID); err != nil {
			return err
		}
	}
	t.sid = conv.ID
	watchCtx := t.watchCtx
	if watchCtx == nil {
		watchCtx = ctx
	}
	go t.watch(watchCtx)
	return nil
}

// watch follows the SSE feed for run boundaries and for the reviewer's rounds.
// Polling alone misses the end reason of a run that finished between two
// polls, which is most of them once queued messages start back to back; and a
// review that passes leaves nothing in the conversation to poll for.
func (t *studioTarget) watch(ctx context.Context) {
	var from int64
	current := "" // run_end carries no run id; it closes the latest run_start
	for ctx.Err() == nil {
		from, _ = t.c.stream(ctx, t.sid, from, func(event string, data []byte) { t.feed(event, data, &current) })
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// feed takes one frame of the session's feed. current is the run the feed is
// in: run_end and review frames carry no run id.
func (t *studioTarget) feed(event string, data []byte, current *string) {
	if event == "compact_end" {
		t.mu.Lock()
		t.compactions.note(data)
		t.mu.Unlock()
		return
	}
	switch event {
	case "goal_changed":
		var e struct {
			Goal       *goalState `json:"goal"`
			GoalReason string     `json:"goal_reason"`
		}
		if json.Unmarshal(data, &e) == nil && t.goals.note(e.Goal, e.GoalReason, time.Now()) > 0 {
			t.checkCap()
		}
		return
	case "turn_start", "retry":
		t.mu.Lock()
		if event == "retry" {
			t.retries++
		} else {
			t.turns++
		}
		t.mu.Unlock()
		t.checkCap()
		return
	}
	if event != "run_start" && event != "run_end" && event != "review" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if event == "review" {
		t.noteReview(data, *current)
		return
	}
	var e struct {
		RunID     string `json:"run_id"`
		EndReason string `json:"end_reason"`
		Error     string `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil {
		return
	}
	if event == "run_start" {
		*current = e.RunID
		if _, seen := t.runs[e.RunID]; e.RunID != "" && !seen {
			t.runs[e.RunID] = ""
		}
		return
	}
	if e.RunID == "" {
		e.RunID = *current
	}
	if e.RunID == "" {
		return
	}
	reason := e.EndReason
	if reason == "" && e.Error != "" {
		reason = "error"
	}
	if reason == "" {
		reason = "ended"
	}
	t.runs[e.RunID] = reason
}

// enterPlan switches the conversation to plan mode and counts it.
func (t *studioTarget) enterPlan(ctx context.Context, sid string) error {
	if err := t.c.control(ctx, sid, map[string]any{"action": "set_policy", "mode": "plan"}); err != nil {
		return fmt.Errorf("enter plan mode: %w", err)
	}
	t.counters.planEntries++
	return nil
}

// replans reports whether plan mode is to be entered again before m is sent.
// An approved plan ends plan mode, so without this only a conversation's first
// task would be planned. It is entered again for each new task, and only while
// the conversation is idle: switched on under a run that is still going, it
// would refuse that run's changes, which belong to a plan already approved.
// A new task that arrives while the conversation is busy is therefore not
// planned; the report says how many were (plan_mode_entered).
func (t *studioTarget) replans(m Msg, fresh bool) bool {
	return t.planFirst && !fresh && m.Kind == kindNew && t.lastIdle
}

func (t *studioTarget) send(ctx context.Context, m Msg) error {
	fresh := t.sid == ""
	if err := t.ensureConversation(ctx); err != nil {
		return err
	}
	if t.replans(m, fresh) {
		if err := t.enterPlan(ctx, t.sid); err != nil {
			return err
		}
	}
	if m.Goal != nil {
		// A goal is set, not sent: its text is the first round's message.
		t.goals.expect(m.ID, m.Text)
		body := map[string]any{"action": "goal_set", "condition": m.Text}
		if m.Goal.Rounds > 0 {
			body["goal_rounds"] = m.Goal.Rounds
		}
		if m.Goal.Tokens > 0 {
			body["goal_tokens"] = m.Goal.Tokens
		}
		return t.c.control(ctx, t.sid, body)
	}
	id := inboxID(m)
	t.byInbox[id] = m.ID
	// queued is what the composer does by default: start now when idle,
	// otherwise wait for the current run to finish.
	body := map[string]any{"action": "inbox_send", "id": id, "prompt": m.Text, "mode": "queued"}
	if m.Parts != nil {
		body["parts"], body["input_layout"] = m.Parts, m.InputLayout
	}
	return t.c.control(ctx, t.sid, body)
}

func (t *studioTarget) poll(ctx context.Context) (observation, error) {
	if t.sid == "" {
		// No message yet, so no conversation: nothing is running.
		return observation{idle: true, answers: map[string]string{}, firstReply: map[string]int64{}, delivered: map[string]int64{}, runs: map[string]string{}}, nil
	}
	snap, err := t.c.snapshot(ctx, t.sid)
	if err != nil {
		return observation{}, err
	}
	for _, g := range snap.Live.PendingGates {
		if t.decided[g.GateID] {
			continue
		}
		allow := true
		if err := t.c.control(ctx, t.sid, map[string]any{"action": "gate_decide", "gate_id": g.GateID, "allow": &allow}); err == nil {
			t.decided[g.GateID] = true
			t.counters.gatesApproved++
		}
	}
	for _, q := range snap.Live.PendingUserInputs {
		key := fmt.Sprintf("%s#%d", q.RequestID, q.Revision)
		if t.dropped[key] {
			continue
		}
		if answers, plan := t.standIn(q); answers != nil {
			if err := t.c.control(ctx, t.sid, map[string]any{"action": "user_input_answer", "request_id": q.RequestID, "revision": q.Revision, "answers": answers}); err == nil {
				t.dropped[key] = true
				if plan {
					t.counters.plansApproved++
				} else {
					t.counters.questionsAnswered++
				}
			}
			continue
		}
		if err := t.c.control(ctx, t.sid, map[string]any{"action": "user_input_cancel", "request_id": q.RequestID, "revision": q.Revision}); err == nil {
			t.dropped[key] = true
			t.counters.inputsDropped++
		}
	}

	pending, hostPending := false, false
	for _, item := range snap.Inbox {
		if _, ours := t.byInbox[item.ID]; !ours {
			if item.Status == "queued" || item.Status == "steering" {
				hostPending = true
			}
			continue
		}
		if item.Status == "queued" || item.Status == "steering" {
			pending = true
		}
		// A cancelled, failed or interrupted run leaves queued messages held
		// for explicit continuation (mode flips to steer). A user would press
		// "send now"; do the same, a bounded number of times.
		if !snap.Run.Active && item.Status == "queued" && item.Mode == "steer" && t.resumed[item.ID] < 3 {
			if err := t.c.control(ctx, t.sid, map[string]any{"action": "inbox_steer", "id": item.ID, "revision": item.Revision}); err == nil {
				t.resumed[item.ID]++
				t.counters.heldResumed++
			}
		}
	}
	bgRunning := false
	for _, bg := range append(append([]bgTask(nil), snap.BgTasks...), snap.ShellTasks...) {
		if bg.Status == "running" {
			bgRunning = true // a backgrounded subagent or Bash job is still working
		}
	}

	obs := observation{
		answers: map[string]string{}, firstReply: map[string]int64{}, delivered: map[string]int64{},
		usage: snap.Usage, frontUsage: snap.Usage, contextTokens: snap.ContextTokens, runs: map[string]string{},
		gatesApproved: t.counters.gatesApproved, inputsDropped: t.counters.inputsDropped, heldResumed: t.counters.heldResumed,
		planFirst: t.planFirst, planEntries: t.counters.planEntries, plansApproved: t.counters.plansApproved, questionsAnswered: t.counters.questionsAnswered, transcript: transcript{msgs: snap.Messages, results: snap.Results},
	}
	obs.goal, obs.goals = snap.Goal, t.goals.observe()
	t.mu.Lock()
	t.hostPending = hostPending
	turns, retries := t.turns, t.retries
	for _, m := range snap.Messages {
		if _, seen := t.runs[m.RunID]; m.RunID != "" && !seen {
			t.runs[m.RunID] = ""
		}
	}
	if snap.Run.RunID != "" && !snap.Run.Active && snap.Run.EndReason != "" {
		t.runs[snap.Run.RunID] = snap.Run.EndReason
	}
	for id, reason := range t.runs {
		obs.runs[id] = reason
	}
	obs.compactions = t.compactions.clone()
	obs.reviews = append([]reviewRound(nil), t.reviews...)
	t.mu.Unlock()
	attributeWith(snap.Messages, t.byInbox, t.goals.messageFor, &obs)
	// Each turn is one assistant message; the feed may have missed a frame
	// while it reconnected, the snapshot never misses a message.
	replies := 0
	for _, m := range snap.Messages {
		if m.Role == "assistant" {
			replies++
		}
	}
	obs.modelCalls = max(turns, replies) + retries + obs.goals.judgeCalls
	defer func() { t.lastIdle = obs.idle }()
	// A goal that is still active is between two of its rounds: the judge is
	// reading the last one, and the next starts when it has answered.
	goalGoing := snap.Goal != nil && snap.Goal.State == goalActive
	obs.idle = !snap.Run.Active && !pending && !bgRunning && !goalGoing && len(snap.Live.PendingGates) == 0 && len(snap.Live.PendingUserInputs) == 0
	return obs, nil
}

// checkCap stops the conversation once the feed has shown -max-calls requests
// to the model: the run's own turns and retries, and the goal's judge.
func (t *studioTarget) checkCap() {
	if t.maxCalls <= 0 {
		return
	}
	t.mu.Lock()
	calls := t.turns + t.retries
	t.mu.Unlock()
	if calls+t.goals.judgeCount() < t.maxCalls {
		return
	}
	t.stopOnce.Do(func() {
		go func() {
			ctx := t.watchCtx
			if ctx == nil {
				ctx = context.Background()
			}
			if err := t.stop(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "assistant-eval: stop at -max-calls:", err)
			}
		}()
	})
}

// stop pauses the conversation's goal, if it has one, and stops its run.
func (t *studioTarget) stop(ctx context.Context) error {
	if t.sid == "" {
		return nil
	}
	if snap, err := t.c.snapshot(ctx, t.sid); err == nil && snap.Goal != nil && snap.Goal.State == goalActive {
		if err := t.c.control(ctx, t.sid, map[string]any{"action": "goal_pause"}); err != nil {
			return fmt.Errorf("pause the goal: %w", err)
		}
	}
	return t.c.control(ctx, t.sid, map[string]any{"action": "cancel"})
}

// attribute reads the replies off a conversation: the assistant text after a
// workload message, up to the next message that came in through the inbox, is
// that message's answer.
//
// A user-role message that did not come through the inbox is the host's own:
// a notice of the loop (plan mode, the completion audit, a review), a
// tool-protocol correction. Nobody sent it, so what the model says after it
// still answers the message before it. Plan mode's notice sits between a
// message and its first reply, and the audit's before the final answer; taking
// either for a new speaker left a sequential workload waiting for a reply that
// had already come, and kept the final answer from the answer checks.
func attribute(msgs []wireMessage, byInbox map[string]string, obs *observation) {
	attributeWith(msgs, byInbox, nil, obs)
}

// attributeWith is attribute for a conversation the harness also set goals
// on: a goal's condition did not come through the inbox, and goalMsg names the
// workload message whose text it is ("" for any other text). The rounds after
// it start with the host's continuation notes, so every reply of the goal is
// the goal message's answer.
func attributeWith(msgs []wireMessage, byInbox map[string]string, goalMsg func(string) string, obs *observation) {
	current := ""
	for _, m := range msgs {
		switch m.Role {
		case "user":
			id := ""
			switch {
			case m.InboxID != "":
				id = byInbox[m.InboxID]
			case goalMsg != nil:
				id = goalMsg(m.text())
			}
			if m.InboxID == "" && id == "" {
				continue
			}
			current = id
			if current != "" {
				obs.delivered[current] = m.TS
			}
		case "assistant":
			if current == "" {
				continue
			}
			if text := m.text(); text != "" {
				if prev := obs.answers[current]; prev != "" {
					obs.answers[current] = prev + "\n" + text
				} else {
					obs.answers[current] = text
				}
				if _, ok := obs.firstReply[current]; !ok {
					obs.firstReply[current] = m.TS
				}
			}
		}
	}
}

// assistantTarget is assistant mode: every message goes to the Router; the
// Router's work items run in Worker conversations the host creates. Answers
// are read from the Router (the only window a user sees); approvals and held
// messages are handled in every Worker as well; usage is the sum of all.
type assistantTarget struct {
	router  *studioTarget
	workers map[string]*studioTarget
}

func newAssistantTarget(c *client, root string) *assistantTarget {
	return &assistantTarget{router: newStudioTarget(c, root), workers: map[string]*studioTarget{}}
}

func (t *assistantTarget) name() string      { return "assistant" }
func (t *assistantTarget) workspace() string { return t.router.ws }
func (t *assistantTarget) sessionIDs() []string {
	ids := []string{t.router.sid}
	for sid := range t.workers {
		ids = append(ids, sid)
	}
	return ids
}

func (t *assistantTarget) setup(ctx context.Context, w *Workload, model, agentID string) error {
	r := t.router
	if agentID == "" {
		var err error
		if agentID, err = createAgent(ctx, r.c, w, model); err != nil {
			return err
		}
	}
	r.agentID = agentID
	var out struct {
		RouterSessionID string `json:"router_session_id"`
	}
	if err := r.c.do(ctx, http.MethodPost, "/api/apps/"+agentID+"/assistant", nil, &out); err != nil {
		return fmt.Errorf("ensure router: %w", err)
	}
	r.sid = out.RouterSessionID
	// Workers inherit the Router's approval mode when they are created.
	if err := r.c.control(ctx, r.sid, map[string]any{"action": "set_policy", "mode": "auto"}); err != nil {
		return fmt.Errorf("router policy: %w", err)
	}
	r.ws = filepath.Join(r.root, "agents", agentID)
	go r.watch(ctx)
	return nil
}

func (t *assistantTarget) send(ctx context.Context, m Msg) error { return t.router.send(ctx, m) }

func (t *assistantTarget) stop(ctx context.Context) error {
	err := t.router.stop(ctx)
	for _, wt := range t.workers {
		err = errors.Join(err, wt.stop(ctx))
	}
	return err
}

func (t *assistantTarget) poll(ctx context.Context) (observation, error) {
	obs, err := t.router.poll(ctx)
	if err != nil {
		return obs, err
	}
	var status struct {
		Items []workItemObs `json:"work_items"`
	}
	if err := t.router.c.do(ctx, http.MethodGet, "/api/apps/"+t.router.agentID+"/assistant", nil, &status); err != nil {
		return obs, err
	}
	obs.workItems = status.Items
	for _, it := range status.Items {
		if it.WorkerSessionID == "" {
			continue
		}
		if _, ok := t.workers[it.WorkerSessionID]; !ok {
			wt := newStudioTarget(t.router.c, t.router.root)
			wt.sid, wt.agentID, wt.ws = it.WorkerSessionID, t.router.agentID, t.router.ws
			t.workers[it.WorkerSessionID] = wt
		}
	}
	for _, wt := range t.workers {
		wobs, err := wt.poll(ctx)
		if err != nil {
			return obs, fmt.Errorf("worker %s: %w", wt.sid, err)
		}
		obs.idle = obs.idle && wobs.idle && wt.quiet()
		obs.usage.Input += wobs.usage.Input
		obs.usage.Output += wobs.usage.Output
		obs.usage.CacheRead += wobs.usage.CacheRead
		obs.usage.Reasoning += wobs.usage.Reasoning
		obs.modelCalls += wobs.modelCalls
		obs.gatesApproved += wobs.gatesApproved
		obs.inputsDropped += wobs.inputsDropped
		obs.heldResumed += wobs.heldResumed
		for id, reason := range wobs.runs {
			obs.runs[wt.sid+"/"+id] = reason
		}
	}
	return obs, nil
}

// quiet reports whether a worker has no queued host input of its own (briefs
// and follow-ups the Router sent), which the inbox-id filter in poll skips.
func (t *studioTarget) quiet() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.hostPending
}

func (t *studioTarget) consolidate(ctx context.Context) (string, error) {
	return consolidateAgentMemory(ctx, t.c, t.agentID)
}

func (t *assistantTarget) consolidate(ctx context.Context) (string, error) {
	return consolidateAgentMemory(ctx, t.router.c, t.router.agentID)
}

// consolidateAgentMemory starts a consolidation of the Agent's memory, waits
// for it, accepts every proposed change and says what was accepted.
func consolidateAgentMemory(ctx context.Context, c *client, agentID string) (string, error) {
	type item struct {
		Kind   string `json:"kind"`
		Path   string `json:"path"`
		Status string `json:"status"`
	}
	type view struct {
		Running   bool   `json:"running"`
		LastError string `json:"last_error"`
		Proposal  *struct {
			ID       string `json:"id"`
			Sessions int    `json:"sessions"`
			Input    int64  `json:"input_tokens"`
			Output   int64  `json:"output_tokens"`
			Items    []item `json:"items"`
		} `json:"proposal"`
	}
	scope := url.QueryEscape("agent:" + agentID)
	var v view
	if err := c.do(ctx, http.MethodPost, "/api/memory/consolidate?scope_id="+scope, nil, &v); err != nil {
		return "", err
	}
	deadline := time.Now().Add(20 * time.Minute)
	for v.Running {
		if time.Now().After(deadline) {
			return "", errors.New("memory consolidation did not finish in 20 minutes")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
		if err := c.do(ctx, http.MethodGet, "/api/memory/consolidation?scope_id="+scope, nil, &v); err != nil {
			return "", err
		}
	}
	if v.LastError != "" {
		return "", errors.New("memory consolidation: " + v.LastError)
	}
	if v.Proposal == nil || len(v.Proposal.Items) == 0 {
		return "consolidated: nothing to change", nil
	}
	// A consolidation writes what it finds. A server from the time changes
	// waited for a person (kept as a baseline to compare with) leaves them
	// pending, and they are accepted here as the owner would have.
	for _, it := range v.Proposal.Items {
		if it.Status == "pending" {
			if err := c.do(ctx, http.MethodPost, "/api/memory/consolidation/review?scope_id="+scope, map[string]any{"proposal_id": v.Proposal.ID, "action": "accept"}, &v); err != nil {
				return "", err
			}
			break
		}
	}
	var done []string
	for _, it := range v.Proposal.Items {
		done = append(done, it.Status+" "+it.Kind+" "+it.Path)
	}
	// What the run read and cost goes with the reply, so a report can say
	// what a consolidation is worth beside what it changed.
	return fmt.Sprintf("consolidated (%d conversations, %d input / %d output tokens): %s", v.Proposal.Sessions, v.Proposal.Input, v.Proposal.Output, strings.Join(done, "; ")), nil
}
