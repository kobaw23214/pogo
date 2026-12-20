package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/webunit"
)

// setAgentPurgeFault makes each deletion stop at step with err until the
// test ends or it is cleared.
func setAgentPurgeFault(t *testing.T, step string, err error) {
	t.Helper()
	fault := func(s string) error {
		if s == step {
			return err
		}
		return nil
	}
	agentPurgeFault.Store(&fault)
	t.Cleanup(func() { agentPurgeFault.Store(nil) })
}

type agentListing struct {
	Agents   []studioAgent       `json:"agents"`
	Deleting []agentDeletingView `json:"deleting"`
}

func (p *agentPurgeHarness) agentsOf(bearer string) agentListing {
	p.t.Helper()
	var out agentListing
	if err := json.Unmarshal(p.expect(bearer, http.MethodGet, "/api/manage/agents", "", http.StatusOK), &out); err != nil {
		p.t.Fatal(err)
	}
	return out
}

// smallAgent is an Agent of alice's with a conversation of each account, a
// workflow with a Run and a file in alice's folder for it.
func (p *agentPurgeHarness) smallAgent(name string) (studioAgent, []string, af.Run, string) {
	p.t.Helper()
	a := p.agentOf(aliceToken, name)
	var sessions []string
	for _, token := range []string{aliceToken, bobToken} {
		sid := p.studioConversationAs(token, a.ID)
		p.askedAndAnswered(token, sid, "问一个问题 "+sid, nil)
		sessions = append(sessions, sid)
	}
	d := awPurgeAgentFlow(p.t, p.muHarness, a.ID, "small-"+a.ID, "小流程")
	run := awPurgeCompletedTrial(p.t, p.muHarness, a.ID, sessions[0], d)
	folder := filepath.Join(p.mgr.UserRoot(identity.LocalScope("alice")), "agents", a.ID)
	writePurgeFixture(p.t, filepath.Join(folder, "draft.md"), "草稿")
	return a, sessions, run, folder
}

func TestAgentDeletionStoppedPartWayGoesOnWhenAskedAgain(t *testing.T) {
	p := newAgentPurgeHarness(t)
	a, sessions, run, folder := p.smallAgent("删到一半的助手")
	setAgentPurgeFault(t, "sessions", errors.New("磁盘暂时不可写（测试）"))

	body := p.deleteAgentAs(aliceToken, a.ID, http.StatusInternalServerError)
	if !strings.Contains(string(body), "删除停在「删除会话」："+purgeFailed) || strings.Contains(string(body), "磁盘暂时不可写") {
		t.Fatalf("the failure does not say where it stopped, in the page's words: %s", body)
	}
	// It stopped there: the Agent is deleted for everyone and is "删除中" in
	// its author's list with why; what came before is gone, what comes after
	// is not yet.
	listed := p.agentsOf(aliceToken)
	for _, agent := range listed.Agents {
		if agent.ID == a.ID {
			t.Fatal("a deleted Agent is still listed")
		}
	}
	if len(listed.Deleting) != 1 || listed.Deleting[0].ID != a.ID || listed.Deleting[0].Running || listed.Deleting[0].Step != "sessions" ||
		listed.Deleting[0].Error != "删除停在「删除会话」："+purgeFailed || listed.Deleting[0].Name != a.Name || listed.Deleting[0].Done != 5 {
		t.Fatalf("deleting: %+v", listed.Deleting)
	}
	if other := p.agentsOf(bobToken); len(other.Deleting) != 0 {
		t.Fatalf("bob sees alice's deletion: %+v", other.Deleting)
	}
	if _, err := os.Stat(p.mgr.transcriptPath(run.ExecutionSessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the workflow step before the failure did not delete the Run's conversation")
	}
	for _, sid := range sessions {
		if _, err := os.Stat(p.mgr.transcriptPath(sid)); err != nil {
			t.Fatalf("conversation %s went before its step: %v", sid, err)
		}
	}
	if !awExists(folder) {
		t.Fatal("the folder went before its step")
	}
	// Nothing new starts on it meanwhile.
	p.expect(aliceToken, http.MethodPost, "/api/apps/"+a.ID+"/sessions", "", http.StatusNotFound)
	if resp := p.doAs(bobToken, http.MethodPost, "/api/sessions/"+sessions[1]+"/messages", `{"prompt":"还在吗"}`); resp.StatusCode < 400 {
		t.Errorf("a conversation of the deleted Agent took a message: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Asked again, it goes on from the first step and ends.
	agentPurgeFault.Store(nil)
	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	for _, sid := range sessions {
		if _, err := os.Stat(p.mgr.transcriptPath(sid)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("conversation %s is still there", sid)
		}
	}
	if awExists(folder) {
		t.Error("the folder is still there")
	}
	if listed := p.agentsOf(aliceToken); len(listed.Deleting) != 0 {
		t.Errorf("still deleting: %+v", listed.Deleting)
	}
	if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}
}

func TestAgentDeletionFinishesAfterARestart(t *testing.T) {
	p := newAgentPurgeHarness(t)
	a, sessions, _, folder := p.smallAgent("重启后接着删的助手")
	setAgentPurgeFault(t, "files", errors.New("进程要退出了（测试）"))
	p.deleteAgentAs(aliceToken, a.ID, http.StatusInternalServerError)
	if _, ok := p.psrv.purges.log.get(a.ID); !ok || !awExists(folder) {
		t.Fatal("the deletion did not stop before the folder")
	}

	// The server stops and starts again over the same directories; nobody
	// asks, and the deletion finishes.
	agentPurgeFault.Store(nil)
	cfg := p.mgr.cfg
	p.srv.Close()
	p.mgr.Close()
	mgr, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)
	srv, err := NewServer(mgr, ServerOptions{Token: p.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	waitFor(t, 30*time.Second, func() bool {
		_, pending := srv.purges.log.get(a.ID)
		return !pending
	})
	if awExists(folder) {
		t.Error("the folder is still there after the restart")
	}
	for _, sid := range sessions {
		if _, err := os.Stat(mgr.transcriptPath(sid)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("conversation %s is still there", sid)
		}
	}
	if a, ok := mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}
	// Its memory was not taken for an orphan's and copied aside at start.
	if left := purgeMentions(t, a.ID, append([]string{a.ID}, sessions...), cfg.SessionDir, cfg.Cwd); len(left) != 0 {
		t.Errorf("the restart kept:\n%s", strings.Join(left, "\n"))
	}
}

func TestAgentDeletionWaitsForABusyWebService(t *testing.T) {
	p := newAgentPurgeHarness(t)
	a := p.agentOf(aliceToken, "有站点的助手")
	id := p.unitOn(aliceToken, a.ID, "正在忙的站点")
	host := webunit.Of(p.managed)
	busy := func() bool {
		units, err := host.OnAgent(context.Background(), a.ID)
		return err == nil && len(units) == 1 && units[0].Busy()
	}
	// The service is being stopped and cannot be yet.
	p.runner.mu.Lock()
	p.runner.stuck = true
	p.runner.mu.Unlock()
	p.expect(aliceToken, http.MethodPost, "/api/web-units/"+id+"/stop", "{}", http.StatusOK)
	waitFor(t, 10*time.Second, busy)

	body := p.deleteAgentAs(aliceToken, a.ID, http.StatusConflict)
	if !strings.Contains(string(body), "正在构建、启用、启动或停止") || !strings.Contains(string(body), "正在忙的站点") {
		t.Fatalf("refusal: %s", body)
	}
	// Nothing was touched: the Agent is there and is no deletion.
	if _, ok := p.mgr.studio.get(a.ID); !ok {
		t.Fatal("a refused deletion marked the Agent deleted")
	}
	if _, pending := p.psrv.purges.log.get(a.ID); pending {
		t.Fatal("a refused deletion was recorded")
	}
	var preview agentDeletePreview
	if err := json.Unmarshal(p.expect(aliceToken, http.MethodGet, "/api/manage/agents/"+a.ID+"/delete-preview", "", http.StatusOK), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Blocked != "web_service_busy" || len(preview.WebServices) != 1 || !preview.WebServices[0].Busy {
		t.Fatalf("preview: %+v", preview)
	}

	p.runner.mu.Lock()
	p.runner.stuck = false
	p.runner.mu.Unlock()
	waitFor(t, 10*time.Second, func() bool { return !busy() })
	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	if units, err := host.OnAgent(context.Background(), a.ID); err != nil || len(units) != 0 {
		t.Fatalf("units left: %+v %v", units, err)
	}
}

// unitsLost are the two ways the server finds the store of the Web services
// out of reach: it could not be opened at start (webunit.Unserved), or its
// host was closed, as at shutdown, when webunit.Of is nil and
// webunit.Missing false, as they are without Web services.
var unitsLost = []struct {
	name string
	lose func(p *agentPurgeHarness, host *webunit.Host)
}{
	{"unserved", func(p *agentPurgeHarness, _ *webunit.Host) { webunit.Unserved(p.managed) }},
	{"closed", func(p *agentPurgeHarness, host *webunit.Host) {
		_ = host.Close()
		if webunit.Of(p.managed) != nil || webunit.Missing(p.managed) {
			p.t.Error("a closed host is still served, or said to be missing")
		}
	}},
}

// reopenUnits brings back the store of the Web services after it was lost
// (unitsLost), as a restart that opens it again does: the host that lost it
// is closed and a new one serves the store opened again.
func (p *agentPurgeHarness) reopenUnits(lost *webunit.Host) *webunit.Host {
	p.t.Helper()
	_ = lost.Close()
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(p.units, "units"), KeyFile: filepath.Join(p.units, "private", "unit-secrets.key"), Limits: webunit.Limits{PackageBytes: 1 << 20}})
	if err != nil {
		p.t.Fatal(err)
	}
	host := webunit.Serve(p.managed, store)
	p.t.Cleanup(func() { _ = host.Close() })
	if webunit.Missing(p.managed) {
		p.t.Fatal("the store is said to be missing")
	}
	return host
}

func (p *agentPurgeHarness) servicesOn(host *webunit.Host, agent string) []webunit.AgentUnit {
	p.t.Helper()
	units, err := host.OnAgent(context.Background(), agent)
	if err != nil {
		p.t.Fatal(err)
	}
	return units
}

func TestAgentDeletionRefusedWhileTheWebServicesCannotBeRead(t *testing.T) {
	for _, lost := range unitsLost {
		t.Run(lost.name, func(t *testing.T) {
			p := newAgentPurgeHarness(t)
			a := p.agentOf(aliceToken, "读不到站点的助手")
			id := p.unitOn(aliceToken, a.ID, "读不到的站点")
			host := webunit.Of(p.managed)
			service := p.servicesOn(host, a.ID)[0].View.ServiceID
			lost.lose(p, host)

			for range 2 {
				body := p.deleteAgentAs(aliceToken, a.ID, http.StatusConflict)
				if !strings.Contains(string(body), "Web 服务的记录读不到，需要管理员处理好后才能删除这个 Agent") {
					t.Fatalf("refusal: %s", body)
				}
			}
			// Nothing was touched: the Agent is there, is no deletion, and its
			// service runs.
			if _, ok := p.mgr.studio.get(a.ID); !ok {
				t.Fatal("a refused deletion marked the Agent deleted")
			}
			if _, pending := p.psrv.purges.log.get(a.ID); pending {
				t.Fatal("a refused deletion was recorded")
			}
			if listed := p.agentsOf(aliceToken); len(listed.Deleting) != 0 {
				t.Fatalf("deleting: %+v", listed.Deleting)
			}
			p.runner.mu.Lock()
			running := p.runner.running[service]
			p.runner.mu.Unlock()
			if !running {
				t.Fatal("the service was touched")
			}
			var preview agentDeletePreview
			if err := json.Unmarshal(p.expect(aliceToken, http.MethodGet, "/api/manage/agents/"+a.ID+"/delete-preview", "", http.StatusOK), &preview); err != nil {
				t.Fatal(err)
			}
			if preview.Blocked != "web_service_unreachable" {
				t.Fatalf("preview: %+v", preview)
			}

			host = p.reopenUnits(host)
			if units := p.servicesOn(host, a.ID); len(units) != 1 || units[0].View.ID != id {
				t.Fatalf("units: %+v", units)
			}
			p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
			if units := p.servicesOn(host, a.ID); len(units) != 0 {
				t.Fatalf("units left: %+v", units)
			}
		})
	}
}

func TestAgentDeletionWaitsAtTheWebServicesWhenTheirStoreGoes(t *testing.T) {
	for _, lost := range unitsLost {
		t.Run(lost.name, func(t *testing.T) {
			p := newAgentPurgeHarness(t)
			a := p.agentOf(aliceToken, "删除时读不到站点的助手")
			id := p.unitOn(aliceToken, a.ID, "删除时读不到的站点")
			sid := p.studioConversationAs(aliceToken, a.ID)
			p.askedAndAnswered(aliceToken, sid, "问一个问题", nil)
			host := webunit.Of(p.managed)
			// The store goes after the deletion began: the step before it is done.
			fault := func(step string) error {
				if step == "web_services" {
					lost.lose(p, host)
				}
				return nil
			}
			agentPurgeFault.Store(&fault)
			t.Cleanup(func() { agentPurgeFault.Store(nil) })

			stopped := "删除停在「删除常驻 Web 服务」：" + purgeBusyServiceStore
			body := p.deleteAgentAs(aliceToken, a.ID, http.StatusConflict)
			if !strings.Contains(string(body), stopped) {
				t.Fatalf("stopped: %s", body)
			}
			listed := p.agentsOf(aliceToken)
			if len(listed.Deleting) != 1 || listed.Deleting[0].Step != "web_services" || listed.Deleting[0].Error != stopped || listed.Deleting[0].Done != 3 {
				t.Fatalf("deleting: %+v", listed.Deleting)
			}
			// Nothing after their step was done, and once the store is back
			// its services are there.
			if _, err := os.Stat(p.mgr.transcriptPath(sid)); err != nil {
				t.Fatalf("the conversation went before its step: %v", err)
			}
			if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || a.isShell() {
				t.Fatalf("registry has %+v", a)
			}
			agentPurgeFault.Store(nil)
			host = p.reopenUnits(host)
			if units := p.servicesOn(host, a.ID); len(units) != 1 || units[0].View.ID != id {
				t.Fatalf("units: %+v", units)
			}

			// Asked again, it ends with them gone.
			p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
			if units := p.servicesOn(host, a.ID); len(units) != 0 {
				t.Fatalf("units left: %+v", units)
			}
			if _, err := os.Stat(p.mgr.transcriptPath(sid)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the conversation is still there: %v", err)
			}
			if listed := p.agentsOf(aliceToken); len(listed.Deleting) != 0 {
				t.Errorf("still deleting: %+v", listed.Deleting)
			}
			if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
				t.Errorf("registry has %+v", a)
			}
		})
	}
}

// The last step looks at the Web services once more: with their store out
// of reach it cannot tell whether one came onto the Agent meanwhile, so it
// stops at 收尾, the Agent not yet reduced to its shell, and goes on when
// asked again with the store back.
func TestAgentDeletionWaitsAtTheEndWhenTheWebServicesStoreGoes(t *testing.T) {
	for _, lost := range unitsLost {
		t.Run(lost.name, func(t *testing.T) {
			p := newAgentPurgeHarness(t)
			a := p.agentOf(aliceToken, "收尾时读不到站点的助手")
			p.unitOn(aliceToken, a.ID, "收尾前删掉的站点")
			sid := p.studioConversationAs(aliceToken, a.ID)
			p.askedAndAnswered(aliceToken, sid, "问一个问题", nil)
			host := webunit.Of(p.managed)
			fault := func(step string) error {
				if step == "registry" {
					lost.lose(p, host)
				}
				return nil
			}
			agentPurgeFault.Store(&fault)
			t.Cleanup(func() { agentPurgeFault.Store(nil) })

			stopped := "删除停在「收尾」：" + purgeBusyServiceStore
			body := p.deleteAgentAs(aliceToken, a.ID, http.StatusConflict)
			if !strings.Contains(string(body), stopped) {
				t.Fatalf("stopped: %s", body)
			}
			listed := p.agentsOf(aliceToken)
			if len(listed.Deleting) != 1 || listed.Deleting[0].Step != "registry" || listed.Deleting[0].Error != stopped || listed.Deleting[0].Done != len(agentPurgeSteps)-1 {
				t.Fatalf("deleting: %+v", listed.Deleting)
			}
			if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || a.isShell() {
				t.Fatalf("the deletion ended without the Web services: %+v", a)
			}
			if _, err := os.Stat(p.mgr.transcriptPath(sid)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the steps before the last were not done: %v", err)
			}

			agentPurgeFault.Store(nil)
			host = p.reopenUnits(host)
			p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
			if units := p.servicesOn(host, a.ID); len(units) != 0 {
				t.Fatalf("units left: %+v", units)
			}
			if listed := p.agentsOf(aliceToken); len(listed.Deleting) != 0 {
				t.Errorf("still deleting: %+v", listed.Deleting)
			}
			if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
				t.Errorf("registry has %+v", a)
			}
		})
	}
}

// What a tab still open on one of the Agent's conversations writes in the
// Web services' store after the web_services step, until the sessions step
// closes them — an order, an audit line naming the conversation, a working
// copy and a preview in the Agent's folder of a service that lives on, a
// stopped preview there of a service with no copy there, and a copy and a
// stopped preview in a folder inside the Agent's — is taken off at the last
// step.
func TestAgentDeletionTakesOffWhatWasWrittenAfterItsWebServices(t *testing.T) {
	p := newAgentPurgeHarness(t)
	a := p.agentOf(aliceToken, "晚写记录的助手")
	b := p.agentOf(aliceToken, "留下站点的助手")
	kept := p.unitOn(aliceToken, b.ID, "留下的站点")
	sid := p.studioConversationAs(aliceToken, a.ID)
	p.askedAndAnswered(aliceToken, sid, "问一个问题", nil)
	folder := p.session(sid).cwd
	if filepath.Base(folder) != a.ID {
		t.Fatalf("the conversation works in %s, not the Agent's folder", folder)
	}
	below := filepath.Join(folder, "sub")
	host := webunit.Of(p.managed)
	owner := p.servicesOn(host, b.ID)[0].Owner
	units := p.unitsDB()
	var wrote atomic.Bool
	fault := func(step string) error {
		if step != "rooms" || !wrote.CompareAndSwap(false, true) {
			return nil
		}
		now := time.Now().UnixMilli()
		for _, row := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO actions(owner,session,operation,digest,unit,ref,folder,version,at) VALUES(?,?,'late-order','d',?,'','',1,?)`, []any{owner, sid, kept, now}},
			{`INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(?,?,?,'alice','propose',?)`, []any{now, owner, kept, "2 " + sid}},
			{`INSERT INTO workspace_copies(workspace,unit,folder,base,digest,files) VALUES(?,?,'late-copy',1,'sha256:late',x'7b7d')`, []any{folder, kept}},
			{`INSERT INTO workspace_previews(id,unit,workspace,folder,owner,account,state) VALUES('wp_late',?,?,'late-copy',?,'','inactive')`, []any{kept, folder, owner}},
			{`INSERT INTO workspace_previews(id,unit,workspace,folder,owner,account,state) VALUES('wp_late_alone','wu_without_copy',?,'late-alone',?,'','inactive')`, []any{folder, owner}},
			{`INSERT INTO workspace_copies(workspace,unit,folder,base,digest,files) VALUES(?,?,'late-below',1,'sha256:late',x'7b7d')`, []any{below, kept}},
			{`INSERT INTO workspace_previews(id,unit,workspace,folder,owner,account,state) VALUES('wp_late_below','wu_without_copy',?,'late-below',?,'','inactive')`, []any{below, owner}},
		} {
			if _, err := units.Exec(row.query, row.args...); err != nil {
				return err
			}
		}
		return nil
	}
	agentPurgeFault.Store(&fault)
	t.Cleanup(func() { agentPurgeFault.Store(nil) })

	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	if !wrote.Load() {
		t.Fatal("nothing was written after the web_services step")
	}
	for query, arg := range map[string]string{
		`SELECT count(*) FROM actions WHERE session=?`:              sid,
		`SELECT count(*) FROM audit WHERE instr(detail,?)>0`:        sid,
		`SELECT count(*) FROM workspace_copies WHERE workspace=?`:   folder,
		`SELECT count(*) FROM workspace_previews WHERE workspace=?`: folder,
	} {
		var n int
		if err := units.QueryRow(query, arg).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d (%v)", query, n, err)
		}
	}
	// By name: the stopped preview of a service with no copy there, and the
	// copy and the stopped preview in the folder inside the Agent's.
	if got := columnOf(t, units, `SELECT id FROM workspace_previews WHERE id IN ('wp_late_alone','wp_late_below')`); len(got) != 0 {
		t.Errorf("previews left: %q", got)
	}
	if got := columnOf(t, units, `SELECT folder FROM workspace_copies WHERE workspace=?`, below); len(got) != 0 {
		t.Errorf("copies left in the folder inside the Agent's: %q", got)
	}
	// The service lives on, its trail with the line without the conversation.
	if on := p.servicesOn(host, b.ID); len(on) != 1 || on[0].View.ID != kept {
		t.Fatalf("units of the other Agent: %+v", on)
	}
	if got := columnOf(t, units, `SELECT detail FROM audit WHERE unit=? AND action='propose'`, kept); !slices.Equal(got, []string{"2 "}) {
		t.Errorf("the line of the late proposal: %q", got)
	}
	if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}
}

func TestAgentDeletionLooksAgainForAServiceThatCameMeanwhile(t *testing.T) {
	p := newAgentPurgeHarness(t)
	a := p.agentOf(aliceToken, "后来有站点的助手")
	b := p.agentOf(aliceToken, "原来有站点的助手")
	id := p.unitOn(aliceToken, b.ID, "后来移过去的站点")
	host := webunit.Of(p.managed)
	owner := p.servicesOn(host, b.ID)[0].Owner
	// A service is moved onto the Agent after its Web services were deleted,
	// as one made or moved just as the deletion passed them would be.
	var moved atomic.Bool
	fault := func(step string) error {
		if step == "registry" && moved.CompareAndSwap(false, true) {
			if _, err := host.Move(context.Background(), owner, id, a.ID, "alice"); err != nil {
				return err
			}
		}
		return nil
	}
	agentPurgeFault.Store(&fault)
	t.Cleanup(func() { agentPurgeFault.Store(nil) })

	stopped := "删除停在「收尾」：" + purgeBusyServices
	body := p.deleteAgentAs(aliceToken, a.ID, http.StatusConflict)
	if !strings.Contains(string(body), stopped) {
		t.Fatalf("stopped: %s", body)
	}
	listed := p.agentsOf(aliceToken)
	if len(listed.Deleting) != 1 || listed.Deleting[0].Step != "registry" || listed.Deleting[0].Error != stopped {
		t.Fatalf("deleting: %+v", listed.Deleting)
	}
	if units := p.servicesOn(host, a.ID); len(units) != 1 || units[0].View.ID != id {
		t.Fatalf("units: %+v", units)
	}
	if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || a.isShell() {
		t.Fatalf("the deletion ended with a service on the Agent: %+v", a)
	}

	// Asked again, it starts at the first step, deletes the service and ends.
	p.deleteAgentAs(aliceToken, a.ID, http.StatusNoContent)
	if units := p.servicesOn(host, a.ID); len(units) != 0 {
		t.Fatalf("units left: %+v", units)
	}
	if listed := p.agentsOf(aliceToken); len(listed.Deleting) != 0 {
		t.Errorf("still deleting: %+v", listed.Deleting)
	}
	if a, ok := p.mgr.studio.agentRecord(a.ID); !ok || !a.isShell() {
		t.Errorf("registry has %+v", a)
	}
}

func TestAgentDeletePreviewListsWhatGoes(t *testing.T) {
	p := newAgentPurgeHarness(t)
	f := p.build()
	var preview agentDeletePreview
	if err := json.Unmarshal(p.expect(aliceToken, http.MethodGet, "/api/manage/agents/"+f.agent.ID+"/delete-preview", "", http.StatusOK), &preview); err != nil {
		t.Fatal(err)
	}
	// alice: her conversation, the workflow Run's and the schedule's; bob:
	// his. Room conversations are counted with the rooms.
	if preview.SessionsMine != 3 || preview.SessionsOthers != 1 || preview.AccountsOthers != 1 {
		t.Errorf("sessions: %+v", preview)
	}
	if preview.Workflows != 1 || preview.Schedules != 1 || preview.Sentinels != 1 {
		t.Errorf("workflows, schedules, sentinels: %+v", preview)
	}
	if len(preview.WebServices) != 1 || preview.WebServices[0].Name != "alice-站点" || preview.WebServicesOthers != 1 {
		t.Errorf("services: %+v", preview)
	}
	if preview.RoomsDissolved != 1 || preview.RoomsLeft != 1 || len(preview.Rooms) != 2 {
		t.Errorf("rooms: %+v", preview)
	}
	if preview.FolderFiles == 0 || preview.FolderBytes == 0 || preview.Blocked != "" {
		t.Errorf("folder: %+v", preview)
	}
	// Only its author asks.
	p.expect(bobToken, http.MethodGet, "/api/manage/agents/"+f.agent.ID+"/delete-preview", "", http.StatusNotFound)
}
