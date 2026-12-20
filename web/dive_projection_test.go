package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func TestDiveTimingEndAndReload(t *testing.T) {
	for _, mode := range []string{"success", "provider_error"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("KIMI_API_KEY", "test-only")
			d := newComputerLab(t)
			h := newHarness(t, func(n int) (llm.Response, error) {
				if mode == "provider_error" {
					return llm.Response{}, errors.New("failed test request")
				}
				return toolTurn("computer", `{"action":"finish","text":"done"}`), nil
			}, d.enable, enableRealtimeVision, func(c *Config) {
				c.Cwd, c.SessionDir = realTempDir(t), realTempDir(t)
			})
			const version = "pogo-win/11"
			d.connectVersion(h, version)
			_, sid := computerSession(t, h)
			sess := h.session(sid)
			stream := h.stream(sid, "")
			before := stream.wait(t, EvSnapshot)
			admission := admitComputer(t, h, sid, "查看这台电脑的完整桌面")
			if admission.Computer == nil || !admission.Computer.FullDesktop {
				t.Fatal("missing desktop mode")
			}
			open := d.read("control.open")
			d.channel(cu.ConnectPath, version, open.ID)
			req := d.read("lease.request")
			grant := computerReply(req, "lease.granted")
			grant.Window, grant.Capabilities, grant.TTLMS, grant.FullDesktop, grant.DesktopFusion = "screen", req.Capabilities, req.TTLMS, true, true
			d.send(grant)
			rtFrame(t, d, 1, "sensitive-observation", protocol.Node{
				Ref: "surface", Role: "Text", Name: "sensitive-observation", Actions: []string{},
			})
			d.send(computerReply(d.read("stop"), "stopped"))
			event := stream.wait(t, EvRunEnd)
			stream.close()
			waitFor(t, 3*time.Second, func() bool { return !sess.Active() })
			events, _, cancel := sess.hub.Subscribe(before.Seq)
			cancel()
			if !slices.ContainsFunc(events, func(e Event) bool {
				return e.Type == EvRunEnd && e.RunID == event.RunID && reflect.DeepEqual(e.DiveTiming, event.DiveTiming)
			}) {
				t.Fatal("replay diverged from the live SSE event")
			}
			timing := event.DiveTiming
			if event.RunID != admission.Run || timing == nil || timing.RunID != admission.Run || len(timing.Steps) == 0 {
				t.Fatalf("run_end lost timings for %s: %+v", admission.Run, timing)
			}
			status := "finish"
			if mode == "provider_error" {
				status = "error"
			}
			if !slices.ContainsFunc(timing.Steps, func(s session.DiveStep) bool { return s.Kind == "observe" }) ||
				!slices.ContainsFunc(timing.Steps, func(s session.DiveStep) bool { return s.Kind == "model" && s.Status == status }) {
				t.Fatalf("missing capture or terminal model call: %+v", timing)
			}
			if (event.Error != "") != (mode == "provider_error") {
				t.Fatalf("unexpected run ending %s: %s", event.EndReason, event.Error)
			}
			raw, err := json.Marshal(timing)
			if err != nil || bytes.Contains(raw, []byte("sensitive-observation")) {
				t.Fatal("unsafe timing payload")
			}
			check := func(s Snapshot) {
				t.Helper()
				count := 0
				for _, m := range s.Messages {
					if m.DiveTiming == nil {
						continue
					}
					if m.RunID != admission.Run || m.Role != "user" || m.Steering || !reflect.DeepEqual(timing, m.DiveTiming) {
						t.Fatalf("misplaced or mismatched timing: %+v", m.DiveTiming)
					}
					count++
				}
				if count != 1 {
					t.Fatalf("want timing on one initiating message, got %d", count)
				}
			}
			check(sess.hub.Snapshot())
			// The authenticated transcript endpoint reconstructs a Hub from JSONL.
			var reload struct {
				Snapshot Snapshot `json:"snapshot"`
			}
			computerRead(t, h.do("GET", "/api/sessions/"+sid+"/transcript", ""), 200, &reload)
			check(reload.Snapshot)
			waitFor(t, 3*time.Second, func() bool { return sess.hub.Subscribers() == 0 })
			h.mgr.evictAll()
			cold := h.session(sid)
			if cold == sess {
				t.Fatal("test did not reload the session")
			}
			check(cold.hub.Snapshot())
			model, err := json.Marshal(cold.agent.Messages())
			if err != nil || bytes.Contains(model, []byte("dive_timing")) {
				t.Fatal("timing in prompt")
			}
		})
	}
}

func TestDiveTimingNoUsageRetryStatsWrite(t *testing.T) {
	h := newHarness(t, scriptedTurns())
	s := h.session(h.createSession())
	msg := llm.UserText("unanswered")
	msg.RunID = "r"
	if err := s.store.Append(msg); err != nil {
		t.Fatal(err)
	}
	s.agent.SetMessages([]llm.Message{msg})
	s.persisted = 1
	s.pendingDiveTiming = &session.DiveTiming{RunID: "r", TotalMS: 99, Steps: []session.DiveStep{{Kind: "model", DurationMS: 92}}}
	restore := obstructTranscript(t, s.Path())
	defer restore()
	s.finish(nil)
	if s.pendingDiveTiming == nil {
		t.Fatal("failure discarded pending timing")
	}
	restore()
	s.finish(nil)
	s.finish(nil)
	reloaded, err := session.Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range reloaded.BranchRecords("") {
		if entry.Stats != nil && entry.Stats.DiveTiming != nil {
			count++
			if entry.Stats.Usage != nil || entry.Stats.DiveTiming.TotalMS != 99 {
				t.Fatal("incorrect standalone stats")
			}
		}
	}
	if count != 1 || s.pendingDiveTiming != nil {
		t.Fatal("expected exactly one persisted timing", count)
	}
}
