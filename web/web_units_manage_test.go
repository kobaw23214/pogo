package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// newManageRig is a conversation of Alice's with the Agent her service is on,
// on a platform that backs up data.
func newManageRig(t *testing.T) *askRig {
	t.Helper()
	w, _ := newWebUnitDataHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	sess := w.session(w.studioConversationAs(aliceToken, w.agent))
	person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sess.ID, Entrypoint: "pogo"})
	return &askRig{w: w, id: id, sess: sess, person: person}
}

// Through the conversation's own backend, as the tool reaches it: the Agent
// reads the service's backups and makes one, writes a package of it into the
// conversation's workspace, reads what it asked for, and asks for a backup to
// be put back, a secret's value to be taken away and the service to be
// deleted. Each of the asks is done on a yes on its card and not before, and
// none of them waits for the owner where nobody can be asked.
func TestAnAgentManagesItsServiceFromTheConversation(t *testing.T) {
	r := newManageRig(t)
	backend := r.w.mgr.webServiceBackend(r.sess)
	call := func(ctx context.Context, req webservice.Request) (map[string]any, error) {
		t.Helper()
		raw, err := backend.Execute(ctx, req)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err = json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return out, nil
	}
	must := func(req webservice.Request) map[string]any {
		t.Helper()
		out, err := call(r.person, req)
		if err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
		return out
	}

	if list := must(webservice.Request{Action: "backups", ServiceID: r.id}); len(list["backups"].([]any)) != 0 || list["limit"] != float64(webservice.MaxDataBackups) {
		t.Fatalf("backups: %v", list)
	}
	made := must(webservice.Request{Action: "backup", OperationID: "bk1", ServiceID: r.id})["backup"].(map[string]any)
	backup := fmt.Sprint(made["id"])
	if again := must(webservice.Request{Action: "backup", OperationID: "bk1", ServiceID: r.id})["backup"].(map[string]any); again["id"] != made["id"] {
		t.Fatalf("a repeated backup made another: %v %v", again, made)
	}
	if list := must(webservice.Request{Action: "backups", ServiceID: r.id}); len(list["backups"].([]any)) != 1 {
		t.Fatalf("backups after one: %v", list)
	}
	if asked := must(webservice.Request{Action: "requests"}); len(asked["asks"].([]any)) != 0 || len(asked["proposals"].([]any)) != 0 {
		t.Fatalf("requests: %v", asked)
	}
	// Versions by their labels, and what the first one brought.
	listed := must(webservice.Request{Action: "versions", ServiceID: r.id})
	if rows := listed["versions"].([]any); listed["total"] != 1.0 || len(rows) != 1 || rows[0].(map[string]any)["service_version"] != labelToday(1) || rows[0].(map[string]any)["in_use"] != true {
		t.Fatalf("versions: %v", listed)
	}
	// The first version was made from no other: it says so, with no empty
	// base_version for a model to guess at.
	if diff := must(webservice.Request{Action: "diff", ServiceID: r.id, ServiceVersion: webservice.VersionRef{Label: labelToday(1)}}); diff["service_version"] != labelToday(1) || len(diff["changes"].([]any)) == 0 || diff["from_empty"] != true || diff["base_version"] != nil {
		t.Fatalf("diff: %v", diff)
	}

	// The package goes into the workspace under a name of its own; a second
	// one does not write over the first.
	first := must(webservice.Request{Action: "export", ServiceID: r.id})
	second := must(webservice.Request{Action: "export", ServiceID: r.id})
	for _, pkg := range []map[string]any{first, second} {
		at := filepath.Join(r.sess.cwd, filepath.FromSlash(fmt.Sprint(pkg["path"])))
		info, err := os.Stat(at)
		if err != nil || info.Size() == 0 || pkg["package"] != "source" || pkg["service_version"] != labelToday(1) || !strings.HasPrefix(fmt.Sprint(pkg["path"]), "deliveries/") {
			t.Fatalf("export: %v %v", pkg, err)
		}
	}
	if first["path"] == second["path"] {
		t.Fatalf("the second package wrote over the first: %v", first["path"])
	}

	// A request asked on its card: what it says, and nothing before a yes.
	asked := func(req webservice.Request, allow bool) map[string]any {
		t.Helper()
		outcomes := make(chan askOutcome, 1)
		go func() {
			receipt, err := call(r.person, req)
			outcomes <- askOutcome{receipt, err}
		}()
		gate := waitPendingGate(t, r.sess)
		if gate.Tool != WebServiceRequestCard {
			t.Fatalf("%s: %s", req.Action, gate.Tool)
		}
		var card webunit.AskCard
		if err := json.Unmarshal(gate.Args, &card); err != nil || card.Kind != req.Action || card.Unit != r.id {
			t.Fatalf("%s card: %s %v", req.Action, gate.Args, err)
		}
		if req.Action == webunit.AskRestore && (card.Backup == nil || card.Backup.ID != backup) {
			t.Fatalf("restore card: %s", gate.Args)
		}
		// The backup made, and the one the restore kept of the data it replaced.
		if req.Action == webunit.AskDelete && (card.Gone == nil || card.Gone.Versions != 1 || card.Gone.Backups != 2 || !card.Gone.Data) {
			t.Fatalf("delete card: %s", gate.Args)
		}
		r.decide(gate.GateID, allow, "")
		out := outcomeOf(t, outcomes)
		if out.err != nil {
			t.Fatalf("%s: %v", req.Action, out.err)
		}
		return out.receipt
	}
	restored := asked(webservice.Request{Action: "restore", OperationID: "rs1", ServiceID: r.id, BackupID: backup, Message: "回到刚才的数据"}, true)
	if restored["answer"] != webunit.AnswerAccepted || restored["restore"].(map[string]any)["backup_id"] != backup {
		t.Fatalf("restore: %v", restored)
	}
	if out := must(webservice.Request{Action: "unset_secret", OperationID: "us1", ServiceID: r.id, Secret: "API_TOKEN"}); out["answer"] != webunit.AnswerUnneeded {
		t.Fatalf("unset of a secret with no value: %v", out)
	}

	// Nobody to ask: nothing done, nothing kept.
	nobody := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: r.sess.ID, Entrypoint: "pogo", TaskID: "job-1"})
	if _, err := call(nobody, webservice.Request{Action: "delete", OperationID: "dl0", ServiceID: r.id}); err == nil || !strings.Contains(err.Error(), "CONFIRMATION_UNAVAILABLE") {
		t.Fatalf("delete with nobody there: %v", err)
	}
	if kept := must(webservice.Request{Action: "requests"}); len(kept["asks"].([]any)) != 0 {
		t.Fatalf("kept for the owner: %v", kept)
	}

	if declined := asked(webservice.Request{Action: "delete", OperationID: "dl1", ServiceID: r.id}, false); declined["answer"] != webunit.AnswerDeclined {
		t.Fatalf("declined delete: %v", declined)
	}
	r.w.call(aliceToken, http.MethodGet, "/api/web-units/"+r.id, nil, http.StatusOK)
	deleted := asked(webservice.Request{Action: "delete", OperationID: "dl2", ServiceID: r.id, Message: "不用了"}, true)
	if deleted["answer"] != webunit.AnswerAccepted || deleted["deleted"] != true {
		t.Fatalf("delete: %v", deleted)
	}
	waitFor(t, 5e9, func() bool {
		listed := r.w.call(aliceToken, http.MethodGet, "/api/web-units", nil, http.StatusOK)
		for _, u := range listed["units"].([]any) {
			if u.(map[string]any)["id"] == r.id && u.(map[string]any)["state"] != "deleting" {
				return false
			}
		}
		return true
	})
}
