package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/session"
)

// A relative path belongs to one conversation's workspace. A hand-off grants
// only the bytes the user attached, never whichever file happens to have that
// name when a queued item is finally delivered.
type handoffFiles struct {
	target      *Session
	source      string
	from, to    *os.Root
	same, tried bool
	copies      map[string]MessageInputPart
}

func (f *handoffFiles) close() {
	if f.from != nil {
		f.from.Close()
	}
	if f.to != nil {
		f.to.Close()
	}
}

// Open both working directories beneath the server's trusted root. In
// particular, a stale transcript cannot fall back to the account root here.
func (f *handoffFiles) open() bool {
	dst := f.target
	if f.source == "" || dst == nil || dst.mgr == nil || !dst.studioWeb || dst.held != "" || dst.studioID == "" {
		return false
	}
	m := dst.mgr
	b, ok := m.studio.binding(f.source)
	if !ok || !b.keepsRoleTools() || !sameOwner(b.Owner, dst.owner) || b.MCPExport ||
		(!superRole(b.Assistant) && b.Agent.ID != dst.studioID) {
		return false
	}
	base := m.cfg.Cwd
	expected := base
	if dst.owner != nil {
		owner, ok := m.UserRootRel(*dst.owner)
		if !ok || !dst.owner.Valid() || dst.owner.IsRoom() {
			return false
		}
		expected = filepath.Join(base, owner)
	} else if m.Isolation() {
		return false
	}
	store, err := session.Open(m.transcriptPath(f.source))
	if err != nil || store.Meta() == nil {
		return false
	}
	cwd := store.Meta().Cwd
	if dst.root != expected || !insideRoot(expected, dst.cwd) || !insideRoot(expected, cwd) || filepath.Clean(cwd) != cwd {
		return false
	}
	srcRel, err := filepath.Rel(base, cwd)
	if err != nil || !filepath.IsLocal(srcRel) {
		return false
	}
	dstRel, err := filepath.Rel(base, dst.cwd)
	if err != nil || !filepath.IsLocal(dstRel) {
		return false
	}
	top, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer top.Close()
	f.from, err = handoffDirectory(top, filepath.ToSlash(srcRel), false)
	if err != nil {
		return false
	}
	f.same = cwd == dst.cwd
	if !f.same {
		f.to, err = handoffDirectory(top, filepath.ToSlash(dstRel), false)
		if err != nil {
			return false
		}
	}
	f.copies = make(map[string]MessageInputPart)
	return true
}

// os.Root prevents traversal outside its tree. Pin each component too, so
// even a link to another directory inside the same account is refused.
func handoffDirectory(root *os.Root, rel string, create bool) (*os.Root, error) {
	if !fs.ValidPath(rel) {
		return nil, fs.ErrInvalid
	}
	dir, err := root.OpenRoot(".")
	if err != nil || rel == "." {
		return dir, err
	}
	for _, name := range strings.Split(rel, "/") {
		info, err := dir.Lstat(name)
		if create && errors.Is(err, fs.ErrNotExist) {
			if err = dir.Mkdir(name, 0o755); err == nil || errors.Is(err, fs.ErrExist) {
				info, err = dir.Lstat(name)
			}
		}
		if err != nil || !info.IsDir() {
			dir.Close()
			return nil, fs.ErrInvalid
		}
		next, err := dir.OpenRoot(name)
		dir.Close()
		if err != nil {
			return nil, err
		}
		if opened, err := next.Stat("."); err != nil || !os.SameFile(info, opened) {
			next.Close()
			return nil, fs.ErrInvalid
		}
		dir = next
	}
	return dir, nil
}

func (f *handoffFiles) bind(ref MessageInputPart) (MessageInputPart, bool) {
	if !isUploadRef(ref.Path) {
		return ref, false
	}
	if !f.tried {
		f.tried = true
		f.open()
	}
	// Older messages have only a relative path. It is meaningful in its
	// original directory, never as a lookup in another project's uploads.
	if f.copies == nil || (ref.AttachmentID == "" && !f.same) {
		return ref, false
	}
	key := ref.Path + "\x00" + ref.AttachmentID
	if copied, ok := f.copies[key]; ok {
		copied.AsFile = ref.AsFile
		return copied, true
	}
	parent, err := handoffDirectory(f.from, path.Dir(ref.Path), false)
	if err != nil {
		return ref, false
	}
	defer parent.Close()
	// This helper opens any regular file and checks its identity before
	// and after open. The parent handle here is already pinned.
	file, info, err := openHTMLPreviewFile(parent, path.Base(ref.Path))
	if err != nil {
		return ref, false
	}
	defer file.Close()
	if info.Size() > int64(attachMaxMB)<<20 {
		return ref, false
	}
	if st := reflect.Indirect(reflect.ValueOf(info.Sys())); st.IsValid() && st.Kind() == reflect.Struct {
		if n := st.FieldByName("Nlink"); n.IsValid() && n.CanUint() && n.Uint() > 1 {
			return ref, false
		}
	}
	h := sha256.New()
	if _, err := io.CopyN(h, file, info.Size()); err != nil {
		return ref, false
	}
	sum := [32]byte(h.Sum(nil))
	if ref.AttachmentID != "" && attachmentRefID(f.source, ref.Path, sum) != ref.AttachmentID {
		return ref, false
	}
	target := ref
	if !f.same {
		rel, _ := workspacepaths.SplitUpload(ref.Path)
		dir := path.Join(UploadsDir, path.Dir(rel))
		to, err := handoffDirectory(f.to, dir, true)
		if err != nil {
			return ref, false
		}
		defer to.Close()
		name, err := copyHandoffFile(to, path.Base(rel), file, info.Size(), sum)
		if err != nil {
			return ref, false
		}
		target.Path = path.Join(dir, name)
		if err := f.target.registerManagedOfficeAttachment(target.Path); err != nil {
			_ = to.Remove(name)
			return ref, false
		}
		noteSessionUpload(f.target.cwd, f.target.ID, target.Path)
	}
	target.AttachmentID = attachmentRefID(f.target.ID, target.Path, sum)
	f.copies[key] = target
	return target, true
}

func copyHandoffFile(dir *os.Root, name string, src *os.File, size int64, sum [32]byte) (string, error) {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 1; ; n++ {
		if n > 1 {
			name = fmt.Sprintf("%s-%d%s", base, n, ext)
		}
		out, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, h), io.NewSectionReader(src, 0, size))
		closeErr := out.Close()
		if err != nil || closeErr != nil || [32]byte(h.Sum(nil)) != sum {
			_ = dir.Remove(name)
			return "", fs.ErrInvalid
		}
		return name, nil
	}
}
