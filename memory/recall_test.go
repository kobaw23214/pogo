package memory

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRecallLinksOnlyRerankDirectCandidates(t *testing.T) {
	scores := []float64{8, 7, 5, 4}
	links := [][]int{{1, 3}, {0}, nil, {0}}
	if got := rerankLinks(scores, links, 3); !slices.Contains(got, 2) || slices.Contains(got, 3) {
		t.Fatal(got)
	}
	notes := []Note{
		{Path: "start.md", Content: "[[target]] [[target]] [[../hidden]] [[external]] [[again]]"},
		{Path: "target.md"}, {Path: "target.md"},
		{Path: "external.md", ExternalInput: true}, {Path: "again.md", Content: "[[start.md]]"},
	}
	graph := noteLinks(notes, []string{"a", "a", "b", "a", "a"})
	if !slices.Equal(graph[0], []int{1, 4}) || len(graph[2])+len(graph[3]) != 0 {
		t.Fatal(graph)
	}
	if !slices.Equal(expandLinks([]float64{0, 4, 0, 0, 0}, graph), []float64{1, 4, 0, 0, 0}) {
		t.Fatal("propagated more than one hop")
	}
}

func TestRecallUnicodeEvidenceAndNoMatch(t *testing.T) {
	notes := []Note{{Path: "memo.md", Content: strings.Repeat("无关的前文", 120) + "鲸的记录在这里，处理 ERROR_0932 应使用离线包。" + strings.Repeat("背景", 200)}}
	for _, q := range []string{"鲸", "离线包", "error-0932", "离线 ERROR"} {
		hits := SearchNotes(notes, []string{"fixture"}, q, 5)
		if len(hits) != 1 || !strings.Contains(hits[0].Snippet, "鲸") || utf8.RuneCountInString(hits[0].Snippet) > 182 || !utf8.ValidString(hits[0].Snippet) {
			t.Fatalf("%q: %+v", q, hits)
		}
	}
	for _, q := range []string{"", "missing-keyword", "\t", "***"} {
		if len(SearchNotes(notes, []string{"fixture"}, q, 5)) > 0 {
			t.Fatal(q)
		}
	}
	if SearchNotes(notes, nil, "鲸", 1) != nil {
		t.Fatal("missing scope")
	}
}

func TestRecallOlderNotesRemainSearchable(t *testing.T) {
	_, notes := compareFixture(t)
	if len(notes) <= maxListFiles {
		t.Fatal("expected notes outside the prompt budget")
	}
	n := len(notes) - 1
	notes[n].Content += " archivedKeyword"
	hits := SearchNotes(notes, make([]string, len(notes)), "archivedKeyword", 1)
	if len(hits) != 1 || hits[0].Index != n {
		t.Fatal(hits)
	}
}
