package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// The 11-28 conversation: an Agent with write and no edit retyped a 397-line
// app.py to change three places, the retype drifted into the model's own notes,
// and the result said only "Successfully wrote 16164 bytes".

func TestEditComesWithWrite(t *testing.T) {
	writeOnly := []string{"write", "web_service"}
	if !BuiltinSelected(&writeOnly, "edit") {
		t.Fatal("an Agent that may rewrite a file must be able to patch it")
	}
	if BuiltinSelected(&writeOnly, "bash") {
		t.Fatal("write brings edit and nothing else")
	}
	editOnly := []string{"edit"}
	if BuiltinSelected(&editOnly, "write") {
		t.Fatal("edit does not bring write: patching is not creating")
	}
	none := []string{}
	if BuiltinSelected(&none, "edit") {
		t.Fatal("an empty selection still grants no edit")
	}
	// The registry follows: a write-only selection registers edit.
	reg := New(Options{Cwd: t.TempDir(), Enabled: &writeOnly})
	if _, ok := reg.Get("edit"); !ok {
		t.Fatal("a write-only selection's registry has no edit tool")
	}
	if _, ok := reg.Get("bash"); ok {
		t.Fatal("a write-only selection's registry has bash")
	}
}

func TestSubagentSaysWhatEditChildrenCanDo(t *testing.T) {
	writeOnly := []string{"write"}
	noBash := (&Subagent{Enabled: &writeOnly}).Description()
	if strings.Contains(noBash, "run commands in your workspace") || strings.Contains(noBash, "needs edit or your own bash") {
		t.Fatalf("a parent without bash is told an edit child can run commands:\n%s", noBash)
	}
	if !strings.Contains(noBash, "cannot run commands") {
		t.Fatalf("a parent without bash is not told an edit child cannot run commands:\n%s", noBash)
	}
	all := (&Subagent{}).Description()
	if !strings.Contains(all, "can also write, edit and run commands in your workspace") {
		t.Fatalf("an Agent with every tool lost the edit paragraph:\n%s", all)
	}
}

func TestOverwriteTellsTheModelWhatChanged(t *testing.T) {
	old := strings.Repeat("line\n", 50) + "def log_message(self, *a):\n    pass\n" + strings.Repeat("tail\n", 50)
	next := strings.Replace(old, "def log_message(self, *a):\n    pass\n", "def log_message(self, fmt, *a):\n    print(fmt % a)\n", 1)
	dir := t.TempDir()
	write(t, dir, "app.txt", old)
	res, err := (&Write{Cwd: dir}).Execute(context.Background(), args(t, map[string]any{"path": "app.txt", "content": next}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"(was 102 lines, now 102: 2 added, 2 removed)", "Changed lines:", "+ 51 def log_message(self, fmt, *a):", "- 52     pass"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("receipt lacks %q:\n%s", want, res.Text)
		}
	}

	// A retype that went wrong: most of the file different.
	garbled := strings.Repeat("Let me think about what I can reliably do\n", 80)
	res, err = (&Write{Cwd: dir}).Execute(context.Background(), args(t, map[string]any{"path": "app.txt", "content": garbled}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "That replaced most of the file") || strings.Contains(res.Text, "Changed lines:") {
		t.Errorf("a wholesale change is not called out, or lists every line:\n%s", res.Text)
	}

	// The same content again changes nothing, and says so.
	res, err = (&Write{Cwd: dir}).Execute(context.Background(), args(t, map[string]any{"path": "app.txt", "content": garbled}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "nothing changed") {
		t.Errorf("an unchanged rewrite is not said to be one:\n%s", res.Text)
	}
}

func TestWriteAndEditSayWhenTheFileStopsParsing(t *testing.T) {
	dir := t.TempDir()
	w, e := &Write{Cwd: dir}, &Edit{Cwd: dir}

	res, err := w.Execute(context.Background(), args(t, map[string]any{"path": "conf.json", "content": "{\"a\": 1,\n \"b\": }\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "does not parse (JSON): line 2") {
		t.Errorf("a broken JSON file goes unremarked:\n%s", res.Text)
	}
	res, err = w.Execute(context.Background(), args(t, map[string]any{"path": "ok.json", "content": "{\"a\": 1}\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "parse") {
		t.Errorf("a good JSON file is remarked on:\n%s", res.Text)
	}

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 on this host: the Python check is skipped, as it is in the product")
	}
	good := "def f():\n    return 1\n"
	write(t, dir, "app.py", good)
	res, err = e.Execute(context.Background(), args(t, map[string]any{"path": "app.py", "edits": []map[string]any{{"oldText": "    return 1\n", "newText": "    return 1\n  Let me think about this\n"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "app.py no longer parses (Python 3.") || !strings.Contains(res.Text, "line 3") {
		t.Errorf("an edit that broke app.py goes unremarked:\n%s", res.Text)
	}
	// A file that did not parse before is not blamed on the change.
	res, err = e.Execute(context.Background(), args(t, map[string]any{"path": "app.py", "edits": []map[string]any{{"oldText": "return 1", "newText": "return 2"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "parse") {
		t.Errorf("an edit of an already broken file is blamed for it:\n%s", res.Text)
	}
	// A whole-file write that breaks it says so too, and one that mends it says nothing.
	res, err = w.Execute(context.Background(), args(t, map[string]any{"path": "app.py", "content": good}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "parse") {
		t.Errorf("a write that mended app.py is remarked on:\n%s", res.Text)
	}
	res, err = w.Execute(context.Background(), args(t, map[string]any{"path": "app.py", "content": good + "Section 1 (lines 1-22 + modifications):\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "no longer parses") {
		t.Errorf("a write that broke app.py goes unremarked:\n%s", res.Text)
	}
}
