package main

import (
	"strings"
	"testing"
)

// The counts are taken from the feed's compact_end events: a compaction the
// threshold started that replaced the context counts, and says whether it ran
// in the gap after a run; one a person asked for is counted apart; one that
// replaced nothing is counted with its reason.
func TestCompactionStatsFollowTheFeed(t *testing.T) {
	var s compactionStats
	for _, frame := range []string{
		`{"type":"compact_end","compact":{"auto":true,"idle":true,"ok":true,"after_tokens":900}}`,
		`{"type":"compact_end","compact":{"auto":true,"ok":true}}`,
		`{"type":"compact_end","compact":{"auto":false,"ok":true}}`,
		`{"type":"compact_end","compact":{"auto":true,"idle":true,"reason":"not_smaller"}}`,
		`{"type":"compact_end","compact":{"auto":true,"reason":"timeout"}}`,
		`{"type":"compact_end","compact":{"auto":true,"reason":"not_smaller"}}`,
		`{"type":"compact_end"}`, // no payload: an older server
		`not json`,
	} {
		s.note([]byte(frame))
	}
	if s.Auto != 2 || s.Idle != 1 || s.Manual != 1 || s.Declined != 3 || s.Reasons["not_smaller"] != 2 || s.Reasons["timeout"] != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if ok, _ := s.atLeast(2); !ok {
		t.Error("two automatic compactions do not satisfy a check for two")
	}
	ok, why := s.atLeast(3)
	if ok || !strings.Contains(why, "2 automatic compaction(s) so far, want at least 3") || !strings.Contains(why, "not_smaller ×2, timeout ×1") {
		t.Errorf("atLeast(3) = %v, %q", ok, why)
	}
	// A server that never tried is told apart from one that tried and failed:
	// it is the settings that are wrong, not the compaction.
	if ok, why := (compactionStats{}).atLeast(1); ok || !strings.Contains(why, "the server never tried") {
		t.Errorf("no attempt at all: %v, %q", ok, why)
	}
	// A copy does not share the map.
	c := s.clone()
	c.Reasons["timeout"] = 9
	if s.Reasons["timeout"] != 1 {
		t.Error("clone shares the reasons map")
	}
}

// A workload may name the server flags that set the context policy and no
// others, each as -flag=value.
func TestWorkloadServerArgs(t *testing.T) {
	for arg, ok := range map[string]bool{
		"-compact=auto:52000":          true,
		"-compact=off":                 true,
		"-compact-idle=false":          true,
		"-context-edit=26000":          true,
		"-experiment=summary-prefix":   true,
		"-compact":                     false, // no value
		"-compact=":                    false,
		"-listen=0.0.0.0:80":           false,
		"-C=/":                         false,
		"--compact=off":                false,
		"compact=off":                  false,
		"-no-verify-finish=true":       false,
		"-compact=off -listen=0.0.0.0": true, // one argument, one flag: the value is the server's to refuse
	} {
		if got := validServerArg(arg); got != ok {
			t.Errorf("validServerArg(%q) = %v, want %v", arg, got, ok)
		}
	}
}

// The built-in long-conversation workload loads, declares its threshold, and
// requires the compactions it is about.
func TestCompactionLongWorkload(t *testing.T) {
	w, err := loadWorkload("compaction-long-v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.ServerArgs) != 1 || w.ServerArgs[0] != "-compact=auto:52000" || !w.Sequential {
		t.Fatalf("server_args = %v, sequential = %v", w.ServerArgs, w.Sequential)
	}
	required := false
	for _, task := range w.Tasks {
		for _, c := range task.Checks {
			if c.Type == checkCompactions && c.Count >= 2 {
				required = true
			}
		}
	}
	if !required {
		t.Error("the workload does not require the compactions it is written to cause")
	}
	batches, bytes := 0, 0
	for _, m := range w.Messages {
		if strings.HasPrefix(m.ID, "batch-") {
			batches++
			bytes += len(m.Text)
			if len(m.Text) > 60<<10 {
				t.Errorf("%s is %d bytes, over what one message may hold", m.ID, len(m.Text))
			}
		}
	}
	// Enough pasted text to cross a 52,000-token threshold twice with room to
	// spare: at four bytes a token, sixteen batches are some 80,000 tokens.
	if batches != 16 || bytes < 300_000 {
		t.Errorf("%d batches of %d bytes in all", batches, bytes)
	}
}
