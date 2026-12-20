package projectgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	linediff "github.com/yosukeno/pogo/diff"
)

const maxDiffBytes = 128 << 10

func (r *repo) blob(e entry) ([]byte, error) {
	if e.mode == 0 {
		return nil, nil
	}
	b, err := r.object(plumbing.BlobObject, e.hash, maxDiffBytes)
	if err != nil {
		return nil, err
	}
	reader, err := b.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxDiffBytes+1))
	if len(data) > maxDiffBytes {
		return nil, ErrTooLarge
	}
	return data, err
}

func Diff(ctx context.Context, dir *os.Root, name, scope string) (Patch, error) {
	return ReviewDiff(ctx, dir, name, scope, "", "")
}

func ReviewDiff(ctx context.Context, dir *os.Root, name, scope, commit, revision string) (Patch, error) {
	if !validPath(name) {
		return Patch{}, ErrInvalid
	}
	r, err := openRepo(ctx, dir)
	if err != nil {
		return Patch{}, err
	}
	defer r.meta.Close()
	class, err := r.classify(name)
	if err != nil {
		return Patch{}, err
	}
	if class != projectPath {
		return Patch{}, ErrInvalid
	}
	var s *snapshot
	switch scope {
	case "working", "staged", "combined":
		s, err = r.snapshot()
	case "commit":
		s, err = r.commitChanges(commit)
	default:
		return Patch{}, ErrInvalid
	}
	if err != nil {
		return Patch{}, err
	}
	if revision != "" && revision != s.state.Revision {
		return Patch{}, ErrConflict
	}
	a, b, before, after, err := r.contents(s, name, scope)
	if errors.Is(err, ErrTooLarge) {
		return Patch{Truncated: true}, nil
	}
	if err != nil {
		return Patch{}, err
	}
	if binaryText(a, b) {
		return Patch{Binary: true}, nil
	}
	if diffLines(a, b) > 1800 {
		return Patch{Truncated: true}, nil
	}
	if before == after {
		return Patch{}, nil
	}
	p := linediff.Unified(name, string(a), string(b), linediff.DefaultContext)
	if before.mode != after.mode {
		p = fmt.Sprintf("old mode %06o\nnew mode %06o\n", before.mode, after.mode) + p
	}
	return Patch{Patch: boundedText(p, maxDiffBytes), Truncated: len(p) > maxDiffBytes}, nil
}

func diffLines(a, b []byte) int { return bytes.Count(a, []byte{'\n'}) + bytes.Count(b, []byte{'\n'}) }
func binaryText(a, b []byte) bool {
	return bytes.IndexByte(a, 0) >= 0 || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(a) || !utf8.Valid(b)
}

func (r *repo) contents(s *snapshot, name, scope string) (a, b []byte, before, after entry, err error) {
	if s.conflicts[name] {
		err = ErrConflict
		return
	}
	before, after = s.head[name], s.staged[name]
	switch scope {
	case "working":
		before, after = s.staged[name], s.working[name]
	case "combined":
		after = s.working[name]
	}
	if before == after {
		// A staged edit can be undone in the worktree; it still has status
		// entries, but HEAD versus working content has no line changes.
		if scope != "combined" || s.head[name] == s.staged[name] {
			err = ErrInvalid
		}
		return
	}
	a, err = r.blob(before)
	if err != nil {
		return
	}
	if (scope == "working" || scope == "combined") && after.mode != 0 {
		var current entry
		current, b, err = r.selectedFileLimit(name, maxDiffBytes)
		if err == nil && r.workMode(current, s.staged[name]) != after {
			err = ErrConflict
		}
	} else {
		b, err = r.blob(after)
	}
	return
}
