package web

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"

	"github.com/yosukeno/pogo/prefs"
	"github.com/yosukeno/pogo/tools"
)

// handleFileUpload puts a file the user dropped onto the file panel into a
// folder of the workspace (ui-details 41: drag onto a folder's row, or "上传到
// 这里" in its menu). A session attachment always lands under uploads/; this
// lands where the user pointed.
//
// It is the attachment upload's rules in another place: the same size limit
// and allowed file types from the settings (plain text always, as the panel's
// editor writes it anyway), the same name cleaning,
// and a name that is taken gets "-2", "-3" rather than replacing a file. The
// folder goes through the same Resolve sandbox as every other panel request,
// and the new file is journaled like the user's own save, so the workspace
// changes view shows it.
func (s *Server) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	p := prefs.Default()
	if loaded, err := prefs.Load(s.prefsPath()); err == nil {
		p = loaded
	}
	maxBytes := int64(effectiveAttachMaxMB(p.AttachmentMaxMB)) << 20
	// The multipart envelope is a little larger than the file it carries.
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+1<<20)
	if err := r.ParseMultipartForm(maxBytes); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	fhs := r.MultipartForm.File["file"]
	if len(fhs) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("no file field"))
		return
	}

	dirRel := r.FormValue("dir")
	if dirRel == "" {
		dirRel = "."
	}
	root := s.requestRoot(r)
	scoped := s.panelRelativePath(r, dirRel)
	dirAbs, err := tools.Resolve(root, scoped)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	files := s.requestFiles(r, root)
	defer files.Close()
	switch info, err := files.Stat(dirAbs); {
	case errors.Is(err, fs.ErrNotExist):
		writeErr(w, http.StatusNotFound, errors.New("folder does not exist: "+dirRel))
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
		return
	case !info.IsDir():
		writeErr(w, http.StatusBadRequest, errors.New("not a folder: "+dirRel))
		return
	}

	f, err := fhs[0].Open()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if int64(len(data)) > maxBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("文件超过 %d MB 上限", maxBytes>>20))
		return
	}
	if len(data) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("空文件"))
		return
	}
	// Text files are let through whatever the attachment setting says: the
	// panel's own editor already writes them. Everything else follows it.
	allowed := map[string]bool{}
	for ext := range effectiveAttachExts(p.AttachmentExts) {
		allowed[ext] = true
	}
	for ext := range attachTextExts {
		allowed[ext] = true
	}
	_, base, ext, err := classifyAttachmentData(fhs[0].Filename, data, allowed, attachTextExts)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// A name that is taken gets a number; the create is exclusive, so a file
	// that appears between the check and the write is not replaced either.
	var final, target string
	for i := 1; i < 1000; i++ {
		final = base + ext
		if i > 1 {
			final = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		target, err = tools.Resolve(root, path.Join(scoped, final))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		created := false
		werr := tools.WithFileMutationLock(target, func() error {
			out, err := files.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			s.mgr.Journal().BeforeChange(target, nil, false)
			if _, err := out.Write(data); err != nil {
				out.Close()
				files.Remove(target)
				return err
			}
			created = true
			return out.Close()
		})
		if errors.Is(werr, fs.ErrExist) {
			continue
		}
		if werr != nil {
			writeErr(w, http.StatusInternalServerError, werr)
			return
		}
		if created {
			break
		}
	}
	info, err := files.Stat(target)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rel := path.Join(dirRel, final)
	if dirRel == "." {
		rel = final
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"path":     filepath.ToSlash(rel),
		"name":     final,
		"size":     info.Size(),
		"mtime_ms": info.ModTime().UnixMilli(),
	})
}
