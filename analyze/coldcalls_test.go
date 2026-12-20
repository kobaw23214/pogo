package analyze

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// prefix is the fingerprints of one request, in the order a call record
// carries them.
type prefix struct{ tools, system, history, head string }

func userLine(at int64) string {
	return fmt.Sprintf(`"type":"message","time":%d,"message":{"role":"user","content":[{"type":"text","text":"go"}]}`, at)
}

// replyLine is an assistant message recorded at `at` whose call read input
// tokens, cached of them from cache. A zero prefix leaves the fingerprints out,
// as a transcript written before they were recorded does.
func replyLine(at int64, model string, input, cached int64, p prefix) string {
	fp := ""
	if p.tools != "" {
		fp = fmt.Sprintf(`,"tools_fp":%q,"system_fp":%q,"history_fp":%q`, p.tools, p.system, p.history)
		if p.head != "" {
			fp += fmt.Sprintf(`,"head_fp":%q`, p.head)
		}
	}
	return fmt.Sprintf(`"type":"message","time":%d,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"call":{"model":%q,"total_ms":1500,"usage":{"input":%d,"output":20,"cache_read":%d}%s}}`,
		at, model, input, cached, fp)
}

const (
	sec    = int64(1000)
	minute = 60 * sec
)

// causesOf returns the cause of every cold call of one transcript, in order.
func causesOf(report *LatencyReport, session string) []string {
	var out []string
	for _, c := range report.Cold {
		if c.Session == session {
			out = append(out, c.Cause)
		}
	}
	return out
}

func wantCauses(t *testing.T, report *LatencyReport, session string, want ...string) {
	t.Helper()
	got := causesOf(report, session)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: cold-call causes = %v, want %v", session, got, want)
	}
}

// One conversation, every request a minute after the last, each cold for a
// different reason: the report has to name the layer that moved.
func TestColdCallsAreFiledUnderTheLayerThatChanged(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "s.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(1*minute),
		// Nothing could be cached yet.
		replyLine(1*minute+3*sec, "m", 20000, 0, prefix{"t1", "s1", "h1", ""}),
		userLine(2*minute),
		// Served from cache: not a cold call at all.
		replyLine(2*minute+3*sec, "m", 21000, 20000, prefix{"t1", "s1", "h2", "h1"}),
		userLine(3*minute),
		// One tool description was edited.
		replyLine(3*minute+3*sec, "m", 22000, 0, prefix{"t2", "s1", "h3", "h2"}),
		userLine(4*minute),
		// The system prompt was edited.
		replyLine(4*minute+3*sec, "m", 23000, 13000-2000, prefix{"t2", "s2", "h4", "h3"}),
		userLine(5*minute),
		// Old tool results were cleared: the head is no longer what was sent.
		replyLine(5*minute+3*sec, "m", 24000, 9000, prefix{"t2", "s2", "h5", "h4-cleared"}),
		`"type":"compaction","time":`+fmt.Sprint(5*minute+30*sec),
		userLine(6*minute),
		// Compacted in between; the summarised history has no earlier call in it.
		replyLine(6*minute+3*sec, "m", 12000, 5000, prefix{"t2", "s2", "h6", ""}),
		userLine(7*minute),
		// Nothing moved and it was recent: the provider's doing.
		replyLine(7*minute+3*sec, "m", 13000, 0, prefix{"t2", "s2", "h7", "h6"}),
	)

	report, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantCauses(t, report, "s.jsonl",
		CauseFirstCall, CauseTools, CauseSystem, CauseRewritten, CauseCompacted, CauseUnknown)

	m := modelNamed(t, report, "m")
	if m.ColdCalls != 6 {
		t.Fatalf("cold calls = %d, want 6", m.ColdCalls)
	}
	want := ColdCauses{FirstCall: 1, Tools: 1, System: 1, Rewritten: 1, Compacted: 1, Unknown: 1}
	if m.ColdCauses != want {
		t.Errorf("causes = %+v, want %+v", m.ColdCauses, want)
	}
	// Seven calls, six consecutive pairs; the tools moved once, the system
	// prompt once, the history twice (cleared, then compacted).
	if p := m.Prefix; p.Pairs != 6 || p.Tools != 1 || p.System != 1 || p.History != 2 || p.ToolSets != 2 || p.SystemPrompts != 2 {
		t.Errorf("prefix changes = %+v, want 6 pairs with tools 1, system 1, history 2, and two of each fingerprint", p)
	}
	if report.CacheLifetimeMS != DefaultCacheLifetime.Milliseconds() {
		t.Errorf("cache lifetime = %d ms, want the default", report.CacheLifetimeMS)
	}

	text := FormatLatencyText(report)
	for _, wantText := range []string{
		"Cold calls by cause:",
		"tool declarations changed 1",
		"system prompt changed 1",
		"history compacted 1",
		"history rewritten (cleared results, retired images) 1",
		"2 tool sets and 2 system prompts seen",
		"the tool declarations changed 1 times, the system prompt 1, the history 2 (of 6)",
		"Cold calls caused by a layer change (4)",
		"s.jsonl  m — tool declarations changed; prompt 22.0k tokens, 0 from cache",
		"cache lifetime of 5m0s",
	} {
		if !strings.Contains(text, wantText) {
			t.Errorf("text report lacks %q:\n%s", wantText, text)
		}
	}
}

// A pause longer than the cache lifetime makes a call cold whatever else
// happened, so it is filed as idle even when a layer moved too — and the layer
// is still listed.
func TestColdCallAfterALongPauseIsIdle(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "s.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(1*minute),
		replyLine(1*minute+3*sec, "m", 20000, 18000, prefix{"t1", "s1", "h1", ""}),
		userLine(8*minute),
		replyLine(8*minute+3*sec, "m", 21000, 0, prefix{"t2", "s1", "h2", "h1"}),
		userLine(9*minute),
		// A different model has a cache of its own.
		replyLine(9*minute+3*sec, "other", 22000, 0, prefix{"t2", "s1", "h3", "h2"}),
	)

	report, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Cold) != 2 {
		t.Fatalf("cold calls = %+v, want two", report.Cold)
	}
	idle := report.Cold[0]
	if idle.Cause != CauseIdle || idle.IdleMS != 7*minute || strings.Join(idle.Changed, ",") != "tools" {
		t.Errorf("after seven minutes: %+v, want idle for 7 minutes with the tools listed as changed", idle)
	}
	if other := report.Cold[1]; other.Cause != CauseModelChanged || other.Model != "other" || strings.Join(other.Changed, ",") != "model" {
		t.Errorf("after a model switch: %+v, want model_changed", other)
	}

	// With an hour's lifetime the same pause is no excuse, and the tools are.
	long, err := AnalyzeLatencyWith(dir, 0, LatencyOptions{CacheLifetime: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if long.Cold[0].Cause != CauseTools {
		t.Errorf("with an hour's lifetime: cause = %s, want %s", long.Cold[0].Cause, CauseTools)
	}
}

// A conversation's first call can only hit what another conversation left
// behind. With the same model, tools and system prompt sent a minute earlier
// elsewhere, a cold first call is unexplained; without, it is just a first call.
func TestFirstCallsLookAcrossConversations(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "a.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(1*minute),
		replyLine(1*minute+3*sec, "m", 20000, 0, prefix{"t1", "s1", "ha", ""}),
	)
	// Same fixed prefix, one minute later: should have been warm.
	writeChainedSession(t, filepath.Join(dir, "b.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(2*minute),
		replyLine(2*minute+3*sec, "m", 20000, 0, prefix{"t1", "s1", "hb", ""}),
	)
	// Another system prompt: nothing to hit.
	writeChainedSession(t, filepath.Join(dir, "c.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(3*minute),
		replyLine(3*minute+3*sec, "m", 20000, 0, prefix{"t1", "s9", "hc", ""}),
	)
	// The same prefix as a.jsonl, but an hour on.
	writeChainedSession(t, filepath.Join(dir, "d.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(70*minute),
		replyLine(70*minute+3*sec, "m", 20000, 0, prefix{"t1", "s1", "hd", ""}),
	)
	// No fingerprints at all: a first call is still a first call.
	writeChainedSession(t, filepath.Join(dir, "old.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(4*minute),
		replyLine(4*minute+3*sec, "m", 20000, 0, prefix{}),
		userLine(5*minute),
		replyLine(5*minute+3*sec, "m", 21000, 0, prefix{}),
	)

	report, err := AnalyzeLatency(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantCauses(t, report, "a.jsonl", CauseFirstCall)
	wantCauses(t, report, "b.jsonl", CauseUnknown)
	wantCauses(t, report, "c.jsonl", CauseFirstCall)
	wantCauses(t, report, "d.jsonl", CauseFirstCall)
	wantCauses(t, report, "old.jsonl", CauseFirstCall, CauseNotRecorded)

	m := modelNamed(t, report, "m")
	sum := m.ColdCauses.FirstCall + m.ColdCauses.ModelChanged + m.ColdCauses.Idle + m.ColdCauses.Tools +
		m.ColdCauses.System + m.ColdCauses.Compacted + m.ColdCauses.Rewritten + m.ColdCauses.NotRecorded + m.ColdCauses.Unknown
	if sum != m.ColdCalls || m.ColdCalls != 6 {
		t.Errorf("causes add up to %d, cold calls = %d, want both 6", sum, m.ColdCalls)
	}
	// Four fingerprinted calls: one tool set, two system prompts.
	if m.Prefix.ToolSets != 1 || m.Prefix.SystemPrompts != 2 || m.Prefix.Pairs != 0 {
		t.Errorf("prefix = %+v, want 1 tool set, 2 system prompts, no pairs", m.Prefix)
	}
}

// A request from before the report's window still warmed the cache for one
// inside it, and a tool that runs for ten minutes is ten idle minutes.
func TestColdCallTimingUsesTheRequestNotTheRecord(t *testing.T) {
	dir := t.TempDir()
	writeChainedSession(t, filepath.Join(dir, "early.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(10*minute),
		replyLine(10*minute+3*sec, "m", 20000, 19000, prefix{"t1", "s1", "h0", ""}),
	)
	writeChainedSession(t, filepath.Join(dir, "late.jsonl"),
		`"type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}`,
		userLine(11*minute),
		// Cold although early.jsonl sent the same prefix a minute before.
		`"type":"message","time":`+fmt.Sprint(21*minute)+`,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"bash","input":{}}],"call":{"model":"m","total_ms":2000,"usage":{"input":20000,"output":20},"tools_fp":"t1","system_fp":"s1","history_fp":"h1"}}`,
		// The command ran for ten minutes; its result is recorded with the call.
		`"type":"message","time":`+fmt.Sprint(21*minute)+`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","duration_ms":598000}]}`,
		replyLine(21*minute+3*sec, "m", 21000, 0, prefix{"t1", "s1", "h2", "h1"}),
	)

	report, err := AnalyzeLatency(dir, 11*minute)
	if err != nil {
		t.Fatal(err)
	}
	wantCauses(t, report, "early.jsonl")
	wantCauses(t, report, "late.jsonl", CauseUnknown, CauseIdle)
	if got := report.Cold[1].IdleMS; got != 10*minute {
		t.Errorf("idle = %d ms, want the ten minutes between the two requests", got)
	}
}
