package web

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A reference identifies one version of a session-relative file. No on-disk
// index or absolute path is needed when the deployment directory changes.
func attachmentRefID(sid, rel string, sum [32]byte) string {
	h := sha256.New()
	h.Write([]byte("pogo-attachment-v1\x00" + sid + "\x00" + rel + "\x00"))
	h.Write(sum[:])
	return "att_" + hex.EncodeToString(h.Sum(nil)[:16])
}

// ReadAttachments returns only references the host has already delivered in this conversation.
// A reset, rewind or session switch therefore cannot leave a stale global ID.
func (s *Session) ReadAttachments() []tools.ReadAttachment {
	h := s.hub
	if h == nil || s.ID == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var refs []tools.ReadAttachment
	seen := make(map[string]bool)
	for i := len(h.msgs) - 1; i >= 0; i-- {
		msg := h.msgs[i]
		if msg.Role != "user" {
			continue
		}
		for _, block := range msg.Content {
			var p string
			switch block.Type {
			case llm.BlockFile:
				p = block.FilePath
			case llm.BlockImage:
				p = block.ImageRef
			default:
				continue
			}
			if seen[p] || !isUploadRef(p) {
				continue
			}
			seen[p] = true
			refs = append(refs, tools.ReadAttachment{ID: block.AttachmentID, Path: p})
		}
	}
	return refs
}

// ResolveReadAttachment verifies the exact bytes read under the tool’s file lock.
func (s *Session) ResolveReadAttachment(id string) (string, func([32]byte) bool) {
	if len(id) != 36 {
		return "", nil
	}
	for _, ref := range s.ReadAttachments() {
		if ref.ID == id && tools.Confined(s.cwd, filepath.Join(s.cwd, ref.Path)) {
			return ref.Path, func(sum [32]byte) bool { return attachmentRefID(s.ID, ref.Path, sum) == id }
		}
	}
	return "", nil
}
