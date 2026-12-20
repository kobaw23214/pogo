package web

// Account avatars. Each account may upload one image; everyone signed in sees
// it beside that account's name — room lines and requests, the member list,
// the Studio's account chip. Without one, the interface draws the first
// character of the name.
//
// Files live under <session dir>/.avatars/, the persistent data volume
// (users.json may be a single bind-mounted file whose directory is not), one
// file per account keyed by a hash of the name. The type is sniffed from the
// bytes and must be PNG, JPEG, GIF or WebP: SVG is refused, since an image a
// browser runs scripts in is not an avatar. The interface crops and shrinks a
// picture before uploading, so the size cap only stops misuse.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const avatarMaxBytes = 1 << 20

var avatarTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

func (s *Server) avatarRoutes() {
	s.mux.HandleFunc("GET /api/avatars", s.handleAvatarIndex)
	s.mux.HandleFunc("GET /api/avatars/{username}", s.handleAvatarGet)
	s.mux.HandleFunc("PUT /api/me/avatar", s.handleAvatarPut)
	s.mux.HandleFunc("DELETE /api/me/avatar", s.handleAvatarDelete)
}

func (s *Server) avatarPath(username string) string {
	sum := sha256.Sum256([]byte("avatar:" + username))
	return filepath.Join(s.mgr.cfg.SessionDir, ".avatars", hex.EncodeToString(sum[:]))
}

// avatarVersion is the file's modification time: the interface puts it in
// the image URL, so a new picture is a new URL and the old one may be cached.
func avatarVersion(info os.FileInfo) int64 { return info.ModTime().UnixNano() }

// avatarOwner is the account a request speaks for, when accounts exist.
func (s *Server) avatarOwner(r *http.Request) (string, bool) {
	if !s.multiuser() {
		return "", false
	}
	id, ok := identityFrom(r)
	if !ok || !id.Local || id.Username == "" {
		return "", false
	}
	return id.Username, true
}

// handleAvatarIndex answers which accounts have an avatar and its version:
// {"avatars": {"alice": 1731...}}. Account names are no secret among signed-in
// accounts (the member search lists them too).
func (s *Server) handleAvatarIndex(w http.ResponseWriter, r *http.Request) {
	out := map[string]int64{}
	if s.multiuser() {
		for _, name := range s.auth.usernames() {
			if info, err := os.Stat(s.avatarPath(name)); err == nil && info.Mode().IsRegular() {
				out[name] = avatarVersion(info)
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"avatars": out})
}

func (s *Server) handleAvatarGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("username")
	if !s.multiuser() || !s.auth.hasUser(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.avatarPath(name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	kind := http.DetectContentType(head[:n])
	if !avatarTypes[kind] {
		http.NotFound(w, r)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	// The URL carries the version, so a cached copy is never a stale one.
	w.Header().Set("Cache-Control", "private, max-age=604800")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func (s *Server) handleAvatarPut(w http.ResponseWriter, r *http.Request) {
	name, ok := s.avatarOwner(r)
	if !ok {
		http.Error(w, "avatars belong to accounts", http.StatusNotFound)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, avatarMaxBytes))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "avatar must be at most 1 MB", "code": "avatar_too_large"})
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !avatarTypes[http.DetectContentType(data)] {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "avatar must be a PNG, JPEG, GIF or WebP image", "code": "avatar_type"})
		return
	}
	path := s.avatarPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".avatar-*.tmp")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0o600); err == nil {
		_, err = io.Copy(tmp, bytes.NewReader(data))
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A replacement within the same clock tick must still be a new version.
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	info, err := os.Stat(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": avatarVersion(info)})
}

func (s *Server) handleAvatarDelete(w http.ResponseWriter, r *http.Request) {
	name, ok := s.avatarOwner(r)
	if !ok {
		http.Error(w, "avatars belong to accounts", http.StatusNotFound)
		return
	}
	if err := os.Remove(s.avatarPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
