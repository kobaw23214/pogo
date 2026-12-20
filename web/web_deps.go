package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/diff"
	"github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
)

// The dependency proxy of Web services (cmd/pogo-web-deps) as administrators
// see it: the four repositories, its cache, and what builds did not get. The
// accounts of the repositories only go in. They are not logged here, not
// repeated in refusals and not part of any answer.

const (
	maxDependencySettings = 64 << 10
	// Choices of a review name up to as many files as it lists.
	maxReviewChoices = 2*webdeps.MaxReviewFiles*2056 + 4<<10
	// How long, and how much, is read of an archive that was refused: a browser
	// reads the answer to what it sends only when it has sent all of it.
	refusedArchiveTime  = time.Minute
	refusedArchiveBytes = 4 << 30
)

func (s *Server) webDependencyRoutes() {
	const prefix = "/api/web-services/dependencies"
	s.mux.HandleFunc("GET "+prefix, s.admin(s.webDependencies(s.handleWebDependencies)))
	s.mux.HandleFunc("PUT "+prefix+"/repositories/{kind}", s.admin(s.webDependencies(s.handleSetWebDependencies)))
	s.mux.HandleFunc("POST "+prefix+"/repositories/{kind}/test", s.admin(s.webDependencies(s.handleTestWebDependencies)))
	s.mux.HandleFunc("GET "+prefix+"/problems", s.admin(s.webDependencies(s.handleWebDependencyProblems)))
	s.mux.HandleFunc("GET "+prefix+"/cache/export", s.admin(s.webDependencies(s.handleExportWebDependencies)))
	s.mux.HandleFunc("POST "+prefix+"/cache/import", s.admin(s.webDependencies(s.handleImportWebDependencies)))
	s.mux.HandleFunc("POST "+prefix+"/cache/clean", s.admin(s.webDependencies(s.handleCleanWebDependencies)))
	s.mux.HandleFunc("GET "+prefix+"/problems/missing", s.admin(s.webDependencies(s.handleMissingWebDependencies)))
	s.mux.HandleFunc("GET "+prefix+"/cache/review", s.admin(s.webDependencies(s.handleWebDependencyReview)))
	s.mux.HandleFunc("GET "+prefix+"/cache/review/diff", s.admin(s.webDependencies(s.handleWebDependencyReviewDiff)))
	s.mux.HandleFunc("POST "+prefix+"/cache/review/commit", s.admin(s.webDependencies(s.handleCommitWebDependencyReview)))
	s.mux.HandleFunc("DELETE "+prefix+"/cache/review", s.admin(s.webDependencies(s.handleDiscardWebDependencyReview)))
	s.mux.HandleFunc("POST "+prefix+"/fill/plan", s.admin(s.webDependencies(s.handlePlanWebDependencyFill)))
	s.mux.HandleFunc("POST "+prefix+"/fill", s.admin(s.webDependencies(s.handleStartWebDependencyFill)))
	s.mux.HandleFunc("GET "+prefix+"/fill", s.admin(s.webDependencies(s.handleWebDependencyFill)))
	s.mux.HandleFunc("POST "+prefix+"/fill/stop", s.admin(s.webDependencies(s.handleStopWebDependencyFill)))
	s.mux.HandleFunc("GET "+prefix+"/fill/export", s.admin(s.webDependencies(s.handleExportWebDependencyFill)))
}

// withFeatures refuses what a proxy of an older version would not do as asked:
// it would ignore the options that it does not know of.
func withFeatures(ctx context.Context, client *webdeps.Client, features ...string) error {
	if len(features) == 0 {
		return nil
	}
	state, err := client.State(ctx)
	if err != nil {
		return err
	}
	for _, feature := range features {
		if !slices.Contains(state.Features, feature) {
			return &webdeps.Error{Code: "PROXY_TOO_OLD", Message: "the dependency proxy is of an older version that cannot do this: update it", Details: map[string]string{"feature": feature}}
		}
	}
	return nil
}

// webDependencies answers for a deployment that has no dependency proxy.
func (s *Server) webDependencies(next func(*webdeps.Client, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		client := s.mgr.cfg.WebDependencies
		if client == nil {
			writeWebServiceErr(w, http.StatusServiceUnavailable, webservice.Fail("FEATURE_DISABLED", "the dependency proxy is not configured on this deployment"))
			return
		}
		next(client, w, r)
	}
}

// auditWebDependencies keeps who has changed what. An address may have a token
// in it, so that none is part of this.
func (s *Server) auditWebDependencies(r *http.Request, what string) {
	if s.opts.Logger == nil {
		return
	}
	who := "the operator"
	if id, ok := identityFrom(r); ok && id.Username != "" {
		who = id.Username
	}
	s.opts.Logger.Printf("web dependencies: %s %s", who, what)
}

func writeWebDependencyErr(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *webdeps.Error
	switch {
	case errors.As(err, &refusal):
	case r.Context().Err() != nil:
		return // whoever asked has gone
	case errors.Is(err, context.DeadlineExceeded):
		refusal = &webdeps.Error{Code: webdeps.CodeUnavailable, Message: "the dependency proxy did not answer in time"}
	default:
		refusal = &webdeps.Error{Code: "INTERNAL", Message: "the dependency proxy could not be asked"}
	}
	status := http.StatusBadGateway
	switch refusal.Code {
	case webdeps.CodeInvalidRequest, webdeps.CodeInvalidRepository, webdeps.CodeInvalidArchive, webdeps.CodeNotText, webdeps.CodeNothingToFill:
		status = http.StatusBadRequest
	case webdeps.CodeAccountElsewhere, webdeps.CodeBusy, webdeps.CodeCacheLimit, webdeps.CodeReviewWaiting, "PROXY_TOO_OLD":
		status = http.StatusConflict
	case "NOT_FOUND", webdeps.CodeNoReview, webdeps.CodeNoFill:
		status = http.StatusNotFound
	case webdeps.CodeUnavailable:
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{"error": refusal.Message, "code": refusal.Code, "details": refusal.Details})
}

// readWebDependencies reads a request without repeating what is wrong with it.
func readWebDependencies(w http.ResponseWriter, r *http.Request, value any) bool {
	return readWebDependenciesUpTo(w, r, value, maxDependencySettings)
}

func readWebDependenciesUpTo(w http.ResponseWriter, r *http.Request, value any, most int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, most))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(value)
	if err == nil {
		if _, trailing := decoder.Token(); trailing != io.EOF {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		writeWebDependencyErr(w, r, &webdeps.Error{Code: webdeps.CodeInvalidRequest, Message: "the request cannot be read"})
		return false
	}
	return true
}

func (s *Server) handleWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	state, err := client.State(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleSetWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var settings webdeps.RepositorySettings
	if !readWebDependencies(w, r, &settings) {
		return
	}
	repository, err := client.SetRepository(r.Context(), webdeps.Kind(r.PathValue("kind")), settings)
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	account := "kept its account"
	switch {
	case !repository.Account.Saved:
		account = "it has no account"
	case settings.Account != nil:
		account = "entered an account"
	}
	s.auditWebDependencies(r, fmt.Sprintf("set the %s repository, %s", repository.Kind, account))
	writeJSON(w, http.StatusOK, repository)
}

func (s *Server) handleTestWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var request webdeps.TestRequest
	if !readWebDependencies(w, r, &request) {
		return
	}
	check, err := client.TestRepository(r.Context(), webdeps.Kind(r.PathValue("kind")), request)
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

// handleWebDependencyProblems is what builds did not get lately. What is there
// by now (Present) is listed until a build begins after it was missed: until
// then it says what was filled in, and after it the build has had it.
func (s *Server) handleWebDependencyProblems(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	problems, err := client.Problems(r.Context(), "", time.Time{})
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	if last := s.mgr.lastBuild.Load(); last != 0 {
		since := time.Unix(0, last)
		problems = slices.DeleteFunc(problems, func(p webdeps.Problem) bool { return p.Present && p.At.Before(since) })
	}
	writeJSON(w, http.StatusOK, map[string]any{"problems": problems})
}

// noteBuild remembers when the latest build run began.
func (m *Manager) noteBuild(created time.Time) {
	at := created.UnixNano()
	for {
		last := m.lastBuild.Load()
		if created.IsZero() || at <= last || m.lastBuild.CompareAndSwap(last, at) {
			return
		}
	}
}

func (s *Server) handleCleanWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var request webdeps.CleanRequest
	if !readWebDependencies(w, r, &request) {
		return
	}
	var err error
	if request.Scope != "" && request.Scope != webdeps.ScopeCache {
		err = withFeatures(r.Context(), client, webdeps.FeatureBaseLibrary)
	}
	var result webdeps.CleanResult
	if err == nil {
		result, err = client.Clean(r.Context(), request)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	s.auditWebDependencies(r, fmt.Sprintf("cleaned the %s, %d entries", cleaned(request.Scope), result.Entries))
	writeJSON(w, http.StatusOK, result)
}

// handleExportWebDependencies sends the cache as a file. One that was cut off
// is refused by an import; the connection ends so that the browser says so too.
func (s *Server) handleExportWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var kinds []webdeps.Kind
	for _, kind := range r.URL.Query()["kind"] {
		kinds = append(kinds, webdeps.Kind(kind))
	}
	scope := r.URL.Query().Get("scope")
	var err error
	if scope != "" && scope != webdeps.ScopeAll {
		err = withFeatures(r.Context(), client, webdeps.FeatureBaseLibrary)
	}
	var archive io.ReadCloser
	if err == nil {
		archive, err = client.Export(r.Context(), scope, kinds...)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	defer archive.Close()
	s.auditWebDependencies(r, "exports the "+cleaned(scope))
	name := "pogo-web-deps-"
	if scope == webdeps.ScopeBase {
		name += "base-"
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+time.Now().Format("20060102-1504")+`.tar"`)
	if _, err := io.Copy(w, archive); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) handleImportWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/x-tar" {
		writeWebDependencyErr(w, r, &webdeps.Error{Code: webdeps.CodeInvalidRequest, Message: "an exported cache is sent as application/x-tar"})
		return
	}
	query := r.URL.Query()
	// summary: a local repository waits for a look at what was made of it. An
	// older proxy ignores it, and refuses a local repository as an archive that
	// is not an export.
	options := webdeps.ImportOptions{Base: query.Get("base") == "1", Conflicts: query.Get("conflicts"), Summary: query.Get("summary") == "1"}
	var features []string
	if options.Base || options.Conflicts == webdeps.ConflictsTake {
		features = append(features, webdeps.FeatureBaseLibrary)
	}
	if options.Conflicts == webdeps.ConflictsReview {
		features = append(features, webdeps.FeatureImportReview)
	}
	control := http.NewResponseController(w)
	_ = control.EnableFullDuplex() // reading goes on after an answer
	err := withFeatures(r.Context(), client, features...)
	var result webdeps.ImportResult
	if err == nil {
		result, err = client.Import(r.Context(), r.Body, options)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		_ = control.Flush()
		_ = control.SetReadDeadline(time.Now().Add(refusedArchiveTime))
		_, _ = io.CopyN(io.Discard, r.Body, refusedArchiveBytes)
		return
	}
	what := "a cache"
	if result.Local != nil {
		what = "a local repository (" + localForms(result.Local) + ")"
	}
	switch {
	case result.Review != nil:
		s.auditWebDependencies(r, fmt.Sprintf("imported %s to be reviewed, %d files are here with other content", what, result.Review.Conflicts))
	case options.Base:
		s.auditWebDependencies(r, fmt.Sprintf("imported %s into the base library, %d entries added, %d merged", what, result.Added, result.Merged))
	default:
		s.auditWebDependencies(r, fmt.Sprintf("imported %s, %d entries added", what, result.Added))
	}
	writeJSON(w, http.StatusOK, result)
}

// localForms names what a local repository was found to be, for the log.
func localForms(local *webdeps.LocalSummary) string {
	var forms []string
	for _, form := range local.Forms {
		forms = append(forms, fmt.Sprintf("%s: %d files", form.Form, form.Files))
	}
	return strings.Join(forms, ", ")
}

// cleaned names a scope in the log.
func cleaned(scope string) string {
	switch scope {
	case webdeps.ScopeBase:
		return "base library"
	case webdeps.ScopeAll:
		return "cache and the base library"
	}
	return "cache"
}

func (s *Server) handleWebDependencyReview(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	review, err := client.Review(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, review)
}

// handleWebDependencyReviewDiff compares the two files of a conflict as the
// rest of the Web UI compares files (DiffView).
func (s *Server) handleWebDependencyReviewDiff(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	texts, err := client.ReviewTexts(r.Context(), query.Get("id"), query.Get("key"))
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	// What is different, with two lines on each side (ui-details 63).
	shown, _ := diff.Display(texts.Here, texts.Import, reviewContext)
	added, removed := diff.Stat(texts.Here, texts.Import)
	writeJSON(w, http.StatusOK, map[string]any{"key": texts.Key, "diff": shown, "added": added, "removed": removed})
}

func (s *Server) handleCommitWebDependencyReview(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var choices webdeps.ReviewChoices
	if !readWebDependenciesUpTo(w, r, &choices, maxReviewChoices) {
		return
	}
	// An older proxy would refuse a choice of where it goes as a request that
	// cannot be read.
	var err error
	if choices.Base != nil {
		err = withFeatures(r.Context(), client, webdeps.FeatureLocalRepositories)
	}
	var result webdeps.ImportResult
	if err == nil {
		result, err = client.Commit(r.Context(), choices)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	where := ""
	if choices.Base != nil && *choices.Base {
		where = " into the base library"
	}
	s.auditWebDependencies(r, fmt.Sprintf("committed a reviewed import%s, %d entries added, %d files taken in place of those here, %d kept", where, result.Added, result.Took, result.Kept))
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleDiscardWebDependencyReview(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	if err := client.Discard(r.Context(), r.URL.Query().Get("id")); err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	s.auditWebDependencies(r, "discarded an import that waited to be reviewed")
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleMissingWebDependencies is what builds did not get lately, as a file to
// take to where the repositories can be reached: one line of each thing that
// was asked for, the latest first.
func (s *Server) handleMissingWebDependencies(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	problems, err := client.Problems(r.Context(), "", time.Time{})
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	type missing struct {
		kind, path, code string
		count            int
		last             time.Time
	}
	var list []*missing
	seen := map[string]*missing{}
	for _, p := range problems { // the latest first
		if p.Code == webdeps.ProblemStale || p.Present {
			continue // the build got what was in the cache, or it is there by now
		}
		key := string(p.Kind) + " " + p.Path
		if m := seen[key]; m != nil {
			m.count += p.Count
			continue
		}
		m := &missing{kind: string(cmp.Or(p.Kind, "-")), path: p.Path, code: p.Code, count: p.Count, last: p.At}
		seen[key] = m
		list = append(list, m)
	}
	var out strings.Builder
	out.WriteString("# pogo-web-deps missing list: what builds did not get lately (the proxy keeps the latest 500 failures)\n")
	out.WriteString("# created " + time.Now().UTC().Format(time.RFC3339) + fmt.Sprintf(", %d lines\n", len(list)))
	// The machine, which a fill elsewhere is for (internal/webdeps readMissing).
	platform, pythons := s.buildMachine()
	out.WriteString("# platform: " + platform + "\n")
	if len(pythons) > 0 {
		out.WriteString("# python: " + strings.Join(pythons, " ") + "\n")
	}
	out.WriteString("# kind\tpath that was asked for\tlast reason\ttimes\tlast time\n")
	for _, m := range list {
		fmt.Fprintf(&out, "%s\t%s\t%s\t%d\t%s\n", m.kind, tsvField(m.path), m.code, m.count, m.last.UTC().Format(time.RFC3339))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pogo-web-deps-missing-`+time.Now().Format("20060102-1504")+`.tsv"`)
	_, _ = io.WriteString(w, out.String())
}

// A fill gets elsewhere what builds here did not get: what the list of misses
// of an installation without a network, and the lock files and projects of its
// services, name. Its files come as JSON, read by the browser.
const maxFillRequest = webdeps.MaxFillBytes + 1<<20

func (s *Server) handlePlanWebDependencyFill(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var request webdeps.FillRequest
	if !readWebDependenciesUpTo(w, r, &request, maxFillRequest) {
		return
	}
	err := withFeatures(r.Context(), client, webdeps.FeatureFill)
	var plan webdeps.FillPlan
	if err == nil {
		plan, err = client.PlanFill(r.Context(), request)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleStartWebDependencyFill(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	var request webdeps.FillRequest
	if !readWebDependenciesUpTo(w, r, &request, maxFillRequest) {
		return
	}
	err := withFeatures(r.Context(), client, webdeps.FeatureFill)
	var fill webdeps.Fill
	if err == nil {
		fill, err = client.StartFill(r.Context(), request)
	}
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	s.auditWebDependencies(r, fmt.Sprintf("began a fill of %d files for %s/%s", len(request.Files), request.Target.OS, request.Target.Arch))
	writeJSON(w, http.StatusOK, fill)
}

func (s *Server) handleWebDependencyFill(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	fill, err := client.Fill(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fillView{fill, fillExportName(fill)})
}

func (s *Server) handleStopWebDependencyFill(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	fill, err := client.StopFill(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	s.auditWebDependencies(r, "stopped a fill")
	writeJSON(w, http.StatusOK, fillView{fill, fillExportName(fill)})
}

// fillView is a fill as the page has it: with the name that the file of its
// export has, which the page says before it is downloaded.
type fillView struct {
	webdeps.Fill
	ExportName string `json:"export_name,omitempty"`
}

// fillExportName names the export of a fill that has ended by when it ended;
// one that goes on has none yet.
func fillExportName(fill webdeps.Fill) string {
	if fill.State == webdeps.FillRunning || fill.Finished.IsZero() {
		return ""
	}
	return "pogo-web-deps-fill-" + fill.Finished.Local().Format("20060102-1504") + ".tar"
}

// handleExportWebDependencyFill sends what the last fill got as a file that
// an import takes. One that was cut off is refused by an import.
func (s *Server) handleExportWebDependencyFill(client *webdeps.Client, w http.ResponseWriter, r *http.Request) {
	fill, err := client.Fill(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	archive, err := client.ExportFill(r.Context())
	if err != nil {
		writeWebDependencyErr(w, r, err)
		return
	}
	defer archive.Close()
	s.auditWebDependencies(r, "exports what a fill got")
	name := cmp.Or(fillExportName(fill), "pogo-web-deps-fill-"+time.Now().Format("20060102-1504")+".tar")
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if _, err := io.Copy(w, archive); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// reviewContext is how many unchanged lines a review's comparison has on each
// side of what is different.
const reviewContext = 2

// buildMachine is what builds here run on: the platform of the runner's
// images (of this process where they do not say, or differ), and the versions
// of Python that its Python images have, as "3.11".
func (s *Server) buildMachine() (platform string, pythons []string) {
	if s.mgr.cfg.WebServices == nil {
		return machineOf(nil)
	}
	return machineOf(s.mgr.cfg.WebServices.Capabilities().Profiles)
}

// machineOf is the platform and the Pythons that a runner's profiles say.
func machineOf(profiles []webservice.ProfileInfo) (platform string, pythons []string) {
	arch := runtime.GOARCH
	arches := map[string]bool{}
	for _, row := range profiles {
		if row.Arch != "" {
			arches[row.Arch] = true
		}
		if strings.HasPrefix(row.Profile, "python") {
			if m := pythonMinor.FindStringSubmatch(row.Version); m != nil && !slices.Contains(pythons, m[1]) {
				pythons = append(pythons, m[1])
			}
		}
	}
	if len(arches) == 1 {
		for one := range arches {
			arch = one
		}
	}
	slices.Sort(pythons)
	return "linux/" + arch, pythons
}

// pythonMinor is the first two numbers of a version of Python.
var pythonMinor = regexp.MustCompile(`^(3\.\d{1,2})(?:[.-].*)?$`)

// tsvField keeps a field of a line within it.
func tsvField(text string) string {
	return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(text)
}
