package web

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

func TestConsolidationDistinguishesInvalidAndEmpty(t *testing.T) {
	for _, raw := range []string{"", "no answer", "null", "{}", `{"error":"no" }`, `{"notes":null}`, `{"notes":"not a list"}`, `{"notes":[`, `[{"notes":[]}]`} {
		if newMemoryWork(nil).applyAnalysis(raw, "source") {
			t.Errorf("accepted malformed response %q", raw)
		}
	}
	for _, raw := range []string{`{"notes":[],"conflicts":[]}`, `{"notes":[]}`, `{"notes":null,"conflicts":[]}`, `{"notes":[],}`} {
		if !newMemoryWork(nil).applyAnalysis(raw, "source") {
			t.Errorf("rejected valid or repairable empty response %q", raw)
		}
	}
}

func TestConsolidationMalformedStaysUnread(t *testing.T) {
	for _, retry := range []string{"manual", "new message"} {
		t.Run(retry, func(t *testing.T) {
			noCatalogCache(t)
			h, fake := newConsolidationHarness(t)
			a := createStudioAgent(t, h, "Assistant", "", "ready")
			sid := createStudioConversationID(t, h, a.ID)
			dir := h.mgr.agentMemoryDir(nil, a.ID)
			run := func(manual bool) error { return h.mgr.consolidateMemory(t.Context(), nil, a.ID, dir, manual) }
			studioAsk(t, h, sid, "first unread fact")
			fake.analyzer = `{"unknown":"private-output"}`
			if err := run(false); err == nil {
				t.Fatal("accepted invalid answer")
			}
			st, err := h.mgr.loadConsolidation(nil, a.ID)
			if err != nil || st.mark(sid) != 0 || st.InvalidAt[sid] == 0 || st.LastError == "" || strings.Contains(st.LastError, "private-output") {
				t.Fatalf("progress after invalid answer: %+v %v", st, err)
			}
			fake.forget()
			if err := run(false); err != nil || len(fake.shown()) != 0 {
				t.Fatalf("rebilled same input: %v", err)
			}
			if retry == "new message" {
				time.Sleep(10 * time.Millisecond)
				studioAsk(t, h, sid, "another fact")
			}
			fake.analyzer = `{"notes":[],"conflicts":[]}`
			if err := run(retry == "manual"); err != nil {
				t.Fatal(err)
			}
			st, err = h.mgr.loadConsolidation(nil, a.ID)
			if err != nil || st.mark(sid) == 0 || len(st.InvalidAt) != 0 || st.LastError != "" || len(fake.shown()) != 1 || !strings.Contains(fake.shown()[0], "first unread fact") {
				t.Fatalf("progress after empty answer: %+v %v", st, err)
			}
		})
	}
}

func TestConsolidationPartialProgress(t *testing.T) {
	for _, failure := range []string{"transcript error", "invalid later part"} {
		t.Run(failure, func(t *testing.T) {
			noCatalogCache(t)
			h, fake := newConsolidationHarness(t)
			a := createStudioAgent(t, h, "Assistant", "", "ready")
			first := createStudioConversationID(t, h, a.ID)
			studioAsk(t, h, first, "earlier valid conversation")
			time.Sleep(10 * time.Millisecond)
			later := createStudioConversationID(t, h, a.ID)
			studioAsk(t, h, later, "later interrupted conversation")
			dir := h.mgr.agentMemoryDir(nil, a.ID)
			if failure == "invalid later part" {
				for range 8 {
					sentinelSessionAppend(t, h.session(later), llm.UserText(strings.Repeat("段", 2500)))
				}
			}
			n := 0
			fake.analyze = func(string) string {
				n++
				switch n {
				case 1:
					if failure == "transcript error" {
						// It was listed, but is no longer readable by the time its turn comes.
						p := h.mgr.transcriptPath(later)
						if err := os.Rename(p, p+".hold"); err != nil {
							t.Fatal(err)
						}
						deferRestore := func() {
							if err := os.Rename(p+".hold", p); err != nil {
								t.Error(err)
							}
						}
						t.Cleanup(deferRestore)
					}
					return `{"notes":[{"path":"accepted.md","content":"earlier"}]}`
				case 2:
					return `{"notes":[{"path":"draft.md","content":"unfinished"}]}`
				default:
					return "invalid response"
				}
			}
			if err := h.mgr.consolidateMemory(t.Context(), nil, a.ID, dir, false); err == nil {
				t.Fatal("partial run reported success")
			}
			st, err := h.mgr.loadConsolidation(nil, a.ID)
			if err != nil || st.Read[first] == 0 || st.Read[later] != 0 || st.LastError == "" {
				t.Fatalf("progress: %+v %v", st, err)
			}
			if noteText(t, dir, "accepted.md") == "" || noteText(t, dir, "draft.md") != "" {
				t.Fatal("wrote a partial conversation or lost a complete one")
			}
		})
	}
}

func TestConsolidationRechecksBeforeCommit(t *testing.T) {
	for _, stop := range []string{"pause", "delete", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			noCatalogCache(t)
			h, fake := newConsolidationHarness(t)
			a := createStudioAgent(t, h, "Assistant", "", "ready")
			sid := createStudioConversationID(t, h, a.ID)
			studioAsk(t, h, sid, "inspect")
			dir := h.mgr.agentMemoryDir(nil, a.ID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var want error
			fake.analyze = func(string) string {
				switch stop {
				case "pause":
					if err := h.mgr.setMemoryPaused(nil, true); err != nil {
						t.Fatal(err)
					}
					want = errMemoryPaused
				case "delete":
					if err := h.mgr.studio.remove(a.ID); err != nil {
						t.Fatal(err)
					}
					h.mgr.removeAgentMemory(a.ID)
					want = ErrNotFound
				case "cancel":
					cancel()
					want = context.Canceled
				}
				return `{"notes":[{"path":"invalid.md","content":"lost permission"}]}`
			}
			err := h.mgr.consolidateMemory(ctx, nil, a.ID, dir, false)
			if want == nil || !errors.Is(err, want) || len(fake.shown()) != 1 {
				t.Fatalf("unexpected stop %v, want %v", err, want)
			}
			st, err := h.mgr.loadConsolidation(nil, a.ID)
			if err != nil || st.mark(sid) != 0 || st.LastRunAt != "" || noteText(t, dir, "invalid.md") != "" {
				t.Fatalf("wrote after stopping: %+v %v", st, err)
			}
		})
	}
}

func TestConsolidationInvalidOrganizerDoesNotRebillAnalyzer(t *testing.T) {
	noCatalogCache(t)
	h, fake := newConsolidationHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	sid := createStudioConversationID(t, h, a.ID)
	dir := h.mgr.agentMemoryDir(nil, a.ID)
	studioAsk(t, h, sid, "first fact")
	fake.analyzer = `{"notes":[{"path":"accepted.md","content":"accepted fact"}],"conflicts":[]}`
	fake.organizer = `{"error":"invalid"}`
	run := func() error { return h.mgr.consolidateMemory(t.Context(), nil, a.ID, dir, false) }
	if err := run(); err == nil {
		t.Fatal("invalid organizer reported success")
	}
	st, err := h.mgr.loadConsolidation(nil, a.ID)
	if err != nil || st.LastError == "" || st.Read[sid] == 0 || noteText(t, dir, "accepted.md") == "" {
		t.Fatalf("lost completed analysis: %+v %v", st, err)
	}
	fake.forget()
	if err := run(); err != nil || len(fake.shown()) != 0 {
		t.Fatalf("ran analyzer twice: %v", err)
	}
}

func TestConsolidationRejectsInterruptedStream(t *testing.T) {
	for _, reason := range []llm.StopReason{llm.StopAborted, llm.StopMaxTokens, llm.StopRepetition, llm.StopProviderError, llm.StopInterrupted} {
		client := &scriptedClient{respond: func() (llm.Response, error) {
			resp := textTurn(`{"notes":[],"conflicts":[]}`)
			resp.StopReason = reason
			return resp, nil
		}}
		got, _, err := consolidationCall(t.Context(), client, "", "")
		if got != "" || !errors.Is(err, errConsolidationIncomplete) {
			t.Fatalf("accepted %s: %q, %v", reason, got, err)
		}
	}
}
