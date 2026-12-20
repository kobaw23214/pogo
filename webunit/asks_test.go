package webunit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// owners answer the cards of what an Agent asks for.
type owners struct {
	mu     sync.Mutex
	nobody error
	say    func(context.Context, AskCard) Answer
	cards  []AskCard
	// keep: what nobody can be asked about waits for the owner (asked.go).
	keep bool
}

func (o *owners) confirming() Confirming {
	return Confirming{
		Keep:     o.keep,
		Place:    func() string { return "排查：演示停了" },
		Answered: func() error { return o.nobody },
		Confirm: func(ctx context.Context, card AskCard) (Answer, error) {
			o.mu.Lock()
			o.cards = append(o.cards, card)
			say := o.say
			o.mu.Unlock()
			if say == nil {
				return Answer{}, nil
			}
			return say(ctx, card), nil
		},
	}
}

func (o *owners) seen() []AskCard {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.cards)
}

func yes() *owners {
	return &owners{say: func(context.Context, AskCard) Answer { return Answer{Accepted: true} }}
}

func no(reason string) *owners {
	return &owners{say: func(context.Context, AskCard) Answer { return Answer{Declined: true, Reason: reason} }}
}

func nobodyHere() *owners {
	return &owners{nobody: NobodyToAsk("nobody")}
}

func (d *desk) ask(a Ask, o *owners) (Asked, error) {
	return d.f.host.AgentAsk(ctx(), d.next(), a, o.confirming())
}

func (d *desk) asked(a Ask, o *owners) Asked {
	d.f.t.Helper()
	out, err := d.ask(a, o)
	if err != nil {
		d.f.t.Fatalf("%s: %v", a.Kind, err)
	}
	return out
}

// A running service is stopped, started and restarted once its owner said yes
// on the card, and not before; the card says what it is about.
func TestAnAgentAsksForAServiceToBeStartedAndStopped(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")

	// Running already: nobody is asked, and it says why.
	o := yes()
	out := d.asked(Ask{Kind: AskStart, Unit: id}, o)
	if out.Answer != AnswerUnneeded || len(o.seen()) != 0 || !strings.Contains(out.Reason, "running") {
		t.Fatalf("%+v", out)
	}

	o = yes()
	out = d.asked(Ask{Kind: AskStop, Unit: id, Message: "日志里一直报错，\n先停下"}, o)
	if out.Answer != AnswerAccepted || out.Failure != nil {
		t.Fatalf("%+v", out)
	}
	card := o.seen()[0]
	if card.Kind != AskStop || card.Unit != id || card.Name != "演示" || card.Message != "日志里一直报错， 先停下" || !card.Running || card.State != "ready" || card.Current != 1 || card.Session != "c1" {
		t.Fatalf("%+v", card)
	}
	f.wait(id, "stopped", func(v View) bool { return !v.Running })

	// Declined: it stays as it is, and the Agent reads why.
	out = d.asked(Ask{Kind: AskStart, Unit: id}, no("晚上再开"))
	if out.Answer != AnswerDeclined || out.Reason != "晚上再开" {
		t.Fatalf("%+v", out)
	}
	if v, _ := f.host.View(ctx(), alice, id); v.Running {
		t.Fatal("started without a yes")
	}

	out = d.asked(Ask{Kind: AskStart, Unit: id}, yes())
	if out.Answer != AnswerAccepted {
		t.Fatalf("%+v", out)
	}
	v := f.ready(id)
	generation := v.Generation
	o = yes()
	if out = d.asked(Ask{Kind: AskRestart, Unit: id}, o); out.Answer != AnswerAccepted || o.seen()[0].Kind != AskRestart {
		t.Fatalf("%+v %+v", out, o.seen())
	}
	f.wait(id, "restarted", func(v View) bool { return v.State == "ready" && v.Generation > generation })

	// A card that went away unanswered did nothing.
	out = d.asked(Ask{Kind: AskStop, Unit: id}, &owners{})
	if out.Answer != AnswerUndecided {
		t.Fatalf("%+v", out)
	}
	if v, _ := f.host.View(ctx(), alice, id); !v.Running {
		t.Fatal("stopped without a yes")
	}
}

// Where nobody would answer, nothing is done and the Agent is told why; what
// its owner allowed beforehand is done all the same.
func TestNobodyIsThereToSayYes(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.ready(id)
	d := f.desk("c1")
	for _, a := range []Ask{{Kind: AskStop, Unit: id}, {Kind: AskRestart, Unit: id}, {Kind: AskRename, Unit: id, Name: "新名字"}, {Kind: AskConfigure, Unit: id, Resources: map[string]*float64{"memory_mib": ptr(256.0)}}, {Kind: AskCreate, Name: "另一个"}} {
		o := nobodyHere()
		_, err := d.ask(a, o)
		wantCode(t, err, CodeConfirmationUnavailable)
		if !strings.Contains(err.Error(), "nothing was done") || details(err)["request"] != a.Kind || len(o.seen()) != 0 {
			t.Fatalf("%s: %v", a.Kind, err)
		}
	}
	if now := f.ready(id); now.Generation != v.Generation || now.Name != "演示" {
		t.Fatalf("%+v", now)
	}
	if units, _ := f.host.Units(ctx(), alice, nil); len(units) != 1 {
		t.Fatalf("%d services", len(units))
	}

	// What refuses for another reason is passed on as it is.
	blocked := &owners{nobody: webservice.Fail(CodeConfirmationUnavailable, "the working directory is outside")}
	_, err := d.ask(Ask{Kind: AskStop, Unit: id}, blocked)
	wantCode(t, err, CodeConfirmationUnavailable)
	if !strings.Contains(err.Error(), "the working directory is outside") || strings.Contains(err.Error(), "nothing was done") {
		t.Fatal(err)
	}

	// Its owner lets the Agent restart it: nobody is asked, here or anywhere.
	if update, err := f.host.SetConfig(ctx(), alice, id, ConfigPatch{AgentRestart: ptr(true), By: "alice"}); err != nil || !update.AgentRestart {
		t.Fatalf("%+v %v", update, err)
	}
	o := nobodyHere()
	out := d.asked(Ask{Kind: AskRestart, Unit: id}, o)
	if out.Answer != AnswerAllowed || len(o.seen()) != 0 {
		t.Fatalf("%+v", out)
	}
	f.wait(id, "restarted", func(now View) bool { return now.State == "ready" && now.Generation > v.Generation })
	// That is a restart only.
	_, err = d.ask(Ask{Kind: AskStop, Unit: id}, nobodyHere())
	wantCode(t, err, CodeConfirmationUnavailable)
	if config, err := f.host.Config(ctx(), alice, id); err != nil || !config.AgentRestart {
		t.Fatalf("%+v %v", config, err)
	}
}

// An Agent asks only about the services on it, of its own account. One that
// is shared with the account to edit is its owner's to run: the Agent is told
// what an editor can do instead.
func TestAnAgentAsksAboutItsOwnServicesOnly(t *testing.T) {
	f := newFixture(t)
	mine := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(mine)
	theirs := f.imported(bob, plainProject(), false).Unit.ID
	d := f.desk("c1")
	elsewhere := f.desk("c2")
	elsewhere.work.Agent = "agent-2"
	for _, a := range []Ask{{Kind: AskStop, Unit: mine}, {Kind: AskSecret, Unit: mine, Secret: "API_TOKEN"}, {Kind: AskActivate, Unit: mine, Version: 1}} {
		o := yes()
		_, err := elsewhere.ask(a, o)
		wantCode(t, err, CodeNotFound)
		if len(o.seen()) != 0 {
			t.Fatal("asked about another Agent's service")
		}
	}
	_, err := d.ask(Ask{Kind: AskStart, Unit: theirs}, yes())
	wantCode(t, err, CodeNotFound)
	_, err = d.ask(Ask{Kind: AskStart}, yes())
	wantCode(t, err, CodeInvalidArgument)

	// Bob shares his with Alice to edit; it is on her Agent.
	if _, err = f.host.Move(ctx(), bob, theirs, "agent-1", "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.host.SetEditors(ctx(), bob, theirs, 0, []string{"alice-1"}, "bob"); err != nil {
		t.Fatal(err)
	}
	account := WithWorkspaceAccount(ctx(), alice, "alice-1")
	for _, kind := range []string{AskStart, AskStop, AskRestart, AskActivate, AskRename, AskConfigure, AskSecret} {
		o := yes()
		_, err = f.host.AgentAsk(account, d.next(), Ask{Kind: kind, Unit: theirs, Version: 1, Name: "x", Secret: "API_TOKEN", Env: map[string]*string{"A": ptr("1")}}, o.confirming())
		wantCode(t, err, "PERMISSION_DENIED")
		if details(err)["role"] != "editor" || !strings.Contains(err.Error(), "checkout, build, test and preview") || len(o.seen()) != 0 {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	// What an editor does do, it still does.
	if _, err = f.host.Checkout(account, d.next(), theirs, "theirs", webservice.VersionRef{}); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.host.View(ctx(), bob, theirs); v.Running {
		t.Fatal("an editor's Agent started it")
	}
	// A kind there is not is refused. (delete is one now: asks_manage.go.)
	_, err = d.ask(Ask{Kind: "wipe", Unit: mine}, yes())
	wantCode(t, err, CodeInvalidArgument)
}

// Going back to an earlier version: the card says what it is and what it
// changes against the one in use, and accepted it is put into use.
func TestAnAgentAsksToGoBackToAVersion(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n", "new.py": "x = 2\n"})
	if _, err := f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 && v.Activation == nil })
	d := f.desk("c1")
	o := yes()
	out := d.asked(Ask{Kind: AskActivate, Unit: id, Version: 1, Message: "第 2 版的页面打不开"}, o)
	if out.Answer != AnswerAccepted || out.Failure != nil {
		t.Fatalf("%+v", out)
	}
	card := o.seen()[0]
	if card.Version != 1 || card.Current != 2 || card.Outcome != "ready" || card.CreatedAt == nil || card.Files == nil || *card.Files != (Counts{Modified: 1, Deleted: 1}) || len(card.Changes) != 2 {
		data, _ := json.Marshal(card)
		t.Fatalf("%s", data)
	}
	f.wait(id, "version 1", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 1 && v.Activation == nil })
	if out = d.asked(Ask{Kind: AskActivate, Unit: id, Version: 1}, yes()); out.Answer != AnswerUnneeded {
		t.Fatalf("%+v", out)
	}
	_, err := d.ask(Ask{Kind: AskActivate, Unit: id, Version: 9}, yes())
	wantCode(t, err, CodeNotFound)
	if got := details(err)["versions"]; fmt.Sprint(got) != "["+today(2)+" "+today(1)+"]" {
		t.Fatalf("%v", got)
	}
}

// Renaming and changing settings: the card shows each setting as it is and as
// it would be, and what cannot be set is refused before anybody is asked.
func TestAnAgentAsksForSettings(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.ready(id)
	d := f.desk("c1")
	if out := d.asked(Ask{Kind: AskRename, Unit: id, Name: " 演示 "}, yes()); out.Answer != AnswerUnneeded {
		t.Fatalf("%+v", out)
	}
	o := yes()
	if out := d.asked(Ask{Kind: AskRename, Unit: id, Name: "请假审批"}, o); out.Answer != AnswerAccepted || out.Unit.Name != "请假审批" || o.seen()[0].NewName != "请假审批" || o.seen()[0].Name != "演示" {
		t.Fatalf("%+v %+v", out, o.seen())
	}
	if now := f.ready(id); now.Generation != v.Generation {
		t.Fatal("a rename restarted it")
	}

	for _, a := range []Ask{
		{Kind: AskConfigure, Unit: id, Resources: map[string]*float64{"memory_mib": ptr(1e9)}},
		{Kind: AskConfigure, Unit: id, Env: map[string]*string{"API_TOKEN": ptr("x")}},
		{Kind: AskConfigure, Unit: id, Env: map[string]*string{"PORT": ptr("1")}},
		{Kind: AskConfigure, Unit: id},
	} {
		o := yes()
		if _, err := d.ask(a, o); err == nil || len(o.seen()) != 0 {
			t.Fatalf("%+v: %v", a, err)
		}
	}
	o = yes()
	out := d.asked(Ask{Kind: AskConfigure, Unit: id, Env: map[string]*string{"LOG_LEVEL": ptr("debug"), "APP_MODE": ptr("live")}, Resources: map[string]*float64{"memory_mib": ptr(1024.0)}, SwapWhenTested: ptr(true)}, o)
	if out.Answer != AnswerAccepted || !out.Restarted || out.Failure != nil {
		t.Fatalf("%+v", out)
	}
	card := o.seen()[0]
	data, _ := json.Marshal(card.Settings)
	if string(data) != `[{"field":"env","name":"APP_MODE","before":"demo","after":"live"},{"field":"env","name":"LOG_LEVEL","before":null,"after":"debug"},{"field":"memory_mib","before":512,"after":1024,"before_default":true},{"field":"swap_when_tested","before":false,"after":true}]` || !card.Restarts {
		t.Fatalf("%s %v", data, card.Restarts)
	}
	config, err := f.host.Config(ctx(), alice, id)
	if err != nil || !config.SwapWhenTested || config.Resources.Own.MemoryMiB != 1024 {
		t.Fatalf("%+v %v", config, err)
	}
	f.wait(id, "restarted", func(now View) bool { return now.State == "ready" && now.Generation > v.Generation })

	// Back to the defaults; what is so already is no change.
	o = yes()
	out = d.asked(Ask{Kind: AskConfigure, Unit: id, Env: map[string]*string{"APP_MODE": nil, "GONE": nil}, Resources: map[string]*float64{"memory_mib": nil}}, o)
	data, _ = json.Marshal(o.seen()[0].Settings)
	if out.Answer != AnswerAccepted || string(data) != `[{"field":"env","name":"APP_MODE","before":"live","after":"demo"},{"field":"memory_mib","before":1024,"after":512,"after_default":true}]` {
		t.Fatalf("%+v %s", out, data)
	}
	if out = d.asked(Ask{Kind: AskConfigure, Unit: id, SwapWhenTested: ptr(true)}, yes()); out.Answer != AnswerUnneeded {
		t.Fatalf("%+v", out)
	}
	// The Agent cannot let itself restart the service: only its owner does.
	if config, _ := f.host.Config(ctx(), alice, id); config.AgentRestart {
		t.Fatal("allowed")
	}
}

// A secret is asked for by name. Its value goes from the card to the store
// and the Agent learns that it was filled in, nothing more.
func TestAnAgentAsksForASecret(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	v := f.ready(id)
	d := f.desk("c1")
	_, err := d.ask(Ask{Kind: AskSecret, Unit: id, Secret: "DB_PASSWORD"}, yes())
	wantCode(t, err, "SECRET_NOT_DECLARED")
	if !strings.Contains(err.Error(), `{"name":"DB_PASSWORD","secret":true}`) {
		t.Fatal(err)
	}
	for _, name := range []string{"PORT", "POGO_X", "1A", ""} {
		_, err = d.ask(Ask{Kind: AskSecret, Unit: id, Secret: name}, yes())
		wantCode(t, err, CodeInvalidArgument)
	}

	// The owner types it on the card, and their page stores it.
	fills := &owners{say: func(_ context.Context, card AskCard) Answer {
		if _, err := f.host.SetSecret(ctx(), alice, card.Unit, card.Secret, tokenValue, "alice"); err != nil {
			t.Error(err)
		}
		return Answer{Accepted: true}
	}}
	out := d.asked(Ask{Kind: AskSecret, Unit: id, Secret: "API_TOKEN", Message: "连数据库要用"}, fills)
	if out.Answer != AnswerAccepted || out.Failure != nil || out.Secret == nil || !out.Secret.Set || out.Secret.Name != "API_TOKEN" || !out.Restarted {
		t.Fatalf("%+v %+v", out, out.Secret)
	}
	card := fills.seen()[0]
	if card.Secret != "API_TOKEN" || card.SecretSet || !card.Restarts {
		t.Fatalf("%+v", card)
	}
	shown, _ := json.Marshal(card)
	told, _ := json.Marshal(out)
	if strings.Contains(string(shown)+string(told), "tok-7f3a91c4") {
		t.Fatal("the value went somewhere")
	}
	f.wait(id, "restarted with it", func(now View) bool { return now.State == "ready" && now.Generation > v.Generation })

	// Asked again it would replace the value; said yes without one, nothing changed.
	o := yes()
	out = d.asked(Ask{Kind: AskSecret, Unit: id, Secret: "API_TOKEN"}, o)
	if !o.seen()[0].SecretSet || out.Failure == nil || out.Failure.Code != "SECRET_NOT_FILLED" || out.Secret.Set {
		t.Fatalf("%+v", out)
	}
	if out = d.asked(Ask{Kind: AskSecret, Unit: id, Secret: "API_TOKEN"}, no("我自己去填")); out.Answer != AnswerDeclined {
		t.Fatalf("%+v", out)
	}

	// A secret the newest version declares, which is not in use yet, can be filled in for it.
	f.edited(id, 1, map[string]string{ManifestFile: strings.Replace(plainManifest, `{"name": "API_TOKEN", "secret": true}`, `{"name": "API_TOKEN", "secret": true}, {"name": "DB_PASSWORD", "secret": true}`, 1)})
	o = yes()
	if _, err = d.ask(Ask{Kind: AskSecret, Unit: id, Secret: "DB_PASSWORD"}, o); err != nil || len(o.seen()) != 1 {
		t.Fatalf("%v", err)
	}
	// A plain variable of the same name has to go first.
	if _, err = f.host.SetConfig(ctx(), alice, id, ConfigPatch{Env: map[string]*string{"PLAIN": ptr("x")}, Later: true}); err != nil {
		t.Fatal(err)
	}
	f.edited(id, 2, map[string]string{ManifestFile: strings.Replace(plainManifest, `{"name": "API_TOKEN", "secret": true}`, `{"name": "API_TOKEN", "secret": true}, {"name": "PLAIN", "secret": true}`, 1)})
	_, err = d.ask(Ask{Kind: AskSecret, Unit: id, Secret: "PLAIN"}, yes())
	wantCode(t, err, CodeInvalidArgument)
}

// A new service is asked for: from a skeleton, or the conversation's website
// kept as one. The card says what it will be, and the account's limit is kept.
func TestAnAgentAsksForANewService(t *testing.T) {
	f := newFixture(t)
	d := f.desk("c1")
	o := yes()
	out := d.asked(Ask{Kind: AskCreate, Name: "请假", Profile: "java-web", Message: "用 Spring Boot 做请假"}, o)
	if out.Answer != AnswerAccepted || out.Unit.ID == "" || out.Unit.Agent != "agent-1" || out.Unit.Name != "请假" || out.Unit.Current != 1 {
		t.Fatalf("%+v", out)
	}
	card := o.seen()[0]
	if card.Kind != AskCreate || card.Name != "请假" || card.Profile != "java-web" || card.ProfileVersion != "17" || card.Quota == nil || card.Quota.Current != 0 || card.Quota.Limit < 1 || card.Unit != "" {
		t.Fatalf("%+v", card)
	}
	// The same order again is what it was: nobody is asked twice.
	again, err := f.host.AgentAsk(ctx(), Work{Owner: alice, Agent: "agent-1", Session: "c1", Workspace: d.work.Workspace, Operation: "op-1"}, Ask{Kind: AskCreate, Name: "请假", Profile: "java-web", Message: "用 Spring Boot 做请假"}, o.confirming())
	if err != nil || !again.Repeated || again.Unit.ID != out.Unit.ID || len(o.seen()) != 1 {
		t.Fatalf("%+v %v", again, err)
	}
	_, err = f.host.AgentAsk(ctx(), Work{Owner: alice, Agent: "agent-1", Session: "c1", Workspace: d.work.Workspace, Operation: "op-1"}, Ask{Kind: AskCreate, Name: "别的"}, o.confirming())
	wantCode(t, err, CodeIdempotencyConflict)

	for _, a := range []Ask{{Kind: AskCreate, Name: "x", Profile: "cobol-web"}, {Kind: AskCreate, Name: "x", Profile: "java-web", ProfileVersion: "8"}, {Kind: AskCreate, Name: ""}} {
		if _, err := d.ask(a, yes()); err == nil {
			t.Fatalf("%+v", a)
		}
	}
	none := f.desk("c3")
	none.work.Agent = ""
	_, err = none.ask(Ask{Kind: AskCreate, Name: "x"}, yes())
	wantCode(t, err, CodeInvalidArgument)

	// The conversation's website, kept.
	scope, r := f.conversation("site", map[string]string{"app.py": "print('site')\n"}, webservice.Spec{DisplayName: "会话里的", Profile: "python-web", StartArgv: []string{"python3", "app.py"}})
	talk := &desk{f: f, work: Work{Owner: alice, Agent: "agent-1", Session: scope.Session, Workspace: scope.Workspace}}
	o = yes()
	out = talk.asked(Ask{Kind: AskCreate, Website: r.ServiceID}, o)
	if out.Answer != AnswerAccepted || out.Unit.Origin != OriginKeep || out.Unit.Name != "会话里的" || out.Unit.Agent != "agent-1" {
		t.Fatalf("%+v", out)
	}
	if card = o.seen()[0]; card.Website != r.ServiceID || card.Name != "会话里的" || card.Profile != "python-web" || !card.Running || card.Quota.Current != 1 {
		t.Fatalf("%+v", card)
	}
	_, err = talk.ask(Ask{Kind: AskCreate, Website: r.ServiceID}, yes())
	wantCode(t, err, "NOT_FOUND")

	// At the limit nobody is asked.
	policy := f.manager.Settings().Settings
	policy.MaxServicesPerUser = 2
	if _, err = f.manager.UpdateSettings(ctx(), policy); err != nil {
		t.Fatal(err)
	}
	o = yes()
	_, err = d.ask(Ask{Kind: AskCreate, Name: "第三个"}, o)
	wantCode(t, err, CodeQuotaExceeded)
	if len(o.seen()) != 0 || details(err)["limit"] != 2 {
		t.Fatalf("%v %v", err, o.seen())
	}
}

// A message is one line for the owner, of a few hundred characters.
func TestWhatAnAskSaysToTheOwner(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	d := f.desk("c1")
	_, err := d.ask(Ask{Kind: AskStart, Unit: id, Message: strings.Repeat("长", askRunes+1)}, yes())
	wantCode(t, err, CodeInvalidArgument)
	o := no("")
	if out := d.asked(Ask{Kind: AskStart, Unit: id, Message: " a\n\tb  c "}, o); out.Answer != AnswerDeclined || o.seen()[0].Message != "a b c" {
		t.Fatalf("%+v %+v", out, o.seen())
	}
}

// A version proposed where nobody can be asked waits for its owner, who is
// told of it, when the host keeps such proposals.
func TestAProposalNobodyIsThereForWaits(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	told := make(chan Notice, 8)
	stop := f.host.Subscribe(func(e Event) {
		if e.Notice != nil && e.Notice.Kind == NoticeProposed {
			told <- *e.Notice
		}
	})
	defer stop()
	d := f.desk("c1")
	d.checkout(id, "copy", 0)
	d.write("copy", map[string]string{"app.py": "print('two')\n"})
	nobody := &people{nobody: NobodyToAsk("nobody")}
	asking := nobody.asking()
	asking.Keep = true
	asking.Place = func() string { return "修上传接口" }
	p, err := f.host.Propose(ctx(), d.next(), "", "copy", "two", "", asking)
	if err != nil || !p.Kept || p.Request.State != RequestPending || p.Request.Version != 2 || len(nobody.seen()) != 0 || !p.Request.Away || p.Request.Place != "修上传接口" {
		t.Fatalf("%+v %v", p, err)
	}
	select {
	case n := <-told:
		if n.Unit != id || n.Version != 2 || n.Name != "演示" || n.Agent != "agent-1" || n.ID != "request-"+p.Request.ID {
			t.Fatalf("%+v", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the owner was not told")
	}
	notices, err := f.host.WaitingNotices(ctx(), alice, nil)
	if err != nil || len(notices) != 1 || notices[0].ID != "request-"+p.Request.ID {
		t.Fatalf("%+v %v", notices, err)
	}
	for _, other := range []string{bob, ""} {
		if notices, _ := f.host.WaitingNotices(ctx(), other, nil); len(notices) != 0 {
			t.Fatalf("%s: %+v", other, notices)
		}
	}
	agent := "agent-2"
	if notices, _ := f.host.WaitingNotices(ctx(), alice, &agent); len(notices) != 0 {
		t.Fatalf("%+v", notices)
	}
	if v := f.ready(id); v.CurrentVersion != 1 || v.PendingRequests != 1 {
		t.Fatalf("%+v", v)
	}
	// The owner decides in the panel; it is no news any more.
	if _, _, err = f.host.Decide(ctx(), alice, id, p.Request.ID, true, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if notices, _ := f.host.WaitingNotices(ctx(), alice, nil); len(notices) != 0 {
		t.Fatalf("%+v", notices)
	}
	// A host that does not keep them refuses as before; so does one that keeps
	// them, when what refuses is not that nobody is there.
	d.write("copy", map[string]string{"app.py": "print('three')\n"})
	_, err = f.host.Propose(ctx(), d.next(), "", "copy", "three", "", nobody.asking())
	wantCode(t, err, CodeConfirmationUnavailable)
	blocked := (&people{nobody: webservice.Fail(CodeConfirmationUnavailable, "the working directory is outside")}).asking()
	blocked.Keep = true
	_, err = f.host.Propose(ctx(), d.next(), "", "copy", "three", "", blocked)
	wantCode(t, err, CodeConfirmationUnavailable)
	if !strings.Contains(err.Error(), "the working directory is outside") || f.numbers(id) != "[2 1]" {
		t.Fatalf("%v %s", err, f.numbers(id))
	}
}
