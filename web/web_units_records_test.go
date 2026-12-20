package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The panel lists every version a service was given: whole, or a record of
// which only what it was is read (webunit/records.go). What needs the files of
// a record is refused as gone.
func TestWebUnitVersionsKeepTheirRecords(t *testing.T) {
	w := newWebUnitHarness(t)
	id := w.imported(aliceToken, webUnitProject(), false)["id"].(string)
	unit := "/api/web-units/" + id
	for n := 1; n <= 2; n++ {
		w.call(aliceToken, http.MethodPost, unit+"/versions", map[string]any{"base": n, "note": fmt.Sprintf("第 %d 次改", n), "files": []any{map[string]any{"path": "app.py", "content": fmt.Sprintf("print(%d)\n", n+1)}}}, http.StatusCreated)
	}
	listed := w.call(aliceToken, http.MethodGet, unit+"/versions", nil, http.StatusOK)
	kept := []string{}
	for _, row := range listed["versions"].([]any) {
		kept = append(kept, fmt.Sprintf("%v:%v", row.(map[string]any)["number"], row.(map[string]any)["keeps"]))
	}
	if got := strings.Join(kept, " "); got != "3:files 2:record 1:files" || listed["with_files"] != 2.0 || listed["total"] != 3.0 {
		t.Fatalf("%s %v", got, listed)
	}
	record := listed["versions"].([]any)[1].(map[string]any)
	if record["label"] != labelToday(2) || record["note"] != "第 1 次改" || record["source"] != "edit" || record["modified"] != 1.0 || record["files"] != 2.0 || record["current"] != false ||
		record["profile"] != "python-web" || record["recorded_at"] == nil || record["result"] != nil || record["base_label"] != labelToday(1) {
		t.Fatalf("%v", record)
	}
	detail := w.call(aliceToken, http.MethodGet, unit+"/versions/2", nil, http.StatusOK)
	if detail["keeps"] != "record" || detail["manifest"] != nil || detail["changes"] != nil || detail["label"] != labelToday(2) {
		t.Fatalf("%v", detail)
	}
	newest := w.call(aliceToken, http.MethodGet, unit+"/versions/3", nil, http.StatusOK)
	if newest["keeps"] != "files" || newest["compared_keeps"] != "record" || newest["manifest"] == nil {
		t.Fatalf("%v", newest)
	}
	if first := w.call(aliceToken, http.MethodGet, unit+"/versions/1", nil, http.StatusOK); first["keeps"] != "files" || first["compared_keeps"] != nil {
		t.Fatalf("%v", first)
	}
	for _, refused := range []struct{ method, path, body string }{
		{http.MethodGet, unit + "/versions/2/files", ""},
		{http.MethodGet, unit + "/versions/2/files?path=app.py", ""},
		{http.MethodGet, unit + "/versions/3/diff?base=2", ""},
		{http.MethodGet, unit + "/versions/2/diff", ""},
		{http.MethodPost, unit + "/versions/2/activate", "{}"},
		{http.MethodPost, unit + "/versions/2/copy", ""},
		{http.MethodGet, unit + "/export?version=2", ""},
	} {
		gone := w.refused(aliceToken, refused.method, refused.path, refused.body, "VERSION_RECORD_ONLY", http.StatusGone)
		if details := gone["details"].(map[string]any); details["kept"] != "record" || details["version_label"] != labelToday(2) || fmt.Sprint(details["versions"]) != "["+labelToday(3)+" "+labelToday(1)+"]" {
			t.Fatalf("%s %s: %v", refused.method, refused.path, gone)
		}
	}
	w.refused(aliceToken, http.MethodGet, unit+"/versions/4", "", "NOT_FOUND", http.StatusNotFound)
	// How many there are counts the records; how many are whole, beside it.
	usage := w.call(aliceToken, http.MethodGet, unit+"/usage", nil, http.StatusOK)
	if source := usage["source"].(map[string]any); source["versions"] != 3.0 || source["with_files"] != 2.0 {
		t.Fatalf("%v", usage["source"])
	}
	// How many versions are kept is no limit of the platform's any more.
	units := w.call(aliceToken, http.MethodGet, "/api/web-units", nil, http.StatusOK)
	if limits := units["platform"].(map[string]any)["limits"].(map[string]any); limits["versions"] != nil {
		t.Fatalf("%v", limits)
	}
}
