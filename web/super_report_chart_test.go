package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// The model calls of the period by day, every day of it, as an echarts block
// the report shows as it is; none for one day or for a period without calls.
func TestReportChartsTheCallsByDay(t *testing.T) {
	by := map[string]usageSum{"2026-12-01": {Calls: 3}, "2026-12-03": {Calls: 5}, "2026-11-20": {Calls: 9}}
	raw := usageChart("2026-11-30", "2026-12-03", by)
	var opt struct {
		XAxis struct {
			Data []string `json:"data"`
		} `json:"xAxis"`
		Series []struct {
			Type string  `json:"type"`
			Data []int64 `json:"data"`
		} `json:"series"`
	}
	if err := json.Unmarshal([]byte(raw), &opt); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	if strings.Join(opt.XAxis.Data, ",") != "11-30,12-01,12-02,12-03" || len(opt.Series) != 1 || opt.Series[0].Type != "bar" {
		t.Fatalf("chart = %s", raw)
	}
	if got := opt.Series[0].Data; len(got) != 4 || got[0] != 0 || got[1] != 3 || got[2] != 0 || got[3] != 5 {
		t.Fatalf("calls = %v", got)
	}
	if usageChart("2026-12-03", "2026-12-03", by) != "" || usageChart("2026-12-04", "2026-12-06", by) != "" {
		t.Error("a chart for one day, or for days without calls")
	}

	from, to := dayBounds("2026-11-30", "2026-12-03")
	f := activityFacts{req: tools.ActivityReportRequest{Since: "2026-11-30", Until: "2026-12-03"}, all: 1, from: from, to: to, now: time.Now(),
		sites: []activitySite{{name: "报名网站", labels: []string{"v1"}}},
		usage: activityUsage{total: usageSum{Calls: 8}, byDay: by}}
	text := renderActivityReport(f)
	if !strings.Contains(text, "## Model calls by day, a chart to copy as it is\n```echarts\n{") || !strings.Contains(text, "Put the chart of model calls by day under the totals") {
		t.Errorf("the report:\n%s", text)
	}
	f.req.Until = "2026-11-30"
	if text := renderActivityReport(f); strings.Contains(text, "echarts") || strings.Contains(text, "chart of model calls") {
		t.Errorf("a one-day report has a chart:\n%s", text)
	}
}
