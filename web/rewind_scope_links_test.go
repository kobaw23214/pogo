package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// A rewind without paths puts the conversation's folder back as a whole, the
// way the whole tree always went back: by git over the folder. What was left
// there since goes, whatever it is — a link leading out of the workspace, or
// to nothing out there, is taken away as a link and never followed; a
// directory made since goes with its files; a name git would quote is like
// any other; a file a later run's checkpoint took is taken too — and nothing
// outside the folder moves. Restored a path at a time, the link was followed,
// found to lead out, and the rewind failed with the folder half restored.
func TestFolderRewindTakesWhatWasLeftThereAway(t *testing.T) {
	for _, mode := range []string{"files", "both"} {
		t.Run(mode, func(t *testing.T) {
			h, _ := newStudioHarness(t, []llm.Response{
				rewindWrite("a.txt", "v2"), textTurn("done"),
				textTurn("second"),
			})
			agentA := createStudioAgent(t, h, "A", "简短回答。", "ready")
			agentB := createStudioAgent(t, h, "B", "简短回答。", "ready")
			sid := startStudioConversation(t, h, agentA.ID)
			sess := h.session(sid)
			folderA := sess.cwd
			folderB := h.session(startStudioConversation(t, h, agentB.ID)).cwd
			outside := t.TempDir() // another account's tree, as far as this one knows
			rewindPut(t, filepath.Join(folderA, "a.txt"), "v1")
			rewindPut(t, filepath.Join(folderB, "keep.txt"), "B's")
			rewindPut(t, filepath.Join(outside, "secret.txt"), "outside")
			h.setPolicy(sid, ModeAuto, 0)
			rewindRun(t, h, sid, "first")
			// Made after the first point, and taken by the second run's checkpoint.
			rewindPut(t, filepath.Join(folderA, "later.txt"), "later")
			rewindRun(t, h, sid, "second")

			// Left in A's folder since.
			if err := os.Symlink(outside, filepath.Join(folderA, "zz-out")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "missing.txt"), filepath.Join(folderA, "zz-dangling")); err != nil {
				t.Fatal(err)
			}
			rewindPut(t, filepath.Join(folderA, "newdir", "deep", "n.txt"), "new")
			rewindPut(t, filepath.Join(folderA, `q"uote.txt`), "quoted")
			rewindPut(t, filepath.Join(folderA, "tab\there.txt"), "tab")
			// Outside the checkpoints by design, and kept by a rewind: an
			// attachment a withdrawn message rides back to the composer with.
			rewindPut(t, filepath.Join(folderA, ".pogo", "uploads", "u.txt"), "attached")
			rewindPut(t, filepath.Join(folderA, "node_modules", "m.js"), "dep")
			// And elsewhere: another Agent's folder, a folder whose name starts
			// with A's.
			rewindPut(t, filepath.Join(folderB, "keep.txt"), "B changed")
			rewindPut(t, filepath.Join(folderB, "b-new.txt"), "B made")
			rewindPut(t, folderA+"x/new.txt", "prefix")

			first := ""
			for _, m := range sess.Hub().Snapshot().Messages {
				if m.Role == "user" {
					first = m.ID
					break
				}
			}
			h.post("/api/sessions/"+sid+"/control",
				fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":%q}`, first, mode), http.StatusOK)

			if got := rewindRead(filepath.Join(folderA, "a.txt")); got != "v1" {
				t.Errorf("a.txt = %q, want v1", got)
			}
			for _, name := range []string{"later.txt", "zz-out", "zz-dangling", "newdir", `q"uote.txt`, "tab\there.txt"} {
				if _, err := os.Lstat(filepath.Join(folderA, name)); !os.IsNotExist(err) {
					t.Errorf("%s is still in the folder (%v)", name, err)
				}
			}
			if got := rewindRead(filepath.Join(outside, "secret.txt")); got != "outside" {
				t.Errorf("what the link led to: %q", got)
			}
			if _, err := os.Lstat(filepath.Join(outside, "missing.txt")); !os.IsNotExist(err) {
				t.Errorf("the dangling link's target was made outside (%v)", err)
			}
			for path, want := range map[string]string{
				filepath.Join(folderB, "keep.txt"):  "B changed",
				filepath.Join(folderB, "b-new.txt"): "B made",
				folderA + "x/new.txt":               "prefix",
			} {
				if got := rewindRead(path); got != want {
					t.Errorf("%s = %q, want %q: outside the folder", path, got, want)
				}
			}
			for path, want := range map[string]string{
				filepath.Join(folderA, ".pogo", "uploads", "u.txt"): "attached",
				filepath.Join(folderA, "node_modules", "m.js"):      "dep",
			} {
				if got := rewindRead(path); got != want {
					t.Errorf("%s = %q, want %q: outside the checkpoints, kept", path, got, want)
				}
			}
			if mode == "both" {
				if n := len(sess.Hub().Snapshot().Messages); n != 0 {
					t.Errorf("messages after going back to the first = %d, want 0", n)
				}
			}
		})
	}
}

// The folder itself stays. A new Agent's folder held nothing at its first
// checkpoint, so git knows nothing in it: taking back what the first run made
// leaves it empty, and git takes away a directory it emptied or never knew.
// It is where the conversation works; the next run must find it there.
func TestFolderRewindKeepsTheFolder(t *testing.T) {
	h, _ := newStudioHarness(t, []llm.Response{
		rewindWrite("made.txt", "made"), textTurn("done"),
		rewindWrite("again.txt", "again"), textTurn("done"),
	})
	agent := createStudioAgent(t, h, "A", "简短回答。", "ready")
	sid := startStudioConversation(t, h, agent.ID)
	sess := h.session(sid)
	folder := sess.cwd
	h.setPolicy(sid, ModeAuto, 0)
	rewindRun(t, h, sid, "first")
	if got := rewindRead(filepath.Join(folder, "made.txt")); got != "made" {
		t.Fatalf("made.txt after the run = %q", got)
	}
	u := sess.Hub().Snapshot().Messages[0].ID
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"rewind","message_id":%q,"mode":"files"}`, u), http.StatusOK)
	if _, err := os.Lstat(filepath.Join(folder, "made.txt")); !os.IsNotExist(err) {
		t.Errorf("made.txt is still there (%v)", err)
	}
	if fi, err := os.Lstat(folder); err != nil || !fi.IsDir() {
		t.Fatalf("the conversation's folder after the rewind: %v", err)
	}
	rewindRun(t, h, sid, "again")
	if got := rewindRead(filepath.Join(folder, "again.txt")); got != "again" {
		t.Errorf("the next run's file = %q", got)
	}
}

func rewindWrite(path, content string) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockToolUse, ID: "w_" + path + content, Name: "write",
				Input: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":%q}`, path, content))},
		}},
		StopReason: llm.StopToolUse,
	}
}

func rewindPut(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rewindRead(path string) string {
	got, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "(none)"
	}
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(got)
}

func rewindRun(t *testing.T, h *harness, sid, prompt string) {
	t.Helper()
	s := h.start(sid, prompt)
	s.wait(t, EvRunEnd)
	s.close()
}
