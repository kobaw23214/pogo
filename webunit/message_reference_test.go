package webunit

import "testing"

func TestServiceNameMention(t *testing.T) {
	for _, tc := range []struct {
		text, name string
		want       bool
	}{
		{"请改报表导出的配置", "报表导出", true},
		{"请改报表的配置", "报表导出", false},
		{"open the reporting app", "report", false},
		{"rereport", "report", false},
		{"report-api report_api", "report", false},
		{"请改report的配置", "report", true},
		{"reporting failed; check report.", "report", true},
		{"Look up “report API”.", "report API", true},
		{"Look up report api.", "report API", false},
		{"caféine", "café", false},
		{"open cafe\u0301", "cafe", false},
		{"xa a a", "a a", true},
		{"", "report", false},
		{"anything", "", false},
	} {
		if got := mentionsServiceName(tc.text, tc.name); got != tc.want {
			t.Errorf("mentionsServiceName(%q, %q) = %v, want %v", tc.text, tc.name, got, tc.want)
		}
	}
}
