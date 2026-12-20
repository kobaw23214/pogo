package webservice

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/webdeps"
)

// missingIndex is a dependency proxy that has noted problems and knows
// versions, as the real one answers.
type missingIndex struct {
	mu sync.Mutex
	// problems are made when they are asked for: since is when the build began,
	// as the manager says, less the margin.
	problems func(since time.Time) []webdeps.Problem
	versions func(webdeps.VersionsRequest) (webdeps.Versions, error)
	asked    []string // the addresses asked about
	queries  []webdeps.VersionsRequest
}

func (x *missingIndex) Problems(_ context.Context, client string, since time.Time) ([]webdeps.Problem, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.asked = append(x.asked, client)
	all := x.problems(since)
	out := []webdeps.Problem{}
	for i := len(all) - 1; i >= 0; i-- { // the latest first
		if p := all[i]; (client == "" || p.Client == client) && !p.At.Before(since) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (x *missingIndex) Versions(_ context.Context, request webdeps.VersionsRequest) (webdeps.Versions, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.queries = append(x.queries, request)
	return x.versions(request)
}

// knownVersions answers as a proxy with these versions of these packages.
func knownVersions(of map[string][]webdeps.AvailableVersion) func(webdeps.VersionsRequest) (webdeps.Versions, error) {
	return func(request webdeps.VersionsRequest) (webdeps.Versions, error) {
		var out webdeps.Versions
		for _, q := range request.Packages {
			p := webdeps.PackageVersions{Kind: q.Kind, Versions: []webdeps.AvailableVersion{}}
			switch {
			case q.Name != "":
				p.Name = strings.ToLower(q.Name)
			case strings.HasPrefix(q.Path, "/maven/org/example/lib/"):
				p.Name = "org.example:lib"
				p.Version = strings.Split(strings.TrimPrefix(q.Path, "/maven/org/example/lib/"), "/")[0]
			case strings.HasPrefix(q.Path, "/npm/left-pad/"):
				p.Name, p.Version = "left-pad", "9.0.0"
			}
			p.Versions = append(p.Versions, of[string(q.Kind)+" "+p.Name]...)
			out.Packages = append(out.Packages, p)
		}
		return out, nil
	}
}

func TestToolsThatFoundNoVersion(t *testing.T) {
	output := strings.Join([]string{
		"Collecting flask==9.9.9",
		"ERROR: Could not find a version that satisfies the requirement flask==9.9.9 (from versions: 3.0.0, 3.1.3)",
		"ERROR: No matching distribution found for flask==9.9.9",
		"ERROR: No matching distribution found for Django[argon2]>=6.0,<7",
		"npm error code ETARGET",
		"npm error notarget No matching version found for express@^9.0.0.",
		"npm error notarget No matching version found for @types/node@99.0.0.",
		" ERR_PNPM_NO_MATCHING_VERSION  No matching version found for vite@9.0.0 while fetching it from http://pogo-deps:8090/npm/",
		"npm error A complete log of this run can be found in: /tmp/.npm/_logs/x-debug-0.log",
	}, "\n")
	got := toolMisses(output)
	want := []MissingDependency{
		{Kind: "pypi", Name: "flask", Version: "9.9.9", Reason: MissingNoMatch},
		{Kind: "pypi", Name: "Django", Version: ">=6.0,<7", Reason: MissingNoMatch},
		{Kind: "npm", Name: "express", Version: "^9.0.0", Reason: MissingNoMatch},
		{Kind: "npm", Name: "@types/node", Version: "99.0.0", Reason: MissingNoMatch},
		{Kind: "npm", Name: "vite", Version: "9.0.0", Reason: MissingNoMatch},
	}
	if !slices.EqualFunc(got, want, func(a, b MissingDependency) bool {
		return a.Kind == b.Kind && a.Name == b.Name && a.Version == b.Version && a.Reason == b.Reason
	}) {
		t.Fatalf("%+v", got)
	}
	if got := toolMisses("go: downloading example.com/m v1.0.0\nBUILD FAILURE\n"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Of what the proxy noted for an address, what this build asked for and did
// not get: each path once, the earliest first, and not what builds ask for
// besides what they need.
func TestWhatTheProxyNoted(t *testing.T) {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	problem := func(seconds int, kind webdeps.Kind, path, code string) webdeps.Problem {
		return webdeps.Problem{At: at.Add(time.Duration(seconds) * time.Second), Kind: kind, Path: path, Code: code, Client: "10.212.0.2", Count: 1}
	}
	latestFirst := []webdeps.Problem{
		problem(90, webdeps.Maven, "/maven/org/late/x/1.0/x-1.0.pom", webdeps.ProblemNotConfigured), // after the build
		problem(9, webdeps.Maven, "/maven/org/example/lib/2.0/lib-2.0.jar", webdeps.ProblemNotConfigured),
		problem(8, webdeps.Maven, "/maven/org/example/lib/2.0/lib-2.0.jar.sha1", webdeps.ProblemNotConfigured),
		problem(7, webdeps.Maven, "/maven/org/apache/maven/plugins/maven-metadata.xml", webdeps.ProblemNotConfigured),
		problem(6, webdeps.Go, "/go/sumdb/sum.golang.org/lookup/example.com/m@v1.0.0", webdeps.ProblemNotConfigured),
		problem(5, webdeps.NPM, "/npm/left-pad/-/left-pad-9.0.0.tgz", webdeps.ProblemStale), // given out from the cache
		problem(4, webdeps.Maven, "/maven/org/example/lib/2.0/lib-2.0.pom", webdeps.ProblemUnauthorized),
		problem(3, webdeps.Maven, "/maven/org/example/lib/2.0/lib-2.0.pom", webdeps.ProblemUnauthorized),
		problem(2, webdeps.PyPI, "/pypi/simple/requests/", webdeps.ProblemNotConfigured),
		problem(1, "", "/rust/x", webdeps.ProblemNotConfigured),
		problem(0, webdeps.Maven, "/maven/org/example/lib/2.0/lib-2.0.jar...", webdeps.ProblemNotConfigured),
	}
	got := missedOf(latestFirst, at.Add(30*time.Second))
	want := []MissingDependency{
		{Kind: "pypi", Path: "/pypi/simple/requests/", Reason: MissingAbsent},
		{Kind: "maven", Path: "/maven/org/example/lib/2.0/lib-2.0.pom", Reason: webdeps.ProblemUnauthorized},
		{Kind: "maven", Path: "/maven/org/example/lib/2.0/lib-2.0.jar", Reason: MissingAbsent},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("\n got %+v\nwant %+v", got, want)
	}
	// A pom and a jar of one version are one miss; what pip said of a project
	// that the proxy noted adds the version.
	named := []MissingDependency{
		{Kind: "pypi", Name: "requests", Path: "/pypi/simple/requests/", Reason: MissingAbsent},
		{Kind: "maven", Name: "org.example:lib", Version: "2.0", Path: "/maven/org/example/lib/2.0/lib-2.0.pom", Reason: webdeps.ProblemUnauthorized},
		{Kind: "maven", Name: "org.example:lib", Version: "2.0", Path: "/maven/org/example/lib/2.0/lib-2.0.jar", Reason: MissingAbsent},
		{Kind: "pypi", Name: "requests", Version: "9.0", Reason: MissingNoMatch},
		{Kind: "pypi", Name: "flask", Version: "9.0", Reason: MissingNoMatch},
	}
	kept := keptMisses(named)
	if len(kept) != 3 || kept[0].Version != "9.0" || kept[0].Reason != MissingAbsent || kept[0].Path == "" || kept[1].Path != "/maven/org/example/lib/2.0/lib-2.0.pom" || kept[2].Name != "flask" {
		t.Fatalf("%+v", kept)
	}
}

// A proxy that cannot tell versions: what was missed is named by its path, and
// what versions there are is not known, which is not none.
func TestMissesOfAnOlderProxy(t *testing.T) {
	index := &missingIndex{versions: func(webdeps.VersionsRequest) (webdeps.Versions, error) {
		return webdeps.Versions{}, &webdeps.Error{Code: "NOT_FOUND", Message: "there is nothing here"}
	}}
	found := []MissingDependency{{Kind: "maven", Path: "/maven/org/example/lib/2.0/lib-2.0.pom", Reason: MissingAbsent}, {Kind: "pypi", Name: "flask", Version: "9.0", Reason: MissingNoMatch}}
	withVersions(context.Background(), index, found, "")
	if found[0].Name != "org/example/lib/2.0/lib-2.0.pom" || found[0].Available != nil || found[1].Name != "flask" || found[1].Available != nil {
		t.Fatalf("%+v", found)
	}
	data, _ := json.Marshal(BuildRun{Missing: found}.Brief(time.Now()).Missing)
	if strings.Contains(string(data), "available") {
		t.Fatalf("%s", data)
	}
}

// A build that failed because the proxy has not got what it asked for says so,
// with what it could take instead; the Agent is told the same in fewer words.
func TestFailedBuildSaysWhatItMissed(t *testing.T) {
	index := &missingIndex{
		problems: func(since time.Time) []webdeps.Problem {
			during := since.Add(missingMargin + 100*time.Millisecond)
			return []webdeps.Problem{
				{At: since.Add(-time.Minute), Kind: webdeps.Maven, Path: "/maven/org/example/lib/1.0/lib-1.0.pom", Client: "10.212.0.2", Code: webdeps.ProblemNotConfigured},
				{At: during, Kind: webdeps.Maven, Path: "/maven/org/example/lib/2.0/lib-2.0.pom", Client: "10.212.0.2", Code: webdeps.ProblemNotConfigured},
				{At: during, Kind: webdeps.Maven, Path: "/maven/org/other/lib/2.0/lib-2.0.pom", Client: "10.212.0.10", Code: webdeps.ProblemNotConfigured},
				{At: during.Add(time.Hour), Kind: webdeps.Maven, Path: "/maven/org/example/lib/3.0/lib-3.0.pom", Client: "10.212.0.2", Code: webdeps.ProblemNotConfigured},
			}
		},
		versions: knownVersions(map[string][]webdeps.AvailableVersion{
			"maven org.example:lib": {{Version: "1.5", Base: true}, {Version: "1.4"}},
			"pypi flask":            {{Version: "3.1.3", Base: true}, {Version: "3.2.0", Elsewhere: true}},
		}),
	}
	m, s, runner, _ := buildingFixture(t, func(o *Options) { o.Dependencies = index })
	log := "[INFO] BUILD FAILURE\nERROR: No matching distribution found for flask==9.9.9\n"
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildFailed, failAt: 1, exit: 1, logs: map[int]string{1: log}, address: "10.212.0.2"}
		}
	})
	run, err := m.Build(context.Background(), s, BuildOrder{OperationID: "missing", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitRun(t, m, s, run.ID, runOver)
	if failed.State != RunFailed || len(failed.Missing) != 2 {
		t.Fatalf("%+v", failed.Missing)
	}
	lib, flask := failed.Missing[0], failed.Missing[1]
	if lib.Kind != "maven" || lib.Name != "org.example:lib" || lib.Version != "2.0" || lib.Path != "/maven/org/example/lib/2.0/lib-2.0.pom" || lib.Reason != MissingAbsent || lib.Available == nil || len(*lib.Available) != 2 || !(*lib.Available)[0].Base {
		t.Fatalf("the jar: %+v", lib)
	}
	if flask.Kind != "pypi" || flask.Name != "flask" || flask.Version != "9.9.9" || flask.Path != "" || flask.Reason != MissingNoMatch || flask.Available == nil || len(*flask.Available) != 2 {
		t.Fatalf("flask: %+v", flask)
	}
	index.mu.Lock()
	asked, queries := slices.Clone(index.asked), slices.Clone(index.queries)
	index.mu.Unlock()
	if !slices.Equal(asked, []string{"10.212.0.2"}) || len(queries) != 1 || len(queries[0].Packages) != 2 || queries[0].Packages[0].Path == "" || queries[0].Packages[1].Name != "flask" {
		t.Fatalf("asked about %v, %+v", asked, queries)
	}

	data, _ := json.Marshal(failed.Brief(time.Now()))
	var brief map[string]any
	_ = json.Unmarshal(data, &brief)
	missing, _ := json.Marshal(failed.Brief(time.Now()).Missing)
	if want := `[{"kind":"maven","name":"org.example:lib","version":"2.0","reason":"absent","available":["1.5","1.4"]},{"kind":"pypi","name":"flask","version":"9.9.9","reason":"no-match","available":["3.1.3"]}]`; string(missing) != want {
		t.Fatalf("the brief's missing:\n got %s\nwant %s", missing, want)
	}
	if brief["missing_hint"] != missingHint || brief["missing_more"] != nil {
		t.Fatalf("%v", brief)
	}
	if data, _ := json.Marshal(failed.Summary(time.Now())); !strings.Contains(string(data), `"missing":2`) {
		t.Fatalf("summary: %s", data)
	}

	// A build that failed for another reason, and a runner that does not say
	// where its steps were, ask the proxy about nothing.
	writeProject(t, s, "svc", "v2")
	runner.with(func(r *buildingRunner) {
		r.outcome = func(BuildRequest) scriptedOutcome {
			return scriptedOutcome{state: BuildFailed, failAt: 1, exit: 2, logs: map[int]string{1: "./main.go:7:2: undefined: handler\n"}}
		}
	})
	run, err = m.Build(context.Background(), s, BuildOrder{OperationID: "other", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	if other := waitRun(t, m, s, run.ID, runOver); len(other.Missing) != 0 {
		t.Fatalf("%+v", other.Missing)
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if len(index.asked) != 1 || len(index.queries) != 1 {
		t.Fatalf("asked %v, %d queries", index.asked, len(index.queries))
	}
}

// Of many misses the Agent is told the first few, and of many versions the
// first few, which are releases; what a build here cannot install is none.
func TestBriefOfManyMisses(t *testing.T) {
	var run BuildRun
	for i := range 11 {
		versions := []webdeps.AvailableVersion{}
		for v := range 12 {
			versions = append(versions, webdeps.AvailableVersion{Version: fmt.Sprintf("1.%d", 20-v), Elsewhere: v == 0})
		}
		run.Missing = append(run.Missing, MissingDependency{Kind: "pypi", Name: fmt.Sprintf("p%d", i), Version: "9", Reason: MissingAbsent, Available: &versions, MoreAvailable: 30})
	}
	none := []webdeps.AvailableVersion{}
	run.Missing[1].Available = &none
	brief := run.Brief(time.Now())
	if len(brief.Missing) != briefMissing || brief.MissingMore != 3 || brief.MissingHint == "" {
		t.Fatalf("%d listed, %d more", len(brief.Missing), brief.MissingMore)
	}
	if first := *brief.Missing[0].Available; len(first) != briefAvailable || first[0] != "1.19" {
		t.Fatalf("%v", first)
	}
	data, _ := json.Marshal(brief.Missing[1])
	if string(data) != `{"kind":"pypi","name":"p1","version":"9","reason":"absent","available":[]}` {
		t.Fatalf("%s", data)
	}
	if data, _ := json.Marshal(BuildRun{}.Brief(time.Now())); strings.Contains(string(data), "missing") {
		t.Fatalf("%s", data)
	}
}

// A run keeps only so many versions of each miss, and counts the rest.
func TestMissKeepsSomeVersions(t *testing.T) {
	var many []webdeps.AvailableVersion
	for i := range 25 {
		many = append(many, webdeps.AvailableVersion{Version: fmt.Sprintf("1.%d", 30-i)})
	}
	index := &missingIndex{versions: func(webdeps.VersionsRequest) (webdeps.Versions, error) {
		return webdeps.Versions{Packages: []webdeps.PackageVersions{{Kind: webdeps.Maven, Name: "org.example:lib", Version: "9.0", Versions: many, More: 30}}}, nil
	}}
	found := []MissingDependency{{Kind: "maven", Path: "/maven/org/example/lib/9.0/lib-9.0.pom", Reason: MissingAbsent}}
	withVersions(context.Background(), index, found, "3.11")
	if found[0].Available == nil || len(*found[0].Available) != keptVersions || (*found[0].Available)[0].Version != "1.30" || found[0].MoreAvailable != 35 || found[0].Version != "9.0" {
		t.Fatalf("%+v", found[0])
	}
	if index.queries[0].Target.Python != "3.11" {
		t.Fatalf("%+v", index.queries[0])
	}
}
