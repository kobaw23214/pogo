package tools

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"unicode/utf8"

	"github.com/yosukeno/pogo/diff"
)

type Write struct {
	Cwd string
	// Roots are additional directories this tool may write to, for the agent's memory
	// notes. Empty for every other caller, which is what keeps skill bundles and the
	// rest of the filesystem out of reach. See Options.WriteRoots.
	Roots      []string
	FileAccess *FileAccess
	// Journal, when non-nil, snapshots each file's pre-image on first change.
	Journal            Journal
	ProtectionManifest string
	// handles: work beneath directory handles (file_ops.go). Set by New.
	handles bool
}

type writeArgs struct {
	Path    string `json:"path" required:"true" description:"File inside the working directory or a granted writable root"`
	Content string `json:"content" required:"true" description:"File contents"`
}

// writeWorkspaceGuidance is in write's declaration and its refusals, and so in
// every conversation that has write, bash or no bash. It used to begin
// "Scripts you run with bash", which told an Agent without bash that it had
// one: on server 24 (12-04) such an Agent's model called bash to make a folder
// before a write (tools/missing_tool.go). Where scripts go and why holds
// without naming the tool that runs them.
const writeWorkspaceGuidance = "Keep scripts in the workspace (e.g. .verify/run-tests.js): /tmp is outside write's scope."

func (*Write) Name() string { return "write" }

func (*Write) Description() string {
	return "Create or replace a whole file, creating missing directories. To change part of a file " +
		"use edit: retyping a long file is slow and easy to garble. Stream path before content." + literalPathNote + " " + writeWorkspaceGuidance
}

// ExecutionMode is Parallel; concurrent writes to the same file are made safe by
// the per-path lock rather than by serializing the whole batch.
func (*Write) ExecutionMode() ExecutionMode { return Parallel }

func (*Write) InputSchema() map[string]any {
	// path before content, and the order is load-bearing: models tend to emit
	// arguments in the schema's property order, and the streaming preview names
	// the file from the first fragments only when the path arrives ahead of
	// the content.
	return objectOrdered([]string{"path", "content"}, orderedProps{
		{"path", prop("string", "File inside the working directory or a granted writable root")},
		{"content", prop("string", "File contents")},
	})
}

// Schema returns the JSON schema for write tool using reflection.
func (*Write) Schema() map[string]any {
	return GenerateSchema(reflect.TypeOf(writeArgs{}))
}

func (t *Write) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a writeArgs
	if err := unmarshal(raw, &a); err != nil {
		return Result{}, err
	}
	roots, err := fileAccessRoots(t.Cwd, t.Roots, t.FileAccess)
	if err != nil {
		return Result{}, err
	}
	path, err := resolveWithRootLabel(t.Cwd, a.Path, "writable roots", roots...)
	if err != nil {
		if a.Path == "" {
			return Result{}, err
		}
		return Result{}, fmt.Errorf("%w. %s", err, writeWorkspaceGuidance)
	}
	ops := fileOpsFor(t.handles, t.Cwd, roots, t.FileAccess)
	defer ops.Close()

	// The read-then-write below is only atomic with respect to other tool calls
	// while this lock is held. The syntax check after it runs outside the lock:
	// it may take a moment and needs nothing but the two texts.
	var before []byte
	res, err := withFileLock(path, func() (Result, error) {
		if err := checkManagedDocumentMutation(path, t.ProtectionManifest); err != nil {
			return Result{}, err
		}
		// Read the previous content before overwriting so the UI can show what
		// changed. A failure here must not block the write: an unreadable file is
		// still a writable one, we just lose the diff.
		previous, readErr := ops.ReadFile(path)
		created := readErr != nil

		// Snapshot the pre-image before MkdirAll can change anything. When the
		// read failed for a reason other than absence (permissions), the journal
		// records an empty base — wrong but harmlessly so, and rare.
		if t.Journal != nil {
			t.Journal.BeforeChange(path, previous, !created)
		}

		if err := ops.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return Result{}, err
		}
		if err := checkManagedDocumentMutation(path, t.ProtectionManifest); err != nil {
			return Result{}, err
		}
		if err := ops.WriteFile(path, []byte(a.Content), 0o644); err != nil {
			return Result{}, err
		}

		details := WriteDetails{Path: a.Path, Bytes: len(a.Content), Created: created}
		details.AfterBlob = contentBlob([]byte(a.Content))
		if readErr == nil {
			details.BeforeBlob = contentBlob(previous)
		} else if errors.Is(readErr, os.ErrNotExist) {
			details.BeforeBlob = absentBlob
		}
		text := fmt.Sprintf("Successfully wrote %d bytes to %s", len(a.Content), path)
		if created {
			// Nothing to diff against, but the stats still describe the
			// change: every line of a created file is an addition.
			details.Added, details.Removed = diff.Stat("", a.Content)
		} else {
			old := string(previous)
			body, _ := diff.Display(old, a.Content, diff.DefaultContext)
			patch := diff.Unified(a.Path, old, a.Content, diff.DefaultContext)
			details.Diff, details.Patch, details.TooBig = capDetailsDiff(body, patch)
			details.Added, details.Removed = diff.Stat(old, a.Content)
			// What the write replaced, in numbers and, when few, the lines
			// themselves: the model meant some change, and a receipt of bytes
			// cannot tell it whether this was that change (11-28).
			text += overwriteSummary(old, a.Content)
			before = previous
		}
		return Result{Text: text, Details: details}, nil
	})
	if err != nil {
		return res, err
	}
	res.Text += syntaxNote(ctx, path, before, []byte(a.Content))
	return res, nil
}

// The shadow store compares these Git blob IDs with its captured bytes. These
// private receipts identify actual successful writes even in a shared folder.
const absentBlob = "0000000000000000000000000000000000000000"

func contentBlob(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Preimager is a file tool that can say what a call on a path would replace,
// before the call: the page shows a write's arguments, while they arrive, as
// a change to the file instead of a new file typed out from the top.
type Preimager interface {
	Preimage(path string, limit int) (string, bool)
}

// Preimage is the text a write of path would replace, read the way Execute
// reads it (the same roots, the same handles, the same refusals), or false for
// a path the write would refuse, a file that is not there, one over limit
// bytes, or one that is not text. It only reads.
func (t *Write) Preimage(rel string, limit int) (string, bool) {
	roots, err := fileAccessRoots(t.Cwd, t.Roots, t.FileAccess)
	if err != nil {
		return "", false
	}
	path, err := resolveWithRootLabel(t.Cwd, rel, "writable roots", roots...)
	if err != nil || checkManagedDocumentMutation(path, t.ProtectionManifest) != nil {
		return "", false
	}
	ops := fileOpsFor(t.handles, t.Cwd, roots, t.FileAccess)
	defer ops.Close()
	info, err := ops.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return "", false
	}
	data, err := ops.ReadFile(path)
	if err != nil || len(data) > limit || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false
	}
	return string(data), true
}
