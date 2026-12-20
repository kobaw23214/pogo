package web

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/prefs"
	"github.com/yosukeno/pogo/web/projectgit"
	"golang.org/x/text/unicode/norm"
)

// The session and account roots are server-owned. The only path from the
// client is a slash-separated directory relative to the session's own cwd.
type projectGitFolder struct {
	root        *os.Root
	name        string
	marker      string
	identity    string
	parent      string
	unavailable string
	existing    bool
}

func validProjectGitPath(name string) bool {
	return len(name) <= 4096 && strings.Count(name, "/") <= 64 &&
		fs.ValidPath(name) && !strings.ContainsAny(name, "\\:") &&
		strings.IndexFunc(name, unicode.IsControl) < 0 && filepath.IsLocal(filepath.FromSlash(name))
}

// Each step is an actual child directory. A symlink or a replacement between
// lstat and open cannot turn a project selection into a different subtree.
func projectGitChild(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fs.ErrPermission
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := child.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		child.Close()
		return nil, fs.ErrPermission
	}
	return child, nil
}

func projectGitParts(relative string) []string {
	if relative == "." {
		return nil
	}
	return strings.Split(filepath.ToSlash(relative), "/")
}

func projectGitPathKey(path string) string {
	return strings.ToLower(norm.NFC.String(filepath.Clean(path)))
}

func (s *Server) projectGitReserved(sess *Session, selected, rel string) bool {
	for _, part := range projectGitParts(rel) {
		if projectgit.ReservedPathComponent(part) {
			return true
		}
	}
	if sess.owner != nil && !sess.owner.IsRoom() && (rel == "." || strings.EqualFold(rel, "agents")) {
		return true
	}
	cfg := s.mgr.cfg
	configFile, _ := config.Path()
	private := append([]string{cfg.SessionDir, s.opts.UsersFile, s.opts.PanelStore, s.opts.PrefsStore,
		s.opts.MCPClientStore, s.opts.StartersStore, s.opts.RoomsStore, s.opts.SharesStore,
		configFile, prefs.Path(), mcpclient.Path()}, cfg.WebServicePrivateDirs...)
	private = append(private, cfg.Memory.Roots()...)
	if cfg.WebServices != nil {
		private = append(private, cfg.WebServices.Root())
	}
	if s.opts.Office != nil {
		private = append(private, s.opts.Office.JWTSecretFile)
	}
	if cfg.SkillRuntime != nil {
		private = append(private, cfg.SkillRuntime.Root)
	}
	// Some startup configurations use symlinked private stores or a volume
	// with case-insensitive names. Protect both spellings from Git traversal.
	spelling := projectGitPathKey(selected)
	selectedPath := spelling
	if resolved, err := filepath.EvalSymlinks(cfg.Cwd); err == nil {
		fromBase, _ := filepath.Rel(cfg.Cwd, selected)
		selectedPath = projectGitPathKey(filepath.Join(resolved, fromBase))
	}
	for _, p := range private {
		if p == "" {
			continue
		}
		absolute, err := filepath.Abs(p)
		if err != nil {
			return true
		}
		privatePath := projectGitPathKey(absolute)
		if pathContains(spelling, privatePath) || pathContains(privatePath, spelling) {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
			privatePath = projectGitPathKey(resolved)
		}
		if pathContains(selectedPath, privatePath) || pathContains(privatePath, selectedPath) {
			return true
		}
	}
	return false
}

// Classify only the marker in this held directory. In particular a gitfile,
// linked worktree, or symlink is never followed. Bare repositories cannot be
// initialized as if they were an empty project folder.
func projectGitMarker(root *os.Root) (exists, unsupported bool, err error) {
	info, err := root.Lstat(".git")
	if err == nil {
		return true, !info.IsDir(), nil
	}
	if !os.IsNotExist(err) {
		return false, false, err
	}
	for _, name := range []string{"HEAD", "objects", "refs"} {
		info, err := root.Lstat(name)
		if os.IsNotExist(err) {
			return false, false, nil
		}
		if err != nil {
			return false, false, err
		}
		if name == "HEAD" && !info.Mode().IsRegular() || name != "HEAD" && !info.IsDir() {
			return false, false, nil
		}
	}
	return true, true, nil
}

func (s *Server) openProjectGitFolder(sess *Session, name string) (*projectGitFolder, error) {
	trunk := sess.trunk()
	if name == "" {
		name = "."
	}
	if !validProjectGitPath(name) || !filepath.IsAbs(trunk) || !filepath.IsAbs(sess.cwd) ||
		!pathContains(s.mgr.cfg.Cwd, trunk) || !pathContains(trunk, sess.cwd) {
		return nil, fs.ErrInvalid
	}
	selected := filepath.Join(sess.cwd, filepath.FromSlash(name))
	toTrunk, _ := filepath.Rel(s.mgr.cfg.Cwd, trunk)
	rel, _ := filepath.Rel(trunk, selected)
	folder := &projectGitFolder{name: name}
	if s.projectGitReserved(sess, selected, rel) {
		folder.unavailable = "reserved"
		return folder, nil
	}
	root, err := os.OpenRoot(s.mgr.cfg.Cwd)
	if err != nil {
		return nil, err
	}
	defer func() {
		if folder.root == nil {
			root.Close()
		}
	}()
	descend := func(part string) error {
		child, err := projectGitChild(root, part)
		if err == nil {
			root.Close()
			root = child
		}
		return err
	}
	for _, part := range projectGitParts(toTrunk) {
		if err := descend(part); err != nil {
			return nil, err
		}
	}
	// Discover the closest containing repository only within the owner
	// boundary. Return its name only when the session can open it directly.
	current := trunk
	for i, part := range projectGitParts(rel) {
		// A repository rooted directly inside a historical upload area would
		// otherwise lose the workspace-relative paths used to identify its files.
		if part == workspacepaths.LegacyUploadsDir {
			files, err := workspacepaths.LegacyUploadPaths(root, part)
			if err != nil {
				return nil, err
			}
			subtree := strings.Join(projectGitParts(rel)[i:], "/") + "/"
			for _, file := range files {
				if strings.HasPrefix(file, subtree) {
					folder.unavailable = "reserved"
					return folder, nil
				}
			}
		}
		exists, unsupported, err := projectGitMarker(root)
		if err != nil {
			return nil, err
		}
		if exists {
			folder.parent = ""
			parentFromTrunk, _ := filepath.Rel(trunk, current)
			switch {
			case !pathContains(sess.cwd, current):
				folder.unavailable = "parent_outside"
			case s.projectGitReserved(sess, current, parentFromTrunk):
				folder.unavailable = "reserved"
			case unsupported:
				folder.unavailable = "unsupported"
			default:
				parent, _ := filepath.Rel(sess.cwd, current)
				folder.parent = filepath.ToSlash(parent)
				folder.unavailable = ""
			}
		}
		if err := descend(part); err != nil {
			return nil, err
		}
		current = filepath.Join(current, part)
	}
	exists, unsupported, err := projectGitMarker(root)
	if err != nil {
		return nil, err
	}
	if exists {
		folder.existing, folder.parent, folder.unavailable = true, "", ""
		if unsupported {
			folder.unavailable = "unsupported"
		}
	}
	folder.identity, err = projectGitDirID(root)
	if err != nil {
		return nil, err
	}
	if folder.identity == "" {
		folder.unavailable = "unsupported"
	}
	// Case and Unicode aliases of a folder resolve to its same preference.
	// Physical identity distinguishes actual case-sensitive siblings and a
	// replacement at the original pathname.
	key := sha256.Sum256([]byte(projectGitPathKey(selected) + "\x00" + folder.identity))
	folder.marker = filepath.Join(s.mgr.cfg.SessionDir, "project-git", fmt.Sprintf("%x.enabled", key))
	folder.root = root
	return folder, nil
}

func (f *projectGitFolder) enabled() (bool, error) {
	if f.marker == "" {
		return false, nil
	}
	body, err := os.ReadFile(f.marker)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil && f.identity != "" && string(body) == f.identity, err
}
