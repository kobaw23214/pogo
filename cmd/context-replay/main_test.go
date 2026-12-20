package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
)

// The numbers the repository's own conversation gives, pinned. A change to
// the view logic that moves any of them shows up here, as a diff of numbers
// someone can read and argue for, before it reaches a conversation. When a
// change is meant to move them, rerun
//
//	go run ./cmd/context-replay -work-window 30000,64000,200000 cmd/context-replay/testdata/long-session.jsonl
//
// and say in the commit what moved and why.
func TestReplayOfTheFixtureGivesFixedNumbers(t *testing.T) {
	type want struct {
		maxPrompt, finalPrompt, sent, fresh, rewrite int64
		passes, firstClearing, cleared, reduced      int
		compactRuns, firstCompact                    int
	}
	cases := []struct {
		args []string
		rows []want
	}{
		{
			args: []string{"-work-window", "30000,64000,200000"},
			rows: []want{
				{maxPrompt: 29_734, finalPrompt: 25_983, sent: 818_316, fresh: 97_072, rewrite: 42_234, passes: 6, firstClearing: 13, cleared: 23, reduced: 1, compactRuns: 1, firstCompact: 30},
				{maxPrompt: 29_111, finalPrompt: 21_922, sent: 866_249, fresh: 89_574, rewrite: 34_734, passes: 6, firstClearing: 13, cleared: 28, reduced: 1},
				// No threshold is reached, and still three passes: a superseded
				// task list is cleared whatever the trigger, and each time the
				// whole history behind it is read again.
				{maxPrompt: 54_735, finalPrompt: 54_735, sent: 1_248_189, fresh: 87_664, rewrite: 32_826, passes: 3, firstClearing: 13, cleared: 3, reduced: 1},
			},
		},
		{
			args: []string{"-context-edit", "off", "-compact", "auto:40000"},
			rows: []want{
				{maxPrompt: 54_851, finalPrompt: 54_851, sent: 1_250_264, fresh: 54_838, reduced: 1, compactRuns: 1, firstCompact: 30},
			},
		},
	}
	for _, tc := range cases {
		o, err := parseFlags(append(tc.args, fixturePath))
		if err != nil {
			t.Fatal(err)
		}
		sets, err := settings(o)
		if err != nil {
			t.Fatal(err)
		}
		tr, err := readTranscript(o.transcript)
		if err != nil {
			t.Fatal(err)
		}
		if len(tr.Messages) != 74 || len(sets) != len(tc.rows) {
			t.Fatalf("%v: %d messages and %d settings", tc.args, len(tr.Messages), len(sets))
		}
		for i, s := range sets {
			r := agent.Replay(tr.Messages, s.Config)
			got := want{
				maxPrompt: r.MaxPrompt, finalPrompt: r.FinalPrompt, sent: r.SentTokens, fresh: r.FreshTokens, rewrite: r.RewriteTokens,
				passes: r.ClearingPasses, firstClearing: r.FirstClearing, cleared: r.ClearedResults, reduced: r.BudgetReduced,
				compactRuns: r.CompactRuns, firstCompact: r.FirstCompact,
			}
			if got != tc.rows[i] {
				t.Errorf("%s: got %+v\nwant %+v", s.Name, got, tc.rows[i])
			}
			if len(r.Requests) != 37 || r.Runs != 3 || r.OverWindow != 0 {
				t.Errorf("%s: %d requests in %d runs, %d over the window", s.Name, len(r.Requests), r.Runs, r.OverWindow)
			}
		}
	}
}

func TestRunWritesTheTableAndTheJSON(t *testing.T) {
	out := filepath.Join(t.TempDir(), "replay.json")
	stdout := os.Stdout
	devnull, _ := os.Open(os.DevNull)
	os.Stdout = devnull
	err := run([]string{"-work-window", "64000", "-requests", "-json", out, fixturePath})
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var results []result
	if err := json.Unmarshal(raw, &results); err != nil || len(results) != 1 || len(results[0].Replay.Requests) != 37 {
		t.Fatalf("JSON: %d results, %v", len(results), err)
	}

	o, _ := parseFlags([]string{"-work-window", "64000", "-requests", fixturePath})
	sets, _ := settings(o)
	tr, _ := readTranscript(fixturePath)
	text := report(o, tr, []result{{Setting: sets[0], Replay: agent.Replay(tr.Messages, sets[0].Config)}})
	for _, want := range []string{
		"Transcript: 74 messages, 37 model calls, history 52,892 tokens",
		"| W=64,000 | 32,000 | 57,600 | 3 | 37 | 29,111 | 21,922 | 6 (#13) | 28 | 1 |",
		"| 13 | 1 |",
		"run start",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q:\n%s", want, text[:min(len(text), 1500)])
		}
	}
}

// A transcript's live branch is what is replayed: a rewound reply is not, and
// a compaction record is counted, not followed.
func TestReadTranscriptFollowsTheLiveBranch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{
		`{"id":"a","type":"meta","time":1,"meta":{"cwd":"/w","model":"m"}}`,
		`{"id":"b","parentId":"a","type":"message","time":2,"message":{"role":"user","content":[{"type":"text","text":"go"}]}}`,
		`{"id":"c","parentId":"b","type":"message","time":3,"message":{"role":"assistant","content":[{"type":"text","text":"rewound away"}]}}`,
		`{"id":"d","parentId":"b","type":"message","time":4,"message":{"role":"assistant","content":[{"type":"text","text":"kept"}]}}`,
		`{"id":"e","parentId":"d","type":"compaction","time":5,"compaction":{}}`,
		`{"id":"f","parentId":"e","type":"message","time":6,"message":{"role":"user","content":[{"type":"text","text":"more"}]}}`,
		`not json`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := readTranscript(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Messages) != 3 || tr.Messages[1].Text() != "kept" || tr.Compactions != 1 {
		t.Errorf("messages %d (second %q), compactions %d", len(tr.Messages), tr.Messages[1].Text(), tr.Compactions)
	}
	if _, err := parseFlags([]string{"-work-window", "abc", path}); err != nil {
		t.Fatal(err) // parsed later, by settings
	}
	o, _ := parseFlags([]string{"-work-window", "abc", path})
	if _, err := settings(o); err == nil {
		t.Error("a work window that is not a number was accepted")
	}
	if _, err := parseFlags([]string{}); err == nil {
		t.Error("no transcript was accepted")
	}
}
