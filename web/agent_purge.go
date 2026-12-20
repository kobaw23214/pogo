package web

// 删除 Agent. Deleting an Agent deletes everything it had, every account's:
// "Agent 一旦被删除，对应的一切东西都应该删除" (the user, 2026-12-05). Only its
// author may delete it (authorsStudioAgent), as before; its usage stays in
// .usage, and the registry keeps its shell — id, name, deleted, when — so the
// id is never given out again and the usage still names something.
//
// It is done the way a workflow's 彻底删除 is (agent_workflow_purge.go):
//
//   - It starts by marking the Agent deleted, which stops every new
//     conversation and run (studioStore.permit), and writing its entry in
//     agent-purges.json (agent_purge_log.go). From then on the Agent is
//     "删除中" in its author's list until the last step removes the entry.
//   - The steps below run in order and each can be repeated: what is already
//     gone is skipped. One that fails stops the deletion where it is, with
//     what failed in the entry; asking again, or the server's next start,
//     goes through the steps again from the first.
//   - Conversations still answering are stopped and waited for first:
//     Manager.Delete refuses one that is running.
//
// What stays after a deletion, by design: the usage ledger (.usage); the
// registry's shell (id, name, deleted) and the catalog's tombstone ids, so an
// id is never given out again; the audit rows in units.db, with the Agent's
// id and its conversations' ids scrubbed; the operation receipts of its
// removed Web services in registry.json (service id, action, status, time),
// and the digests of the scopes deleted there; the account-level MCP event
// grants, which are the account's, not the Agent's; SQLite's free pages; the
// observability call records in mcplog.db until their retention ends (30
// days by default); and the builds on the runner made before a service had
// an id, until the runner's retention prunes them. Of a Web service that
// lives on because it was moved to another Agent before the deletion: the
// version requests decided on, with their decision and without the Agent's
// part (ForgetAgent); the versions' own notes, which stay with the versions
// as their descriptions; and, for one kept from one of the Agent's
// conversations, its identity: units.session and its webservice record keep
// that conversation's id, because it addresses the service. And the copies
// of the Agent's services an account opened in another Agent's conversation,
// which are files in that Agent's folder. Anything else of the Agent's still
// there when the deletion ends is a leftover.
//
// The deletion does not end ahead of the Web services. While their store
// cannot be reached (webServicesHost) — it could not be opened at start
// (webunit.Missing), or its host is closed, as at shutdown — a deletion is
// not begun for an Agent that is not marked deleted yet; one under way, and
// one asked for an Agent an older version marked deleted (it begins), waits
// at web_services rather than report done with the services, their
// containers and data left behind. The last step looks once more for a
// service made or moved onto the Agent meanwhile, and for what a tab still
// open on one of its conversations wrote of them since the web_services step.
//
// A new kind of thing an Agent has — the connection tokens issued per Agent,
// for one — is a new row in agentPurgeSteps.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/sentinel"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// agentPurge is one deletion in progress.
type agentPurge struct {
	s  *Server
	id string
	// by is the account that asked, for the records the services keep.
	by string
}

// agentPurgeStep is one row of the table.
type agentPurgeStep struct {
	// Key is what the progress entry records; Label is what the person is
	// told when the deletion stops there.
	Key, Label string
	Run        func(context.Context, *agentPurge) error
}

// agentPurgeSteps is the order of deleting an Agent: first what could start
// new work, then what is running, then the workflows with their history (each
// account's, through the workflow purge), the standing Web services, the
// rooms (a room the Agent was created with is dissolved, one it was added to
// loses it), every account's conversations with it (Manager.Delete, which
// takes their uploads, shares, websites, subagents and the rest), the
// schedules and sentinels with their records, its folders and assistant
// files, the per-Agent references (shortcuts, bookmarks, the skills it wrote,
// its starters' files), the rest of the task ledger, and last the registry.
var agentPurgeSteps = []agentPurgeStep{
	{"triggers", "停止定时任务、哨兵和事件触发", purgeTriggers},
	{"answers", "停止正在进行的回答和运行", purgeAnswers},
	{"workflows", "删除工作流", purgeWorkflows},
	{"web_services", "删除常驻 Web 服务", purgeWebServices},
	{"rooms", "解散或退出群聊", purgeRooms},
	{"sessions", "删除会话", purgeSessions},
	{"schedules", "删除定时任务", purgeSchedules},
	{"sentinels", "删除哨兵", purgeSentinels},
	{"files", "删除 Agent 的文件夹和助理记录", purgeFiles},
	{"references", "清理快捷区、书签和 Agent 写的技能", purgeReferences},
	{"ledger", "删除任务账本里的记录", purgeLedger},
	{"registry", "收尾", purgeRegistry},
}

// agentPurgeFault, set by tests only, runs before each step and stops the
// deletion there with what it returns: a step that fails part way.
var agentPurgeFault atomic.Pointer[func(step string) error]

// agentPurgeWait is how long a deletion waits for the Agent's answers and runs
// to stop before it stops itself, to be asked again later.
var agentPurgeWait = 30 * time.Second

// agentPurgeBusyError is a step that cannot go on while something of the
// Agent's is still under way; asking again later finishes it.
type agentPurgeBusyError struct{ what string }

func (e *agentPurgeBusyError) Error() string { return e.what }

func purgeBusy(what string) error { return &agentPurgeBusyError{what} }

// What a step says when it has to wait: whole sentences, so that the page
// can say them in the person's language (host-error-templates.json).
const (
	purgeBusySessions  = "有会话还在回答，请稍后再点一次接着删除"
	purgeBusyWorkflows = "有工作流还在运行，请稍后再点一次接着删除"
	purgeBusyTasks     = "任务中心里还有它的任务没结束，请稍后再点一次接着删除"
	purgeBusySchedules = "有定时任务还在执行，请稍后再点一次接着删除"
	purgeBusySentinels = "哨兵还有一批事件在处理，请稍后再点一次接着删除"
	purgeBusyServices  = "Web 服务还在删除，请稍后再点一次接着删除"
	// The store of the Web services cannot be reached: their services,
	// containers and data are there and cannot be deleted, so the deletion
	// waits rather than end with them left behind. The store is opened at
	// start only: an administrator mends it and starts the server again.
	purgeBusyServiceStore = "Web 服务的记录读不到，需要管理员处理好后再点一次接着删除"
)

// purgeFailed is what the person is told of a step that failed on something
// other than waiting: the details (paths, the system's own words) are for
// the server's log, not the page.
const purgeFailed = "有些内容没删掉，原因记在服务器日志里，请稍后再点一次接着删除"

// purgeSaid is the reason a stopped deletion gives on the page.
func purgeSaid(err error) error {
	var busy *agentPurgeBusyError
	if errors.As(err, &busy) {
		return busy
	}
	return errors.New(purgeFailed)
}

func purgeBusyService(name string) error {
	return purgeBusy(fmt.Sprintf("Web 服务「%s」正在构建、启用、启动或停止，请稍后再点一次接着删除", name))
}

func purgeBusyRoom(title string) error {
	return purgeBusy(fmt.Sprintf("群聊「%s」里还有 Agent 在工作，请等它做完再点一次接着删除", title))
}

// ---- the steps ---------------------------------------------------------------

// purgeTriggers stops what would start new work: the Agent's schedules are
// switched off, its sentinels paused and their collectors stopped, and the
// event bindings of its workflows paused.
func purgeTriggers(_ context.Context, p *agentPurge) error {
	m := p.s.mgr
	st := p.s.scheduleStore()
	jobs, err := st.AgentJobs(p.id)
	if err != nil {
		return fmt.Errorf("定时任务: %w", err)
	}
	for _, j := range jobs {
		if j.Enabled {
			if err = schedule.SetEnabled(st, j.ID, false); err != nil {
				return fmt.Errorf("定时任务 %s: %w", j.ID, err)
			}
		}
	}
	if db, err := m.sentinelDatabase(); err != nil {
		return fmt.Errorf("哨兵: %w", err)
	} else if db != nil {
		watches, err := db.AgentWatches(p.id)
		if err != nil {
			return fmt.Errorf("哨兵: %w", err)
		}
		for _, w := range watches {
			if w.Enabled {
				m.sentinels.mu.Lock()
				_, err = db.SetEnabled(w.ID, false)
				m.sentinels.mu.Unlock()
				if err != nil && !errors.Is(err, sentinel.ErrNotFound) {
					return fmt.Errorf("哨兵 %s: %w", w.ID, err)
				}
			}
			m.sentinels.stopWatch(w.ID)
		}
	}
	db, err := m.taskRuns.database(false)
	if err != nil {
		return fmt.Errorf("任务账本: %w", err)
	}
	if db != nil {
		if err = db.PauseAgentEvents(p.id); err != nil {
			return fmt.Errorf("事件触发: %w", err)
		}
	}
	if p.s.events != nil {
		p.s.events.wake()
	}
	return nil
}

// purgeAnswers stops what is running and waits until it has: every
// conversation's answer, every unfinished workflow Run (those waiting for a
// confirmation included) and every queued or running task.
func purgeAnswers(ctx context.Context, p *agentPurge) error {
	deadline := time.Now().Add(agentPurgeWait)
	var lastStop time.Time
	for {
		// Asked again now and then: a run can start between the Agent being
		// marked deleted and the first pass, and a stop can race with it.
		if time.Since(lastStop) >= time.Second {
			p.s.stopAgentWork(p.id)
			lastStop = time.Now()
		}
		what, err := p.s.agentStillWorking(p.id)
		if err != nil {
			return err
		}
		if what == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return purgeBusy(what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// stopAgentWork asks everything of the Agent's that is running to stop. It
// can be repeated; each pass catches what the last one raced with.
func (s *Server) stopAgentWork(aid string) {
	m := s.mgr
	if db, err := m.taskRuns.database(false); err == nil && db != nil {
		if runs, err := db.AgentUnfinishedRuns(aid); err == nil {
			for _, r := range runs {
				_, _ = db.AWCancel(r.OwnerID, aid, r.WorkflowID, r.RunID)
				if segments, err := db.AWExecutions(r.OwnerID, aid, r.WorkflowID, r.RunID); err == nil {
					for _, seg := range segments {
						if seg.Status == taskqueue.Queued || seg.Status == taskqueue.Running {
							_, _ = m.taskRuns.cancel(seg.ID, seg.Revision)
						}
					}
				}
			}
		}
		if queue, err := db.List(taskqueue.Filter{AgentID: aid, ActiveOnly: true}); err == nil {
			for _, q := range queue {
				_, _ = m.taskRuns.cancel(q.ID, q.Revision)
			}
		}
	}
	m.cancelStudioRuns(aid)
}

// agentStillWorking says what of the Agent's has not stopped yet, as the
// sentence the deletion stops with; "" when nothing.
func (s *Server) agentStillWorking(aid string) (string, error) {
	m := s.mgr
	m.mu.Lock()
	var mine []*Session
	for _, sess := range m.sessions {
		if sess.studioID == aid {
			mine = append(mine, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range mine {
		if sess.Active() {
			return purgeBusySessions, nil
		}
	}
	db, err := m.taskRuns.database(false)
	if err != nil {
		return "", err
	}
	if db != nil {
		runs, err := db.AgentUnfinishedRuns(aid)
		if err != nil {
			return "", err
		}
		if len(runs) > 0 {
			return purgeBusyWorkflows, nil
		}
		queue, err := db.List(taskqueue.Filter{AgentID: aid, ActiveOnly: true})
		if err != nil {
			return "", err
		}
		if len(queue) > 0 {
			return purgeBusyTasks, nil
		}
	}
	jobs, err := s.scheduleStore().AgentJobs(aid)
	if err != nil {
		return "", err
	}
	running := m.SchedRunning()
	for _, j := range jobs {
		if running[j.ID] {
			return purgeBusySchedules, nil
		}
	}
	return "", nil
}

// purgeWorkflows deletes every account's workflows on the Agent with their
// history: definitions, versions, Runs with their conversations, folders
// and artifacts, and event bindings (awPurge). First it takes the Agent out
// of every account's task inbox, while the executions of its workflows are
// still the Agent's in the task center: once they go, their ids there could
// not be told from another Agent's.
func purgeWorkflows(_ context.Context, p *agentPurge) error {
	if err := p.s.purgeAgentFromTaskInboxes(p.id); err != nil {
		return err
	}
	db, err := p.s.mgr.taskRuns.database(false)
	if err != nil || db == nil {
		return err
	}
	workflows, err := db.AgentWorkflows(p.id)
	if err != nil {
		return err
	}
	for _, w := range workflows {
		owner, ok := parseOwnerKey(w.OwnerID)
		if !ok {
			return fmt.Errorf("工作流 %s 的账号记录无法识别", w.WorkflowID)
		}
		d, err := db.AWGet(w.OwnerID, p.id, w.WorkflowID)
		if errors.Is(err, taskqueue.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("工作流 %s: %w", w.WorkflowID, err)
		}
		if err = p.s.awPurge(owner, p.id, w.WorkflowID, d.Revision, false); err != nil {
			if errors.Is(err, taskqueue.ErrConflict) {
				return purgeBusy(purgeBusyWorkflows)
			}
			return fmt.Errorf("工作流「%s」: %w", d.Name, err)
		}
	}
	if p.s.events != nil {
		p.s.events.wake()
	}
	return nil
}

// purgeWebServices deletes the standing Web services on the Agent, every
// account's, with their data. One its owner wanted kept was to be moved to
// another Agent first (the delete dialog says so). It waits a moment for the
// ones whose deletion finishes in the background.
func purgeWebServices(ctx context.Context, p *agentPurge) error {
	host, unreachable := p.s.mgr.webServicesHost()
	if unreachable {
		return purgeBusy(purgeBusyServiceStore)
	}
	if host == nil {
		return nil
	}
	deadline := time.Now().Add(agentPurgeWait)
	for {
		units, err := host.OnAgent(ctx, p.id)
		if err != nil {
			return err
		}
		if len(units) == 0 {
			return p.forgetInWebServices(ctx, host)
		}
		for _, u := range units {
			if u.Busy() {
				return purgeBusyService(u.View.Name)
			}
		}
		for _, u := range units {
			if _, err := host.Delete(ctx, u.Owner, u.View.ID, p.by); err != nil {
				var refused *webservice.Error
				if errors.As(err, &refused) && refused.Code == webunit.CodeUnitBusy {
					return purgeBusyService(u.View.Name)
				}
				return fmt.Errorf("Web 服务「%s」: %w", u.View.Name, err)
			}
		}
		if time.Now().After(deadline) {
			return purgeBusy(purgeBusyServices)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// webServicesHost is the host of the Web services' units, and whether their
// store cannot be reached: Web services are configured and it could not be
// opened at start (webunit.Missing), or its host was closed, as at shutdown.
// The host is nil then, as it is without Web services, so nil alone does not
// say that there is nothing to delete. serve.go serves the store, or notes it
// unserved, before the Manager is made, so a configured manager has no host
// in those two cases only.
func (m *Manager) webServicesHost() (host *webunit.Host, unreachable bool) {
	host = webunit.Of(m.cfg.WebServices)
	return host, host == nil && m.cfg.WebServices != nil
}

// forgetInWebServices takes off the Web services that live on what their
// store still keeps of the Agent: its asks, its conversations' orders and
// its undecided proposals, which name it without being one of its services
// (ForgetAgent, with its conversations, whose bindings last until the
// registry step); and the records of the working copies in its folders and
// in the folders below them (a conversation can work in one), of a service
// moved away or of another Agent's opened from its panel, which would
// otherwise outlive the folders (ForgetWorkspaces). The copies of its
// services that an account opened in another Agent's conversation are files
// in that Agent's folder and stay; their records went with the services.
// Both can be repeated.
func (p *agentPurge) forgetInWebServices(ctx context.Context, host *webunit.Host) error {
	if err := host.ForgetAgent(ctx, p.id, slices.Sorted(maps.Keys(p.s.mgr.studio.conversationsOf(p.id, nil)))); err != nil {
		return err
	}
	return host.ForgetWorkspaces(ctx, p.s.mgr.agentFolders(p.id))
}

// agentFolders is the Agent's folder in every workspace root purgeFiles
// walks: each account's, each room's and the server's own. None for an id
// that is not the generated shape, which would not stay inside a root.
func (m *Manager) agentFolders(aid string) []string {
	if !validAgentDirName(aid) {
		return nil
	}
	var out []string
	for _, root := range m.memoryAccountRoots() {
		out = append(out, filepath.Join(root, "agents", aid))
	}
	return out
}

// purgeRooms dissolves the rooms the Agent was created with, as deleting a
// room's first conversation does, and takes it out of the rooms it was added
// to.
func purgeRooms(_ context.Context, p *agentPurge) error {
	for _, room := range p.s.rooms.withAgent(p.id) {
		if room.AgentID == p.id {
			for _, sid := range room.sessionIDs()[1:] {
				if sess := p.s.mgr.loadedSession(sid); sess != nil && sess.Active() {
					return purgeBusyRoom(room.Title)
				}
			}
			if err := p.s.mgr.Delete(room.SessionID); err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("群聊「%s」: %w", room.Title, err)
			}
			if err := p.s.dissolveRoomRest(room); err != nil {
				return fmt.Errorf("群聊「%s」: %w", room.Title, err)
			}
			continue
		}
		if _, status, err := p.s.removeRoomAgent(room, p.id, p.by); err != nil && status != http.StatusNotFound {
			if status == http.StatusConflict {
				return purgeBusyRoom(room.Title)
			}
			return fmt.Errorf("群聊「%s」: %w", room.Title, err)
		}
	}
	return nil
}

// purgeSessions deletes every account's conversations with the Agent:
// background ones (schedules, sentinels, assistant mode) included.
func purgeSessions(_ context.Context, p *agentPurge) error {
	m := p.s.mgr
	ids := m.studio.conversationsOf(p.id, nil)
	order := make([]string, 0, len(ids))
	for id := range ids {
		order = append(order, id)
	}
	slices.Sort(order)
	for _, id := range order {
		if !validID(id) {
			continue
		}
		tp := m.transcriptPath(id)
		if _, err := os.Stat(tp); errors.Is(err, os.ErrNotExist) {
			// Deleted before, perhaps by a version that left some of it
			// behind: what can still be found by its id goes now.
			b, _ := m.studio.binding(id)
			if err := m.removeSessionData(id, b.Owner, sessionLeftovers{}); err != nil {
				return fmt.Errorf("会话 %s: %w", id, err)
			}
			m.afterSessionRemoved(id, tp, b.Owner)
			continue
		}
		if err := m.Delete(id); err != nil && !errors.Is(err, ErrNotFound) {
			if errors.Is(err, ErrRunActive) {
				return purgeBusy(purgeBusySessions)
			}
			return fmt.Errorf("会话 %s: %w", id, err)
		}
		if _, err := os.Stat(m.transcriptPath(id)); err == nil {
			return fmt.Errorf("会话 %s 还在，请稍后再点一次接着删除", id)
		}
	}
	return nil
}

// purgeSchedules deletes the Agent's schedules with their run records.
func purgeSchedules(_ context.Context, p *agentPurge) error {
	st := p.s.scheduleStore()
	jobs, err := st.AgentJobs(p.id)
	if err != nil {
		return err
	}
	running := p.s.mgr.SchedRunning()
	backend, berr := p.s.scheduleBackend(schedule.DefaultDir())
	if berr != nil {
		backend = nil
	}
	for _, j := range jobs {
		if running[j.ID] {
			return purgeBusy(purgeBusySchedules)
		}
		if _, err := schedule.PurgeJob(st, backend, j); err != nil {
			return fmt.Errorf("定时任务 %s: %w", j.ID, err)
		}
	}
	return nil
}

// purgeSentinels deletes the Agent's sentinels with their events and batches,
// and the script bundles copied for them.
func purgeSentinels(_ context.Context, p *agentPurge) error {
	m := p.s.mgr
	db, err := m.sentinelDatabase()
	if err != nil || db == nil {
		return err
	}
	watches, err := db.AgentWatches(p.id)
	if err != nil {
		return err
	}
	for _, w := range watches {
		m.sentinels.stopWatch(w.ID)
	}
	if err = db.PurgeAgent(p.id); err != nil {
		if errors.Is(err, sentinel.ErrBatchActive) {
			return purgeBusy(purgeBusySentinels)
		}
		return err
	}
	root, err := os.OpenRoot(m.cfg.SessionDir)
	if err != nil {
		return err
	}
	defer root.Close()
	scripts := filepath.Join(m.cfg.SessionDir, "sentinels", "scripts")
	for _, w := range watches {
		// Only a bundle where this server copies them (sentinel_tools.go).
		if w.ScriptDir == "" || filepath.Dir(filepath.Clean(w.ScriptDir)) != scripts || !strings.HasPrefix(filepath.Base(w.ScriptDir), "script-") {
			continue
		}
		if err := root.RemoveAll(filepath.Join("sentinels", "scripts", filepath.Base(w.ScriptDir))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// purgeFiles deletes the Agent's folder in every workspace root — each
// account's, each room's and the server's own (an MCP-exported Agent's) —
// with what the roots' file journals and checkpoint indexes list of it, its
// memory, the assistant files named after it in every account's assistant
// folder (<id>.*: assistant mode's ledger and its archive, rules, approvals,
// memory, preferences), what the accounts' shared assistant files keep of it
// (super.ledger.json, task-inbox.json, approval-modes.json:
// agent_purge_assistant.go), its starters' files and its Skill bindings.
func purgeFiles(_ context.Context, p *agentPurge) error {
	m := p.s.mgr
	if !validAgentDirName(p.id) {
		return errors.New("invalid Agent id")
	}
	rel := filepath.Join("agents", p.id)
	for _, root := range m.memoryAccountRoots() {
		if err := removeBeneath(m.cfg.Cwd, filepath.Join(root, "agents"), p.id); err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(root, rel), err)
		}
		if journal := m.journalIfAny(root); journal != nil {
			journal.ForgetUnder(filepath.ToSlash(rel))
		}
		// Best effort, as checkpoints are: an unusable repository keeps no
		// deletion waiting (checkpoint.go).
		if shadow := m.shadowIfAny(root); shadow != nil {
			if err := shadow.Untrack(filepath.ToSlash(rel)); err != nil {
				slog.Warn("agent purge: could not take the Agent's folder out of a checkpoint index", "agent", p.id, "root", root, "err", err)
			}
		}
	}
	m.removeAgentMemory(p.id)
	if err := m.removeAgentAssistantFiles(p.id); err != nil {
		return err
	}
	if err := p.s.purgeAgentFromAssistantFiles(p.id); err != nil {
		return err
	}
	starters := sha256.Sum256([]byte("agent:" + p.id))
	if err := removeBeneath(m.cfg.SessionDir, filepath.Join(m.cfg.SessionDir, ".starter-assets"), hex.EncodeToString(starters[:])); err != nil {
		return fmt.Errorf("开场问题的文件: %w", err)
	}
	if m.cfg.SkillRuntime != nil {
		if err := m.cfg.SkillRuntime.PurgeAgentBindings(p.id); err != nil {
			return fmt.Errorf("技能绑定: %w", err)
		}
	}
	return nil
}

// removeBeneath removes name inside dir, opening dir without following a
// link anywhere beneath base; a dir that is not there has nothing to remove.
func removeBeneath(base, dir, name string) error {
	// A folder that is not there, or is a link (to somewhere that is not
	// this root's), holds nothing to remove here.
	if st, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) || err == nil && st.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	parent, err := tools.OpenDirIn(dir, base, true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer parent.Close()
	if err = parent.RemoveAll(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// removeAgentAssistantFiles removes every file named after the Agent in
// every account's assistant folder: <id>.<anything>, so what a later version
// keeps there per Agent (a rule group's file, for one) goes too.
func (m *Manager) removeAgentAssistantFiles(aid string) error {
	base := filepath.Join(m.cfg.SessionDir, "assistant")
	handle, err := tools.OpenDirIn(base, m.cfg.SessionDir, true)
	if err != nil {
		if _, statErr := os.Lstat(base); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer handle.Close()
	accounts, err := memoryEntries(handle)
	if err != nil {
		return err
	}
	m.assistant.mu.Lock()
	defer m.assistant.mu.Unlock()
	for _, account := range accounts {
		if !account.IsDir() {
			continue
		}
		dir, err := handle.OpenRoot(account.Name())
		if err != nil {
			return err
		}
		files, err := memoryEntries(dir)
		if err == nil {
			for _, f := range files {
				if f.IsDir() || !strings.HasPrefix(f.Name(), aid+".") {
					continue
				}
				if rerr := dir.Remove(f.Name()); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
					err = rerr
					break
				}
				path := filepath.Join(base, account.Name(), f.Name())
				m.assistant.catalogs.Delete(path + "\x00list")
				m.assistant.catalogs.Delete(path + "\x00work")
			}
		}
		dir.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// purgeReferences removes what is kept per account and Agent outside the
// workspaces: the shortcut library and its files, the browser bookmarks and
// the Skills the Agent wrote. Their files are named after a digest of the
// account and the Agent, so each account that may have had them is asked.
func purgeReferences(_ context.Context, p *agentPurge) error {
	m := p.s.mgr
	dir := m.cfg.SessionDir
	if dir == "" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	remove := func(rel string, all bool) error {
		var err error
		if all {
			err = root.RemoveAll(rel)
		} else {
			err = root.Remove(rel)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	shortcutsMu.Lock()
	defer shortcutsMu.Unlock()
	browserBookmarksMu.Lock()
	defer browserBookmarksMu.Unlock()
	scopes := map[string]bool{}
	for _, owner := range p.s.purgeOwners(p.id) {
		scope, err := shortcutScopeID(owner, p.id)
		if err != nil {
			continue
		}
		scopes[scope] = true
		if bookmarks, err := browserBookmarkAccountID(owner, p.id); err == nil {
			if err := remove(filepath.Join("browser-bookmarks", "agents", bookmarks+".json"), false); err != nil {
				return fmt.Errorf("书签: %w", err)
			}
		}
	}
	// A shortcut library names its Agent: one of an account this server no
	// longer knows of is found that way.
	if f, err := root.Open("user-shortcuts"); err == nil {
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, e := range entries {
			if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".json" {
				continue
			}
			raw, err := readRootLimited(root, filepath.Join("user-shortcuts", e.Name()), shortcutsMaxBody*2)
			if err != nil {
				continue
			}
			var doc struct {
				ScopeID string `json:"scope_id"`
				AgentID string `json:"agent_id"`
			}
			if json.Unmarshal(raw, &doc) == nil && doc.AgentID == p.id && doc.ScopeID+".json" == e.Name() {
				scopes[doc.ScopeID] = true
			}
		}
	}
	for scope := range scopes {
		if err := remove(filepath.Join("user-shortcuts", scope+".json"), false); err != nil {
			return fmt.Errorf("快捷区: %w", err)
		}
		if err := remove(filepath.Join(".shortcut-assets", scope), true); err != nil {
			return fmt.Errorf("快捷区的文件: %w", err)
		}
		authored := sha256.Sum256([]byte("pogo-authored-skills-v1:" + scope))
		if err := remove(filepath.Join("authored-skills", hex.EncodeToString(authored[:])+".json"), false); err != nil {
			return fmt.Errorf("Agent 写的技能: %w", err)
		}
	}
	return nil
}

// purgeOwners is every account that may have kept something of the Agent:
// the owners of its conversations, its author, the accounts and rooms this
// server knows, and the single-user owner.
func (s *Server) purgeOwners(aid string) []*identity.Scope {
	seen := map[string]bool{}
	var out []*identity.Scope
	add := func(owner *identity.Scope) {
		if owner != nil && !owner.Valid() {
			return
		}
		key := sessionResultOwnerKey(owner)
		if !seen[key] {
			seen[key] = true
			out = append(out, owner)
		}
	}
	add(nil)
	for _, owner := range s.mgr.studio.bindingOwners(aid) {
		add(owner)
	}
	if owner, ok := s.mgr.studio.ownerOf(aid); ok {
		add(&owner)
	}
	for _, name := range s.auth.usernames() {
		scope := identity.LocalScope(name)
		add(&scope)
	}
	for _, room := range s.rooms.all() {
		scope := room.scope()
		add(&scope)
	}
	return out
}

// purgeLedger removes the Agent's remaining rows in the task ledger: its
// schedules' and sentinels' executions in the task center and the edit
// receipts of its workflows. Usage is not there and stays.
func purgeLedger(_ context.Context, p *agentPurge) error {
	db, err := p.s.mgr.taskRuns.database(false)
	if err != nil || db == nil {
		return err
	}
	if err = db.PurgeAgentRows(p.id); errors.Is(err, taskqueue.ErrAgentBusy) {
		return purgeBusy(purgeBusyTasks)
	}
	return err
}

// purgeRegistry ends it: the Agent's definition is reduced to its shell,
// with its conversations' bindings, and its owner entry goes — last, since
// the entry is what lets its author see the deletion and ask for it again.
// Its progress entry is removed after this step.
//
// It looks once more for Web services on the Agent first, as the workflows
// step's database does for workflows (taskqueue PurgeAgentRows): one made or
// moved onto it after the web_services step (web_units.go checks the Agent,
// then creates) would otherwise stay with no Agent. The next pass starts at
// the first step and deletes it. With none, it takes off the services that
// live on once more what the web_services step took (forgetInWebServices):
// until the sessions step, a tab still open on one of its conversations can
// write orders, audit lines and working copies for it.
func purgeRegistry(ctx context.Context, p *agentPurge) error {
	host, unreachable := p.s.mgr.webServicesHost()
	if unreachable {
		return purgeBusy(purgeBusyServiceStore)
	}
	if host != nil {
		units, err := host.OnAgent(ctx, p.id)
		if err != nil {
			return err
		}
		if len(units) > 0 {
			return purgeBusy(purgeBusyServices)
		}
		if err := p.forgetInWebServices(ctx, host); err != nil {
			return err
		}
	}
	if err := p.s.mgr.studio.shellAgent(p.id); err != nil {
		return err
	}
	return p.s.mgr.studio.forgetOwner(p.id)
}

// ---- running it -----------------------------------------------------------------

// agentPurges are the deletions running in this process, one per Agent.
type agentPurges struct {
	mu      sync.Mutex
	running map[string]*agentPurgeRun
	log     *agentPurgeLog
}

type agentPurgeRun struct {
	done chan struct{}
	err  error
}

// startAgentPurge starts deleting an Agent that is marked deleted and has its
// progress entry, or joins the deletion already running.
func (s *Server) startAgentPurge(aid, by string) *agentPurgeRun {
	s.purges.mu.Lock()
	defer s.purges.mu.Unlock()
	if run, ok := s.purges.running[aid]; ok {
		return run
	}
	if s.purges.running == nil {
		s.purges.running = map[string]*agentPurgeRun{}
	}
	run := &agentPurgeRun{done: make(chan struct{})}
	s.purges.running[aid] = run
	go func() {
		run.err = s.runAgentPurge(aid, by)
		s.purges.mu.Lock()
		delete(s.purges.running, aid)
		s.purges.mu.Unlock()
		close(run.done)
	}()
	return run
}

// runAgentPurge goes through the steps in order and stops at the first that
// fails, recording where and why.
func (s *Server) runAgentPurge(aid, by string) error {
	if a, ok := s.mgr.studio.agentRecord(aid); !ok || !a.Deleted {
		// The entry was written and the Agent never marked: its deletion
		// never began, and nothing of it is touched.
		_ = s.purges.log.finish(aid)
		return ErrNotFound
	}
	p := &agentPurge{s: s, id: aid, by: by}
	ctx := context.Background()
	for _, step := range agentPurgeSteps {
		if err := s.purges.log.at(aid, step.Key); err != nil {
			return err
		}
		err := error(nil)
		if fault := agentPurgeFault.Load(); fault != nil {
			err = (*fault)(step.Key)
		}
		if err == nil {
			err = step.Run(ctx, p)
		}
		if err != nil {
			stopped := fmt.Errorf("删除停在「%s」：%w", step.Label, purgeSaid(err))
			if lerr := s.purges.log.failed(aid, step.Key, stopped); lerr != nil {
				slog.Warn("agent purge: cannot record where it stopped", "agent", aid, "err", lerr)
			}
			slog.Warn("agent purge stopped", "agent", aid, "step", step.Key, "err", err)
			return stopped
		}
		if err := s.purges.log.done(aid, step.Key); err != nil {
			return err
		}
	}
	return s.purges.log.finish(aid)
}

// resumeAgentPurges finishes, at start, the deletions a stop of the server
// interrupted or that stopped on something that may have ended since.
func (s *Server) resumeAgentPurges() {
	ids, entries, err := s.purges.log.pending()
	if err != nil {
		slog.Warn("agent purge: cannot read the deletions in progress", "err", err)
		return
	}
	for _, aid := range ids {
		if _, ok := s.mgr.studio.agentRecord(aid); !ok {
			// Nothing of it is registered: nothing to finish.
			_ = s.purges.log.finish(aid)
			continue
		}
		<-s.startAgentPurge(aid, entries[aid].By).done
	}
}

// agentPurgeResponseWait is how long DELETE waits for a deletion to end
// before it answers that the deletion goes on (202).
var agentPurgeResponseWait = 20 * time.Second

func (s *Server) handleStudioDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("aid")
	if !s.authorsStudioAgent(r, id) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	a, ok := s.mgr.studio.agentRecord(id)
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	_, inProgress := s.purges.log.get(id)
	if a.Deleted && !inProgress {
		// Deleted before, by a version that kept everything; or done.
		if a.isShell() {
			writeErr(w, http.StatusNotFound, ErrNotFound)
			return
		}
	}
	// Both a first deletion and a manual retry need confirmation before
	// recording any intent that could be resumed on the next server start.
	if !s.confirmAgentDeletion(w, r) {
		return
	}
	if !a.Deleted {
		host, unreachable := s.mgr.webServicesHost()
		if unreachable {
			// Its services could not be deleted: the deletion would stop at
			// them with the Agent already gone from every list. Nothing is
			// touched until they can be reached.
			writeErr(w, http.StatusConflict, errors.New("Web 服务的记录读不到，需要管理员处理好后才能删除这个 Agent"))
			return
		}
		// A service in the middle of something is waited for before the
		// Agent is touched at all.
		if host != nil {
			units, err := host.OnAgent(r.Context(), id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			for _, u := range units {
				if u.Busy() {
					writeErr(w, http.StatusConflict, fmt.Errorf("Web 服务「%s」正在构建、启用、启动或停止，请稍后再删除这个 Agent", u.View.Name))
					return
				}
			}
		}
	}
	by := callerName(r)
	if err := s.purges.log.begin(id, a, by); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := s.mgr.studio.markDeleted(id); err != nil {
		if !inProgress {
			_ = s.purges.log.finish(id)
		}
		status := http.StatusInternalServerError
		if errors.Is(err, ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	run := s.startAgentPurge(id, by)
	select {
	case <-run.done:
	case <-time.After(agentPurgeResponseWait):
		writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "state": "deleting"})
		return
	case <-r.Context().Done():
		return
	}
	if run.err != nil {
		var busy *agentPurgeBusyError
		status := http.StatusInternalServerError
		if errors.As(run.err, &busy) {
			status = http.StatusConflict
		}
		writeErr(w, status, run.err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentDeletingView is an Agent being deleted, in its author's list.
type agentDeletingView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color,omitempty"`
	Icon      string `json:"icon,omitempty"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
	// Running: this process is at it now; otherwise it stopped, and Error
	// says where and why.
	Running bool   `json:"running"`
	Step    string `json:"step,omitempty"`
	Done    int    `json:"done"`
	Steps   int    `json:"steps"`
	Error   string `json:"error,omitempty"`
}

// deletingAgentsFor lists the Agents the request may delete that are being
// deleted.
func (s *Server) deletingAgentsFor(r *http.Request) []agentDeletingView {
	ids, entries, err := s.purges.log.pending()
	out := []agentDeletingView{}
	if err != nil {
		return out
	}
	s.purges.mu.Lock()
	running := make(map[string]bool, len(s.purges.running))
	for id := range s.purges.running {
		running[id] = true
	}
	s.purges.mu.Unlock()
	for _, id := range ids {
		if !s.authorsStudioAgent(r, id) {
			continue
		}
		e := entries[id]
		v := agentDeletingView{ID: id, Name: e.Name, Color: e.Color, Icon: e.Icon, StartedAt: e.StartedAt, UpdatedAt: e.UpdatedAt,
			Running: running[id], Step: e.Step, Done: len(e.Done), Steps: len(agentPurgeSteps)}
		if !v.Running {
			v.Error = e.Error
		}
		out = append(out, v)
	}
	return out
}

// ---- owner keys ----------------------------------------------------------------

// parseOwnerKey reads back an owner key (sessionResultOwnerKey): nil for the
// single-user owner.
func parseOwnerKey(key string) (*identity.Scope, bool) {
	if key == "single-user" {
		return nil, true
	}
	var parts []string
	rest := key
	for i := 0; i < 4; i++ {
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, false
		}
		value, err := strconv.Unquote(quoted)
		if err != nil {
			return nil, false
		}
		parts = append(parts, value)
		rest = rest[len(quoted):]
		if i < 3 {
			if !strings.HasPrefix(rest, "/") {
				return nil, false
			}
			rest = rest[1:]
		}
	}
	if rest != "" {
		return nil, false
	}
	scope := identity.Scope{AppID: parts[0], TenantID: parts[1], SubjectID: parts[2], ProjectID: parts[3]}
	if !scope.Valid() || sessionResultOwnerKey(&scope) != key {
		return nil, false
	}
	return &scope, true
}

// sentinelDatabase is the sentinel store when this server has one.
func (m *Manager) sentinelDatabase() (*sentinel.Store, error) {
	if m.sentinels == nil {
		return nil, nil
	}
	return m.sentinels.database(false)
}
