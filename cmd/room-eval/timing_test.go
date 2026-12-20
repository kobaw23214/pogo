package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTimingChatsAreLabelledSensibly(t *testing.T) {
	ids := map[string]bool{}
	speak, silent := 0, 0
	for _, c := range timingChats {
		if ids[c.ID] {
			t.Fatalf("duplicate chat id %s", c.ID)
		}
		ids[c.ID] = true
		for _, l := range c.Lines {
			switch l.Label {
			case labelSpeak:
				speak++
			case labelSilent:
				silent++
			case "":
				continue
			default:
				t.Fatalf("%s: unknown label %q", c.ID, l.Label)
			}
			if l.Why == "" || l.Self {
				t.Fatalf("%s: a labelled line needs a reason and must be a member's", c.ID)
			}
		}
	}
	if speak < 5 || silent < 10 {
		t.Fatalf("too few moments: %d speak, %d silent", speak, silent)
	}
}

func TestRoomAtShowsTheChatUpToTheMoment(t *testing.T) {
	var c timingChat
	for _, x := range timingChats {
		if x.ID == "ignored" {
			c = x
		}
	}
	r := roomAt(c, 3, time.Date(2026, 11, 11, 14, 0, 0, 0, time.UTC))
	if len(r.Lines) != 4 || r.Assistant != timingAssistant {
		t.Fatalf("room = %+v", r)
	}
	// Only what came after the assistant last spoke is new.
	if r.Lines[0].New || r.Lines[1].New || !r.Lines[1].Self || !r.Lines[2].New || !r.Lines[3].New {
		t.Fatalf("lines = %+v", r.Lines)
	}
	if got := r.Lines[3].At.Sub(r.Lines[0].At); got != 120*time.Second {
		t.Fatalf("lines are %v apart", got)
	}
}

func TestTimingDryRunWritesTheReport(t *testing.T) {
	out := t.TempDir()
	if _, err := runTiming(context.Background(), options{dryRun: true, timing: true, output: out, turnTimeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "timing-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep timingReport
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatal(err)
	}
	// The stand-in speaks after any question not addressed to someone.
	if rep.Speak != 7 || rep.Silent != 14 || rep.Premature != 2 || rep.Missed != 6 || rep.Errors != 0 || len(rep.Moments) != 21 {
		t.Fatalf("report = %+v", rep)
	}
	md, _ := os.ReadFile(filepath.Join(out, "timing-report.md"))
	if !strings.Contains(string(md), "过早开口（该安静时说了）：14.3%（2/14）") || !strings.Contains(string(md), "39.7%") {
		t.Fatalf("markdown report:\n%s", md)
	}
}
