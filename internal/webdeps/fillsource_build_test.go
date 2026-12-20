package webdeps

import (
	"slices"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
	"github.com/yosukeno/pogo/webservice"
)

// The list of misses of one build (a build's page, "下载缺失清单") is read as
// the proxy's own list is: each line it writes names what the fill gets.
func TestFillReadsTheListOfABuild(t *testing.T) {
	run := webservice.BuildRun{ID: "bld_1", Missing: []webservice.MissingDependency{
		{Kind: "maven", Name: "org.x:a", Version: "1.0", Path: "/maven/org/x/a/1.0/a-1.0.jar", Reason: webservice.MissingAbsent},
		{Kind: "go", Name: "example.com/m", Version: "v1.0.0", Path: "/go/example.com/m/@v/v1.0.0.zip", Reason: webservice.MissingAbsent},
		{Kind: "pypi", Name: "Flask", Version: "9.9.9", Reason: webservice.MissingNoMatch},
		{Kind: "npm", Name: "left-pad", Version: "1.3.0", Reason: webservice.MissingNoMatch},
		{Kind: "npm", Name: "@s/b", Version: "2.0.0", Reason: webservice.MissingNoMatch},
		{Kind: "npm", Name: "other", Version: "^1.0.0", Reason: webservice.MissingNoMatch},
	}}
	list := webservice.MissingList(run, "version 8 of x", api.Target{OS: "linux", Arch: "amd64", Python: "3.11"}, time.Now())
	if form := fillForm("pogo-web-deps-missing-1.tsv", list); form != api.FormMissing {
		t.Fatalf("taken for %s", form)
	}
	things, _, sources := readFillFiles([]api.FillFile{{Name: "pogo-web-deps-missing-1.tsv", Content: list}}, linuxAMD64)
	want := []string{
		"maven/org/x/a/1.0/a-1.0.jar", "maven/org/x/a/1.0/a-1.0.pom", "go/example.com/m/@v/v1.0.0.zip", "pypi/simple/flask/",
		"npm/left-pad", "npm/left-pad/-/left-pad-1.3.0.tgz", "npm/@s/b", "npm/@s/b/-/b-2.0.0.tgz",
	}
	if got := paths(things); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// The range is a comment: nothing is skipped as unread.
	if s := sources[0]; s.Form != api.FormMissing || s.SkippedCount != 0 {
		t.Errorf("%+v", s)
	}
}
