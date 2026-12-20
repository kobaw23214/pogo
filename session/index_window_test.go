package session

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

func TestIndexWindowCountsRunesAndSeparators(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in, want []string
		clipped  bool
	}{
		{"exact", []string{"中🙂文", "最近的修正"}, []string{"中🙂文", "最近的修正"}, false},
		{"split", []string{"中🙂文超出上限最近修正"}, []string{"中🙂", "上限最近修正"}, true},
		{"messages", []string{"甲", "乙", "中间", "最近", "的修正"}, []string{"甲", "最近", "的修正"}, true},
		{"empty", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, clipped := indexWindow(tc.in, 9)
			if !reflect.DeepEqual(got, tc.want) || clipped != tc.clipped {
				t.Fatalf("window = %q, clipped = %v", got, clipped)
			}
		})
	}
}

func TestIndexPreservesChineseMessagesWithinBudget(t *testing.T) {
	dir := t.TempDir()
	// The opening message alone exceeds the old byte check, but both
	// messages, including their separator, fit the rune budget exactly.
	last := "最新更正🙂"
	first := strings.Repeat("汉", maxIndexTextRunes-1-utf8.RuneCountInString(last))
	store := newStoreIn(t, dir, first, last)
	sum, _, err := loadSummary(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if sum.text != first+"\n"+last || !reflect.DeepEqual(sum.texts, []string{first, last}) {
		t.Fatal("a complete Chinese conversation was cut or reordered")
	}
	hits, err := Search(dir, last, 1)
	if err != nil || len(hits) != 1 || len(hits[0].Blocks) != 1 || hits[0].Blocks[0].Anchor != last {
		t.Fatalf("missing in-budget correction: %+v %v", hits, err)
	}
}

func TestIndexWindowDoesNotSpliceQuotesOrMatches(t *testing.T) {
	headSize := maxIndexTextRunes / 4
	head := strings.Repeat("甲", headSize-2) + "左边"
	tail := "右边" + strings.Repeat("🙂", maxIndexTextRunes-headSize-3)
	body := head + "省略中段" + tail
	sum := summariseRecords("sample.jsonl", []Record{
		{ID: "a", Type: "message", Message: &llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: body}}}},
	}, "a", nil, 0)
	if sum.text != head+"\n"+tail || utf8.RuneCountInString(sum.text) != maxIndexTextRunes {
		t.Fatal("split message lost its boundary or exceeded the budget")
	}
	if got := quoteBlocks(sum.texts, []string{"省略中段", "左边右边"}, 4); len(got) != 0 {
		t.Fatalf("quoted outside the searchable window: %+v", got)
	}
	blocks := quoteBlocks(sum.texts, []string{"左边", "右边"}, 4)
	if len(blocks) != 2 {
		t.Fatalf("wanted two independent quotes, got %+v", blocks)
	}
	for _, b := range blocks {
		if !strings.Contains(body, b.Anchor) || strings.Contains(b.Anchor, "省略中段") {
			t.Fatalf("invalid anchor %q", b.Anchor)
		}
	}
}

func TestSearchUpgradeAndScanKeepRecentCorrection(t *testing.T) {
	t.Setenv("POGO_SESSION_INDEX", "off")
	dir := t.TempDir()
	s := newStoreIn(t, dir, "部署地址初稿", "部署地址一", "部署地址二", "部署地址三", "部署地址四")
	branch := s.Head()
	if err := s.Append(llm.UserText("已回退的部署地址")); err != nil {
		t.Fatal(err)
	}
	if err := s.Fork(branch); err != nil {
		t.Fatal(err)
	}
	const correction = "最终更正：部署地址为内网。"
	if err := s.AppendAll([]llm.Message{
		llm.UserText(strings.Repeat("甲", maxIndexTextRunes)),
		llm.UserText(correction),
		llm.UserText("[pogo] Your previous reply was empty"),
	}); err != nil {
		t.Fatal(err)
	}
	yes := true
	if err := s.AppendMeta(&Meta{Pinned: &yes, Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	newStoreIn(t, dir, "其他账号的部署地址为内网")
	original := mustRead(t, s.Path())
	sum, size, err := loadSummary(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	sid := strings.TrimSuffix(filepath.Base(s.Path()), ".jsonl")
	// Model an unchanged transcript with an old, prefix-only cache.
	t.Setenv("POGO_SESSION_INDEX", "")
	if !withIndex(dir, func(db *sql.DB) error {
		sum.text = "部署地址初稿"
		if err := writeSession(db, sum, size); err != nil {
			return err
		}
		_, err := db.Exec("PRAGMA user_version = 3")
		return err
	}) {
		t.Fatal("cannot seed v3 index")
	}
	for _, mode := range []string{"upgrade", "warm", "scan"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "scan" {
				t.Setenv("POGO_SESSION_INDEX", "off")
			}
			// No List call before the first scoped search after upgrading.
			for _, query := range []string{"部署地址", "内网", "最终更正", "部署地址初稿"} {
				hits, err := SearchWithin(dir, query, []string{sid}, 1)
				if err != nil || len(hits) != 1 || hits[0].ID != sid || !hits[0].Archived || !hits[0].Pinned || len(hits[0].Blocks) == 0 {
					t.Fatalf("%q: %+v, %v", query, hits, err)
				}
				if query != "部署地址初稿" && hits[0].Blocks[0].Anchor != correction {
					t.Fatalf("latest correction missing for %q: %+v", query, hits[0].Blocks)
				}
			}
			for _, query := range []string{"其他账号", "已回退", "previous reply"} {
				if hits, err := SearchWithin(dir, query, []string{sid}, 1); err != nil || len(hits) != 0 {
					t.Fatalf("out-of-scope hit for %q: %+v %v", query, hits, err)
				}
			}
		})
	}
	// Read the cache directly. withIndex could silently repair it here.
	db, err := sql.Open("sqlite", filepath.Join(dir, IndexName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != indexSchemaVersion {
		t.Fatalf("cache version %d, %v", version, err)
	}
	var text string
	if err := db.QueryRow("SELECT text FROM sessions WHERE sid = ?", sid).Scan(&text); err != nil || !strings.Contains(text, correction) {
		t.Fatalf("search failed to refresh the old index: %v", err)
	}
	if !bytes.Equal(original, mustRead(t, s.Path())) {
		t.Fatal("cache upgrade modified the transcript")
	}
}
