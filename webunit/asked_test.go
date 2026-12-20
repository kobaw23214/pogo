package webunit

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// keeping is where nobody can be asked, on a host that keeps what is asked
// for its owner.
func keeping() *owners { return &owners{nobody: NobodyToAsk("nobody"), keep: true} }

func (f *fixture) kept(owner string, filter AskFilter) []KeptAsk {
	f.t.Helper()
	asks, err := f.host.KeptAsks(ctx(), owner, filter)
	if err != nil {
		f.t.Fatal(err)
	}
	return asks
}

func (f *fixture) decideAsk(id string, d AskDecision) KeptAsk {
	f.t.Helper()
	if d.By == "" {
		d.By = "alice"
	}
	k, err := f.host.DecideAsk(ctx(), alice, id, d)
	if err != nil {
		f.t.Fatalf("%s: %v", id, err)
	}
	return k
}

// What nobody could be asked about is not done: it waits for the owner, who is
// told, and who decides on it later; only the owner sees it.
func TestWhatNobodyCouldBeAskedAboutWaits(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.ready(id)
	told := make(chan Notice, 8)
	stop := f.host.Subscribe(func(e Event) {
		if e.Notice != nil && e.Notice.Kind == NoticeAsked {
			told <- *e.Notice
		}
	})
	defer stop()
	d := f.desk("c1")
	out := d.asked(Ask{Kind: AskRestart, Unit: id, Message: "日志停在 03:12，像是卡住了"}, keeping())
	if out.Answer != AnswerPending || !strings.HasPrefix(out.Request, "wa_") || out.Unit.ID != id {
		t.Fatalf("%+v", out)
	}
	select {
	case n := <-told:
		if n.Unit != id || n.Ask != AskRestart || n.Name != "演示" || n.Agent != "agent-1" || n.ID != "ask-"+out.Request {
			t.Fatalf("%+v", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the owner was not told")
	}
	if now := f.ready(id); now.Generation != v.Generation || now.PendingRequests != 1 {
		t.Fatalf("restarted without a yes, or not counted: %+v", now)
	}
	asks := f.kept(alice, AskFilter{Unit: id})
	if len(asks) != 1 || asks[0].ID != out.Request || asks[0].State != AskPending || asks[0].Card.Kind != AskRestart || asks[0].Card.Message != "日志停在 03:12，像是卡住了" ||
		asks[0].Place != "排查：演示停了" || asks[0].Session != "c1" || asks[0].Card.Name != "演示" {
		t.Fatalf("%+v", asks)
	}
	if notices, err := f.host.WaitingNotices(ctx(), alice, nil); err != nil || len(notices) != 1 || notices[0].ID != "ask-"+out.Request || notices[0].Ask != AskRestart {
		t.Fatalf("%+v %v", notices, err)
	}
	// Someone else's: not there.
	_, err := f.host.KeptAsks(ctx(), bob, AskFilter{Unit: id})
	wantCode(t, err, CodeNotFound)
	if asks, _ := f.host.KeptAsks(ctx(), bob, AskFilter{Session: "c1"}); len(asks) != 0 {
		t.Fatalf("%+v", asks)
	}
	_, err = f.host.DecideAsk(ctx(), bob, out.Request, AskDecision{Accept: true, By: "bob"})
	wantCode(t, err, CodeNotFound)

	// Asked again, the newer one says it; the older needs no decision.
	again := d.asked(Ask{Kind: AskRestart, Unit: id, Message: "还是没响应"}, keeping())
	if asks = f.kept(alice, AskFilter{Unit: id}); len(asks) != 1 || asks[0].ID != again.Request {
		t.Fatalf("%+v", asks)
	}

	k := f.decideAsk(again.Request, AskDecision{Accept: true})
	if k.State != AskAccepted || k.DecidedBy != "alice" || k.DecidedAt == nil {
		t.Fatalf("%+v", k)
	}
	f.wait(id, "restarted", func(now View) bool {
		return now.State == "ready" && now.Generation > v.Generation && now.PendingRequests == 0
	})
	_, err = f.host.DecideAsk(ctx(), alice, again.Request, AskDecision{Accept: true, By: "alice"})
	wantCode(t, err, CodeRequestDecided)
	// The conversation's list has both, as they came to be.
	asks = f.kept(alice, AskFilter{Session: "c1"})
	if len(asks) != 2 || asks[0].State != AskAccepted || asks[1].State != AskSeen || asks[1].Reason != StaleAgain {
		t.Fatalf("%+v", asks)
	}
}

// Each kind is done as on its card once the owner says yes; what is of no use
// any more is not done, and is shown until the owner saw it.
func TestKeptAsksOfEveryKind(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.ready(id)
	d := f.desk("c1")

	// Settings: done on a yes.
	cfg := d.asked(Ask{Kind: AskConfigure, Unit: id, Env: map[string]*string{"LOG_LEVEL": ptr("debug")}}, keeping())
	if cfg.Answer != AnswerPending {
		t.Fatalf("%+v", cfg)
	}
	if k := f.decideAsk(cfg.Request, AskDecision{Accept: true}); k.State != AskAccepted {
		t.Fatalf("%+v", k)
	}
	config, err := f.host.Config(ctx(), alice, id)
	if err != nil || !slices.ContainsFunc(config.Env, func(v Variable) bool { return v.Name == "LOG_LEVEL" && v.Value == "debug" }) {
		t.Fatalf("%+v %v", config, err)
	}
	f.wait(id, "restarted with it", func(now View) bool { return now.State == "ready" && now.Generation > v.Generation })

	// Changed meanwhile: of no use.
	cfg = d.asked(Ask{Kind: AskConfigure, Unit: id, Env: map[string]*string{"LOG_LEVEL": ptr("info")}}, keeping())
	name := d.asked(Ask{Kind: AskRename, Unit: id, Name: "请假审批"}, keeping())
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Name: ptr("别的名字"), By: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"LOG_LEVEL": ptr("warn")}, By: "alice"}); err != nil {
		t.Fatal(err)
	}
	stale := map[string]string{}
	for _, k := range f.kept(alice, AskFilter{Unit: id}) {
		if k.State == AskStale {
			stale[k.ID] = k.Reason
		}
	}
	if stale[name.Request] != StaleRenamed || stale[cfg.Request] != StaleReconfigured {
		t.Fatalf("%v", stale)
	}
	_, err = f.host.DecideAsk(ctx(), alice, name.Request, AskDecision{Accept: true, By: "alice"})
	wantCode(t, err, CodeRequestDecided)
	if details(err)["reason"] != StaleRenamed {
		t.Fatal(err)
	}
	_, err = f.host.DecideAsk(ctx(), alice, cfg.Request, AskDecision{Reason: "x", By: "alice"})
	wantCode(t, err, CodeRequestDecided)
	for _, request := range []string{name.Request, cfg.Request} {
		if k := f.decideAsk(request, AskDecision{Seen: true}); k.State != AskSeen {
			t.Fatalf("%+v", k)
		}
	}
	if asks := f.kept(alice, AskFilter{Unit: id}); len(asks) != 0 {
		t.Fatalf("%+v", asks)
	}

	// A secret: the owner types its value on the request; it is not kept with it.
	secret := d.asked(Ask{Kind: AskSecret, Unit: id, Secret: "API_TOKEN", Message: "连数据库要用"}, keeping())
	if secret.Answer != AnswerPending {
		t.Fatalf("%+v", secret)
	}
	_, err = f.host.DecideAsk(ctx(), alice, secret.Request, AskDecision{Accept: true, By: "alice"})
	wantCode(t, err, CodeInvalidArgument)
	before := f.ready(id).Generation
	if k := f.decideAsk(secret.Request, AskDecision{Accept: true, Value: tokenValue}); k.State != AskAccepted {
		t.Fatalf("%+v", k)
	}
	f.wait(id, "restarted with the secret", func(now View) bool { return now.State == "ready" && now.Generation > before })
	var row string
	if err = f.host.db.QueryRow("SELECT ask||card||basis||reason||failure FROM asks WHERE id=?", secret.Request).Scan(&row); err != nil || strings.Contains(row, tokenValue) {
		t.Fatalf("%v: the value was kept with the request", err)
	}
	// Filled in meanwhile: of no use.
	secret = d.asked(Ask{Kind: AskSecret, Unit: id, Secret: "API_TOKEN"}, keeping())
	time.Sleep(2 * time.Millisecond)
	if _, err = f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "other", "alice"); err != nil {
		t.Fatal(err)
	}
	if asks := f.kept(alice, AskFilter{Unit: id}); len(asks) != 1 || asks[0].State != AskStale || asks[0].Reason != StaleFilled {
		t.Fatalf("%+v", asks)
	}
	f.decideAsk(secret.Request, AskDecision{Seen: true})

	// Stopping: declined, it stays as it is.
	stopping := d.asked(Ask{Kind: AskStop, Unit: id}, keeping())
	if k := f.decideAsk(stopping.Request, AskDecision{Reason: "白天有人用"}); k.State != AskDeclined || k.Reason != "白天有人用" {
		t.Fatalf("%+v", k)
	}
	if !f.ready(id).Running {
		t.Fatal("stopped on a no")
	}
	// Stopped since: a start asked before is done then, and one asked to stop
	// is of no use.
	stopping = d.asked(Ask{Kind: AskStop, Unit: id}, keeping())
	if _, err = f.host.Stop(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "stopped", func(now View) bool { return !now.Running })
	starting := d.asked(Ask{Kind: AskStart, Unit: id}, keeping())
	asks := f.kept(alice, AskFilter{Unit: id})
	if len(asks) != 2 || asks[1].ID != stopping.Request || asks[1].Reason != StaleStopped || asks[0].ID != starting.Request || asks[0].State != AskPending {
		t.Fatalf("%+v", asks)
	}
	f.decideAsk(starting.Request, AskDecision{Accept: true})
	f.ready(id)

	// A new service: made under the name the owner gave it on the request.
	made := d.asked(Ask{Kind: AskCreate, Name: "请假", Profile: "java-web"}, keeping())
	creates := f.kept(alice, AskFilter{Creates: true, Agent: "agent-1"})
	if made.Answer != AnswerPending || len(creates) != 1 || creates[0].Card.Name != "请假" || creates[0].Unit != "" || creates[0].Card.Quota == nil {
		t.Fatalf("%+v %+v", made, creates)
	}
	if other := f.kept(alice, AskFilter{Creates: true, Agent: "agent-2"}); len(other) != 0 {
		t.Fatalf("%+v", other)
	}
	k := f.decideAsk(made.Request, AskDecision{Accept: true, Name: "请假审批"})
	if k.State != AskAccepted || k.Unit == "" {
		t.Fatalf("%+v", k)
	}
	if u, err := f.host.View(ctx(), alice, k.Unit); err != nil || u.Name != "请假审批" || u.Agent != "agent-1" {
		t.Fatalf("%+v %v", u, err)
	}

	// A deleted service's are of no use.
	gone := d.asked(Ask{Kind: AskRestart, Unit: id}, keeping())
	if _, err = f.host.Delete(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	for _, k := range f.kept(alice, AskFilter{Session: "c1"}) {
		if k.ID == gone.Request && (k.State != AskStale || k.Reason != StaleGone) {
			t.Fatalf("%+v", k)
		}
	}
}

// A version to go back to waits as that version's request, as a proposed one
// does, and is decided the same way.
func TestAVersionToGoBackToWaitsAsItsRequest(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	d := f.desk("c1")
	out := d.asked(Ask{Kind: AskActivate, Unit: id, Version: 1, Message: "第 2 版的页面打不开"}, keeping())
	if out.Answer != AnswerPending || !strings.HasPrefix(out.Request, "wr_") {
		t.Fatalf("%+v", out)
	}
	requests, err := f.host.Requests(ctx(), alice, id, RequestPending)
	if err != nil || len(requests) != 1 || requests[0].Version != 1 || requests[0].Current != 2 || !requests[0].Away || requests[0].Place != "排查：演示停了" || requests[0].Message != "第 2 版的页面打不开" || requests[0].Files.Modified != 1 {
		t.Fatalf("%+v %v", requests, err)
	}
	if notices, _ := f.host.WaitingNotices(ctx(), alice, nil); len(notices) != 1 || notices[0].Kind != NoticeProposed || notices[0].Version != 1 {
		t.Fatalf("%+v", notices)
	}
	listed, names, err := f.host.SessionRequests(ctx(), alice, "c1")
	if err != nil || len(listed) != 1 || listed[0].ID != out.Request || names[id] != "演示" {
		t.Fatalf("%+v %v %v", listed, names, err)
	}
	if other, _, _ := f.host.SessionRequests(ctx(), bob, "c1"); len(other) != 0 {
		t.Fatalf("%+v", other)
	}
	if _, _, err = f.host.Decide(ctx(), alice, id, out.Request, true, "", "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 1", func(v View) bool {
		return v.State == "ready" && v.CurrentVersion == 1 && v.Activation == nil && v.PendingRequests == 0
	})
}

// The owner may name a new service otherwise on its card: it is made under
// that name, checked as any other.
func TestANewServiceIsMadeUnderTheNameOnItsCard(t *testing.T) {
	f := newFixture(t)
	d := f.desk("c1")
	renames := func(name string) *owners {
		return &owners{say: func(context.Context, AskCard) Answer { return Answer{Accepted: true, Name: name} }}
	}
	out := d.asked(Ask{Kind: AskCreate, Name: "请假", Profile: "java-web"}, renames(" 请假审批 "))
	if out.Answer != AnswerAccepted || out.Unit.Name != "请假审批" {
		t.Fatalf("%+v", out)
	}
	_, err := d.ask(Ask{Kind: AskCreate, Name: "别的", Profile: "java-web"}, renames(strings.Repeat("长", 200)))
	wantCode(t, err, CodeInvalidArgument)
	if units, _ := f.host.Units(ctx(), alice, nil); len(units) != 1 {
		t.Fatalf("%d services", len(units))
	}
}
