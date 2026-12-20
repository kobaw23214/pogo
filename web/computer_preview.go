package web

import (
	"context"
	"encoding/binary"
	"errors"
	"mime"
	"net/http"
	"time"

	json "github.com/go-json-experiment/json"
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/tools"
)

// An explicit browser viewer lives independently of both a chat turn and
// the agent's display/lease. No preview URL, credentials or image is saved.
type computerViewer struct{ principal, device string }

func (s *Server) stopComputerPreviews(principal, device string) {
	s.computerPreviews.Range(func(key, cancel any) bool {
		v := key.(*computerViewer)
		if v.principal == principal && (device == "" || v.device == device) {
			cancel.(context.CancelFunc)()
		}
		return true
	})
}

type previewOptions struct {
	Agent   string `json:"agent"`
	Quality int    `json:"quality"`
	FPS     int    `json:"fps"`
}

func (q previewOptions) valid() bool {
	if q.Agent == "" || q.Quality < 1 || q.Quality > 3 {
		return false
	}
	switch q.FPS {
	case 1, 3, 5, 10, 15:
		return true
	}
	return false
}

// Re-evaluate the live account and Agent as well as checking the connection
// at the gateway. Long-running streams must not outlive account revocation.
func (s *Server) previewAllowed(r *http.Request, principal, agent string) bool {
	id, ok := identityFrom(r)
	if !ok {
		return false
	}
	current, ok := s.authenticate(r)
	if !ok || current != *id {
		return false
	}
	owner, err := s.eventOwner(r)
	if err != nil || owner.AccountID != principal {
		return false
	}
	a, ok := s.mgr.studio.get(agent)
	return ok && a.Status == "ready" && !a.Deleted && s.authorsStudioAgent(r, agent) && toolSelected(a.Tools, tools.ComputerName)
}

func (s *Server) computerPreview(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.computerOwner(w, r)
	if !ok {
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, cu.ErrDenied)
		return
	}
	var q previewOptions
	if r.URL.RawQuery != "" || json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 1024), &q, json.RejectUnknownMembers(true)) != nil || !q.valid() {
		writeErr(w, http.StatusBadRequest, cu.ErrDenied)
		return
	}
	v := &computerViewer{owner.AccountID, r.PathValue("device")}
	ctx, cancel := context.WithCancel(r.Context())
	s.computerPreviews.Store(v, cancel)
	defer s.computerPreviews.Delete(v)
	defer cancel()
	if !s.previewAllowed(r, v.principal, q.Agent) {
		writeErr(w, http.StatusForbidden, cu.ErrDenied)
		return
	}
	stream, err := s.mgr.cfg.Computers.Gateway.OpenPreview(ctx, v.principal, v.device, q.Quality, q.FPS)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, cu.ErrUnsupported):
			writeErr(w, http.StatusUpgradeRequired, cu.ErrUnsupported)
		case errors.Is(err, context.DeadlineExceeded):
			writeErr(w, http.StatusGatewayTimeout, cu.ErrOffline)
		case errors.Is(err, cu.ErrDenied):
			writeErr(w, http.StatusForbidden, cu.ErrDenied)
		default:
			writeErr(w, http.StatusConflict, cu.ErrOffline)
		}
		return
	}
	defer stream.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "private, no-store, no-transform")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	controller := http.NewResponseController(w)
	defer controller.SetWriteDeadline(time.Time{})
	// Check again before the first frame, then periodically. The gateway
	// cancels immediately on lock, unpair, manager loss or viewer replacement.
	var nextCheck time.Time
	var size [4]byte
	for {
		select {
		case <-ctx.Done():
			return
		case <-stream.Done():
			return
		case data, ok := <-stream.Frames():
			if !ok || len(data) == 0 || len(data) > 2<<20 {
				return
			}
			if !time.Now().Before(nextCheck) {
				if !s.previewAllowed(r, v.principal, q.Agent) {
					return
				}
				nextCheck = time.Now().Add(2 * time.Second)
			}
			select {
			case <-ctx.Done():
				return
			case <-stream.Done():
				return
			default:
			}
			// A slow reader can stall only its own handler. The gateway coalesces
			// into one pending frame, so stale images never build up in a queue.
			_ = controller.SetWriteDeadline(time.Now().Add(4 * time.Second))
			binary.BigEndian.PutUint32(size[:], uint32(len(data)))
			if n, err := w.Write(size[:]); err != nil || n != len(size) {
				return
			}
			if n, err := w.Write(data); err != nil || n != len(data) {
				return
			}
			if controller.Flush() != nil {
				return
			}
			_ = controller.SetWriteDeadline(time.Time{})
		}
	}
}
