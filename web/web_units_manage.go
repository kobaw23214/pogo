package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What a conversation's Agent reads and does about the services on it besides
// their source (webunit/agent_manage.go): their data backups and a new one, a
// package of a version written into the conversation's workspace, and what it
// asked their owner for. Putting a backup back, deleting a service and taking
// a secret's value away are asked of the owner (web_units_asks.go).

// webUnitDeliveries is where in a conversation's workspace packages go.
const webUnitDeliveries = "deliveries"

// manage carries out one of those actions; handled is false for any other.
func (l *webUnitLayer) manage(ctx context.Context, work webunit.Work, r webservice.Request) (out any, handled bool, err error) {
	switch r.Action {
	case "backups":
		u, list, err := l.host.AgentBackups(ctx, work, r.ServiceID)
		if err != nil {
			return nil, true, err
		}
		answer := map[string]any{"service_id": u.ID, "name": u.Name, "backups": list.Backups, "limit": list.Limit}
		if list.Restore != nil {
			answer["last_restore"] = list.Restore
		}
		return answer, true, nil
	case "backup":
		u, b, err := l.host.AgentBackupData(ctx, work, r.ServiceID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"service_id": u.ID, "name": u.Name, "backup": b}, true, nil
	case "export":
		out, err := l.export(ctx, work, r)
		return out, true, err
	case "requests":
		asked, err := l.host.AgentAsks(ctx, work)
		return asked, true, err
	case "versions":
		u, versions, whole, total, err := l.host.AgentVersions(ctx, work, r.ServiceID)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"service_id": u.ID, "name": u.Name, "versions": versions, "with_files": whole, "total": total, "kept": webunit.AgentVersionsKept}, true, nil
	case "diff":
		u, d, err := l.host.AgentDiff(ctx, work, r.ServiceID, r.ServiceVersion, r.BaseVersion)
		if err != nil {
			return nil, true, err
		}
		const most = 200
		changes := []map[string]string{}
		for _, c := range d.Changes[:min(len(d.Changes), most)] {
			changes = append(changes, map[string]string{"path": c.Path, "status": c.Status})
		}
		answer := map[string]any{"service_id": u.ID, "name": u.Name, "service_version": d.VersionLabel, "changes": changes}
		// A version made from no other is compared with nothing: every file
		// is added. Said so, rather than with an empty base_version.
		if d.BaseLabel == "" {
			answer["from_empty"] = true
		} else {
			answer["base_version"] = d.BaseLabel
		}
		if len(d.Changes) > most {
			answer["more"] = len(d.Changes) - most
		}
		return answer, true, nil
	}
	return nil, false, nil
}

// export writes a package of a version into the conversation's workspace, under
// a name of its own: one that is there already is not written over.
func (l *webUnitLayer) export(ctx context.Context, work webunit.Work, r webservice.Request) (any, error) {
	kind := r.Package
	if kind == "" {
		kind = webunit.KindSource
	}
	pkg, label, err := l.host.AgentExport(ctx, work, r.ServiceID, kind, r.ServiceVersion)
	if err != nil {
		return nil, err
	}
	defer pkg.Close()
	if l.scope.Workspace == "" {
		return nil, webservice.Fail("FEATURE_UNAVAILABLE", "this conversation has no workspace to put the package in")
	}
	root, err := os.OpenRoot(l.scope.Workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = root.MkdirAll(webUnitDeliveries, 0o700); err != nil {
		return nil, err
	}
	name := filepath.Base(pkg.FileName)
	if name == "." || name == string(filepath.Separator) || !strings.HasSuffix(name, ".zip") {
		name = "service.zip"
	}
	stem := strings.TrimSuffix(name, ".zip")
	var (
		file *os.File
		at   string
	)
	for n := 1; n <= 100; n++ {
		at = path.Join(webUnitDeliveries, name)
		if n > 1 {
			at = path.Join(webUnitDeliveries, fmt.Sprintf("%s-%d.zip", stem, n))
		}
		file, err = root.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	err = pkg.WriteTo(ctx, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(at)
		return nil, err
	}
	info, err := root.Stat(at)
	if err != nil {
		return nil, err
	}
	// An Agent knows a version by what it is called, never by its number.
	return map[string]any{"service_id": pkg.Unit.ID, "name": pkg.Unit.Name, "service_version": label, "package": kind, "path": at, "bytes": info.Size()}, nil
}
