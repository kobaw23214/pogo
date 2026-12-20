package web

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// webUnitDataRunner is a runner that copies a service's data: a text in a file.
type webUnitDataRunner struct {
	*webUnitRunner
	data   map[string]string
	copies map[string][]webservice.DataBackup
	texts  map[string]string
	slow   bool // copies wait until this is taken back
	broken bool // what is read breaks off
}

func (r *webUnitDataRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	out, err := r.webUnitRunner.Capabilities(ctx)
	out.Features = append(out.Features, webservice.FeatureDataBackup)
	return out, err
}

func (r *webUnitDataRunner) add(rec webservice.Record, id, text string) webservice.DataBackup {
	b := webservice.DataBackup{ID: id, Generation: rec.Generation, Files: 1, Bytes: int64(len(text)), CreatedAt: time.Date(2026, 11, 26, 4, 5, 6, 0, time.UTC).Add(time.Duration(len(r.texts)) * time.Second)}
	r.copies[rec.ServiceID] = append(r.copies[rec.ServiceID], b)
	r.texts[id] = text
	return b
}

func (r *webUnitDataRunner) BackupData(ctx context.Context, rec webservice.Record, id string) (webservice.DataBackup, error) {
	for {
		r.mu.Lock()
		if !r.slow {
			break
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return webservice.DataBackup{}, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	defer r.mu.Unlock()
	return r.add(rec, id, r.data[rec.ServiceID]), nil
}

func (r *webUnitDataRunner) ReceiveDataBackup(_ context.Context, rec webservice.Record, id string, content io.Reader) (webservice.DataBackup, error) {
	in := tar.NewReader(content)
	header, err := in.Next()
	if err != nil {
		return webservice.DataBackup{}, webservice.Fail(webservice.CodeBackupInvalid, "this is not a tar")
	}
	if header.Typeflag != tar.TypeReg {
		return webservice.DataBackup{}, &webservice.Error{Code: webservice.CodeBackupInvalid, Message: "a link", Details: map[string]any{"path": header.Name}}
	}
	text, err := io.ReadAll(in)
	if err != nil {
		return webservice.DataBackup{}, err
	}
	switch string(text) {
	case "more than there is room for":
		return webservice.DataBackup{}, &webservice.Error{Code: "STORAGE_LIMIT_EXCEEDED", Message: "scripted", Details: map[string]any{"limit": "disk"}}
	case "more than there is time for":
		return webservice.DataBackup{}, &webservice.Error{Code: webservice.CodeDataTimeout, Message: "scripted", Retryable: true}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.add(rec, id, string(text)), nil
}

func (r *webUnitDataRunner) DataBackups(_ context.Context, rec webservice.Record) ([]webservice.DataBackup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.copies[rec.ServiceID]), nil
}

func (r *webUnitDataRunner) ReadDataBackup(_ context.Context, _ webservice.Record, id string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	content := io.Reader(bytes.NewReader(webUnitDataTar(tar.TypeReg, r.texts[id])))
	if r.broken {
		content = io.MultiReader(io.LimitReader(content, 100), webUnitBroken{})
	}
	return io.NopCloser(content), nil
}

func (r *webUnitDataRunner) RestoreData(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[rec.ServiceID] = r.texts[id]
	return nil
}

func (r *webUnitDataRunner) DeleteDataBackup(_ context.Context, rec webservice.Record, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copies[rec.ServiceID] = slices.DeleteFunc(r.copies[rec.ServiceID], func(b webservice.DataBackup) bool { return b.ID == id })
	return nil
}

func webUnitDataTar(kind byte, text string) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	_ = w.WriteHeader(&tar.Header{Name: "data.txt", Typeflag: kind, Mode: 0o644, Size: int64(len(text)), Linkname: "x"})
	_, _ = io.WriteString(w, text)
	_ = w.Close()
	return out.Bytes()
}

func newWebUnitDataHarness(t *testing.T) (*webUnitHarness, *webUnitDataRunner) {
	runner := &webUnitDataRunner{webUnitRunner: &webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}, data: map[string]string{}, copies: map[string][]webservice.DataBackup{}, texts: map[string]string{}}
	w := newWebUnitHarnessOn(t, runner)
	w.runner = runner.webUnitRunner
	return w, runner
}

func TestWebUnitDataIsBackedUpAndPutBack(t *testing.T) {
	w, runner := newWebUnitDataHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	service := w.ready(aliceToken, id)["service_id"].(string)
	base := "/api/web-units/" + id + "/data/"
	list := func() []any {
		t.Helper()
		answer := w.call(aliceToken, http.MethodGet, base+"backups", nil, http.StatusOK)
		if answer["limit"] != float64(5) {
			t.Fatal(answer)
		}
		return answer["backups"].([]any)
	}
	if got := list(); len(got) != 0 {
		t.Fatal(got)
	}
	runner.mu.Lock()
	runner.data[service] = "one"
	runner.mu.Unlock()
	made := w.call(aliceToken, http.MethodPost, base+"backup", map[string]any{"operation_id": "op-1"}, http.StatusCreated)
	backup := made["backup"].(map[string]any)
	first := backup["id"].(string)
	if made["state"] != "done" || made["operation_id"] != "op-1" || backup["kind"] != "made" || backup["bytes"] != float64(3) {
		t.Fatal(made)
	}
	if again := w.call(aliceToken, http.MethodPost, base+"backup", map[string]any{"operation_id": "op-1"}, http.StatusCreated); again["backup"].(map[string]any)["id"] != first || len(list()) != 1 {
		t.Fatal(again)
	}
	// Downloaded, and uploaded again both ways.
	status, data, header := w.send(aliceToken, http.MethodGet, base+"backups/"+first, "", nil)
	if status != http.StatusOK || !bytes.Equal(data, webUnitDataTar(tar.TypeReg, "one")) || header.Get("Content-Type") != "application/x-tar" || !strings.Contains(header.Get("Content-Disposition"), `attachment; filename="demo-data-20261126-040506.tar"`) || header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %v", status, data, header)
	}
	status, data, _ = w.send(aliceToken, http.MethodPost, base+"backups?operation_id=op-2", "application/x-tar", webUnitDataTar(tar.TypeReg, "brought"))
	var uploaded map[string]map[string]any
	if err := json.Unmarshal(data, &uploaded); err != nil || status != http.StatusCreated || uploaded["backup"]["kind"] != "uploaded" || uploaded["backup"]["bytes"] != float64(7) {
		t.Fatalf("%d %s", status, data)
	}
	var form bytes.Buffer
	parts := multipart.NewWriter(&form)
	part, err := parts.CreateFormFile("file", "data.tar")
	if err == nil {
		_, err = part.Write(webUnitDataTar(tar.TypeReg, "in a form"))
	}
	if err = errors.Join(err, parts.Close()); err != nil {
		t.Fatal(err)
	}
	if status, data, _ = w.send(aliceToken, http.MethodPost, base+"backups", parts.FormDataContentType(), form.Bytes()); status != http.StatusCreated || len(list()) != 3 {
		t.Fatalf("%d %s", status, data)
	}
	for text, want := range map[string]int{"more than there is room for": http.StatusRequestEntityTooLarge, "more than there is time for": http.StatusGatewayTimeout} {
		if status, data, _ = w.send(aliceToken, http.MethodPost, base+"backups", "application/x-tar", webUnitDataTar(tar.TypeReg, text)); status != want {
			t.Fatalf("%s: %d %s", text, status, data)
		}
	}
	for body, path := range map[string]any{"not a tar": nil, string(webUnitDataTar(tar.TypeSymlink, "")): "data.txt"} {
		status, data, _ = w.send(aliceToken, http.MethodPost, base+"backups", "application/octet-stream", []byte(body))
		var refused struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		}
		if err = json.Unmarshal(data, &refused); err != nil || status != http.StatusUnprocessableEntity || refused.Code != "BACKUP_INVALID" || refused.Details["path"] != path {
			t.Fatalf("%d %s", status, data)
		}
	}
	// Put back: the service is stopped, has it, and is started again.
	runner.mu.Lock()
	runner.data[service] = "two"
	runner.mu.Unlock()
	order := map[string]any{"backup_id": first, "operation_id": "restore-1"}
	for range 2 {
		answer := w.call(aliceToken, http.MethodPost, base+"restore", order, http.StatusAccepted)
		if restore := answer["restore"].(map[string]any); answer["id"] != id || restore["backup_id"] != first || restore["operation_id"] != "restore-1" {
			t.Fatal(answer)
		}
	}
	var last map[string]any
	waitFor(t, 5*time.Second, func() bool {
		last, _ = w.call(aliceToken, http.MethodGet, base+"backups", nil, http.StatusOK)["restore"].(map[string]any)
		return last["state"] != "restoring"
	})
	if unit := w.ready(aliceToken, id); last["state"] != "restored" || last["started"] != true || last["kept"] != true || unit["generation"] != float64(2) || unit["current_version"] != float64(1) {
		t.Fatalf("%v %v", last, unit)
	}
	runner.mu.Lock()
	if runner.data[service] != "one" || runner.texts[last["previous_id"].(string)] != "two" {
		t.Errorf("%q %v", runner.data[service], runner.texts)
	}
	runner.mu.Unlock()
	if got := list(); got[0].(map[string]any)["kind"] != "replaced" || len(got) != 4 {
		t.Fatal(got)
	}
	// What is stopped is started with it only when that is asked for.
	for _, b := range list() {
		if other := b.(map[string]any)["id"].(string); other != first {
			w.call(aliceToken, http.MethodDelete, base+"backups/"+other, nil, http.StatusNoContent)
		}
	}
	w.call(aliceToken, http.MethodPost, "/api/web-units/"+id+"/stop", map[string]any{}, http.StatusOK)
	for i, start := range []bool{false, true} {
		w.call(aliceToken, http.MethodPost, base+"restore", map[string]any{"backup_id": first, "start": start, "operation_id": fmt.Sprint("restore-stopped-", i)}, http.StatusAccepted)
		waitFor(t, 5*time.Second, func() bool {
			last, _ = w.call(aliceToken, http.MethodGet, base+"backups", nil, http.StatusOK)["restore"].(map[string]any)
			return last["operation_id"] == fmt.Sprint("restore-stopped-", i) && last["state"] != "restoring"
		})
		if last["state"] != "restored" || last["started"] != start {
			t.Fatalf("%v", last)
		}
	}
	w.ready(aliceToken, id)
	// One that is broken off does not end like one that is whole.
	runner.mu.Lock()
	runner.broken = true
	runner.mu.Unlock()
	req, err := http.NewRequest(http.MethodGet, w.srv.URL+base+"backups/"+first, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	resp, err := w.srv.Client().Do(req)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("half a backup was sent as a whole one")
	}
	for range 2 {
		if status, data, _ = w.send(aliceToken, http.MethodDelete, base+"backups/"+first, "", nil); status != http.StatusNoContent {
			t.Fatalf("%d %s", status, data)
		}
	}
	w.refused(aliceToken, http.MethodGet, base+"backups/"+first, "", "BACKUP_NOT_FOUND", http.StatusNotFound)
	w.refused(aliceToken, http.MethodPost, base+"restore", `{"backup_id":"`+first+`"}`, "BACKUP_NOT_FOUND", http.StatusNotFound)
	for _, body := range []string{`{"backup":"x"}`, `[]`, `{"start":"yes"}`} {
		if status, data, _ = w.send(aliceToken, http.MethodPost, base+"restore", "application/json", []byte(body)); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, status, data)
		}
	}
	for _, body := range []string{`{"operation_id":"a b"}`, `{"operation_id":"` + strings.Repeat("x", 200) + `"}`} {
		w.refused(aliceToken, http.MethodPost, base+"backup", body, "INVALID_ARGUMENT", http.StatusBadRequest)
	}
	// Five are enough.
	for len(list()) < 5 {
		w.call(aliceToken, http.MethodPost, base+"backup", nil, http.StatusCreated)
	}
	full := w.refused(aliceToken, http.MethodPost, base+"backup", "", "QUOTA_EXCEEDED", http.StatusConflict)
	if details := full["details"].(map[string]any); details["limit"] != float64(5) || details["oldest"] == nil {
		t.Fatal(full)
	}
}

// A copy that takes its time is asked for again.
func TestWebUnitBackupsThatTakeTheirTime(t *testing.T) {
	old := webUnitBackupWait
	webUnitBackupWait = 50 * time.Millisecond
	t.Cleanup(func() { webUnitBackupWait = old })
	w, runner := newWebUnitDataHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	base := "/api/web-units/" + id + "/data/"
	runner.mu.Lock()
	runner.slow = true
	runner.mu.Unlock()
	begun := w.call(aliceToken, http.MethodPost, base+"backup", nil, http.StatusAccepted)
	operation, _ := begun["operation_id"].(string)
	if begun["state"] != "running" || operation == "" {
		t.Fatal(begun)
	}
	if again := w.call(aliceToken, http.MethodPost, base+"backup", map[string]any{"operation_id": operation}, http.StatusAccepted); again["operation_id"] != operation {
		t.Fatal(again)
	}
	w.refused(aliceToken, http.MethodPost, base+"backup", "", "DATA_BUSY", http.StatusConflict)
	runner.mu.Lock()
	runner.slow = false
	runner.mu.Unlock()
	waitFor(t, 5*time.Second, func() bool {
		return len(w.call(aliceToken, http.MethodGet, base+"backups", nil, http.StatusOK)["backups"].([]any)) == 1
	})
	if done := w.call(aliceToken, http.MethodPost, base+"backup", map[string]any{"operation_id": operation}, http.StatusCreated); done["state"] != "done" {
		t.Fatal(done)
	}
}

// Nobody reaches another account's data, and a platform that has no backups says
// so.
func TestWebUnitDataIsItsOwnersAlone(t *testing.T) {
	w, _ := newWebUnitDataHarness(t)
	id := w.imported(aliceToken, webUnitProject(), true)["id"].(string)
	w.ready(aliceToken, id)
	base := "/api/web-units/" + id + "/data/"
	first := w.call(aliceToken, http.MethodPost, base+"backup", nil, http.StatusCreated)["backup"].(map[string]any)["id"].(string)
	attempts := [][3]string{
		{http.MethodGet, "backups", ""}, {http.MethodPost, "backup", ""}, {http.MethodPost, "backups", "x"}, {http.MethodGet, "backups/" + first, ""},
		{http.MethodPost, "restore", `{"backup_id":"` + first + `"}`}, {http.MethodDelete, "backups/" + first, ""},
	}
	for _, a := range attempts {
		w.refused(bobToken, a[0], base+a[1], a[2], "NOT_FOUND", http.StatusNotFound)
		if status, data, _ := w.send("", a[0], base+a[1], "", []byte(a[2])); status != http.StatusUnauthorized {
			t.Errorf("%v without an account: %d %s", a, status, data)
		}
	}
	if list := w.call(aliceToken, http.MethodGet, base+"backups", nil, http.StatusOK)["backups"].([]any); len(list) != 1 {
		t.Fatal(list)
	}
	old := newWebUnitHarness(t)
	id = old.imported(aliceToken, webUnitProject(), true)["id"].(string)
	old.ready(aliceToken, id)
	for _, a := range attempts {
		old.refused(aliceToken, a[0], "/api/web-units/"+id+"/data/"+a[1], a[2], "FEATURE_UNAVAILABLE", http.StatusConflict)
	}
}
