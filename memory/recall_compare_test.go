package memory

// Run with POGO_RECALL_SPLIT=dev (or test) go test ./memory -run '^TestRecallComparison$' -count=1 -v.
// The corpus is synthetic. The experiment never opens a live notes directory,
// calls a model, or attaches to a Pogo database.
import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type recallExample struct{ ID, Topic, About, Body, Supersedes string }
type recallFixture struct {
	Notes []recallExample
	Cases []struct {
		Q, Kind, Split string
		Want           []string
	}
}

type recallRun func(string) []int

func compareFixture(t testing.TB) (recallFixture, []Note) {
	t.Helper()
	name := "testdata/recall.json"
	if os.Getenv("POGO_RECALL_SPLIT") == "confirm" {
		name = "testdata/recall_confirm.json"
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var f recallFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	var notes []Note
	seen := map[string]bool{}
	for i, r := range f.Notes {
		if !ValidNoteName(r.ID+".md") || seen[r.ID] || r.Body == "" {
			t.Fatalf("bad note %s", r.ID)
		}
		seen[r.ID] = true
		notes = append(notes, Note{Path: r.ID + ".md", Description: r.About, Content: r.Body, Modified: time.Unix(int64(i+1), 0)})
	}
	for _, q := range f.Cases {
		for _, id := range q.Want {
			if !seen[id] {
				t.Fatalf("bad reference %s", id)
			}
		}
	}
	slices.Reverse(notes)
	slices.Reverse(f.Notes)
	return f, notes
}

// An optimistic upper bound for the directory: count every listed note as
// discoverable, even though its body has not been read by the model.
func visibleRecallNotes(notes []Note) []int {
	d := dir{path: "/fixture/.pogo/memory", scope: ScopeAgent}
	desc := map[string]string{}
	for _, n := range notes {
		d.files = append(d.files, file{rel: n.Path, mtime: n.Modified, size: int64(len(n.Content))})
		desc[n.Path] = n.Description
	}
	store := (&Store{dirs: []dir{d}}).WithDescriptions(func(_, p string) string { return desc[p] })
	text := store.promptSectionAt(time.Unix(86400, 0))
	var listed []int
	for i, n := range notes {
		if strings.Contains(text, `<note path="`+n.Path+`"`) {
			listed = append(listed, i)
		}
	}
	return listed
}

func sqliteRecall(t *testing.T, notes []Note) recallRun {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE VIRTUAL TABLE docs USING fts5(name, summary, body)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	words := func(s string) string { return strings.Join(recallTerms(s), " ") }
	stmt, err := tx.Prepare("INSERT INTO docs(rowid, name, summary, body) VALUES(?,?,?,?)")
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range notes {
		if _, err := stmt.Exec(i+1, words(strings.TrimSuffix(n.Path, ".md")), words(n.Description), words(n.Content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return func(q string) []int {
		ts := queryTerms(q)
		if len(ts) == 0 {
			return nil
		}
		for i, s := range ts {
			ts[i] = `"` + s + `"`
		}
		rows, err := db.Query("SELECT rowid FROM docs WHERE docs MATCH ? ORDER BY bm25(docs,3,2,1),rowid LIMIT 5", strings.Join(ts, " OR "))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var res []int
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			res = append(res, id-1)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return res
	}
}

// Topic routing baseline: each parent indexes the combined summaries of
// its children. Retain two branches per level, then rank individual leaves.
func treeRecall(corpus []recallExample, base *recallIndex) recallRun {
	type branch struct {
		keys  []string
		index *recallIndex
	}
	leaves := map[string]map[string]string{}
	for _, r := range corpus {
		parent, _, _ := strings.Cut(r.Topic, "/")
		if leaves[parent] == nil {
			leaves[parent] = map[string]string{}
		}
		leaves[parent][r.Topic] += " " + r.About
	}
	build := func(desc map[string]string) branch {
		var keys []string
		for k := range desc {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var nodes []Note
		for _, key := range keys {
			nodes = append(nodes, Note{Path: key, Content: desc[key]})
		}
		return branch{keys, indexNotes(nodes, nil)}
	}
	children := map[string]branch{}
	summary := map[string]string{}
	for p, sub := range leaves {
		children[p] = build(sub)
		for _, key := range children[p].keys {
			summary[p] += " " + key + sub[key]
		}
	}
	root := build(summary)
	return func(q string) []int {
		terms := queryTerms(q)
		candidates := map[string]bool{}
		for _, a := range topNotes(root.index.scores(terms), 2) {
			sub := children[root.keys[a]]
			for _, b := range topNotes(sub.index.scores(terms), 2) {
				candidates[sub.keys[b]] = true
			}
		}
		scores := base.scores(terms)
		for i, n := range corpus {
			if !candidates[n.Topic] {
				scores[i] = 0
			}
		}
		return topNotes(scores, 5)
	}
}

// Graph baseline gets extra annotations (explicit cross-links and revisions).
// It never reads relevance labels. A marked revision can lift the current or
// the historical note; linked notes receive one hop of the seed's weight.
func graphRecall(corpus []recallExample, base *recallIndex) recallRun {
	links := regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	historical := regexp.MustCompile(`原来|此前|以前|当时|历史|过去|最初|曾经|之前|旧版|原先|previous|formerly`)
	ids := map[string]int{}
	for i, n := range corpus {
		ids[n.ID] = i
	}
	next := make([][]int, len(corpus))
	for i, n := range corpus {
		for _, match := range links.FindAllStringSubmatch(n.Body, -1) {
			if j, ok := ids[strings.TrimSuffix(match[1], ".md")]; ok && i != j {
				next[i] = append(next[i], j)
				next[j] = append(next[j], i)
			}
		}
	}
	return func(q string) []int {
		raw := base.scores(queryTerms(q))
		scores := slices.Clone(raw)
		old := historical.MatchString(q)
		for i, n := range corpus {
			for _, j := range next[i] {
				scores[j] += .25 * raw[i]
			}
			if j, ok := ids[n.Supersedes]; ok {
				if old {
					scores[j] += .55 * raw[i]
				} else {
					scores[i] += .55 * raw[j]
				}
			}
		}
		return topNotes(scores, 5)
	}
}

func TestRecallComparison(t *testing.T) {
	split := os.Getenv("POGO_RECALL_SPLIT")
	if split == "" {
		t.Skip("set POGO_RECALL_SPLIT to dev or test for the comparison")
	}
	f, notes := compareFixture(t)
	listed := visibleRecallNotes(notes)
	t.Logf("split=%s notes=%d prompt_visible=%d", split, len(notes), len(listed))
	idx := indexNotes(notes, nil)
	graph := noteLinks(notes, make([]string, len(notes)))
	linked := func(q string) []int { return topNotes(expandLinks(idx.scores(queryTerms(q)), graph), 5) }
	strict := func(q string) []int {
		terms := queryTerms(q)
		scores := expandLinks(idx.scores(terms), graph)
		if len(terms) > 4 {
			common := make([]int, len(notes))
			for _, term := range terms {
				for _, p := range idx.terms[term] {
					common[p.doc]++
				}
			}
			if slices.Max(common) < 2 {
				return nil
			}
		}
		return topNotes(scores, 5)
	}
	type variant struct {
		name string
		run  recallRun
	}
	scopes := make([]string, len(notes))
	runs := []variant{
		{"recent5", func(string) []int { return listed[:min(len(listed), 5)] }},
		{"directory_all", func(string) []int { return listed }},
		{"overlap", func(q string) []int {
			scores := make([]float64, len(notes))
			for _, term := range queryTerms(q) {
				for _, p := range idx.terms[term] {
					scores[p.doc]++
				}
			}
			return topNotes(scores, 5)
		}},
		{"sqlite", sqliteRecall(t, notes)},
		{"weighted", func(q string) []int { return topNotes(idx.scores(queryTerms(q)), 5) }},
		{"tree", treeRecall(f.Notes, idx)},
		{"graph", graphRecall(f.Notes, idx)},
		{"local_links", linked},
		{"strict_links", strict},
		{"rerank", func(q string) []int { return rerankLinks(idx.scores(queryTerms(q)), graph, 5) }},
		{"selected_cold", func(q string) []int {
			var rows []int
			for _, hit := range SearchNotes(notes, scopes, q, 5) {
				rows = append(rows, hit.Index)
			}
			return rows
		}},
	}
	for _, v := range runs {
		found, positives, all, first, correctEmpty, empty, total := 0, 0, 0, 0, 0, 0, 0
		var reciprocal float64
		byKind := map[string][2]int{}
		var times []time.Duration
		var currentFirst = map[string][2]int{}
		for _, c := range f.Cases {
			if c.Split != split {
				continue
			}
			res := v.run(c.Q)
			if v.name == "selected_cold" && !slices.Equal(res, rerankLinks(idx.scores(queryTerms(c.Q)), graph, 5)) {
				t.Fatal("production search diverged from full index")
			}
			for range 9 {
				start := time.Now()
				v.run(c.Q)
				times = append(times, time.Since(start))
			}
			if len(c.Want) == 0 {
				empty++
				if len(res) == 0 {
					correctEmpty++
				}
				continue
			}
			total += len(c.Want)
			positives++
			matched := 0
			for rank, i := range res {
				if !slices.Contains(c.Want, f.Notes[i].ID) {
					continue
				}
				if matched == 0 {
					reciprocal += 1 / float64(rank+1)
				}
				if rank == 0 {
					first++
				}
				matched++
			}
			found += matched
			kind := byKind[c.Kind]
			kind[1]++
			if matched == len(c.Want) {
				all++
				kind[0]++
			}
			stat := currentFirst[c.Kind]
			stat[1]++
			if len(res) > 0 && slices.Contains(c.Want, f.Notes[res[0]].ID) {
				stat[0]++
			}
			currentFirst[c.Kind] = stat
			byKind[c.Kind] = kind
		}
		if positives == 0 || empty == 0 {
			t.Fatal("split requires positive and negative cases")
		}
		slices.Sort(times)
		t.Logf("%-14s top1=%d/%d mrr=%.3f recall=%d/%d complete=%d/%d empty=%d/%d p95=%v byKind=%v temporal_top1=%v", v.name, first, positives, reciprocal/float64(positives), found, total, all, positives, correctEmpty, empty, times[len(times)*95/100], byKind, currentFirst["temporal"])
	}
}

func BenchmarkRecallCold(b *testing.B) {
	_, notes := compareFixture(b)
	for _, factor := range []int{1, 10, 30} {
		docs := slices.Repeat(notes, factor)
		scopes := make([]string, len(docs))
		for i := range docs {
			scopes[i] = fmt.Sprint(i / len(notes))
		}
		b.Run(fmt.Sprintf("query_only_%d", len(docs)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = SearchNotes(docs, scopes, "离线机器更新版本", 5)
			}
		})
		b.Run(fmt.Sprintf("full_index_%d", len(docs)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = topNotes(indexNotes(docs, nil).scores(queryTerms("离线机器更新版本")), 5)
			}
		})
	}
}
