package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type reportBackend struct{ got ActivityReportRequest }

func (b *reportBackend) Report(_ context.Context, req ActivityReportRequest) (string, error) {
	b.got = req
	return "facts", nil
}

// The period a report covers: what is left out is filled in from today, and a
// period the host would not read in one go, or one that makes no sense, is
// refused before the backend runs.
func TestActivityReportPeriod(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 4, 0, 0, time.Local)
	for _, tc := range []struct {
		in           ActivityReportRequest
		since, until string
		err          string
	}{
		{in: ActivityReportRequest{}, since: "2026-12-03", until: "2026-12-03"},
		{in: ActivityReportRequest{Since: "2026-11-30"}, since: "2026-11-30", until: "2026-12-03"},
		{in: ActivityReportRequest{Until: "2026-12-01"}, since: "2026-12-01", until: "2026-12-01"},
		{in: ActivityReportRequest{Since: " 2026-11-24 ", Until: "2026-11-30"}, since: "2026-11-24", until: "2026-11-30"},
		{in: ActivityReportRequest{Since: "2026-11-01", Until: "2026-12-01"}, since: "2026-11-01", until: "2026-12-01"},
		{in: ActivityReportRequest{Since: "2026-10-31", Until: "2026-12-01"}, err: "at most 31"},
		{in: ActivityReportRequest{Since: "2026-12-02", Until: "2026-12-01"}, err: "until is before since"},
		{in: ActivityReportRequest{Since: "2026-12-05"}, err: "after today"},
		{in: ActivityReportRequest{Since: "12-01"}, err: "since must be a date"},
		{in: ActivityReportRequest{Agent: strings.Repeat("写", 121)}, err: "agent exceeds"},
		// Named periods, counted from a Wednesday; a week runs from Monday.
		{in: ActivityReportRequest{Period: "today"}, since: "2026-12-03", until: "2026-12-03"},
		{in: ActivityReportRequest{Period: "yesterday"}, since: "2026-12-02", until: "2026-12-02"},
		{in: ActivityReportRequest{Period: "this_week"}, since: "2026-11-30", until: "2026-12-03"},
		{in: ActivityReportRequest{Period: "last_week"}, since: "2026-11-23", until: "2026-11-29"},
		{in: ActivityReportRequest{Period: "this_month"}, since: "2026-12-01", until: "2026-12-03"},
		{in: ActivityReportRequest{Period: "last_month"}, since: "2026-11-01", until: "2026-11-30"},
		{in: ActivityReportRequest{Period: "last_7_days"}, since: "2026-11-27", until: "2026-12-03"},
		{in: ActivityReportRequest{Period: "last_30_days"}, since: "2026-11-04", until: "2026-12-03"},
		{in: ActivityReportRequest{Period: "this_week", Since: "2026-11-30"}, err: "either period or since and until"},
		{in: ActivityReportRequest{Period: "fortnight"}, err: "period must be one of"},
		// The brief became part of the report (2026-12-04): a kind an older
		// conversation's call still names is read as the report, today unless
		// a period is named.
		{in: ActivityReportRequest{Kind: "brief"}, since: "2026-12-03", until: "2026-12-03"},
		{in: ActivityReportRequest{Kind: " brief ", Period: "last_7_days"}, since: "2026-11-27", until: "2026-12-03"},
		{in: ActivityReportRequest{Kind: "anything"}, since: "2026-12-03", until: "2026-12-03"},
	} {
		got, err := normalizeActivityPeriod(tc.in, now)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%+v: err = %v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || got.Since != tc.since || got.Until != tc.until || got.Kind != "" {
			t.Errorf("%+v: got %+v (%v), want %s..%s", tc.in, got, err, tc.since, tc.until)
		}
	}
}

// The tool is declared only where the host gives it a backend (the
// account's own assistant window), reads only, and hands the backend both
// days of the period.
func TestActivityReportIsTheHostsGrant(t *testing.T) {
	has := func(r *Registry) bool {
		_, ok := r.Get(ActivityReportName)
		return ok
	}
	if has(New(Options{Cwd: t.TempDir()})) {
		t.Fatal("activity_report is declared without a backend")
	}
	backend := &reportBackend{}
	if !has(New(Options{Cwd: t.TempDir(), ActivityReport: backend})) {
		t.Fatal("activity_report is missing with a backend")
	}
	if !hostAssistantName(ActivityReportName) {
		t.Fatal("activity_report is not reserved against Skill and MCP names")
	}
	tool := &ActivityReport{Backend: backend}
	if !tool.IsReadOnly() || tool.ExecutionMode() != Parallel {
		t.Fatal("activity_report is not a parallel read")
	}
	if props := wideSchemaProps(t, tool.InputSchema()); len(props) != 4 || props["since"] == nil || props["until"] == nil || props["period"] == nil || props["agent"] == nil {
		t.Fatalf("schema properties = %v", props)
	}
	ctx := context.Background()
	res, err := tool.Execute(ctx, json.RawMessage(`{"since":"2026-11-30","until":"2026-12-01","agent":"写作"}`))
	if err != nil || res.Text != "facts" || backend.got != (ActivityReportRequest{Since: "2026-11-30", Until: "2026-12-01", Agent: "写作"}) {
		t.Fatalf("execute: %q %v %+v", res.Text, err, backend.got)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{}`)); err != nil || backend.got.Since == "" || backend.got.Since != backend.got.Until {
		t.Fatalf("no days: %v %+v", err, backend.got)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"period":"last_week"}`)); err != nil || backend.got.Period != "last_week" || backend.got.Since == "" || backend.got.Until < backend.got.Since {
		t.Fatalf("a named period: %v %+v", err, backend.got)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"kind":"brief"}`)); err != nil || backend.got.Kind != "" || backend.got.Since != backend.got.Until {
		t.Fatalf("an older call's brief is not today's report: %v %+v", err, backend.got)
	}
	if strings.Contains(tool.Description(), "brief") {
		t.Fatal("the description still offers the brief")
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"days":7}`)); err == nil {
		t.Fatal("an unknown argument was accepted")
	}
	if _, err := (&ActivityReport{}).Execute(ctx, json.RawMessage(`{}`)); err == nil {
		t.Fatal("a report without a backend ran")
	}
}
