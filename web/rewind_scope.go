package web

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/tools"
)

// A conversation's file rewinds stay in its own folder.
//
// The checkpoints a conversation's runs take snapshot the whole workspace it
// runs in — on a local instance the directory the server was given, with
// every Agent's folder in it; with accounts, the account's workspace. A
// rewind that restored all of it took back, and deleted, whatever any other
// conversation had written since: undoing one Agent's turn removed the file
// another Agent's conversation had just made.
//
// So a "files" or "both" rewind without paths restores what changed under the
// conversation's own folder and nothing else, and the rewind dialog's preview
// lists only those. A conversation whose folder is the whole workspace is as
// it was. Paths a request names — the changes panel's file, a turn card's
// list — must lie in the conversation's folder, through links too; anything
// else is refused rather than quietly dropped.

// errRewindOutside: a rewind named a file outside the conversation's folder.
var errRewindOutside = errors.New("a rewind only touches files in this conversation's folder")

// rewindFolder is the conversation's folder relative to the checkpoints'
// root, slash separated; "" when the folder is the root, or holds it, and the
// whole tree is the conversation's.
func (s *Session) rewindFolder() string {
	root, cwd := canonicalDir(s.shadow.Root()), canonicalDir(s.cwd)
	rel, err := filepath.Rel(root, cwd)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// The folder holds the root (or is not related to it at all, which a
		// conversation's folder never is): there is nothing narrower.
		return ""
	}
	return filepath.ToSlash(rel)
}

// canonicalDir is a directory with its links resolved: /tmp and
// /private/tmp are one folder on macOS.
func canonicalDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

// inFolder reports whether a path the checkpoints know (relative to their
// root) lies in the conversation's folder.
func inFolder(folder, rel string) bool {
	return folder == "" || rel == folder || strings.HasPrefix(rel, folder+"/")
}

// scopedChanges keeps the preview's changes that lie in the conversation's
// folder.
func (s *Session) scopedChanges(changes []FileChange) []FileChange {
	folder := s.rewindFolder()
	if folder == "" {
		return changes
	}
	kept := changes[:0:0]
	for _, c := range changes {
		if inFolder(folder, c.Path) {
			kept = append(kept, c)
		}
	}
	return kept
}

// restoreFilesLocked is a "files" or "both" rewind's restore to point. Named
// paths (relative to the checkpoints' root, or absolute) must lie in the
// conversation's folder, and they alone go back. Without paths it is the
// folder as a whole — the whole tree when the folder is the workspace — by
// git over the folder, as the whole tree always was (RestoreUnder): a link
// left in the folder since is taken away as a link, wherever it leads, where
// a path at a time it was followed, found to lead out, and the rewind failed
// half done. Called with s.mu held and s.shadow set.
func (s *Session) restoreFilesLocked(point string, paths []string) error {
	if len(paths) == 0 {
		return s.shadow.RestoreUnder(point, s.rewindFolder())
	}
	root := s.shadow.Root()
	restore := make([]string, 0, len(paths))
	for _, p := range paths {
		abs, err := tools.Resolve(root, p)
		if err != nil {
			return errRewindOutside
		}
		if _, err := tools.Resolve(s.cwd, abs); err != nil {
			return errRewindOutside
		}
		restore = append(restore, abs)
	}
	return s.shadow.RestorePaths(point, restore)
}

// folderPaths makes a turn's file list absolute and keeps it in the
// conversation's folder: as its card has them, the way the tools were given
// them, from that folder. "../", an absolute path elsewhere and a path that
// leaves through a link are refused.
func (s *Session) folderPaths(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs, err := tools.Resolve(s.cwd, p)
		if err != nil {
			return nil, errRewindOutside
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	if len(out) == 0 {
		return nil, errTurnPaths
	}
	return out, nil
}
