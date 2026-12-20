package webunit

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// An Agent that looks at a service is told what it uses, against the limits
// it runs with; one that never ran has nothing to tell.
func TestAnAgentSeesWhatAServiceUses(t *testing.T) {
	f := newFixture(t, buildsHere)
	project := testedProject()
	project[ManifestFile] = strings.Replace(project[ManifestFile], `"health":"/health"`, `"health":"/health","resources":{"memory_mib":256}`, 1)
	id := f.imported(alice, project, false).Unit.ID
	d := f.desk("c1")
	r, err := f.host.AgentStatus(ctx(), d.next(), id)
	if err != nil || r.Usage != nil {
		t.Fatalf("never started: %+v %v", r.Usage, err)
	}
	if data, _ := json.Marshal(r); strings.Contains(string(data), `"usage"`) {
		t.Fatalf("never started: %s", data)
	}
	if _, err = f.host.Start(ctx(), alice, id, "alice"); err != nil {
		t.Fatal(err)
	}
	f.ready(id)
	// The runner of the fixture reads 5 MiB and 7 processes at every round.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if r, err = f.host.AgentStatus(ctx(), d.next(), id); err != nil {
			t.Fatal(err)
		}
		if u := r.Usage; u != nil && u.Pids != nil && u.Pids.Now != nil && u.Pids.Max != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	u := r.Usage
	if u == nil || u.CPUs == nil || u.CPUs.Now == nil || *u.CPUs.Now != 0 || u.MemoryMiB == nil || u.MemoryMiB.Now == nil || *u.MemoryMiB.Now != 5 || u.MemoryMiB.Limit != 256 ||
		u.Pids == nil || u.Pids.Now == nil || *u.Pids.Now != 7 || u.Pids.Limit != 128 || u.Pids.Max == nil || u.Pids.Max.Last5 == nil || *u.Pids.Max.Last5 != 7 || u.HistoryMinutes == nil || *u.HistoryMinutes != 1 {
		data, _ := json.Marshal(u)
		t.Fatalf("running: %s", data)
	}
	if u.CPUs.Limit != r.Resources.CPUs && r.Resources.CPUs != 0 {
		t.Fatalf("the processors it may use: %v, resources %+v", u.CPUs.Limit, r.Resources)
	}
	// Another Agent, or another account, is told nothing of it.
	w := d.next()
	w.Owner = bob
	_, err = f.host.AgentStatus(ctx(), w, id)
	wantCode(t, err, CodeNotFound)
}
