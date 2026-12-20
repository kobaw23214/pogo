package webunit

import (
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// What the panel alone did is asked of the owner, on a card that says what it
// comes to, and done on a yes only: a data backup put back, a secret's value
// taken away, other accounts let edit the service, the service put on another
// Agent, the service deleted. Where nobody can be asked none of them waits for
// the owner: nothing is done, and the Agent is told so.
func TestAnAgentAsksForTheServicesManagement(t *testing.T) {
	f := newFixture(t, backsUp)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")

	// Restore: the card names the backup; declined, nothing is put back.
	backup := f.backedUp(id, "op-manage")
	o := no("先别动数据")
	out := d.asked(Ask{Kind: AskRestore, Unit: id, askManage: askManage{Backup: backup.ID}}, o)
	if out.Answer != AnswerDeclined || len(o.seen()) != 1 {
		t.Fatalf("declined restore: %+v", out)
	}
	card := o.seen()[0]
	if card.Kind != AskRestore || card.Backup == nil || card.Backup.ID != backup.ID || card.Backup.Kind != BackupMade || !card.Restarts {
		t.Fatalf("restore card: %+v", card)
	}
	if f.backups(id).Restore != nil {
		t.Fatal("put back without a yes")
	}
	if _, err := d.ask(Ask{Kind: AskRestore, Unit: id, askManage: askManage{Backup: "bk_none"}}, yes()); err == nil || !strings.Contains(err.Error(), "has no backup") {
		t.Fatalf("a backup there is not: %v", err)
	}
	out = d.asked(Ask{Kind: AskRestore, Unit: id, askManage: askManage{Backup: backup.ID}}, yes())
	if out.Answer != AnswerAccepted || out.Restore == nil || out.Restore.BackupID != backup.ID || out.Failure != nil {
		t.Fatalf("restore: %+v", out)
	}
	if last := f.backups(id).Restore; last == nil || last.BackupID != backup.ID {
		t.Fatalf("not put back: %+v", last)
	}

	// Nobody to ask: not kept for the owner, nothing done.
	for _, a := range []Ask{{Kind: AskDelete, Unit: id}, {Kind: AskRestore, Unit: id, askManage: askManage{Backup: backup.ID}}} {
		o := nobodyHere()
		o.keep = true
		if _, err := d.ask(a, o); err == nil || !strings.Contains(err.Error(), "nobody is here to confirm") {
			t.Fatalf("%s with nobody there: %v", a.Kind, err)
		}
		if kept, _ := f.host.KeptAsks(ctx(), alice, AskFilter{Session: "c1"}); len(kept) != 0 {
			t.Fatalf("%s was kept for the owner: %+v", a.Kind, kept)
		}
	}

	// A secret's value taken away; one without a value needs nothing.
	if out := d.asked(Ask{Kind: AskUnsetSecret, Unit: id, Secret: "API_TOKEN"}, yes()); out.Answer != AnswerUnneeded {
		t.Fatalf("unset of a secret with no value: %+v", out)
	}
	if _, err := f.host.SetSecret(ctx(), alice, id, "API_TOKEN", "tok-1", "alice"); err != nil {
		t.Fatal(err)
	}
	o = yes()
	out = d.asked(Ask{Kind: AskUnsetSecret, Unit: id, Secret: "API_TOKEN"}, o)
	if out.Answer != AnswerAccepted || out.Secret == nil || out.Secret.Set || o.seen()[0].Secret != "API_TOKEN" || !o.seen()[0].SecretSet {
		t.Fatalf("unset secret: %+v %+v", out, o.seen())
	}
	secrets, _ := f.host.secrets(ctx(), f.unit(id))
	for _, s := range secrets {
		if s.Name == "API_TOKEN" && s.Set {
			t.Fatal("the value is still there")
		}
	}

	// Who edits it: the card shows before and after.
	o = yes()
	out = d.asked(Ask{Kind: AskShare, Unit: id, askManage: askManage{Editors: []string{"bob", " bob ", "carol"}}}, o)
	if out.Answer != AnswerAccepted || !slices.Equal(out.Editors, []string{"bob", "carol"}) {
		t.Fatalf("share: %+v", out)
	}
	if c := o.seen()[0]; c.Editors == nil || len(c.Editors.Before) != 0 || !slices.Equal(c.Editors.After, []string{"bob", "carol"}) {
		t.Fatalf("share card: %+v", c.Editors)
	}
	if again := d.asked(Ask{Kind: AskShare, Unit: id, askManage: askManage{Editors: []string{"carol", "bob"}}}, yes()); again.Answer != AnswerUnneeded {
		t.Fatalf("the same editors again: %+v", again)
	}

	// Another Agent: after the move this conversation's Agent no longer has it.
	o = yes()
	out = d.asked(Ask{Kind: AskMove, Unit: id, askManage: askManage{Agent: "agent-2", AgentName: "客服助手"}}, o)
	if out.Answer != AnswerAccepted || !out.Moved || out.Unit.Agent != "agent-2" || o.seen()[0].MoveTo != "客服助手" {
		t.Fatalf("move: %+v %+v", out, o.seen())
	}
	if _, _, err := f.host.AgentBackups(ctx(), d.next(), id); codeOf(err) != CodeNotFound {
		t.Fatalf("the Agent it left still reaches it: %v", err)
	}

	// Deleted, from the Agent it is on now.
	other := &desk{f: f, work: Work{Owner: alice, Agent: "agent-2", Session: "c2", Workspace: d.work.Workspace}}
	o = yes()
	out = other.asked(Ask{Kind: AskDelete, Unit: id, Message: "不用了"}, o)
	if out.Answer != AnswerAccepted || !out.Deleted {
		t.Fatalf("delete: %+v", out)
	}
	if c := o.seen()[0]; c.Gone == nil || c.Gone.Versions != 1 || c.Gone.Backups < 1 || !c.Gone.Data || c.Message != "不用了" {
		t.Fatalf("delete card: %+v", c.Gone)
	}
	if u, err := f.host.byID(ctx(), id); err == nil && u.State != UnitDeleting {
		t.Fatalf("not deleted: %+v", u)
	}
}

// The Agent reads a service's backups and makes one, has a version packed,
// and reads what it asked for while nobody could answer; another Agent's
// service is not there for it.
func TestAnAgentReadsBackupsPackagesAndItsAsks(t *testing.T) {
	f := newFixture(t, backsUp)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	d := f.desk("c1")
	work := d.next()
	u, b, err := f.host.AgentBackupData(ctx(), work, id)
	if err != nil || u.ID != id || b.ID == "" || b.Kind != BackupMade {
		t.Fatalf("backup: %+v %v", b, err)
	}
	// The same order again makes no second backup.
	if _, again, err := f.host.AgentBackupData(ctx(), work, id); err != nil || again.ID != b.ID {
		t.Fatalf("repeated backup: %+v %v", again, err)
	}
	_, list, err := f.host.AgentBackups(ctx(), d.next(), id)
	if err != nil || len(list.Backups) != 1 || list.Backups[0].ID != b.ID || list.Limit != webservice.MaxDataBackups {
		t.Fatalf("backups: %+v %v", list, err)
	}
	pkg, label, err := f.host.AgentExport(ctx(), d.next(), id, KindSource, webservice.VersionRef{})
	if err != nil || pkg.Version.Number != 1 || label != today(1) || !strings.HasSuffix(pkg.FileName, ".zip") {
		t.Fatalf("export: %+v %q %v", pkg, label, err)
	}
	// A version is named as the Agent knows it.
	if _, named, err := f.host.AgentExport(ctx(), d.next(), id, KindSource, webservice.VersionRef{Label: today(1)}); err != nil || named != today(1) {
		t.Fatalf("export of "+today(1)+": %q %v", named, err)
	}
	if _, _, err := f.host.AgentExport(ctx(), d.next(), id, KindSource, webservice.VersionRef{Label: "v9.0.0"}); err == nil {
		t.Fatal("a version there is not was exported")
	}
	if _, _, err := f.host.AgentExport(ctx(), d.next(), id, "everything", webservice.VersionRef{}); err == nil {
		t.Fatal("a kind of package there is not")
	}
	stranger := &desk{f: f, work: Work{Owner: alice, Agent: "agent-2", Session: "c9", Workspace: d.work.Workspace}}
	if _, _, err := f.host.AgentBackups(ctx(), stranger.next(), id); codeOf(err) != CodeNotFound {
		t.Fatalf("another Agent reads the backups: %v", err)
	}
	if _, _, err := f.host.AgentExport(ctx(), stranger.next(), id, KindSource, webservice.VersionRef{}); codeOf(err) != CodeNotFound {
		t.Fatalf("another Agent exports it: %v", err)
	}

	// A stop asked while nobody was there waits for the owner, and the
	// conversation reads it back with what came of it.
	o := nobodyHere()
	o.keep = true
	if out := d.asked(Ask{Kind: AskStop, Unit: id}, o); out.Answer != AnswerPending {
		t.Fatalf("kept stop: %+v", out)
	}
	asked, err := f.host.AgentAsks(ctx(), d.next())
	if err != nil || len(asked.Asks) != 1 || asked.Asks[0].Kind != AskStop || asked.Asks[0].Unit != id || asked.Asks[0].State == "" {
		t.Fatalf("asks: %+v %v", asked, err)
	}
	if other, err := f.host.AgentAsks(ctx(), stranger.next()); err != nil || len(other.Asks) != 0 {
		t.Fatalf("another Agent's conversation reads them: %+v %v", other, err)
	}
}
