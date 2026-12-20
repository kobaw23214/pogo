package projectgit

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	linediff "github.com/yosukeno/pogo/diff"
)

// Keep status and commit operations responsive on generated and binary trees.
// Missing statistics mean the content was not counted, never zero lines.
func (r *repo) fillStats(s *snapshot, historical bool) error {
	lineBudget := 12000
	for i := range s.state.Changes {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if i >= 60 || lineBudget <= 0 {
			break
		}
		f := &s.state.Changes[i]
		if s.conflicts[f.Path] {
			continue
		}
		stats := make(map[string]LineStat)
		var scopes []string
		if historical {
			scopes = []string{"commit"}
		} else {
			if strings.TrimSpace(f.Worktree) != "" {
				scopes = append(scopes, "working")
			}
			if strings.TrimSpace(f.Index) != "" && f.Index != "?" {
				scopes = append(scopes, "staged")
			}
			if len(scopes) == 2 {
				scopes = append(scopes, "combined")
			}
		}
		for _, scope := range scopes {
			a, b, _, _, err := r.contents(s, f.Path, scope)
			if errors.Is(err, ErrTooLarge) {
				continue
			}
			if err != nil {
				return err
			}
			n := diffLines(a, b)
			if binaryText(a, b) || n > 1800 || n > lineBudget {
				continue
			}
			lineBudget -= n
			added, removed := linediff.Stat(string(a), string(b))
			stats[scope] = LineStat{Added: added, Removed: removed}
		}
		if !historical && len(scopes) == 1 {
			if only, ok := stats[scopes[0]]; ok {
				stats["combined"] = only
			}
		}
		f.Stats = stats
	}
	return nil
}

type CommitChanges struct {
	Changes   []Change `json:"changes"`
	Truncated bool     `json:"truncated"`
}

func RecentCommits(ctx context.Context, dir *os.Root) ([]CommitEntry, error) {
	r, err := openRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer r.meta.Close()
	return r.history()
}

func InspectCommit(ctx context.Context, dir *os.Root, hash string) (CommitChanges, error) {
	r, err := openRepo(ctx, dir)
	if err != nil {
		return CommitChanges{}, err
	}
	defer r.meta.Close()
	s, err := r.commitChanges(hash)
	if err != nil {
		return CommitChanges{}, err
	}
	if err := r.fillStats(s, true); err != nil {
		return CommitChanges{}, err
	}
	return CommitChanges{Changes: s.state.Changes, Truncated: s.state.Truncated}, nil
}

// Only revisions visible in this repository's recent first-parent history
// can be reviewed. A merge is compared with its first parent.
func (r *repo) commitChanges(hash string) (*snapshot, error) {
	if len(hash) != 40 {
		return nil, ErrInvalid
	}
	revisions, err := r.history()
	if err != nil {
		return nil, err
	}
	for _, rev := range revisions {
		if rev.Hash != hash {
			continue
		}
		id := plumbing.NewHash(hash)
		commit, err := r.commitObject(id)
		if err != nil {
			return nil, err
		}
		var parent plumbing.Hash
		if len(commit.ParentHashes) > 0 {
			parent = commit.ParentHashes[0]
		}
		before, err := r.commitFiles(parent, nil)
		if err != nil {
			return nil, err
		}
		after, err := r.commitFiles(id, nil)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0)
		for path, old := range before {
			if old != after[path] {
				names = append(names, path)
			}
		}
		for path := range after {
			if _, ok := before[path]; !ok {
				names = append(names, path)
			}
		}
		sort.Strings(names)
		s := &snapshot{head: before, staged: after}
		s.state.Revision = hash
		s.state.Truncated = len(names) > maxListed
		for _, path := range names[:min(len(names), maxListed)] {
			s.state.Changes = append(s.state.Changes, Change{Path: path, Combined: statusCode(before[path], after[path])})
		}
		return s, nil
	}
	return nil, ErrInvalid
}
