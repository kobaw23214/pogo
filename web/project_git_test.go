package web

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/web/projectgit"
)

func TestProjectGitHTTPFolderLifecycle(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	sid := h.createSession()
	project := filepath.Join(h.session(sid).cwd, "project")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "hello.txt"), []byte("hello world\n"), 0644); err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/sessions/" + sid + "/project-git"
	request := func(method, path, body string, want int, dest any) {
		t.Helper()
		resp := h.do(method, path, body)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d: %s (%v)", method, path, resp.StatusCode, want, data, err)
		}
		if dest != nil {
			if err := json.Unmarshal(data, dest); err != nil {
				t.Fatal(err)
			}
		}
	}
	state := func(method, path, body string) projectGitView {
		t.Helper()
		var view projectGitView
		request(method, path, body, 200, &view)
		return view
	}
	projectRoute := endpoint + "?dir=project"
	off := state("GET", projectRoute, "")
	if off.Enabled || off.Existing || off.State != nil || !off.CanWrite {
		t.Fatalf("unexpected initial state: %+v", off)
	}
	if _, err := os.Stat(filepath.Join(project, ".git")); !os.IsNotExist(err) {
		t.Fatalf("discovery initialized the project: %v", err)
	}
	request("PUT", projectRoute, `{"ignoreDotDirectories":false}`, 409, nil)
	on := state("PUT", projectRoute, `{"enabled":true}`)
	if !on.Enabled || !on.Existing || on.State == nil || on.Revision == "" || len(on.Changes) != 1 || on.Changes[0].Path != "hello.txt" {
		t.Fatalf("unexpected enabled state: %+v", on)
	}
	if !on.IgnoreDotDirectories {
		t.Fatal("new repository did not retain its dot-directory default")
	}
	if off := state("PUT", projectRoute, `{"ignoreDotDirectories":false}`); !off.Enabled || off.IgnoreDotDirectories {
		t.Fatal("could not opt out of dot-directory rule")
	}
	if check := state("GET", projectRoute, ""); check.IgnoreDotDirectories {
		t.Fatal("lost repository ignore preference")
	}
	if summary := state("GET", projectRoute+"&summary=1", ""); !summary.Enabled || summary.State != nil {
		t.Fatalf("summary should not walk working files: %+v", summary)
	}
	if child := state("GET", endpoint+"?dir=project/src", ""); child.Enabled || child.Parent != "project" {
		t.Fatalf("nested folder: %+v", child)
	}
	request("PUT", endpoint+"?dir=project/src", `{"enabled":true}`, 422, nil)
	var nestedSession struct {
		ID string `json:"session_id"`
	}
	request("POST", "/api/sessions", `{"workspace":"project/src"}`, 201, &nestedSession)
	nestedRoute := "/api/sessions/" + nestedSession.ID + "/project-git"
	if nested := state("GET", nestedRoute, ""); nested.Unavailable != "parent_outside" || nested.Parent != "" {
		t.Fatalf("session exposed a parent outside its cwd: %+v", nested)
	}
	request("PUT", nestedRoute, `{"enabled":true}`, 422, nil)
	var diff struct{ Patch string }
	request("GET", endpoint+"/diff?dir=project&path=hello.txt&scope=working", "", 200, &diff)
	if !strings.Contains(diff.Patch, "+hello world") {
		t.Fatalf("unexpected diff: %q", diff.Patch)
	}
	commit := map[string]any{"paths": []string{"hello.txt"}, "message": "Add greeting", "revision": on.Revision}
	if err := os.WriteFile(filepath.Join(project, "hello.txt"), []byte("hello again\n"), 0644); err != nil {
		t.Fatal(err)
	}
	request("POST", endpoint+"/commit?dir=project", studioBody(commit), 409, nil)
	latest := state("GET", projectRoute, "")
	commit["revision"] = latest.Revision
	saved := state("POST", endpoint+"/commit?dir=project", studioBody(commit))
	if saved.State == nil || saved.Head == "" || saved.CommittedHash != saved.Head ||
		len(saved.History) != 1 || saved.History[0].Subject != "Add greeting" || len(saved.Changes) != 0 {
		t.Fatalf("unexpected commit state: %+v", saved)
	}
	var commits []projectgit.CommitEntry
	request("GET", endpoint+"/history?dir=project", "", 200, &commits)
	if len(commits) != 1 || commits[0].Hash != saved.Head {
		t.Fatalf("recent commits %+v", commits)
	}
	var revisionChanges projectgit.CommitChanges
	request("GET", endpoint+"/history?dir=project&hash="+saved.Head, "", 200, &revisionChanges)
	if len(revisionChanges.Changes) != 1 || revisionChanges.Changes[0].Stats["commit"].Added != 1 {
		t.Fatalf("historical changes %+v", revisionChanges)
	}
	request("GET", endpoint+"/diff?dir=project&path=hello.txt&scope=commit&hash="+saved.Head, "", 200, &diff)
	if !strings.Contains(diff.Patch, "+hello again") {
		t.Fatalf("history patch %q", diff.Patch)
	}
	other := "/api/sessions/" + h.createSession() + "/project-git?dir=project"
	if shared := state("GET", other, ""); !shared.Enabled || shared.Head != saved.Head {
		t.Fatalf("second session did not pick up directory opt-in: %+v", shared)
	}
	if disabled := state("PUT", projectRoute, `{"enabled":false}`); disabled.Enabled || !disabled.Existing {
		t.Fatalf("disabled: %+v", disabled)
	}
	request("GET", endpoint+"/diff?dir=project&path=hello.txt&scope=working", "", 409, nil)
	reactivated := state("PUT", other, `{"enabled":true}`)
	if !reactivated.Enabled || reactivated.Head != saved.Head {
		t.Fatalf("existing repository was not reused: %+v", reactivated)
	}
	// A brand-new directory at the original pathname must not inherit the
	// persisted opt-in from the directory that used to be there.
	moved := project + "-moved"
	if err := os.Rename(project, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(project, 0755); err != nil {
		t.Fatal(err)
	}
	if replacement := state("GET", projectRoute, ""); replacement.Enabled || replacement.Existing {
		t.Fatalf("replaced directory inherited original project: %+v", replacement)
	}
	if err := os.Symlink(moved, filepath.Join(filepath.Dir(project), "linked")); err == nil {
		request("GET", endpoint+"?dir=linked", "", 403, nil)
	}
	request("GET", endpoint+"?dir=../other", "", 400, nil)

	// An unignored large generated file blocks a review, not repository
	// enablement. Neither a failed scan nor summary discovery implies clean.
	largeFile := filepath.Join(project, "generated.bin")
	if err := os.WriteFile(largeFile, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(largeFile, 33<<20); err != nil {
		t.Fatal(err)
	}
	requireLarge := func(view projectGitView) {
		t.Helper()
		if !view.Enabled || !view.Existing || view.Unavailable != "too_large" || view.State != nil {
			t.Fatalf("invalid oversized working tree state: %+v", view)
		}
	}
	requireLarge(state("PUT", projectRoute, `{"enabled":true}`))
	requireLarge(state("GET", projectRoute, ""))
	if summary := state("GET", projectRoute+"&summary=1", ""); !summary.Enabled {
		t.Fatalf("oversized folder lost its opt-in: %+v", summary)
	}
	if off := state("PUT", projectRoute, `{"enabled":false}`); off.Enabled || !off.Existing {
		t.Fatalf("could not disable oversized folder: %+v", off)
	}
	requireLarge(state("PUT", projectRoute, `{"enabled":true}`))
	if err := os.WriteFile(filepath.Join(project, ".gitignore"), []byte("generated.bin\n"), 0644); err != nil {
		t.Fatal(err)
	}
	recovered := state("GET", projectRoute, "")
	if !recovered.Enabled || recovered.Unavailable != "" || recovered.State == nil || len(recovered.Changes) != 1 || recovered.Changes[0].Path != ".gitignore" {
		t.Fatalf("review did not recover after ignore: %+v", recovered)
	}
}

func TestProjectGitHTTPRoomScope(t *testing.T) {
	h, agent := newRoomHarness(t, scriptedTurns(textTurn("unused")))
	room, sid := h.createRoom(aliceToken, agent, "Files", "bob")
	if err := os.Mkdir(filepath.Join(h.session(sid).cwd, "example"), 0755); err != nil {
		t.Fatal(err)
	}
	route := "/api/sessions/" + sid + "/project-git?dir=example"
	h.expect(bobToken, "PUT", route, `{"enabled":true}`, 200)
	var view projectGitView
	body := h.expect(aliceToken, "GET", route+"&summary=1", "", 200)
	if err := json.Unmarshal(body, &view); err != nil || !view.Enabled || !view.CanWrite {
		t.Fatalf("room owner received an invalid state: %+v (%v)", view, err)
	}
	h.expect(carolToken, "GET", route, "", 404)
	h.expect(carolToken, "PUT", route, `{"enabled":false}`, 404)
	personal := "/api/sessions/" + h.createAs(aliceToken) + "/project-git"
	h.expect(bobToken, "GET", personal, "", 404)
	h.expect(aliceToken, "GET", personal+"?room="+room, "", 404)
	if data := h.expect(aliceToken, "GET", personal, "", 200); !strings.Contains(string(data), `"unavailable":"reserved"`) {
		t.Fatalf("entire account was eligible: %s", data)
	}
}
