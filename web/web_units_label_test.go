package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webunit"
)

// labelDay is what the nth version stored days from today is called, and
// labelToday what the nth stored today is.
func labelDay(days, nth int) string {
	return webunit.DayLabel(time.Now().AddDate(0, 0, days), nth).String()
}

func labelToday(nth int) string { return labelDay(0, nth) }

// The panel says what each version is called beside its number, and what the
// next one will be called unless the person says otherwise: after the day it
// is stored, and which of that day's it is. Whatever stores a version takes
// what it is to be called.
func TestTheVersionsOfAServiceHaveLabels(t *testing.T) {
	w := newWebUnitHarness(t)
	made := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "新的", "profile": "python-web", "agent": w.agent}, http.StatusCreated)
	id := made["id"].(string)
	unit := "/api/web-units/" + id
	if made["current_version_label"] != labelToday(1) || made["latest_version_label"] != labelToday(1) || made["next_version_label"] != labelToday(2) {
		t.Fatalf("made: %v", made)
	}
	edit := func(base int, content, label string) map[string]any {
		body := map[string]any{"base": base, "files": []map[string]any{{"path": "app.py", "content": content}}}
		if label != "" {
			body["label"] = label
		}
		return w.call(aliceToken, http.MethodPost, unit+"/versions", body, http.StatusCreated)
	}
	if second := edit(1, "print(2)\n", ""); second["label"] != labelToday(2) || second["base_label"] != labelToday(1) {
		t.Fatalf("by default: %v", second)
	}
	tomorrow := labelDay(1, 1)
	if third := edit(2, "print(3)\n", strings.TrimPrefix(tomorrow, "v")); third["number"] != 3.0 || third["label"] != tomorrow {
		t.Fatalf("as asked: %v", third)
	}
	for label, refusal := range map[string]struct {
		code   string
		status int
	}{
		tomorrow:        {webunit.CodeLabelTaken, http.StatusConflict},
		labelToday(5):   {webunit.CodeLabelNotHigher, http.StatusConflict},
		"第 4 版":         {webunit.CodeLabelInvalid, http.StatusBadRequest},
		"v4":            {webunit.CodeLabelInvalid, http.StatusBadRequest},
		"v4.0.0":        {webunit.CodeLabelInvalid, http.StatusBadRequest},
		"v26.2.30-rc.1": {webunit.CodeLabelInvalid, http.StatusBadRequest},
	} {
		body := fmt.Sprintf(`{"base":3,"label":%q,"files":[{"path":"app.py","content":"refused"}]}`, label)
		refused := w.refused(aliceToken, http.MethodPost, unit+"/versions", body, refusal.code, refusal.status)
		if details, _ := refused["details"].(map[string]any); refusal.code != webunit.CodeLabelInvalid && details["latest"] != tomorrow {
			t.Errorf("%s: %v", label, refused)
		}
	}
	view := w.call(aliceToken, http.MethodGet, unit, nil, http.StatusOK)
	if view["latest_version"] != 3.0 || view["latest_version_label"] != tomorrow || view["next_version_label"] != labelDay(1, 2) || view["current_version_label"] != labelToday(1) {
		t.Fatalf("view: %v", view)
	}
	stale := w.refused(aliceToken, http.MethodPost, unit+"/versions", `{"base":1,"files":[{"path":"app.py","content":"late"}]}`, webunit.CodeVersionStale, http.StatusConflict)
	if details := stale["details"].(map[string]any); details["latest"] != 3.0 || details["latest_label"] != tomorrow || details["base_label"] != labelToday(1) {
		t.Fatalf("stale: %v", stale)
	}
	copied := w.call(aliceToken, http.MethodPost, unit+"/versions/1/copy", map[string]any{"base": 3, "label": labelDay(1, 5)}, http.StatusCreated)
	if copied["number"] != 4.0 || copied["label"] != labelDay(1, 5) || copied["note"] != "以 "+labelToday(1)+" 为准" || copied["base_label"] != tomorrow {
		t.Fatalf("copy: %v", copied)
	}
	// 2 and 3 keep only their records by now (webunit/records.go): their labels stay, their files do not.
	w.refused(aliceToken, http.MethodPost, unit+"/versions/2/copy", `{"base":4,"label":"`+labelDay(1, 6)+`"}`, webunit.CodeVersionRecordOnly, http.StatusGone)
	versions := w.call(aliceToken, http.MethodGet, unit+"/versions", nil, http.StatusOK)
	labels := []string{}
	for _, row := range versions["versions"].([]any) {
		labels = append(labels, row.(map[string]any)["label"].(string))
	}
	if want := fmt.Sprint([]string{labelDay(1, 5), tomorrow, labelToday(2), labelToday(1)}); fmt.Sprint(labels) != want || versions["next_version_label"] != labelDay(1, 6) || versions["latest_version_label"] != labelDay(1, 5) || versions["current_version_label"] != labelToday(1) {
		t.Fatalf("versions: %v %v", labels, versions)
	}
	detail := w.call(aliceToken, http.MethodGet, unit+"/versions/3", nil, http.StatusOK)
	if detail["label"] != tomorrow || detail["base_label"] != labelToday(2) {
		t.Fatalf("detail: %v", detail)
	}
	if detail["keeps"] != "record" {
		t.Fatalf("detail: %v", detail)
	}
	diff := w.call(aliceToken, http.MethodGet, unit+"/versions/4/diff?base=1", nil, http.StatusOK)
	if diff["version_label"] != labelDay(1, 5) || diff["base_label"] != labelToday(1) {
		t.Fatalf("diff: %v", diff)
	}
	if files := w.call(aliceToken, http.MethodGet, unit+"/versions/4/files", nil, http.StatusOK); files["version_label"] != labelDay(1, 5) {
		t.Fatalf("files: %v", files)
	}
	if file := w.call(aliceToken, http.MethodGet, unit+"/versions/4/files?path=app.py", nil, http.StatusOK); file["version_label"] != labelDay(1, 5) {
		t.Fatalf("file: %v", file)
	}
	// A new service's first version may be called otherwise as well.
	other := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "另一个", "profile": "python-web", "agent": w.agent, "label": labelDay(2, 1)}, http.StatusCreated)
	if other["current_version_label"] != labelDay(2, 1) || other["next_version_label"] != labelDay(2, 2) {
		t.Fatalf("first: %v", other)
	}
	for _, label := range []string{"v1", "v1.0.0"} {
		w.refused(aliceToken, http.MethodPost, "/api/web-units", `{"name":"第三个","profile":"python-web","agent":"`+w.agent+`","label":"`+label+`"}`, webunit.CodeLabelInvalid, http.StatusBadRequest)
	}
}
