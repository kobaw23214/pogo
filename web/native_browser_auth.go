package web

import (
	"errors"
	"net/http"
)

// Keep an explicit retirement response for older clients. Ownership is checked
// before revealing route state; this never creates or contacts a browser worker.
func (s *Server) handleBrowserAuth(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.session(w, r); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeErr(w, http.StatusGone, errors.New("browser credential helpers have been retired; use page actions and devtools in the current browser session"))
}
