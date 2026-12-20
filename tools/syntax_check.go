package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/diff"
)

// A file a write or an edit has just changed, checked the way a person would
// look at it before running it: does it still parse? Models that retype a long
// file drift into their own notes half way through (11-28: "Let me think about
// what I can reliably do:" in the middle of an app.py, reported as "Successfully
// wrote 16164 bytes"). Said in the result, the model sees it at once instead of
// when the service fails to start.
//
// Only what can be checked without running anything: JSON by encoding/json,
// Python by the host's python3 compiling it to a syntax tree (ast.parse never
// executes the code; -I keeps the working directory and PYTHON* settings out of
// it). No python3, or one that does not answer in time, is no check at all.

// syntaxCheckTimeout bounds one python3 run; a check that cannot finish says nothing.
const syntaxCheckTimeout = 3 * time.Second

// maxSyntaxCheckBytes skips files too large to be worth a synchronous check.
const maxSyntaxCheckBytes = 2 << 20

const pythonSyntaxScript = `import ast, sys
try:
    ast.parse(sys.stdin.buffer.read(), sys.argv[1])
except SyntaxError as e:
    print(f"line {e.lineno}: {e.msg}")
    sys.exit(3)
except (ValueError, MemoryError, RecursionError) as e:
    sys.exit(4)
`

var (
	pythonOnce    sync.Once
	pythonPath    string
	pythonVersion string
)

// hostPython finds python3 once; "" when this host has none that answers.
var hostPython = func() (string, string) {
	pythonOnce.Do(func() {
		path, err := exec.LookPath("python3")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), syntaxCheckTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "-I", "-c", "import sys; print('%d.%d' % sys.version_info[:2])")
		cmd.Dir = "/"
		out, err := cmd.Output()
		if err != nil {
			return
		}
		pythonPath, pythonVersion = path, strings.TrimSpace(string(out))
	})
	return pythonPath, pythonVersion
}

// syntaxLanguage names the language a path's extension says, "" for one not checked.
func syntaxLanguage(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".py", ".pyw":
		return "Python"
	case ".json":
		return "JSON"
	}
	return ""
}

// syntaxProblem says why text does not parse as lang ("" when it does, or when
// it cannot be told). The language is named with its checker's version when
// that can matter (Python grows syntax).
func syntaxProblem(ctx context.Context, lang, name string, text []byte) (problem, checker string) {
	if len(text) > maxSyntaxCheckBytes {
		return "", ""
	}
	switch lang {
	case "JSON":
		var v any
		if err := json.Unmarshal(text, &v); err != nil {
			var syntax *json.SyntaxError
			if errors.As(err, &syntax) {
				line := bytes.Count(text[:min(int(syntax.Offset), len(text))], []byte("\n")) + 1
				return fmt.Sprintf("line %d: %s", line, syntax.Error()), "JSON"
			}
			return err.Error(), "JSON"
		}
		return "", "JSON"
	case "Python":
		path, version := hostPython()
		if path == "" {
			return "", ""
		}
		ctx, cancel := context.WithTimeout(ctx, syntaxCheckTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "-I", "-B", "-c", pythonSyntaxScript, filepath.Base(name))
		cmd.Dir = "/"
		cmd.Stdin = bytes.NewReader(text)
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		checker = "Python " + version
		if err == nil {
			return "", checker
		}
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 3 {
			return strings.TrimSpace(out.String()), checker
		}
		return "", ""
	}
	return "", ""
}

// syntaxNote is the line a write or an edit adds when the file it left does
// not parse: "" when it parses, when its language is not checked, or when the
// file did not parse before the change either (the change did not break it, and
// a checker older than the file's syntax would otherwise cry wolf on every
// edit). before is nil for a file the call created.
func syntaxNote(ctx context.Context, path string, before, after []byte) string {
	lang := syntaxLanguage(path)
	if lang == "" {
		return ""
	}
	problem, checker := syntaxProblem(ctx, lang, path, after)
	if problem == "" {
		return ""
	}
	if before != nil {
		if was, _ := syntaxProblem(ctx, lang, path, before); was != "" {
			return ""
		}
		return fmt.Sprintf("\nWarning: %s no longer parses (%s): %s. It parsed before this change; fix it before running it.", path, checker, problem)
	}
	return fmt.Sprintf("\nWarning: %s does not parse (%s): %s. Fix it before running it.", path, checker, problem)
}

// overwriteSummary is what a write that replaced a file tells the model about
// the change: the counts always, the changed lines themselves when there are
// few (so a three-line change can be confirmed without reading the file back),
// and a word when most of the file changed, which is what a garbled retype
// looks like from here.
func overwriteSummary(old, next string) string {
	oldLines, newLines := lineCount(old), lineCount(next)
	added, removed := diff.Stat(old, next)
	if added == 0 && removed == 0 {
		return " (the file already had this content; nothing changed)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, " (was %d lines, now %d: %d added, %d removed)", oldLines, newLines, added, removed)
	if added+removed <= maxSummaryChangedLines {
		if body, _ := diff.Display(old, next, 1); body != "" && len(body) <= maxSummaryDiffBytes {
			b.WriteString(". Changed lines:\n")
			b.WriteString(body)
		}
	} else if oldLines >= 40 && removed*2 >= oldLines {
		b.WriteString(". That replaced most of the file: if you meant to change part of it, read it back to check it and use edit for such changes.")
	}
	return b.String()
}

const (
	maxSummaryChangedLines = 24
	maxSummaryDiffBytes    = 2048
)

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}
