package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
)

// tailUnitRunner reads a service's log from its end (webservice.FeatureLogTail),
// and says what it was asked.
type tailUnitRunner struct {
	*webUnitRunner
	seen sync.Mutex
	read webservice.LogRead
}

func newTailUnitRunner() *tailUnitRunner {
	return &tailUnitRunner{webUnitRunner: &webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}}
}

func (r *tailUnitRunner) Capabilities(ctx context.Context) (webservice.Capabilities, error) {
	caps, err := r.webUnitRunner.Capabilities(ctx)
	caps.Features = append(caps.Features, webservice.FeatureLogRuns, webservice.FeatureLogTail)
	return caps, err
}

func (r *tailUnitRunner) RunLogs(_ context.Context, rec webservice.Record, which, _ string, _ int) (webservice.LogPage, error) {
	return webservice.LogPage{Generation: rec.Generation, Text: which + " from the beginning", Run: which}, nil
}

func (r *tailUnitRunner) ReadLogs(_ context.Context, rec webservice.Record, read webservice.LogRead) (webservice.LogPage, error) {
	r.seen.Lock()
	r.read = read
	r.seen.Unlock()
	return webservice.LogPage{Generation: rec.Generation, Text: read.Run + " end", Run: read.Run, Tail: true, FromCursor: "from", BeforeCursor: "from"}, nil
}

func (r *tailUnitRunner) asked() webservice.LogRead {
	r.seen.Lock()
	defer r.seen.Unlock()
	return r.read
}

// A standing service's log is read from its end where the platform can, and
// as it always was where it cannot.
func TestAStandingServicesLogIsReadFromItsEnd(t *testing.T) {
	runner := newTailUnitRunner()
	w := newWebUnitHarnessOn(t, runner)
	made := w.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "tail", "profile": "python-web", "version": "3.11", "agent": w.agent}, http.StatusCreated)
	id := made["id"].(string)
	unit := "/api/web-units/" + id
	w.call(aliceToken, http.MethodPost, unit+"/start", map[string]any{}, http.StatusOK)
	w.ready(aliceToken, id)
	page := w.call(aliceToken, http.MethodGet, unit+"/logs?tail=200&limit_bytes=65536", nil, http.StatusOK)
	if page["text"] != "current end" || page["tail"] != true || page["before_cursor"] != "from" || runner.asked() != (webservice.LogRead{Run: webservice.LogRunCurrent, Lines: 200, Limit: 65536}) {
		t.Fatalf("%v asked %+v", page, runner.asked())
	}
	page = w.call(aliceToken, http.MethodGet, unit+"/logs?start=previous&tail=200&before=from", nil, http.StatusOK)
	if page["text"] != "previous end" || runner.asked() != (webservice.LogRead{Run: webservice.LogRunPrevious, Lines: 200, Before: "from", Limit: 16384}) {
		t.Fatalf("%v asked %+v", page, runner.asked())
	}
	page = w.call(aliceToken, http.MethodGet, unit+"/logs?tail=20&cursor=next", nil, http.StatusOK)
	if page["text"] != "current end" || runner.asked() != (webservice.LogRead{Run: webservice.LogRunCurrent, Lines: 20, Cursor: "next", Limit: 16384}) {
		t.Fatalf("%v asked %+v", page, runner.asked())
	}
	if page := w.call(aliceToken, http.MethodGet, unit+"/logs", nil, http.StatusOK); page["text"] != "owned-service-output" || page["tail"] != nil {
		t.Fatalf("read as it always was: %v", page)
	}
	w.refused(aliceToken, http.MethodGet, unit+"/logs?tail=x", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/logs?tail=-1", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/logs?tail=2001", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/logs?before=from", "", "INVALID_ARGUMENT", http.StatusBadRequest)
	w.refused(aliceToken, http.MethodGet, unit+"/logs?tail=5&before=from&cursor=next", "", "INVALID_ARGUMENT", http.StatusBadRequest)

	// A runner that reads a log only from its beginning.
	plain := newWebUnitHarness(t)
	made = plain.call(aliceToken, http.MethodPost, "/api/web-units", map[string]any{"name": "plain", "profile": "python-web", "version": "3.11", "agent": plain.agent}, http.StatusCreated)
	unit = "/api/web-units/" + made["id"].(string)
	plain.call(aliceToken, http.MethodPost, unit+"/start", map[string]any{}, http.StatusOK)
	plain.ready(aliceToken, made["id"].(string))
	if page := plain.call(aliceToken, http.MethodGet, unit+"/logs?tail=200", nil, http.StatusOK); page["text"] != "owned-service-output" || page["tail"] != nil {
		t.Fatalf("%v", page)
	}
	plain.refused(aliceToken, http.MethodGet, unit+"/logs?tail=200&before=from", "", "INVALID_LOG_CURSOR", http.StatusConflict)
}

// A conversation's website too; and neither a request body nor the tool can
// ask for lines from the end.
func TestAWebsitesLogIsReadFromItsEnd(t *testing.T) {
	runner := newTailUnitRunner()
	managed, err := webservice.NewManager(webservice.Options{Root: filepath.Join(t.TempDir(), "private-services"), Installation: "tail-test", Runner: runner, Gateway: webUnitGateway{}, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managed.Close() })
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("service management contacted model")
		return llm.Response{}, nil
	}, func(c *Config) { c.WebServices = managed })
	sid := h.createAs(aliceToken)
	sess := h.session(sid)
	if err := os.MkdirAll(filepath.Join(sess.cwd, "site"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.cwd, "site", "app.py"), []byte("print('fixture')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) (int, map[string]any) {
		response := h.doAs(aliceToken, method, "/api/sessions/"+sid+"/web-services"+path, body)
		data, _ := io.ReadAll(response.Body)
		response.Body.Close()
		var out map[string]any
		_ = json.Unmarshal(data, &out)
		return response.StatusCode, out
	}
	if status, _ := do(http.MethodPost, "", `{"operation_id":"tail-start","name":"api","project_root":"site","profile":"python-web","start_argv":["python","app.py"],"tail":5}`); status != http.StatusBadRequest {
		t.Fatalf("a body that asks for lines: %d", status)
	}
	status, receipt := do(http.MethodPost, "", `{"operation_id":"tail-start","name":"api","project_root":"site","profile":"python-web","start_argv":["python","app.py"]}`)
	id, _ := receipt["service_id"].(string)
	if status != http.StatusOK || id == "" {
		t.Fatalf("start: %d %v", status, receipt)
	}
	status, page := do(http.MethodGet, "/"+id+"/logs?tail=200&limit_bytes=65536", "")
	if status != http.StatusOK || page["text"] != "current end" || page["tail"] != true || runner.asked() != (webservice.LogRead{Run: webservice.LogRunCurrent, Lines: 200, Limit: 65536}) {
		t.Fatalf("%d %v asked %+v", status, page, runner.asked())
	}
	status, page = do(http.MethodGet, "/"+id+"/logs?previous=true&tail=200&before=from", "")
	if status != http.StatusOK || page["text"] != "previous end" || runner.asked() != (webservice.LogRead{Run: webservice.LogRunPrevious, Lines: 200, Before: "from", Limit: 16384}) {
		t.Fatalf("%d %v asked %+v", status, page, runner.asked())
	}
	for _, query := range []string{"tail=x", "tail=2001", "before=from"} {
		if status, page := do(http.MethodGet, "/"+id+"/logs?"+query, ""); status != http.StatusBadRequest {
			t.Errorf("%s: %d %v", query, status, page)
		}
	}
	for _, extra := range []string{`"tail":200`, `"before":"from"`, `"tail_lines":200`} {
		asked := `{"action":"logs","service_id":"` + id + `",` + extra + `}`
		if err := (&tools.WebService{}).ValidateArgs(json.RawMessage(asked)); err == nil {
			t.Errorf("the tool took %s", asked)
		}
	}
}
