// Uploads lifecycle: a session's uploaded files belong to the conversation
// that uploaded them, so deleting the conversation deletes them, subject to
// workspace sharing. Another session rooted at the same cwd
// may reference the same uploads/ path (attachments are sent by path), and
// deleting the file out from under it strands its transcript. Deletion is
// therefore decided per file: it goes only when no surviving transcript in
// the same workspace mentions it.
//
// Information-library materializations are workspace resources and survive
// conversation deletion entirely. An unsent composer or separately executed
// agent can already hold a borrowed path; users remove these copies explicitly
// through the workspace file controls instead of conversation cleanup.
//
// Attribution is two-channel because the transcript alone under-counts. An
// upload the user removed from the composer before sending never became a
// message block, yet its bytes are on disk and the session meant them — so
// the upload endpoint keeps a per-session ledger under
// .pogo/uploads/.cache/sessions/. Original uploads/ ledgers remain readable.
// A historical file block without an upload ledger still opens by path.
package web

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/information"
	"github.com/yosukeno/pogo/internal/workspacepaths"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// What the host keeps under uploads/.cache — each conversation's ledger, the
// metadata and the picture descriptions kept by content hash — is read and
// written through the working directory's own handle (os.Root), never by
// path.
//
// The directory is in the workspace, where a command of the conversation's
// own can leave a symbolic link under any of these names, and by path the
// server followed it with its own permissions: a link under the ledger's name
// had the file it points at replaced with a list of upload paths; one under a
// cache entry's name had it replaced with a picture's metadata or
// description, or read out as the description (the model was then given
// another account's file, or the server's, as "what the picture shows");
// with .cache itself a link, entries were made and swept in the directory it
// points at. Through the handle a name that leads out of the working
// directory is refused by the open itself, with no check that a command could
// get in behind. On top of that a link under an entry's own name is not an
// entry (readBeneath), and an entry is replaced by a new file renamed over
// the name, never by opening what is under it (writeBeneath).

// readBeneath reads the regular file name under root, at most limit bytes of
// it. A link under the name is not a file of the host's keeping.
func readBeneath(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fs.ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fs.ErrInvalid
	}
	return data, nil
}

// writeBeneath puts data under name: written to a new file beside it, made
// exclusively, and renamed over the name. Whatever is under the name — a
// link included — is replaced, not opened.
func writeBeneath(root *os.Root, name string, data []byte, perm os.FileMode) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	tmp := name + ".tmp-" + randomID(16)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// readWorkspaceCache and writeWorkspaceCache are the two above for a caller
// that has only the working directory's path.
func readWorkspaceCache(cwd, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readBeneath(root, name, limit)
}

func writeWorkspaceCache(cwd, name string, data []byte) error {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return err
	}
	defer root.Close()
	return writeBeneath(root, name, data, 0o644)
}

// uploadCacheMaxBytes bounds one cache entry read back, and
// uploadLedgerMaxBytes one ledger: far above any the host writes (a ledger of
// that size lists well over a hundred thousand uploads), and not the size of
// whatever was put under the name.
const (
	uploadCacheMaxBytes  = 1 << 20
	uploadLedgerMaxBytes = 8 << 20
)

// pruneEmptyUploadDirs drops directory levels under uploads/ that a removal
// just emptied — folder uploads leave a tree behind, and the tree should not
// outlive its last file. dir is the slash path, from the working directory
// root is open on, of the directory the removed file was in. The upward walk
// stops at the first level that still holds anything (removing a non-empty
// directory fails), never removes uploads/ itself, and stays inside it.
func pruneEmptyUploadDirs(root *os.Root, dir string) {
	for dir = path.Clean(dir); strings.HasPrefix(dir, UploadsDir+"/") || strings.HasPrefix(dir, legacyUploadsDir+"/"); dir = path.Dir(dir) {
		if info, err := root.Lstat(dir); err != nil || !info.IsDir() || root.Remove(dir) != nil {
			return
		}
	}
}

// uploadLedgerMu serialises the ledger's read-modify-write: two uploads into
// one session can land concurrently, and the file has one writer at a time.
var uploadLedgerMu sync.Mutex

// uploadLedgerName is one small JSON file per session: the deduped list of
// the uploads/ paths it uploaded. A slash path from the working directory.
func uploadLedgerName(sid string) string {
	return path.Join(UploadsDir, attachCacheDir, "sessions", sid+".json")
}

// uploadLedgerPath is the same file as a path, for whoever only looks.
func uploadLedgerPath(cwd, sid string) string {
	return filepath.Join(cwd, filepath.FromSlash(uploadLedgerName(sid)))
}

// noteSessionUpload records an upload in the session's ledger. Best-effort
// like the metadata cache beside it: the transcript still covers every sent
// attachment, so a lost ledger line only ever strands an unsent file.
func noteSessionUpload(cwd, sid, rel string) {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return
	}
	defer root.Close()
	uploadLedgerMu.Lock()
	defer uploadLedgerMu.Unlock()
	name := uploadLedgerName(sid)
	var list []string
	if raw, err := readBeneath(root, name, uploadLedgerMaxBytes); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	for _, have := range list {
		if have == rel {
			return
		}
	}
	if raw, err := json.Marshal(append(list, rel)); err == nil {
		_ = writeBeneath(root, name, raw, 0o644)
	}
}

// sessionUploadLedger reads the session's ledger; a missing or corrupt one
// just means the transcript is the only witness.
func sessionUploadLedger(cwd, sid string) []string {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return nil
	}
	defer root.Close()
	return uploadLedgerIn(root, sid)
}

func uploadLedgerIn(root *os.Root, sid string) []string {
	return append(readUploadLedger(root, uploadLedgerName(sid)), readUploadLedger(root, legacyUploadLedgerName(sid))...)
}

func legacyUploadLedgerName(sid string) string {
	return path.Join(legacyUploadsDir, attachCacheDir, "sessions", sid+".json")
}

func readUploadLedger(root *os.Root, name string) []string {
	raw, err := readBeneath(root, name, uploadLedgerMaxBytes)
	if err != nil {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

// sessionUploadRefs scans one transcript for the two facts Delete needs
// before the file goes away: the workspace the session ran in, and the
// uploads/ paths its message blocks carry.
func sessionUploadRefs(path string) (refs []string, cwd string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec session.Record
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if rec.Meta != nil && rec.Meta.Cwd != "" {
			cwd = rec.Meta.Cwd
		}
		if rec.Message == nil {
			continue
		}
		for _, b := range rec.Message.Content {
			for _, im := range b.Images {
				if im.Type == llm.BlockImage && isUploadRef(im.ImageRef) && !seen[im.ImageRef] {
					seen[im.ImageRef] = true
					refs = append(refs, im.ImageRef)
				}
			}
			var rel string
			switch b.Type {
			case llm.BlockImage:
				rel = b.ImageRef
			case llm.BlockFile:
				rel = b.FilePath
			}
			if isUploadRef(rel) && !seen[rel] {
				seen[rel] = true
				refs = append(refs, rel)
			}
		}
	}
	// Pending messages have not reached the transcript yet. They hold the
	// same file references while queued, including after a process restart.
	if data, err := os.ReadFile(inboxPath(path)); err == nil && len(data) <= maxInboxFile {
		var pending inboxFile
		if json.Unmarshal(data, &pending) == nil {
			for _, item := range pending.Items {
				if item.Status != "queued" && item.Status != "steering" {
					continue
				}
				for _, part := range item.Parts {
					if part.Type == "file" && isUploadRef(part.Path) && !seen[part.Path] {
						seen[part.Path] = true
						refs = append(refs, part.Path)
					}
				}
			}
		}
	}
	return refs, cwd
}

// isUploadRef reports a workspace-relative path inside uploads/ proper — the
// cache beside the files is the store's own bookkeeping, never an attachment.
func isUploadRef(rel string) bool {
	rest, ok := workspacepaths.SplitUpload(rel)
	return ok && rest != "" && rest != attachCacheDir && !strings.HasPrefix(rest, attachCacheDir+"/")
}

// uploadRefsElsewhere reports which candidates surviving transcripts in the
// same workspace still mention. The mention test is a raw substring over the
// JSONL: it catches message blocks, prose and tool calls with one check, and
// its false positives all err toward keeping the file — the safe side of a
// delete. The cwd filter is what keeps a same-named path in another
// workspace (a different uploads/ entirely) from shielding the file.
func uploadRefsElsewhere(sessionDir, selfID, cwd string, candidates []string) map[string]bool {
	refs := map[string]bool{}
	if len(candidates) == 0 {
		return refs
	}
	for _, dir := range []string{sessionDir, filepath.Join(sessionDir, session.SubagentDirName)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if len(refs) == len(candidates) {
				return refs
			}
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			if strings.TrimSuffix(e.Name(), ".jsonl") == selfID {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil || transcriptCwd(data) != cwd {
				continue
			}
			// Conservatively include the durable pending receipt body as well;
			// the transcript still establishes workspace identity.
			if pending, err := os.ReadFile(inboxPath(filepath.Join(dir, e.Name()))); err == nil && len(pending) <= maxInboxFile {
				data = append(data, pending...)
			}
			for _, rel := range candidates {
				if !refs[rel] && bytes.Contains(data, []byte(rel)) {
					refs[rel] = true
				}
			}
		}
	}
	return refs
}

// transcriptCwd reads just the workspace a transcript ran in, from its meta
// record — everything uploadRefsElsewhere needs before deciding a file is
// worth a full scan.
func transcriptCwd(data []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec session.Record
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if rec.Type == "meta" && rec.Meta != nil {
			return rec.Meta.Cwd
		}
	}
	return ""
}

// gcSessionUploads finishes Delete's job in the workspace: the session's
// uploads go with it, except library materializations and the ones a surviving
// session in the same workspace still references; regenerable caches are
// swept, and the session's ledger retires. Everything here is best-effort —
// the conversation is already deleted, and a stubborn file must not bring
// the delete down with it.
func (m *Manager) gcSessionUploads(sid, cwd string, refs []string) {
	if cwd == "" {
		return
	}
	// Everything below goes through the working directory's handle: a name
	// that leads out of it through a link is not removed, and neither is
	// anything where a link under uploads/ points.
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return
	}
	defer root.Close()
	// The legacy directory can also contain ordinary project files attached by
	// path. Only an upload ledger proves that this session owns one for cleanup.
	legacyLedger := readUploadLedger(root, legacyUploadLedgerName(sid))
	candidates := append(readUploadLedger(root, uploadLedgerName(sid)), legacyLedger...)
	for _, rel := range refs {
		if strings.HasPrefix(rel, UploadsDir+"/") {
			candidates = append(candidates, rel)
		}
	}
	referenced := uploadRefsElsewhere(m.cfg.SessionDir, sid, cwd, candidates)
	removed := map[string]bool{}
	seen := map[string]bool{}
	for _, rel := range candidates {
		// Library materializations are workspace resources, not session-owned
		// uploads. Another composer/subagent can already hold a borrowed path
		// without having sent a message; never implicitly delete that copy.
		if information.IsMaterializedAssetPath(rel) {
			continue
		}
		if seen[rel] || referenced[rel] {
			continue
		}
		seen[rel] = true
		// The ledger is a file in the workspace, so what it lists is whatever
		// was written into it: only an upload goes, as only an upload is
		// noted there.
		name, err := attachRel(rel)
		if err != nil || name != rel || !isUploadRef(name) {
			continue
		}
		// Already-gone counts toward the sweep: the file is missing either
		// way, and its cache entry is an orphan now.
		if err := root.Remove(name); err == nil || os.IsNotExist(err) {
			dir := UploadsDir
			if strings.HasPrefix(name, legacyUploadsDir+"/") {
				dir = legacyUploadsDir
			}
			removed[dir] = true
			pruneEmptyUploadDirs(root, path.Dir(name))
		}
	}
	for dir := range removed {
		sweepUploadCacheIn(root, dir)
	}
	_ = root.Remove(uploadLedgerName(sid))
	if len(legacyLedger) > 0 {
		_ = root.Remove(legacyUploadLedgerName(sid))
	}
}

// A rewind no longer sweeps the uploads the abandoned branch referenced:
// attachments are message-bound, not workspace state, and the withdrawn
// draft rides back to the composer as path chips reusing the same bytes (a
// re-send uploads nothing). Their cleanup is the session's own delete —
// gcSessionUploads, with the same elsewhere test — so nothing leaks past
// the session's lifetime.

// uploadCacheName is the shape of a regenerable cache entry: the content
// hash plus .json (upload metadata) or .txt (vision description). The
// sessions/ ledger directory fails the test, as it must.
var uploadCacheName = regexp.MustCompile(`^[0-9a-f]{64}\.(json|txt)$`)

// sweepUploadCache drops cache entries whose content no longer exists under
// uploads/. Both kinds are fully regenerable — metadata is recomputed at
// upload, descriptions at the next ask — so an orphan entry is the only kind
// this may remove, and removing it can never break anything.
func sweepUploadCache(cwd string) {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return
	}
	defer root.Close()
	sweepUploadCacheIn(root, UploadsDir)
}

func sweepUploadCacheIn(root *os.Root, dir string) {
	cacheDir := path.Join(dir, attachCacheDir)
	live := map[string]bool{}
	_ = fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p == cacheDir {
				return fs.SkipDir
			}
			return nil
		}
		// Only a file that is there counts as content. A link is not hashed:
		// that would read whatever it points at, and keeping or dropping a
		// cache entry by it would say whether a file elsewhere has a given
		// content. A pipe or a device is not opened at all.
		if !d.Type().IsRegular() {
			return nil
		}
		if sum, err := hashFileBeneath(root, p); err == nil {
			live[sum] = true
		}
		return nil
	})
	entries, err := fs.ReadDir(root.FS(), cacheDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !uploadCacheName.MatchString(e.Name()) {
			continue
		}
		if !live[e.Name()[:64]] {
			_ = root.Remove(path.Join(cacheDir, e.Name()))
		}
	}
}

// hashFileBeneath is attachmentHash for a file under an open working
// directory: the content key the metadata and description caches share.
func hashFileBeneath(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
