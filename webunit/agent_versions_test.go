package webunit

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/webservice"
)

// The Agent reads a service's versions newest first, by their labels, and what
// changed from one to another: by default the newest against the one it was
// made from. Another Agent's service is not there for it.
func TestAnAgentReadsTheVersionsAndWhatChanged(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	f.edited(id, 1, map[string]string{"app.py": "print('two')\n"})
	d := f.desk("c1")

	u, versions, whole, total, err := f.host.AgentVersions(ctx(), d.next(), id)
	if err != nil || u.ID != id || total != 2 || len(versions) != 2 || fmt.Sprint(whole) != "["+today(2)+" "+today(1)+"]" {
		t.Fatalf("versions: %+v %v %d %v", versions, whole, total, err)
	}
	if versions[0].Version != today(2) || versions[0].Base != today(1) || versions[0].InUse || versions[1].Version != today(1) || !versions[1].InUse || versions[0].Kept != KeepsFiles || versions[1].Kept != KeepsFiles {
		t.Fatalf("newest first, by label, the one in use marked: %+v", versions)
	}
	_, diff, err := f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{}, webservice.VersionRef{})
	if err != nil || diff.VersionLabel != today(2) || diff.BaseLabel != today(1) {
		t.Fatalf("diff: %+v %v", diff, err)
	}
	changed := map[string]string{}
	for _, c := range diff.Changes {
		changed[c.Path] = c.Status
	}
	if changed["app.py"] == "" {
		t.Fatalf("app.py is not among the changes: %+v", diff.Changes)
	}
	// Named the other way round, by label.
	if _, back, err := f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{Label: today(1)}, webservice.VersionRef{Label: today(2)}); err != nil || back.VersionLabel != today(1) || back.BaseLabel != today(2) || len(back.Changes) == 0 {
		t.Fatalf("%s against %s: %+v %v", today(1), today(2), back, err)
	}
	if _, _, err := f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{Label: "v7.0.0"}, webservice.VersionRef{}); err == nil {
		t.Fatal("a version there is not was compared")
	}
	stranger := &desk{f: f, work: Work{Owner: alice, Agent: "agent-2", Session: "c9", Workspace: d.work.Workspace}}
	if _, _, _, _, err := f.host.AgentVersions(ctx(), stranger.next(), id); codeOf(err) != CodeNotFound {
		t.Fatalf("another Agent reads the versions: %v", err)
	}
	if _, _, err := f.host.AgentDiff(ctx(), stranger.next(), id, webservice.VersionRef{}, webservice.VersionRef{}); codeOf(err) != CodeNotFound {
		t.Fatalf("another Agent compares them: %v", err)
	}
}

// The version an Agent compares often was made from one that keeps only its
// record: compared by default, the refusal says so and names those that are
// whole, rather than that the version asked about is not there.
func TestAnAgentComparesAVersionWhoseBaseIsNoLongerKept(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), true).Unit.ID
	f.ready(id)
	for i := 1; i < 4; i++ {
		f.edited(id, i, map[string]string{"app.py": fmt.Sprintf("print(%d)\n", i+1)})
	}
	if got := f.numbers(id); got != "[4 1]" {
		t.Fatal(got)
	}
	d := f.desk("c1")
	_, _, err := f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{}, webservice.VersionRef{})
	var refused *webservice.Error
	if !errors.As(err, &refused) || refused.Code != CodeVersionRecordOnly || !strings.Contains(refused.Message, "keeps only the record of "+today(3)+", the version "+today(4)+" was made from") || !strings.Contains(refused.Message, today(4)+", "+today(1)) {
		t.Fatalf("%s made from %s, which keeps only its record: %v", today(4), today(3), err)
	}
	// Named, the one it is compared with is there.
	if _, diff, err := f.host.AgentDiff(ctx(), d.next(), id, webservice.VersionRef{}, webservice.VersionRef{Label: today(1)}); err != nil || diff.BaseLabel != today(1) || len(diff.Changes) == 0 {
		t.Fatalf("%s against %s: %+v %v", today(4), today(1), diff, err)
	}
	// A version named that keeps only its record is refused as such, by its label.
	for _, refs := range [][2]webservice.VersionRef{{{Label: today(2)}, {}}, {{}, {Label: today(2)}}} {
		_, _, err := f.host.AgentDiff(ctx(), d.next(), id, refs[0], refs[1])
		if !errors.As(err, &refused) || refused.Code != CodeVersionRecordOnly || !strings.Contains(refused.Message, "keeps only the record of "+today(2)) || refused.Details["kept"] != KeepsRecord {
			t.Fatalf("%s named: %v", today(2), err)
		}
	}
}
