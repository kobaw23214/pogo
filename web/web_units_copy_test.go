package web

import (
	"net/http"
	"strings"
	"testing"
)

// An earlier version is stored again as the newest one, from the panel.
func TestWebUnitVersionsAreStoredAgain(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	base := "/api/web-units/" + id + "/versions"
	w.call(aliceToken, http.MethodPost, base, map[string]any{"base": 1, "files": []any{map[string]any{"path": "app.py", "content": "print('two')\n"}}}, http.StatusCreated)
	copied := w.call(aliceToken, http.MethodPost, base+"/1/copy", map[string]any{"base": 2}, http.StatusCreated)
	if copied["number"] != 3.0 || copied["source"] != "copy" || copied["note"] != "以 "+labelToday(1)+" 为准" || copied["base"] != 2.0 || copied["modified"] != 1.0 || copied["current"] != false {
		t.Fatalf("%v", copied)
	}
	unit := w.call(aliceToken, http.MethodGet, "/api/web-units/"+id, nil, http.StatusOK)
	if unit["latest_version"] != 3.0 || unit["current_version"] != 1.0 {
		t.Fatalf("%v", unit)
	}
	files := w.call(aliceToken, http.MethodGet, base+"/3/files?path=app.py", nil, http.StatusOK)
	if files["content"] != "print('hello')\n" {
		t.Fatalf("%v", files)
	}
	// 2 keeps only its record now (webunit/records.go): there is nothing of it to store again.
	gone := w.refused(aliceToken, http.MethodPost, base+"/2/copy", "", "VERSION_RECORD_ONLY", http.StatusGone)
	if details := gone["details"].(map[string]any); details["kept"] != "record" || details["version_label"] != labelToday(2) {
		t.Fatal(gone)
	}
	w.call(aliceToken, http.MethodPost, base, map[string]any{"base": 3, "files": []any{map[string]any{"path": "app.py", "content": "print('four')\n"}}}, http.StatusCreated)
	if again := w.call(aliceToken, http.MethodPost, base+"/1/copy", map[string]any{"note": "接着改第一版"}, http.StatusCreated); again["number"] != 5.0 || again["note"] != "接着改第一版" {
		t.Fatalf("%v", again)
	}
	stale := w.refused(aliceToken, http.MethodPost, base+"/1/copy", `{"base":3}`, "VERSION_STALE", http.StatusConflict)
	if details := stale["details"].(map[string]any); details["latest"] != 5.0 {
		t.Fatal(stale)
	}
	w.refused(aliceToken, http.MethodPost, base+"/5/copy", "", "NO_CHANGES", http.StatusConflict)
	w.refused(aliceToken, http.MethodPost, base+"/9/copy", "", "NOT_FOUND", http.StatusNotFound)
	w.refused(bobToken, http.MethodPost, base+"/1/copy", "", "NOT_FOUND", http.StatusNotFound)
	w.refused(aliceToken, http.MethodPost, base+"/1/copy", `{"note":"`+strings.Repeat("x", 1001)+`"}`, "INVALID_ARGUMENT", http.StatusBadRequest)
	for _, body := range []string{`{"base":"3"}`, `{"version":1}`, `[]`} {
		if status, data, _ := w.send(aliceToken, http.MethodPost, base+"/1/copy", "application/json", []byte(body)); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, status, data)
		}
	}
	if status, _, _ := w.send(aliceToken, http.MethodPost, base+"/x/copy", "application/json", nil); status != http.StatusNotFound {
		t.Fatalf("%d", status)
	}
}
