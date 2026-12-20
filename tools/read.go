package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"syscall"

	"github.com/yosukeno/pogo/skillobserve"
)

type Read struct {
	Cwd string
	// Roots are extra directories this tool may read outside Cwd, already
	// canonical. See tools.CanonicalRoots.
	Roots       []string
	FileAccess  *FileAccess
	Attachments AttachmentReader
	// handles: work beneath directory handles (file_ops.go). Set by New.
	handles bool

	// skillReads maps the canonical path of each registered skill's
	// SKILL.md to its trusted identity, injected by whoever loaded the
	// skills. Only a read that resolves onto one of these exact files is a
	// skill load; every other file reads without observation. Nil in
	// contexts with no skill telemetry, which behaves exactly as before.
	skillReads map[string]skillobserve.Identity

	// ops is one execution's way to the files, set on Execute's own copy.
	ops fileOps
}

// fileOps is the execution's, or by path for a caller that has none.
func (t *Read) fileOps() fileOps {
	if t.ops != nil {
		return t.ops
	}
	return pathOps{}
}

type readArgs struct {
	AttachmentID string   `json:"attachment_id,omitempty" description:"Text attachment ID from this conversation, used alone instead of path or paths"`
	Path         string   `json:"path,omitempty" description:"File or ZIP member, preferably relative to cwd, e.g. docs.zip/dir/note.txt"`
	Paths        []string `json:"paths,omitempty" description:"Multiple files, preferably relative to cwd, exclusive with path"`
	// Offset and Limit describe a position in one file, so they pair with path
	// only. See readArgs.targets for why using them with paths is refused rather
	// than applied to each.
	Offset int `json:"offset,omitempty" description:"First line (1-based, single file only)"`
	Limit  int `json:"limit,omitempty" description:"Maximum lines (single file only)"`
}

func (*Read) Name() string { return "read" }

func (t *Read) Description() string {
	note := ""
	if t.Attachments != nil {
		note = " For a text attachment use attachment_id alone, or its exact relative path without any prefix."
	}
	return fmt.Sprintf("Read text up to %d lines or %dKB. Batch files with paths to share that budget. "+
		"For a large file page with offset/limit until complete. "+
		"A directory or ZIP lists its entries as ls does. Read a text member directly with path=docs.zip/dir/note.txt, including nested ZIPs. No extraction is needed.", MaxLines, MaxBytes/1024) + literalPathNote + note
}

// ExecutionMode is Parallel, and read is the tool that makes parallelism worth
// having: a model opening five files to understand a change is the common case,
// and it is pure I/O.
//
// Parallel with a caveat that took a while to notice: read-only is not the same as
// safe beside a sibling. A concurrent write or edit to the same file can be
// observed mid-truncation, so Execute takes the per-path lock. See the note there.
func (*Read) ExecutionMode() ExecutionMode { return Parallel }

// InputSchema declares no required property, which is a deliberate loss.
//
// A schema demanding any one of path, paths or attachment_id would need
// oneOf, which some providers reject. ValidateArgs enforces exclusivity.
func (t *Read) InputSchema() map[string]any {
	props := map[string]any{
		"path": prop("string", "File or ZIP member, preferably relative to cwd, e.g. docs.zip/dir/note.txt"),
		"paths": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Multiple files, preferably relative to cwd, exclusive with path",
		},
		"offset": prop("number", "First line (1-based, single file only)"),
		"limit":  prop("number", "Maximum lines (single file only)"),
	}
	if t.Attachments != nil {
		props["attachment_id"] = prop("string", "Text attachment ID from this conversation, used alone instead of path or paths")
	}
	return object(nil, props)
}

// Schema returns the JSON schema for read tool using reflection.
func (t *Read) Schema() map[string]any {
	schema := GenerateSchema(reflect.TypeOf(readArgs{}))
	if t.Attachments == nil {
		delete(schema["properties"].(map[string]any), "attachment_id")
	}
	return schema
}

// ValidateArgs takes over because selecting exactly one target is not something
// the schema can state portably; see InputSchema for why oneOf was not used.
//
// The ordinary schema check runs first, so every message the model already got for a
// wrong type, a bad enum or an unrecognised field is unchanged and only the one-of
// rule is added on top. missingFieldProblem is reused rather than reworded, because
// the real cost of dropping path from the required list was losing its hint: a call
// that sends file_path has to be told which name this tool uses, or it guesses.
//
// Presence is read off the raw JSON keys rather than off an unmarshalled readArgs,
// and that is not a stylistic choice: encoding/json matches field names
// case-insensitively, so `{"Path":"a.go"}` populates readArgs.Path and a struct-based
// check would call the call well-formed. The whole point of this stage is to tell the
// model that this tool spells it "path", so the check has to be as case-sensitive as
// the schema it is enforcing. Verified by the Path case in
// TestAMisspelledFieldIsPointedOut, which this got wrong first time round.
func (t *Read) ValidateArgs(raw json.RawMessage) error {
	schema := t.Schema()
	if err := validateAgainst(schema, raw, ""); err != nil {
		return err
	}
	fields, err := objectFields(raw)
	if err != nil {
		return err
	}
	// Null counts as absent, matching how the generic required check reads it: a
	// field explicitly set to null was not supplied.
	present := func(name string) bool {
		v, ok := fields[name]
		return ok && jsonKind(v) != "null"
	}
	if present("attachment_id") {
		if present("path") || present("paths") || t.Attachments == nil || string(fields["attachment_id"]) == `""` {
			return errors.New("use one non-empty attachment_id without path or paths")
		}
		return nil
	}
	switch hasPath, hasPaths := present("path"), present("paths"); {
	case hasPath && hasPaths:
		return fmt.Errorf(`give either "path" or "paths", not both. Expected: %s`, describeFields(schema))
	case !hasPath && !hasPaths:
		props, _ := schema["properties"].(map[string]any)
		return fmt.Errorf("%s. Expected: %s",
			missingFieldProblem("path", "path", fields, props), describeFields(schema))
	}
	return nil
}

// targets resolves the one-or-many argument into the list of files to read, or says
// why it cannot.
//
// Duplicates are dropped, keeping first position. A repeated path would otherwise be
// read twice and charged twice against a budget the other files are sharing, and the
// second copy tells the model nothing the first did not.
//
// offset and limit with paths is refused rather than applied to every file. Applying
// them would mean "line 40 onward in each of these five files", which is a question
// nobody asks; and silently ignoring them would answer a different question than the
// one that was asked, which is worse than a refusal that names the fix.
func (a readArgs) targets() ([]string, error) {
	switch {
	case a.Path != "" && len(a.Paths) > 0:
		return nil, fmt.Errorf("give either path or paths, not both: path=%q and %d paths were set. "+
			"Use paths alone to read several files in one call", a.Path, len(a.Paths))
	case a.Path == "" && len(a.Paths) == 0:
		return nil, fmt.Errorf("path is required — or paths, to read several files in one call")
	case a.Path != "":
		return []string{a.Path}, nil
	case a.Offset > 0 || a.Limit > 0:
		return nil, fmt.Errorf("offset and limit describe a position in one file and cannot be used with paths. "+
			"Read that file on its own with path, or drop offset/limit to read all %d whole", len(a.Paths))
	}
	seen := make(map[string]bool, len(a.Paths))
	out := make([]string, 0, len(a.Paths))
	for _, p := range a.Paths {
		if p == "" {
			return nil, fmt.Errorf("paths contains an empty string")
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

var errAttachmentChanged = errors.New("attachment content changed after it was sent. Ask for a fresh upload before continuing")

// Use the same directory and text rendering for archives, disk files and batches.
func (t *Read) readTarget(ctx context.Context, name string, verify func([32]byte) bool) (string, *dirListing, error) {
	view, err := lookupZIP(ctx, t.fileOps(), t.Cwd, t.Roots, name, DefaultLsLimit, false, verify)
	if err != nil {
		return "", nil, err
	}
	if view != nil {
		return view.text, view.dir, nil
	}
	data, err := t.readOneCtx(ctx, name)
	if err != nil {
		if dir, ok := t.directoryAfter(err, name); ok && verify == nil {
			l, e := listDir(t.fileOps(), dir, DefaultLsLimit)
			if e == nil {
				l.describeWorkspace(t.fileOps(), t.Cwd, dir, t.FileAccess)
			}
			return "", &l, e
		}
		return "", nil, suggestZIP(t.fileOps(), t.Cwd, t.Roots, name, err)
	}
	if verify != nil && !verify(sha256.Sum256([]byte(data))) {
		return "", nil, errAttachmentChanged
	}
	return data, nil, nil
}

func (t *Read) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var a readArgs
	if err := unmarshal(raw, &a); err != nil {
		return Result{}, err
	}
	var verify func([32]byte) bool
	if a.AttachmentID != "" {
		if t.Attachments == nil || a.Path != "" || a.Paths != nil {
			return Result{}, errors.New("use attachment_id alone in the conversation that received the attachment")
		}
		a.Path, verify = t.Attachments.ResolveReadAttachment(a.AttachmentID)
		if a.Path == "" || verify == nil {
			return Result{}, errors.New("attachment_id is unknown or stale in this conversation. Use the ID from the current attachment or ask for a new upload")
		}
	}
	targets, err := a.targets()
	if err != nil {
		return Result{}, err
	}
	roots, err := fileAccessRoots(t.Cwd, t.Roots, t.FileAccess)
	if err != nil {
		return Result{}, err
	}
	// All targets in a multi-read share the access decision taken at dispatch.
	local := *t
	local.Roots = roots
	local.ops = fileOpsFor(t.handles, t.Cwd, roots, t.FileAccess)
	defer local.ops.Close()
	t = &local
	// One file keeps the original path exactly, Details included, because that is
	// what the web UI's ReadResult renders and what the overwhelming majority of
	// calls are.
	if len(targets) > 1 {
		return t.readMany(ctx, targets)
	}
	a.Path = targets[0]
	// Under the same lock write and edit take, and for a reason that is not
	// symmetry. Both of them rewrite with os.WriteFile, which truncates and then
	// writes, so a sibling read of that file in the same parallel batch can land in
	// the gap and come back with a prefix — or with nothing — and no error. A short
	// file is not distinguishable from a file that was short.
	//
	// The lock was on the mutating half only, which covered two writers racing each
	// other and left a reader racing a writer wide open. bash's Sequential comment
	// claims a batch-wide serialization "also stops a read from racing a command
	// that rewrites the file being read", and that is true of bash and was never
	// true of write and edit, which are Parallel.
	//
	// Not a theoretical window. With this lock removed, the test drives it on the
	// twelfth read: 0 bytes back from a 32,000-byte file, no error. What was never
	// observed is a *session* hitting it, because a model usually reads a file in an
	// earlier turn than the one that edits it — which is why this went unnoticed, not
	// why it was safe.
	//
	// What this still does not cover: bash. Its writes are arbitrary shell commands
	// that never pass through here, so read-vs-bash rests entirely on bash being
	// Sequential. That is the one protection a relaxed batch rule would spend, and
	// this lock does not buy it back.
	data, dir, err := t.readTarget(ctx, a.Path, verify)
	if err != nil {
		return Result{}, t.pathError(a.Path, err)
	}
	if dir != nil {
		return dir.withNote(readDirectory(a, *dir)), nil
	}

	lines := strings.Split(string(data), "\n")
	total := len(lines)
	start := 0
	if a.Offset > 0 {
		start = a.Offset - 1
	}
	if start >= total {
		return Result{}, fmt.Errorf("offset %d is beyond end of file (%d lines total)", a.Offset, total)
	}

	end := total
	userLimited := false
	if a.Limit > 0 && start+a.Limit < total {
		end = start + a.Limit
		userLimited = true
	}

	tr := TruncateHead(strings.Join(lines[start:end], "\n"))
	out := tr.Content
	shown := tr.OutputLines
	switch {
	case tr.Truncated:
		last := start + tr.OutputLines
		note := fmt.Sprintf("[Showing lines %d-%d of %d.", start+1, last, total)
		if tr.By == "bytes" {
			note = fmt.Sprintf("[Showing lines %d-%d of %d (%s limit).", start+1, last, total, formatSize(MaxBytes))
		}
		out += fmt.Sprintf("\n\n%s Use offset=%d to continue.]", note, last+1)
	case userLimited:
		out += fmt.Sprintf("\n\n[%d more lines in file. Use offset=%d to continue.]", total-end, end+1)
	}

	return Result{Text: out, Empty: blankReadNote(out, len(data), start+1, end, total), Details: ReadDetails{
		Path:        a.Path,
		Offset:      a.Offset,
		Limit:       a.Limit,
		TotalLines:  total,
		ShownLines:  shown,
		FirstLine:   start + 1,
		Truncated:   tr.Truncated,
		TruncatedBy: tr.By,
	}}, nil
}

// emptyFileNote is what a read of a file with nothing in it says.
const emptyFileNote = "[The file is empty: 0 bytes.]"

// blankReadNote is Result.Empty for a read: what to tell the model when there
// is nothing to show it, and "" when out has text. Three different nothings,
// told apart because what the model should do next differs: an empty file
// (an __init__.py, a .gitkeep; nothing to read, and write is how to fill
// it), a file that is only white space, and a stretch of blank lines in a
// file that has more elsewhere.
//
// An empty file used to come back as an empty string. The model could not
// tell that from a read gone wrong, and a provider that requires a tool
// message to have content refused the request carrying it, which ended the
// run (llm.ToolResultContent).
func blankReadNote(out string, size, first, last, total int) string {
	if strings.TrimSpace(out) != "" {
		return ""
	}
	switch {
	case size == 0:
		return emptyFileNote
	case first <= 1 && last >= total:
		return fmt.Sprintf("[The file is blank: only white space, %d bytes.]", size)
	case first >= last:
		return fmt.Sprintf("[Line %d of %d is blank.]", first, total)
	}
	return fmt.Sprintf("[Lines %d-%d of %d are blank.]", first, last, total)
}

// readMany reads several files in one call, which is one round trip instead of one
// per file.
//
// The point is not disk time — reads were already parallel — it is the turn. Every
// extra tool call is another model round trip, and a round trip costs a full
// inference plus the wait for its first token, whether or not the prompt was cached.
// Five separate reads also depend on the model choosing to emit five tool_use blocks
// in one message, which it frequently does not; five paths in one call depend only on
// it filling an array.
//
// Three things are deliberately different from the single-file path.
//
// The budget is divided rather than repeated. Five files at the full ceiling each
// would be five times the limit this package exists to enforce, and that limit is
// what stops one tool result from swallowing the context window. So each file gets
// its share and says so when it is cut, which is also the honest signal to the model
// that asking for fewer files gets more of each.
//
// A file that cannot be read does not fail the call. Its section carries the error
// and the others still return, because the alternative — one missing file wasting the
// whole round trip the call existed to save — is the exact cost this is trying to
// avoid. All of them failing is a different matter and is returned as an error.
//
// Details is deliberately not shaped like ReadDetails. The web UI's ReadResult
// renders one file: a path, a line count, a continue-from-here button. Rather than
// grow that component now, the multi-file result carries its own summary, which the
// UI does not recognise and falls back to rendering as plain text (ToolCall.vue's
// final v-else). The transcript still has the structure for the analyzer and for
// whenever the component is written.
func (t *Read) readMany(ctx context.Context, paths []string) (Result, error) {
	// Headers and blank lines are not counted against the shares. They are a
	// handful of bytes per file against a budget in tens of kilobytes, and
	// deducting them would make each file's share depend on the length of its own
	// path.
	perLines := max(1, MaxLines/len(paths))
	perBytes := max(1, MaxBytes/len(paths))

	var b strings.Builder
	details := ReadManyDetails{Files: make([]ReadFileDetails, 0, len(paths))}
	failures := 0
	for i, p := range paths {
		if i > 0 {
			b.WriteString("\n\n")
		}
		// The same convention head and tail use for several files, so the shape is
		// already familiar rather than invented here.
		fmt.Fprintf(&b, "==> %s <==\n", p)

		fd := ReadFileDetails{Path: p}
		content, dir, err := t.readTarget(ctx, p, nil)
		if err == nil && dir != nil {
			listSection(&b, &fd, *dir, perLines, perBytes)
			details.Files = append(details.Files, fd)
			continue
		}
		if err != nil {
			failures++
			err = t.pathError(p, err)
			fd.Error = err.Error()
			fmt.Fprintf(&b, "[error: %s]", err)
			details.Files = append(details.Files, fd)
			continue
		}

		tr := TruncateHeadLimit(content, perLines, perBytes)
		fd.TotalLines, fd.ShownLines, fd.Truncated, fd.TruncatedBy = tr.TotalLines, tr.OutputLines, tr.Truncated, tr.By
		// Recorded around the content alone: the header identifies the section and the
		// note below is addressed to the model, so neither is part of the file. See
		// ReadFileDetails.BodyOffset for why this is measured here rather than found
		// again by whoever renders it.
		fd.BodyOffset = b.Len()
		b.WriteString(tr.Content)
		fd.BodyLength = b.Len() - fd.BodyOffset
		if content == "" {
			// Said in the section, outside the body like the note below: a
			// header with nothing under it reads as a file that failed to
			// load.
			b.WriteString(emptyFileNote)
		}
		if tr.Truncated {
			// Naming path rather than paths on purpose: offset is refused with
			// paths, so the continuation has to be a single-file call.
			fmt.Fprintf(&b, "\n\n[Showing lines 1-%d of %d — this call's budget split %d ways. "+
				"Read it alone with path, or continue with path=%s offset=%d.]",
				tr.OutputLines, tr.TotalLines, len(paths), p, tr.OutputLines+1)
		}
		details.Files = append(details.Files, fd)
	}

	// Every path failing is not a partial success worth reporting as one: the call
	// produced no file contents at all, and an is_error result is what makes the
	// model fix the paths instead of reasoning about empty sections.
	if failures == len(paths) {
		return Result{Details: details}, fmt.Errorf("none of the %d paths could be read:\n%s", len(paths), b.String())
	}
	return Result{Text: b.String(), Details: details}, nil
}

// directoryNote heads what read gives for a directory, in the brackets the
// tool's other notes use, so that it is plainly not one of the entries.
const directoryNote = "[A directory, not a file: its entries follow, as ls lists them. Read a file in it by its path.]"

// directoryAfter reports whether a read of p that failed with err failed because
// p names a directory, and if so where that directory is, resolved again as
// readOneCtx resolves it. It is asked only once the read has failed, and only
// for "is a directory": a file's read makes exactly the calls it always made, in
// the same order — the order the swap tests (file_ops_swap_test.go) time their
// swaps against — and every other error reads as it did before, word for word.
func (t *Read) directoryAfter(err error, p string) (string, bool) {
	if err == nil || !errors.Is(err, syscall.EISDIR) {
		return "", false
	}
	path, err := resolve(t.Cwd, p, t.Roots...)
	if err != nil {
		return "", false
	}
	info, err := t.fileOps().Stat(path)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return path, true
}

// readDirectory answers a read of a directory with the listing ls would give.
//
// It used to fail with the system's "read <path>: is a directory". Naming a
// folder is a slip a model makes often enough — a path from a stack trace, a
// name without an extension, one folder among a batch of files — and that error
// said neither what it had hit nor what to call instead, so the model spent a
// round trip finding out and the work log showed a failed step for it. The
// listing is what it would have asked for next, so it gets that, headed by a
// line saying what happened, which is also what keeps the names from being
// taken for a file's contents.
//
// The listing is ls's own (listDir), through this call's file operations, so a
// read sees no more of a directory than ls would: the same roots, the same
// fence, the same entry cap.
func readDirectory(a readArgs, dir dirListing) Result {
	entries, note, d := listing(dir, MaxLines, MaxBytes)
	head := directoryNote
	if a.Offset > 0 || a.Limit > 0 {
		head += "\n[offset and limit count lines in a file, so they were not used.]"
	}
	d.Path = a.Path
	return Result{Text: head + "\n" + entries + note, Details: ReadDirectoryDetails{LsDetails: d, Directory: true}}
}

// listSection writes a directory's section of a multi-file read: the note, then
// the entries as the section's body, cut to the file's share like any other.
func listSection(b *strings.Builder, fd *ReadFileDetails, dir dirListing, perLines, perBytes int) {
	entries, note, d := listing(dir, perLines, perBytes)
	// Outside the body like the truncation note: the body is the entries alone.
	b.WriteString(directoryNote + "\n")
	fd.Directory, fd.Entries, fd.Truncated = true, d.Entries, d.Truncated
	fd.BodyOffset = b.Len()
	b.WriteString(entries)
	fd.BodyLength = b.Len() - fd.BodyOffset
	b.WriteString(note)
}

// listing is a directory's entries, cut to maxLines and maxBytes, and the note
// that says so when not all of them fit ("" when they did). The details count
// the entries shown; their Path is the caller's to set.
func listing(l dirListing, maxLines, maxBytes int) (entries, note string, d LsDetails) {
	d = LsDetails{Dirs: l.dirs, Files: l.files, Total: l.total, EntryLimited: l.limited}
	if len(l.names) == 0 {
		return emptyDirectoryNote, "", d
	}
	tr := TruncateHeadLimit(strings.Join(l.names, "\n"), maxLines, maxBytes)
	d.Entries = tr.OutputLines
	d.Truncated = l.limited || tr.Truncated
	switch {
	case l.limited:
		note = fmt.Sprintf("\n\n[%d of %d entries shown. ls with limit=%d lists more.]", tr.OutputLines, l.total, DefaultLsLimit*2)
	case tr.Truncated:
		note = fmt.Sprintf("\n\n[%d of %d entries shown. ls on this path lists more.]", tr.OutputLines, l.total)
	}
	return tr.Content, note, d
}

// readOne resolves a path and returns its bytes under the per-path lock. Kept
// for callers without a run context; no skill observation can attach to one.
func (t *Read) readOne(p string) (string, error) {
	return t.readOneCtx(context.Background(), p)
}

// readOneCtx is readOne with the run's context, which is what makes a read
// attributable: when the resolved path is exactly a registered skill's
// SKILL.md, the read is recorded as that skill's load, classified by this
// file's own outcome — in a batch each file stands alone, so one failure is
// never hidden by a sibling's success. A path that resolves but is not
// registered reads unrecorded, and a path that fails to resolve was never
// confirmed to be the skill's file, so it records nothing either.
func (t *Read) readOneCtx(ctx context.Context, p string) (string, error) {
	path, err := resolve(t.Cwd, p, t.Roots...)
	if err != nil {
		return "", err
	}
	identity, owned := t.skillReads[skillReadKey(path)]
	if !owned {
		// readText, not os.ReadFile: a file that is not text is refused here,
		// with what to use instead, rather than cut to size and returned.
		data, err := withFileLock(path, func() ([]byte, error) { return readTextWith(t.fileOps(), path, p) })
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	_, span := skillobserve.Start(ctx, identity, "load", "file_read", "read", "read")
	defer func() {
		if r := recover(); r != nil {
			span.End("error", "internal_error")
			panic(r)
		}
	}()
	data, err := withFileLock(path, func() ([]byte, error) { return readTextWith(t.fileOps(), path, p) })
	if err != nil {
		span.End("error", "read_error")
		return "", err
	}
	span.End("ok", "")
	return string(data), nil
}
