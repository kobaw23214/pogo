package web

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// Copies of a service's data: made, uploaded, downloaded, put back and deleted.

func (s *Server) webUnitDataRoutes() {
	const prefix = "/api/web-units/{id}/data"
	s.mux.HandleFunc("POST "+prefix+"/backup", s.handleBackUpWebUnit)
	s.mux.HandleFunc("GET "+prefix+"/backups", s.handleWebUnitBackups)
	s.mux.HandleFunc("POST "+prefix+"/backups", s.handleReceiveWebUnitBackup)
	s.mux.HandleFunc("GET "+prefix+"/backups/{bid}", s.handleDownloadWebUnitBackup)
	s.mux.HandleFunc("DELETE "+prefix+"/backups/{bid}", s.handleDeleteWebUnitBackup)
	s.mux.HandleFunc("POST "+prefix+"/restore", s.handleRestoreWebUnit)
}

// webUnitBackupWait is how long a request waits for a copy, which goes on after
// that.
var webUnitBackupWait = 25 * time.Second

// webUnitDataTime is how long a copy may take to arrive.
const webUnitDataTime = 30 * time.Minute

// webUnitOperation is the caller's name for an order, so that it can be given
// again, or a new one.
func webUnitOperation(given string) string {
	if given != "" {
		return given
	}
	return "unit-" + rand.Text()
}

func (s *Server) handleWebUnitBackups(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	list, err := caller.host.DataBackups(r.Context(), caller.owner, r.PathValue("id"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handleBackUpWebUnit makes a copy. One that takes longer than a request is
// waited for is asked for again, under the same name.
func (s *Server) handleBackUpWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Operation string `json:"operation_id"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	operation := webUnitOperation(body.Operation)
	ctx, cancel := context.WithTimeout(r.Context(), webUnitBackupWait)
	defer cancel()
	backup, err := caller.host.BackupData(ctx, caller.owner, r.PathValue("id"), operation, caller.name)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusAccepted, map[string]any{"state": "running", "operation_id": operation})
	case err != nil:
		writeWebUnitErr(w, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"state": "done", "operation_id": operation, "backup": backup})
	}
}

// handleReceiveWebUnitBackup makes a copy of a tar that is uploaded, as a file
// of a form or as the whole body.
func (s *Server) handleReceiveWebUnitBackup(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(webUnitDataTime))
	upload, err := webUnitUpload(r)
	if err != nil {
		writeWebServiceErr(w, http.StatusBadRequest, webservice.Fail(webunit.CodeInvalidArgument, "the form holds no file"))
		return
	}
	backup, err := caller.host.ReceiveDataBackup(r.Context(), caller.owner, r.PathValue("id"), webUnitOperation(r.URL.Query().Get("operation_id")), upload, caller.name)
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"backup": backup})
}

func (s *Server) handleDownloadWebUnitBackup(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	unit, backup, content, err := caller.host.ReadDataBackup(r.Context(), caller.owner, r.PathValue("id"), r.PathValue("bid"))
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	defer content.Close()
	name := unit.Slot + "-data-" + backup.CreatedAt.UTC().Format("20060102-150405") + ".tar"
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"; filename*=UTF-8''"+url.PathEscape(name))
	if _, err = io.Copy(w, content); err != nil {
		// Too late for a status: break the connection, so that what arrived is not
		// taken for a backup.
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleDeleteWebUnitBackup(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	if err := caller.host.DeleteDataBackup(r.Context(), caller.owner, r.PathValue("id"), r.PathValue("bid"), caller.name); err != nil {
		writeWebUnitErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRestoreWebUnit accepts an order to put a copy back. How it goes is in
// the list of copies, and in the service's state.
func (s *Server) handleRestoreWebUnit(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.webUnitCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Backup    string `json:"backup_id"`
		Start     bool   `json:"start"`
		Operation string `json:"operation_id"`
	}
	if !webUnitBody(w, r, 16<<10, &body) {
		return
	}
	unit, restore, err := caller.host.RestoreData(r.Context(), caller.owner, r.PathValue("id"), webunit.Restore{Backup: body.Backup, Start: body.Start, Operation: webUnitOperation(body.Operation), By: caller.name})
	if err != nil {
		writeWebUnitErr(w, err)
		return
	}
	s.writeWebUnit(w, r, caller, http.StatusAccepted, unit, map[string]any{"restore": restore})
}
