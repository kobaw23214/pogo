package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// ReadAttachment is metadata from the current conversation, never a grant.
type ReadAttachment struct{ ID, Path string }

type AttachmentReader interface {
	ResolveReadAttachment(id string) (path string, verify func([32]byte) bool)
	ReadAttachments() []ReadAttachment
}

// Suggest only existing paths this session knows. Never silently substitute
// a second file, even for an exact basename match.
func (t *Read) pathError(requested string, err error) error {
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) && !strings.Contains(err.Error(), "outside the working directory") {
		return err
	}
	err = projectPathError("read", t.Cwd, requested, err)
	if t.Attachments == nil || errors.Is(err, fs.ErrPermission) {
		return err
	}
	var hints []string
	for _, ref := range t.Attachments.ReadAttachments() {
		if filepath.Base(ref.Path) != filepath.Base(requested) {
			continue
		}
		p, e := resolve(t.Cwd, ref.Path)
		if e != nil {
			continue
		}
		st, e := t.fileOps().Stat(p)
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		label := fmt.Sprintf("path=%q", ref.Path)
		if ref.ID != "" {
			label += fmt.Sprintf(" (attachment_id=%q)", ref.ID)
		}
		hints = append(hints, label)
		if len(hints) >= 3 {
			break
		}
	}
	if len(hints) == 0 {
		return err
	}
	return fmt.Errorf("%w. Same-name attachments in this conversation (relative to the current directory): %s. Verify the intended file before retrying", err, strings.Join(hints, ", "))
}
