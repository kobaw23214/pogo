package webdeps

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

const (
	maxRequest = 256 << 10
	// Choices name up to as many files as a review lists, each up to maxPath.
	maxChoices = 2*api.MaxReviewFiles*(maxPath+8) + 4<<10
	// How long, and how much, is read of an archive that was refused, so that
	// who sends it gets to read why.
	refusedTime  = time.Minute
	refusedBytes = 4 << 30

	maxUnused = 10 * 366 * 24 * 3600 // seconds
)

// Admin is the handler of the management interface. Nothing but the main
// process should be able to connect to its listener; the token is asked for all
// the same.
func (p *Proxy) Admin(token string) (http.Handler, error) {
	if len(token) < api.MinToken {
		return nil, errors.New("the token of the management interface must have at least 32 characters")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/state", p.adminState)
	mux.HandleFunc("PUT /v1/repositories/{kind}", p.adminSet)
	mux.HandleFunc("POST /v1/repositories/{kind}/test", p.adminTest)
	mux.HandleFunc("GET /v1/problems", p.adminProblems)
	mux.HandleFunc("POST /v1/versions", p.adminVersions)
	mux.HandleFunc("GET /v1/cache/export", p.adminExport)
	mux.HandleFunc("POST /v1/cache/import", p.adminImport)
	mux.HandleFunc("POST /v1/cache/clean", p.adminClean)
	mux.HandleFunc("GET /v1/cache/review", p.adminReview)
	mux.HandleFunc("GET /v1/cache/review/texts", p.adminReviewTexts)
	mux.HandleFunc("POST /v1/cache/review/commit", p.adminCommit)
	mux.HandleFunc("DELETE /v1/cache/review", p.adminDiscard)
	mux.HandleFunc("POST /v1/fill/plan", p.adminFillPlan)
	mux.HandleFunc("POST /v1/fill", p.adminFillStart)
	mux.HandleFunc("GET /v1/fill", p.adminFill)
	mux.HandleFunc("POST /v1/fill/stop", p.adminFillStop)
	mux.HandleFunc("GET /v1/fill/export", p.adminFillExport)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		adminRefuse(w, &api.Error{Code: "NOT_FOUND", Message: "there is nothing here"})
	})
	want := sha256.Sum256([]byte("Bearer " + token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer p.mistakes()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		given := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(given[:], want[:]) != 1 {
			adminRefuse(w, &api.Error{Code: api.CodePermissionDenied, Message: "the token is missing or wrong"})
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

// validScope: empty, or one of the three.
func validScope(scope string) bool {
	return scope == "" || scope == api.ScopeCache || scope == api.ScopeBase || scope == api.ScopeAll
}

func adminAnswer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func adminRefuse(w http.ResponseWriter, err error) {
	var known *api.Error
	if !errors.As(err, &known) {
		known = &api.Error{Code: "INTERNAL", Message: "the dependency proxy failed"}
	}
	status := http.StatusInternalServerError
	switch known.Code {
	case "NOT_FOUND", api.CodeNoReview, api.CodeNoFill:
		status = http.StatusNotFound
	case api.CodeInvalidRequest, api.CodeInvalidRepository, api.CodeInvalidArchive, api.CodeNotText, api.CodeNothingToFill:
		status = http.StatusBadRequest
	case api.CodeAccountElsewhere, api.CodeBusy, api.CodeCacheLimit, api.CodeReviewWaiting:
		status = http.StatusConflict
	case api.CodePermissionDenied:
		status = http.StatusUnauthorized
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]*api.Error{"error": known})
}

// fail refuses, and keeps what is nobody's business but the log's in the log.
func (p *Proxy) fail(w http.ResponseWriter, r *http.Request, err error) {
	var known *api.Error
	if !errors.As(err, &known) && r.Context().Err() == nil {
		p.opts.Logf("%s %s failed: %v", r.Method, r.URL.Path, err)
	}
	adminRefuse(w, err)
}

func invalidRequest(message string) *api.Error {
	return &api.Error{Code: api.CodeInvalidRequest, Message: message}
}

// adminRead reads a request. What is wrong with it is not repeated: there may
// be an account in it.
func adminRead(w http.ResponseWriter, r *http.Request, value any) error {
	return adminReadUpTo(w, r, value, maxRequest)
}

func adminReadUpTo(w http.ResponseWriter, r *http.Request, value any, most int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, most))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return invalidRequest("the request cannot be read")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return invalidRequest("there is more than one thing in the request")
	}
	return nil
}

func kindOf(text string) (api.Kind, error) {
	if kind := api.Kind(text); slices.Contains(api.Kinds, kind) {
		return kind, nil
	}
	return "", invalidRequest("there is no such kind of repositories")
}

func (p *Proxy) adminState(w http.ResponseWriter, r *http.Request) {
	state := api.State{Cache: p.cache.usage(), Features: []string{api.FeatureBaseLibrary, api.FeatureImportReview, api.FeatureFill, api.FeatureLocalRepositories, api.FeatureVersions, api.FeatureImportSummary}, Review: p.cache.reviewSummary()}
	if p.seeds != nil {
		state.Seeds = p.seeds.view()
	}
	for _, kind := range api.Kinds {
		state.Repositories = append(state.Repositories, p.settings.view(kind))
	}
	adminAnswer(w, state)
}

func (p *Proxy) adminSet(w http.ResponseWriter, r *http.Request) {
	kind, err := kindOf(r.PathValue("kind"))
	var in api.RepositorySettings
	if err == nil {
		err = adminRead(w, r, &in)
	}
	var repository api.Repository
	if err == nil {
		repository, err = p.settings.set(kind, in)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, repository)
}

func (p *Proxy) adminTest(w http.ResponseWriter, r *http.Request) {
	kind, err := kindOf(r.PathValue("kind"))
	var in api.TestRequest
	if err == nil {
		err = adminRead(w, r, &in)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	since := p.settings.updatedAt(kind)
	up, err := p.settings.draft(kind, in.Settings)
	if err != nil {
		p.fail(w, r, err)
		return
	}
	if up == nil {
		adminAnswer(w, api.Check{At: p.opts.now().UTC(), Code: api.CheckNotConfigured, Message: "there is no address to test"})
		return
	}
	defer up.client.CloseIdleConnections()
	check := p.test(r.Context(), up)
	if in.Settings == nil && r.Context().Err() == nil {
		p.settings.tested(kind, since, check)
	}
	adminAnswer(w, check)
}

func (p *Proxy) adminProblems(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var since time.Time
	if text := query.Get("since"); text != "" {
		var err error
		if since, err = time.Parse(time.RFC3339Nano, text); err != nil {
			p.fail(w, r, invalidRequest("since is not a time"))
			return
		}
	}
	problems := p.problems.list(query.Get("client"), since)
	for i := range problems {
		problems[i].Present = p.missedPresent(problems[i])
	}
	adminAnswer(w, problems)
}

// missedPresent: what a problem was about is in the cache now.
func (p *Proxy) missedPresent(problem api.Problem) bool {
	rest, ok := strings.CutPrefix(problem.Path, "/"+string(problem.Kind)+"/")
	if !ok || strings.HasSuffix(rest, "...") {
		return false
	}
	key, _ := fillKey(fillThing{kind: problem.Kind, path: rest})
	if key == "" {
		return false
	}
	if p.cache.has(key) {
		return true
	}
	// npm's documents: the other form is as good.
	if q, ok := parseNPM(rest); problem.Kind == api.NPM && ok && q.file == "" {
		return p.cache.has(npmKey(q.name, false))
	}
	return false
}

func (p *Proxy) adminFillPlan(w http.ResponseWriter, r *http.Request) {
	var request api.FillRequest
	err := adminReadUpTo(w, r, &request, api.MaxFillBytes+1<<20)
	var plan api.FillPlan
	if err == nil {
		plan, err = p.planFill(request)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, plan)
}

func (p *Proxy) adminFillStart(w http.ResponseWriter, r *http.Request) {
	var request api.FillRequest
	err := adminReadUpTo(w, r, &request, api.MaxFillBytes+1<<20)
	var fill api.Fill
	if err == nil {
		fill, err = p.startFill(request)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, fill)
}

func (p *Proxy) adminFill(w http.ResponseWriter, r *http.Request) {
	fill, err := p.fillState()
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, fill)
}

func (p *Proxy) adminFillStop(w http.ResponseWriter, r *http.Request) {
	fill, err := p.stopFill()
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, fill)
}

func (p *Proxy) adminFillExport(w http.ResponseWriter, r *http.Request) {
	p.fillMu.Lock()
	j := p.fill
	p.fillMu.Unlock()
	if j == nil {
		p.fail(w, r, &api.Error{Code: api.CodeNoFill, Message: "there has been no fill since the proxy started"})
		return
	}
	plan, err := p.cache.planNames(r.Context(), j.exportNames())
	if err != nil {
		p.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	if err := p.cache.export(r.Context(), w, plan); err != nil {
		if r.Context().Err() == nil {
			p.opts.Logf("fill: the export failed: %v", err)
		}
		panic(http.ErrAbortHandler)
	}
	p.opts.Logf("fill: exported, up to %d entries, %d MiB", len(plan.names), plan.about.Bytes>>20)
}

func (p *Proxy) adminClean(w http.ResponseWriter, r *http.Request) {
	var in api.CleanRequest
	err := adminRead(w, r, &in)
	for _, kind := range in.Kinds {
		if err == nil {
			_, err = kindOf(string(kind))
		}
	}
	if err == nil && (in.UnusedSeconds < 0 || in.UnusedSeconds > maxUnused) {
		err = invalidRequest("unused_seconds is out of range")
	}
	if err == nil && !validScope(in.Scope) {
		err = invalidRequest("scope is cache, base or all")
	}
	var result api.CleanResult
	if err == nil {
		result, err = p.cache.clean(r.Context(), in.Kinds, time.Duration(in.UnusedSeconds)*time.Second, in.Scope)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	p.opts.Logf("cache: cleaned, removed %d entries, %d MiB", result.Entries, result.Bytes>>20)
	adminAnswer(w, result)
}

func (p *Proxy) adminExport(w http.ResponseWriter, r *http.Request) {
	kinds := []api.Kind{}
	for _, text := range r.URL.Query()["kind"] {
		kind, err := kindOf(text)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		kinds = append(kinds, kind)
	}
	if len(kinds) == 0 {
		kinds = api.Kinds
	}
	// The whole cache unless asked for a part of it (the base library, or what else there is).
	scope := r.URL.Query().Get("scope")
	if scope != "" && !validScope(scope) {
		p.fail(w, r, invalidRequest("scope is cache, base or all"))
		return
	}
	plan, err := p.cache.planExport(r.Context(), kinds, scope)
	if err != nil {
		p.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	if err := p.cache.export(r.Context(), w, plan); err != nil {
		if r.Context().Err() == nil {
			p.opts.Logf("cache: the export failed: %v", err)
		}
		panic(http.ErrAbortHandler) // so that it does not look whole
	}
	p.opts.Logf("cache: exported, up to %d entries, %d MiB", len(plan.names), plan.about.Bytes>>20)
}

func (p *Proxy) adminImport(w http.ResponseWriter, r *http.Request) {
	if media := r.Header.Get("Content-Type"); media != "application/x-tar" {
		p.fail(w, r, invalidRequest("an exported cache is application/x-tar"))
		return
	}
	query := r.URL.Query()
	options := api.ImportOptions{Base: query.Get("base") == "1" || query.Get("base") == "true", Conflicts: query.Get("conflicts"), Summary: query.Get("summary") == "1"}
	switch options.Conflicts {
	case "", api.ConflictsKeep, api.ConflictsTake, api.ConflictsReview:
	default:
		p.fail(w, r, invalidRequest("conflicts is keep, take or review"))
		return
	}
	// Reading goes on after an answer.
	control := http.NewResponseController(w)
	_ = control.EnableFullDuplex()
	body := &countingReader{r: r.Body}
	result, err := p.cache.takeIn(r.Context(), body, options)
	if err != nil {
		p.fail(w, r, err)
		if body.n > 0 {
			_ = control.Flush()
			_ = control.SetReadDeadline(time.Now().Add(refusedTime))
			_, _ = io.CopyN(io.Discard, r.Body, refusedBytes)
		}
		return
	}
	if result.Review == nil {
		p.logImport(result)
	}
	adminAnswer(w, result)
}

func (p *Proxy) logImport(result api.ImportResult) {
	what := "imported"
	if result.Local != nil {
		what = "imported a local repository (" + localForms(result.Local) + ")"
	}
	p.opts.Logf("cache: %s, %d entries added, %d present, %d kept as they are here, %d taken in place of those here, %d lists merged, %d in the base library, %d MiB",
		what, result.Added, result.Present, result.Kept, result.Took, result.Merged, result.Base, result.Bytes>>20)
}

func (p *Proxy) adminReview(w http.ResponseWriter, r *http.Request) {
	review, err := p.cache.reviewOf()
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, review)
}

func (p *Proxy) adminReviewTexts(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	texts, err := p.cache.reviewTexts(query.Get("id"), query.Get("key"))
	if err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, texts)
}

func (p *Proxy) adminCommit(w http.ResponseWriter, r *http.Request) {
	var choices api.ReviewChoices
	err := adminReadUpTo(w, r, &choices, maxChoices)
	var result api.ImportResult
	if err == nil {
		result, err = p.cache.commit(choices)
	}
	if err != nil {
		p.fail(w, r, err)
		return
	}
	p.logImport(result)
	adminAnswer(w, result)
}

func (p *Proxy) adminDiscard(w http.ResponseWriter, r *http.Request) {
	if err := p.cache.dropReview(r.URL.Query().Get("id")); err != nil {
		p.fail(w, r, err)
		return
	}
	adminAnswer(w, struct{}{})
}

type countingReader struct {
	r io.Reader
	n int64
}

func (r *countingReader) Read(data []byte) (int, error) {
	n, err := r.r.Read(data)
	r.n += int64(n)
	return n, err
}

// ReadOrCreateToken reads the token of the management interface, and makes one
// if there is no file yet.
func ReadOrCreateToken(file string) (string, error) {
	token, err := api.ReadToken(file)
	if !errors.Is(err, fs.ErrNotExist) {
		return token, err
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	// Whole, or not at all; and not in place of one that another has made.
	f, err := os.CreateTemp(filepath.Dir(file), ".token-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(hex.EncodeToString(random) + "\n")
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Link(f.Name(), file)
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	return api.ReadToken(file)
}
