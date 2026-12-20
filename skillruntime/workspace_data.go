package skillruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yosukeno/pogo/skillruntime/core"
)

// Workspace materialization: a package may declare document-type assets
// (workspaceData in pogo-skill.json) that every Agent binding the Skill needs
// as plain files — report libraries the docs skill opens, reference pages.
// Providers stay the query path for structured data; this is the file path,
// filled in when a bound conversation is created so the data reaches exactly
// the Agents that selected the Skill, nobody else.
//
// The trust story is deliberately narrow: only assets the manifest explicitly
// lists, only into the conversation's own workspace, capped in total size,
// extracted without following links, and marked read-only best effort. A
// marker file records the asset digest so re-creating a conversation is a
// stat, and a package upgrade re-materializes in one pass.

const (
	// workspaceDataMarker is the file written inside a materialized
	// destination; its presence with the same digest is the skip condition.
	workspaceDataMarker = ".skill-workspace-data.json"
	// defaultWorkspaceDataMaxBytes caps what one binding may materialize.
	defaultWorkspaceDataMaxBytes = int64(512 << 20)
)

type workspaceMarker struct {
	PackageID     string `json:"packageId"`
	AssetID       string `json:"assetId"`
	AssetDigest   string `json:"assetDigest"`
	ManifestDigest string `json:"manifestDigest"`
}

// MaterializeWorkspaceData copies every workspaceData asset the binding's
// packages declare into workspaceDir. Idempotent and version-aware: a
// destination whose marker matches the installed asset digest is left alone,
// anything else (missing, stale, hand-removed) is rebuilt from the store.
// The binding is the caller's verified SkillBinding JSON.
//
// root is the tree the conversation's files belong to (an account's
// workspace) and workspaceDir lies inside it. The destination is removed and
// rebuilt, so all of it happens beneath root (os.Root): a link on the way —
// the conversation's own directory swapped for one, or the destination
// itself — may lead anywhere inside root, never out of it. Followed as a
// path instead, such a link turned the rebuild into deleting a folder of
// that name in another account's workspace and writing the asset there.
func (s *Service) MaterializeWorkspaceData(binding []byte, root, workspaceDir string) error {
	if s == nil {
		return errors.New("skill runtime unavailable")
	}
	if len(binding) == 0 || string(workspaceDir) == "" {
		return nil
	}
	r, err := s.resolve(binding)
	if err != nil {
		return err
	}
	var ws *os.Root
	for _, pkg := range r.packages {
		for _, w := range pkg.Manifest.WorkspaceData {
			if ws == nil {
				if ws, err = openWorkspace(root, workspaceDir); err != nil {
					return err
				}
				defer ws.Close()
			}
			if err := s.materializeOne(pkg, w, ws); err != nil {
				return fmt.Errorf("workspace data %s/%s: %w", pkg.Manifest.ID, w.Dest, err)
			}
		}
	}
	return nil
}

// openWorkspace opens dir beneath root, following links only while they
// stay inside root.
func openWorkspace(root, dir string) (*os.Root, error) {
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("workspace %q is not an absolute directory inside an absolute root %q", dir, root)
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("workspace %q is not inside %q", dir, root)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return r, nil
	}
	defer r.Close()
	ws, err := r.OpenRoot(rel)
	if err != nil {
		return nil, fmt.Errorf("workspace %q: %w", dir, err)
	}
	return ws, nil
}

func (s *Service) materializeOne(pkg *core.Package, w core.WorkspaceDataEntry, ws *os.Root) error {
	assetDigest, err := pkg.AssetDigest(w.AssetID)
	if err != nil {
		return err
	}
	src, err := pkg.AssetPath(w.AssetID)
	if err != nil {
		return err
	}
	dest := filepath.FromSlash(w.Dest)
	if !filepath.IsLocal(dest) {
		return fmt.Errorf("destination %q is not a path inside the workspace", w.Dest)
	}
	markerPath := filepath.Join(dest, workspaceDataMarker)

	if data, err := ws.ReadFile(markerPath); err == nil {
		var m workspaceMarker
		if json.Unmarshal(data, &m) == nil &&
			m.PackageID == pkg.Manifest.ID && m.AssetID == w.AssetID &&
			m.AssetDigest == assetDigest && m.ManifestDigest == pkg.ManifestDigest {
			return nil // current copy already materialized
		}
	}
	if err := ws.RemoveAll(dest); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := ws.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	// Walk the extracted asset dir. The store layout is digest-verified plain
	// files, but the walk stays defensive: nothing but regular files and
	// directories crosses, with a hard ceiling on copied bytes.
	maxBytes := s.workspaceDataMaxBytes()
	copied := int64(0)
	walkErr := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			return ws.MkdirAll(filepath.Join(dest, filepath.FromSlash(rel)), 0o755)
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular entry %q", rel)
		}
		copied += info.Size()
		if copied > maxBytes {
			return fmt.Errorf("exceeds the %d byte workspace-data budget", maxBytes)
		}
		return copyFileReadonly(path, ws, filepath.Join(dest, filepath.FromSlash(rel)))
	})
	if walkErr != nil {
		return walkErr
	}
	marker := workspaceMarker{
		PackageID: pkg.Manifest.ID, AssetID: w.AssetID,
		AssetDigest: assetDigest, ManifestDigest: pkg.ManifestDigest,
	}
	raw, err := json.MarshalIndent(marker, "", " ")
	if err != nil {
		return err
	}
	return ws.WriteFile(markerPath, append(raw, '\n'), 0o644)
}

func copyFileReadonly(src string, ws *os.Root, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := ws.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o444)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (s *Service) workspaceDataMaxBytes() int64 {
	if s.WorkspaceDataMaxBytes > 0 {
		return s.WorkspaceDataMaxBytes
	}
	return defaultWorkspaceDataMaxBytes
}
