package web

import (
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// What one build did not get, as a file to take to a Pogo that reaches the
// repositories ("下载缺失清单" on a build's page). Whoever may read the build
// may have it: it says nothing that the build does not, and nothing of
// anybody else's builds. The list of what all builds missed lately is the
// administrators' (handleMissingWebDependencies).

// writeWebUnitMissing answers GET /api/web-units/{id}/builds/{buildID}/missing.
func (s *Server) writeWebUnitMissing(w http.ResponseWriter, r *http.Request, host *webunit.Host, owner, id, buildID string) {
	build, err := host.Build(r.Context(), owner, id, buildID)
	if err != nil {
		writeWebUnitBuildErr(w, err)
		return
	}
	what, python := "", ""
	if build.Version > 0 {
		what = webUnitWakeLabel(build.VersionLabel, build.Version)
		// The version's own manifest says which Python it was built with; a
		// version that is not kept any more leaves that out.
		if unit, version, err := host.VersionDetail(r.Context(), owner, id, build.Version); err == nil {
			what += " of " + unit.Name
			if version.Manifest.Profile == "python-web" {
				python = version.Manifest.Version
			}
		}
	}
	writeMissingList(w, build.BuildRun, what, python)
}

// writeMissingList writes a build's list of misses. The builds run on this
// machine, as the dependency proxy does.
func writeMissingList(w http.ResponseWriter, run webservice.BuildRun, what, python string) {
	target := webdeps.Target{OS: "linux", Arch: runtime.GOARCH, Python: python}
	name := strings.TrimPrefix(run.ID, "bld_")
	if len(name) > 12 {
		name = name[:12]
	}
	w.Header().Set("Content-Type", "text/tab-separated-values; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pogo-web-deps-missing-`+name+`.tsv"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, webservice.MissingList(run, what, target, time.Now()))
}
