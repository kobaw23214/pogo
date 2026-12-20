package analyze

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// writeChainedSession writes records as one JSONL transcript, chaining each record to
// the one before it.
func writeChainedSession(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, line := range lines {
		parent := ""
		if i > 0 {
			parent = `"parentId":"r` + string(rune('a'+i-1)) + `",`
		}
		b.WriteString(`{"id":"r` + string(rune('a'+i)) + `",` + parent + line + "}\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func modelNamed(t *testing.T, report *LatencyReport, name string) ModelLatency {
	t.Helper()
	for _, m := range report.Models {
		if m.Model == name {
			return m
		}
	}
	t.Fatalf("no model %q in %+v", name, report.Models)
	return ModelLatency{}
}

// A transcript written before calls were recorded still answers the question:
// the assistant record lands with its tool results, after the tools ran, so the
// model's share of a step is the step minus the recorded tool time.
func TestLatencyEstimatesTheCallFromStepsAndToolTime(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "old.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"old-model"}`,
		`"type":"message","time":1000,"message":{"role":"user","content":[{"type":"text","text":"go"}]}`,
		`"type":"message","time":6000,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"bash","input":{}}]}`,
		`"type":"message","time":6000,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","duration_ms":2000}]}`,
		`"type":"message","time":10000,"message":{"role":"assistant","content":[{"type":"text","text":"done"}]}`,
	)

	report, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if report.Sessions != 1 || report.Runs != 1 || report.CallsPerRun.P50 != 2 {
		t.Fatalf("sessions/runs/calls per run = %d/%d/%d, want 1/1/2", report.Sessions, report.Runs, report.CallsPerRun.P50)
	}
	m := modelNamed(t, report, "old-model")
	if m.Calls != 2 || m.Recorded != 0 || m.Estimated != 2 {
		t.Fatalf("calls/recorded/estimated = %d/%d/%d, want 2/0/2", m.Calls, m.Recorded, m.Estimated)
	}
	// Steps 5000 and 4000; the first spent 2000 in its tool.
	if m.StepMS.P50 != 4000 || m.StepMS.Max != 5000 {
		t.Errorf("step = %+v, want p50 4000 max 5000", m.StepMS)
	}
	if m.CallMS.P50 != 3000 || m.CallMS.Max != 4000 {
		t.Errorf("call = %+v, want p50 3000 max 4000", m.CallMS)
	}
	if m.FirstCallMS.N != 1 || m.FirstCallMS.P50 != 3000 {
		t.Errorf("first call = %+v, want one sample of 3000", m.FirstCallMS)
	}
	if m.ToolMS.N != 1 || m.ToolMS.P50 != 2000 {
		t.Errorf("tool = %+v, want one sample of 2000", m.ToolMS)
	}
	if m.TTFTMS.N != 0 {
		t.Errorf("first token samples = %d on a transcript that recorded none", m.TTFTMS.N)
	}
	if text := FormatLatencyText(report); !strings.Contains(text, "not recorded in these transcripts yet") {
		t.Errorf("text report does not say first token is unrecorded:\n%s", text)
	}
}

// With the call recorded on the message, the report is exact: the call's own
// total, its first token, and how much of the prompt came from cache.
func TestLatencyUsesTheRecordedCall(t *testing.T) {
	dir := t.TempDir()
	// A conversation of an assistant lives in a subdirectory; a checkpoint
	// repository beside the transcripts is never read.
	writeChainedSession(t, filepath.Join(dir, "assistant", "abc", "new.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"alias"}`,
		`"type":"message","time":1000,"message":{"role":"user","content":[{"type":"text","text":"go"}]}`,
		`"type":"message","time":9000,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"bash","input":{}}],"call":{"model":"real-model","ttfb_ms":90,"ttft_ms":4800,"total_ms":5200,"usage":{"input":12000,"output":40,"cache_read":11000}}}`,
		`"type":"message","time":9000,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","duration_ms":2500}]}`,
		`"type":"message","time":12000,"message":{"role":"assistant","content":[{"type":"text","text":"done"}],"call":{"model":"real-model","ttft_ms":1500,"first_text_ms":1900,"total_ms":2900,"usage":{"input":20000,"output":90,"cache_read":2000}}}`,
	)
	writeChainedSession(t, filepath.Join(dir, "checkpoints", "x", "ignored.jsonl"),
		`"type":"message","time":1000,"message":{"role":"user","content":[{"type":"text","text":"go"}]}`,
		`"type":"message","time":2000,"message":{"role":"assistant","content":[{"type":"text","text":"no"}]}`,
	)

	report, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if report.Sessions != 1 || len(report.Models) != 1 {
		t.Fatalf("sessions = %d, models = %+v, want the one transcript under its recorded model", report.Sessions, report.Models)
	}
	m := modelNamed(t, report, "real-model")
	if m.Recorded != 2 || m.Estimated != 0 {
		t.Fatalf("recorded/estimated = %d/%d, want 2/0", m.Recorded, m.Estimated)
	}
	if m.CallMS.P50 != 2900 || m.CallMS.Max != 5200 {
		t.Errorf("call = %+v, want the recorded totals 2900 and 5200", m.CallMS)
	}
	if m.TTFTMS.N != 2 || m.TTFTMS.Max != 4800 {
		t.Errorf("first token = %+v, want two samples up to 4800", m.TTFTMS)
	}
	if m.FirstTextMS.N != 1 || m.FirstTextMS.P50 != 1900 {
		t.Errorf("first text = %+v, want the one call that produced text", m.FirstTextMS)
	}
	if want := 13000.0 / 32000.0; m.CacheShare < want-0.001 || m.CacheShare > want+0.001 {
		t.Errorf("cache share = %.3f, want %.3f", m.CacheShare, want)
	}
	if m.ColdCalls != 1 {
		t.Errorf("cold calls = %d, want the one call served mostly from fresh tokens", m.ColdCalls)
	}
	text := FormatLatencyText(report)
	for _, want := range []string{"real-model — 2 calls", "First token (any content)", "served from cache: 41%"} {
		if !strings.Contains(text, want) {
			t.Errorf("text report lacks %q:\n%s", want, text)
		}
	}
}

// The window keeps calls recorded at or after the cutoff, and a pause of hours
// between two records is not counted as a step.
func TestLatencyWindowAndIdleGaps(t *testing.T) {
	dir := t.TempDir()
	hour := int64(60 * 60 * 1000)
	writeChainedSession(t, filepath.Join(dir, "s.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		`"type":"message","time":1000,"message":{"role":"user","content":[{"type":"text","text":"early"}]}`,
		`"type":"message","time":3000,"message":{"role":"assistant","content":[{"type":"text","text":"a"}]}`,
		`"type":"message","time":`+strconv.FormatInt(10*hour, 10)+`,"message":{"role":"user","content":[{"type":"text","text":"late"}]}`,
		`"type":"message","time":`+strconv.FormatInt(10*hour+4000, 10)+`,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"read","input":{}}]}`,
		`"type":"message","time":`+strconv.FormatInt(10*hour+4000, 10)+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1"}]}`,
		// The run was resumed two hours later: not a two-hour model call.
		`"type":"message","time":`+strconv.FormatInt(12*hour, 10)+`,"message":{"role":"assistant","content":[{"type":"text","text":"b"}]}`,
	)

	all, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelNamed(t, all, "m"); m.Calls != 2 || m.StepMS.Max != 4000 {
		t.Errorf("all time: calls = %d, longest step = %d, want 2 calls and no multi-hour step", m.Calls, m.StepMS.Max)
	}
	recent, err := AnalyzeLatency(dir, 5*hour)
	if err != nil {
		t.Fatal(err)
	}
	if m := modelNamed(t, recent, "m"); m.Calls != 1 || recent.Runs != 1 {
		t.Errorf("since the cutoff: calls = %d, runs = %d, want 1 and 1", m.Calls, recent.Runs)
	}
}
