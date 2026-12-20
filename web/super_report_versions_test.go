package web

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// An Agent may store hundreds of versions of a Web service in a month, most
// of them kept only as their record (webunit/records.go). Each service's line
// says how many, so the report copies the number rather than counts the
// labels, lists the newest eight, oldest first as the line always reads, and
// says how many came before them; the totals and the failures still count
// every one. Eight or fewer are all listed, with no note.
func TestActivityReportListsTheNewestVersionsOfAWebService(t *testing.T) {
	const listed = 8 // activityReportVersions
	versions := func(site string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s-v%d", site, i+1)
		}
		return out
	}
	busy, nine, eight, two, one := versions("busy", 300), versions("nine", listed+1), versions("eight", listed), versions("two", 2), versions("one", 1)
	from, to := reportToday()
	since, until := reportDays()
	f := activityFacts{req: tools.ActivityReportRequest{Since: since, Until: until}, all: 1, from: from, to: to, now: time.Now(),
		sites: []activitySite{
			{name: "报名网站", agent: "写作", labels: busy, failed: 7, current: busy[len(busy)-2], state: "running"},
			{name: "九个", agent: "写作", labels: nine, failed: 2},
			{name: "八个", labels: eight, failed: 1},
			{name: "两个", labels: two},
			{name: "一个", labels: one},
		}}
	text := renderActivityReport(f)

	if want := "- Web services: 320 new versions in 5 services; 10 of them failed to go into use."; !strings.Contains(text, want) {
		t.Errorf("the totals lack %q:\n%s", want, text)
	}
	line := func(name string) string {
		t.Helper()
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "- "+strconv.Quote(name)+" ·") {
				return l
			}
		}
		t.Fatalf("no line for %s:\n%s", name, text)
		return ""
	}
	// listedOn is the number of new versions a service's line gives, the
	// labels it lists, and what follows them before the next part of the line.
	said := regexp.MustCompile(` · (\d+) new versions?: `)
	listedOn := func(l string) (n int, labels []string, note string) {
		at := said.FindStringSubmatchIndex(l)
		if at == nil {
			return 0, nil, ""
		}
		n, _ = strconv.Atoi(l[at[2]:at[3]])
		list, _, _ := strings.Cut(l[at[1]:], " · ")
		list, note, _ = strings.Cut(list, " and ")
		if note != "" {
			note = " and " + note
		}
		return n, strings.Split(list, ", "), note
	}
	// brief is a list of labels short enough to read in a failure.
	brief := func(labels []string) string {
		if len(labels) <= 4 {
			return fmt.Sprint(labels)
		}
		return fmt.Sprintf("%d: %s, %s … %s, %s", len(labels), labels[0], labels[1], labels[len(labels)-2], labels[len(labels)-1])
	}
	for _, c := range []struct {
		name   string
		all    []string
		note   string
		failed string
	}{
		{"报名网站", busy, " and 292 earlier", " · 7 of them failed to go into use · in use now busy-v299 · running"},
		{"九个", nine, " and 1 earlier", " · 2 of them failed to go into use"},
		{"八个", eight, "", " · 1 of them failed to go into use"},
		{"两个", two, "", ""},
		{"一个", one, "", ""},
	} {
		l := line(c.name)
		n, got, note := listedOn(l)
		if n != len(c.all) {
			t.Errorf("%s says %d new versions, want %d: %s", c.name, n, len(c.all), l)
		}
		if want := c.all[max(len(c.all)-listed, 0):]; !slices.Equal(got, want) || note != c.note {
			t.Errorf("%s lists %s with %q; want the newest %s with %q", c.name, brief(got), note, brief(want), c.note)
		}
		if c.failed != "" && !strings.Contains(l, c.failed) {
			t.Errorf("%s lacks %q", c.name, c.failed)
		}
		if c.failed == "" && strings.Contains(l, "failed") {
			t.Errorf("%s says something failed", c.name)
		}
	}
	if l := line("一个"); !strings.Contains(l, " · 1 new version: one-v1") || strings.Contains(l, "new versions") {
		t.Errorf("one new version is not said in the singular: %s", l)
	}
	if l := line("报名网站"); len(l) > 400 {
		t.Errorf("the line of a service with 300 new versions is %d bytes", len(l))
	}
	if n := len(regexp.MustCompile(`\band \d+ earlier\b`).FindAllString(text, -1)); n != 2 {
		t.Errorf("%d notes of versions left out, want 2", n)
	}
}
