package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// read says what the nothing was. An empty file used to come back as an empty
// string, which is no answer: the model could not tell an empty file from a
// read that had gone wrong, and a provider that requires a tool message to
// have content refused the request that carried it (llm/empty_content_test.go).
//
// The text stays empty — nothing was read, so there is nothing to quote or to
// cite — and the sentence travels beside it (Result.Empty).
func TestReadSaysWhenThereIsNothingToShow(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"__init__.py": "", "blank.txt": "\n\n", "tail.txt": "a\n\n\n", "other.txt": "hello\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool, ok := New(Options{Cwd: dir}).Get("read")
	if !ok {
		t.Fatal("no read tool")
	}
	read := func(args map[string]any) Result {
		t.Helper()
		raw, _ := json.Marshal(args)
		res, err := tool.Execute(context.Background(), raw)
		if err != nil {
			t.Fatalf("read %v: %v", args, err)
		}
		return res
	}

	for _, args := range []map[string]any{{"path": "__init__.py"}, {"paths": []string{"__init__.py"}}} {
		res := read(args)
		if res.Text != "" {
			t.Errorf("read %v: text %q; an empty file has no text", args, res.Text)
		}
		if !strings.Contains(res.Empty, "empty") || !strings.Contains(res.Empty, "0 bytes") {
			t.Errorf("read %v says %q; want it to say the file is empty, 0 bytes", args, res.Empty)
		}
	}

	blank := read(map[string]any{"path": "blank.txt"})
	if strings.TrimSpace(blank.Text) != "" {
		t.Errorf("a file of blank lines came back as %q", blank.Text)
	}
	if !strings.Contains(blank.Empty, "blank") || strings.Contains(blank.Empty, "0 bytes") {
		t.Errorf("a file of blank lines is described as %q; want it told apart from an empty file", blank.Empty)
	}

	tail := read(map[string]any{"path": "tail.txt", "offset": 2})
	if strings.TrimSpace(tail.Text) != "" || !strings.Contains(tail.Empty, "blank") || !strings.Contains(tail.Empty, "2") {
		t.Errorf("blank lines at the end of a file: text %q, said %q; want the range named as blank", tail.Text, tail.Empty)
	}

	// Where there is something to show, nothing is added.
	if res := read(map[string]any{"path": "other.txt"}); res.Text != "hello\n" || res.Empty != "" {
		t.Errorf("an ordinary file: text %q, said %q", res.Text, res.Empty)
	}
	if res := read(map[string]any{"path": "tail.txt", "offset": 2, "limit": 1}); strings.TrimSpace(res.Text) == "" || res.Empty != "" {
		t.Errorf("a range with more to come: text %q, said %q; its own note is the text", res.Text, res.Empty)
	}

	// Several files at once: the empty one's section says so, so that it does
	// not read as a section that failed to load.
	many := read(map[string]any{"paths": []string{"__init__.py", "other.txt"}})
	head, rest, found := strings.Cut(many.Text, "==> __init__.py <==")
	_ = head
	section, _, _ := strings.Cut(rest, "==> other.txt <==")
	if !found || !strings.Contains(section, "empty") || !strings.Contains(section, "0 bytes") {
		t.Errorf("the empty file's section in a read of several files is %q; want it to say the file is empty", section)
	}
	if !strings.Contains(many.Text, "hello") || many.Empty != "" {
		t.Errorf("a read of several files: %q, said %q", many.Text, many.Empty)
	}
}

// Every built-in that can come up with nothing says so in words. bash, grep,
// find, ls and the tools Skills declare always did; read was the one that
// returned an empty string. Held together here so that the next tool with a
// "nothing" case is measured against the same line: text with something in
// it, or a sentence in Result.Empty.
func TestBuiltinsSayWhenThereIsNothing(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "emptydir"), 0o700); err != nil {
		t.Fatal(err)
	}
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "quiet", `{"tools":[{"name":"hush","description":"Print nothing.",
  "inputSchema":{"type":"object","properties":{}},"x-pogo-exec":{"argv":["true"]}}]}`)})
	if len(diags) != 0 || len(loaded) != 1 {
		t.Fatalf("load: %v %v", loaded, diags)
	}
	r := New(Options{Cwd: dir, Synth: loaded})
	for _, c := range []struct {
		tool string
		args map[string]any
		what string
	}{
		{"read", map[string]any{"path": "empty.txt"}, "an empty file"},
		{"bash", map[string]any{"command": "true"}, "a command that prints nothing"},
		{"grep", map[string]any{"pattern": "no-such-text-anywhere"}, "a search with no match"},
		{"find", map[string]any{"pattern": "*.nomatch"}, "a search for files with no match"},
		{"ls", map[string]any{"path": "emptydir"}, "an empty directory"},
		{"hush", map[string]any{}, "a declared tool that prints nothing"},
	} {
		tool, ok := r.Get(c.tool)
		if !ok {
			t.Fatalf("no %s tool", c.tool)
		}
		raw, _ := json.Marshal(c.args)
		res, err := tool.Execute(context.Background(), raw)
		if err != nil {
			t.Errorf("%s (%s): %v", c.tool, c.what, err)
			continue
		}
		res = r.PrepareResult(context.Background(), c.tool, res, nil)
		if strings.TrimSpace(res.Text) == "" && strings.TrimSpace(res.Empty) == "" {
			t.Errorf("%s says nothing at all for %s: text %q, sentence %q", c.tool, c.what, res.Text, res.Empty)
		}
	}
}
