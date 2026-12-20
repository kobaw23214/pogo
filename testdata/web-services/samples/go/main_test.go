package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	store := &Store{path: filepath.Join(t.TempDir(), "notes.json")}
	var server *httptest.Server
	// The handler needs the address the test server ends up on.
	server = httptest.NewUnstartedServer(nil)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Handler(store, server.URL).ServeHTTP(w, r)
	})
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func get(t *testing.T, url string, out any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode
}

func TestHealth(t *testing.T) {
	if status := get(t, newServer(t).URL+"/health", nil); status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
}

func TestNotesAreKept(t *testing.T) {
	server := newServer(t)
	res, err := http.Post(server.URL+"/api/notes", "application/json", strings.NewReader(`{"text":" 买牛奶 "}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", res.StatusCode)
	}
	var list struct{ Notes []Note }
	get(t, server.URL+"/api/notes", &list)
	if len(list.Notes) != 1 || list.Notes[0].Text != "买牛奶" || list.Notes[0].ID == "" {
		t.Fatalf("notes = %+v", list.Notes)
	}
}

func TestEmptyNoteIsRefused(t *testing.T) {
	res, err := http.Post(newServer(t).URL+"/api/notes", "application/json", strings.NewReader(`{"text":"  "}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty note = %d", res.StatusCode)
	}
}

func TestReachesItself(t *testing.T) {
	var out struct{ OK bool }
	if status := get(t, newServer(t).URL+"/api/self", &out); status != http.StatusOK || !out.OK {
		t.Fatalf("self = %d %+v", status, out)
	}
}
