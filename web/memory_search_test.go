package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

func TestMemorySearchEvidenceAndRefresh(t *testing.T) {
	m, _ := agentMemoryTestManager(t, nil)
	user := identity.LocalScope("evidence")
	a := agentMemoryTestAgent(t, m, "Evidence")
	s, err := m.createStudioConversation(a, &user)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.fileAccessPrompt(), "memory_search") {
		t.Fatal("no recall guidance")
	}
	dir := s.memoryDir()
	note, err := memory.SaveNote(dir, memory.Note{Path: "release.md", Type: memory.NoteProject, Description: "离线规范", Content: "文件应放根目录。", ExternalInput: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	m.markReviewed(dir, note)
	_, err = memory.SaveNote(dir, memory.Note{Path: "sensitive.md", Type: memory.NoteProject, Content: "离线规范 password=exampleOnly123456"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "release.md"), filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	search, ok := s.agent.Tool(tools.MemorySearchName)
	if !ok {
		t.Fatal("tool absent")
	}
	query := func(q string) memorySearchReply {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"query": q})
		out, err := search.Execute(t.Context(), args)
		var reply memorySearchReply
		if err != nil || json.Unmarshal([]byte(out.Text), &reply) != nil || strings.Contains(out.Text, "exampleOnly") || reply.Partial {
			t.Fatal(err, out.Text)
		}
		return reply
	}
	hits := query("离线规范").Matches
	if len(hits) != 1 || hits[0].Path != ".pogo/memory/release.md" || !hits[0].External || !strings.Contains(hits[0].Snippet, "根目录") {
		t.Fatalf("%+v", hits)
	}
	if err := os.WriteFile(filepath.Join(dir, note.Path), []byte("导出规范已修改。"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(query("离线").Matches) != 0 {
		t.Fatal("retained stale summary")
	}
	if len(query("导出规范").Matches) != 1 {
		t.Fatal("missed direct edit")
	}
}

// Opt-in benchmark at the Web tool boundary. Includes permission snapshots,
// note reads, summary verification, ranking, evidence rechecks and JSON.
func TestMemorySearchSyntheticLatency(t *testing.T) {
	if os.Getenv("POGO_RECALL_TIMING") != "1" {
		t.Skip("set POGO_RECALL_TIMING=1 for offline timing")
	}
	raw, err := os.ReadFile("../memory/testdata/recall.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Notes []struct{ ID, About, Body string }
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	m, _ := agentMemoryTestManager(t, nil)
	owner := identity.LocalScope("timing")
	a := agentMemoryTestAgent(t, m, "Test")
	s, err := m.createStudioConversation(a, &owner)
	if err != nil {
		t.Fatal(err)
	}
	search, _ := s.agent.Tool(tools.MemorySearchName)
	for i := range 10 {
		if i > 0 {
			a = agentMemoryTestAgent(t, m, fmt.Sprintf("Other%d", i))
		}
		root := m.agentMemoryDir(&owner, a.ID)
		for _, r := range f.Notes {
			n, err := memory.SaveNote(root, memory.Note{Path: r.ID + ".md", Description: r.About, Content: r.Body, Type: memory.NoteProject, Origin: memory.OriginManual}, false)
			if err != nil {
				t.Fatal(err)
			}
			m.markReviewed(root, n)
		}
		if i != 0 && i != 9 {
			continue
		}
		if err := m.setMemoryReadGlobal(&owner, i > 0); err != nil {
			t.Fatal(err)
		}
		var times []time.Duration
		for j := 0; j < 32; j++ {
			start := time.Now()
			out, err := search.Execute(t.Context(), json.RawMessage(`{"query":"苍耳 更新包","limit":5}`))
			since := time.Since(start)
			if err != nil || !strings.Contains(out.Text, "parcel-third.md") {
				t.Fatal(err, out.Text)
			}
			times = append(times, since)
		}
		slices.Sort(times)
		t.Logf("notes=%d calls=%d p50=%v p95=%v", len(f.Notes)*(i+1), len(times), times[15], times[30])
	}
}

func TestMemorySearchThroughToolLoop(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn(tools.MemorySearchName, `{"query":"断网打包","limit":2}`),
		toolTurn("read", `{"path":".pogo/memory/rollout.md"}`),
		textTurn("checked"),
	))
	a := createStudioAgent(t, h, "记忆测试", "", "ready")
	s, err := h.mgr.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPolicy(ModeStrict, 0)
	seedNote(t, s.memoryDir(), "rollout.md", memory.OriginManual, "", "断网打包时保留校验文件。")
	stream := h.stream(s.ID, "")
	defer stream.close()
	if e := stream.next(t); e.Type != EvSnapshot {
		t.Fatal(e.Type)
	}
	h.post("/api/sessions/"+s.ID+"/messages", `{"parts":[{"type":"text","text":"之前的断网打包约定是什么？"}]}`, http.StatusAccepted)
	stream.wait(t, EvRunEnd)
	results := s.Hub().Snapshot().Results
	for _, name := range []string{tools.MemorySearchName, "read"} {
		r := results["call_"+name]
		if r.IsError || !strings.Contains(r.Text, "保留校验文件") {
			t.Fatalf("unexpected %s response: %+v", name, r)
		}
	}
}

// Exercise the same on-disk fixtures through the host boundary, where
// skippable notes, authorized summaries and current policy can affect recall.
func TestMemorySearchFixtureCoverage(t *testing.T) {
	for _, file := range []string{"recall", "recall_confirm"} {
		t.Run(file, func(t *testing.T) {
			var f struct {
				Notes []struct{ ID, About, Body string }
				Cases []struct {
					Q, Split string
					Want     []string
				}
			}
			raw, err := os.ReadFile("../memory/testdata/" + file + ".json")
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			m, _ := agentMemoryTestManager(t, nil)
			owner := identity.LocalScope("catalog")
			a := agentMemoryTestAgent(t, m, "Search")
			s, err := m.createStudioConversation(a, &owner)
			if err != nil {
				t.Fatal(err)
			}
			dir := s.memoryDir()
			for i, row := range f.Notes {
				note, err := memory.SaveNote(dir, memory.Note{Path: row.ID + ".md", Type: memory.NoteProject, Content: row.Body, Description: row.About, Origin: memory.OriginManual, Modified: time.Unix(int64(i+1), 0)}, false)
				if err != nil {
					t.Fatal(err)
				}
				m.markReviewed(dir, note)
			}
			type scores struct{ First, Complete, Total, Empty, Negative int }
			stats := map[string]*scores{}
			for _, c := range f.Cases {
				text, err := runSessionTool(t, s, tools.MemorySearchName, map[string]any{"query": c.Q})
				if err != nil {
					t.Fatal(err)
				}
				var res memorySearchReply
				if err := json.Unmarshal([]byte(text), &res); err != nil || res.Partial || len(res.Matches) > 5 {
					t.Fatal(err, text)
				}
				if stats[c.Split] == nil {
					stats[c.Split] = &scores{}
				}
				v := stats[c.Split]
				if len(c.Want) == 0 {
					v.Negative++
					if len(res.Matches) == 0 {
						v.Empty++
					}
					continue
				}
				v.Total++
				n := 0
				for j, hit := range res.Matches {
					if slices.Contains(c.Want, strings.TrimSuffix(filepath.Base(hit.Path), ".md")) {
						n++
						if j == 0 {
							v.First++
						}
					}
				}
				if n == len(c.Want) {
					v.Complete++
				}
			}
			for split, v := range stats {
				t.Logf("split=%s top1=%d/%d complete=%d/%d empty=%d/%d", split, v.First, v.Total, v.Complete, v.Total, v.Empty, v.Negative)
				if v.Total == 0 || v.Complete*5 < 4*v.Total {
					t.Errorf("coverage regression %s %+v", split, v)
				}
			}
		})
	}
}
