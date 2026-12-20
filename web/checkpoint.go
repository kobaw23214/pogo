package web

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/yosukeno/pogo/web/checkpoint"
)

// The shadow repository behind checkpoints and rewind moved to package
// checkpoint (docs/web-package-split-plan.md, step 1). These are its old names
// here, so the rest of web, and the callers outside it, are unchanged.
type (
	ShadowRepo  = checkpoint.ShadowRepo
	FileChange  = checkpoint.FileChange
	PruneResult = checkpoint.PruneResult
)

const (
	DefaultCheckpointKeep   = checkpoint.DefaultKeep
	DefaultCheckpointMaxAge = checkpoint.DefaultMaxAge
)

var errNoCheckpoint = checkpoint.ErrNoCheckpoint

// journalDirKey keeps one journal per workspace under the session dir, and
// names the workspace's shadow repository beside it.
func journalDirKey(cwd string) string { return checkpoint.WorkspaceKey(cwd) }

func NewShadowRepo(dir, root string) (*ShadowRepo, error) { return checkpoint.NewShadowRepo(dir, root) }

func CheckpointDir(sessionDir, cwd string) string { return checkpoint.Dir(sessionDir, cwd) }

func PruneCheckpoints(out io.Writer, sessionDir, cwd string, keep int, maxAge time.Duration) error {
	return checkpoint.Prune(out, sessionDir, cwd, keep, maxAge)
}

// errRewindMode is a request that named no valid mode. A sentinel rather than a
// bare fmt.Errorf so the handler can map it to 400 by identity — matching on an
// error's text is how a reworded message becomes a 500.
var errRewindMode = errors.New("unknown rewind mode")

// RewindMode is what a rewind acts on. The two halves — the conversation and the
// work tree — are separately requestable because the two things a person wants to
// undo are not always the same thing.
type RewindMode string

const (
	// RewindChat forks the conversation and leaves the files alone.
	RewindChat RewindMode = "chat"
	// RewindFiles restores the files and leaves the conversation alone.
	RewindFiles RewindMode = "files"
	// RewindBoth does both, restore first, under one lock.
	RewindBoth RewindMode = "both"
)

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fGiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0fMiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0fKiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
