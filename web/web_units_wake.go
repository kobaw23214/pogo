package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What goes wrong with a standing service by itself is brought to the Agent on
// it (webunit/wake.go decides whether it is), and so is what its owner asks it
// to look into from the service's page: in the conversation the version was
// proposed in, or else the latest of its owner's conversations in which the
// Agent worked on the service, or else a new one named after what happened.
// A note says what happened, when, and where to look; then a run answers it.
// Where its owner has that conversation open, the run is theirs as one they
// started is: what needs them is asked on a card. Elsewhere nobody started it,
// as a background command's result starts one (background.go): what needs the
// owner is refused, or kept as a request for them. A conversation that is busy
// is waited for, and the run does not start when by then it is no longer
// needed: the service runs again, there is a newer version, or the Agent was
// shown already how the run it is about ended. How it went is written down as
// it goes (asked in, started, over), for the service's page to show.

// webUnitWakeWait is how long a busy conversation is waited for.
var webUnitWakeWait = 30 * time.Minute

// webUnitWakeRetry is how often a busy conversation with no run to wait on is
// looked at again.
var webUnitWakeRetry = 250 * time.Millisecond

// webUnitNoticeHook is what an account's webhook is told of a service's notice.
// session is the conversation the Agent on it was asked to look into it in.
func webUnitNoticeHook(e webunit.Event, session string) webhookEvent {
	hook := webhookEvent{
		Dedup: "unit:" + e.Notice.ID, Kind: "service", What: e.Notice.Kind, AgentID: e.Agent, Session: session,
		Service: e.Notice.Name, Version: e.Notice.Version, Restored: e.Notice.Restored, VersionLabel: e.Notice.VersionLabel, RestoredLabel: e.Notice.RestoredLabel,
	}
	if w := e.Notice.Wake; w != nil && w.State == webunit.WakeCapped {
		hook.Capped = w.Limit
	}
	return hook
}

// errWakeAgentGone: the Agent on a service cannot be asked any more.
var errWakeAgentGone = errors.New("the Agent is deleted, paused or another account's")

// wakeWebUnitAgent has the Agent on a unit asked about what became of it, and
// its owner told of the notice, if it is one, with the conversation it is
// asked in. The owner's pages hear of each step.
func (s *Server) wakeWebUnitAgent(host *webunit.Host, e webunit.Event) {
	w := *e.Wake
	ctx := context.Background()
	locale := s.webUnitWakeLocale(w.Owner)
	changed := func() {
		s.activity.publish([]string{"owner\x00" + w.Owner}, activityNudge{Kind: nudgeWebUnit, What: "wake", UnitID: w.Unit})
	}
	session := ""
	sess, err := s.mgr.webUnitWakeConversation(ctx, w, locale)
	if err == nil {
		session = sess.ID
		err = host.WokeIn(ctx, w, session)
	} else {
		why := ""
		if errors.Is(err, errWakeAgentGone) {
			why = webunit.WakeAgentGone
		}
		_ = host.WakeDropped(ctx, w, webunit.WakeFailed, why)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "web units: the Agent on %s could not be asked about %s: %v\n", w.Unit, w.Key, err)
	}
	if e.Notice != nil {
		s.webhooks.observe(e.Owner, webUnitNoticeHook(e, session))
	}
	// The account's pages ask for the notices again: now they say where.
	changed()
	if sess != nil {
		s.mgr.deliverWebUnitWake(host, sess.ID, w, locale, changed)
	}
}

// startWebUnitWakes settles what a restart cut short, then has the Agents on
// services asked about them, where on says so.
func startWebUnitWakes(host *webunit.Host, on bool) {
	if err := host.WakesCutShort(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "web units: what asking Agents came to before the restart could not be settled: %v\n", err)
	}
	host.WakeAgents(on)
}

// webUnitWakeLocale is the language the owner is written to in: that of their
// webhook's messages, where they chose one.
func (s *Server) webUnitWakeLocale(owner string) string {
	if s.webhooks != nil {
		if cfg, ok := s.webhooks.config(owner); ok && cfg.Locale != "" {
			return cfg.Locale
		}
	}
	return "zh-CN"
}

// webUnitWakeConversation is the conversation the Agent on a unit is asked in:
// the first of the Wake's that is its owner's and the Agent's still, and can be
// continued; else a new one.
func (m *Manager) webUnitWakeConversation(ctx context.Context, w webunit.Wake, locale string) (*Session, error) {
	owner, ok := ownerScopeOfKey(w.Owner)
	if !ok {
		return nil, errors.New("the service's account cannot be told from its key")
	}
	for _, id := range w.Sessions {
		if sess := m.webUnitWakeSession(ctx, id, w.Agent, owner); sess != nil {
			// One that has no name yet (nobody said anything in it) is named after
			// what happened, as a new one is.
			if sessionTitleOf(sess) == "" {
				title := webUnitWakeTitle(w, locale)
				_ = sess.SetInfo(&title, nil)
			}
			return sess, nil
		}
	}
	a, ok := m.studio.get(w.Agent)
	if !ok || a.Status != "ready" {
		return nil, errWakeAgentGone
	}
	if theirs, owned := m.studio.ownerOf(a.ID); owned && (owner == nil || theirs != *owner) {
		return nil, errWakeAgentGone
	}
	sess, err := m.createStudioConversation(a, owner)
	if err != nil {
		return nil, err
	}
	title := webUnitWakeTitle(w, locale)
	_ = sess.SetInfo(&title, nil)
	return sess, nil
}

// webUnitWakeSession is a conversation the Agent may be asked in, nil where it
// may not: one a scheduled task could continue (the owner's, with this Agent,
// not a group's, not archived, not a background run's record) that has the
// owner's standing services.
func (m *Manager) webUnitWakeSession(ctx context.Context, id, agent string, owner *identity.Scope) *Session {
	if b, ok := m.studio.binding(id); !ok || b.MCPExport {
		return nil
	}
	sess, err := m.continueScheduleSession(ctx, schedule.Job{ContinueSessionID: id, AgentID: agent, Owner: owner})
	if err != nil || !sess.personalWebUnits {
		return nil
	}
	return sess
}

// sessionTitleOf is what a conversation is called, "" while it has no name.
func sessionTitleOf(sess *Session) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	title := ""
	for _, record := range sess.store.BranchRecords("") {
		if record.Meta != nil && record.Meta.Title != nil {
			title = *record.Meta.Title
		}
	}
	return strings.TrimSpace(title)
}

// deliverWebUnitWake starts the run that answers the note, once the
// conversation is free, unless by then nothing needs it, and writes down when
// it started and when it was over. changed tells the owner's pages.
func (m *Manager) deliverWebUnitWake(host *webunit.Host, id string, w webunit.Wake, locale string, changed func()) {
	ctx := context.Background()
	give := time.NewTimer(webUnitWakeWait)
	defer give.Stop()
	for {
		if why := host.WakeUnwanted(ctx, w); why != "" {
			_ = host.WakeDropped(ctx, w, webunit.WakeSkipped, why)
			changed()
			return
		}
		sess, err := m.Get(id)
		run, started := "", time.Now()
		if err == nil {
			// Its owner has the conversation open: the run is theirs, and what needs
			// them is asked on a card. Elsewhere nobody started it.
			present := sess.pageOpen()
			observed := mcpobserve.Metadata{Entrypoint: backgroundNotificationEntrypoint}
			if present {
				observed = mcpobserve.Metadata{}
			}
			run, err = sess.startServiceWake(webUnitWakeText(w, locale, present), observed, webUnitWakeAllows(w))
		}
		if err == nil {
			_ = host.WakeStarted(ctx, w, id)
			changed()
			<-sess.runOver(run)
			sess.gate.AllowInRun(run, nil)
			_, _ = host.WakeDone(ctx, w, id, started)
			changed()
			return
		}
		if !errors.Is(err, ErrRunActive) {
			_ = host.WakeDropped(ctx, w, webunit.WakeFailed, "")
			changed()
			fmt.Fprintf(os.Stderr, "web units: the Agent on %s was not asked about %s in %s: %v\n", w.Unit, w.Key, id, err)
			return
		}
		// Somebody is at work in it: the run is theirs, and is waited out.
		sess.mu.Lock()
		var done <-chan struct{}
		if sess.active != nil {
			done = sess.active.done
		} else if sess.compacting {
			done = sess.compactDone
		}
		sess.mu.Unlock()
		retry := time.NewTimer(webUnitWakeRetry)
		if done != nil {
			retry.Stop()
		}
		select {
		case <-done:
		case <-retry.C:
		case <-give.C:
			retry.Stop()
			_ = host.WakeDropped(ctx, w, webunit.WakeFailed, webunit.WakeBusy)
			changed()
			fmt.Fprintf(os.Stderr, "web units: the Agent on %s was not asked about %s: %s stayed busy\n", w.Unit, w.Key, id)
			return
		}
		retry.Stop()
	}
}

// startServiceWake starts the run that answers a note about a service, with
// what it may do without a card from its first step on.
func (s *Session) startServiceWake(prompt string, observed mcpobserve.Metadata, allows func(agent.GateRequest) bool) (string, error) {
	began := ""
	run, err := s.startOrderedInput(prompt, nil, nil, "", "", observed, "", func(run *activeRun) {
		began = run.id
		s.gate.AllowInRun(run.id, allows)
	})
	if err != nil && began != "" {
		// It did not start after all: nothing of it may go on without a card.
		s.gate.AllowInRun(began, nil)
	}
	return run, err
}

// webUnitWakeAllows is what the run that looks into a service does without a
// card where its conversation asks only about commands (ui-details 61 D): take
// a copy of the service, and build, test and preview its copies. What changes
// the service itself is its owner's: asked on a card, or kept as a request.
func webUnitWakeAllows(w webunit.Wake) func(agent.GateRequest) bool {
	return func(req agent.GateRequest) bool {
		if req.ToolName != tools.WebServiceName {
			return false
		}
		var call struct {
			Action    string `json:"action"`
			ServiceID string `json:"service_id"`
		}
		if json.Unmarshal(req.Args, &call) != nil {
			return false
		}
		switch call.Action {
		case "checkout":
			return call.ServiceID == w.Unit
		case "build", "test", "preview":
			return call.ServiceID == "" || call.ServiceID == w.Unit
		}
		return false
	}
}

// pageOpen reports whether a page has the conversation open now: a stream of
// its is connected (watchPage). A tab out of sight lets go of its stream.
func (s *Session) pageOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idle.streams > 0
}

// runOver is closed once the run with that ID is over: at once where it is
// not the one going.
func (s *Session) runOver(id string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil && s.active.id == id {
		return s.active.done
	}
	over := make(chan struct{})
	close(over)
	return over
}

// webUnitWakeTitle names a new conversation after the service and what
// happened to it: "请假 · 停了，没有再拉起".
func webUnitWakeTitle(w webunit.Wake, locale string) string {
	words := webhookWordsFor(locale)
	what := words.unit[w.Kind]
	if what == "" {
		what = words.unit[webunit.NoticeGaveUp]
	}
	return cutRunes(strings.TrimSpace(w.Name), 40) + " · " + what
}

// webUnitWakeLanguages names the language a new conversation is answered in.
var webUnitWakeLanguages = map[string]string{
	"zh-CN": "Chinese (Simplified)", "zh-TW": "Chinese (Traditional)", "en": "English", "ja": "Japanese",
	"ko": "Korean", "de": "German", "fr": "French", "es": "Spanish",
}

// webUnitWakeLanguage is the language for a locale, the one its webhook's
// words are in.
func webUnitWakeLanguage(locale string) string {
	return webUnitWakeLanguages[webhookLanguage(locale)]
}

// webUnitWakeLabel is what a version is called, as the host said, or as one
// from before versions had labels is called.
func webUnitWakeLabel(label string, number int) string {
	if label != "" {
		return label
	}
	return fmt.Sprintf("v%d.0.0", number)
}

// webUnitWakeReasonRunes is how much of the reason a note quotes.
const webUnitWakeReasonRunes = 300

// webUnitWakeText is the note the Agent is woken with: what happened, for the
// page to show (agent/timeline.ts parseServiceTaskNotification reads its
// fields), and what to do, for the model. present: its owner has the
// conversation open, and answers what needs them.
func webUnitWakeText(w webunit.Wake, locale string, present bool) string {
	quote := func(text string) string {
		data, _ := json.Marshal(text)
		return string(data)
	}
	var b strings.Builder
	b.WriteString(bgNotificationMarker + "\n")
	switch {
	case w.ByOwner && present:
		b.WriteString("[SYSTEM NOTIFICATION - NOT USER INPUT] The owner of a standing Web service on you asked you, from its page, to look into what went wrong with it. They have this conversation open.\n")
	case w.ByOwner:
		b.WriteString("[SYSTEM NOTIFICATION - NOT USER INPUT] The owner of a standing Web service on you asked you, from its page, to look into what went wrong with it. They may not be in this conversation, and may not confirm anything soon.\n")
	case present:
		b.WriteString("[SYSTEM NOTIFICATION - NOT USER INPUT] Something went wrong with a standing Web service on you, and Pogo asks you to look into it. Its owner has this conversation open.\n")
	default:
		b.WriteString("[SYSTEM NOTIFICATION - NOT USER INPUT] Something went wrong with a standing Web service on you, and nobody asked you about it: its owner may be away and cannot confirm anything now.\n")
	}
	fmt.Fprintf(&b, "Web service: %s\n", w.Unit)
	fmt.Fprintf(&b, "Name: %s\n", quote(strings.TrimSpace(w.Name)))
	fmt.Fprintf(&b, "Event: %s\n", w.Kind)
	// Versions are what they are called (webunit/label.go).
	if w.Version > 0 {
		fmt.Fprintf(&b, "Version: %s\n", webUnitWakeLabel(w.VersionLabel, w.Version))
	}
	if w.Restored > 0 {
		fmt.Fprintf(&b, "Running: %s\n", webUnitWakeLabel(w.RestoredLabel, w.Restored))
	}
	fmt.Fprintf(&b, "At: %s\n", w.At.UTC().Format(time.RFC3339))
	if w.Build != "" {
		fmt.Fprintf(&b, "Build: %s\n", w.Build)
	}
	if w.Reason != nil {
		reason := w.Reason.Code
		if message := strings.TrimSpace(w.Reason.Message); message != "" {
			reason += ": " + message
		}
		fmt.Fprintf(&b, "Reason: %s\n", quote(cutRunes(reason, webUnitWakeReasonRunes)))
		if numbers := webUnitWakeNumbers(w.Reason.Details); numbers != "" {
			fmt.Fprintf(&b, "Details: %s\n", numbers)
		}
	}
	if w.ByOwner {
		b.WriteString("Asked by: owner\n")
	}
	if present {
		b.WriteString("Owner present: yes\n")
	}
	look := "1. Look first, changing nothing: web_service status and logs of this service, and its builds; checkout to read its source.\n"
	switch w.Kind {
	case webunit.NoticeGaveUp:
		b.WriteString("What happened: it stopped, nobody stopped it, and it is not started again by itself.\n")
	case webunit.NoticeRolledBack:
		fmt.Fprintf(&b, "What happened: %s did not start, so %s runs again.\n", webUnitWakeLabel(w.VersionLabel, w.Version), webUnitWakeLabel(w.RestoredLabel, w.Restored))
	case webunit.NoticeNotUsed:
		fmt.Fprintf(&b, "What happened: %s, proposed from a working copy, was accepted but could not be put into use; %s is still the one in use.\n", webUnitWakeLabel(w.VersionLabel, w.Version), webUnitWakeLabel(w.RestoredLabel, w.Restored))
		look = "1. Look first, changing nothing: web_service builds with this build_id, and the log of the step that failed.\n"
	case webunit.NoticeRestoreInterrupted:
		b.WriteString("What happened: putting its data back was cut short when Pogo restarted; it is stopped until its owner puts the data back again.\n")
		b.WriteString("What to do: check its status, then tell its owner in a few lines to put the data back again in the service's panel. Only they can; there is nothing to change in its source for this.\n")
		fmt.Fprintf(&b, "Answer in the language the owner uses with you; in a new conversation, in %s.\n", webUnitWakeLanguage(locale))
		b.WriteString("</task-notification>")
		return b.String()
	}
	b.WriteString("What to do:\n" + look)
	b.WriteString("2. If you find the cause and can fix it in the source: edit the copy, build, test, then propose it with a one-line message.\n")
	if present {
		b.WriteString("3. What only the owner may do (put a version into use, start or stop the service, change its settings) is asked of them on a card: wait for their answer, and do not ask again for what they turned down.\n")
	} else {
		b.WriteString("3. Nobody may confirm anything soon: what only the owner may do (put a version into use, start or stop the service, change its settings) is refused, or kept as a request for them to decide in the service's panel. Do not ask again for what was refused or kept; leave the fixed copy where it is.\n")
	}
	b.WriteString("4. End with a short report for the owner: what happened, the cause and the log lines that show it, what you changed and where (project_root, tests), and what they need to do. Where the source cannot fix it (resources, settings, secrets, the platform), say what to change in the service's panel instead.\n")
	fmt.Fprintf(&b, "Answer in the language the owner uses with you; in a new conversation, in %s.\n", webUnitWakeLanguage(locale))
	b.WriteString("</task-notification>")
	return b.String()
}

// webUnitWakeNumbers are the numbers of a reason that the page shows with it
// (the memory it may use, how often it was started again), as JSON; "" when
// it has none of them.
func webUnitWakeNumbers(details map[string]any) string {
	numbers := map[string]float64{}
	for _, name := range []string{"memory_mib", "restarts"} {
		switch n := details[name].(type) {
		case int:
			numbers[name] = float64(n)
		case int64:
			numbers[name] = float64(n)
		case float64:
			if !math.IsNaN(n) && !math.IsInf(n, 0) {
				numbers[name] = n
			}
		}
	}
	if len(numbers) == 0 {
		return ""
	}
	data, _ := json.Marshal(numbers)
	return string(data)
}

// ownerScopeOfKey is the account an owner key (sessionResultOwnerKey) names:
// nil for that of a server without accounts.
func ownerScopeOfKey(key string) (*identity.Scope, bool) {
	if key == sessionResultOwnerKey(nil) {
		return nil, true
	}
	parts := make([]string, 0, 4)
	rest := key
	for i := range 4 {
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, false
		}
		part, err := strconv.Unquote(quoted)
		if err != nil {
			return nil, false
		}
		parts, rest = append(parts, part), rest[len(quoted):]
		if i < 3 {
			var ok bool
			if rest, ok = strings.CutPrefix(rest, "/"); !ok {
				return nil, false
			}
		}
	}
	scope := identity.Scope{AppID: parts[0], TenantID: parts[1], SubjectID: parts[2], ProjectID: parts[3]}
	if rest != "" || !scope.Valid() || sessionResultOwnerKey(&scope) != key {
		return nil, false
	}
	return &scope, true
}

// ---- the service's page ----

// handleWebUnitRecent is what happened to a service lately, for the top of its
// page ("最近的事"): its notices of the last week that its owner did not put
// away, with what became of asking its Agent about each.
func (s *Server) handleWebUnitRecent(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	notices, err := caller.host.RecentNotices(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notices": notices})
}

// handleWakeWebUnitAgent has the Agent on a service look into one of its
// notices because its owner asked ("让 Agent 排查"): not counted against the
// day's, and whether or not asking is switched on.
func (s *Server) handleWakeWebUnitAgent(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	view, err := caller.host.View(r.Context(), caller.owner, id)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	if view.Agent != "" && !s.mgr.webUnitWakeAgentReady(view.Agent, caller.owner) {
		writeWebUnitErr(w, webservice.Fail(webUnitAgentGone, "the Agent on this service is deleted or paused"))
		return
	}
	wake, err := caller.host.WakeByOwner(r.Context(), caller.owner, id, r.PathValue("notice"), caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	go s.wakeWebUnitAgent(caller.host, webunit.Event{Unit: wake.Unit, Owner: wake.Owner, Agent: wake.Agent, Wake: &wake})
	writeJSON(w, http.StatusAccepted, map[string]any{"wake": webunit.NoticeWake{State: webunit.WakeAsking, ByOwner: true}})
}

// webUnitAgentGone refuses asking an Agent that cannot be asked.
const webUnitAgentGone = "AGENT_UNAVAILABLE"

// webUnitWakeAgentReady reports whether the Agent on a service can be asked:
// it is there, it runs, and it is the service owner's to ask.
func (m *Manager) webUnitWakeAgentReady(agent, ownerKey string) bool {
	owner, ok := ownerScopeOfKey(ownerKey)
	if !ok || agent == "" {
		return false
	}
	a, ok := m.studio.get(agent)
	if !ok || a.Status != "ready" {
		return false
	}
	theirs, owned := m.studio.ownerOf(a.ID)
	return !owned || owner != nil && theirs == *owner
}

// handleDismissWebUnitNotice puts one of a service's notices away from its
// page ("知道了"), unless its Agent is looking into it still.
func (s *Server) handleDismissWebUnitNotice(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := caller.host.DismissNotice(r.Context(), caller.owner, id, r.PathValue("notice"), caller.name); err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.activity.publish([]string{"owner\x00" + caller.owner}, activityNudge{Kind: nudgeWebUnit, What: "dismissed", UnitID: id})
	w.WriteHeader(http.StatusNoContent)
}
