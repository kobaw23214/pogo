package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

// The 11-28 conversation: a write replacing a 397-line app.py to change three
// places was drawn as 406 new lines typing in for half a minute ("+406"), three
// times over. A write that replaces a file now arrives as the change to it.

func appLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	return lines
}

// jsonFragment is text as it sits inside the JSON string of a write's content.
func jsonFragment(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// waitBase waits for the read the hub makes away from its lock.
func waitBase(t *testing.T, h *Hub, callID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		for _, inc := range h.live.Incoming {
			if inc.CallID == callID && inc.base != nil {
				h.mu.Unlock()
				return
			}
		}
		h.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the file the write replaces was never read")
}

func TestAWriteReplacingAFileArrivesAsTheChangeToIt(t *testing.T) {
	old := appLines(100)
	h := NewHub()
	asked := []string{}
	h.SetPreimage(func(path string) (string, bool) {
		asked = append(asked, path)
		return strings.Join(old, "\n") + "\n", true
	})
	_, ch, cancel := h.Subscribe(h.Seq())
	defer cancel()
	h.Publish(Event{Type: EvRunStart, RunID: "r1"})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Name: "write", TS: 1})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `{"path":"ioc-site/app`, TS: 2})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `.py","content":"`, TS: 3})
	waitBase(t, h, "w1")
	if len(asked) != 1 || asked[0] != "ioc-site/app.py" {
		t.Fatalf("asked for %q, want the whole path once", asked)
	}

	typed := append(append(append([]string{}, old[:49]...), "    def log_message(self, fmt, *a):"), old[50:70]...)
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: jsonFragment(strings.Join(typed, "\n") + "\n"), TS: 1000})

	var preview *WritePreview
	var added, removed int
	drain := time.After(time.Second)
	for preview == nil {
		select {
		case e := <-ch:
			if e.Type == EvToolArgs && e.WritePreview != nil {
				preview, added, removed = e.WritePreview, *e.PreviewAdded, *e.PreviewRemoved
			}
		case <-drain:
			t.Fatal("no tool_args carried a write preview")
		}
	}
	if preview.Base != 100 || preview.Reached != 70 || preview.Over {
		t.Errorf("preview = %+v, want 70 of 100 lines reached", preview)
	}
	if added != 1 || removed != 1 {
		t.Errorf("counts = +%d -%d, want the one replaced line, not +70", added, removed)
	}
	if !strings.Contains(preview.Diff, "- 50 line 50") || !strings.Contains(preview.Diff, "+ 50     def log_message(self, fmt, *a):") {
		t.Errorf("diff lacks the change:\n%s", preview.Diff)
	}
	if strings.Contains(preview.Diff, "line 90") {
		t.Errorf("old lines not reached yet are in the diff:\n%s", preview.Diff)
	}

	// A reconnecting page gets it from the snapshot.
	snap := h.Snapshot()
	if len(snap.Live.Incoming) != 1 || snap.Live.Incoming[0].WritePreview == nil || snap.Live.Incoming[0].WritePreview.Diff != preview.Diff {
		t.Fatalf("snapshot lacks the preview: %+v", snap.Live.Incoming)
	}
	encoded, _ := json.Marshal(snap.Live.Incoming[0])
	if strings.Contains(string(encoded), "line 1\\nline 2") {
		t.Fatal("the file's own text went into the snapshot")
	}
}

func TestANewFileStillTypesIn(t *testing.T) {
	h := NewHub()
	h.SetPreimage(func(string) (string, bool) { return "", false })
	h.Publish(Event{Type: EvRunStart, RunID: "r1"})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Name: "write", TS: 1})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `{"path":"new.py","content":"a\nb\n`, TS: 2})
	time.Sleep(20 * time.Millisecond)
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `c\n`, TS: 2000})
	snap := h.Snapshot()
	if inc := snap.Live.Incoming[0]; inc.WritePreview != nil || inc.PreviewAdded != 3 {
		t.Fatalf("a new file: preview %+v, +%d", inc.WritePreview, inc.PreviewAdded)
	}
}

func TestThePreviewReadsOnlyWhatTheWriteCouldReplace(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("key\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	reg := tools.New(tools.Options{Cwd: dir})
	tool, ok := reg.Get("write")
	if !ok {
		t.Fatal("no write tool")
	}
	reader := tool.(tools.Preimager)
	if text, ok := reader.Preimage("app.py", 1<<20); !ok || text != "print(1)\n" {
		t.Fatalf("app.py = %q, %v", text, ok)
	}
	for _, path := range []string{filepath.Join(outside, "secret.txt"), "../" + filepath.Base(outside) + "/secret.txt", "link.txt", "blob.bin", "missing.py"} {
		if text, ok := reader.Preimage(path, 1<<20); ok {
			t.Errorf("%s read for a preview: %q", path, text)
		}
	}
	if _, ok := reader.Preimage("app.py", 4); ok {
		t.Error("a file over the limit was read")
	}
	// And the write itself agrees about the link: what the preview refuses,
	// the write refuses or replaces without reading through it.
	_, _ = tool.Execute(context.Background(), json.RawMessage(`{"path":"app.py","content":"print(2)\n"}`))
}

func TestAPathThatComesLateIsNotWaitedForInAGrowingText(t *testing.T) {
	h := NewHub()
	reads := 0
	h.SetPreimage(func(string) (string, bool) { reads++; return "x\n", true })
	h.Publish(Event{Type: EvRunStart, RunID: "r1"})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Name: "write", TS: 1})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `{"content":"` + strings.Repeat("a", maxWriteBasePathBytes+10), TS: 2})
	h.Publish(Event{Type: EvToolArgs, CallID: "w1", Text: `","path":"late.py"}`, TS: 3})
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock()
	asked := h.live.Incoming[0].baseAsked
	h.mu.Unlock()
	if !asked || reads != 0 {
		t.Fatalf("baseAsked=%v reads=%d: a path after the first %d bytes was still looked for", asked, reads, maxWriteBasePathBytes)
	}
}
